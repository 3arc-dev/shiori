import Darwin
import Foundation
import XCTest
import ShioriCore
import Vision
@testable import ShioriApp

private let testPairingURI = "shiori-pair://v1?url=https%3A%2F%2F100.64.0.1%3A4318&pin=TEST-PIN&code=TEST-CODE"

private actor StubTransport: RPCTransport {
    var requests: [[String: Any]] = []
    private(set) var forkParams: [String: String]?
    let pairingDisabled: Bool
    init(pairingDisabled: Bool = false) { self.pairingDisabled = pairingDisabled }

    func send(requestBody: Data) async throws -> Data {
        let request = try JSONSerialization.jsonObject(with: requestBody) as! [String: Any]
        requests.append(request)
        let id = request["id"]!
        let method = request["method"] as! String
        let result: Any
        if method == "threads.fork" {
            forkParams = request["params"] as? [String: String]
            result = ["id": "child"]
        } else if method == "threads.get", (request["params"] as? [String: String])?["id"] == "parent" {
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
            return try JSONSerialization.data(withJSONObject: [
                "v": 1, "id": id, "error": ["code": "remote_disabled", "message": "disabled"]
            ])
        } else if method == "remote.pair" || method == "remote.enableAndPair" {
            result = ["uri": testPairingURI]
        } else if method == "threads.saveDraft" {
            result = ["id": "t", "draftGeneration": 7]
        } else {
            result = ["id": "t", "title": "T", "provider": "codex", "updatedAt": "now", "status": "draft", "draftGeneration": 9, "turns": []]
        }
        return try JSONSerialization.data(withJSONObject: ["v": 1, "id": id, "result": result])
    }
    func close() {}
    func savedGeneration() -> UInt64? { (requests.first?["params"] as? [String: Any])?["expectedDraftGeneration"] as? UInt64 }
    func sentEmptyParams() -> Bool { (requests.first?["params"] as? [String: Any])?.isEmpty == true }
    func methods() -> [String] { requests.compactMap { $0["method"] as? String } }
}

private actor ThreadSummaryTransport: RPCTransport {
    private(set) var detailReads = 0
    private var finishedTurnCount = 1
    private var status = "idle"

    func update(finishedTurnCount: Int, status: String = "idle") {
        self.finishedTurnCount = finishedTurnCount
        self.status = status
    }

    func send(requestBody: Data) async throws -> Data {
        let request = try JSONSerialization.jsonObject(with: requestBody) as! [String: Any]
        var thread: [String: Any] = [
            "id": "t", "title": "T", "provider": "codex", "status": status,
            "updatedAt": "now", "finishedTurnCount": finishedTurnCount,
        ]
        if request["method"] as? String == "threads.get" {
            detailReads += 1
            let limit = (request["params"] as? [String: Any])?["turnLimit"] as? Int ?? finishedTurnCount
            thread["turns"] = (0..<finishedTurnCount).suffix(limit).map { index -> [String: Any] in
                ["id": String(index), "prompt": "prompt", "sentAt": "now", "events": [], "status": "completed"]
            }
            if limit >= finishedTurnCount { thread["finishedTurnCount"] = nil }
            return try JSONSerialization.data(withJSONObject: ["v": 1, "id": request["id"]!, "result": thread])
        }
        return try JSONSerialization.data(withJSONObject: ["v": 1, "id": request["id"]!, "result": [thread]])
    }

    func close() {}
}

actor DelayedDraftSaveTransport: RPCTransport {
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

    func send(requestBody: Data) async throws -> Data {
        let request = try JSONSerialization.jsonObject(with: requestBody) as! [String: Any]
        let params = request["params"] as! [String: Any]
        var response: [String: Any] = ["v": 1, "id": request["id"]!]
        switch request["method"] as! String {
        case "threads.saveDraft":
            if params["expectedDraftGeneration"] as? UInt64 == generation {
                generation += 1
                prompt = (params["draft"] as? [String: Any])?["prompt"] as? String
                response["result"] = ["id": "t", "draftGeneration": generation]
                if generation == 1 {
                    await withCheckedContinuation { continuation in
                        firstSaveReply = continuation
                        firstSaveCommitted.fulfill()
                    }
                }
            } else {
                response["error"] = ["code": "conflict", "message": "Draft generation mismatch"]
            }
        case "threads.send":
            if params["draftGeneration"] as? UInt64 == generation, let prompt {
                sentPrompts.append(prompt)
                response["result"] = ["id": "t", "turnId": "turn"]
                turnStarted.fulfill()
            } else {
                response["error"] = ["code": "conflict", "message": "Draft generation mismatch"]
            }
        default:
            if request["method"] as? String == "threads.get", sentPrompts.isEmpty {
                detailReadsBeforeSend += 1
            }
            let thread: [String: Any] = ["id": "t", "title": "T", "provider": "codex", "cwd": "/tmp", "createdAt": "now", "updatedAt": "now", "status": "idle", "draftGeneration": generation, "turns": []]
            response["result"] = request["method"] as? String == "threads.get" ? thread : [thread]
        }
        return try JSONSerialization.data(withJSONObject: response)
    }
}

private actor ExternalDraftTransport: RPCTransport {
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
    func send(requestBody: Data) async throws -> Data {
        let request = try JSONSerialization.jsonObject(with: requestBody) as! [String: Any]
        let method = request["method"] as! String
        let params = request["params"] as? [String: Any] ?? [:]
        if method == "threads.enqueue" {
            var result = ["id": "t", "messageId": "q"]
            result["startError"] = startError
            if startError == nil { detailFailures = 1 }
            return try JSONSerialization.data(withJSONObject: ["v": 1, "id": request["id"]!, "result": result])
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
                return try JSONSerialization.data(withJSONObject: ["v": 1, "id": request["id"]!, "error": ["code": "conflict", "message": "conflict"]])
            }
            prompt = (params["draft"] as? [String: Any])?["prompt"] as? String ?? ""
            let data = try JSONSerialization.data(withJSONObject: params["draft"]!)
            savedDrafts.append(try JSONDecoder().decode(DraftPayload.self, from: data))
            generation += 1
            return try JSONSerialization.data(withJSONObject: ["v": 1, "id": request["id"]!, "result": ["id": "t", "draftGeneration": generation]])
        }
        if method == "threads.get", params["id"] as? String == "other" {
            return try JSONSerialization.data(withJSONObject: ["v": 1, "id": request["id"]!, "result": ["id": "other", "title": "Other", "provider": "codex", "updatedAt": "now", "status": "idle", "turns": []]])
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
        return try JSONSerialization.data(withJSONObject: ["v": 1, "id": request["id"]!, "result": result])
    }
}

private actor PermissionTransport: RPCTransport {
    private var thread: ThreadItem
    private(set) var answers: [String] = []
    private var delayed: CheckedContinuation<Void, Never>?
    var isDelayed: Bool { delayed != nil }
    func resume() { delayed?.resume(); delayed = nil }
    private var delayFirstGet: Bool

    init(_ thread: ThreadItem, delayFirstGet: Bool = false) {
        self.thread = thread
        self.delayFirstGet = delayFirstGet
    }

    func send(requestBody: Data) async throws -> Data {
        let request = try JSONSerialization.jsonObject(with: requestBody) as! [String: Any]
        let result: Any
        switch request["method"] as? String {
        case "threads.answerPermission":
            let params = request["params"] as! [String: String]
            let option = params["optionId"]!
            answers.append(option)
            let index = thread.turns[0].events.firstIndex { $0.requestId == params["requestId"] }!
            thread.turns[0].events[index].decision = option
            thread.updatedAt = "revision-\(answers.count)"
            if extractPendingPermissionRequests(from: thread).isEmpty { thread.status = .running }
            result = ["id": thread.id]
        case "threads.get":
            let data = try JSONEncoder().encode(thread)
            if delayFirstGet {
                delayFirstGet = false
                await withCheckedContinuation { delayed = $0 }
            }
            result = try JSONSerialization.jsonObject(with: data)
        case "threads.list":
            result = try JSONSerialization.jsonObject(with: JSONEncoder().encode([thread]))
        default: throw APIError.invalidResponse("Unexpected method")
        }
        return try JSONSerialization.data(withJSONObject: ["v": 1, "id": request["id"]!, "result": result])
    }
    func close() {}
}

final class SharedTransportTests: XCTestCase {
    private func permissionThread() -> ThreadItem {
        let options = [PermissionOption(optionId: "yes", name: "Allow", kind: "allow_once"),
                       PermissionOption(optionId: "no", name: "Reject", kind: "reject_once")]
        let events = ["first", "second"].map { AgentEventItem(type: "permission", requestId: $0, options: options) }
        let turn = TurnItem(id: "turn", prompt: "Review", sentAt: "now", events: events, status: "running")
        return ThreadItem(id: "t", title: "Review", provider: .codex, cwd: "/tmp", createdAt: "now",
                          updatedAt: "initial", status: .waitingPermission, turns: [turn])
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
                distanceFromBottom: distance, scrollOffset: 800 - distance, tailHeight: 1200,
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

    func testPairingEnablesRemoteWhenDisabled() async throws {
        let transport = StubTransport(pairingDisabled: true)
        let uri = try await APIClient(transport: transport).createRemotePairingURI()
        XCTAssertEqual(uri, testPairingURI)
        let methods = await transport.methods()
        XCTAssertEqual(methods, ["remote.pair", "remote.enableAndPair"])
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

    func testSocketRoutesByTopLevelIDAndPreservesFrame() async throws {
        for json in [
            #"{"result":{"events":[{"id":7}]},"id":42}"#,
            #"{"id":42,"error":{"message":"failed"}}"#,
            #"{"result":{"id":42}}"#
        ] {
            var sockets: [Int32] = [-1, -1]
            guard socketpair(AF_UNIX, SOCK_STREAM, 0, &sockets) == 0 else { return XCTFail("socketpair failed") }
            let transport = SocketTransport(socketFD: sockets[0])
            let peer = sockets[1]
            defer { Darwin.close(peer) }
            let body = Data(json.utf8)
            var length = UInt32(body.count).bigEndian
            let frame = withUnsafeBytes(of: &length) { Data($0) } + body
            XCTAssertEqual(frame.withUnsafeBytes { Darwin.write(peer, $0.baseAddress, $0.count) }, frame.count)
            Darwin.shutdown(peer, SHUT_WR)
            do {
                let response = try await transport.send(requestBody: Data(#"{"id":42}"#.utf8))
                XCTAssertEqual(response, body)
                XCTAssertFalse(json == #"{"result":{"id":42}}"#)
            } catch APIError.invalidResponse {
                XCTAssertEqual(json, #"{"result":{"id":42}}"#)
            }
            await transport.close()
        }
    }

    func testEOFCompletesPendingRequest() async throws {
        var sockets: [Int32] = [0, 0]
        XCTAssertEqual(socketpair(AF_UNIX, SOCK_STREAM, 0, &sockets), 0)
        let transport = SocketTransport(socketFD: sockets[0])
        let task = Task { try await transport.send(requestBody: Data(#"{"v":1,"id":1,"method":"test"}"#.utf8)) }
        // Wait until the request is written, so EOF races an installed continuation.
        let peer = sockets[1]
        let received = await Task.detached {
            var buffer = [UInt8](repeating: 0, count: 256)
            return Darwin.read(peer, &buffer, buffer.count)
        }.value
        XCTAssertGreaterThan(received, 0)
        Darwin.close(peer)
        do { _ = try await task.value; XCTFail("expected EOF") } catch {}
        await transport.close()
    }

    func testDuplicateIDDoesNotReplacePendingRequest() async throws {
        var sockets: [Int32] = [-1, -1]
        guard socketpair(AF_UNIX, SOCK_STREAM, 0, &sockets) == 0 else {
            XCTFail("socketpair failed")
            return
        }
        let transport = SocketTransport(socketFD: sockets[0])
        let peer = sockets[1]
        defer { Darwin.close(peer) }
        let body = Data(#"{"v":1,"id":1,"method":"test"}"#.utf8)
        let first = Task { try await transport.send(requestBody: body) }
        let received = await Task.detached {
            var buffer = [UInt8](repeating: 0, count: 256)
            return Darwin.read(peer, &buffer, buffer.count)
        }.value
        XCTAssertGreaterThan(received, 0)
        let duplicate = Task { try await transport.send(requestBody: body) }
        let timeout = Task {
            try? await Task.sleep(for: .seconds(2))
            if !Task.isCancelled { await transport.close() }
        }
        defer { timeout.cancel() }
        do {
            _ = try await duplicate.value
            XCTFail("expected duplicate ID rejection")
            return
        } catch let error as APIError {
            guard case .invalidResponse = error else { XCTFail("unexpected error: \(error)"); return }
        }
        Darwin.shutdown(peer, SHUT_RDWR)
        do { _ = try await first.value; XCTFail("expected EOF") } catch {}
        await transport.close()
    }

    func testCancellationAndCloseCompletePendingRequests() async throws {
        var sockets: [Int32] = [0, 0]
        XCTAssertEqual(socketpair(AF_UNIX, SOCK_STREAM, 0, &sockets), 0)
        defer { Darwin.close(sockets[1]) }
        let transport = SocketTransport(socketFD: sockets[0])
        let body = Data(#"{"v":1,"id":1,"method":"test"}"#.utf8)
        let task = Task { try await transport.send(requestBody: body) }
        task.cancel()
        await transport.close()
        do { _ = try await task.value; XCTFail("expected cancellation or close") } catch {}
    }
}

private actor RewindTransport: RPCTransport {
    private(set) var calls: [String] = []
    private var generation = 0
    private var pending = false
    private var prior = ""

    func send(requestBody: Data) async throws -> Data {
        let request = try JSONSerialization.jsonObject(with: requestBody) as! [String: Any]
        let method = request["method"] as! String
        let params = request["params"] as! [String: Any]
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
        return try JSONSerialization.data(withJSONObject: ["v": 1, "id": request["id"]!, "result": result])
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
