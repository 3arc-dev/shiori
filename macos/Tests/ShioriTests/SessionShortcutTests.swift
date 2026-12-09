import AppKit
import ShioriCore
import XCTest
@testable import ShioriApp

final class SessionShortcutTests: XCTestCase {
    @MainActor
    func testPrefixRebindingConsumesOnlyOneCommandAndItsRepeats() throws {
        _ = NSApplication.shared
        var keys = SessionShortcutKeys()

        func key(_ value: String, _ code: UInt16, _ time: TimeInterval,
                 modifiers: NSEvent.ModifierFlags = [], type: NSEvent.EventType = .keyDown,
                 repeats: Bool = false) throws -> NSEvent {
            try XCTUnwrap(NSEvent.keyEvent(
                with: type, location: .zero, modifierFlags: modifiers, timestamp: time, windowNumber: 0,
                context: nil, characters: value, charactersIgnoringModifiers: value, isARepeat: repeats, keyCode: code
            ))
        }
        XCTAssertEqual(keys.handle(try key("b", 11, 1, modifiers: .control), prefix: "G", enabled: true), .pass)
        XCTAssertEqual(keys.handle(try key("g", 5, 2, modifiers: .control), prefix: "G", enabled: true), .consume)
        XCTAssertEqual(keys.handle(try key("g", 5, 2.1, type: .keyUp), prefix: "G", enabled: true), .consume)
        XCTAssertEqual(keys.handle(try key(" ", 49, 2.2), prefix: "G", enabled: true), .run(.search))
        XCTAssertEqual(keys.handle(try key(" ", 49, 2.3, repeats: true), prefix: "G", enabled: false), .consume)
        XCTAssertEqual(keys.handle(try key(" ", 49, 2.4, type: .keyUp), prefix: "G", enabled: false), .consume)
        XCTAssertEqual(keys.handle(try key("n", 45, 2.5), prefix: "G", enabled: true), .pass)

        XCTAssertEqual(keys.handle(try key("g", 5, 3, modifiers: .control), prefix: "G", enabled: true), .consume)
        XCTAssertEqual(keys.handle(try key("g", 5, 3.1, type: .keyUp), prefix: "G", enabled: true), .consume)
        XCTAssertEqual(keys.handle(try key("N", 45, 3.2, modifiers: .shift), prefix: "G", enabled: true), .run(.newProject))
        XCTAssertEqual(keys.handle(try key("g", 5, 4, modifiers: .control), prefix: "G", enabled: true), .consume)
        XCTAssertEqual(keys.handle(try key("f", 3, 5.6), prefix: "G", enabled: true), .pass)
    }

    func testHistoryBranchesAfterBackAndSkipsRemovedEntry() {
        var history = SessionVisitHistory()
        for id in ["A", "B", "C"] { history.record(id) }
        XCTAssertEqual(history.target(older: true)?.id, "B")
        history.visit(1)
        XCTAssertEqual(history.target(older: false)?.id, "C")
        history.record("B")
        XCTAssertEqual(history.target(older: false)?.id, "C")
        history.record("D")
        XCTAssertNil(history.target(older: false))
        history.remove("B")
        XCTAssertEqual(history.target(older: true)?.id, "A")
    }

    func testSearchMatchesProjectAndTitleAndUsesFullIDs() {
        let project = ProjectItem(id: "p1", name: "管理ツール", cwd: "/tmp/tool")
        let threads = [
            makeThread(id: "ab12", title: "キーボード 操作", cwd: project.cwd),
            makeThread(id: "ab34", title: "別件", cwd: project.cwd),
        ]
        func matches(_ query: String) -> [String] {
            SessionSearchResult.matching(query, threads: threads, projects: [project]).map(\.id)
        }
        XCTAssertEqual(matches("管理 キーボード"), ["ab12"])
        XCTAssertEqual(matches("#AB"), ["ab12", "ab34"])
        XCTAssertEqual(matches("#ab1"), ["ab12"])
        XCTAssertEqual(matches("#"), [])
    }

    @MainActor
    func testSearchFieldTabNavigationIsOptIn() {
        _ = NSApplication.shared
        let field = NSTextField()
        let editor = NSTextView()
        let tab = #selector(NSResponder.insertTab(_:))
        let backtab = #selector(NSResponder.insertBacktab(_:))
        var moves: [Int] = []

        for enabled in [false, true] {
            let coordinator = PopoverSearchField(
                text: .constant(""), placeholder: "検索", focusTrigger: 0, tabMovesSelection: enabled,
                onMoveDown: { moves.append(1) }, onMoveUp: { moves.append(-1) }, onSubmit: {}, onCancel: {}
            ).makeCoordinator()
            XCTAssertEqual(coordinator.control(field, textView: editor, doCommandBy: tab), enabled)
            XCTAssertEqual(coordinator.control(field, textView: editor, doCommandBy: backtab), enabled)
        }
        XCTAssertEqual(moves, [1, -1])
    }

    private func makeThread(id: String, title: String, cwd: String) -> ThreadItem {
        ThreadItem(id: id, title: title, provider: .codex, cwd: cwd, createdAt: "", updatedAt: "", status: .draft)
    }
}
