import UIKit
import XCTest
@testable import ShioriShared
@testable import ShioriIOS

private protocol TestRPCTransport: RPCTransport {}

private extension TestRPCTransport {
    func changes() async throws -> AsyncThrowingStream<ChangeNotice, Error> {
        AsyncThrowingStream { continuation in
            continuation.yield(ChangeNotice(daemonInstanceId: "test", generation: 1))
        }
    }
}

private actor FakeTransport: TestRPCTransport {
    private var requests: [String] = []
    private var generationSent: Int?
    private var beforeSendResponse: (@MainActor @Sendable () async -> Void)?
    func onSend(_ action: @escaping @MainActor @Sendable () async -> Void) {
        beforeSendResponse = action
    }

    let loseCreate: Bool
    let conflict: Bool
    let rejectSend: Bool
    let loseSend: Bool
    init(conflict: Bool = false, rejectSend: Bool = false, loseSend: Bool = false, loseCreate: Bool = false) {
        self.loseCreate = loseCreate
        self.conflict = conflict
        self.rejectSend = rejectSend
        self.loseSend = loseSend
    }
    func close() async {}
    func call(method: String, params: Data) async throws -> Data {
        requests.append(method)
        if method == "threads.answerPermission" {
            return try JSONSerialization.data(withJSONObject: ["id": "t"])
        }
        if method == "threads.createDraft" {
            if loseCreate { throw URLError(.networkConnectionLost) }
            return try JSONSerialization.data(withJSONObject: ["id": "t", "draftGeneration": 8])
        }
        if method == "threads.saveDraft" {
            if conflict { throw APIError.rpc(code: "conflict", message: "conflict") }
            return try JSONSerialization.data(withJSONObject: ["id": "t", "draftGeneration": 8])
        }
        if method == "threads.send" {
            let params = try JSONSerialization.jsonObject(with: params) as! [String: Any]
            generationSent = params["draftGeneration"] as? Int
            await beforeSendResponse?()
            beforeSendResponse = nil
            if loseSend { throw URLError(.networkConnectionLost) }
            if rejectSend { throw APIError.rpc(code: "forbidden", message: "send denied") }
            return try JSONSerialization.data(withJSONObject: ["id": "t", "turnId": "turn"])
        }
        throw URLError(.notConnectedToInternet)
    }
    func methods() -> [String] { requests }
    func sentGeneration() -> Int? { generationSent }
}

private actor NotFoundTransport: TestRPCTransport {
    private var requests: [String] = []
    private var detailRequests = 0
    private var watchAttempts = 0
    private let watchRetried: XCTestExpectation?
    private let statusStarted: [XCTestExpectation]
    private var pendingStatus: [CheckedContinuation<Void, Error>] = []

    init(watchRetried: XCTestExpectation? = nil, statusStarted: [XCTestExpectation] = []) {
        self.watchRetried = watchRetried
        self.statusStarted = statusStarted
    }

    func close() async {}
    func call(method: String, params: Data) async throws -> Data {
        requests.append(method)
        let result: Any
        switch method {
        case "threads.createDraft":
            throw APIError.rpc(code: "not_found", message: "project missing")
        case "threads.getMobile":
            detailRequests += 1
            if detailRequests == 1 {
                result = ["id": "t", "title": "Thread", "provider": "codex", "updatedAt": "", "status": "idle", "turns": []]
            } else {
                throw APIError.rpc(code: "not_found", message: "thread missing")
            }
        case "app.status":
            if !statusStarted.isEmpty {
                try await withCheckedThrowingContinuation { continuation in
                    pendingStatus.append(continuation)
                    statusStarted[pendingStatus.count - 1].fulfill()
                }
            }
            result = ["stateRoot": "", "machineId": "", "version": "", "sessions": 0, "ownSessions": 0, "otherSessions": 0, "archivedSessions": 0, "activeSessions": 0, "runningRecords": 0, "completionLogRows": 0, "webhookConfigured": false, "serveLockHeld": false]
        case "threads.list", "projects.list":
            result = []
        default:
            throw URLError(.unsupportedURL)
        }
        return try JSONSerialization.data(withJSONObject: result)
    }
    func methods() -> [String] { requests }

    func changes() async throws -> AsyncThrowingStream<ChangeNotice, Error> {
        watchAttempts += 1
        return AsyncThrowingStream { continuation in
            continuation.yield(ChangeNotice(daemonInstanceId: "test", generation: 1))
            if watchAttempts == 1 {
                continuation.finish(throwing: APIError.rpc(code: "capacity", message: "watch already active"))
            } else {
                watchRetried?.fulfill()
            }
        }
    }

    func finishStatus(_ index: Int, with result: Result<Void, Error>) {
        pendingStatus[index].resume(with: result)
    }
}

private actor DelayedDetailTransport: TestRPCTransport {
    private var firstResponse: CheckedContinuation<Data, Error>?
    private var firstRequest: CheckedContinuation<Void, Never>?
    private var receivedFirstRequest = false

    func close() async {}
    func call(method: String, params: Data) async throws -> Data {
        if !receivedFirstRequest {
            receivedFirstRequest = true
            return try await withCheckedThrowingContinuation { continuation in
                firstResponse = continuation
                firstRequest?.resume()
                firstRequest = nil
            }
        }
        return try JSONSerialization.data(withJSONObject: ["id": "t", "title": "New", "provider": "codex", "updatedAt": "", "status": "idle", "turns": []])
    }
    func waitForFirstRequest() async {
        if firstResponse != nil { return }
        await withCheckedContinuation { firstRequest = $0 }
    }
    func failFirstRequest() {
        firstResponse?.resume(throwing: APIError.rpc(code: "not_found", message: "old error"))
        firstResponse = nil
    }
}

private actor InboxTransport: TestRPCTransport {
    private(set) var answers = 0
    private var hasChild = false
    private var pauseAnswer = false
    private var pendingAnswer: CheckedContinuation<Void, Never>?
    func holdAnswer() { pauseAnswer = true }
    func resumeAnswer() { pendingAnswer?.resume() }

    var pauseSnapshots = false
    private var snapshots: [CheckedContinuation<Void, Never>] = []
    func pauseRefreshes() { pauseSnapshots = true }
    func waitForSnapshots(_ count: Int) async {
        while snapshots.count < count { await Task.yield() }
    }
    func resumeSnapshot(_ index: Int) { snapshots[index].resume() }

    private var watcher: AsyncThrowingStream<ChangeNotice, Error>.Continuation?
    private(set) var detailReads = 0
    private var copies = 1

    func changes() async throws -> AsyncThrowingStream<ChangeNotice, Error> {
        let (stream, continuation) = AsyncThrowingStream<ChangeNotice, Error>.makeStream()
        watcher = continuation
        continuation.yield(ChangeNotice(daemonInstanceId: "daemon", generation: 1))
        return stream
    }

    func notify() { watcher?.yield(ChangeNotice(daemonInstanceId: "daemon", generation: 2)) }
    func addChild() { hasChild = true; notify() }
    func setCopies(_ value: Int) { copies = value }

    let finishedTurnCount: Int?
    let status: String
    private var archivedAt: String?

    init(finishedTurnCount: Int?, status: String = "error") {
        self.status = status
        self.finishedTurnCount = finishedTurnCount
    }

    func close() async {}
    func call(method: String, params: Data) async throws -> Data {
        var detail: [String: Any] = [
            "id": "t", "title": "Thread", "provider": "codex", "updatedAt": "previous",
            "status": status, "turns": [], "hasMoreTurns": true,
        ]
        if hasChild {
            let parent = ["machineId": "mac", "threadId": "t"]
            detail["ref"] = parent
            detail["childHandoffs"] = [["handoffId": "h", "parent": parent,
                                         "child": ["machineId": "peer", "threadId": "c"]]] as [[String: Any]]
        }
        if let finishedTurnCount { detail["finishedTurnCount"] = finishedTurnCount }
        if let archivedAt { detail["archivedAt"] = archivedAt }
        let result: Any
        switch method {
        case "threads.answerPermission":
            answers += 1
            if pauseAnswer { await withCheckedContinuation { pendingAnswer = $0 } }
            throw APIError.rpc(code: "conflict", message: "stale")
        case "threads.getMobile":
            detailReads += 1
            if status == "waiting_permission" {
                detail["turns"] = [["id": "turn", "prompt": "Review", "sentAt": "now", "status": "running",
                                    "events": [["type": "permission", "requestId": "manual"]]]] as [[String: Any]]
            }
            result = detail
        case "threads.archive":
            guard try JSONDecoder().decode([String: String].self, from: params) == ["id": "t"] else { throw URLError(.badURL) }
            archivedAt = "2026-12-10T00:00:00Z"
            result = ["id": "t"]
        case "threads.list":
            result = Array(repeating: detail, count: copies)
        case "projects.list":
            result = []
        case "app.status":
            if pauseSnapshots { await withCheckedContinuation { snapshots.append($0) } }
            result = ["daemonInstanceId": "daemon", "stateRoot": "", "machineId": "", "version": "", "sessions": 1, "ownSessions": 1, "otherSessions": 0, "archivedSessions": 1, "activeSessions": 0, "runningRecords": 0, "completionLogRows": 0, "webhookConfigured": false, "serveLockHeld": false]
        default:
            throw URLError(.unsupportedURL)
        }
        return try JSONSerialization.data(withJSONObject: result)
    }
}

private actor JudgeStatusTransport: TestRPCTransport {
    private let enabled: Bool
    private let available: Bool
    private let failure: String?
    private var calls = 0
    private var failAfterFirst = false

    init(enabled: Bool, available: Bool, failWith: String? = nil) {
        self.enabled = enabled
        self.available = available
        self.failure = failWith
    }

    func failAfterFirstCall(_ value: Bool) {
        failAfterFirst = value
    }

    func close() async {}
    func call(method: String, params: Data) async throws -> Data {
        if method == "judgeStatus.get" {
            calls += 1
            if let failure {
                throw APIError.rpc(code: "internal", message: failure)
            }
            if failAfterFirst && calls > 1 {
                throw APIError.rpc(code: "capacity", message: "reconnecting")
            }
            return try JSONSerialization.data(withJSONObject: ["enabled": enabled, "available": available])
        }
        return try JSONSerialization.data(withJSONObject: [:])
    }
}

private actor RevokedTransport: RPCTransport {
    private var pending: CheckedContinuation<Data, Error>?
    private let started: XCTestExpectation
    private var attempts = 0

    private let duringSend: Bool
    init(_ started: XCTestExpectation, duringSend: Bool = false) {
        self.started = started
        self.duringSend = duringSend
    }
    func close() async {}
    func call(method: String, params: Data) async throws -> Data {
        if duringSend && method == "threads.createDraft" {
            return Data(#"{"id":"t","draftGeneration":8}"#.utf8)
        }
        guard method == (duringSend ? "threads.send" : "threads.createDraft") else { throw URLError(.notConnectedToInternet) }
        return try await withCheckedThrowingContinuation { continuation in
            pending = continuation
            started.fulfill()
        }
    }
    func changes() async throws -> AsyncThrowingStream<ChangeNotice, Error> {
        attempts += 1
        throw HTTPTransportError.unauthorized
    }
    func finish(success: Bool = false) {
        if success { pending?.resume(returning: Data(#"{"id":"t","turnId":"turn"}"#.utf8)) }
        else { pending?.resume(throwing: URLError(.cancelled)) }
        pending = nil
    }
    func subscriptions() -> Int { attempts }
}

private actor OwnerTransport: TestRPCTransport {
    var scope = "execute"
    var block = ""
    var owner = "owner"
    var pending = false
    var supported = true
    var truncated = false
    var status = "idle"
    private(set) var actions: [String] = []
    private(set) var payload = Data()

    func configure(scope: String = "execute", block: String = "", owner: String = "owner", status: String = "idle",
                   pending: Bool = false, supported: Bool = true, truncated: Bool = false) {
        self.pending = pending
        self.supported = supported
        self.truncated = truncated
        self.scope = scope
        self.block = block
        self.owner = owner
        self.status = status
    }

    func close() async {}
    func call(method: String, params: Data) async throws -> Data {
        let summary: [String: Any] = [
            "id": "t", "title": "Session", "provider": "codex", "updatedAt": "now", "status": status,
            "ref": ["machineId": "owner", "threadId": "t"], "ownerMachineId": owner, "permissionMode": "inherit",
            "canStop": true, "canAnswerPermission": true, "currentTurnId": "turn", "draftGeneration": 0
        ]
        switch method {
        case "app.status":
            return Data(#"{"stateRoot":"","machineId":"owner","version":"","sessions":1,"ownSessions":1,"otherSessions":0,"archivedSessions":0,"activeSessions":0,"runningRecords":0,"completionLogRows":0,"webhookConfigured":false,"serveLockHeld":false}"#.utf8)
        case "projects.list":
            return Data("[]".utf8)
        case "threads.list":
            return try JSONSerialization.data(withJSONObject: [summary])
        case "threads.getMobile":
            var detail = summary
            detail["supportsContinuationSettings"] = supported
            detail["supportsRewind"] = supported
            detail["model"] = "model"
            detail["effort"] = "high"
            detail["fast"] = true
            detail["ownerMachineId"] = owner
            detail["deviceScope"] = scope
            detail["executionBlock"] = block
            detail["draft"] = ["prompt": "Keep", "provider": "codex"]
            detail["turns"] = [["id": "turn", "prompt": "Review", "sentAt": "now", "status": "running",
                "events": [["type": "permission", "requestId": "manual",
                            "options": [["optionId": "deny", "name": "Deny", "kind": "reject_once"]]]]]] as [[String: Any]]
            if pending {
                detail["rewindTurnId"] = "first"
                detail["latestTurnId"] = "turn"
                detail["draftGeneration"] = 42
                detail["turns"] = []
                detail["truncated"] = truncated
                detail["draft"] = ["prompt": truncated ? String(repeating: "a", count: 32768) : "Original",
                                   "provider": "codex", "attachments": [["type": "image", "size": 100]]] as [String: Any]
            }
            return try JSONSerialization.data(withJSONObject: detail)
        default:
            actions.append(method)
            payload = params
            if method == "threads.rewind" || method == "threads.undoRewind" {
                pending = method == "threads.rewind"
                return Data(#"{"id":"t","turnId":"turn"}"#.utf8)
            }
            return Data(#"{"id":"t","turnId":"new","messageId":"queued"}"#.utf8)
        }
    }
}

@MainActor final class AppStoreTests: XCTestCase {
    func testDraftUsesSelectedSettingsWithAndWithoutAttachments() throws {
        let settings = SessionSettings(model: "", effort: .high, fast: true)
        let attachment = PromptAttachment(text: "notes")
        let draft = settings.draft(prompt: "review", provider: .codex, attachments: [attachment])
        XCTAssertEqual(draft.attachments, [attachment])
        XCTAssertEqual(draft.effort, .high)
        XCTAssertEqual(draft.fast, true)
        let json = try XCTUnwrap(JSONSerialization.jsonObject(with: JSONEncoder().encode(draft)) as? [String: Any])
        XCTAssertNil(json["model"])
        var autosave = draft
        autosave.attachments = nil
        XCTAssertEqual(autosave, settings.draft(prompt: "review", provider: .codex))
    }

    func testOwnerSettingsRequireSupportAndSendExplicitDefaults() async throws {
        let transport = OwnerTransport()
        let store = AppStore(transport: transport, ownerRef: .init(machineId: "owner", threadId: "t"))
        await store.refresh()
        let session = try XCTUnwrap(store.ownerPrompt)
        XCTAssertNil(store.rewindAction)
        XCTAssertTrue(session.canChangeModel)
        let defaults = SessionSettings(model: "", effort: nil, fast: false)
        let sent = await store.submitOwnerPrompt(session, text: "Continue", settings: defaults)
        XCTAssertTrue(sent)
        let data = await transport.payload
        let params = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        XCTAssertEqual(params["model"] as? String, "")
        XCTAssertEqual(params["effort"] as? String, "")
        XCTAssertEqual(params["fast"] as? Bool, false)
        await transport.configure(scope: "full", supported: false)
        await store.refresh()
        XCTAssertNil(store.rewindAction)
        let legacy = try XCTUnwrap(store.ownerPrompt)
        let rejected = await store.submitOwnerPrompt(legacy, text: "Continue", settings: defaults)
        XCTAssertFalse(rejected)
    }

    func testFullRewindAndUndoUseCommittedTipEvenWhenAllTurnsAreHidden() async throws {
        let transport = OwnerTransport()
        await transport.configure(scope: "full")
        let store = AppStore(transport: transport)
        await store.refresh()
        await store.select("t")
        XCTAssertTrue(store.canEditDraftSettings)
        let action = try XCTUnwrap(store.rewindAction)
        store.localDrafts["t"] = .init(prompt: "unsaved", generation: 0, revision: 1, dirty: true)
        XCTAssertNil(store.rewindAction)
        store.localDrafts["t"] = nil
        await store.changeRewind(action, target: "turn")
        let data = await transport.payload
        let params = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        XCTAssertEqual(params["turnId"] as? String, "turn")
        XCTAssertEqual(params["lastTurnId"] as? String, "turn")
        XCTAssertEqual(params["expectedDraftGeneration"] as? Int, 0)
        XCTAssertEqual(params["provider"] as? String, "codex")
        XCTAssertEqual(params["permissionMode"] as? String, "inherit")
        XCTAssertTrue(store.displayedTurns.isEmpty)
        let undo = try XCTUnwrap(store.rewindAction)
        XCTAssertEqual(undo, store.ownerPrompt)
        await store.changeRewind(undo, target: nil)
        let undoData = await transport.payload
        let undoParams = try XCTUnwrap(JSONSerialization.jsonObject(with: undoData) as? [String: Any])
        XCTAssertNil(undoParams["turnId"])
        XCTAssertEqual(undoParams["lastTurnId"] as? String, "turn")
        XCTAssertEqual(undoParams["expectedDraftGeneration"] as? Int, 42)
        XCTAssertEqual(store.details?.draft?.prompt, "Keep")
        let actions = await transport.actions
        XCTAssertEqual(actions, ["threads.rewind", "threads.undoRewind"])
    }

    func testReplacementUsesOwnerAttachmentsAndRejectsStaleOrTruncatedDrafts() async throws {
        let transport = OwnerTransport()
        await transport.configure(scope: "full", pending: true)
        let store = AppStore(transport: transport, ownerRef: .init(machineId: "owner", threadId: "t"))
        await store.refresh()
        let session = try XCTUnwrap(store.ownerPrompt)
        XCTAssertEqual(store.details?.draft?.attachments?.imageCount, 1)
        let sent = await store.submitOwnerPrompt(session, text: "Edited", settings: session.settings)
        XCTAssertTrue(sent)
        let data = await transport.payload
        let params = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        XCTAssertEqual(params["turnId"] as? String, "turn")
        XCTAssertEqual(params["rewindTurnId"] as? String, "first")
        XCTAssertEqual(params["expectedDraftGeneration"] as? Int, 42)
        XCTAssertEqual(params["prompt"] as? String, "Edited")
        for key in ["attachments", "model", "effort", "fast"] { XCTAssertNil(params[key]) }
        await transport.configure(scope: "full", pending: true, truncated: true)
        await store.refresh()
        XCTAssertNil(store.ownerPrompt)
        XCTAssertNotNil(store.rewindAction)
        await transport.configure(scope: "execute", pending: true)
        await store.refresh()
        XCTAssertNil(store.ownerPrompt)
        XCTAssertNil(store.rewindAction)
        let stale = await store.submitOwnerPrompt(session, text: "Stale")
        XCTAssertFalse(stale)
        await store.changeRewind(session, target: nil)
        let actions = await transport.actions
        XCTAssertEqual(actions, ["threads.continue"])
    }

    func testPairingRestoresIdleTimerAfterSuccessAndFailure() async throws {
        let store = AppStore(transport: FakeTransport())
        let app = UIApplication.shared
        let original = app.isIdleTimerDisabled
        defer { app.isIdleTimerDisabled = original }
        for disabled in [false, true] {
            app.isIdleTimerDisabled = disabled
            await store.whileWaitingForApproval {
                XCTAssertTrue(store.waitingForApproval)
                XCTAssertTrue(app.isIdleTimerDisabled)
            }
            XCTAssertFalse(store.waitingForApproval)
            XCTAssertEqual(app.isIdleTimerDisabled, disabled)
            do {
                try await store.whileWaitingForApproval {
                    XCTAssertTrue(app.isIdleTimerDisabled)
                    throw CancellationError()
                }
                XCTFail("Expected cancellation")
            } catch is CancellationError {}
            XCTAssertFalse(store.waitingForApproval)
            XCTAssertEqual(app.isIdleTimerDisabled, disabled)
        }
    }

    func testOwnerContinuationQueueAndApprovalUseLiveGrants() async throws {
        let transport = OwnerTransport()
        let store = AppStore(transport: transport, ownerRef: .init(machineId: "owner", threadId: "t"))
        await store.refresh()
        let send = try XCTUnwrap(store.ownerPrompt)
        let sent = await store.submitOwnerPrompt(send, text: "Continue")
        XCTAssertTrue(sent)
        let payload = await transport.payload
        let params = try XCTUnwrap(JSONSerialization.jsonObject(with: payload) as? [String: Any])
        XCTAssertEqual(params["expectedDraftGeneration"] as? Int, 0)
        XCTAssertEqual(params["permissionMode"] as? String, "inherit")
        XCTAssertEqual(params["turnId"] as? String, "turn")
        XCTAssertEqual(params["prompt"] as? String, "Continue")
        await transport.configure(status: "running")
        await store.refresh()
        let stale = await store.submitOwnerPrompt(send, text: "Stale")
        XCTAssertFalse(stale)
        let queue = try XCTUnwrap(store.ownerPrompt)
        let queued = await store.submitOwnerPrompt(queue, text: "Next")
        XCTAssertTrue(queued)
        await transport.configure(status: "waiting_permission")
        await store.refresh()
        await store.answer(id: "t", turnID: "turn", requestID: "manual", optionID: "deny")
        await transport.configure(scope: "full", block: "project", status: "waiting_permission")
        await store.refresh()
        XCTAssertFalse(store.hasCurrentPermissionDetail)
        await transport.configure(scope: "full", status: "waiting_permission")
        await store.refresh()
        await store.answer(id: "t", turnID: "turn", requestID: "manual", optionID: "deny")
        let actions = await transport.actions
        XCTAssertEqual(actions, ["threads.continue", "threads.enqueue", "threads.answerPermission"])
        await transport.configure(block: "project")
        await store.refresh()
        XCTAssertNil(store.ownerPrompt)
        await transport.configure(scope: "read-only")
        await store.refresh()
        XCTAssertNil(store.ownerPrompt)
        await transport.configure(owner: "other")
        await store.refresh()
        XCTAssertNil(store.details)
    }

    private func pendingDetail() throws -> MobileThreadDetails {
        let json = """
        {"id":"t","title":"Review","provider":"codex","updatedAt":"now","status":"waiting_permission",
         "canAnswerPermission":true,"turns":[{"id":"turn","prompt":"Review","sentAt":"now","status":"running",
         "events":[{"type":"permission","requestId":"auto","autoApproved":true,"autoApprovedReason":"allowed_list",
                    "options":[{"optionId":"allow","name":"Allow","kind":"allow_once"}]},
                   {"type":"permission","requestId":"manual","options":[
                    {"optionId":"allow","name":"Allow","kind":"allow_once"},
                    {"optionId":"deny","name":"Deny","kind":"reject_once"}]}]}]}
        """
        return try JSONDecoder().decode(MobileThreadDetails.self, from: Data(json.utf8))
    }

    func testConflictingAnswerRefreshesOnceWithoutReplay() async throws {
        for status in ["idle", "waiting_permission"] {
            let transport = InboxTransport(finishedTurnCount: 1, status: status)
            let store = AppStore(transport: transport)
            let detail = try pendingDetail()
            store.selectedID = "t"
            store.details = detail
            store.threads = [detail.thread]
            store.connection = .online
            await store.answer(id: "t", turnID: "turn", requestID: "manual", optionID: "allow")
            let answers = await transport.answers
            let reads = await transport.detailReads
            XCTAssertEqual(answers, 1)
            XCTAssertEqual(reads, 1)
            XCTAssertEqual(store.message == nil, status == "idle")
        }
    }

    func testWatchReusingIdleDetailClearsSupersededPermissionConflict() async throws {
        let transport = InboxTransport(finishedTurnCount: 1, status: "idle")
        let store = AppStore(transport: transport)
        let detail = try pendingDetail()
        store.selectedID = "t"
        store.details = detail
        store.threads = [detail.thread]
        store.connection = .online
        await transport.holdAnswer()
        let answer = Task { await store.answer(id: "t", turnID: "turn", requestID: "manual", optionID: "allow") }
        while await transport.answers == 0 { await Task.yield() }

        let loaded = expectation(description: "watch sees resolution before conflict")
        let first = store.$details.sink { if $0?.thread.status == .idle { loaded.fulfill() } }
        defer { store.setActive(false) }
        store.setActive(true)
        await fulfillment(of: [loaded], timeout: 3)
        first.cancel()

        await transport.pauseRefreshes()
        await transport.resumeAnswer()
        await transport.waitForSnapshots(1)
        await transport.notify()
        await transport.waitForSnapshots(2)
        await transport.resumeSnapshot(0)
        await answer.value
        XCTAssertNotNil(store.message)

        let observed = expectation(description: "second watch snapshot")
        let update = store.$threads.dropFirst().sink { _ in observed.fulfill() }
        await transport.resumeSnapshot(1)
        await fulfillment(of: [observed], timeout: 3)
        update.cancel()
        XCTAssertNil(store.message)
        let reads = await transport.detailReads
        XCTAssertEqual(reads, 1)
    }

    func testNewerSnapshotResolvesPermissionConflictInEitherOrder() async throws {
        for newerFirst in [true, false] {
            let transport = InboxTransport(finishedTurnCount: 1, status: "idle")
            await transport.pauseRefreshes()
            let store = AppStore(transport: transport)
            let detail = try pendingDetail()
            store.selectedID = "t"
            store.details = detail
            store.threads = [detail.thread]
            store.connection = .online
            let answer = Task { await store.answer(id: "t", turnID: "turn", requestID: "manual", optionID: "allow") }
            await transport.waitForSnapshots(1)
            let newer = Task { await store.refresh() }
            await transport.waitForSnapshots(2)
            if newerFirst {
                await transport.resumeSnapshot(1)
                _ = await newer.value
            }
            await transport.resumeSnapshot(0)
            await answer.value
            if !newerFirst {
                XCTAssertNotNil(store.message)
                await transport.resumeSnapshot(1)
                _ = await newer.value
            }
            XCTAssertEqual(store.details?.thread.status, .idle)
            XCTAssertNil(store.message)
            let answers = await transport.answers
            XCTAssertEqual(answers, 1)
        }
    }

    func testOnlyCurrentManualOptionsReachPermissionRPC() async throws {
        let transport = FakeTransport()
        let store = AppStore(transport: transport)
        let detail = try pendingDetail()
        store.selectedID = "t"
        store.details = detail
        store.threads = [detail.thread]
        func answer(_ option: String = "allow", request: String = "manual", turn: String = "turn") async {
            await store.answer(id: "t", turnID: turn, requestID: request, optionID: option)
        }
        await answer(request: "auto")
        await answer(turn: "old")
        await answer("unknown")
        store.connection = .offline
        await answer()
        store.connection = .online
        store.busy = true
        await answer()
        store.busy = false
        store.threads[0].readOnly = true
        await answer()
        store.threads[0] = detail.thread
        store.threads[0].archivedAt = "now"
        await answer()
        store.threads[0] = detail.thread
        store.threads[0].canAnswerPermission = false
        await answer()
        store.threads[0] = detail.thread
        store.threads[0].status = .running
        await answer()
        let blocked = await transport.methods()
        XCTAssertTrue(blocked.isEmpty)
        store.threads[0] = detail.thread
        await answer("deny")
        let sent = await transport.methods()
        XCTAssertEqual(sent.filter { $0 == "threads.answerPermission" }.count, 1)
    }

    func testJudgeStatusFetchesSanitizedReadOnlyValue() async throws {
        let store = AppStore(transport: JudgeStatusTransport(enabled: true, available: false), defaults: UserDefaults.standard)
        await store.loadJudgeStatus()
        let expected = try JSONDecoder().decode(JudgeStatus.self, from: Data("{\"enabled\":true,\"available\":false}".utf8))
        XCTAssertEqual(store.judgeStatus, expected)
        XCTAssertFalse(store.judgeStatusUnavailable)
    }

    func testJudgeStatusLocalizationOffersBothLanguages() {
        XCTAssertEqual(JudgeStatusText.sectionTitle(.english), "Model Decisions")
        XCTAssertEqual(JudgeStatusText.sectionTitle(.japanese), "モデル判定の状態")
        XCTAssertEqual(JudgeStatusText.enabled(.english), "Enabled")
        XCTAssertEqual(JudgeStatusText.enabled(.japanese), "有効")
        // available=false is a neutral state, not a promise.
        XCTAssertEqual(JudgeStatusText.unavailable(.english), "Unavailable")
        XCTAssertEqual(JudgeStatusText.unavailable(.japanese), "利用できません")
        XCTAssertEqual(JudgeStatusText.loadFailed(.japanese), "状態を読み込めませんでした。")
        // Forced languages resolve to themselves; the system default resolves
        // through UILanguage without any editing affordance.
        XCTAssertEqual(JudgeStatusText.language(.english), .english)
        XCTAssertEqual(JudgeStatusText.language(.japanese), .japanese)
    }

    func testJudgeStatusFailureStoresNoServerText() async throws {
        let store = AppStore(transport: JudgeStatusTransport(enabled: true, available: true, failWith: "internal: judge endpoint https://secret.example/v1 unreachable"), defaults: UserDefaults.standard)
        await store.loadJudgeStatus()
        XCTAssertNil(store.judgeStatus)
        XCTAssertTrue(store.judgeStatusUnavailable)
        XCTAssertNil(store.message)
        XCTAssertEqual(store.connection, .online)
    }

    func testJudgeStatusClearsOnDisconnectAndUnpair() async throws {
        let transport = JudgeStatusTransport(enabled: true, available: true)
        let store = AppStore(transport: transport, defaults: UserDefaults.standard)
        await store.loadJudgeStatus()
        XCTAssertNotNil(store.judgeStatus)
        // Disconnecting (offline or unauthorized) must not leave a cached
        // value behind for a different owner.
        store.resetJudgeStatus()
        XCTAssertNil(store.judgeStatus)
        XCTAssertFalse(store.judgeStatusUnavailable)
    }

    func testJudgeStatusRefreshReplacesStaleValue() async throws {
        let transport = JudgeStatusTransport(enabled: true, available: true)
        await transport.failAfterFirstCall(true)
        let store = AppStore(transport: transport, defaults: UserDefaults.standard)
        await store.loadJudgeStatus()
        XCTAssertNotNil(store.judgeStatus)
        // A later fetch failing (e.g. after disconnect) clears the cached value.
        await store.loadJudgeStatus()
        XCTAssertNil(store.judgeStatus)
        XCTAssertTrue(store.judgeStatusUnavailable)
    }

    func testOpeningErrorConfirmsOnlyTheDisplayedTurn() async throws {
        let suite = "shiori.ios.tests.confirmedErrors.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let transport = InboxTransport(finishedTurnCount: 6)
        let store = AppStore(transport: transport, defaults: defaults)
        var summary = ThreadItem(id: "t", title: "Thread", provider: .codex, cwd: "",
                                 createdAt: "", updatedAt: "next", status: .error)
        summary.finishedTurnCount = 7
        store.threads = [summary]

        await store.select(summary.id)
        XCTAssertFalse(store.isErrorConfirmed(summary))
        summary.finishedTurnCount = 6
        XCTAssertTrue(store.isErrorConfirmed(summary))

        let restored = AppStore(transport: transport, defaults: defaults)
        XCTAssertTrue(restored.isErrorConfirmed(summary))
        summary.finishedTurnCount = 7
        XCTAssertFalse(restored.isErrorConfirmed(summary))
    }

    func testOpeningErrorFromOlderCoreUsesMatchingSummary() async throws {
        let suite = "shiori.ios.tests.legacyConfirmedErrors.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let transport = InboxTransport(finishedTurnCount: nil)
        let store = AppStore(transport: transport, defaults: defaults)
        var summary = ThreadItem(id: "t", title: "Thread", provider: .codex, cwd: "",
                                 createdAt: "", updatedAt: "next", status: .error)
        summary.finishedTurnCount = 7
        store.threads = [summary]
        await store.select(summary.id)
        XCTAssertFalse(store.isErrorConfirmed(summary))

        summary.updatedAt = "previous"
        summary.finishedTurnCount = 6
        store.threads = [summary]
        let filter = InboxFilter(query: "", projectID: "", scope: .active)
        XCTAssertEqual(store.inboxSections(for: filter).active[.attention]?.map(\.thread), [summary])
        await store.select(summary.id)
        XCTAssertTrue(store.isErrorConfirmed(summary))
        XCTAssertEqual(store.inboxSections(for: filter).active[.recent]?.map(\.thread), [summary])
        store.threads[0].finishedTurnCount = 7
        XCTAssertEqual(store.inboxSections(for: filter).active[.attention]?.map(\.thread), store.threads)
        XCTAssertTrue(store.inboxSections(for: .init(query: "absent", projectID: "", scope: .active)).isEmpty)
        XCTAssertTrue(store.inboxSections(for: .init(query: "", projectID: "other", scope: .active)).isEmpty)
    }

    func testArchiveGroupChecksForBusySessionsAndMembershipChanges() async throws {
        let store = AppStore(transport: InboxTransport(finishedTurnCount: 1), defaults: .standard)
        let thread = ThreadItem(id: "t", title: "One", provider: .codex, cwd: "/demo",
                                createdAt: "now", updatedAt: "now", status: .idle)
        var second = thread
        second.id = "second"
        second.cwd = "/demo/sub"
        store.threads = [thread, second]
        let group = try XCTUnwrap(store.archiveGroup(for: thread))
        XCTAssertEqual(group.ids, ["t"])
        store.threads[1].cwd = thread.cwd
        await store.archive(group)
        XCTAssertNotNil(store.message)
        XCTAssertEqual(store.archiveGroup(for: thread)?.ids, ["second", "t"])
        store.threads[1].status = .running
        XCTAssertNil(store.archiveGroup(for: thread))
    }

    func testArchiveReturnsToInboxAndReloadsArchivedThread() async throws {
        let suite = "shiori.ios.tests.archive.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let transport = InboxTransport(finishedTurnCount: 6)
        let store = AppStore(transport: transport, defaults: defaults)

        await store.select("t")
        await store.archive(id: "t")

        XCTAssertNil(store.selectedID)
        let archived = try XCTUnwrap(store.threads.first)
        XCTAssertEqual(store.inboxSections(for: .init(query: "", projectID: "", scope: .archived)).archived.map(\.thread), [archived])
        XCTAssertTrue(store.inboxSections(for: .init(query: "", projectID: "", scope: .active)).isEmpty)
    }

    func testModelSelectionsRestoreLastProviderAndProviderSpecificHistory() throws {
        let suite = "shiori.ios.tests.modelSelections.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let transport = FakeTransport()
        let store = AppStore(transport: transport, defaults: defaults)
        XCTAssertEqual(store.lastModelProvider, .codex)
        XCTAssertEqual(store.lastModel(for: .codex), "")

        store.recordModelSelection(provider: .codex, model: "first")
        store.recordModelSelection(provider: .codex, model: "second")
        store.recordModelSelection(provider: .codex, model: "first")
        store.recordModelSelection(provider: .claude, model: "sonnet")

        let restored = AppStore(transport: transport, defaults: defaults)
        XCTAssertEqual(restored.lastModelProvider, .claude)
        XCTAssertEqual(restored.lastModel(for: .claude), "sonnet")
        XCTAssertEqual(restored.lastModel(for: .codex), "first")
        XCTAssertEqual(restored.recentModels(for: .claude), ["sonnet"])
        XCTAssertEqual(restored.recentModels(for: .codex), ["first", "second"])

        restored.recordModelSelection(provider: .codex, model: "")
        let withDefault = AppStore(transport: transport, defaults: defaults)
        XCTAssertEqual(withDefault.lastModelProvider, .codex)
        XCTAssertEqual(withDefault.lastModel(for: .codex), "")
        XCTAssertEqual(withDefault.recentModels(for: .codex), ["first", "second"])
    }

    func testLostCreateResponseOffersRecoveryWithoutRetry() async {
        let transport = FakeTransport(loseCreate: true)
        let store = AppStore(transport: transport)
        let draft = DraftPayload(prompt: "hello", provider: .codex, model: "model",
                                 attachments: [PromptAttachment(image: Data([1, 2, 3]))])
        let dismissed = await store.create(projectID: "p", draft: draft, send: true)

        XCTAssertTrue(dismissed)
        XCTAssertNil(store.selectedID)
        let requests = await transport.methods()
        XCTAssertEqual(requests.filter { $0.hasPrefix("threads.") }, ["threads.createDraft"])
        XCTAssertTrue(store.message?.contains("Inbox") == true)
        XCTAssertEqual(store.unconfirmedCreation?.projectID, "p")
        XCTAssertEqual(store.unconfirmedCreation?.draft, draft)
    }

    func testCreateNotFoundKeepsComposerOpenWithoutRetry() async {
        let transport = NotFoundTransport()
        let store = AppStore(transport: transport)
        let result = await store.create(projectID: "missing", draft: DraftPayload(prompt: "hello", provider: .codex, model: nil), send: false)
        let methods = await transport.methods()
        XCTAssertFalse(result)
        XCTAssertNil(store.selectedID)
        XCTAssertEqual(methods.filter { $0 == "threads.createDraft" }.count, 1)
        XCTAssertTrue(store.message?.contains("project missing") == true)
        XCTAssertNil(store.unconfirmedCreation)
    }

    func testRefreshClearsDisplayedDetailOnNotFound() async {
        let transport = NotFoundTransport()
        let store = AppStore(transport: transport)
        await store.select("t")
        XCTAssertNotNil(store.details)

        let result = await store.refresh()
        let methods = await transport.methods()
        XCTAssertFalse(result)
        XCTAssertEqual(methods, ["threads.getMobile", "app.status", "threads.list", "projects.list", "threads.getMobile"])
        XCTAssertEqual(store.detailError, "thread missing")
        XCTAssertNil(store.details)
        XCTAssertEqual(store.connection, .online)
        XCTAssertEqual(store.selectedID, "t")
    }

    func testAcceptedSendClearsOnlyTheSubmittedDraftAfterLeaving() async {
        let transport = FakeTransport()
        let store = AppStore(transport: transport)
        store.selectedID = "t"
        await transport.onSend { await store.select(nil) }
        store.localDrafts["t"] = .init(prompt: "hello", generation: 7, revision: 2, dirty: true)
        store.autosaveGenerations["t"] = 7
        let result = await store.save(id: "t", draft: DraftPayload(prompt: "hello", provider: .codex, model: nil),
                                      generation: 7, send: true)
        XCTAssertEqual(result, .sent)
        XCTAssertNil(store.localDrafts["t"])
        XCTAssertNil(store.autosaveGenerations["t"])
    }

    func testAcceptedSendKeepsEditsMadeBeforeTheResponse() async {
        let transport = FakeTransport()
        let store = AppStore(transport: transport)
        store.localDrafts["t"] = .init(prompt: "hello", generation: 7, revision: 2, dirty: true)
        await transport.onSend {
            store.localDrafts["t"]?.prompt += " again"
            store.localDrafts["t"]?.revision += 1
        }
        let result = await store.save(id: "t", draft: DraftPayload(prompt: "hello", provider: .codex, model: nil),
                                      generation: 7, send: true)
        XCTAssertEqual(result, .sent)
        XCTAssertEqual(store.localDrafts["t"]?.prompt, "hello again")
    }

    func testAcceptedSendRemainsSuccessfulWhenRefreshFails() async {
        let transport = FakeTransport()
        let store = makeStore(transport, language: .english)
        let result = await store.save(id: "t", draft: DraftPayload(prompt: "hello", provider: .codex, model: nil), generation: 7, send: true)
        let methods = await transport.methods()
        let generation = await transport.sentGeneration()
        XCTAssertEqual(result, .sent)
        XCTAssertEqual(generation, 8)
        XCTAssertEqual(methods.prefix(2), ["threads.saveDraft", "threads.send"])
        XCTAssertTrue(store.message?.contains("Message accepted") == true)
        XCTAssertEqual(store.connection, .offline)
    }
    func testConflictDoesNotSend() async {
        let transport = FakeTransport(conflict: true)
        let store = AppStore(transport: transport)
        let result = await store.save(id: "t", draft: DraftPayload(prompt: "hello", provider: .codex, model: nil), generation: 7, send: true)
        let methods = await transport.methods()
        XCTAssertEqual(result, .refreshRequired)
        XCTAssertFalse(methods.contains("threads.send"))
        XCTAssertTrue(store.message?.contains("conflict") == true)
    }

    func testAutosaveDoesNotRefreshOrReplaceExistingMessage() async {
        let transport = FakeTransport()
        let store = AppStore(transport: transport)
        store.message = "Could not send the message"
        let result = await store.autosave(id: "t", draft: DraftPayload(prompt: "edit", provider: .codex, model: nil), generation: 7, revision: 1)
        let methods = await transport.methods()
        XCTAssertEqual(result, .saved(8))
        XCTAssertEqual(methods, ["threads.saveDraft"])
        XCTAssertEqual(store.message, "Could not send the message")
        XCTAssertEqual(store.autosaveGenerations["t"], 8)
        XCTAssertFalse(store.busy)
    }

    func testAutosaveConflictIsInlineAndDoesNotRetry() async {
        let transport = FakeTransport(conflict: true)
        let store = AppStore(transport: transport)
        store.selectedID = "t"
        let result = await store.autosave(id: "t", draft: DraftPayload(prompt: "local", provider: .codex, model: nil), generation: 7, revision: 1)
        let methods = await transport.methods()
        XCTAssertEqual(result, .refreshRequired)
        XCTAssertEqual(methods, ["threads.saveDraft"])
        XCTAssertNil(store.message)
        XCTAssertNotNil(store.autosaveError)
    }

    func testDraftSaveConflictRequiresRefreshWithoutSending() async {
        let transport = FakeTransport(conflict: true)
        let store = AppStore(transport: transport)
        let result = await store.save(id: "t", draft: DraftPayload(prompt: "local edit", provider: .codex, model: nil), generation: 7, send: false)
        let methods = await transport.methods()
        XCTAssertEqual(result, .refreshRequired)
        XCTAssertEqual(methods.filter { $0 == "threads.saveDraft" }.count, 1)
        XCTAssertFalse(methods.contains("threads.send"))
        XCTAssertTrue(store.message?.contains("conflict") == true)
    }

    func testSavedDraftRemainsSavedWhenRefreshFails() async {
        let transport = FakeTransport()
        let store = AppStore(transport: transport)
        let result = await store.save(id: "t", draft: DraftPayload(prompt: "hello", provider: .codex, model: nil), generation: 7, send: false)
        let methods = await transport.methods()
        XCTAssertEqual(result, .saved(8))
        XCTAssertFalse(methods.contains("threads.send"))
        XCTAssertEqual(store.connection, .offline)
    }

    private func makeStore(_ transport: FakeTransport, language: UILanguage) -> AppStore {
        let suite = "shiori.ios.tests.language.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        addTeardownBlock { UserDefaults(suiteName: suite)?.removePersistentDomain(forName: suite) }
        language.save(in: defaults)
        return AppStore(transport: transport, defaults: defaults)
    }

    func testJapaneseSendRejectionPreservesServerReason() async {
        let store = makeStore(FakeTransport(rejectSend: true), language: .japanese)
        _ = await store.save(id: "t", draft: DraftPayload(prompt: "hello", provider: .codex, model: nil), generation: 7, send: true)
        XCTAssertEqual(store.message, "下書きを保存しました。メッセージを送信できませんでした。send denied")
    }

    func testSendRejectionKeepsSavedGenerationAndReason() async {
        let transport = FakeTransport(rejectSend: true)
        let store = AppStore(transport: transport)
        let result = await store.save(id: "t", draft: DraftPayload(prompt: "hello", provider: .codex, model: nil), generation: 7, send: true)
        let generation = await transport.sentGeneration()
        XCTAssertEqual(result, .saved(8))
        XCTAssertEqual(generation, 8)
        XCTAssertTrue(store.message?.contains("send denied") == true)
    }

    func testLostSendResponseRequiresRefreshWithoutResending() async {
        let transport = FakeTransport(loseSend: true)
        let store = makeStore(transport, language: .english)
        let result = await store.save(id: "t", draft: DraftPayload(prompt: "hello", provider: .codex, model: nil), generation: 7, send: true)
        let methods = await transport.methods()
        XCTAssertEqual(result, .refreshRequired)
        XCTAssertEqual(methods.filter { $0 == "threads.send" }.count, 1)
        XCTAssertTrue(store.message?.contains("Could not confirm the result") == true)
    }

    func testNewDraftSendRejectionOpensSavedThread() async {
        let transport = FakeTransport(rejectSend: true)
        let store = makeStore(transport, language: .english)
        let result = await store.create(projectID: "p", draft: DraftPayload(prompt: "hello", provider: .codex, model: nil), send: true)
        let methods = await transport.methods()
        XCTAssertTrue(result)
        XCTAssertEqual(store.selectedID, "t")
        XCTAssertEqual(methods.filter { $0 == "threads.createDraft" }.count, 1)
        XCTAssertTrue(store.message?.contains("Draft created") == true)
    }

    func testOldDetailErrorDoesNotOverwriteReselectedThread() async {
        let transport = DelayedDetailTransport()
        let store = AppStore(transport: transport)
        let first = Task { await store.select("t") }
        await transport.waitForFirstRequest()
        await store.select("t")
        XCTAssertNotNil(store.details)

        await transport.failFirstRequest()
        await first.value
        XCTAssertNotNil(store.details)
        XCTAssertNil(store.detailError)
        XCTAssertEqual(store.selectedID, "t")
    }

    func testRevokedWatchNeitherReconnectsNorRestoresOldInput() async {
        let started = expectation(description: "creation started")
        let revoked = expectation(description: "device revoked")
        let transport = RevokedTransport(started)
        let store = AppStore(transport: transport)
        let sub = store.$connection.sink { if $0 == .unauthorized { revoked.fulfill() } }
        defer { sub.cancel(); store.setActive(false) }
        let creating = Task {
            await store.create(projectID: "p", draft: DraftPayload(prompt: "old", provider: .codex, model: nil), send: true)
        }
        await fulfillment(of: [started], timeout: 3)
        store.setActive(true)
        await fulfillment(of: [revoked], timeout: 3)
        await transport.finish()
        let created = await creating.value
        XCTAssertFalse(created)
        XCTAssertNil(store.unconfirmedCreation)
        store.setActive(false)
        store.setActive(true)
        await Task.yield()
        let count = await transport.subscriptions()
        XCTAssertEqual(count, 1)
        XCTAssertEqual(store.connection, .unauthorized)
    }

    func testSendReplyAfterRevocationCannotOverwritePairingMessage() async {
        for success in [true, false] {
            let started = expectation(description: "send started")
            let revoked = expectation(description: "device revoked")
            let transport = RevokedTransport(started, duringSend: true)
            let store = AppStore(transport: transport)
            let sub = store.$connection.sink { if $0 == .unauthorized { revoked.fulfill() } }
            defer { sub.cancel(); store.setActive(false) }
            let creating = Task {
                await store.create(projectID: "p", draft: DraftPayload(prompt: "old", provider: .codex, model: nil), send: true)
            }
            await fulfillment(of: [started], timeout: 3)
            store.setActive(true)
            await fulfillment(of: [revoked], timeout: 3)
            store.message = "Pair again"
            await transport.finish(success: success)
            _ = await creating.value
            XCTAssertNil(store.selectedID)
            XCTAssertEqual(store.message, "Pair again")
        }
    }

    func testUnchangedIdleDetailIsReusedOnlyForObserverUpdates() async {
        let transport = InboxTransport(finishedTurnCount: nil, status: "idle")
        let store = AppStore(transport: transport)
        store.selectedID = "t"
        let loaded = expectation(description: "first detail")
        let first = store.$details.sink { if $0 != nil { loaded.fulfill() } }
        defer { store.setActive(false) }
        store.setActive(true)
        await fulfillment(of: [loaded], timeout: 3)
        first.cancel()

        let observed = expectation(description: "next snapshot")
        let update = store.$threads.dropFirst().sink { _ in observed.fulfill() }
        await transport.notify()
        await fulfillment(of: [observed], timeout: 3)
        update.cancel()
        let reads = await transport.detailReads
        XCTAssertEqual(reads, 1)
        XCTAssertEqual(store.details?.thread.id, "t")
        _ = await store.refresh()
        let afterRefresh = await transport.detailReads
        XCTAssertEqual(afterRefresh, 2)
    }

    func testWatchReloadsSharedChildrenWithoutTimestampChange() async {
        let transport = InboxTransport(finishedTurnCount: nil)
        let store = AppStore(transport: transport)
        store.selectedID = "t"
        let loaded = expectation(description: "first detail")
        let arrived = expectation(description: "updated session detail")
        let subscription = store.$details.sink { detail in
            guard let detail else { return }
            if detail.thread.childHandoffs?.first?.child.threadId == "c" { arrived.fulfill() }
            else { loaded.fulfill() }
        }
        defer { subscription.cancel(); store.setActive(false) }
        store.setActive(true)
        await fulfillment(of: [loaded], timeout: 3)
        let timestamp = store.details?.thread.updatedAt
        await transport.addChild()
        await fulfillment(of: [arrived], timeout: 3)
        XCTAssertEqual(store.details?.thread.updatedAt, timestamp)
    }

    func testSharedSelectionRecoversWhenOwnerIsUniqueAgain() async {
        let transport = InboxTransport(finishedTurnCount: nil)
        let store = AppStore(transport: transport)
        await transport.addChild()
        _ = await store.refresh()
        let expected = ThreadRef(machineId: "mac", threadId: "t")
        await store.select("t", expectedRef: expected)
        XCTAssertEqual(store.details?.thread.ref, expected)
        for copies in [0, 2] {
            await transport.setCopies(copies)
            _ = await store.refresh()
            XCTAssertNil(store.details)
            XCTAssertTrue(store.detailError?.contains("mac / t") == true)
            await transport.setCopies(1)
            _ = await store.refresh()
            XCTAssertEqual(store.details?.thread.ref, expected)
            XCTAssertNil(store.detailError)
        }
    }

    func testSharedSelectionRejectsChangedOwner() async {
        let transport = InboxTransport(finishedTurnCount: nil)
        let store = AppStore(transport: transport)
        let expected = ThreadRef(machineId: "peer", threadId: "t")
        await store.select("t", expectedRef: expected)
        XCTAssertNil(store.selectedID)
        await transport.addChild()
        store.threads = [ThreadItem(id: "t", title: "Target", provider: .codex, cwd: "",
                                    createdAt: "", updatedAt: "", status: .idle, ref: expected)]
        await store.select("t", expectedRef: expected)
        XCTAssertNil(store.details)
        XCTAssertTrue(store.detailError?.contains("peer / t") == true)
    }

    func testWatchCapacityRetriesWithoutMarkingConnectionOffline() async {
        let retried = expectation(description: "watch retried")
        let transport = NotFoundTransport(watchRetried: retried)
        let store = AppStore(transport: transport)
        var connections: [AppStore.Connection] = []
        let subscription = store.$connection.sink { connections.append($0) }
        defer { subscription.cancel(); store.setActive(false) }
        store.setActive(true)
        await fulfillment(of: [retried], timeout: 5)
        XCTAssertEqual(store.connection, .online)
        XCTAssertFalse(connections.contains(.offline))
    }

    func testSupersededRefreshCannotAuthorizeDiscardingTheEditor() async {
        let firstStarted = expectation(description: "first status request")
        let secondStarted = expectation(description: "second status request")
        let transport = NotFoundTransport(statusStarted: [firstStarted, secondStarted])
        let store = AppStore(transport: transport)
        await store.select("t")
        XCTAssertNotNil(store.details)
        store.connection = .offline

        let first = Task { await store.refresh() }
        await fulfillment(of: [firstStarted], timeout: 5)
        let second = Task { await store.refresh() }
        await fulfillment(of: [secondStarted], timeout: 5)

        await transport.finishStatus(0, with: .failure(URLError(.timedOut)))
        let applied = await first.value
        XCTAssertFalse(applied)
        XCTAssertNotNil(store.details)
        XCTAssertNil(store.detailError)
        XCTAssertEqual(store.connection, .offline)

        await transport.finishStatus(1, with: .success(()))
        _ = await second.value
    }

    func testQueueInputCanBeAppendedOnceWithoutReplacingAnotherDraft() async {
        let store = AppStore(transport: HistoryTransport())
        await store.select("t1")
        store.queueDrafts["t1"] = "next"
        await store.select("t2")
        store.queueDrafts["t2"] = "other"
        store.popSessions(to: 1)

        let prompt = store.takeQueueDraft(id: "t1", appendingTo: store.details?.draft?.prompt ?? "")
        XCTAssertEqual(prompt, "draft-keep\nnext")
        XCTAssertNil(store.queueDrafts["t1"])
        XCTAssertEqual(store.queueDrafts["t2"], "other")
    }

    func testBackRestoresLoadedHistoryAndPagination() async {
        let store = AppStore(transport: HistoryTransport())
        await store.select("t1")
        await store.loadOlderTurns(limit: 2)
        await store.select("t2")
        XCTAssertEqual(store.sessionPath.map(\.id), ["t1", "t2"])

        store.popSessions(to: 1)
        XCTAssertEqual(store.selectedID, "t1")
        XCTAssertEqual(store.displayedTurns.first?.id, "turn3")
        await store.loadOlderTurns(limit: 2)
        XCTAssertEqual(store.displayedTurns.first?.id, "turn1")
        store.popSessions(to: 0)
        XCTAssertNil(store.selectedID)
        XCTAssertTrue(store.sessionPath.isEmpty)
    }

    func testLoadOlderTurnsPagesDeduplicatesAndPreservesActiveStateAndDraft() async {
        let transport = HistoryTransport()
        let store = AppStore(transport: transport)
        await store.select("t1")

        XCTAssertEqual(store.displayedTurns.map(\.id), ["turn5", "turn6", "turn7"])
        XCTAssertTrue(store.hasMoreOlderTurns)
        XCTAssertEqual(store.details?.thread.status, .running)
        XCTAssertEqual(store.details?.draft?.prompt, "draft-keep")

        await store.loadOlderTurns(limit: 2)
        // Server returns overlapping turn5 to verify deduplication.
        XCTAssertEqual(store.displayedTurns.map(\.id), ["turn3", "turn4", "turn5", "turn6", "turn7"])
        XCTAssertTrue(store.hasMoreOlderTurns)
        XCTAssertEqual(store.details?.thread.status, .running)
        XCTAssertEqual(store.details?.draft?.prompt, "draft-keep")

        await store.loadOlderTurns(limit: 2)
        XCTAssertEqual(store.displayedTurns.map(\.id), ["turn1", "turn2", "turn3", "turn4", "turn5", "turn6", "turn7"])
        XCTAssertFalse(store.hasMoreOlderTurns)
        XCTAssertNil(store.olderTurnsError)
    }

    func testCommittedReplacementBetweenRefreshesDropsSupersededTurns() async {
        let transport = HistoryTransport()
        let store = AppStore(transport: transport)
        await store.select("t1")
        await store.loadOlderTurns(limit: 2)
        await transport.replaceTail()
        _ = await store.refresh()
        XCTAssertEqual(store.displayedTurns.map(\.id), ["turn3", "turn4", "turn5", "replacement"])
    }

    func testLoadOlderTurnsIgnoresMismatchedThreadAndClearsOnSwitch() async {
        let transport = HistoryTransport(mismatchThreadID: true)
        let store = AppStore(transport: transport)
        await store.select("t1")
        XCTAssertEqual(store.displayedTurns.map(\.id), ["turn5", "turn6", "turn7"])

        await store.loadOlderTurns(limit: 2)
        XCTAssertEqual(store.displayedTurns.map(\.id), ["turn5", "turn6", "turn7"])

        await store.select("t2")
        XCTAssertEqual(store.selectedID, "t2")
        XCTAssertEqual(store.displayedTurns.map(\.id), ["other1"])
        XCTAssertFalse(store.hasMoreOlderTurns)
    }

    func testLoadOlderTurnsKeepsTurnThatLeavesLatestWindowDuringRequest() async {
        let pageRequested = expectation(description: "older page requested")
        let transport = HistoryTransport(pageRequested: pageRequested)
        let store = AppStore(transport: transport)
        await store.select("t1")
        let page = Task { await store.loadOlderTurns(limit: 2) }
        await fulfillment(of: [pageRequested], timeout: 2)

        let refreshed = await store.refresh()
        XCTAssertTrue(refreshed)
        await transport.finishPage()
        await page.value

        XCTAssertEqual(store.displayedTurns.map(\.id), ["turn3", "turn4", "turn5", "turn6", "turn7", "turn8"])
    }

    func testJapaneseConnectionAndRecoveryGuidance() {
        XCTAssertEqual(AppStore.Connection.offline.label(.english), "Offline")
        XCTAssertEqual(AppStore.Connection.offline.label(.japanese), "オフライン")
        XCTAssertEqual(AppStore.Connection.online.guidance(.japanese), "コンピュータに接続しました。")
        XCTAssertEqual(MobileStatusFormatter.errorGuidance(for: .network, language: .japanese), "ネットワークエラーが発生しました。接続を確認して再試行してください。")
        XCTAssertEqual(MobileStatusFormatter.formatResetAt("tomorrow", language: .japanese), "リセット時刻: tomorrow")
    }

    func testMobileStatusFormatterFormatsResetAtAndCrashRecovery() {
        let utc = TimeZone(secondsFromGMT: 0)!
        XCTAssertEqual(MobileStatusFormatter.formatResetAt("2026-12-09T03:05:00Z", timeZone: utc, language: .english), "Resets at: 12/9 03:05")
        XCTAssertNil(MobileStatusFormatter.formatResetAt("   ", timeZone: utc))

        let manual = CrashRecoveryInfo(
            originTurnId: "t1",
            interruptedTurnId: "t1",
            status: "manual_required",
            attempts: 2,
            maxAttempts: 2,
            reason: "retry_limit",
            error: "process crashed",
            updatedAt: "2026-12-09T03:00:00Z"
        )
        let japanese = MobileStatusFormatter.crashRecoverySummary(manual, language: .japanese)
        XCTAssertEqual(japanese.title, "クラッシュにより中断しました")
        XCTAssertTrue(japanese.detail.contains("2/2"))
        let summary = MobileStatusFormatter.crashRecoverySummary(manual, language: .english)
        XCTAssertTrue(summary.title.contains("Interrupted"))
        XCTAssertTrue(summary.detail.contains("2/2"))

        var reviewed = manual
        reviewed.reason = "approval_resolved"
        reviewed.attempts = 0
        let guidance = MobileStatusFormatter.crashRecoverySummary(reviewed, language: .japanese)
        XCTAssertFalse(guidance.detail.contains("上限"))
    }
}

private actor HistoryTransport: TestRPCTransport {
    let mismatchThreadID: Bool
    let pageRequested: XCTestExpectation?
    private var pendingPage: CheckedContinuation<Void, Never>?
    private var advanceLatest = false
    private var replaced = false

    func replaceTail() { replaced = true }

    init(mismatchThreadID: Bool = false, pageRequested: XCTestExpectation? = nil) {
        self.mismatchThreadID = mismatchThreadID
        self.pageRequested = pageRequested
    }

    func close() async {}

    func finishPage() {
        pendingPage?.resume()
        pendingPage = nil
    }

    func call(method: String, params: Data) async throws -> Data {
        let params = try JSONSerialization.jsonObject(with: params) as! [String: Any]

        func turn(_ turnID: String) -> [String: Any] {
            ["id": turnID, "prompt": "p-\(turnID)", "sentAt": "", "events": [], "status": "completed"]
        }

        let result: Any
        switch method {
        case "threads.getMobile":
            let threadID = params["id"] as? String ?? "t1"
            if threadID == "t2" {
                result = [
                    "id": "t2",
                    "title": "Other",
                    "provider": "codex",
                    "updatedAt": "",
                    "status": "idle",
                    "turns": [turn("other1")],
                    "hasMoreTurns": false,
                ]
            } else {
                result = [
                    "id": "t1",
                    "title": "Thread",
                    "provider": "codex",
                    "updatedAt": "",
                    "status": "running",
                    "draft": ["prompt": "draft-keep", "provider": "codex"],
                    "turns": (replaced ? ["turn4", "turn5", "replacement"] :
                        advanceLatest ? ["turn6", "turn7", "turn8"] : ["turn5", "turn6", "turn7"]).map(turn),
                    "hasMoreTurns": true,
                    "nextCursor": "turn5",
                ]
            }
        case "threads.getMobileTurns":
            let before = params["beforeTurnId"] as? String ?? ""
            let responseThreadID = mismatchThreadID ? "other-thread" : (params["id"] as? String ?? "t1")
            if before == "turn5" {
                if let pageRequested {
                    advanceLatest = true
                    await withCheckedContinuation { continuation in
                        pendingPage = continuation
                        pageRequested.fulfill()
                    }
                }
                result = [
                    "threadId": responseThreadID,
                    "turns": (pageRequested == nil ? ["turn3", "turn4", "turn5"] : ["turn3", "turn4"]).map(turn),
                    "hasMoreTurns": true,
                    "nextCursor": "turn3",
                ]
            } else if before == "turn3" {
                result = [
                    "threadId": responseThreadID,
                    "turns": [turn("turn1"), turn("turn2")],
                    "hasMoreTurns": false,
                ]
            } else {
                throw APIError.rpc(code: "invalid_params", message: "unknown cursor")
            }
        case "app.status":
            result = ["stateRoot": "", "machineId": "", "version": "", "sessions": 0, "ownSessions": 0, "otherSessions": 0, "archivedSessions": 0, "activeSessions": 0, "runningRecords": 0, "completionLogRows": 0, "webhookConfigured": false, "serveLockHeld": false]
        case "threads.list", "projects.list":
            result = []
        default:
            throw URLError(.unsupportedURL)
        }
        return try JSONSerialization.data(withJSONObject: result)
    }
}

private actor LinkTransport: TestRPCTransport {
    private(set) var reads = 0
    let error: String?
    init(error: String? = nil) { self.error = error }
    func close() async {}
    func call(method: String, params: Data) async throws -> Data {
        reads += 1
        if let error {
            throw APIError.rpc(code: "invalid", message: error)
        }
        return try JSONSerialization.data(withJSONObject: ["id": "abc123", "title": "Session", "provider": "codex", "updatedAt": "", "status": "idle", "turns": []])
    }
}

@MainActor final class SessionLinkTests: XCTestCase {
    func testURLParsing() {
        XCTAssertEqual(parseShioriThreadURL(URL(string: "shiori://session/abc123")!), "abc123")
        XCTAssertEqual(parseShioriThreadURL(URL(string: "shiori://thread/abc123")!), "abc123")
        for value in ["shiori://session/", "shiori://session/a/b", "shiori://session/bad%20id", "https://session/abc"] {
            XCTAssertNil(parseShioriThreadURL(URL(string: value)!))
        }
    }

    func testResolutionAndErrors() async {
        let transport = LinkTransport()
        let store = AppStore(transport: transport)
        await store.openSessionLink("abc")
        XCTAssertEqual(store.selectedID, "abc123")
        XCTAssertEqual(store.details?.thread.id, "abc123")
        let reads = await transport.reads
        XCTAssertEqual(reads, 1)
        for reason in ["session not found", "Multiple sessions match"] {
            let failed = AppStore(transport: LinkTransport(error: reason))
            await failed.openSessionLink("abc")
            XCTAssertNil(failed.selectedID)
            XCTAssertEqual(failed.message, reason)
        }
    }
}
