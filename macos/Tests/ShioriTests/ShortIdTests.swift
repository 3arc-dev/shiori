import Foundation
import ShioriCore
import XCTest

final class ShortIdTests: XCTestCase {
    func testMessageThreadLinksUseOnlyUniqueSessionReferencesInProse() throws {
        let threads = ["7b", "5a5", "123", "5a6"].map { (short: String) in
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
        let expected = [threads[0].id, threads[1].id, threads[2].id, threads[0].id]
        XCTAssertEqual(targets(prompt), expected)
        guard case .paragraphs(let paragraphs) = markdownSegments(prose, threadLinks: links)?.first else {
            return XCTFail("Missing paragraphs")
        }
        XCTAssertEqual(paragraphs.flatMap { targets($0.text) }, expected)
        XCTAssertEqual(paragraphs.last?.text.runs.last?.link?.host, "example.com")
        XCTAssertTrue(targets(MessageThreadLinks([threads[0], threads[0]]) { _ in }.prompt("#:7b")).isEmpty)
    }

    @MainActor
    func testMachineQualifiedReferencesAreConsistentAndFailClosed() throws {
        var local = ThreadItem(id: "ab123", shortId: "ab", title: "", provider: .codex, cwd: "/",
                               createdAt: "", updatedAt: "", status: .idle, ownerMachineId: "local")
        local.ownerPrefix = "m"
        var peer = local
        peer.id = "ab456000-1111-4111-8111-111111111111"
        peer.ownerMachineId = "other"
        peer.ownerPrefix = "d2"
        let threads = [local, peer]
        XCTAssertEqual(local.sidebarSessionID, "m#:ab")
        XCTAssertTrue(SessionQuery("D2#:AB").matches(peer))
        for query in ["#", "#:", "m#:", "D2#:"] {
            XCTAssertEqual(SessionQuery(query).idPrefix, "")
            XCTAssertFalse(SessionQuery(query).matches(peer))
        }
        XCTAssertNil(SessionQuery("abc#:").idPrefix)
        XCTAssertNil(parseShioriThreadURL(URL(string: "shiori://session/m%23:")!))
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
        XCTAssertTrue(links.open(URL(string: "shiori://session/d2%23:ab45")!))
        XCTAssertTrue(links.open(URL(string: "shiori://session/d2%23:\(peer.id)")!))
        XCTAssertFalse(links.open(URL(string: "shiori://session/m%23:\(peer.id)")!))
        XCTAssertFalse(links.open(URL(string: "shiori://session/%23:ab")!))
        let expanded = links.prompt("m#:ab1 d2#:\(peer.id) x#:\(peer.id)")
        XCTAssertEqual(expanded.runs.compactMap { $0.link.flatMap(parseShioriThreadURL) }, [local.id, peer.id])
        let text = links.prompt("m#:ab D2#:AB x#:ab #:ab foo#:ab \u{65E5}m#:ab")
        XCTAssertEqual(text.runs.compactMap { $0.link.flatMap(parseShioriThreadURL) }, [local.id, peer.id, local.id])
        var sibling = local
        sibling.id = "ab999"
        let sameOwner = MessageThreadLinks([local, sibling]) { selected = $0 }
        XCTAssertFalse(sameOwner.open(URL(string: "shiori://session/m%23:ab")!))
        XCTAssertTrue(sameOwner.open(URL(string: "shiori://session/m%23:ab9")!))
        XCTAssertEqual(selected, sibling.id)

        peer.ownerPrefix = "m"
        XCTAssertEqual(resolveSessionLink("m#:ab1", threads: [local, peer]), .ambiguous)
        let conflicting = MessageThreadLinks([local, peer]) { selected = $0 }
        XCTAssertFalse(conflicting.prompt("m#:ab m#:ab1 m#:\(peer.id)").runs.contains { $0.link != nil })
        XCTAssertFalse(conflicting.open(URL(string: "shiori://session/m%23:\(peer.id)")!))
        selected = nil
        XCTAssertTrue(conflicting.open(URL(string: "shiori://session/\(peer.id)")!))
        XCTAssertEqual(selected, peer.id)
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
