import Foundation
import ShioriShared
import XCTest

final class UILanguageTests: XCTestCase {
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
            "Codex replaced a command while its approval was under review."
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
