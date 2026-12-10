import XCTest
import ShioriShared
@testable import ShioriIOS

final class PermissionApprovalCardTests: XCTestCase {
    private func decodeDetails(_ json: String) throws -> MobileThreadDetails {
        try JSONDecoder().decode(MobileThreadDetails.self, from: Data(json.utf8))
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
