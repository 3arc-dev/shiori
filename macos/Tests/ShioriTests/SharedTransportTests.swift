import Foundation
import Observation
import XCTest
import ShioriCore
import Vision
@testable import ShioriApp
@testable import ShioriShared

private let testPairingURI = "shiori-pair://v1?url=https%3A%2F%2F100.64.0.1%3A4318&pin=TEST-PIN&code=TEST-CODE"

protocol TestRPCTransport: RPCTransport {}

extension TestRPCTransport {
    func changes() async throws -> AsyncThrowingStream<ChangeNotice, Error> {
        AsyncThrowingStream { continuation in
            continuation.yield(ChangeNotice(daemonInstanceId: "test", generation: 1))
        }
    }
}

private func handoffFixture(_ state: String, more: [String: Any] = [:]) throws -> Data {
    let base: [String: Any] = [
        "handoffId": "request", "digest": "digest", "sourceId": "source", "sourceMachineId": "machine",
        "sourceSequence": 2, "lastTurnId": "first", "snapshot": false, "projectId": "p", "cwd": "/work",
        "worktree": "clean", "provider": "codex", "permissionMode": "sandbox_read_only",
        "prompt": "Reviewed text", "size": 350, "omitted": false, "state": state,
    ]
    return try JSONSerialization.data(withJSONObject: base.merging(more) { _, new in new })
}

private actor StubTransport: TestRPCTransport {
    private var requests: [(method: String, params: [String: Any])] = []
    private(set) var forkParams: [String: String]?
    var failSuggestion = false
    func failNextSuggestion() { failSuggestion = true }
    let pairingDisabled: Bool
    let activeCode: Bool
    init(pairingDisabled: Bool = false, activeCode: Bool = false) {
        self.pairingDisabled = pairingDisabled
        self.activeCode = activeCode
    }

    func call(method: String, params: Data) async throws -> Data {
        let params = try JSONSerialization.jsonObject(with: params) as! [String: Any]
        requests.append((method, params))
        let result: Any
        if method == "sync.status" {
            let running = requests.filter { $0.method == method }.count == 2
            result = ["items": [["deviceId": "device", "machineId": "owner", "running": running] as [String: Any]]]
        } else if method == "sync.pull" {
            let message = params["deviceId"] as? String == "device" ? "Conflict: History sync is running" : "Replaced"
            throw APIError.rpc(code: "conflict", message: message)
        } else if method == "targets.list" {
            result = ["items": [["name": "desk", "machineId": "owner", "deviceId": "device",
                                 "scope": "full", "machineName": "New name"]]]
        } else if method == "targets.listHandoffs" {
            result = [String: Any]()
        } else if method == "remote.sharing" {
            result = ["enabled": true, "machineName": "Desk", "handoffWrites": false] as [String: Any]
        } else if method == "remote.decide", let id = params["id"] as? String, ["not_found", "conflict"].contains(id) {
            throw APIError.rpc(code: id, message: "Stale request")
        } else if method == "remote.handoffWrites" {
            result = ["enabled": params["action"] as? String == "enable"]
        } else if method == "targets.prepareHandoff" {
            return try handoffFixture("preview")
        } else if method == "targets.handoff" {
            return try handoffFixture("accepted", more: ["id": "child", "draftGeneration": 7])
        } else if method == "threads.suggestNext" {
            if failSuggestion {
                failSuggestion = false
                throw URLError(.networkConnectionLost)
            }
            result = ["text": " Review changes "]
        } else if method == "threads.fork" {
            forkParams = params as? [String: String]
            result = ["id": "child"]
        } else if method == "threads.get", params["id"] as? String == "parent" {
            let turns: [[String: Any]] = ["A", "B", "C", "D"].map { turnId in
                ["id": turnId, "prompt": turnId, "sentAt": "now", "status": turnId == "D" ? "running" : "completed",
                 "events": [["id": "answer", "type": "text", "text": turnId == "C" ? " " : turnId]]]
            }
            result = ["id": "parent", "title": "Parent", "provider": "codex", "updatedAt": "now", "status": "running", "turns": turns]
        } else if forkParams != nil, method == "threads.list" || method == "threads.get" {
            let parent = ["id": "parent", "title": "Parent", "provider": "codex", "updatedAt": "now", "status": "idle"]
            var child = ["id": "child", "title": "Fork", "provider": "claude", "model": "chosen",
                         "updatedAt": "now", "status": "draft", "forkFrom": "parent", "forkTurnId": "B"] as [String: Any]
            if method == "threads.list" {
                let other = ["id": "other", "title": "Other", "provider": "codex", "updatedAt": "now", "status": "idle"]
                result = [parent, child, other]
            } else {
                child["turns"] = ["A", "B"].map { ["id": $0, "prompt": $0, "sentAt": "now", "status": "completed", "events": []] as [String: Any] }
                result = child
            }
        } else if method == "threads.list" {
            result = [Any]()
        } else if method == "remote.pair" && pairingDisabled {
            throw APIError.rpc(code: "remote_disabled", message: "disabled")
        } else if method == "remote.pair" && activeCode && params["replacementToken"] as? String == "check" {
            result = ["replacementToken": "current"]
        } else if method == "remote.pair" {
            result = ["uri": testPairingURI]
        } else if method == "threads.saveDraft" {
            result = ["id": "t", "draftGeneration": 7]
        } else {
            result = ["id": "t", "title": "T", "provider": "codex", "updatedAt": "now", "status": "draft", "draftGeneration": 9, "turns": []]
        }
        return try JSONSerialization.data(withJSONObject: result)
    }
    func close() {}
    func arguments() throws -> Data { try JSONSerialization.data(withJSONObject: requests.map(\.params)) }
    func savedGeneration() -> UInt64? { requests.first?.params["expectedDraftGeneration"] as? UInt64 }
    func sentEmptyParams() -> Bool { requests.first?.params.isEmpty == true }
    func methods() -> [String] { requests.map(\.method) }
}

private actor ThreadSummaryTransport: TestRPCTransport {
    private(set) var detailReads = 0
    private(set) var returnedTurns = 0
    private var failDetail = false
    private var delayDetail = false
    private var pending: CheckedContinuation<Void, Never>?

    func rejectNextDetail() { failDetail = true }
    func suspendNextDetail() { delayDetail = true }
    var isSuspended: Bool { pending != nil }
    func resume() {
        delayDetail = false
        pending?.resume()
        pending = nil
    }

    private var finishedTurnCount = 1
    private var status = "idle"
    private var owner: String?
    private var queued = false
    private var incoming: String?

    func setOwner(_ owner: String) { self.owner = owner }
    func setQueued(_ queued: Bool) { self.queued = queued }
    func setIncoming(_ text: String) { incoming = text }

    func update(finishedTurnCount: Int, status: String = "idle") {
        self.finishedTurnCount = finishedTurnCount
        self.status = status
    }

    func call(method: String, params: Data) async throws -> Data {
        if method == "threads.saveDraft" {
            return Data(#"{"id":"t","draftGeneration":1}"#.utf8)
        }
        var thread: [String: Any] = [
            "id": "t", "title": "T", "provider": "codex", "status": status,
            "updatedAt": "now", "finishedTurnCount": finishedTurnCount,
        ]
        if let owner {
            thread["ref"] = ["machineId": owner, "threadId": "t"]
            thread["ownerMachineId"] = owner
        }
        if method == "threads.get" {
            detailReads += 1
            if queued { thread["queuedMessages"] = [["id": "m", "prompt": "queued", "createdAt": "now"]] }
            if let incoming { thread["draft"] = ["provider": "codex", "prompt": incoming] }
            if failDetail {
                failDetail = false
                throw APIError.rpc(code: "response_too_large", message: "Too large")
            }
            if delayDetail {
                delayDetail = false
                await withCheckedContinuation { pending = $0 }
            }
            let request = try JSONSerialization.jsonObject(with: params) as? [String: Any]
            let limit = request?["turnLimit"] as? Int ?? finishedTurnCount
            returnedTurns += min(limit, finishedTurnCount)
            thread["turns"] = (0..<finishedTurnCount).suffix(limit).map { index -> [String: Any] in
                ["id": String(index), "prompt": "prompt", "sentAt": "now", "events": [], "status": "completed"]
            }
            if limit >= finishedTurnCount { thread["finishedTurnCount"] = nil }
            return try JSONSerialization.data(withJSONObject: thread)
        }
        if queued { thread["queuedCount"] = 1 }
        return try JSONSerialization.data(withJSONObject: [thread])
    }

    func close() {}
}

actor DelayedDraftSaveTransport: TestRPCTransport {
    private let firstSaveCommitted: XCTestExpectation
    private let turnStarted: XCTestExpectation
    private var firstSaveReply: CheckedContinuation<Void, Never>?
    private(set) var closedDuringSave = false
    private var generation: UInt64 = 0
    private var prompt: String?
    private(set) var sentPrompts: [String] = []
    private(set) var detailReadsBeforeSend = 0

    init(firstSaveCommitted: XCTestExpectation, turnStarted: XCTestExpectation) {
        self.firstSaveCommitted = firstSaveCommitted
        self.turnStarted = turnStarted
    }

    func releaseFirstSaveReply() {
        firstSaveReply?.resume()
        firstSaveReply = nil
    }

    func close() {
        closedDuringSave = firstSaveReply != nil
        releaseFirstSaveReply()
    }

    func call(method: String, params: Data) async throws -> Data {
        let params = try JSONSerialization.jsonObject(with: params) as! [String: Any]
        let result: Any
        switch method {
        case "threads.saveDraft":
            if params["expectedDraftGeneration"] as? UInt64 == generation {
                generation += 1
                prompt = (params["draft"] as? [String: Any])?["prompt"] as? String
                result = ["id": "t", "draftGeneration": generation]
                if generation == 1 {
                    await withCheckedContinuation { continuation in
                        firstSaveReply = continuation
                        firstSaveCommitted.fulfill()
                    }
                }
            } else {
                throw APIError.rpc(code: "conflict", message: "Draft generation mismatch")
            }
        case "threads.send":
            if params["draftGeneration"] as? UInt64 == generation, let prompt {
                sentPrompts.append(prompt)
                result = ["id": "t", "turnId": "turn"]
                turnStarted.fulfill()
            } else {
                throw APIError.rpc(code: "conflict", message: "Draft generation mismatch")
            }
        default:
            if method == "threads.get", sentPrompts.isEmpty {
                detailReadsBeforeSend += 1
            }
            let thread: [String: Any] = ["id": "t", "title": "T", "provider": "codex", "cwd": "/tmp", "createdAt": "now", "updatedAt": "now", "status": "idle", "draftGeneration": generation, "turns": []]
            result = method == "threads.get" ? thread : [thread]
        }
        return try JSONSerialization.data(withJSONObject: result)
    }
}

private actor ExternalDraftTransport: TestRPCTransport {
    var generation = 1
    private var draftVisible = true
    func setDraftVisible(_ visible: Bool) { draftVisible = visible }
    var prompt = "first"
    func change(_ next: Int, _ text: String) { generation = next; prompt = text }
    func sendExternally() { generation = 0 }
    private var status = "running"
    func finish() { status = "idle" }
    private(set) var savedDrafts: [DraftPayload] = []
    func saves() -> [String] { savedDrafts.map(\.prompt) }
    private var dequeueReply: CheckedContinuation<Void, Never>?
    private var pauseDequeue = false
    private var detailFailures = 0
    private var unknownOutcome = false
    func requireApprovalReview() { unknownOutcome = true }
    private var failSave = false
    func failNextSave() { failSave = true }
    private var startError: String?
    func failQueueStart() { startError = "Cannot start queued turn" }
    func delayDequeue() { pauseDequeue = true }
    func releaseDequeue() {
        pauseDequeue = false
        dequeueReply?.resume()
        dequeueReply = nil
    }
    func close() {}
    func call(method: String, params: Data) async throws -> Data {
        let params = try JSONSerialization.jsonObject(with: params) as! [String: Any]
        if method == "threads.enqueue" {
            var result = ["id": "t", "messageId": "q"]
            result["startError"] = startError
            if startError == nil { detailFailures = 1 }
            return try JSONSerialization.data(withJSONObject: result)
        }
        if method == "threads.stop" { status = "stopped" }
        if method == "threads.send" { throw APIError.rpc(code: "conflict", message: "Send failed") }
        if method == "threads.dequeue", pauseDequeue {
            await withCheckedContinuation { dequeueReply = $0 }
            detailFailures = 2
        }
        if method == "threads.get", params["id"] as? String == "t", detailFailures > 0 {
            detailFailures -= 1
            throw APIError.transport("Detail unavailable")
        }
        if method == "threads.saveDraft" {
            if failSave {
                failSave = false
                throw APIError.transport("Save failed")
            }
            if let expected = params["expectedDraftGeneration"] as? Int, expected != generation {
                throw APIError.rpc(code: "conflict", message: "conflict")
            }
            prompt = (params["draft"] as? [String: Any])?["prompt"] as? String ?? ""
            let data = try JSONSerialization.data(withJSONObject: params["draft"]!)
            savedDrafts.append(try JSONDecoder().decode(DraftPayload.self, from: data))
            generation += 1
            return try JSONSerialization.data(withJSONObject: ["id": "t", "draftGeneration": generation])
        }
        if method == "threads.get", params["id"] as? String == "other" {
            return try JSONSerialization.data(withJSONObject: ["id": "other", "title": "Other", "provider": "codex", "updatedAt": "now", "status": "idle", "turns": []])
        }
        var thread: [String: Any] = ["id": "t", "title": "T", "provider": "codex", "cwd": "/tmp", "updatedAt": "now", "status": "idle", "draftGeneration": generation, "hasDraft": true]
        if unknownOutcome {
            thread["crashRecovery"] = ["originTurnId": "turn", "interruptedTurnId": "turn", "status": "manual_required",
                                       "attempts": 0, "maxAttempts": 2, "reason": "approval_outcome_unknown", "updatedAt": "now"] as [String: Any]
        }
        if generation == 0 {
            thread["status"] = status
            thread["hasDraft"] = false
            if method == "threads.get" {
                thread["draftGeneration"] = nil
                thread["turns"] = [["id": "turn", "prompt": prompt, "sentAt": "now", "status": "running", "events": []] as [String: Any]]
            }
        } else if method == "threads.get" {
            thread["draft"] = ["prompt": prompt, "provider": "codex"]
            thread["turns"] = []
        }
        let other: [String: Any] = ["id": "other", "title": "Other", "provider": "codex", "updatedAt": "now", "status": "idle", "draftGeneration": 0, "hasDraft": false]
        let result: Any = method == "threads.list" ? (draftVisible ? [thread, other] : [other]) : thread
        return try JSONSerialization.data(withJSONObject: result)
    }
}

actor PermissionTransport: TestRPCTransport {
    private var thread: ThreadItem
    private(set) var answers: [String] = []
    private var delayed: CheckedContinuation<Void, Never>?
    var isDelayed: Bool { delayed != nil }
    func resume() { delayed?.resume(); delayed = nil }
    private var failNextGet = false
    func rejectNextGet() { failNextGet = true }
    private var failDelayedRead = false
    func rejectDelayedRead() { failDelayedRead = true }
    func replace(_ value: ThreadItem) { thread = value }
    private var failList = false
    func rejectList() { failList = true }
    func delayNextGet() { delayFirstGet = true }
    private var delayFirstGet: Bool
    let answerError: APIError?

    init(_ thread: ThreadItem, delayFirstGet: Bool = false, answerError: APIError? = nil) {
        self.answerError = answerError
        self.thread = thread
        self.delayFirstGet = delayFirstGet
    }

    func call(method: String, params: Data) async throws -> Data {
        switch method {
        case "threads.answerPermission":
            let params = try JSONDecoder().decode([String: String].self, from: params)
            let option = params["optionId"]!
            answers.append(option)
            if let answerError { throw answerError }
            let index = thread.turns[0].events.firstIndex { $0.requestId == params["requestId"] }!
            thread.turns[0].events[index].decision = option
            thread.updatedAt = "revision-\(answers.count)"
            if extractPendingPermissionRequests(from: thread).isEmpty { thread.status = .running }
            return try JSONEncoder().encode(["id": thread.id])
        case "threads.get":
            if failNextGet {
                failNextGet = false
                throw APIError.invalidResponse("Detail unavailable")
            }
            let data = try JSONEncoder().encode(thread)
            if delayFirstGet {
                delayFirstGet = false
                await withCheckedContinuation { delayed = $0 }
                if failDelayedRead { throw APIError.invalidResponse("Detail unavailable") }
            }
            return data
        case "threads.list":
            if failList { throw APIError.invalidResponse("List unavailable") }
            return try JSONEncoder().encode([thread])
        default: throw APIError.invalidResponse("Unexpected method")
        }
    }
    func close() {}
}

final class SharedTransportTests: XCTestCase {
    @MainActor
    func testSuggestionIsScopedToTheCompletedTurnAndDismissalSurvivesEditing() async throws {
        let transport = StubTransport()
        let client = APIClient(transport: transport)
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: client)
        XCTAssertFalse(store.daemonConnected)
        let suggestion = PromptSuggestion()
        var thread = permissionThread()
        XCTAssertNil(PromptSuggestion.Target(thread))
        thread.status = .idle
        thread.turns[0].status = "completed"
        let target = try XCTUnwrap(PromptSuggestion.Target(thread))
        await transport.failNextSuggestion()
        await store.loadSuggestion(suggestion, for: target)
        XCTAssertNil(suggestion.visible(for: target))
        await suggestion.load(for: nil, using: nil)
        await store.loadSuggestion(suggestion, for: target)
        XCTAssertEqual(suggestion.visible(for: target), "Review changes")
        thread.queuedCount = 1
        XCTAssertNil(PromptSuggestion.Target(thread))
        thread.queuedCount = 0
        thread.rewindTurnId = "turn"
        XCTAssertNil(PromptSuggestion.Target(thread))
        thread.rewindTurnId = nil
        thread.turns[0].id = "new"
        XCTAssertNil(suggestion.visible(for: PromptSuggestion.Target(thread)))
        await suggestion.load(for: nil, using: client)
        await suggestion.load(for: target, using: client)
        XCTAssertNil(suggestion.visible(for: target))
        let methods = await transport.methods()
        XCTAssertEqual(methods, ["threads.suggestNext", "threads.suggestNext"])
        let data = try await transport.arguments()
        XCTAssertEqual(try JSONDecoder().decode([[String: String]].self, from: data), Array(repeating: ["id": "t", "turnId": "turn"], count: 2))
    }

    @MainActor
    func testRetryAfterOwnerMismatchNeverOpensTheReplacementSession() async throws {
        let transport = ThreadSummaryTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        let ref = ThreadRef(machineId: "source", threadId: "t")
        await transport.setOwner(ref.machineId)
        await store.refreshList()
        store.openHandoff(ref)
        for _ in 0..<100 where store.isSelectingThread { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.selectedThread?.ref, ref)
        await transport.setOwner("other")
        await store.refreshList()
        XCTAssertNotNil(store.detailError)
        store.selectThread(store.selectedThreadId, focusPrompt: false)
        for _ in 0..<100 where store.isSelectingThread { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertNotNil(store.detailError)
        XCTAssertEqual(store.selectedThread?.ref, ref)
    }

    @MainActor
    func testSharedSelectionRecoversOnlyWhenTheOriginalOwnerIsUnique() async throws {
        let transport = ThreadSummaryTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        let ref = ThreadRef(machineId: "source", threadId: "t")
        await transport.setOwner(ref.machineId)
        await transport.update(finishedTurnCount: 9)
        await store.refreshList()
        let original = try XCTUnwrap(store.threads.first)
        store.openHandoff(ref)
        for _ in 0..<100 where store.isSelectingThread { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.selectedThread?.turns.count, 6)
        await transport.setOwner("other")
        await store.loadEarlierTurns()
        XCTAssertNotNil(store.detailError)
        XCTAssertEqual(store.selectedThread?.turns.count, 6)
        await store.refreshList()
        let other = try XCTUnwrap(store.threads.first)
        await transport.setOwner(ref.machineId)
        await store.refreshList()
        XCTAssertNil(store.detailError)
        for unavailable in [[original, other], []] {
            let before = await transport.detailReads
            await store.refreshList(preloaded: unavailable)
            XCTAssertNotNil(store.detailError)
            XCTAssertEqual(store.selectedThreadId, ref.threadId)
            XCTAssertEqual(store.selectedThread?.ref, ref)
            await store.loadEarlierTurns()
            let blocked = await transport.detailReads
            XCTAssertEqual(blocked, before)
            await store.refreshList(preloaded: [original])
            let after = await transport.detailReads
            XCTAssertEqual(after, before + 1)
            XCTAssertNil(store.detailError)
        }

        await transport.rejectNextDetail()
        await transport.update(finishedTurnCount: 10)
        await store.refreshList()
        XCTAssertNil(store.selectedThread)
        XCTAssertNotNil(store.detailError)
        let before = await transport.detailReads
        await store.refreshList()
        let after = await transport.detailReads
        XCTAssertEqual(after, before)
    }

    @MainActor
    func testLateDetailCannotResolveAnAmbiguousSharedSelection() async throws {
        let transport = ThreadSummaryTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        let ref = ThreadRef(machineId: "source", threadId: "t")
        await transport.setOwner(ref.machineId)
        await store.refreshList()
        store.openHandoff(ref)
        for _ in 0..<100 where store.isSelectingThread { try await Task.sleep(for: .milliseconds(10)) }
        let original = try XCTUnwrap(store.threads.first)
        await transport.update(finishedTurnCount: 2)
        await transport.suspendNextDetail()
        let inFlight = Task { await store.refreshList() }
        for _ in 0..<100 {
            if await transport.isSuspended { break }
            try await Task.sleep(for: .milliseconds(10))
        }
        let suspended = await transport.isSuspended
        XCTAssertTrue(suspended)
        store.threads.append(original)
        await transport.resume()
        await inFlight.value
        XCTAssertNotNil(store.detailError)
        XCTAssertEqual(store.selectedThread?.turns.count, 1)
        await store.refreshList()
        XCTAssertNil(store.detailError)
        XCTAssertEqual(store.selectedThread?.turns.count, 2)
    }

    private func permissionThread() -> ThreadItem {
        let options = [PermissionOption(optionId: "yes", name: "Allow", kind: "allow_once"),
                       PermissionOption(optionId: "no", name: "Reject", kind: "reject_once")]
        let events = ["first", "second"].map { AgentEventItem(type: "permission", requestId: $0, options: options) }
        let turn = TurnItem(id: "turn", prompt: "Review", sentAt: "now", events: events, status: "running")
        return ThreadItem(id: "t", title: "Review", provider: .codex, cwd: "/tmp", createdAt: "now",
                          updatedAt: "initial", status: .waitingPermission, turns: [turn])
    }

    @MainActor
    func testListOvertakingDetailKeepsWaitingRevisionInlineOrFallsBackAfterCancellation() async throws {
        for cancel in [false, true] {
            let waiting = permissionThread()
            var previous = waiting
            previous.status = .running
            previous.updatedAt = "previous"
            previous.turns = []
            let transport = PermissionTransport(previous, delayFirstGet: true)
            let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
            defer { store.shutdown() }
            store.threads = [previous]
            store.selectedThreadId = previous.id
            store.selectedThread = previous
            let poll = Task { await store.refreshSelectedDetail(id: previous.id) }
            for _ in 0..<100 {
                if await transport.isDelayed { break }
                try await Task.sleep(for: .milliseconds(10))
            }
            await transport.replace(waiting)
            await store.refreshList(preloaded: [waiting])
            XCTAssertNil(store.permissionFetches[waiting.id])
            if cancel {
                store.selectedThreadId = nil
                poll.cancel()
            }
            await transport.resume()
            await poll.value
            await store.permissionFetches[waiting.id]?.value
            XCTAssertEqual(store.threads.first?.status, .waitingPermission)
            XCTAssertEqual(store.visiblePermissionPopups.count, cancel ? 2 : 0)
            if !cancel { XCTAssertEqual(store.inlinePermissionRequests.count, 2) }
        }
    }

    @MainActor
    func testSelectionDefersPopupUntilDetailFinishes() async throws {
        for fail in [false, true] {
            let waiting = permissionThread()
            let transport = PermissionTransport(waiting, delayFirstGet: true)
            let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
            defer { store.shutdown() }
            store.selectThread(waiting.id)
            for _ in 0..<100 {
                if await transport.isDelayed { break }
                try await Task.sleep(for: .milliseconds(10))
            }
            await store.refreshList(preloaded: [waiting])
            XCTAssertNil(store.permissionFetches[waiting.id])
            XCTAssertTrue(store.visiblePermissionPopups.isEmpty)
            if fail { await transport.rejectDelayedRead() }
            await transport.resume()
            for _ in 0..<100 where store.isSelectingThread { try await Task.sleep(for: .milliseconds(10)) }
            await store.permissionFetches[waiting.id]?.value
            XCTAssertEqual(store.inlinePermissionRequests.count, fail ? 0 : 2)
            XCTAssertEqual(store.visiblePermissionPopups.count, fail ? 2 : 0)
        }
    }

    @MainActor
    func testSelectedReviewFallbackDoesNotFlashPopupBeforeInlineDetail() async throws {
        var thread = permissionThread()
        thread.turns[0].events.removeLast()
        thread.turns[0].events[0].title = "go test ./..."
        let transport = PermissionTransport(thread, delayFirstGet: true)
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        var previous = thread
        previous.updatedAt = "previous"
        previous.status = .running
        previous.turns[0].events = []
        store.selectedThreadId = thread.id
        store.selectedThread = previous
        let refresh = Task { await store.refreshList(preloaded: [thread]) }
        for _ in 0..<100 {
            if await transport.isDelayed { break }
            try await Task.sleep(for: .milliseconds(10))
        }
        let delayed = await transport.isDelayed
        XCTAssertTrue(delayed)
        await store.permissionFetches[thread.id]?.value
        XCTAssertTrue(store.visiblePermissionPopups.isEmpty)
        await transport.resume()
        await refresh.value
        XCTAssertTrue(store.visiblePermissionPopups.isEmpty)
        let request = try XCTUnwrap(store.inlinePermissionRequests.first)
        XCTAssertTrue(store.canAnswer(request))
        store.selectedThreadId = nil
        XCTAssertEqual(store.visiblePermissionPopups, [request])
    }

    @MainActor
    func testLatePopupCannotRestoreAnsweredRequestWhileAnotherWaits() async throws {
        var thread = permissionThread()
        let transport = PermissionTransport(thread, delayFirstGet: true)
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        await store.refreshList(preloaded: [thread])
        let fetch = try XCTUnwrap(store.permissionFetches[thread.id])
        for _ in 0..<100 {
            if await transport.isDelayed { break }
            try await Task.sleep(for: .milliseconds(10))
        }
        let delayed = await transport.isDelayed
        XCTAssertTrue(delayed)
        // Resolution and selection may arrive before the original popup detail, even at the same timestamp.
        thread.turns[0].events[0].decision = "yes"
        store.selectedThreadId = thread.id
        store.selectedThread = thread
        await store.refreshList(preloaded: [thread])
        await transport.resume()
        await fetch.value
        XCTAssertEqual(store.inlinePermissionRequests.map(\.requestId), ["second"])
        XCTAssertTrue(store.visiblePermissionPopups.isEmpty)
        store.selectedThreadId = nil
        XCTAssertEqual(store.visiblePermissionPopups.map(\.requestId), ["second"])
    }

    @MainActor
    func testStalePermissionAnswerResyncsWithoutRetry() async throws {
        for resolved in [true, false] {
            var thread = permissionThread()
            let transport = PermissionTransport(thread, answerError: .rpc(code: "conflict", message: "Raw conflict"))
            let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
            defer { store.shutdown() }
            await store.refreshList(preloaded: [thread])
            await store.permissionFetches[thread.id]?.value
            let first = try XCTUnwrap(store.visiblePermissionPopups.first)
            if resolved {
                thread.turns[0].events[0].decision = "yes"
                await transport.replace(thread)
            }
            store.answerPermission(first, optionId: "yes")
            store.answerPermission(first, optionId: "no")
            XCTAssertTrue(store.renameBlocked)
            for _ in 0..<100 where !store.answeringRequestIds.isEmpty { try await Task.sleep(for: .milliseconds(10)) }
            let answers = await transport.answers
            XCTAssertEqual(answers, ["yes"])
            XCTAssertTrue(store.answeringRequestIds.isEmpty)
            XCTAssertEqual(store.visiblePermissionPopups.map(\.requestId), resolved ? ["second"] : ["first", "second"])
            XCTAssertEqual(store.alertMessage, resolved ? nil : UIString.permissionAnswerConflict.text(.stored()))
            XCTAssertEqual(store.renameBlocked, !resolved)
            store.alertMessage = nil
            XCTAssertFalse(store.renameBlocked)
        }
    }

    @MainActor
    func testPermissionConflictDuringPolling() async throws {
        for (inline, sameRevision) in [(true, false), (false, false), (true, true)] {
            var thread = permissionThread()
            let transport = PermissionTransport(thread, answerError: .rpc(code: "conflict", message: "Conflict"))
            let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
            defer { store.shutdown() }
            if inline {
                store.selectedThreadId = thread.id
                store.selectedThread = thread
            }
            await store.refreshList(preloaded: [thread])
            await store.permissionFetches[thread.id]?.value
            let first = try XCTUnwrap((inline ? store.inlinePermissionRequests : store.visiblePermissionPopups).first)
            await transport.delayNextGet()
            if sameRevision { await transport.rejectDelayedRead() }
            store.answerPermission(first, optionId: "yes")
            for _ in 0..<100 {
                if await transport.isDelayed { break }
                try await Task.sleep(for: .milliseconds(10))
            }
            let delayed = await transport.isDelayed
            XCTAssertTrue(delayed)
            if !sameRevision { thread.updatedAt = "polled" }
            thread.turns[0].events[0].decision = "yes"
            await transport.replace(thread)
            if sameRevision {
                await store.refreshSelectedDetail(id: thread.id)
            } else {
                await store.refreshList()
            }
            await store.permissionFetches[thread.id]?.value
            await transport.resume()
            for _ in 0..<100 where !store.answeringRequestIds.isEmpty { try await Task.sleep(for: .milliseconds(10)) }
            XCTAssertTrue(store.answeringRequestIds.isEmpty)
            XCTAssertNil(store.alertMessage)
            XCTAssertEqual(store.visiblePermissionPopups.map(\.requestId), inline ? [] : ["second"])
            XCTAssertEqual(store.inlinePermissionRequests.map(\.requestId), inline ? ["second"] : [])
            let answers = await transport.answers
            XCTAssertEqual(answers, ["yes"])
        }
    }

    @MainActor
    func testPermissionConflictJoinsSelectedDetailPoll() async throws {
        for (failPoll, coalesced) in [(false, false), (true, false), (false, true)] {
            var thread = permissionThread()
            let transport = PermissionTransport(thread, delayFirstGet: true, answerError: .rpc(code: "conflict", message: "Conflict"))
            let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
            defer { store.shutdown() }
            store.selectedThreadId = thread.id
            store.selectedThread = thread
            await store.refreshList(preloaded: [thread])
            let first = try XCTUnwrap(store.inlinePermissionRequests.first)
            let id = thread.id
            var summary = thread
            summary.title = "Refreshing"
            let poll = Task {
                if coalesced { await store.refreshList(preloaded: [summary]) }
                else { await store.refreshSelectedDetail(id: id) }
            }
            for _ in 0..<100 {
                if await transport.isDelayed { break }
                try await Task.sleep(for: .milliseconds(10))
            }
            let delayed = await transport.isDelayed
            XCTAssertTrue(delayed)
            thread.updatedAt = "resolved"
            thread.turns[0].events[0].decision = "yes"
            await transport.replace(thread)
            if failPoll { await transport.rejectDelayedRead() }
            await transport.rejectNextGet()
            store.answerPermission(first, optionId: "yes")
            if coalesced {
                for _ in 0..<100 where !store.listRefreshPending { try await Task.sleep(for: .milliseconds(10)) }
                XCTAssertTrue(store.listRefreshPending)
            } else {
                for _ in 0..<100 where store.threads.first?.updatedAt != thread.updatedAt {
                    try await Task.sleep(for: .milliseconds(10))
                }
                XCTAssertEqual(store.threads.first?.updatedAt, thread.updatedAt)
            }
            XCTAssertTrue(store.answeringRequestIds.contains(first.id))
            XCTAssertNil(store.alertMessage)
            await transport.resume()
            await poll.value
            for _ in 0..<100 where !store.answeringRequestIds.isEmpty { try await Task.sleep(for: .milliseconds(10)) }
            XCTAssertTrue(store.answeringRequestIds.isEmpty)
            XCTAssertNil(store.alertMessage)
            XCTAssertEqual(store.pendingPermissionPopups.map(\.requestId), ["second"])
            let answers = await transport.answers
            XCTAssertEqual(answers, ["yes"])
        }
    }

    @MainActor
    func testPermissionConflictWithFailedDetail() async throws {
        for (resolved, siblingPending, failList) in [(true, false, false), (true, true, false), (false, false, false), (false, false, true)] {
            var thread = permissionThread()
            let transport = PermissionTransport(thread, answerError: .rpc(code: "conflict", message: "Conflict"))
            let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
            defer { store.shutdown() }
            await store.refreshList(preloaded: [thread])
            await store.permissionFetches[thread.id]?.value
            let first = try XCTUnwrap(store.visiblePermissionPopups.first)
            await transport.delayNextGet()
            await transport.rejectDelayedRead()
            if failList { await transport.rejectList() }
            store.answerPermission(first, optionId: "yes")
            for _ in 0..<100 {
                if await transport.isDelayed { break }
                try await Task.sleep(for: .milliseconds(10))
            }
            let delayed = await transport.isDelayed
            XCTAssertTrue(delayed)
            if resolved {
                thread.turns[0].events[0].decision = "yes"
                if !siblingPending { thread.status = .running }
                thread.updatedAt = "resolved"
                await transport.replace(thread)
            }
            await transport.resume()
            for _ in 0..<100 where !store.answeringRequestIds.isEmpty { try await Task.sleep(for: .milliseconds(10)) }
            XCTAssertTrue(store.answeringRequestIds.isEmpty)
            XCTAssertEqual(store.alertMessage, resolved ? nil : UIString.permissionAnswerConflict.text(.stored()))
            XCTAssertEqual(store.visiblePermissionPopups.map(\.requestId), siblingPending ? ["second"] : resolved ? [] : ["first", "second"])
            let answers = await transport.answers
            XCTAssertEqual(answers, ["yes"])
        }
    }

    @MainActor
    func testPermissionSubmissionChecksLiveRequestAndFollowsCoreStatus() async throws {
        let thread = permissionThread()
        let transport = PermissionTransport(thread)
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        await store.refreshList(preloaded: [thread])
        await store.permissionFetches[thread.id]?.value
        let first = try XCTUnwrap(store.visiblePermissionPopups.first)
        var readOnly = thread, archived = thread, unavailable = thread
        readOnly.readOnly = true
        archived.archivedAt = "now"
        unavailable.canAnswerPermission = false
        for blocked in [readOnly, archived, unavailable] {
            store.threads = [blocked]
            store.answerPermission(first, optionId: "yes")
            XCTAssertTrue(store.answeringRequestIds.isEmpty)
        }
        store.threads = [thread]
        store.answerPermission(first, optionId: "unknown")
        XCTAssertTrue(store.answeringRequestIds.isEmpty)
        store.answerPermission(first, optionId: "yes")
        store.answerPermission(first, optionId: "no")
        XCTAssertTrue(store.answeringRequestIds.contains(first.id))
        XCTAssertFalse(store.canAnswer(first))
        for _ in 0..<100 where !store.answeringRequestIds.isEmpty { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.threads.first?.status, .waitingPermission)
        XCTAssertEqual(store.visiblePermissionPopups.map(\.requestId), ["second"])
        store.answerPermission(first, optionId: "no")
        store.selectedThreadId = thread.id
        store.selectedThread = store.threads.first
        let second = try XCTUnwrap(store.inlinePermissionRequests.first)
        store.answerPermission(second, optionId: "no")
        XCTAssertEqual(store.selectedThread?.status, .waitingPermission)
        for _ in 0..<100 where !store.answeringRequestIds.isEmpty { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.selectedThread?.status, .running)
        XCTAssertTrue(store.inlinePermissionRequests.isEmpty)
        XCTAssertTrue(store.visiblePermissionPopups.isEmpty)
        let answers = await transport.answers
        XCTAssertEqual(answers, ["yes", "no"])
    }


    @MainActor
    func testForkLatestReplyFromUnselectedSidebarThread() async {
        let transport = StubTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.selectedThreadId = "other"
        await store.forkThread(id: "parent")
        let params = await transport.forkParams
        XCTAssertEqual(params, ["id": "parent", "turnId": "B"])
        XCTAssertEqual(store.selectedThreadId, "child")
    }

    @MainActor
    func testForkLoadsChildDraftWithoutSending() async throws {
        let transport = StubTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.selectedThreadId = "parent"
        store.draftPrompt = "Parent only"
        let focus = store.focusPromptTrigger
        await store.forkThread(id: "parent", turnId: "B")

        let params = await transport.forkParams
        XCTAssertEqual(params, ["id": "parent", "turnId": "B"])
        let methods = await transport.methods()
        XCTAssertEqual(methods.filter { $0.hasPrefix("threads.") && $0 != "threads.get" }, ["threads.fork", "threads.list"])
        XCTAssertTrue(methods.contains("threads.get"))
        XCTAssertEqual(store.selectedThreadId, "child")
        var child = try XCTUnwrap(store.selectedThread)
        XCTAssertEqual(child.turns.map(\.id), ["A", "B"])
        XCTAssertEqual(child.forkTurnId, "B")
        XCTAssertTrue(child.isForkDraft)
        XCTAssertEqual(store.draftPrompt, "")
        XCTAssertEqual(store.draftProvider, .claude)
        XCTAssertEqual(store.draftModel, "chosen")
        XCTAssertGreaterThan(store.focusPromptTrigger, focus)
        XCTAssertTrue(store.expandedSubagentParentIds.contains("parent"))
        let summary = try XCTUnwrap(store.threads.first { $0.id == "child" })
        XCTAssertEqual(summary.forkFrom, "parent")
        XCTAssertFalse(summary.isEmptyDraft)
        child.turns.append(TurnItem(id: "D", prompt: "D", sentAt: "now", events: [], status: "running"))
        XCTAssertFalse(child.isForkDraft)
        store.requestProviderChange(to: .codex)
        XCTAssertEqual(store.activeEditorProvider, .codex)
        XCTAssertNil(store.pendingConfirmation)
    }

    @MainActor
    func testStoppedQueueRemovalAndIncomingDraftKeepRecentTurns() async throws {
        let transport = ThreadSummaryTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        await transport.update(finishedTurnCount: 9, status: "stopped")
        await transport.setQueued(true)
        await store.refreshList()
        try await select("t", in: store)
        XCTAssertEqual(store.selectedThread?.effectiveQueuedCount, 1)
        await transport.setQueued(false)
        await store.refreshList()
        XCTAssertEqual(store.selectedThread?.effectiveQueuedCount, 0)
        await transport.setIncoming("new draft")
        store.openIncomingDraft(threadId: "t")
        for _ in 0..<100 where store.draftPrompt.isEmpty { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.draftPrompt, "new draft")
        XCTAssertEqual(store.selectedThread?.turns.count, 6)
        XCTAssertEqual(store.selectedThread?.hasEarlierTurns, true)
    }

    @MainActor
    func testDraftSavePreservesVisibleHistory() async throws {
        let transport = ThreadSummaryTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        await transport.update(finishedTurnCount: 11)
        await store.refreshList()
        try await select("t", in: store)
        store.draftPrompt = "Follow up"
        store.scheduleDraftSave()
        let saved = await store.flushPendingSave()
        XCTAssertTrue(saved)
        XCTAssertEqual(store.selectedThread?.turns.map(\.id), (5..<11).map(String.init))

        store.draftPrompt += " again"
        store.scheduleDraftSave()
        await store.loadEarlierTurns()
        let savedAgain = await store.flushPendingSave()
        XCTAssertTrue(savedAgain)
        XCTAssertEqual(store.selectedThread?.turns.map(\.id), (0..<11).map(String.init))
    }

    @MainActor
    func testRecentTurnsExpandAndIdleDetailsRefreshOnlyOnChange() async throws {
        let transport = ThreadSummaryTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        await transport.update(finishedTurnCount: 9)
        await store.refreshList()
        try await select("t", in: store)
        let recent = try XCTUnwrap(store.selectedThread)
        XCTAssertEqual(recent.turns.map(\.id), (3..<9).map(String.init))
        XCTAssertEqual(ThreadReadPosition(recent).turnCount, 9)
        await store.refreshList()
        try await Task.sleep(for: .milliseconds(2200))
        let reads = await transport.detailReads
        XCTAssertEqual(reads, 1)
        await transport.update(finishedTurnCount: 10)
        await store.refreshList()
        XCTAssertEqual(store.selectedThread?.turns.last?.id, "9")
        await store.loadEarlierTurns()
        XCTAssertEqual(store.selectedThread?.turns.map(\.id), (0..<10).map(String.init))
        XCTAssertEqual(store.selectedThread?.hasEarlierTurns, false)
    }

    @MainActor
    func testExpandedRefreshReadsOnlyOverlappingTurnsAndRejectsStaleHistory() async throws {
        let transport = ThreadSummaryTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        await transport.update(finishedTurnCount: 100)
        await store.refreshList()
        try await select("t", in: store)
        await store.loadEarlierTurns()
        store.selectedThread?.turns[99].status = "running"
        let before = await transport.returnedTurns
        await transport.update(finishedTurnCount: 101)
        await store.refreshSelectedDetail(id: "t")
        let after = await transport.returnedTurns
        XCTAssertEqual(after - before, 6)
        XCTAssertEqual(store.selectedThread?.turns.map(\.id), (0..<101).map(String.init))
        XCTAssertEqual(store.selectedThread?.turns[99].status, "completed")
        XCTAssertNil(store.selectedThread?.finishedTurnCount)

        store.selectedThread?.turns[0].prompt = "obsolete"
        store.selectedThread?.turns[98].id = "replaced"
        await store.refreshSelectedDetail(id: "t")
        XCTAssertEqual(store.selectedThread?.turns.first?.prompt, "prompt")
        XCTAssertEqual(store.selectedThread?.turns.count, 101)

        await transport.suspendNextDetail()
        let refresh = Task { await store.refreshSelectedDetail(id: "t") }
        for _ in 0..<100 {
            if await transport.isSuspended { break }
            try await Task.sleep(for: .milliseconds(10))
        }
        let suspended = await transport.isSuspended
        XCTAssertTrue(suspended)
        store.selectedThread?.title = "newer"
        await transport.resume()
        await refresh.value
        XCTAssertEqual(store.selectedThread?.title, "newer")
    }

    @MainActor
    func testUnreadRepliesUseFinishedTurnCountAndPersistReadPosition() async throws {
        let suite = "shiori.tests.unread.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let transport = ThreadSummaryTransport()
        let api = APIClient(transport: transport)
        let store = AppStore(defaults: defaults, api: api)

        await store.refreshList()
        let initial = try XCTUnwrap(store.threads.first)
        XCTAssertFalse(store.isThreadUnread(initial))

        // A turn that starts and finishes between list updates still becomes unread.
        await transport.update(finishedTurnCount: 2)
        await store.refreshList()
        let unread = try XCTUnwrap(store.threads.first)
        XCTAssertTrue(store.isThreadUnread(unread))
        let reopened = AppStore(defaults: defaults, api: api)
        await reopened.refreshList()
        XCTAssertTrue(reopened.isThreadUnread(try XCTUnwrap(reopened.threads.first)))

        // The selected detail can already include a new, unfinished turn.
        var detail = unread
        detail.finishedTurnCount = nil
        detail.turns = ["completed", "completed", "running"].enumerated().map { index, status in
            TurnItem(id: "turn-\(index)", prompt: "", sentAt: "now", events: [], status: status)
        }
        func metrics(distance: Int) -> ConversationScrollMetrics {
            ConversationScrollMetrics(
                distanceFromBottom: distance, scrollOffset: 800 - distance, viewportHeight: 400, tailHeight: 1200,
                position: ThreadReadPosition(detail), latestTurnID: detail.turns.last?.id
            )
        }
        let above = metrics(distance: 400)
        XCTAssertEqual(metrics(distance: 0).anchor(for: above.scrollOffset).y, 0.5)
        if let end = above.visibleEnd { reopened.markThreadRead(end) }
        XCTAssertTrue(reopened.isThreadUnread(unread))
        reopened.markThreadRead(try XCTUnwrap(metrics(distance: 0).visibleEnd))
        reopened.markThreadRead(ThreadReadPosition(initial))
        XCTAssertFalse(reopened.isThreadUnread(unread))

        let restored = AppStore(defaults: defaults, api: api)
        await transport.update(finishedTurnCount: 2, status: "running")
        await restored.refreshList()
        XCTAssertFalse(restored.isThreadUnread(try XCTUnwrap(restored.threads.first)))
        await transport.update(finishedTurnCount: 3, status: "error")
        await restored.refreshList()
        XCTAssertTrue(restored.isThreadUnread(try XCTUnwrap(restored.threads.first)))
    }

    @MainActor
    func testIncomingDraftKeepsReadingThreadUntilOpened() async throws {
        let transport = ExternalDraftTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        store.daemonConnected = true
        defer { store.shutdown() }
        await transport.setDraftVisible(false)
        await store.refreshList()
        store.selectThread("other", focusPrompt: false)
        for _ in 0..<100 where store.selectedThread == nil { try await Task.sleep(for: .milliseconds(10)) }

        await transport.setDraftVisible(true)
        await store.refreshList()
        XCTAssertEqual(store.selectedThreadId, "other")
        XCTAssertEqual(store.incomingDraftBanner?.id, "t")

        store.openIncomingDraft(threadId: "t")
        for _ in 0..<100 where store.selectedThread?.id != "t" { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.selectedThread?.id, "t")
        XCTAssertNil(store.incomingDraftBanner)
    }

    @MainActor
    func testExternallySentDraftClearsEditor() async throws {
        let transport = ExternalDraftTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        store.daemonConnected = true
        defer { store.shutdown() }
        await store.refreshList()
        store.selectThread("t", focusPrompt: false)
        for _ in 0..<100 where store.selectedThread == nil { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.draftPrompt, "first")

        await transport.sendExternally()
        await store.refreshList()
        XCTAssertEqual(store.selectedThread?.turns.first?.prompt, "first")
        XCTAssertNil(store.selectedThread?.draft)
        XCTAssertEqual(store.draftPrompt, "")
    }

    @MainActor
    func testExternalDraftSameTurnAndLocalEditingProtection() async throws {
        let transport = ExternalDraftTransport()
        let defaults = UserDefaults(suiteName: UUID().uuidString)!
        let store = AppStore(defaults: defaults, api: APIClient(transport: transport))
        store.daemonConnected = true
        defer { store.shutdown() }
        await store.refreshList()
        store.selectThread("t", focusPrompt: false)
        for _ in 0..<100 where store.selectedThread == nil { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.draftPrompt, "first")
        await transport.change(2, "external")
        await store.refreshList()
        for _ in 0..<100 where store.draftPrompt != "external" { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.draftPrompt, "external")
        store.draftPrompt = "local edit"
        store.scheduleDraftSave()
        await transport.change(3, "new external")
        await store.refreshList()
        XCTAssertEqual(store.draftPrompt, "local edit")
        XCTAssertEqual(store.selectedThread?.draftGeneration, 3)
        XCTAssertNil(store.incomingDraftBanner)
    }

    @MainActor
    func testReturningDuringLoadDoesNotReplayPromptFocus() async throws {
        let transport = ThreadSummaryTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.selectThread("t")
        for _ in 0..<100 where store.isSelectingThread { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertGreaterThan(store.focusPromptTrigger, 0)
        await transport.suspendNextDetail()
        store.selectThread("other")
        for _ in 0..<100 where !(await transport.isSuspended) { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.selectedThreadId, "other")
        XCTAssertFalse(store.canTypePrompt)
        store.selectThread("t", focusPrompt: false)
        await transport.resume()
        for _ in 0..<100 where store.isSelectingThread { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.focusPromptTrigger, 0)
        XCTAssertTrue(store.canTypePrompt)
        store.selectThread("t")
        XCTAssertGreaterThan(store.focusPromptTrigger, 0)
        store.isSending = true
        XCTAssertFalse(store.canTypePrompt)
        store.isSending = false
    }

    @MainActor
    func testExternalUpdateDoesNotStealSelectionAndSendingKeepsInput() async throws {
        let transport = ExternalDraftTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        store.daemonConnected = true
        defer { store.isSending = false; store.shutdown() }
        await store.refreshList()
        store.selectThread("other", focusPrompt: false)
        for _ in 0..<100 where store.selectedThread?.id != "other" { try await Task.sleep(for: .milliseconds(10)) }
        let focus = store.focusPromptTrigger
        await transport.change(2, "iphone")
        await store.refreshList()
        try await Task.sleep(for: .milliseconds(50))
        XCTAssertEqual(store.selectedThreadId, "other")
        XCTAssertEqual(store.focusPromptTrigger, focus)
        XCTAssertNil(store.incomingDraftBanner)
        store.selectThread("t", focusPrompt: false)
        for _ in 0..<100 where store.selectedThread?.id != "t" { try await Task.sleep(for: .milliseconds(10)) }
        store.draftPrompt = "sending local"
        store.isSending = true
        await transport.change(3, "new iphone")
        await store.refreshList()
        XCTAssertEqual(store.draftPrompt, "sending local")
        XCTAssertEqual(store.selectedThread?.draftGeneration, 3)
        XCTAssertNil(store.incomingDraftBanner)
    }

    @MainActor
    func testConflictedDraftSurvivesSwitchWithoutOverwritingRemote() async throws {
        let transport = ExternalDraftTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        store.daemonConnected = true
        defer { store.shutdown() }
        await store.refreshList()
        store.selectThread("t", focusPrompt: false)
        for _ in 0..<100 where store.selectedThread?.id != "t" { try await Task.sleep(for: .milliseconds(10)) }
        store.draftPrompt = "local"
        store.scheduleDraftSave()
        await transport.change(2, "iphone")
        let saved = await store.flushPendingSave()
        XCTAssertFalse(saved)
        store.selectThread("other", focusPrompt: false)
        for _ in 0..<100 where store.selectedThread?.id != "other" { try await Task.sleep(for: .milliseconds(10)) }
        store.selectThread("t", focusPrompt: false)
        for _ in 0..<100 where store.selectedThread?.id != "t" { try await Task.sleep(for: .milliseconds(10)) }
        try await Task.sleep(for: .milliseconds(600))
        XCTAssertEqual(store.draftPrompt, "local")
        let saves = await transport.saves()
        XCTAssertTrue(saves.isEmpty, "conflicted input must not be saved at the new generation")
        store.openIncomingDraft(threadId: "t")
        for _ in 0..<100 where store.draftPrompt != "iphone" { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.draftPrompt, "iphone")
        store.selectThread("other", focusPrompt: false)
        for _ in 0..<100 where store.selectedThread?.id != "other" { try await Task.sleep(for: .milliseconds(10)) }
        store.selectThread("t", focusPrompt: false)
        for _ in 0..<100 where store.selectedThread?.id != "t" { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.draftPrompt, "iphone")
    }

    @MainActor
    private func select(_ id: String, in store: AppStore) async throws {
        store.selectThread(id, focusPrompt: false)
        for _ in 0..<100 where store.isSelectingThread { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.selectedThread?.id, id)
    }

    @MainActor
    func testHiddenExhaustedQuotaKeepsDraftAndQueue() throws {
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!,
                             api: APIClient(transport: ExternalDraftTransport()))
        defer { store.shutdown() }
        var thread = ThreadItem(id: "t", title: "Example", provider: .codex, cwd: "/tmp",
                                createdAt: "", updatedAt: "", status: .idle)
        thread.queuedMessages = [QueuedMessage(id: "q", prompt: "Next")]
        store.selectedThread = thread
        store.selectedThreadId = thread.id
        store.draftPrompt = "Draft"
        store.hiddenQuotaTools = ["codex"]
        let rows = try JSONDecoder().decode([QuotaRow].self, from: Data(
            #"[{"tool":"codex","window":"5h","remaining":0}]"#.utf8))
        store.recordQuota(rows)
        XCTAssertNil(store.editorQuotaTool)
        XCTAssertEqual(store.editorLowQuota, 0)
        XCTAssertFalse(store.sendCurrentDraft())
        store.sendNextQueued()
        XCTAssertFalse(store.isSending)
        XCTAssertEqual(store.draftPrompt, "Draft")
        XCTAssertEqual(store.selectedThread?.queuedMessages, thread.queuedMessages)
    }

    @MainActor
    func testQueuedEditSurvivesReselectionWhileRunning() async throws {
        let transport = ExternalDraftTransport()
        await transport.sendExternally()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        try await select("t", in: store)
        store.draftPrompt = "typed"
        store.draftAttachments = [PromptAttachment(text: "existing")]
        store.scheduleDraftSave()
        let message = QueuedMessage(id: "q", prompt: "queued", attachments: [PromptAttachment(text: "file")])
        store.editQueuedMessage(message)
        for _ in 0..<100 where store.draftPrompt == "typed" { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.draftPrompt, "queued\n\ntyped")
        try await select("other", in: store)
        XCTAssertTrue(store.draftPrompt.isEmpty)
        try await select("t", in: store)
        XCTAssertEqual(store.draftPrompt, "queued\n\ntyped")
        XCTAssertEqual(store.draftAttachments, [PromptAttachment(text: "file"), PromptAttachment(text: "existing")])
        let saves = await transport.saves()
        XCTAssertTrue(saves.isEmpty)
    }

    @MainActor
    func testQueuedEditKeepsOriginalSessionWhenDetailFailsAfterSwitch() async throws {
        let transport = ExternalDraftTransport()
        await transport.sendExternally()
        await transport.delayDequeue()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        try await select("t", in: store)
        store.draftPrompt = "typed"
        store.scheduleDraftSave()
        let message = QueuedMessage(id: "q", prompt: "queued", attachments: [PromptAttachment(text: "file")])
        store.editQueuedMessage(message)
        try await select("other", in: store)
        await transport.releaseDequeue()
        for _ in 0..<100 where store.alertMessage == nil { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertNotNil(store.alertMessage)
        XCTAssertTrue(store.draftPrompt.isEmpty)
        XCTAssertTrue(store.draftAttachments.isEmpty)
        try await select("t", in: store)
        XCTAssertEqual(store.draftPrompt, "queued\n\ntyped")
        XCTAssertEqual(store.draftAttachments, message.attachments)

        store.draftPrompt += " again"
        store.scheduleDraftSave()
        try await select("other", in: store)
        try await select("t", in: store)
        XCTAssertEqual(store.draftPrompt, "queued\n\ntyped again")
        XCTAssertEqual(store.draftAttachments, message.attachments)
    }

    @MainActor
    private func finishWithPendingReply() async -> (AppStore, DelayedDraftSaveTransport) {
        let committed = expectation(description: "draft committed")
        let transport = DelayedDraftSaveTransport(firstSaveCommitted: committed, turnStarted: XCTestExpectation())
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        store.daemonConnected = true
        store.selectedThreadId = "t"
        store.selectedThread = ThreadItem(id: "t", title: "T", provider: .codex, cwd: "/tmp", createdAt: "now", updatedAt: "now", status: .running)
        store.draftPrompt = "follow-up"
        store.scheduleDraftSave()
        await store.refreshList()
        XCTAssertEqual(store.selectedThread?.status, .idle)
        await fulfillment(of: [committed], timeout: 2)
        return (store, transport)
    }

    @MainActor
    func testActiveDraftSavesOnlyAfterCompletionAndWaitsForReply() async {
        let (store, transport) = await finishWithPendingReply()
        defer { store.shutdown() }
        XCTAssertEqual(store.saveStateText, UIString.storeUnsaved.text(UILanguage.stored()))
        await transport.releaseFirstSaveReply()
        let saved = await store.flushPendingSave()
        XCTAssertTrue(saved)
        XCTAssertEqual(store.saveStateText, UIString.saved.text(UILanguage.stored()))
    }

    @MainActor
    func testActiveDraftShutdownWaitsForInFlightSave() async {
        let (store, transport) = await finishWithPendingReply()
        let reply = Task.detached {
            try? await Task.sleep(for: .milliseconds(100))
            await transport.releaseFirstSaveReply()
        }
        store.shutdown()
        await reply.value
        let closedDuringSave = await transport.closedDuringSave
        XCTAssertFalse(closedDuringSave)
    }

    @MainActor
    func testActiveDraftFinishesWhileAnotherSessionIsSelected() async throws {
        let transport = ExternalDraftTransport()
        await transport.sendExternally()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.daemonConnected = true
        try await select("t", in: store)
        store.draftPrompt = "follow-up"
        store.scheduleDraftSave()
        try await select("other", in: store)
        await transport.finish()
        await store.refreshList()
        let saves = await transport.saves()
        XCTAssertEqual(saves, ["follow-up"])
        XCTAssertEqual(store.selectedThread?.id, "other")
        XCTAssertTrue(store.draftPrompt.isEmpty)
    }

    @MainActor
    func testActiveDraftSurvivesStopAndImmediateShutdown() async throws {
        let transport = ExternalDraftTransport()
        await transport.sendExternally()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        store.daemonConnected = true
        try await select("t", in: store)
        store.draftPrompt = "follow-up"
        store.draftAttachments = [PromptAttachment(text: "file")]
        store.scheduleDraftSave()
        await store.stopThread(id: "t")
        XCTAssertEqual(store.selectedThread?.status, .stopped)
        store.shutdown()
        let drafts = await transport.savedDrafts
        XCTAssertEqual(drafts.map(\.prompt), ["follow-up"])
        XCTAssertEqual(drafts.first?.attachments, [PromptAttachment(text: "file")])
    }

    func testListSendsEmptyParamsObject() async throws {
        let transport = StubTransport()
        let threads = try await APIClient(transport: transport).listThreads()
        XCTAssertTrue(threads.isEmpty)
        let sentEmptyParams = await transport.sentEmptyParams()
        XCTAssertTrue(sentEmptyParams)
    }

    func testPairingQRCodeCarriesDaemonURI() async throws {
        let transport = StubTransport()
        let uri = try await APIClient(transport: transport).createRemotePairingURI()
        let image = try XCTUnwrap(makePairingQRCode(uri))
        let request = VNDetectBarcodesRequest()
        request.symbologies = [.qr]
        let bordered = CIImage(cgImage: image).transformed(by: CGAffineTransform(scaleX: 8, y: 8))
        let bounds = bordered.extent.insetBy(dx: -32, dy: -32)
        let background = CIImage(color: .white).cropped(to: bounds)
        try VNImageRequestHandler(ciImage: bordered.composited(over: background)).perform([request])
        XCTAssertEqual(request.results?.map(\.payloadStringValue), [testPairingURI])
        let methods = await transport.methods()
        XCTAssertEqual(methods, ["remote.pair"])
    }

    func testPairingWaitsForReplacementConfirmation() async throws {
        let transport = StubTransport(activeCode: true)
        let client = APIClient(transport: transport)
        do {
            _ = try await client.createRemotePairingURI()
            XCTFail("Expected replacement confirmation")
        } catch let replacement as APIClient.PairingReplacement {
            let uri = try await client.createRemotePairingURI(replacementToken: replacement.token)
            XCTAssertEqual(uri, testPairingURI)
        }
        let arguments = try await transport.arguments()
        XCTAssertEqual(try JSONDecoder().decode([[String: String]].self, from: arguments),
                       [["replacementToken": "check"], ["replacementToken": "current"]])
    }

    func testPairingRequiresExplicitEnableWhenDisabled() async throws {
        let transport = StubTransport(pairingDisabled: true)
        let client = APIClient(transport: transport)
        do {
            _ = try await client.createRemotePairingURI()
            XCTFail("The gateway must not be enabled without confirmation")
        } catch APIError.rpc(let code, _) {
            XCTAssertEqual(code, "remote_disabled")
        }
        let methods = await transport.methods()
        XCTAssertEqual(methods, ["remote.pair"])
    }

    func testHandoffRequestsBindTheTargetAndOnlySendReviewedFields() async throws {
        let transport = StubTransport()
        let client = APIClient(transport: transport)
        let target = PeerTarget(name: "desk", machineId: "remote", deviceId: "device", scope: .execute)
        let records = try await client.savedHandoffs(target)
        XCTAssertTrue(records.isEmpty)
        let preview = try await client.prepareHandoff(
            target, source: ThreadRef(machineId: "machine", threadId: "source"), snapshot: false, turns: 3,
            projectID: "p", provider: .codex, permissionMode: .sandboxReadOnly, instruction: "continue"
        )
        _ = try await client.targetHandoff(target, id: "request", action: .check)
        let receipt = try await client.targetHandoff(target, id: "request", action: .accept, reviewed: preview)
        _ = try await client.targetHandoff(target, id: "request", action: .send, reviewed: receipt)
        try await client.enableHandoffWrites()

        let arguments = try await transport.arguments()
        let params = try XCTUnwrap(JSONSerialization.jsonObject(with: arguments) as? [NSDictionary])
        guard params.count == 6 else { return XCTFail("Unexpected number of handoff calls") }
        let destination = ["name": "desk", "deviceId": "device"]
        XCTAssertEqual(params[0], destination as NSDictionary)
        XCTAssertEqual(params[1], ["name": "desk", "deviceId": "device", "sourceId": "source",
                                   "sourceMachineId": "machine", "projectId": "p", "provider": "codex",
                                   "permissionMode": "sandbox_read_only", "nextInstruction": "continue",
                                   "turns": 3, "snapshot": false] as NSDictionary)
        var expected: [String: Any] = ["name": "desk", "deviceId": "device", "handoffId": "request", "action": "check"]
        XCTAssertEqual(params[2], expected as NSDictionary)
        expected["action"] = "accept"
        expected["digest"] = "digest"
        XCTAssertEqual(params[3], expected as NSDictionary)
        expected["action"] = "send"
        expected["id"] = "child"
        expected["draftGeneration"] = 7
        XCTAssertEqual(params[4], expected as NSDictionary)
        XCTAssertEqual(params[5], ["action": "enable", "allReadersUpdated": true] as NSDictionary)
    }

    func testPairingFormKeepsUnconfirmedRunOnlyForOriginalDevice() throws {
        let decoder = JSONDecoder()
        let target = try decoder.decode(PeerTarget.self, from: Data(
            #"{"name":"target","machineId":"other","deviceId":"device","scope":"execute"}"#.utf8
        ))
        let replacement = try decoder.decode(PeerTarget.self, from: Data(
            #"{"name":"target","machineId":"other","deviceId":"replacement","scope":"execute"}"#.utf8
        ))
        var selection = TargetSelection()
        selection.select(target)
        selection.sessionID = "recover"
        selection.problem = "Check before retrying"
        selection.select(nil)
        selection.select(replacement)
        XCTAssertNil(selection.problem)
        XCTAssertTrue(selection.sessionID.isEmpty)
        selection.select(target)
        XCTAssertEqual(selection.sessionID, "recover")
        XCTAssertEqual(selection.problem, "Check before retrying")
        selection.problem = nil
        selection.select(nil)
        selection.select(target)
        XCTAssertNil(selection.problem)
    }

    func testHandoffReviewOnlyOffersTheNextExplicitStep() async throws {
        let decoder = JSONDecoder()
        func preview(_ state: String, more: [String: Any] = [:]) throws -> PeerHandoff {
            try decoder.decode(PeerHandoff.self, from: handoffFixture(state, more: more))
        }

        for state in ["preview", "missing", "pending"] {
            XCTAssertEqual(try preview(state).nextAction, .accept)
        }
        for state in ["unknown", "changed", "deleted", "sent", "accepted"] {
            XCTAssertNil(try preview(state).nextAction)
        }
        XCTAssertNil(try preview("accepted", more: ["id": "child", "draftGeneration": 0]).nextAction)
        let receipt = try preview("accepted", more: ["id": "child", "draftGeneration": 1])
        let target = try decoder.decode(PeerTarget.self, from: Data(
            #"{"name":"target","machineId":"other","deviceId":"device","scope":"execute"}"#.utf8
        ))
        let other = try decoder.decode(PeerTarget.self, from: Data(
            #"{"name":"target","machineId":"other","deviceId":"replacement","scope":"execute"}"#.utf8
        ))
        var selection = TargetSelection()
        selection.select(target)
        selection.unknown = true
        selection.recordHandoff(try preview("unknown", more: ["problem": "Check first"]))
        XCTAssertEqual(selection.checkRequired, "request")
        XCTAssertEqual(selection.review?.problem, "Check first")
        XCTAssertTrue(selection.unknown)
        XCTAssertEqual(selection.checkRequired, "request")
        selection.recordHandoff(receipt)
        XCTAssertNil(selection.checkRequired)
        XCTAssertTrue(selection.unknown)
        selection.recordHandoff(try preview("unknown"))
        selection.select(other)
        XCTAssertFalse(selection.unknown)
        XCTAssertNil(selection.checkRequired)
        XCTAssertNil(selection.review)
        selection.select(nil)
        XCTAssertFalse(selection.unknown)
        selection.select(target)
        XCTAssertTrue(selection.unknown)
        XCTAssertEqual(selection.checkRequired, "request")
        selection.recordHandoff(receipt)
        selection.select(other)
        selection.select(target)
        XCTAssertNil(selection.checkRequired)
        XCTAssertEqual(receipt.nextAction, .send)
        XCTAssertNil(try preview("accepted", more: ["id": "child", "draftGeneration": 1, "problem": "Check first"]).nextAction)
        let transport = StubTransport()
        let client = APIClient(transport: transport)
        do {
            _ = try await client.targetHandoff(target, id: "other request", action: .send, reviewed: receipt)
            XCTFail("Sent a different package")
        } catch {}
        let methods = await transport.methods()
        XCTAssertTrue(methods.isEmpty)
    }

    @MainActor
    func testPairingConfirmationEndsWhenSameNameReplacesRequest() throws {
        let work = PeerWork()
        let requests = try JSONDecoder().decode([PendingPairing].self, from: Data("""
        [{"id":"original","name":"iPhone","expiresAt":"soon"},{"id":"new","name":"iPhone","expiresAt":"later"}]
        """.utf8))
        work.confirm("Allow", "iPhone", pairingID: "original") { XCTFail("Approved a stale request") }
        work.updatePairingConfirmation(pending: [requests[0]], devices: [], language: .english)
        XCTAssertNotNil(work.confirmation)
        work.updatePairingConfirmation(pending: [requests[1]], devices: [], language: .english)
        XCTAssertNil(work.confirmation)
        XCTAssertEqual(work.error, UIString.peerRequestEnded.text(.english))
    }

    @MainActor
    func testExternalApprovalAndUnrelatedConfirmationDoNotReportInterruption() {
        let work = PeerWork()
        work.confirm("Allow", "Phone", pairingID: "id") {}
        work.updatePairingConfirmation(pending: [], devices: [RemoteDevice(id: "id", name: "Phone")], language: .english)
        XCTAssertNil(work.confirmation)
        XCTAssertNil(work.error)
        work.confirm("Revoke", "Phone") {}
        work.updatePairingConfirmation(pending: [], devices: [], language: .english)
        XCTAssertEqual(work.confirmation?.title, "Revoke")
        XCTAssertNil(work.error)
    }

    @MainActor
    func testStaleApprovalDoesNotEnableWrites() async throws {
        let work = PeerWork()
        let transport = StubTransport()
        let client = APIClient(transport: transport)
        for code in ["not_found", "conflict"] {
            do {
                try await work.approvePairing(id: code, client: client, enableWrites: true, language: .japanese)
                XCTFail("Approved a stale request")
            } catch {
                XCTAssertEqual(error.localizedDescription, UIString.peerRequestEnded.text(.japanese))
            }
        }
        try await work.approvePairing(id: "live", client: client, enableWrites: true, language: .english)
        let methods = await transport.methods()
        XCTAssertEqual(methods, ["remote.decide", "remote.decide", "remote.decide", "remote.handoffWrites"])
    }

    func testSharingApprovesOnlyTheSelectedRequestWithoutChangingProjectFlags() async throws {
        let transport = StubTransport()
        let client = APIClient(transport: transport)
        let status = try await client.deviceSharing("enable", machineName: "Desk")
        XCTAssertTrue(status.enabled)
        XCTAssertFalse(status.handoffWrites)
        try await client.approveSharing(id: "selected")
        try await client.denySharing(id: "other")
        let methods = await transport.methods()
        XCTAssertEqual(methods, ["remote.sharing", "remote.decide", "remote.decide"])
        let arguments = try await transport.arguments()
        let params = try XCTUnwrap(JSONSerialization.jsonObject(with: arguments) as? [NSDictionary])
        XCTAssertEqual(params, [
            ["action": "enable", "machineName": "Desk"] as NSDictionary,
            ["id": "selected", "approve": true, "scope": "full", "allProjects": true] as NSDictionary,
            ["id": "other", "approve": false] as NSDictionary,
        ])
    }

    @MainActor
    func testSwitchingMachinesReplacesChecksButNeverAnOutstandingReceipt() async {
        let connections = PeerConnections()
        let first = PeerTarget(name: "one", machineId: "a", deviceId: "one", scope: .full)
        let next = PeerTarget(name: "two", machineId: "b", deviceId: "two", scope: .full)
        connections.select(first) { XCTFail("Superseded check started") }
        connections.select(next) { connections.current.projectID = "second" }
        await connections.operations.task?.value
        XCTAssertEqual(connections.current.projectID, "second")
        connections.operations.start(awaitReceipt: true) { connections.current.sessionID = "receipt" }
        connections.select(first) { XCTFail("Switched while sending") }
        await connections.operations.task?.value
        XCTAssertEqual(connections.current.target, next)
        XCTAssertEqual(connections.current.sessionID, "receipt")
    }

    @MainActor
    func testOpeningRemoteSessionWaitsOnlyForConcurrentPull() async throws {
        let transport = StubTransport()
        let client = APIClient(transport: transport)
        let target = PeerTarget(name: "desk", machineId: "owner", deviceId: "device", scope: .full)
        var refreshes = 0
        try await syncRemoteSession(target, client: client) {
            refreshes += 1
            return refreshes == 2
        }
        XCTAssertEqual(refreshes, 2)
        let methods = await transport.methods()
        XCTAssertEqual(methods, ["sync.status", "sync.pull", "sync.status", "sync.status"])

        let stale = PeerTarget(name: "desk", machineId: "owner", deviceId: "old", scope: .full)
        do {
            try await syncRemoteSession(stale, client: client) { false }
            XCTFail("A changed registration must fail")
        } catch APIError.rpc("conflict", "Replaced") {}
    }

    @MainActor
    func testSessionDestinationsRequireDaemonAndSheetsAreExclusive() async throws {
        let transport = StubTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        let target = PeerTarget(name: "desk", machineId: "owner", deviceId: "device", scope: .full)
        store.peerConnections.targets = [target]
        XCTAssertTrue(store.sessionDestinations(for: nil).isEmpty)
        await store.refreshPeerTargets()
        let methods = await transport.methods()
        XCTAssertTrue(methods.isEmpty)
        store.daemonConnected = true
        let renamed = expectation(description: "A display-only rename invalidates the picker")
        withObservationTracking {
            _ = store.sessionDestinations(for: nil)
        } onChange: { renamed.fulfill() }
        await store.refreshPeerTargets()
        await fulfillment(of: [renamed], timeout: 1)
        XCTAssertEqual(store.sessionDestinations(for: nil).first?.displayName, "New name")
        let thread = ThreadItem(id: "t", title: "T", provider: .codex, cwd: "/tmp",
                                createdAt: "now", updatedAt: "now", status: .idle)
        store.createNewDraft()
        XCTAssertNil(store.handoffSheet)
        XCTAssertFalse(store.canStartSession)
        for _ in 0..<100 where !store.canStartSession { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertTrue(store.canStartSession)
        store.presentHandoff(thread, preferredMode: nil)
        XCTAssertNotNil(store.handoffSheet)
        XCTAssertFalse(store.canStartSession)
    }

    @MainActor
    func testOnlyImplicitNewDraftInheritsPeerDestination() async throws {
        let project = ProjectItem(id: "p", name: "Local", cwd: "/local")
        let target = PeerTarget(name: "desk", machineId: "owner", deviceId: "device", scope: .full)
        let locations: [(ProjectItem?, String?)] = [(project, nil), (nil, "/local"), (nil, nil)]
        for readOnly in [false, true] {
            for (explicitProject, cwd) in locations {
                let suite = UUID().uuidString
                let defaults = UserDefaults(suiteName: suite)!
                defer { defaults.removePersistentDomain(forName: suite) }
                let store = AppStore(defaults: defaults, api: APIClient(transport: StubTransport()))
                defer { store.shutdown() }
                store.daemonConnected = true
                store.peerConnections.targets = [target]
                store.selectedThreadId = "source"
                store.selectedThread = ThreadItem(id: "source", title: "", provider: .codex, cwd: "/remote",
                    createdAt: "now", updatedAt: "now", status: readOnly ? .idle : .draft,
                    ownerMachineId: readOnly ? target.machineId : "here", readOnly: readOnly)
                let destination = AppStore.PeerDraft(machine: target.machineId, device: target.deviceId,
                    project: readOnly ? "" : "remote", sourceSession: readOnly ? "source" : nil)
                if !readOnly { store.destinations["source"] = destination }

                store.createNewDraft(project: explicitProject, inCwd: cwd)
                for _ in 0..<100 where !store.canStartSession { try await Task.sleep(for: .milliseconds(10)) }
                XCTAssertEqual(store.selectedThread?.id, "t", store.alertMessage ?? "Draft did not open")
                XCTAssertEqual(store.remoteDraft, explicitProject == nil && cwd == nil ? destination : nil)
            }
        }
    }

    @MainActor
    func testRemoteSendReportsDraftSaveFailureAndKeepsPrompt() async throws {
        let transport = ExternalDraftTransport()
        let suite = UUID().uuidString
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = AppStore(defaults: defaults, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.daemonConnected = true
        try await select("t", in: store)
        store.selectedThread?.status = .draft
        store.peerConnections.targets = [.init(name: "desk", machineId: "owner", deviceId: "device", scope: .full)]
        store.destinations["t"] = .init(machine: "owner", device: "device", project: "p", cwd: "/remote")
        store.peerCheck = try JSONDecoder().decode(PeerCheck.self, from: Data("""
        {"machineId":"owner","scope":"full","projects":[{"id":"p","name":"P","cwd":"/remote"}]}
        """.utf8))
        store.draftPrompt = "keep this"
        await transport.failNextSave()
        store.scheduleDraftSave()
        // The next confirmation also has to notice an outstanding failed autosave.
        for _ in 0..<2 {
            store.alertMessage = nil
            XCTAssertTrue(store.sendCurrentDraft())
            let confirmation = try XCTUnwrap(store.remoteConfirmation)
            store.remoteConfirmation = nil
            confirmation.action()
            for _ in 0..<100 where store.isSending { try await Task.sleep(for: .milliseconds(10)) }
            XCTAssertFalse(store.isSending)
            XCTAssertEqual(store.alertMessage, UIString.peerDraftNotSent.text(.stored()) + "\nSave failed")
            XCTAssertEqual(store.draftPrompt, "keep this")
            XCTAssertNil(store.remoteReceipt.target)
            XCTAssertTrue(store.sentModels.isEmpty)
        }
    }

    @MainActor
    func testDraftDestinationRequiresTheOriginalRegistrationAndProject() throws {
        let suite = UUID().uuidString
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let draft = ThreadItem(id: "d", title: "", provider: .codex, cwd: "/local",
                               createdAt: "now", updatedAt: "now", status: .draft)
        let destination = AppStore.PeerDraft(machine: "owner", device: "first", project: "p", cwd: "/remote")
        AppStore(defaults: defaults).destinations[draft.id] = destination
        let store = AppStore(defaults: defaults)
        store.selectedThreadId = draft.id
        store.selectedThread = draft
        XCTAssertEqual(store.remoteDraft, destination)
        XCTAssertFalse(store.canSendToDestination)
        store.daemonConnected = true
        store.peerConnections.targets = [.init(name: "pc", machineId: "owner", deviceId: "first", scope: .full)]
        XCTAssertFalse(store.canSendToDestination)
        store.peerCheck = try JSONDecoder().decode(PeerCheck.self, from: Data("""
        {"machineId":"owner","scope":"full","projects":[{"id":"p","name":"P","cwd":"/remote"}]}
        """.utf8))
        XCTAssertTrue(store.canSendToDestination)
        store.peerConnections.targets = [.init(name: "pc", machineId: "owner", deviceId: "new", scope: .full)]
        XCTAssertFalse(store.canSendToDestination)
        store.selectedThread?.rewindTurnId = "rewind"
        XCTAssertNil(store.remoteDraft)
    }

    func testMachinePrefixIsASCIIAndIndependentOfDisplayName() {
        XCTAssertEqual(machinePrefix("", name: "◆開発A2"), "a")
        XCTAssertEqual(machinePrefix("X1", name: "開発"), "x1")
        for invalid in ["", "A2A", "１", "Å", "#", " "] {
            XCTAssertNil(machinePrefix(invalid, name: "開発"))
        }
    }

    @MainActor
    func testRecentModelSearchIncludesUnsentModelsAndPrioritizesRecentChoices() {
        let suite = UUID().uuidString
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = AppStore(defaults: defaults)
        store.hiddenProviders = [ProviderKind.pi.rawValue]
        store.modelCatalog = ModelCatalog(codex: [.init(id: "shared", label: "Example")],
            pi: [.init(id: "shared-hidden", label: "Example")], agy: [],
            claude: [.init(id: "shared", label: "Example"), .init(id: "other", label: "Example Two")])
        let picker = ComposerModelPicker(store: store, language: .english, focusedField: nil, openTrigger: 0, disabled: false)
        XCTAssertTrue(picker.rows(tab: nil, query: "").isEmpty)
        XCTAssertEqual(Set(picker.rows(tab: nil, query: " SHARED ").map(\.id)), ["codex:shared", "claude:shared"])
        store.recordSentModel(.init(provider: .claude, model: "other", effort: .high))
        XCTAssertEqual(picker.rows(tab: nil, query: "").map(\.id), ["claude:other"])
        let matches = picker.rows(tab: nil, query: "example").map(\.id)
        XCTAssertEqual(matches.first, "claude:other")
        XCTAssertEqual(matches.count, 3)
        XCTAssertEqual(Set(matches), ["claude:other", "claude:shared", "codex:shared"])
        XCTAssertEqual(picker.rows(tab: .codex, query: "example").map(\.id), ["codex:shared"])
        XCTAssertTrue(store.draftModel.isEmpty)
        XCTAssertNil(store.lastModelSettings)
    }

    @MainActor
    func testRecentChoicesUseSendOrderAndRememberEffortAcrossProviders() {
        let suite = UUID().uuidString
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = AppStore(defaults: defaults)
        store.recordLastModelSettings(provider: .codex, model: "only-picked", effort: .low, fast: false)
        XCTAssertTrue(store.sentModels.isEmpty)
        for index in 0..<11 {
            store.recordSentModel(LastModelSettings(provider: .codex, model: "model-\(index)"))
        }
        store.recordSentModel(LastModelSettings(provider: .claude, model: "model-9", effort: .low))
        store.recordSentModel(LastModelSettings(provider: .codex, model: "model-9", effort: .high, fast: true))
        let restored = AppStore(defaults: defaults)
        XCTAssertEqual(restored.sentModels.count, 10)
        XCTAssertEqual(restored.sentModels.prefix(3).map(\.provider), [.codex, .claude, .codex])
        XCTAssertEqual(restored.sentModels.prefix(3).map(\.model), ["model-9", "model-9", "model-10"])
        XCTAssertEqual(restored.sentModels.filter { $0.provider == .codex && $0.model == "model-9" }.count, 1)
        XCTAssertEqual(restored.modelChoice(.codex, "model-9").effort, .high)
        restored.modelCatalog = ModelCatalog(codex: [.init(id: "model-9", label: "Test", efforts: [.low, .high])],
                                             pi: [], agy: [])
        let choice = restored.modelChoice(.codex, "model-9")
        XCTAssertEqual(choice.effort, .high)
        XCTAssertTrue(choice.fast)
        XCTAssertTrue(restored.draftModel.isEmpty)
    }

    func testDefaultMachineNameFitsDeviceRegistration() {
        XCTAssertEqual(defaultMachineName("  Desk\u{0}\u{200b}\n "), "Desk")
        XCTAssertEqual(defaultMachineName("\u{feff} \t"), "Mac")
        XCTAssertEqual(defaultMachineName(""), "Mac")
        XCTAssertEqual(defaultMachineName(String(repeating: "栞", count: 50)), String(repeating: "栞", count: 42))
    }

    @MainActor
    func testMachineNameIsOnlyADisplayLabel() throws {
        let connections = PeerConnections()
        XCTAssertTrue(connections.destinations(for: nil).isEmpty)
        let target = PeerTarget(name: "peer-1", machineId: "owner", deviceId: "device", scope: .full)
        var renamed = target
        renamed.machineName = "Office Mac"
        XCTAssertEqual(renamed, target)
        XCTAssertEqual(renamed.displayName, "Office Mac")
        connections.targets = [renamed]
        XCTAssertEqual(connections.destinations(for: nil).map(\.name), ["peer-1"])
        var other = PeerTarget(name: "peer-2", machineId: "second", deviceId: "another", scope: .full)
        other.machineName = renamed.machineName
        connections.targets.append(other)
        XCTAssertEqual(connections.label(renamed), "Office Mac · owner")
        XCTAssertEqual(connections.label(other), "Office Mac · second")
        XCTAssertEqual(PeerTab.allCases.map { $0.title.text(.japanese) }, ["このMacを共有", "他のマシンを使う", "iPhone通知"])
        XCTAssertEqual(TargetSelection().mode, .inherit)
    }

    func testPeerRunKeepsDraftIDWhenSentIsAbsent() throws {
        let run = try JSONDecoder().decode(PeerRun.self, from: Data(#"{"id":"child","problem":"lost reply"}"#.utf8))
        XCTAssertFalse(run.sent)
        XCTAssertEqual(run.id, "child")
    }

    func testSaveUsesMutationGenerationAndSendsExpectedGeneration() async throws {
        let transport = StubTransport()
        let client = APIClient(transport: transport)
        let draft = DraftPayload(prompt: "hello", provider: .codex, model: nil)
        let saved = try await client.saveDraft(id: "t", draft: draft, cwd: nil, expectedDraftGeneration: 6)
        XCTAssertEqual(saved.draftGeneration, 7)
        let expected = await transport.savedGeneration()
        XCTAssertEqual(expected, 6)
    }

    @MainActor
    func testSendConflictExplainsApprovalRecoveryAndKeepsDraft() async throws {
        let transport = ExternalDraftTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.daemonConnected = true
        try await select("t", in: store)
        await transport.requireApprovalReview()
        store.draftPrompt = "retry"
        XCTAssertTrue(store.sendCurrentDraft())
        for _ in 0..<100 where store.isSending { try await Task.sleep(for: .milliseconds(10)) }
        let language = UILanguage.stored()
        let message = try XCTUnwrap(store.alertMessage)
        XCTAssertTrue(message.contains(UIString.approvalReview.text(language)))
        XCTAssertTrue(message.contains(UIString.approvalConfirmAction.text(language)))
        XCTAssertEqual(store.draftPrompt, "retry")
    }

    @MainActor
    func testFailedSendKeepsCommittedDraftSaved() async throws {
        let transport = ExternalDraftTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.daemonConnected = true
        try await select("t", in: store)
        store.draftPrompt = "keep this"
        store.scheduleDraftSave()
        XCTAssertTrue(store.sendCurrentDraft())
        for _ in 0..<100 where store.isSending { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.alertMessage, "Send failed")
        XCTAssertEqual(store.draftPrompt, "keep this")
        XCTAssertEqual(store.saveStateText, UIString.saved.text(UILanguage.stored()))
        let saves = await transport.saves()
        XCTAssertEqual(saves, ["keep this"])
    }

    @MainActor
    func testQueuedMessageIsNotRestoredWhenOnlyTheDetailReadFails() async throws {
        let transport = ExternalDraftTransport()
        await transport.sendExternally()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.daemonConnected = true
        try await select("t", in: store)
        store.draftPrompt = "queue this"
        store.scheduleDraftSave()
        XCTAssertTrue(store.sendCurrentDraft())
        XCTAssertEqual(store.outgoingDraft?.draft.prompt, "queue this")
        XCTAssertTrue(store.draftPrompt.isEmpty)
        store.draftPrompt = "next"
        store.scheduleDraftSave()
        for _ in 0..<100 where store.isSending { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertNil(store.outgoingDraft)
        XCTAssertEqual(store.alertMessage, UIString.storeSentFetchFailed.text(UILanguage.stored()))
        try await select("other", in: store)
        try await select("t", in: store)
        XCTAssertEqual(store.draftPrompt, "next")
    }

    @MainActor
    func testQueuedMessageIsNotRestoredIfStartingItFails() async throws {
        let transport = ExternalDraftTransport()
        await transport.sendExternally()
        await transport.failQueueStart()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        try await select("t", in: store)
        store.draftPrompt = "already queued"
        XCTAssertTrue(store.sendCurrentDraft())
        store.draftPrompt = "next"
        for _ in 0..<100 where store.isSending { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.alertMessage, "Cannot start queued turn")
        XCTAssertEqual(store.draftPrompt, "next")
    }

    @MainActor
    func testRetryAfterLocalSaveFailureIncludesEditsMadeDuringSend() async throws {
        let transport = ExternalDraftTransport()
        await transport.failNextSave()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        try await select("t", in: store)
        store.draftPrompt = "first"
        XCTAssertTrue(store.sendCurrentDraft())
        store.draftPrompt = "second"
        store.draftAttachments = [PromptAttachment(text: "file")]
        try await select("other", in: store)
        let saved = await transport.savedDrafts
        XCTAssertEqual(saved.map(\.prompt), ["first\n\nsecond"])
        XCTAssertEqual(saved.first?.attachments?.first?.text, "file")
        try await select("t", in: store)
        XCTAssertEqual(store.draftPrompt, "first\n\nsecond")
    }

    @MainActor
    func testFailedSendRestoresBothMessagesAndAttachments() async throws {
        let transport = ExternalDraftTransport()
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.daemonConnected = true
        try await select("t", in: store)
        store.draftAttachments = [PromptAttachment(text: "first file")]
        XCTAssertTrue(store.sendCurrentDraft(recalledPrompt: "recalled"))
        store.draftPrompt = "next"
        store.draftAttachments = [PromptAttachment(text: "second file")]
        store.scheduleDraftSave()
        for _ in 0..<100 where store.isSending { try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertEqual(store.alertMessage, "Send failed")
        XCTAssertEqual(store.draftPrompt, "recalled\n\nnext")
        XCTAssertEqual(store.draftAttachments.compactMap(\.text), ["first file", "second file"])
        XCTAssertEqual(store.saveStateText, UIString.storeUnsaved.text(UILanguage.stored()))
        try await select("other", in: store)
        try await select("t", in: store)
        XCTAssertEqual(store.draftPrompt, "recalled\n\nnext")
        let saves = await transport.saves()
        XCTAssertEqual(saves, ["recalled"])
    }

    @MainActor
    func testSendWaitsForCommittedAutosaveAndSendsLatestEdit() async {
        let firstSaveCommitted = expectation(description: "autosave committed before the reply")
        let turnStarted = expectation(description: "latest draft sent")
        let transport = DelayedDraftSaveTransport(firstSaveCommitted: firstSaveCommitted, turnStarted: turnStarted)
        let suite = UUID().uuidString
        let defaults = UserDefaults(suiteName: suite)!
        let store = AppStore(defaults: defaults, api: APIClient(transport: transport))
        defer {
            store.shutdown()
            defaults.removePersistentDomain(forName: suite)
        }
        store.daemonConnected = true
        store.selectedThreadId = "t"
        store.selectedThread = ThreadItem(id: "t", title: "T", provider: .codex, cwd: "/tmp", createdAt: "now", updatedAt: "now", status: .idle)
        store.draftPrompt = "autosaved text"
        store.scheduleDraftSave(immediate: true)
        await fulfillment(of: [firstSaveCommitted], timeout: 2)

        store.draftPrompt = "latest text"
        store.draftAttachments = [PromptAttachment(text: "first file")]
        XCTAssertTrue(store.sendCurrentDraft())
        XCTAssertEqual(store.draftPrompt, "")
        XCTAssertTrue(store.draftAttachments.isEmpty)
        store.draftPrompt = "next message"
        store.draftAttachments = [PromptAttachment(text: "second file")]
        store.scheduleDraftSave()
        XCTAssertFalse(store.sendCurrentDraft())
        await transport.releaseFirstSaveReply()
        await fulfillment(of: [turnStarted], timeout: 2)
        for _ in 0..<100 where store.isSending { try? await Task.sleep(for: .milliseconds(10)) }
        XCTAssertFalse(store.isSending)
        XCTAssertEqual(store.draftPrompt, "next message")
        XCTAssertEqual(store.draftAttachments, [PromptAttachment(text: "second file")])
        let sentPrompts = await transport.sentPrompts
        XCTAssertEqual(sentPrompts, ["latest text"])
        let reads = await transport.detailReadsBeforeSend
        XCTAssertEqual(reads, 1, "Only the in-flight autosave should fetch details before send")
    }

    func testMobileDetailsPreservesAttachmentMetadata() throws {
        let json = #"{"id":"t","title":"T","provider":"codex","updatedAt":"now","status":"waiting_permission","draftGeneration":2,"executionOwner":"daemon","canStop":true,"draft":{"prompt":"p","provider":"codex","model":null,"attachments":[{"type":"image","size":12}]},"turns":[{"id":"turn","prompt":"p","sentAt":"now","status":"running","events":[{"type":"permission","requestId":"full-id","options":[{"optionId":"allow","name":"Allow"}]}],"attachments":[{"type":"text","size":3}],"truncated":true}],"truncated":true}"#
        let detail = try JSONDecoder().decode(MobileThreadDetails.self, from: Data(json.utf8))
        XCTAssertEqual(detail.draft?.attachments?.first?.size, 12)
        XCTAssertEqual(detail.turns.first?.events.first?.requestId, "full-id")
        XCTAssertEqual(detail.turns.first?.attachments?.first?.type, "text")
        XCTAssertEqual(detail.truncated, true)
    }
}

private actor RewindTransport: TestRPCTransport {
    private(set) var calls: [String] = []
    private var generation = 0
    private var pending = false
    private var prior = ""

    func call(method: String, params: Data) async throws -> Data {
        let params = try JSONSerialization.jsonObject(with: params) as! [String: Any]
        var result: [String: Any] = ["id": "t"]
        if method.hasPrefix("threads.") {
            calls.append(method)
            XCTAssertEqual(params["id"] as? String, "t")
        }
        switch method {
        case "threads.saveDraft", "threads.rewind", "threads.undoRewind":
            XCTAssertEqual(params["expectedDraftGeneration"] as? Int, generation)
            generation += 1
            result["draftGeneration"] = generation
            if method == "threads.saveDraft" {
                prior = (params["draft"] as! [String: Any])["prompt"] as! String
            } else if method == "threads.rewind" {
                XCTAssertEqual(params["turnId"] as? String, "A")
                XCTAssertEqual(params["lastTurnId"] as? String, "B")
                pending = true
            } else {
                pending = false
            }
        case "threads.get":
            result = ["id": "t", "title": "Test", "status": "idle", "updatedAt": "now",
                      "provider": "codex", "providerSessionId": "session", "draftGeneration": generation]
            if pending {
                result["rewindTurnId"] = "A"
                result["draft"] = ["prompt": "First", "provider": "codex", "model": "chosen",
                                   "attachments": [["text": "file"]]] as [String: Any]
            } else {
                result["draft"] = ["prompt": prior, "provider": "codex", "model": "chosen"]
                result["turns"] = ["A", "B"].map {
                    ["id": $0, "prompt": $0, "status": "completed", "sentAt": "now", "events": []] as [String: Any]
                }
            }
        default: break
        }
        return try JSONSerialization.data(withJSONObject: result)
    }

    func close() {}
}

extension SharedTransportTests {
    @MainActor
    func testRewindFirstPromptAndUndoFlushDraftWithoutSending() async throws {
        let transport = RewindTransport()
        let api = APIClient(transport: transport)
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: api)
        defer { store.shutdown() }
        store.daemonConnected = true
        var thread = try await api.getThread(id: "t")
        store.selectedThreadId = thread.id
        store.selectedThread = thread
        store.threads = [thread]
        store.draftPrompt = "Unsent"
        store.scheduleDraftSave()
        let focus = store.focusPromptTrigger
        await store.changeRewind(in: thread, to: "A")
        let rewound = try XCTUnwrap(store.selectedThread)
        XCTAssertTrue(rewound.turns.isEmpty)
        XCTAssertEqual(store.threads.first?.rewindTurnId, "A")
        XCTAssertFalse(rewound.canRewind)
        XCTAssertTrue(rewound.canChangeRewind)
        XCTAssertEqual(store.draftPrompt, "First")
        XCTAssertEqual(store.draftAttachments, [PromptAttachment(text: "file")])
        XCTAssertEqual(store.draftModel, "chosen")
        XCTAssertFalse(needsProviderSwitchWarning(thread: rewound, from: .codex, to: .claude))
        XCTAssertGreaterThan(store.focusPromptTrigger, focus)
        await store.changeRewind(in: rewound, to: nil)
        XCTAssertEqual(store.selectedThread?.turns.map(\.id), ["A", "B"])
        XCTAssertNil(store.selectedThread?.rewindTurnId)
        XCTAssertEqual(store.draftPrompt, "Unsent")
        XCTAssertTrue(store.draftAttachments.isEmpty)
        let calls = await transport.calls
        XCTAssertEqual(calls, ["threads.get", "threads.saveDraft", "threads.get", "threads.rewind",
                               "threads.get", "threads.undoRewind", "threads.get"])

        XCTAssertTrue(thread.canRewind)
        thread.status = .running
        XCTAssertFalse(thread.canRewind)
        thread.status = .idle
        thread.queuedCount = 1
        XCTAssertFalse(thread.canRewind)
        thread.queuedCount = 0
        thread.readOnly = true
        XCTAssertFalse(thread.canRewind)
        thread.readOnly = false
        thread.archivedAt = "now"
        XCTAssertFalse(thread.canRewind)
        thread.archivedAt = nil
        thread.forkFrom = "parent"
        thread.forkTurnId = "B"
        XCTAssertFalse(thread.canRewind)
    }
}
