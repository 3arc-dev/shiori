import Foundation
import ShioriCore
import XCTest
@testable import ShioriApp

final class RenameThreadTests: XCTestCase {
    func testNormalizeTitleHandlesWhitespaceNewlinesAndMaxLength() {
        let japaneseTitle = "\u{30BB}\u{30C3}\u{30B7}\u{30E7}\u{30F3}\u{540D}"
        XCTAssertEqual(ThreadItem.normalizeTitle("  \(japaneseTitle)  "), japaneseTitle)
        XCTAssertEqual(ThreadItem.normalizeTitle("1\u{884C}\u{76EE}\r\n2\u{884C}\u{76EE}\n3\u{884C}\u{76EE}\t4\u{5217}\u{76EE}"), "1\u{884C}\u{76EE} 2\u{884C}\u{76EE} 3\u{884C}\u{76EE} 4\u{5217}\u{76EE}")
        XCTAssertEqual(ThreadItem.normalizeTitle("   \n\t  "), "")

        let overLimit = String(repeating: "\u{3042}", count: 95)
        XCTAssertEqual(ThreadItem.trimmedTitleLength(overLimit), 95)
        XCTAssertEqual(ThreadItem.normalizeTitle(overLimit), String(repeating: "\u{3042}", count: ThreadItem.maxTitleLength))
    }

    @MainActor
    func testAppStoreRenameThreadUpdatesLocalStateAndRejectsBlank() async {
        let store = AppStore()
        let thread = ThreadItem(
            id: "11111111-1111-4111-8111-111111111111",
            shortId: "11",
            title: "Original title",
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
        XCTAssertEqual(store.selectedThread?.title, "Original title")

        let japaneseTitle = "\u{65B0}\u{3057}\u{3044}\u{30BB}\u{30C3}\u{30B7}\u{30E7}\u{30F3}\u{540D}"
        let titleDetails = "\u{8A73}\u{7D30}"
        let okErr = await store.renameThread(id: thread.id, title: "  \(japaneseTitle)\n\(titleDetails)  ")
        XCTAssertNil(okErr)
        let expectedTitle = "\(japaneseTitle) \(titleDetails)"
        XCTAssertEqual(store.selectedThread?.title, expectedTitle)
        XCTAssertEqual(store.threads.first?.title, expectedTitle)
    }
}
