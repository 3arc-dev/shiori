import ApprovalPrompts
import Foundation
import XCTest
import ShioriShared

private actor RecoveryTransport: TestRPCTransport {
    private var calls: [String] = []
    private var statusParams: JudgeJSON?
    func call(method: String, params: Data) async throws -> Data {
        calls.append(method)
        if method == "judgeStatus.get" { statusParams = try JSONDecoder().decode(JudgeJSON.self, from: params) }
        let result: JudgeJSON
        switch method {
        case "judgeStatus.get": result = .object(["enabled": .bool(true), "available": .bool(false)])
        case "threads.approvalRecovery": result = .object(["runId": .string("run"), "requests": .array([.object(["requestId": .string("request"), "generation": .number(3), "state": .string("outcome_unknown")])])])
        case "threads.resolveApprovalOutcome": result = .object(["ok": .bool(true)])
        default: throw APIError.invalidResponse("Unexpected method")
        }
        return try JSONEncoder().encode(result)
    }
    func close() {}
    func methods() -> [String] { calls }
    func capturedStatusParams() -> JudgeJSON? { statusParams }
}

final class JudgeApprovalRecoveryTests: XCTestCase {
    func testJudgeAuditDecodingAndEquality() throws {
        let data = Data(#"{"type":"permission","requestId":"public-request","options":[{"optionId":"public-allow","name":"Allow once","kind":"allow_once"}],"decision":"public-allow","autoApproved":true,"autoApprovedReason":"model","reasonCode":"allowed","model":"gpt-4.1-mini","command":"pwd","latencyMs":42,"timestamp":"2026-12-12T00:00:00Z","outcome":"completed","masked":false}"#.utf8)
        let event = try JSONDecoder().decode(AgentEventItem.self, from: data)
        XCTAssertEqual(event.model, "gpt-4.1-mini")
        XCTAssertEqual(event.options?.first?.kind, "allow_once")
        XCTAssertEqual(event.decision, "public-allow")
        XCTAssertEqual(event.latencyMs, 42)
        XCTAssertEqual(event.outcome, "completed")
        var changed = event
        changed.outcome = "manual"
        XCTAssertNotEqual(event, changed)
        let unsafe = try JSONDecoder().decode(AgentEventItem.self, from: Data(#"{"type":"permission","model":"bad secret","command":"git push","latencyMs":-1,"outcome":"unexpected"}"#.utf8))
        XCTAssertEqual(unsafe.model, "redacted"); XCTAssertEqual(unsafe.command, "git push"); XCTAssertNil(unsafe.latencyMs); XCTAssertNil(unsafe.outcome)
        let malformed = try JSONDecoder().decode(AgentEventItem.self, from: Data(#"{"type":"permission","model":42,"command":false,"latencyMs":"invalid","timestamp":[],"outcome":{}}"#.utf8))
        XCTAssertNil(malformed.model); XCTAssertNil(malformed.command); XCTAssertNil(malformed.latencyMs); XCTAssertNil(malformed.timestamp); XCTAssertNil(malformed.outcome)
        let overflow = try JSONDecoder().decode(AgentEventItem.self, from: Data(#"{"type":"permission","latencyMs":86400001}"#.utf8))
        XCTAssertNil(overflow.latencyMs)
    }

    func testApprovalRecoveryRequiresIndividualResolution() async throws {
        let transport = RecoveryTransport()
        let api = APIClient(transport: transport)
        let status = try await api.fetchJudgeStatus()
        XCTAssertTrue(status.enabled); XCTAssertFalse(status.available)
        let recovery = try await api.fetchApprovalRecovery(id: "thread")
        XCTAssertEqual(recovery.requests.first?.generation, 3)
        try await api.resolveApprovalOutcome(id: "thread", runId: recovery.runId, requestId: "request", generation: 3)
        let calls = await transport.methods()
        let statusParams = await transport.capturedStatusParams()
        XCTAssertEqual(statusParams, .object([:]))
        XCTAssertEqual(calls, ["judgeStatus.get", "threads.approvalRecovery", "threads.resolveApprovalOutcome"])
    }

    func testManualReviewExplanationReachesPopup() throws {
        let json = #"{"type":"permission","requestId":"manual","title":"git status","approvalSummary":"Lists changes.","approvalReason":"Excluded by project policy.","approvalDanger":90,"approvalDangerThreshold":0}"#
        let event = try JSONDecoder().decode(AgentEventItem.self, from: Data(json.utf8))
        let turn = TurnItem(id: "turn", prompt: "", sentAt: "", events: [event], status: "running")
        let thread = ThreadItem(id: "thread", title: "Thread", provider: .codex, cwd: "/tmp", createdAt: "", updatedAt: "", status: .waitingPermission, turns: [turn])
        let popup = try XCTUnwrap(extractPendingPermissionRequests(from: thread).first)
        XCTAssertEqual(popup.approvalSummary, "Lists changes.")
        XCTAssertEqual(popup.approvalReason, "Excluded by project policy.")
        XCTAssertEqual(popup.danger, ApprovalDanger(90, threshold: 0))
        XCTAssertEqual(popup.danger?.warns, true)
        var changed = event
        changed.approvalDangerThreshold = 50
        XCTAssertNotEqual(event, changed)
    }

    func testPeerApprovalCarriesDecisionThreshold() throws {
        let json = #"{"requestId":"remote","title":"Review request","approvalDanger":100,"approvalDangerThreshold":100}"#
        let approval = try JSONDecoder().decode(PeerApproval.self, from: Data(json.utf8))
        XCTAssertEqual(approval.danger, ApprovalDanger(100, threshold: 100))
    }

    func testUnscoredApprovalDoesNotWarn() throws {
        for fields in [#""approvalConfidence":1,"approvalRisk":"high""#, #""approvalDanger":90"#,
                       #""approvalSource":"secret","approvalDanger":90,"approvalDangerThreshold":50"#] {
            let json = #"{"type":"permission",\#(fields)}"#
            let event = try JSONDecoder().decode(AgentEventItem.self, from: Data(json.utf8))
            XCTAssertNil(event.danger)
        }
    }

    func testModelAuditIsExcludedFromPendingRequests() {
        let options = [PermissionOption(optionId: "allow", name: "Allow", kind: "allow_once"), PermissionOption(optionId: "reject", name: "Deny", kind: "reject_once")]
        let turn = TurnItem(id: "turn", prompt: "", sentAt: "", events: [
            AgentEventItem(type: "permission", requestId: "model", options: options, autoApprovedReason: "model"),
            AgentEventItem(type: "permission", requestId: "visible", title: "shiori: spawn_subsession", options: options, command: "pwd")
        ], status: "running")
        let thread = ThreadItem(id: "thread", title: "Thread", provider: .agy, cwd: "/tmp", createdAt: "", updatedAt: "", status: .waitingPermission, turns: [turn])
        let requests = extractPendingPermissionRequests(from: thread)
        XCTAssertEqual(requests.count, 1)
        XCTAssertEqual(requests[0].requestId, "visible")
        XCTAssertEqual(requests[0].title, "shiori: spawn_subsession\npwd")
        XCTAssertEqual(requests[0].options.map(\.optionId), ["allow", "reject"])
    }

    func testRecoveryShowsOnlyTheMatchingRecordedOperation() throws {
        let recovery = CrashRecoveryInfo(originTurnId: "one", interruptedTurnId: "two", status: "manual_required", attempts: 0, maxAttempts: 1, reason: "approval_outcome_unknown", updatedAt: "")
        let events = try JSONDecoder().decode([AgentEventItem].self, from: Data(#"""
        [
          {"type":"permission","requestId":"a","command":"git status\ngit diff","approvalOperations":["shell git status","shell git diff"]},
          {"type":"permission","requestId":"b","approvalOperations":["mcp example list {}"]},
          {"type":"permission","requestId":"c","title":"Model decision","approvalSummary":"shell git push …"},
          {"type":"permission","requestId":"d","approvalSource":"secret","title":"Sensitive operation","command":"hidden"},
          {"type":"tool","requestId":"a","command":"unrelated"}
        ]
        """#.utf8))
        let turns = [
            TurnItem(id: "one", prompt: "", sentAt: "", events: [AgentEventItem(type: "permission", requestId: "old", command: "pwd")], status: "completed"),
            TurnItem(id: "two", prompt: "", sentAt: "", events: events, status: "stopped")
        ]
        let thread = ThreadItem(id: "thread", title: "Thread", provider: .agy, cwd: "/tmp", createdAt: "", updatedAt: "", status: .stopped, turns: turns, crashRecovery: recovery)
        XCTAssertEqual(thread.approvalRecoveryOperation(requestId: "a"), "git status\ngit diff")
        XCTAssertEqual(thread.approvalRecoveryOperation(requestId: "b"), "mcp example list {}")
        XCTAssertEqual(thread.approvalRecoveryOperation(requestId: "c"), "shell git push …")
        XCTAssertNil(thread.approvalRecoveryOperation(requestId: "d"))
        XCTAssertNil(thread.approvalRecoveryOperation(requestId: "old"))
    }

    func testRecoveryLocaleAndUnknownReason() {
        let recovery = CrashRecoveryInfo(originTurnId: "one", interruptedTurnId: "two", status: "manual_required", attempts: 0, maxAttempts: 1, reason: "approval_outcome_unknown", updatedAt: "")
        XCTAssertTrue(recovery.isApprovalOutcomeUnknown)
        let thread = ThreadItem(id: "thread", title: "Thread", provider: .agy, cwd: "/tmp", createdAt: "", updatedAt: "", status: .stopped, crashRecovery: recovery)
        XCTAssertFalse(thread.needsManualCrashResume)
        XCTAssertNotEqual(UIString.approvalConfirmAction.text(.english), UIString.approvalConfirmAction.text(.japanese))
    }
}

final class ApprovalTemplateTests: XCTestCase {
    func testBundledReviewTemplates() throws {
        let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
            .deletingLastPathComponent().deletingLastPathComponent().appendingPathComponent("Prompts/Templates")
        for session in [true, false] {
            for japanese in [true, false] {
                let file = (session ? "session" : "http") + (japanese ? "-japanese.txt" : "-english.txt")
                let source = try String(contentsOf: root.appendingPathComponent(file), encoding: .utf8)
                let preview = ApprovalPrompts.template(session: session, japanese: japanese)
                XCTAssertEqual(preview, source.trimmingCharacters(in: .whitespacesAndNewlines))
                XCTAssertEqual(preview.contains("{{notes}}"), session)
                XCTAssertEqual(preview.contains("{{operation}}"), session)
            }
        }
    }
}
