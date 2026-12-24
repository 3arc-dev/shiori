import Foundation
@testable import ShioriShared
import ShioriWire
import XCTest

final class UILanguageTests: XCTestCase {
    func testHistoryDeliveryWireValues() throws {
        let response = try Shiori_Local_V1_ListDevicesResponse(jsonString: #"""
        {"items":[{"id":"peer","name":"Linux","scope":"read-only","createdAt":"2026-01-01T00:00:00Z",
        "delivery":{"lastAccess":"2026-01-02T00:00:00Z","active":0,"batches":"0",
        "sentBytes":"4294967297","interrupted":"1","failed":"0"}}]}
        """#)
        let data = try WireModel.result(method: "remote.devices", response: response)
        let devices = try JSONDecoder().decode([RemoteDevice].self, from: data)
        let delivery = try XCTUnwrap(devices.first?.delivery)
        XCTAssertEqual(delivery.sentBytes, 4294967297)
        XCTAssertEqual(delivery.batches, 0)
        XCTAssertEqual(delivery.interrupted, 1)
    }

    func testDeviceAccessConfirmationIgnoresActivityButRejectsDowngrade() {
        let original = RemoteDevice(id: "peer", name: "Laptop", createdAt: "1", scope: .execute)
        let seen = RemoteDevice(id: "peer", name: "Laptop", createdAt: "1", lastSeenAt: "2", scope: .execute)
        let downgraded = RemoteDevice(id: "peer", name: "Laptop", createdAt: "1", scope: .readOnly)
        XCTAssertTrue(seen.matchesAccessConfirmation(original))
        XCTAssertFalse(downgraded.matchesAccessConfirmation(original))
    }

    func testHighRiskApproval() {
        XCTAssertTrue(isHighRiskApproval("high"))
        for risk in [nil, "", " ", " high ", "low", "medium", "unknown", "HIGH"] {
            XCTAssertFalse(isHighRiskApproval(risk))
        }
        XCTAssertEqual(UILanguage.english.approvalInsight(confidence: nil, risk: "high"), "Risk: High")
        XCTAssertEqual(UILanguage.japanese.approvalInsight(confidence: nil, risk: "high"), "リスク 高")
    }

    func testApprovalInsight() {
        let en = UILanguage.english
        let ja = UILanguage.japanese
        XCTAssertEqual(en.approvalInsight(confidence: 0.99, risk: "high"), "Decision confidence: 99% · Risk: High")
        XCTAssertEqual(ja.approvalInsight(confidence: 0, risk: nil), "判定の確信度 0%")
        XCTAssertEqual(ja.approvalInsight(confidence: nil, risk: "medium"), "リスク 中")
        XCTAssertEqual(en.approvalInsight(confidence: nil, risk: "low"), "Risk: Low")
        XCTAssertNil(en.approvalInsight(confidence: nil, risk: nil))
        XCTAssertNil(en.approvalInsight(confidence: 2, risk: "unknown"))
        let ask = "The reviewer requested manual approval."
        XCTAssertEqual(en.approvalMessage(ask), ask)
        XCTAssertEqual(ja.approvalMessage(ask), "モデルが手動承認を求めました。")
    }

    func testTimestampFollowsDisplayLanguage() {
        let date = Date(timeIntervalSince1970: 1_800_000_000)
        let japanese = UILanguage.japanese.timestamp(date, date: .abbreviated, time: .shortened)
        XCTAssertTrue(japanese.contains("2027年"))
        XCTAssertTrue(japanese.contains("月"))
        XCTAssertEqual(UILanguage.english.timestamp(date, date: .abbreviated, time: .shortened),
                       date.formatted(date: .abbreviated, time: .shortened))
    }

    func testPersistence() throws {
        let name = "UILanguageTests.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: name))
        defer { defaults.removePersistentDomain(forName: name) }
        XCTAssertEqual(UILanguage.stored(in: defaults), .system)
        UILanguage.japanese.save(in: defaults)
        XCTAssertEqual(UILanguage.stored(in: defaults), .japanese)
        UILanguage.english.save(in: defaults)
        XCTAssertEqual(UILanguage.stored(in: defaults), .english)
    }

    func testSystemResolution() {
        XCTAssertEqual(UILanguage.system.resolved(preferredLanguages: ["fr-FR", "ja-JP"]), .japanese)
        XCTAssertEqual(UILanguage.system.resolved(preferredLanguages: ["en-US", "ja-JP"]), .english)
        XCTAssertEqual(UILanguage.system.resolved(preferredLanguages: ["fr-FR"]), .english)
        XCTAssertEqual(UILanguage.japanese.resolved(preferredLanguages: ["en-US"]), .japanese)
    }

    func testCrashRecoveryMessagesFollowDisplayLanguage() {
        let message = "The approval outcome was reviewed. Resume only after checking the task state."
        var recovery = CrashRecoveryInfo(
            originTurnId: "1", interruptedTurnId: "1", status: "manual_required",
            attempts: 0, maxAttempts: 3, reason: "approval_resolved", error: message, updatedAt: ""
        )
        XCTAssertEqual(recovery.localizedError(.japanese), "承認した操作の結果は確認済みです。作業の状況を確認してから再開してください。")
        XCTAssertEqual(recovery.localizedError(.english), message)
        recovery.reason = "resume_failed"
        recovery.error = "Provider disconnected"
        XCTAssertEqual(recovery.localizedError(.japanese), recovery.error)
        recovery.error = nil
        XCTAssertNil(recovery.localizedError(.japanese))
    }

    func testApprovalContextReachesPendingRequest() throws {
        let json = #"""
        {"type":"permission","requestId":"r","command":"swift test","approvalContext":{
          "justification":"Verify the change.","steps":["xctest","redirect","tail:19","exitStatus"],
          "script":"check.sh","scriptNote":"Local checks","scriptSteps":["run:swift","partial"]}}
        """#
        let response = try Shiori_Session_V1_GetThreadResponse(
            jsonUTF8Data: Data(#"{"turns":[{"id":"t","prompt":"","sentAt":"","events":[\#(json)],"status":"running"}]}"#.utf8)
        )
        let data = try WireModel.result(method: "threads.get", response: response)
        struct Detail: Decodable { var turns: [TurnItem] }
        let turn = try XCTUnwrap(JSONDecoder().decode(Detail.self, from: data).turns.first)
        let thread = ThreadItem(id: "a", title: "", provider: .agy, cwd: "/repo", createdAt: "", updatedAt: "",
                                status: .waitingPermission, turns: [turn])
        let request = try XCTUnwrap(extractPendingPermissionRequests(from: thread).first)
        XCTAssertEqual(request.title, "swift test")
        let context = try XCTUnwrap(request.approvalContext)
        let ja = UILanguage.japanese.approvalDetails(context)
        XCTAssertEqual(ja.map(\.value), ["テスト結果の確認", "Verify the change.",
            "XCTest を実行 → 出力をファイルに保存 → 末尾 19 行を表示 → 保存した終了コードを返す",
            "check.sh", "Local checks", "swift を実行 → 一部のみ解析"])
        XCTAssertEqual(ja[4].label, "作者のコメント")
        let en = UILanguage.english.approvalDetails(context)
        XCTAssertEqual(en.first?.value, "Check test results")
        XCTAssertEqual(en.last?.value, "Run swift → Only partially analyzed")
        XCTAssertEqual(en[4].label, "Author’s comment")
    }

    func testUnknownScriptDoesNotInventPurposeOrJustification() throws {
        let json = #"{"script":"local.sh","steps":["script"]}"#
        let context = try JSONDecoder().decode(ApprovalContext.self, from: Data(json.utf8))
        XCTAssertEqual(UILanguage.japanese.approvalDetails(context).map(\.value), ["スクリプトを実行", "local.sh", "内容未確認"])
        XCTAssertEqual(UILanguage.english.approvalDetails(context).last?.value, "Contents unverified")
    }

    func testApprovalMessagesFollowDisplayLanguage() {
        let reason = "This request cannot be safely associated with a single shell approval."
        XCTAssertEqual(UILanguage.japanese.approvalMessage(reason), "承認対象のシェルコマンドを1件に特定できないため、手動で確認してください。")
        XCTAssertEqual(UILanguage.english.approvalMessage(reason), reason)
        XCTAssertEqual(UILanguage.system.approvalMessage(reason), UILanguage.system.resolved().approvalMessage(reason))
        XCTAssertEqual(UILanguage.japanese.approvalMessage("Merges a pull request."), "プルリクエストをマージします。")
        let push = "Could not verify an open PR by the signed-in GitHub user for this branch in the same repository."
        XCTAssertEqual(UILanguage.english.approvalMessage(push), push)
        XCTAssertTrue(UILanguage.japanese.approvalMessage(push).contains("オープン中の PR"))
        let scope = "Only a single explicit push from the current branch to the same non-default branch on the registered origin is eligible."
        XCTAssertTrue(UILanguage.japanese.approvalMessage(scope).contains("同名ブランチ"))
        for message in [
            "The Codex approval request contains unsupported metadata.",
            "The command targets an unverified Codex environment.",
            "The command directory is outside the session's approved worktrees.",
            "Codex replaced a command while its approval was under review.",
            "The approval review timed out before starting.",
            "The review could not start because approval settings could not be verified."
        ] {
            XCTAssertNotEqual(UILanguage.japanese.approvalMessage(message), message)
            XCTAssertEqual(UILanguage.english.approvalMessage(message), message)
        }
        let secret = "A potential secret was detected. Manual approval is required."
        XCTAssertEqual(UILanguage.english.approvalMessage(secret), secret)
        XCTAssertEqual(UILanguage.japanese.approvalMessage(secret), "秘密情報の可能性がある文字列を検出しました。手動承認が必要です。")
        XCTAssertEqual(UILanguage.japanese.approvalTitle("Sensitive operation"), "機密情報を含む可能性のある操作")
        XCTAssertEqual(UILanguage.japanese.approvalTitle("manual"), "manual")
        XCTAssertEqual(UILanguage.english.approvalHistoryLabel("denied"), "Denied")
        XCTAssertEqual(UILanguage.japanese.approvalHistoryLabel("denied"), "拒否")
        let modelText = "Review the changes to README.md first."
        XCTAssertEqual(UILanguage.japanese.approvalMessage(modelText), modelText)
    }

    func testEveryStringHasBothTranslations() {
        for key in UIString.allCases {
            XCTAssertFalse(key.text(.english).isEmpty, "Missing English: \(key)")
            XCTAssertFalse(key.text(.japanese).isEmpty, "Missing Japanese: \(key)")
        }
    }

    func testFormatPlaceholdersMatch() throws {
        let regex = try NSRegularExpression(pattern: "%([0-9]+\\$)?(lld|ld|d|@|f)")
        func placeholders(_ value: String) -> [String] {
            let range = NSRange(value.startIndex..., in: value)
            return regex.matches(in: value, range: range).compactMap {
                Range($0.range, in: value).map { String(value[$0]) }
            }.sorted()
        }
        for key in UIString.allCases {
            XCTAssertEqual(placeholders(key.text(.english)), placeholders(key.text(.japanese)), "Mismatch: \(key)")
        }
    }

}
