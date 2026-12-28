import Foundation
import ShioriCore
import XCTest

final class ShortIdTests: XCTestCase {
    func testMessageThreadLinksUseOnlyExistingDisplayIDsInProse() throws {
        let threads = ["7b", "5a5", "123"].map { (short: String) in
            ThreadItem(id: short + "123-full", shortId: short, title: "", provider: .codex,
                       cwd: "/", createdAt: "", updatedAt: "", status: .idle)
        }
        let links = MessageThreadLinks(threads) { _ in }
        let prose = "## 見出し\n\n👋 #:7Bと **#5a5** #123は#:123で #:ab #:7b1 #:5a ##:7b foo#:7b https://example.com/#:7b `#:7b` [#:7b](https://example.com)"
        let source = prose + "\n\n```swift\n#:7b\n```\n\n~~~\n#5a5\n~~~"
        let prompt = links.prompt(source)
        XCTAssertEqual(String(prompt.characters), source)
        func targets(_ text: AttributedString) -> [String] {
            text.runs.compactMap { $0.link.flatMap(parseShioriThreadURL) }
        }
        XCTAssertEqual(targets(prompt), threads.map(\.id))
        guard case .paragraphs(let paragraphs) = markdownSegments(prose, threadLinks: links)?.first else {
            return XCTFail("Missing paragraphs")
        }
        XCTAssertEqual(paragraphs.flatMap { targets($0.text) }, threads.map(\.id))
        XCTAssertEqual(paragraphs.last?.text.runs.last?.link?.host, "example.com")
        XCTAssertTrue(targets(MessageThreadLinks([threads[0], threads[0]]) { _ in }.prompt("#:7b")).isEmpty)
    }

    @MainActor
    func testMachineQualifiedReferencesAreConsistentAndFailClosed() throws {
        var local = ThreadItem(id: "ab123", shortId: "ab", title: "", provider: .codex, cwd: "/",
                               createdAt: "", updatedAt: "", status: .idle, ownerMachineId: "local")
        local.ownerPrefix = "m"
        var peer = local
        peer.id = "ab456"
        peer.ownerMachineId = "other"
        peer.ownerPrefix = "d2"
        let threads = [local, peer]
        XCTAssertEqual(local.sidebarSessionID, "m#:ab")
        XCTAssertTrue(SessionQuery("D2#:AB").matches(peer))
        XCTAssertFalse(SessionQuery("D2#:AB").matches(local))
        XCTAssertEqual(resolveSessionLink("m#:AB", threads: threads), .found(local.id))
        XCTAssertEqual(resolveSessionLink("d2#:ab123", threads: threads), .missing)
        XCTAssertEqual(resolveSessionLink("ab", threads: threads), .ambiguous)
        XCTAssertEqual(resolveSessionLink("x#:ab", threads: threads), .missing)
        XCTAssertEqual(parseShioriThreadURL(URL(string: "shiori://session/d2%23:ab")!), "d2#:ab")
        var selected: String?
        let links = MessageThreadLinks(threads) { selected = $0 }
        XCTAssertTrue(links.open(URL(string: "shiori://session/D2%23:AB")!))
        XCTAssertEqual(selected, peer.id)
        XCTAssertFalse(links.open(URL(string: "shiori://session/x%23:ab")!))
        let text = links.prompt("m#:ab D2#:AB x#:ab #:ab foo#:ab \u{65E5}m#:ab")
        XCTAssertEqual(text.runs.compactMap { $0.link.flatMap(parseShioriThreadURL) }, [local.id, peer.id, local.id])
        peer.ownerPrefix = "m"
        XCTAssertEqual(resolveSessionLink("m#:ab1", threads: [local, peer]), .ambiguous)
        XCTAssertFalse(MessageThreadLinks([local, peer]) { _ in }.prompt("m#:ab").runs.contains { $0.link != nil })
    }

    func testThreadItemDecodesShortIdAndFallsBackToPrefix() throws {
        let withShortJSON = Data("""
        {
          "id": "a3f9c120-1111-4111-8111-111111111111",
          "shortId": "a3f",
          "title": "Test thread",
          "provider": "codex",
          "cwd": "/tmp",
          "createdAt": "2026-12-03T00:00:00.000Z",
          "updatedAt": "2026-12-03T00:00:00.000Z",
          "status": "idle"
        }
        """.utf8)
        let withShort = try JSONDecoder().decode(ThreadItem.self, from: withShortJSON)
        XCTAssertEqual(withShort.shortId, "a3f")
        XCTAssertEqual(withShort.displayShortId, "a3f")

        let withoutShortJSON = Data("""
        {
          "id": "B4E10000-1111-4111-8111-111111111111",
          "title": "Response from an older core",
          "provider": "claude",
          "cwd": "/tmp",
          "createdAt": "2026-12-03T00:00:00.000Z",
          "updatedAt": "2026-12-03T00:00:00.000Z",
          "status": "idle"
        }
        """.utf8)
        let withoutShort = try JSONDecoder().decode(ThreadItem.self, from: withoutShortJSON)
        XCTAssertNil(withoutShort.shortId)
        XCTAssertEqual(withoutShort.displayShortId, "b4")
    }
}
