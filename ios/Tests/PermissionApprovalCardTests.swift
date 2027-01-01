import XCTest
import ShioriShared
@testable import ShioriIOS

final class PermissionApprovalCardTests: XCTestCase {
    private func decodeDetails(_ json: String) throws -> MobileThreadDetails {
        try JSONDecoder().decode(MobileThreadDetails.self, from: Data(json.utf8))
    }

    private func commandRequest() throws -> MobileThreadDetails {
        try decodeDetails("""
        {
          "id": "t1", "title": "Review changes", "provider": "codex",
          "updatedAt": "2026-01-01T00:00:00Z", "status": "waiting_permission",
          "canAnswerPermission": true,
          "turns": [{
            "id": "turn-1", "prompt": "Test changes", "sentAt": "2026-01-01T00:00:00Z", "status": "running",
            "events": [{
              "type": "permission", "requestId": "req-1", "title": "go test ./...",
              "approvalContext": {"justification": "Verify the new search behavior.", "steps": ["test"]},
              "approvalSummary": "Run the project test suite.",
              "options": [
                {"optionId": "accept", "name": "Allow", "kind": "allow_once"},
                {"optionId": "decline", "name": "Deny", "kind": "reject_once"}
              ]
            }]
          }]
        }
        """)
    }

    func testPendingCommandIncludesDetailsAndSummaryWithoutReason() throws {
        guard case .pending(let items, _) = PermissionApprovalState.resolve(
            detail: try commandRequest(), connection: .online, language: .japanese
        ) else { return XCTFail("Expected a pending command") }
        let item = try XCTUnwrap(items.first)
        let context = try XCTUnwrap(item.context)
        XCTAssertEqual(context.justification, "Verify the new search behavior.")
        XCTAssertEqual(context.steps, ["test"])
        XCTAssertEqual(item.approvalSummary, "Run the project test suite.")
        XCTAssertNil(item.approvalReason)
        XCTAssertEqual(item.options.map { $0.remoteLabel(.japanese, among: item.options) }, ["許可", "拒否"])
    }

    private func withLanguage(_ raw: String, _ body: () throws -> Void) rethrows {
        let key = UILanguage.defaultsKey
        let original = UserDefaults.standard.string(forKey: key)
        UserDefaults.standard.set(raw, forKey: key)
        defer { if let original { UserDefaults.standard.set(original, forKey: key) } else { UserDefaults.standard.removeObject(forKey: key) } }
        try body()
    }

    // A decided model audit never becomes an answer card, even when the core
    // carries the complete audit schema on the same turn.
    func testResolveExcludesModelDecisionAuditWithFullSchema() throws {
        let detail = try decodeDetails("""
        {
          "id": "t1", "title": "Thread", "provider": "codex",
          "updatedAt": "2026-01-01T00:00:00Z", "status": "waiting_permission",
          "executionOwner": "daemon", "canAnswerPermission": true,
          "turns": [{
            "id": "turn-1", "prompt": "run", "sentAt": "2026-01-01T00:00:00Z", "status": "running",
            "events": [
              {
                "type": "permission", "requestId": "audit-1", "title": "Shell command",
                "autoApproved": true, "autoApprovedReason": "model", "reasonCode": "allowed",
                "model": "redacted", "command": "pwd", "latencyMs": 12,
                "timestamp": "2026-01-01T00:00:01Z", "outcome": "response_sent",
                "masked": false, "decision": "allow_once", "options": []
              },
              {
                "type": "permission", "requestId": "req-1", "title": "Control Terminal",
                "approvalDanger": 90, "approvalDangerThreshold": 0,
                "options": [
                  {"optionId": "accept-1", "name": "Allow", "kind": "allow_once"},
                  {"optionId": "decline-1", "name": "Deny", "kind": "reject_once"}
                ]
              }
            ]
          }]
        }
        """)
        guard case .pending(let items, _) = PermissionApprovalState.resolve(detail: detail, connection: .online) else {
            return XCTFail("expected pending state")
        }
        XCTAssertEqual(items.map(\.requestID), ["req-1"])
        XCTAssertEqual(items.first?.danger, ApprovalDanger(90, threshold: 0))
        XCTAssertEqual(items.first?.danger?.warns, true)
    }

    func testResolveExtractsMultiplePendingPermissionsWithMetadataAndExcludesResolvedOrAutoApproved() throws {
        let detail = try decodeDetails("""
        {
          "id": "t1",
          "title": "Thread",
          "provider": "codex",
          "updatedAt": "2026-01-01T00:00:00Z",
          "status": "waiting_permission",
          "executionOwner": "daemon",
          "canAnswerPermission": true,
          "turns": [
            {
              "id": "turn-1",
              "prompt": "run",
              "sentAt": "2026-01-01T00:00:00Z",
              "status": "running",
              "events": [
                {
                  "type": "permission",
                  "requestId": "auto-1",
                  "title": "Auto",
                  "autoApproved": true,
                  "options": [{"optionId": "accept", "name": "Allow", "kind": "allow_once"}]
                },
                {
                  "type": "permission",
                  "requestId": "done-1",
                  "title": "Done",
                  "decision": "accept",
                  "options": [{"optionId": "accept", "name": "Allow", "kind": "allow_once"}]
                },
                {
                  "type": "permission",
                  "requestId": "req-1",
                  "title": "Control Terminal",
                  "appName": "Terminal",
                  "bundleId": "com.apple.Terminal",
                  "serverName": "cua_repl",
                  "options": [
                    {"optionId": "accept-1", "name": "Allow", "kind": "allow_once"},
                    {"optionId": "decline-1", "name": "Deny", "kind": "reject_once"}
                  ]
                },
                {
                  "type": "permission",
                  "requestId": "req-2",
                  "title": "Start Subsession",
                  "serverName": "shiori",
                  "options": [
                    {"optionId": "accept-2", "name": "Allow", "kind": "allow_once"},
                    {"optionId": "decline-2", "name": "Deny", "kind": "reject_once"}
                  ]
                }
              ]
            }
          ]
        }
        """)

        let state = PermissionApprovalState.resolve(detail: detail, connection: .online, language: .english)
        guard case .pending(let items, let blockedReason) = state else {
            return XCTFail("expected pending state, got \(state)")
        }
        XCTAssertNil(blockedReason)
        XCTAssertEqual(items.count, 2)
        XCTAssertEqual(items[0].turnID, "turn-1")
        XCTAssertEqual(items[0].requestID, "req-1")
        XCTAssertEqual(items[0].metadataBadges(.english), ["App: Terminal (com.apple.Terminal)", "MCP: cua_repl"])
        XCTAssertEqual(items[0].options[0].approvalLabel(.english), "Allow")
        XCTAssertEqual(items[0].options[1].approvalLabel(.english), "Deny")

        XCTAssertEqual(items[1].requestID, "req-2")
        XCTAssertEqual(items[1].metadataBadges(.english), ["MCP: shiori"])
    }

    // A model-reason request is a decided audit, never a pending answer —
    // even when the autoApproved flag itself is missing or malformed.
    func testResolveExcludesModelReasonEvenMalformed() throws {
        let detail = try decodeDetails("""
        {
          "id": "t1", "title": "Thread", "provider": "codex",
          "updatedAt": "2026-01-01T00:00:00Z", "status": "waiting_permission",
          "executionOwner": "daemon", "canAnswerPermission": true,
          "turns": [{
            "id": "turn-1", "prompt": "run", "sentAt": "2026-01-01T00:00:00Z", "status": "running",
            "events": [
              {
                "type": "permission", "requestId": "audit-1", "title": "pwd",
                "autoApprovedReason": "model", "options": []
              },
              {
                "type": "permission", "requestId": "audit-2", "title": "pwd",
                "autoApproved": false, "autoApprovedReason": "Model ", "options": []
              },
              {
                "type": "permission", "requestId": "req-1", "title": "Control Terminal",
                "approvalDanger": 89, "approvalDangerThreshold": 0,
                "options": [
                  {"optionId": "accept-1", "name": "Allow", "kind": "allow_once"},
                  {"optionId": "decline-1", "name": "Deny", "kind": "reject_once"}
                ]
              }
            ]
          }]
        }
        """)
        guard case .pending(let items, _) = PermissionApprovalState.resolve(detail: detail, connection: .online) else {
            return XCTFail("expected pending state")
        }
        XCTAssertEqual(items.map(\.requestID), ["req-1"])
        XCTAssertEqual(items.first?.danger, ApprovalDanger(89, threshold: 0))
        XCTAssertEqual(items.first?.danger?.warns, false)
    }

    // Keep the full command visible alongside descriptive titles.
    func testResolveUsesTitleAndCommandFallback() throws {
        let detail = try decodeDetails("""
        {
          "id": "t1", "title": "Thread", "provider": "codex",
          "updatedAt": "2026-01-01T00:00:00Z", "status": "waiting_permission",
          "executionOwner": "daemon", "canAnswerPermission": true,
          "turns": [{
            "id": "turn-1", "prompt": "run", "sentAt": "2026-01-01T00:00:00Z", "status": "running",
            "events": [
              {
                "type": "permission", "requestId": "req-titled", "title": "Run tests",
                "command": "go test ./...",
                "options": [
                  {"optionId": "accept-1", "name": "Allow", "kind": "allow_once"},
                  {"optionId": "decline-1", "name": "Deny", "kind": "reject_once"}
                ]
              },
              {
                "type": "permission", "requestId": "req-cmd", "title": "",
                "command": "git status",
                "options": [
                  {"optionId": "accept-2", "name": "Allow", "kind": "allow_once"},
                  {"optionId": "decline-2", "name": "Deny", "kind": "reject_once"}
                ]
              }
            ]
          }]
        }
        """)
        guard case .pending(let items, _) = PermissionApprovalState.resolve(detail: detail, connection: .online) else {
            return XCTFail("expected pending state")
        }
        XCTAssertEqual(items.map(\.title), ["Run tests\ngo test ./...", "git status"])
    }

    func testResolveSingleRequestCompatibilityWithoutMetadata() throws {
        let detail = try decodeDetails("""
        {
          "id": "t1",
          "title": "Thread",
          "provider": "codex",
          "updatedAt": "2026-01-01T00:00:00Z",
          "status": "waiting_permission",
          "canAnswerPermission": true,
          "turns": [
            {
              "id": "turn-1",
              "prompt": "run",
              "sentAt": "2026-01-01T00:00:00Z",
              "status": "running",
              "events": [
                {
                  "type": "permission",
                  "requestId": "req-single",
                  "options": [{"optionId": "allow", "name": "Allow"}]
                }
              ]
            }
          ]
        }
        """)

        let state = PermissionApprovalState.resolve(detail: detail, connection: .online, language: .english)
        guard case .pending(let items, let blockedReason) = state else {
            return XCTFail("expected pending state, got \(state)")
        }
        XCTAssertNil(blockedReason)
        XCTAssertEqual(items.count, 1)
        XCTAssertEqual(items[0].title, "Permission Request")
        XCTAssertTrue(items[0].metadataBadges(.english).isEmpty)
        XCTAssertEqual(items[0].options[0].approvalLabel(.english), "Allow")
    }

    func testResolveUnavailableAndBlockedReasons() throws {
        let cliDetail = try decodeDetails("""
        {
          "id": "t1",
          "title": "Thread",
          "provider": "codex",
          "updatedAt": "2026-01-01T00:00:00Z",
          "status": "waiting_permission",
          "executionOwner": "cli",
          "canAnswerPermission": false,
          "turns": []
        }
        """)
        for language in [UILanguage.english, .japanese] {
            guard case .unavailable(let reason) = PermissionApprovalState.resolve(
                detail: cliDetail, connection: .online, language: language
            ) else { return XCTFail("expected unavailable for cli owner") }
            XCTAssertTrue(reason.contains(language == .english ? "Full" : "フル"))
            XCTAssertTrue(reason.contains("shiori remote scope DEVICE_ID full"))
            XCTAssertTrue(reason.contains("shiori remote allow-project PROJECT_ID on"))
        }

        let onlineDetail = try decodeDetails("""
        {
          "id": "t1",
          "title": "Thread",
          "provider": "codex",
          "updatedAt": "2026-01-01T00:00:00Z",
          "status": "waiting_permission",
          "canAnswerPermission": true,
          "turns": [
            {
              "id": "turn-1",
              "prompt": "run",
              "sentAt": "2026-01-01T00:00:00Z",
              "status": "running",
              "events": [
                {
                  "type": "permission",
                  "requestId": "req-1",
                  "title": "Approve",
                  "options": [{"optionId": "accept", "name": "Allow", "kind": "allow_once"}]
                }
              ]
            }
          ]
        }
        """)
        guard case .pending(let items, let reason) = PermissionApprovalState.resolve(detail: onlineDetail, connection: .offline, language: .japanese) else {
            return XCTFail("expected pending approval")
        }
        XCTAssertEqual(reason, "オフラインです。接続を確認してから回答してください。")
        XCTAssertEqual(items.first?.title, "Approve")
        XCTAssertEqual(items.first?.options.first?.name, "Allow")
        if case .pending(_, let blockedReason) = PermissionApprovalState.resolve(detail: onlineDetail, connection: .offline, language: .english) {
            XCTAssertTrue(blockedReason?.contains("offline") == true)
        } else {
            XCTFail("expected blockedReason when offline")
        }
    }
}
