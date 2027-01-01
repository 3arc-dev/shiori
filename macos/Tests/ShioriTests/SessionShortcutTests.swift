import AppKit
@testable import ShioriCore
import SwiftUI
import XCTest
@testable import ShioriApp

final class SessionShortcutTests: XCTestCase {
    func testKeymapScopesAlternativesAndValidation() throws {
        let map = try Keymap("""
        # Navigation
        sidebar.down j down
        messages.up j
        prompt.send ctrl+return
        app.stop none
        """)
        XCTAssertEqual(map.action("sidebar", KeyStroke("j", [])), "down")
        XCTAssertEqual(map.action("sidebar", KeyStroke(.downArrow, [])), "down")
        XCTAssertEqual(map.action("messages", KeyStroke("j", [])), "up")
        XCTAssertEqual(map.action("prompt", KeyStroke(.return, .control)), "send")
        XCTAssertNil(map.action("prompt", KeyStroke(.return, [])))
        XCTAssertNil(map.shortcut("app.stop"))
        for invalid in ["sidebar.up j", "sidebar.down k", "unknown j", "sidebar.up ctrl+oops"] {
            XCTAssertThrowsError(try Keymap("sidebar.down j\n" + invalid)) {
                XCTAssertTrue($0.localizedDescription.contains("Line 2"))
            }
        }
    }

    @MainActor
    func testPrefixRebindingConsumesOnlyOneCommandAndItsRepeats() throws {
        _ = NSApplication.shared
        var keys = SessionShortcutKeys()
        let standard = try Keymap(Keymap.defaults)
        let custom = try Keymap(Keymap.defaults.replacingOccurrences(of: "ctrl+b", with: "ctrl+g"))

        func key(_ value: String, _ code: UInt16, _ time: TimeInterval,
                 modifiers: NSEvent.ModifierFlags = [], type: NSEvent.EventType = .keyDown,
                 repeats: Bool = false) throws -> NSEvent {
            try XCTUnwrap(NSEvent.keyEvent(
                with: type, location: .zero, modifierFlags: modifiers, timestamp: time, windowNumber: 0,
                context: nil, characters: value, charactersIgnoringModifiers: value, isARepeat: repeats, keyCode: code
            ))
        }
        for shortcut in [SessionShortcut.sidebar, .messages] {
            let command = try key(shortcut == .sidebar ? "s" : "m", shortcut == .sidebar ? 1 : 46, 0.2)
            let prefix = try key("b", 11, 0.1, modifiers: .control)
            XCTAssertEqual(keys.handle(command, map: standard, enabled: true), .pass)
            XCTAssertEqual(keys.handle(prefix, map: standard, enabled: true), .consume)
            XCTAssertEqual(keys.handle(command, map: standard, enabled: false), .pass)
            XCTAssertEqual(keys.handle(command, map: standard, enabled: true), .pass)
            XCTAssertEqual(keys.handle(prefix, map: standard, enabled: true), .consume)
            XCTAssertEqual(keys.handle(command, map: standard, enabled: true), .run(shortcut))
        }
        XCTAssertEqual(keys.handle(try key("b", 11, 1, modifiers: .control), map: custom, enabled: true), .pass)
        XCTAssertEqual(keys.handle(try key("g", 5, 2, modifiers: .control), map: custom, enabled: true), .consume)
        XCTAssertEqual(keys.handle(try key("g", 5, 2.1, type: .keyUp), map: custom, enabled: true), .consume)
        XCTAssertEqual(keys.handle(try key(" ", 49, 2.2), map: custom, enabled: true), .run(.search))
        XCTAssertEqual(keys.handle(try key(" ", 49, 2.3, repeats: true), map: custom, enabled: false), .consume)
        XCTAssertEqual(keys.handle(try key(" ", 49, 2.4, type: .keyUp), map: custom, enabled: false), .consume)
        XCTAssertEqual(keys.handle(try key("n", 45, 2.5), map: custom, enabled: true), .pass)

        XCTAssertEqual(keys.handle(try key("g", 5, 3, modifiers: .control), map: custom, enabled: true), .consume)
        XCTAssertEqual(keys.handle(try key("g", 5, 3.1, type: .keyUp), map: custom, enabled: true), .consume)
        XCTAssertEqual(keys.handle(try key("N", 45, 3.2, modifiers: .shift), map: custom, enabled: true), .run(.newProject))
        XCTAssertEqual(keys.handle(try key("g", 5, 4, modifiers: .control), map: custom, enabled: true), .consume)
        XCTAssertEqual(keys.handle(try key("f", 3, 5.6), map: custom, enabled: true), .pass)
    }

    func testPaneNavigationDefaults() throws {
        let map = try Keymap(Keymap.defaults)
        XCTAssertTrue(map.traversesSidebar)
        XCTAssertFalse(try Keymap("messages.settings shift+tab").traversesSidebar)
        XCTAssertFalse(try Keymap("sidebar.messages none\nsidebar.previousField shift+tab").traversesSidebar)
        XCTAssertEqual(map.action("sidebar", KeyStroke(.tab, [])), "messages")
        XCTAssertEqual(map.action("sidebar", KeyStroke(.tab, .shift)), "previousField")
        XCTAssertEqual(map.action("messages", KeyStroke(.tab, .shift)), "sidebar")
        XCTAssertEqual(map.action("messages", KeyStroke("h", [])), "sidebar")
        XCTAssertEqual(map.action("sidebar", KeyStroke("h", [])), "left")
        XCTAssertEqual(map.action("sidebar", KeyStroke(.leftArrow, [])), "left")
        XCTAssertEqual(map.action("sidebar", KeyStroke("l", [])), "right")
        XCTAssertEqual(map.action("sidebar", KeyStroke(.rightArrow, [])), "right")
        XCTAssertEqual(map.action("completion", KeyStroke(.tab, [])), "confirm")
    }

    func testSidebarPageAndBoundaryMotions() {
        var cursor = SidebarCursor()
        func press(_ action: String?) -> String? {
            cursor.navigate(action, in: ["a", "b", "c", "d"], selected: "a", halfPage: 2, repeating: false)
            return cursor.id
        }
        XCTAssertEqual(press("halfDown"), "c")
        XCTAssertEqual(press("bottom"), "d")
        XCTAssertEqual(press("halfUp"), "b")
        XCTAssertEqual(press("topTwice"), "b")
        XCTAssertEqual(press(nil), "b")
        XCTAssertEqual(press("topTwice"), "b")
        XCTAssertEqual(press("topTwice"), "a")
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

    @MainActor
    func testSessionSearchSubmitsBeforeOpeningResult() throws {
        _ = NSApplication.shared
        var selected: String?
        let view = SessionSearchView(threads: [
            makeThread(id: "ab12", title: "Update release notes", cwd: "/tmp/Example"),
            makeThread(id: "cd34", title: "Review sidebar navigation", cwd: "/tmp/Example"),
        ], projects: [], onSelect: { selected = $0 }, onCancel: {})
        let host = NSHostingView(rootView: view)
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 620, height: 420),
                              styleMask: .borderless, backing: .buffered, defer: false)
        window.contentView = host
        window.layoutIfNeeded()
        func searchField(in view: NSView) -> FocusableSearchTextField? {
            if let field = view as? FocusableSearchTextField { return field }
            return view.subviews.lazy.compactMap { searchField(in: $0) }.first
        }
        let field = try XCTUnwrap(searchField(in: host))
        let coordinator = try XCTUnwrap(field.delegate as? PopoverSearchField.Coordinator)
        field.stringValue = "sidebar"
        coordinator.controlTextDidChange(Notification(name: NSControl.textDidChangeNotification, object: field))
        func submit(repeating: Bool = false) {
            let event = NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: [],
                timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber, context: nil,
                characters: "\r", charactersIgnoringModifiers: "\r", isARepeat: repeating, keyCode: 36)!
            XCTAssertTrue(coordinator.handleKeyDown(event))
            host.layoutSubtreeIfNeeded()
        }
        submit()
        XCTAssertNil(selected)
        submit(repeating: true)
        XCTAssertNil(selected)
        submit()
        XCTAssertEqual(selected, "cd34")
    }

    func testSearchUsesCurrentProjectNameForWorktree() {
        let project = ProjectItem(id: "p1", name: "Marigold", cwd: "/tmp/repo")
        var thread = makeThread(id: "ab12", title: "Review", cwd: "/tmp/repo-wt")
        thread.project = ProjectRef(id: project.id, name: "Old")
        let results = SessionSearchResult.matching("Marigold", threads: [thread], projects: [project])
        XCTAssertEqual(results.map(\.project), ["Marigold"])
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
