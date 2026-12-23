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
        for shortcut in [SessionShortcut.sidebar, .messages] {
            let command = try key(shortcut.rawValue, shortcut == .sidebar ? 1 : 46, 0.2)
            let prefix = try key("b", 11, 0.1, modifiers: .control)
            XCTAssertEqual(keys.handle(command, prefix: "B", enabled: true), .pass)
            XCTAssertEqual(keys.handle(prefix, prefix: "B", enabled: true), .consume)
            XCTAssertEqual(keys.handle(command, prefix: "B", enabled: false), .pass)
            XCTAssertEqual(keys.handle(command, prefix: "B", enabled: true), .pass)
            XCTAssertEqual(keys.handle(prefix, prefix: "B", enabled: true), .consume)
            XCTAssertEqual(keys.handle(command, prefix: "B", enabled: true), .run(shortcut))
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

    func testSidebarCursorTracksVisibleRowsWithoutWrapping() {
        var cursor = SidebarCursor()
        let ids = ["a", "b", "c"]
        cursor.move(in: ids, selected: "b")
        XCTAssertEqual(cursor.id, "b")
        cursor.move(in: ids, selected: "b", by: 1)
        XCTAssertEqual(cursor.id, "c")
        cursor.move(in: ids, selected: "b", by: 1)
        XCTAssertEqual(cursor.id, "c")
        cursor.move(in: ["c", "a"], selected: "b", by: -1)
        XCTAssertEqual(cursor.id, "c")
        cursor.move(in: ["a"], selected: "b")
        XCTAssertEqual(cursor.id, "a")
        cursor.move(in: [], selected: "b")
        XCTAssertNil(cursor.id)
    }

    @MainActor
    func testNextUnreadWrapsAndSkipsTheCurrentSession() throws {
        let suite = "UnreadShortcut.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        defaults.set(["b": 1], forKey: "shiori.readTurnCounts.v1")
        let store = AppStore(defaults: defaults)
        store.threads = ["a", "b", "c"].map { id in
            var thread = makeThread(id: id, title: id, cwd: "/tmp/tool")
            thread.finishedTurnCount = 1
            return thread
        }
        let unread = store.groupedThreads.flatMap(\.threads).filter(store.isThreadUnread)
        XCTAssertEqual(unread.count, 2)
        store.selectedThreadId = unread.last?.id
        XCTAssertEqual(store.nextUnreadId, unread.first?.id)
        store.markThreadRead(ThreadReadPosition(try XCTUnwrap(unread.first)))
        XCTAssertNil(store.nextUnreadId)
    }

    func testSharedHandoffVisitRetainsOwnerAcrossRefreshAndHistoryNavigation() {
        var history = SessionVisitHistory()
        let ref = ThreadRef(machineId: "owner", threadId: "legacy")
        history.record("parent")
        history.record("legacy", ref: ref)
        XCTAssertEqual(history.expectedRef(for: "legacy"), ref)
        history.record("other")
        XCTAssertNil(history.expectedRef(for: "legacy"))
        XCTAssertEqual(history.target(older: true)?.ref, ref)
        history.visit(1)
        history.record("legacy")
        XCTAssertEqual(history.expectedRef(for: "legacy"), ref)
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

    @MainActor
    func testSidebarAndSessionSearchUseTheSameTerms() {
        let store = AppStore()
        store.projects = [ProjectItem(id: "p", name: "Marigold", cwd: "/tmp/repo")]
        store.threads = [makeThread(id: "abc123", title: "Review task list", cwd: "/tmp/repo")]
        for term in ["#AB", "Marigold list", "review LIST", "codex", "repo"] {
            store.searchQuery = term
            XCTAssertEqual(store.groupedThreads.flatMap(\.threads).map(\.id), ["abc123"], term)
            XCTAssertEqual(SessionSearchResult.matching(term, threads: store.threads, projects: store.projects).map(\.id), ["abc123"], term)
        }
    }

    func testSearchPrefersBareFullUUIDOverTitleMatch() {
        let id = "01234567-89ab-4cde-8012-3456789abcde"
        let threads = [
            makeThread(id: "other", title: id, cwd: "/tmp/repo"),
            makeThread(id: id, title: "Target", cwd: "/tmp/repo"),
        ]
        XCTAssertEqual(SessionSearchResult.matching(" \(id.uppercased()) ", threads: threads, projects: []).map(\.id), [id])
        XCTAssertEqual(SessionSearchResult.matching(id, threads: [threads[0]], projects: []).map(\.id), ["other"])
        XCTAssertEqual(SessionSearchResult.matching("01234567", threads: threads, projects: []).map(\.id), ["other"])
    }

    func testSearchMatchesProjectAndTitleAndUsesFullIDs() {
        let project = ProjectItem(id: "p1", name: "\u{7BA1}\u{7406}\u{30C4}\u{30FC}\u{30EB}", cwd: "/tmp/tool")
        let threads = [
            makeThread(id: "ab12", title: "\u{30AD}\u{30FC}\u{30DC}\u{30FC}\u{30C9} \u{64CD}\u{4F5C}", cwd: project.cwd),
            makeThread(id: "ab34", title: "Unrelated task", cwd: project.cwd),
        ]
        func matches(_ query: String) -> [String] {
            SessionSearchResult.matching(query, threads: threads, projects: [project]).map(\.id)
        }
        XCTAssertEqual(matches("\u{7BA1}\u{7406} \u{30AD}\u{30FC}\u{30DC}\u{30FC}\u{30C9}"), ["ab12"])
        XCTAssertEqual(matches("#AB"), ["ab12", "ab34"])
        XCTAssertEqual(matches("#:AB1"), ["ab12"])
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
                text: .constant(""), placeholder: "Search", focusTrigger: 0, tabMovesSelection: enabled,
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
