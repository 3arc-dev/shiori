import Foundation
import ShioriCore
import XCTest
@testable import ShioriApp

final class RenameThreadTests: XCTestCase {
    func testNormalizeTitleHandlesWhitespaceNewlinesAndMaxLength() {
        XCTAssertEqual(ThreadItem.normalizeTitle("  セッション名  "), "セッション名")
        XCTAssertEqual(ThreadItem.normalizeTitle("1行目\r\n2行目\n3行目\t4列目"), "1行目 2行目 3行目 4列目")
        XCTAssertEqual(ThreadItem.normalizeTitle("   \n\t  "), "")

        let overLimit = String(repeating: "あ", count: 95)
        XCTAssertEqual(ThreadItem.trimmedTitleLength(overLimit), 95)
        XCTAssertEqual(ThreadItem.normalizeTitle(overLimit), String(repeating: "あ", count: ThreadItem.maxTitleLength))
    }

    @MainActor
    func testAppStoreRenameThreadUpdatesLocalStateAndRejectsBlank() async {
        let store = AppStore()
        let thread = ThreadItem(
            id: "11111111-1111-4111-8111-111111111111",
            shortId: "11",
            title: "元のタイトル",
            provider: .codex,
            cwd: "/tmp",
            createdAt: "2026-12-03T00:00:00.000Z",
            updatedAt: "2026-12-03T00:00:00.000Z",
            status: .idle
        )
        store.threads = [thread]
        store.selectedThreadId = thread.id
        store.selectedThread = thread

        let blankErr = await store.renameThread(id: thread.id, title: "   \n ")
        XCTAssertNotNil(blankErr)
        XCTAssertEqual(store.selectedThread?.title, "元のタイトル")

        let okErr = await store.renameThread(id: thread.id, title: "  新しいセッション名\n詳細  ")
        XCTAssertNil(okErr)
        XCTAssertEqual(store.selectedThread?.title, "新しいセッション名 詳細")
        XCTAssertEqual(store.threads.first?.title, "新しいセッション名 詳細")
    }
}
