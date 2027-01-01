import Foundation
import XCTest
import ShioriCore
@testable import ShioriApp

private actor LiveTransport: TestRPCTransport {
    let journal: LiveJournal
    var device = "device"
    var turn = "first"
    var ownerModel: String?
    var allowsModel = false

    func setOwnerModel(_ name: String, editable: Bool) {
        ownerModel = name
        allowsModel = editable
    }
    var outcome: String?
    private var beforeLiveReply: (@Sendable () async -> Void)?
    private(set) var liveCalls = 0
    private(set) var calls: [Data] = []
    private(set) var recordedBeforeCall = false

    init(_ journal: LiveJournal) { self.journal = journal }

    func configure(device: String = "device", turn: String = "first", outcome: String? = nil) {
        self.device = device
        self.turn = turn
        self.outcome = outcome
    }

    func beforeNextReply(_ callback: @escaping @Sendable () async -> Void) {
        beforeLiveReply = callback
    }

    func call(method: String, params: Data) async throws -> Data {
        switch method {
        case "targets.live":
            liveCalls += 1
            let callback = beforeLiveReply
            beforeLiveReply = nil
            await callback?()
            let request = try JSONDecoder().decode([String: String].self, from: params)
            guard request == ["machineId": journal.ref.machineId, "id": journal.ref.threadId] else {
                throw URLError(.badURL)
            }
            var session: [String: Any] = [
                "machineId": journal.ref.machineId, "id": journal.ref.threadId,
                "online": true, "name": "Owner", "deviceId": device, "scope": "full",
                "provider": "codex", "permissionMode": "ask", "turnId": turn,
                "canEnqueue": true, "canStop": true, "canAnswer": true,
                "turns": [["output": "older"], ["output": "latest", "truncated": true]],
                "approvals": [["requestId": "req", "title": "Run command",
                               "options": [["optionId": "yes", "name": "Allow"]]]]
            ]
            if let ownerModel {
                session["canEnqueue"] = false
                session["canSend"] = true
                session["model"] = ownerModel
                session["canChangeModel"] = allowsModel
            }
            return try JSONSerialization.data(withJSONObject: session)
        case "targets.control":
            calls.append(params)
            let sent = try JSONDecoder().decode(LiveOperation.self, from: params)
            recordedBeforeCall = try journal.load() == sent
            if outcome == "stall" { try await Task.sleep(for: .seconds(10)) }
            if outcome == "oversize" { throw APIError.rpc(code: "request_too_large", message: "Too large") }
            guard let outcome else { throw URLError(.networkConnectionLost) }
            return try JSONEncoder().encode(["outcome": outcome])
        default:
            throw URLError(.unsupportedURL)
        }
    }

    func close() {}
}

@MainActor
final class LiveControlTests: XCTestCase {
    private let ref = ThreadRef(machineId: "../machine", threadId: "session/../../id")
    private let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)

    func testUnknownSurvivesReopenAndDoesNotFollowPairing() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let control = LiveControl(root: root, ref: ref)
        let transport = LiveTransport(control.journal)
        let api = APIClient(transport: transport)
        await control.refresh(api)
        let session = try XCTUnwrap(control.session)
        XCTAssertEqual(session.turns?.last?.output, "latest")
        XCTAssertEqual(session.turns?.last?.truncated, true)
        XCTAssertNil(LiveOperation(session, action: .send, prompt: "text"))
        let operation = try XCTUnwrap(LiveOperation(session, action: .enqueue, prompt: "text"))
        control[operation.registration] = "text"
        await control.perform(operation, via: api)
        let recorded = await transport.recordedBeforeCall
        XCTAssertTrue(recorded)
        let file = control.journal.file
        XCTAssertEqual(file.deletingLastPathComponent().path, root.appendingPathComponent("local").path)
        let attributes = try FileManager.default.attributesOfItem(atPath: file.path)
        XCTAssertEqual(attributes[.posixPermissions] as? Int, 0o600)
        XCTAssertThrowsError(try control.journal.save(operation))

        let reopened = LiveControl(root: root, ref: ref)
        XCTAssertEqual(reopened.pending, operation)
        XCTAssertEqual(reopened[operation.registration], "text")
        await transport.configure(device: "replacement")
        await reopened.refresh(api)
        let replacement = try XCTUnwrap(reopened.session?.registration)
        XCTAssertEqual(reopened[replacement], "")
        reopened.confirmAfterReview(operation, checked: ThreadRef(machineId: "other", threadId: ref.threadId))
        XCTAssertTrue(reopened.locked)
        await transport.configure()
        await reopened.refresh(api)
        await reopened.perform(operation, via: api)
        let calls = await transport.calls
        XCTAssertEqual(calls.count, 1)
        let request = try XCTUnwrap(JSONSerialization.jsonObject(with: XCTUnwrap(calls.first)) as? [String: Any])
        XCTAssertEqual(request["draftGeneration"] as? Int, 0)
        XCTAssertEqual(request["turnId"] as? String, "first")
        reopened.confirmAfterReview(operation, checked: ref)
        XCTAssertFalse(reopened.locked)
        XCTAssertNil(try reopened.journal.load())
        XCTAssertEqual(reopened[operation.registration], "text")
    }

    func testDefinitiveOutcomesAndStaleTurn() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let control = LiveControl(root: root, ref: ref)
        let transport = LiveTransport(control.journal)
        let api = APIClient(transport: transport)
        await control.refresh(api)
        let session = try XCTUnwrap(control.session)
        let stop = try XCTUnwrap(LiveOperation(session, action: .stop))
        await transport.configure(turn: "second", outcome: "rejected")
        await control.refresh(api)
        await control.perform(stop, via: api)
        let current = try XCTUnwrap(control.session)
        let operation = try XCTUnwrap(LiveOperation(current, action: .enqueue, prompt: "retry manually"))
        control[operation.registration] = try XCTUnwrap(operation.prompt)
        await control.perform(operation, via: api)
        XCTAssertNil(try control.journal.load())
        XCTAssertEqual(control[operation.registration], operation.prompt)
        await transport.configure(turn: "second", outcome: "accepted")
        await control.refresh(api)
        await control.perform(operation, via: api)
        XCTAssertEqual(control[operation.registration], "")
        XCTAssertEqual(LiveControl(root: root, ref: ref)[operation.registration], "")
        XCTAssertNil(try control.journal.load())
        let count = await transport.calls.count
        XCTAssertEqual(count, 2)
    }

    func testApprovalIDsPersistAndStorageFailurePreventsRPC() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let control = LiveControl(root: root, ref: ref)
        let transport = LiveTransport(control.journal)
        let api = APIClient(transport: transport)
        await transport.configure(outcome: "unknown")
        await control.refresh(api)
        let session = try XCTUnwrap(control.session)
        XCTAssertNil(LiveOperation(session, action: .answer, requestId: "req", optionId: "missing"))
        let operation = try XCTUnwrap(LiveOperation(session, action: .answer, requestId: "req", optionId: "yes"))
        await control.perform(operation, via: api)
        let pending = try XCTUnwrap(control.journal.load())
        XCTAssertEqual(pending.requestId, "req")
        XCTAssertEqual(pending.optionId, "yes")

        let invalidRoot = root.appendingPathComponent("file")
        try Data().write(to: invalidRoot)
        let blocked = LiveControl(root: invalidRoot, ref: ref)
        await blocked.refresh(api)
        await blocked.perform(operation, via: api)
        XCTAssertTrue(blocked.storageFailed)
        try FileManager.default.removeItem(at: invalidRoot)
        blocked.reloadJournal()
        XCTAssertFalse(blocked.locked)
        let count = await transport.calls.count
        XCTAssertEqual(count, 1)
    }

    func testTimeoutKeepsJournalAndInvalidatesPreviousReview() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let control = LiveControl(root: root, ref: ref)
        let transport = LiveTransport(control.journal)
        let api = APIClient(transport: transport)
        await transport.configure(outcome: "stall")
        await control.refresh(api)
        let revision = control.revision
        let stop = try XCTUnwrap(LiveOperation(try XCTUnwrap(control.session), action: .stop))
        await control.perform(stop, via: api, timeout: .milliseconds(50))
        XCTAssertFalse(control.busy)
        XCTAssertNotEqual(control.revision, revision)
        XCTAssertEqual(control.pending, stop)
        XCTAssertEqual(try control.journal.load(), stop)
    }

    func testLatePollCannotReenableOldTurnAfterStop() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let control = LiveControl(root: root, ref: ref)
        let transport = LiveTransport(control.journal)
        let api = APIClient(transport: transport)
        await transport.configure(outcome: "accepted")
        await control.refresh(api)
        let session = try XCTUnwrap(control.session)
        let stop = try XCTUnwrap(LiveOperation(session, action: .stop))
        let started = AsyncStream<Void>.makeStream()
        let release = AsyncStream<Void>.makeStream()
        await transport.beforeNextReply {
            started.continuation.finish()
            for await _ in release.stream {}
        }
        let poll = Task { await control.refresh(api) }
        for await _ in started.stream {}
        await control.refresh(api)
        await control.perform(stop, via: api)
        release.continuation.finish()
        await poll.value
        let reads = await transport.liveCalls
        XCTAssertEqual(reads, 2)
        XCTAssertNil(control.session)
        XCTAssertFalse(control.locked)
    }

    func testRetryDraftCleanupDoesNotRestoreAcceptedPrompt() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let control = LiveControl(root: root, ref: ref)
        await control.refresh(APIClient(transport: LiveTransport(control.journal)))
        let session = try XCTUnwrap(control.session)
        let op = try XCTUnwrap(LiveOperation(session, action: .enqueue, prompt: "sent"))
        control[op.registration] = "sent"
        XCTAssertTrue(control.begin(op))
        let file = control.journal.draftFile
        let saved = try Data(contentsOf: file)
        try FileManager.default.removeItem(at: file)
        try FileManager.default.createDirectory(at: file, withIntermediateDirectories: false)
        control.finish(op, response: LiveOutcome(outcome: "accepted"))
        XCTAssertTrue(control.storageFailed)
        XCTAssertNil(control.session)
        try FileManager.default.removeItem(at: file)
        try saved.write(to: file)
        control.reloadJournal()
        XCTAssertFalse(control.locked)
        XCTAssertEqual(LiveControl(root: root, ref: ref)[op.registration], "")
    }

    func testChangedTurnCannotRetargetExistingTextOrSilentlyDropOversizedInput() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let control = LiveControl(root: root, ref: ref)
        let transport = LiveTransport(control.journal)
        let api = APIClient(transport: transport)
        await control.refresh(api)
        let target = try XCTUnwrap(control.session?.registration)
        control[target] = "typed"
        control[target] = "typed for first"
        let reopened = LiveControl(root: root, ref: ref)
        XCTAssertEqual(reopened[target], "typed for first")
        XCTAssertFalse(reopened.locked)
        await transport.configure(turn: "next", outcome: "oversize")
        await control.refresh(api)
        let next = try XCTUnwrap(control.session)
        let op = try XCTUnwrap(LiveOperation(next, action: .enqueue, prompt: control[target]))
        XCTAssertTrue(control.needsReview(next))
        XCTAssertTrue(reopened.needsReview(next))
        await control.perform(op, via: api)
        let before = await transport.calls.count
        XCTAssertEqual(before, 0)
        control.useCurrentContext(next)
        await control.perform(op, via: api)
        XCTAssertEqual(control.result?.outcome, "rejected")
        XCTAssertFalse(control.locked)
        XCTAssertNil(try control.journal.load())
        XCTAssertEqual(control[target], "typed for first")
    }

    func testSharingPendingApprovalWithSettingsAndReviewAfterRepairing() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let control = LiveControl(root: root, ref: ref)
        let transport = LiveTransport(control.journal)
        let api = APIClient(transport: transport)
        await control.refresh(api)
        let session = try XCTUnwrap(control.session)
        let op = try XCTUnwrap(LiveOperation(session, action: .answer, requestId: "req", optionId: "yes"))
        XCTAssertTrue(control.begin(op))
        await control.perform(op, via: api)
        control.finish(op, response: nil)
        XCTAssertFalse(control.begin(op))
        await transport.configure(device: "replacement")
        await control.refresh(api)
        let replacement = try XCTUnwrap(control.session)
        XCTAssertNotEqual(replacement.deviceId, op.deviceId)
        control.confirmAfterReview(op, checked: replacement.ref)
        XCTAssertFalse(control.locked)
        let count = await transport.calls.count
        XCTAssertEqual(count, 0)
    }

    func testApprovalScopesAndPreflightErrors() {
        let allow = PeerOption(optionId: "a", name: "OK", kind: "allow_once")
        let deny = PeerOption(optionId: "b", name: "OK", kind: "reject_once")
        XCTAssertEqual(allow.remoteLabel(.english), "OK · Allow once")
        XCTAssertEqual(deny.remoteLabel(.english), "OK · Deny once")
        XCTAssertNotEqual(allow.remoteLabel(.japanese), deny.remoteLabel(.japanese))
        XCTAssertEqual(LiveControl.localRejection(APIError.rpc(code: "capacity", message: ""))?.outcome, "rejected")
        XCTAssertEqual(LiveControl.localRejection(APIError.rpc(code: "forbidden", message: ""))?.outcome, "rejected")
        XCTAssertNil(LiveControl.localRejection(APIError.rpc(code: "response_too_large", message: "")))
    }

    func testModelSelectionExpiresWithOwnerSettingsOrCapabilities() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let control = LiveControl(root: root, ref: ref)
        let transport = LiveTransport(control.journal)
        let api = APIClient(transport: transport)
        await transport.setOwnerModel("first", editable: true)
        await control.refresh(api)
        let target = try XCTUnwrap(control.session?.registration)
        let choice = LastModelSettings(provider: .codex, model: "mine")
        control.chooseModel(choice, for: target)
        control[target] = "hello"
        await control.refresh(api)
        XCTAssertEqual(control.selectedModel, choice)
        await transport.setOwnerModel("second", editable: true)
        await control.refresh(api)
        XCTAssertEqual(control.selectedModel?.model, "second")
        control.chooseModel(choice, for: target)
        await transport.setOwnerModel("second", editable: false)
        await control.refresh(api)
        let live = try XCTUnwrap(control.session)
        let send = try XCTUnwrap(control.submission(live, text: "hello"))
        XCTAssertNil(send.model)
    }

    func testLiveSettingsAndRewindAreBoundToOwnerCapabilities() throws {
        func snapshot(scope: String, model: Bool = true, rewind: Bool = false) throws -> LiveSession {
            var data: [String: Any] = [
                "id": "s", "machineId": "host", "deviceId": "paired", "name": "Lab", "online": true,
                "scope": scope, "canChangeModel": model, "canRewind": !rewind, "canUndoRewind": rewind,
                "provider": "codex", "permissionMode": "ask", "turnId": "latest", "canSend": true
            ]
            if rewind { data["rewindTurnId"] = "first" }
            return try JSONDecoder().decode(LiveSession.self, from: JSONSerialization.data(withJSONObject: data))
        }
        let execute = try snapshot(scope: "execute")
        XCTAssertNil(LiveOperation(execute, action: .rewind, targetTurnId: "first"))
        let send = try XCTUnwrap(LiveOperation(execute, action: .send, prompt: "go", model: "", effort: "", fast: false))
        let payload = try XCTUnwrap(JSONSerialization.jsonObject(with: JSONEncoder().encode(send)) as? [String: Any])
        XCTAssertEqual(payload["model"] as? String, "")
        XCTAssertEqual(payload["fast"] as? Bool, false)
        XCTAssertNil(LiveOperation(try snapshot(scope: "full", model: false), action: .send,
                                   prompt: "go", model: "new", effort: "high", fast: false))
        let full = try snapshot(scope: "full")
        XCTAssertEqual(LiveOperation(full, action: .rewind, targetTurnId: "first")?.targetTurnId, "first")
        let pending = try snapshot(scope: "full", rewind: true)
        XCTAssertNotNil(LiveOperation(pending, action: .undoRewind))
        XCTAssertNotEqual(full.registration, pending.registration)
        XCTAssertNil(LiveOperation(try snapshot(scope: "execute", rewind: true), action: .send, prompt: "replace"))
    }

    func testSecretPeerApprovalOnlyAllowsRejection() throws {
        let data = Data(#"""
        {"id":"s","machineId":"host","deviceId":"paired","name":"Lab","online":true,
         "scope":"full","provider":"codex","permissionMode":"ask","turnId":"latest","canAnswer":true,
         "approvals":[{"requestId":"q","title":"Masked","approvalSource":"secret","command":"hidden",
         "approvalDanger":95,"options":[{"name":"Yes","optionId":"y","kind":"allow_once"},
         {"name":"No","optionId":"n","kind":"reject_once"}]}]}
        """#.utf8)
        let live = try JSONDecoder().decode(LiveSession.self, from: data)
        let approval = try XCTUnwrap(live.approvals?.first)
        XCTAssertNil(approval.command)
        XCTAssertNil(approval.danger)
        XCTAssertNil(LiveOperation(live, action: .answer, requestId: "q", optionId: "y"))
        XCTAssertNotNil(LiveOperation(live, action: .answer, requestId: "q", optionId: "n"))
    }

    func testUndoOnlyClearsMatchingDraftAndRetriesFailedCleanup() throws {
        defer { try? FileManager.default.removeItem(at: root) }
        func snapshot(_ generation: Int) throws -> LiveSession {
            let data = Data(#"""
            {"id":"s","machineId":"host","deviceId":"paired","name":"Lab","online":true,
             "scope":"full","provider":"codex","permissionMode":"ask","turnId":"latest",
             "canUndoRewind":true,"canSend":true,"rewindTurnId":"first","draftGeneration":\#(generation)}
            """#.utf8)
            return try JSONDecoder().decode(LiveSession.self, from: data)
        }
        let session = try snapshot(1)
        let journal = LiveJournal(root: root, ref: session.ref)
        let draft = try XCTUnwrap(LiveOperation(session, action: .send, prompt: "keep"))
        try journal.saveDrafts([draft])
        let control = LiveControl(root: root, ref: session.ref)
        let newer = try XCTUnwrap(LiveOperation(try snapshot(2), action: .undoRewind))
        XCTAssertTrue(control.begin(newer))
        control.finish(newer, response: LiveOutcome(outcome: "accepted"))
        XCTAssertEqual(control[draft.registration], "keep")
        let undo = try XCTUnwrap(LiveOperation(session, action: .undoRewind))
        XCTAssertTrue(control.begin(undo))
        try FileManager.default.removeItem(at: journal.draftFile)
        try FileManager.default.createDirectory(at: journal.draftFile, withIntermediateDirectories: false)
        control.finish(undo, response: LiveOutcome(outcome: "accepted"))
        XCTAssertTrue(control.storageFailed)
        try FileManager.default.removeItem(at: journal.draftFile)
        control.reloadJournal()
        XCTAssertFalse(control.locked)
        XCTAssertEqual(control[draft.registration], "")
    }

    func testSparseOfflineSession() throws {
        let data = Data(#"{"machineId":"m","id":"s","online":false,"problem":"offline"}"#.utf8)
        let session = try JSONDecoder().decode(LiveSession.self, from: data)
        XCTAssertNil(session.promptAction)
        XCTAssertNil(LiveOperation(session, action: .stop))
        XCTAssertNotEqual(UILanguage.english.liveProblem("offline"), UILanguage.japanese.liveProblem("offline"))
    }
}
