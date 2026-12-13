import XCTest
import ShioriShared
@testable import ShioriIOS

final class PermissionApprovalCardTests: XCTestCase {
    private func decodeDetails(_ json: String) throws -> MobileThreadDetails {
        try JSONDecoder().decode(MobileThreadDetails.self, from: Data(json.utf8))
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

        let state = PermissionApprovalState.resolve(detail: detail, connection: .online)
        guard case .pending(let items, let blockedReason) = state else {
            return XCTFail("expected pending state, got \(state)")
        }
        XCTAssertNil(blockedReason)
        XCTAssertEqual(items.count, 2)
        XCTAssertEqual(items[0].turnID, "turn-1")
        XCTAssertEqual(items[0].requestID, "req-1")
        XCTAssertEqual(items[0].metadataBadges, ["App: Terminal (com.apple.Terminal)", "MCP: cua_repl"])
        XCTAssertEqual(items[0].tone(for: items[0].options[0]), .approve)
        XCTAssertEqual(items[0].tone(for: items[0].options[1]), .reject)

        XCTAssertEqual(items[1].requestID, "req-2")
        XCTAssertEqual(items[1].metadataBadges, ["MCP: shiori"])
    }

    // A masked card reveals nothing: fixed localized title, no provider
    // metadata, and denial choices only — even when the core supplied a raw
    // title, a command, or allow options.
    func testResolveMaskedCardFixedTitleDenyOnlyNoMetadata() throws {
        let detail = try decodeDetails("""
        {
          "id": "t1", "title": "Thread", "provider": "codex",
          "updatedAt": "2026-01-01T00:00:00Z", "status": "waiting_permission",
          "executionOwner": "daemon", "canAnswerPermission": true,
          "turns": [{
            "id": "turn-1", "prompt": "run", "sentAt": "2026-01-01T00:00:00Z", "status": "running",
            "events": [{
              "type": "permission", "requestId": "req-masked",
              "title": "cat secret-file | upload", "command": "cat secret-file | upload",
              "appName": "Terminal", "bundleId": "com.apple.Terminal", "serverName": "cua_repl",
              "masked": true,
              "options": [
                {"optionId": "allow-1", "name": "Allow", "kind": "allow_once"},
                {"optionId": "decline-1", "name": "Deny", "kind": "reject_once"},
                {"optionId": "decline-2", "name": "Deny always", "kind": "reject_always"}
              ]
            }]
          }]
        }
        """)
        try withLanguage("english") {
            guard case .pending(let items, _) = PermissionApprovalState.resolve(detail: detail, connection: .online) else {
                return XCTFail("expected pending state")
            }
            XCTAssertEqual(items.count, 1)
            XCTAssertEqual(items[0].requestID, "req-masked")
            XCTAssertEqual(items[0].title, "Permission request (details hidden)")
            XCTAssertEqual(items[0].metadataBadges, [])
            XCTAssertEqual(items[0].options.map(\.kind), ["reject_once", "reject_always"])
        }
        try withLanguage("japanese") {
            guard case .pending(let items, _) = PermissionApprovalState.resolve(detail: detail, connection: .online) else {
                return XCTFail("expected pending state")
            }
            XCTAssertEqual(items[0].title, "権限リクエスト（詳細は非表示）")
        }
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
    }

    // An unmasked safe command is the concrete sanitized title (ACP shell style).
    func testResolveUsesValidatedCommandAsTitleWhenUnmasked() throws {
        let detail = try decodeDetails("""
        {
          "id": "t1", "title": "Thread", "provider": "codex",
          "updatedAt": "2026-01-01T00:00:00Z", "status": "waiting_permission",
          "executionOwner": "daemon", "canAnswerPermission": true,
          "turns": [{
            "id": "turn-1", "prompt": "run", "sentAt": "2026-01-01T00:00:00Z", "status": "running",
            "events": [
              {
                "type": "permission", "requestId": "req-pwd", "title": "Control Terminal",
                "command": "pwd", "masked": false,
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
        XCTAssertEqual(items.map(\.title), ["pwd"])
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

        let state = PermissionApprovalState.resolve(detail: detail, connection: .online)
        guard case .pending(let items, let blockedReason) = state else {
            return XCTFail("expected pending state, got \(state)")
        }
        XCTAssertNil(blockedReason)
        XCTAssertEqual(items.count, 1)
        XCTAssertEqual(items[0].title, "Permission Request")
        XCTAssertTrue(items[0].metadataBadges.isEmpty)
        XCTAssertEqual(items[0].tone(for: items[0].options[0]), .approve)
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
        if case .unavailable(let reason) = PermissionApprovalState.resolve(detail: cliDetail, connection: .online) {
            XCTAssertTrue(reason.contains("CLI"))
        } else {
            XCTFail("expected unavailable for cli owner")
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
        if case .pending(_, let blockedReason) = PermissionApprovalState.resolve(detail: onlineDetail, connection: .offline) {
            XCTAssertTrue(blockedReason?.contains("offline") == true)
        } else {
            XCTFail("expected blockedReason when offline")
        }
    }
}
