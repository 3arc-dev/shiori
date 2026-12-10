import Foundation
import ShioriCore
import XCTest

final class ShortIdTests: XCTestCase {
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
