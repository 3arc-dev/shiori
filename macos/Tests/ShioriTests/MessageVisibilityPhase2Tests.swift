import AppKit
@testable import ShioriApp
import ShioriCore
import SwiftUI
import XCTest

@MainActor @Observable
private final class AppearanceTestHarness {
    var scheme: ColorScheme = .light
}

@MainActor
final class MessageVisibilityPhase2Tests: XCTestCase {
    func testBundledThemesAndAppearancePreferences() throws {
        let catalog = ColorTheme.catalog
        XCTAssertEqual(catalog.count, 374)
        XCTAssertEqual(Set(catalog.map(\.id)).count, catalog.count)
        XCTAssertTrue(catalog.allSatisfy { EditorPalette($0.value) != nil })
        let suite = "shiori.tests.themes.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        var draft = ThemePreferences.load(from: defaults)
        XCTAssertEqual(draft.selection(for: .dark), "nightfox")
        XCTAssertEqual(draft.selection(for: .light), "dayfox")
        XCTAssertEqual(draft.theme("nightfox")?.variant, "dark")
        XCTAssertEqual(draft.theme("dayfox")?.variant, "light")
        let yaml = (0..<16).map { String(format: "base%02X: %06x", $0, $0) }.joined(separator: "\n")
        let imported = try XCTUnwrap(ColorTheme(name: "Custom", yaml: yaml))
        for theme in catalog + [imported] {
            let palette = try XCTUnwrap(EditorPalette(theme.value))
            XCTAssertGreaterThanOrEqual(EditorPalette.contrast(palette.runningText, palette[13]), 4.5, theme.id)
            for surface in [palette[0], palette[1], palette.selection] {
                for secondary in [false, true] {
                    XCTAssertGreaterThanOrEqual(EditorPalette.contrast(palette.text(on: surface, secondary: secondary), surface), 4.5, theme.id)
                }
                for index in [4, 8, 9, 13] {
                    let mark = EditorPalette.symbol(palette[index], on: surface, fallback: palette[5])
                    XCTAssertGreaterThanOrEqual(EditorPalette.contrast(mark, surface), 3, theme.id)
                }
                XCTAssertGreaterThanOrEqual(EditorPalette.contrast(KeyboardFocusRing.stroke(palette, against: surface), surface), 3, theme.id)
            }
        }
        draft.imports.append(imported)
        draft.favorites.insert(imported.id)
        draft.select(imported.id, for: .dark)
        XCTAssertEqual(ThemePreferences.load(from: defaults), ThemePreferences())
        draft.save(for: .dark, to: defaults)
        XCTAssertEqual(ThemePreferences.load(from: defaults), draft)
        XCTAssertEqual(draft.recent.first, imported.id)
        draft.mode = .fixed
        draft.select("gruvbox-dark", for: .light)
        XCTAssertEqual(draft.selection(for: .dark), "gruvbox-dark")
        draft.save(for: .light, to: defaults)
        draft.save(for: .light, to: defaults)
        XCTAssertEqual(draft.recent, ["gruvbox-dark", imported.id, "dayfox"])
        draft.mode = .automatic
        XCTAssertEqual(draft.selection(for: .dark), imported.id)
        XCTAssertEqual(draft.selection(for: .light), "dayfox")
    }

    private func queuedThread(provider: ProviderKind = .codex) -> ThreadItem {
        let turn = TurnItem(id: "t1", prompt: "Review", sentAt: "", events: [
            AgentEventItem(type: "text", text: "Checking the results.")
        ], status: "running")
        var thread = ThreadItem(id: "queue", title: "Review", provider: provider, cwd: "/tmp",
                                createdAt: "", updatedAt: "", status: .running, turns: [turn])
        thread.queuedMessages = (1...3).map {
            QueuedMessage(id: "q\($0)", prompt: String(repeating: "Check the project. ", count: 200) + "End \($0)",
                          attachments: [PromptAttachment(text: "Attached note")])
        }
        return thread
    }

    private func sendKey(_ window: NSWindow, _ text: String, _ code: UInt16, _ flags: NSEvent.ModifierFlags = []) {
        for type in [NSEvent.EventType.keyDown, .keyUp] {
            let event = NSEvent.keyEvent(with: type, location: .zero, modifierFlags: flags,
                timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber, context: nil,
                characters: flags == .control ? (code == 32 ? "\u{15}" : "\u{04}") : text,
                charactersIgnoringModifiers: text, isARepeat: false, keyCode: code)!
            NSApp.sendEvent(event)
        }
        pumpRunLoop()
    }

    func testSidebarAllProjects() throws {
        let threads = ["Atlas", "Beacon", "Compass"].map {
            ThreadItem(id: $0, title: "Review changes", provider: .codex, cwd: "/example/" + $0,
                       createdAt: "", updatedAt: "", status: .running, turns: [])
        }
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!,
                             api: APIClient(transport: PermissionTransport(threads[0])))
        defer { store.shutdown() }
        store.isBooting = false
        store.threads = threads
        let groups = store.groupedThreads
        XCTAssertEqual(groups.count, 3)
        store.sidebarExpansion.expandedIds.insert(groups[0].id)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        window.makeKeyAndOrderFront(nil)
        let monitor = try XCTUnwrap(allDescendants(of: SessionShortcutMonitor.MonitorView.self, in: hosting).first)
        monitor.run?(.sidebar)
        pumpRunLoop()
        sendKey(window, "j", 38)
        sendKey(window, "j", 38)
        sendKey(window, "L", 37, .shift)
        XCTAssertEqual(store.sidebarExpansion.expandedIds, Set(groups.map(\.id)))
        sendKey(window, "j", 38)
        sendKey(window, "H", 4, .shift)
        XCTAssertTrue(store.sidebarExpansion.expandedIds.isEmpty)
        sendKey(window, "l", 37)
        XCTAssertEqual(store.sidebarExpansion.expandedIds, [groups[1].id])
        store.searchQuery = "Review"
        pumpRunLoop()
        sendKey(window, "L", 37, .shift)
        XCTAssertEqual(store.sidebarExpansion.expandedIds, [groups[1].id])
    }

    func testSidebarArchiveKeyConfirmsCursorSession() throws {
        let current = ThreadItem(id: "current", title: "Current", provider: .codex, cwd: "/tmp",
                                 createdAt: "", updatedAt: "2026-01-01", status: .idle)
        let other = ThreadItem(id: "other", title: "Other", provider: .codex, cwd: "/tmp",
                               createdAt: "", updatedAt: "", status: .idle)
        let store = makeTestStore(thread: current)
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: root.appendingPathComponent("local"), withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }
        try store.loadThreadPins(root: root)
        store.threads = [current, other]
        store.sidebarExpansion.expandedIds.insert(try XCTUnwrap(store.groupedThreads.first).id)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        window.makeKeyAndOrderFront(nil)
        let monitor = try XCTUnwrap(allDescendants(of: SessionShortcutMonitor.MonitorView.self, in: hosting).first)
        monitor.run?(.sidebar)
        pumpRunLoop()
        sendKey(window, "k", 40)
        sendKey(window, "x", 7)
        XCTAssertNil(store.pendingConfirmation)
        sendKey(window, "j", 38)
        sendKey(window, "j", 38)
        sendKey(window, "p", 35)
        XCTAssertEqual(store.pinnedThreadIds, [other.id])
        sendKey(window, "p", 35)
        XCTAssertTrue(store.pinnedThreadIds.isEmpty)
        sendKey(window, "x", 7)
        XCTAssertEqual(store.pendingConfirmation, .archiveThread(other))
        XCTAssertEqual(store.selectedThreadId, current.id)
        XCTAssertTrue(waitForLayout { window.attachedSheet?.firstResponder is NSButton })
        let sheet = try XCTUnwrap(window.attachedSheet)
        let archive = UIString.archive.text(UILanguage.stored())
        XCTAssertEqual((sheet.firstResponder as? NSButton)?.title, archive)
        sheet.selectNextKeyView(nil)
        XCTAssertEqual((sheet.firstResponder as? NSButton)?.title, UIString.cancelAction.text(UILanguage.stored()))
        sheet.selectPreviousKeyView(nil)
        XCTAssertEqual((sheet.firstResponder as? NSButton)?.title, archive)
        sheet.makeFirstResponder(nil)
        sheet.selectNextKeyView(nil)
        XCTAssertTrue(sheet.firstResponder is NSButton)
        sendKey(sheet, "\u{1b}", 53)
        XCTAssertNil(store.pendingConfirmation)
    }

    func testSidebarSwitchFocusesMessages() throws {
        let previous = ThreadItem(id: "previous", title: "Previous session", provider: .codex, cwd: "/tmp",
                                  createdAt: "", updatedAt: "2026-01-01", status: .idle)
        let output = (1...60).map { "Step \($0). Check the sample output." }.joined(separator: "\n\n")
        let turn = TurnItem(id: "t1", prompt: "Review", sentAt: "",
                            events: [AgentEventItem(type: "text", text: output)], status: "completed")
        let thread = ThreadItem(id: "review", title: "Review", provider: .codex, cwd: "/tmp",
                                createdAt: "", updatedAt: "", status: .idle, turns: [turn])
        let transport = PermissionTransport(thread, delayFirstGet: true)
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.isBooting = false
        store.threads = [previous, thread]
        store.selectedThreadId = previous.id
        store.selectedThread = previous
        store.sidebarExpansion.expandedIds.insert(try XCTUnwrap(store.groupedThreads.first).id)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        window.makeKeyAndOrderFront(nil)
        let monitor = try XCTUnwrap(allDescendants(of: SessionShortcutMonitor.MonitorView.self, in: hosting).first)
        monitor.run?(.sidebar)
        pumpRunLoop()
        sendKey(window, "j", 38)
        sendKey(window, "l", 37)
        XCTAssertTrue(store.isSelectingThread)
        Task { await transport.resume() }
        XCTAssertTrue(waitForLayout { store.canFocusMessages })
        XCTAssertEqual(store.selectedThread?.id, thread.id)
        let scroll = try XCTUnwrap(conversationScrollView(in: hosting))
        XCTAssertTrue(waitForLayout { scroll.contentView.bounds.minY > 0 })
        pumpRunLoop(seconds: 0.3)
        let end = scroll.contentView.bounds.minY
        sendKey(window, "k", 40)
        XCTAssertLessThan(scroll.contentView.bounds.minY, end)
        let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first)
        sendKey(window, "\t", 48)
        XCTAssertTrue(waitForLayout { window.firstResponder === editor })
    }

    func testEnterSupersedesPendingOpenAndFocusMessages() throws {
        var thread = queuedThread()
        thread.queuedMessages = nil
        let transport = PermissionTransport(thread, delayFirstGet: true)
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.isBooting = false
        store.threads = [thread]
        let group = try XCTUnwrap(store.groupedThreads.first)
        store.sidebarExpansion.expandedIds.insert(group.id)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        window.makeKeyAndOrderFront(nil)
        let monitor = try XCTUnwrap(allDescendants(of: SessionShortcutMonitor.MonitorView.self, in: hosting).first)
        monitor.run?(.sidebar)
        pumpRunLoop()
        sendKey(window, "j", 38)
        sendKey(window, "l", 37)
        XCTAssertTrue(store.isSelectingThread)
        sendKey(window, "\r", 36)
        XCTAssertTrue(store.canFocusMessages)
        let resumed = expectation(description: "Finish the superseded selection")
        Task {
            let delayed = await transport.isDelayed
            XCTAssertTrue(delayed)
            await transport.resume()
            resumed.fulfill()
        }
        wait(for: [resumed], timeout: 2)
        pumpRunLoop()
        sendKey(window, "\u{f702}", 123, [.function, .numericPad])
        sendKey(window, "\u{f702}", 123, [.function, .numericPad])
        XCTAssertFalse(store.sidebarExpansion.expandedIds.contains(group.id))

        sendKey(window, "\u{f703}", 124, [.function, .numericPad])
        XCTAssertTrue(store.sidebarExpansion.expandedIds.contains(group.id))
        sendKey(window, "j", 38)
        sendKey(window, "\u{f703}", 124, [.function, .numericPad])
        let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first)
        sendKey(window, "\t", 48)
        XCTAssertTrue(waitForLayout { window.firstResponder === editor })
        sendKey(window, "\t", 48)
        XCTAssertTrue(waitForLayout { window.firstResponder !== editor })
        sendKey(window, "\u{19}", 48, .shift)
        XCTAssertTrue(waitForLayout { window.firstResponder === editor })
    }

    func testSidebarSkipsDetailDuringHandoffLoad() throws {
        var thread = queuedThread()
        thread.status = .idle
        thread.queuedMessages = nil
        let ref = ThreadRef(machineId: "source", threadId: thread.id)
        thread.ref = ref
        let transport = PermissionTransport(thread, delayFirstGet: true)
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.isBooting = false
        store.threads = [thread]
        store.selectedThreadId = thread.id
        store.selectedThread = thread
        let group = try XCTUnwrap(store.groupedThreads.first)
        store.sidebarExpansion.expandedIds.insert(group.id)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        window.makeKeyAndOrderFront(nil)
        let monitor = try XCTUnwrap(allDescendants(of: SessionShortcutMonitor.MonitorView.self, in: hosting).first)
        monitor.run?(.messages)
        pumpRunLoop()
        store.openHandoff(ref)
        pumpRunLoop()
        XCTAssertTrue(store.isSelectingThread)
        sendKey(window, "h", 4)
        sendKey(window, "\u{19}", 48, .shift)
        sendKey(window, "h", 4)
        sendKey(window, "h", 4)
        XCTAssertFalse(store.sidebarExpansion.expandedIds.contains(group.id))
        sendKey(window, "\t", 48)
        XCTAssertTrue((window.firstResponder as? NSTextView)?.isFieldEditor == true)
        Task { await transport.resume() }
        pumpRunLoop()
        XCTAssertTrue(store.canFocusMessages)
    }

    func testSavedKeymapKeepsShortTabCycle() throws {
        let defaults = UserDefaults.standard
        let domain = UserDefaults.argumentDomain
        let original = defaults.volatileDomain(forName: domain)
        var overrides = original
        overrides[Keymap.setting] = """
        prompt.nextField tab
        prompt.previousField shift+tab
        options.nextField tab
        options.previousField shift+tab
        messages.prompt tab
        messages.settings shift+tab
        """
        defaults.setVolatileDomain(overrides, forName: domain)
        defer { defaults.setVolatileDomain(original, forName: domain) }

        var thread = queuedThread()
        thread.status = .idle
        thread.queuedMessages = nil
        let store = makeTestStore(thread: thread)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        window.makeKeyAndOrderFront(nil)
        let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first)
        XCTAssertTrue(window.makeFirstResponder(editor))
        for flags: NSEvent.ModifierFlags in [[], .shift] {
            // Prompt, provider and messages are the only stops in this keymap.
            for step in 1...3 {
                sendKey(window, flags.isEmpty ? "\t" : "\u{19}", 48, flags)
                XCTAssertEqual(window.firstResponder === editor, step == 3)
            }
        }
    }

    func testKeyboardConversation() throws {
        var thread = queuedThread()
        thread.status = .idle
        thread.queuedMessages = nil
        thread.turns[0].status = "completed"
        thread.turns[0].events = [AgentEventItem(type: "text", text: (1...40).map { "Step \($0). Check the sample output." }.joined(separator: "\n\n"))]
        thread.turns.append(TurnItem(id: "t2", prompt: "Follow up", sentAt: "",
                                     events: [AgentEventItem(type: "text", text: "Done.")], status: "completed"))
        let store = makeTestStore(thread: thread)
        store.modelCatalog.codex = [ModelOption(id: "gpt-5", label: "GPT-5", efforts: [.low, .high])]
        store.draftModel = "gpt-5"
        store.draftEffort = .high
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        window.makeKeyAndOrderFront(nil)
        pumpRunLoop(seconds: 0.3)
        let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first)
        let scroll = try XCTUnwrap(conversationScrollView(in: hosting))
        XCTAssertTrue(window.makeFirstResponder(editor))
        func key(_ text: String, _ code: UInt16, _ flags: NSEvent.ModifierFlags = []) {
            sendKey(window, text, code, flags)
        }
        let monitor = try XCTUnwrap(allDescendants(of: SessionShortcutMonitor.MonitorView.self, in: hosting).first)
        key("\u{1b}", 53)
        XCTAssertTrue(waitForLayout { monitor.scope == .messages })
        key("R", 15, .shift)
        XCTAssertTrue(waitForLayout { window.firstResponder === editor })
        key("\u{1b}", 53) // Dismiss the rewind picker.
        XCTAssertTrue(window.firstResponder === editor)
        key("n", 45)
        XCTAssertEqual(editor.string, "n")
        key("\u{1b}", 53)
        key("\u{1b}", 53)
        XCTAssertTrue(waitForLayout { monitor.scope == .sidebar })
        key("\t", 48)
        XCTAssertTrue(waitForLayout { monitor.scope == .messages })
        key("k", 40)
        key("i", 34)
        XCTAssertTrue(window.firstResponder === editor)
        for _ in 0..<4 { key("\t", 48) }
        let group = try XCTUnwrap(store.groupedThreads.first)
        store.sidebarExpansion.expandedIds.insert(group.id)
        func checkSidebarFocus() {
            key("h", 4)
            key("h", 4)
            XCTAssertFalse(store.sidebarExpansion.expandedIds.contains(group.id))
            key("l", 37)
            XCTAssertTrue(store.sidebarExpansion.expandedIds.contains(group.id))
        }
        checkSidebarFocus()
        key("\t", 48)
        key("h", 4)
        checkSidebarFocus()
        key("\t", 48)
        let bottom = scroll.contentView.bounds.minY
        XCTAssertGreaterThan(bottom, 0)
        key("k", 40)
        XCTAssertLessThan(scroll.contentView.bounds.minY, bottom)
        key("j", 38)
        XCTAssertEqual(scroll.contentView.bounds.minY, bottom, accuracy: 1)
        key("u", 32, .control)
        XCTAssertEqual(scroll.contentView.bounds.minY, bottom - scroll.contentView.bounds.height / 2, accuracy: 1)
        key("d", 2, .control)
        XCTAssertEqual(scroll.contentView.bounds.minY, bottom, accuracy: 1)
        key("g", 5)
        key("g", 5)
        XCTAssertEqual(scroll.contentView.bounds.minY, 0, accuracy: 1)
        key("G", 5, .shift)
        let end = scroll.contentView.documentRect.maxY - scroll.contentView.bounds.height
        XCTAssertEqual(scroll.contentView.bounds.minY, end, accuracy: 1)
        key("K", 40, .shift)
        pumpRunLoop(seconds: 0.35)
        let previous = scroll.contentView.bounds.minY
        XCTAssertLessThan(previous, end)
        key("J", 38, .shift)
        pumpRunLoop(seconds: 0.35)
        XCTAssertGreaterThan(scroll.contentView.bounds.minY, previous)
        key("i", 34)
        XCTAssertTrue(window.firstResponder === editor)
        key("\u{19}", 48, .shift)
        key("k", 40)
        XCTAssertLessThan(scroll.contentView.bounds.minY, end)
        key("\t", 48)
        XCTAssertTrue(window.firstResponder === editor)
        for _ in 0..<2 { key("\u{19}", 48, .shift) }
        checkSidebarFocus()
        for _ in 0..<4 { key("\u{19}", 48, .shift) }
        XCTAssertTrue(window.firstResponder === editor)
        key("\t", 48)
        key("\t", 48)
        key("\t", 48)
        key("\u{f700}", 126, .function)
        XCTAssertEqual(store.draftEffort, .low)

        monitor.run?(.sidebar)
        pumpRunLoop()
        key("k", 40)
        key("\r", 36)
        XCTAssertFalse(store.sidebarExpansion.expandedIds.contains(group.id))
        XCTAssertEqual(store.selectedThreadId, thread.id)
        key("\r", 36)
        XCTAssertTrue(store.sidebarExpansion.expandedIds.contains(group.id))
        store.threads += (1...4).map { index in
            ThreadItem(id: "draft-\(index)", title: "Draft \(index)", provider: .codex, cwd: thread.cwd,
                       createdAt: "", updatedAt: "", status: .draft)
        }
        pumpRunLoop()
        // From the header, pass the preview rows and stop at Show More.
        for _ in 0..<4 { key("j", 38) }
        key("\r", 36)
        XCTAssertTrue(store.sidebarExpansion.showsAll(group.id, isSearching: false))
        key("l", 37)
        XCTAssertTrue(store.sidebarExpansion.showsAll(group.id, isSearching: false))
        key("\r", 36)
        XCTAssertFalse(store.sidebarExpansion.showsAll(group.id, isSearching: false))

        store.selectedThread?.readOnly = true
        pumpRunLoop()
        for flags: NSEvent.ModifierFlags in [[], .shift] {
            for _ in 0..<2 { key(flags.isEmpty ? "\t" : "\u{19}", 48, flags) }
            checkSidebarFocus()
        }
    }

    func testApprovalPopupKeepsComposerFocusAndHasNoDefaultButton() throws {
        var thread = queuedThread()
        thread.queuedMessages = nil
        thread.status = .waitingPermission
        thread.turns[0].events = [AgentEventItem(type: "permission", requestId: "first", title: "Check repository status",
            options: [PermissionOption(optionId: "yes", name: "Allow", kind: "allow_once"),
                      PermissionOption(optionId: "no", name: "Reject", kind: "reject_once")])]
        let store = makeTestStore(thread: thread)
        var other = thread
        other.id = "other"
        other.title = "Review documentation"
        store.threads.append(other)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first)
        XCTAssertTrue(window.makeFirstResponder(editor))
        store.pendingPermissionPopups = extractPendingPermissionRequests(from: other)
        pumpRunLoop(seconds: 0.35)
        XCTAssertTrue(window.firstResponder === editor)
        XCTAssertNil(window.defaultButtonCell)
    }

    func testSmallWindowKeepsConversationAndComposerVisible() throws {
        for waiting in [true, false] {
            var thread = queuedThread()
            thread.model = "gpt-5"
            thread.effort = .high
            if waiting {
                thread.status = .waitingPermission
                thread.turns[0].events.append(AgentEventItem(type: "permission", requestId: "req", title: "Run tests",
                    options: [PermissionOption(optionId: "approve", name: "Allow once", kind: "allow_once")]))
            } else {
                thread.permissionMode = .sandboxDangerFullAccess
            }
            let store = makeTestStore(thread: thread)
            store.modelCatalog.codex = [ModelOption(id: "gpt-5", label: "GPT-5", efforts: [.low, .high])]
            store.draftModel = "gpt-5"
            store.draftEffort = .high
            store.draftAttachments = [PromptAttachment(text: String(repeating: "long text ", count: 150))]
            let defaults = UserDefaults(suiteName: UUID().uuidString)!
            defaults.set(waiting ? 13 : 20, forKey: "fontSize")
            let driver = DisclosureTestDriver()
            let (window, hosting) = makeHostedWindow(
                rootView: ContentView(store: store).shioriFont(.body).defaultAppStorage(defaults)
                    .environment(\.disclosureTestDriver, driver),
                size: NSSize(width: 820, height: 560)
            )
            defer { window.close() }
            let scrolls = allDescendants(of: NSScrollView.self, in: hosting)
            let conversation = try XCTUnwrap(scrolls.first { $0.frame.width > 500 })
            XCTAssertGreaterThanOrEqual(conversation.frame.height, 100)
            let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first?.enclosingScrollView)
            XCTAssertGreaterThanOrEqual(hosting.bounds.maxY - editor.convert(editor.bounds, to: hosting).maxY, 40)
            let controls = try XCTUnwrap(scrolls.first { $0.frame.width == editor.frame.width && $0 !== editor })
            XCTAssertEqual(driver.isExpanded("queue"), false)
            if waiting {
                thread.permissionMode = .sandboxDangerFullAccess
                thread.turns[0].events[1].title = String(repeating: "Run tests\n", count: 40)
                store.selectedThread = thread
            } else {
                XCTAssertTrue(driver.toggle("queue"))
            }
            pumpRunLoop()
            XCTAssertGreaterThanOrEqual(conversation.frame.height, 100)
            XCTAssertGreaterThan(controls.frame.height, 0)
            XCTAssertGreaterThan(controls.documentView?.frame.height ?? 0, controls.frame.height)
        }
    }

    func testQueuedActionAndReadOnlyExpansion() throws {
        let thread = queuedThread()
        XCTAssertEqual(thread.queuedActionTitle(.japanese), "実行中に追加")
        XCTAssertEqual(queuedThread(provider: .claude).queuedActionTitle(.japanese), "中断して送信")
        let store = makeTestStore(thread: thread)
        store.draftPrompt = "Unsent"
        let driver = DisclosureTestDriver()
        let (window, hosting) = makeHostedWindow(
            rootView: ContentView(store: store).environment(\.disclosureTestDriver, driver),
            size: NSSize(width: 1200, height: 850)
        )
        defer { window.close() }
        let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first?.enclosingScrollView)
        let controls = try XCTUnwrap(allDescendants(of: NSScrollView.self, in: hosting).first {
            $0.frame.width == editor.frame.width && $0 !== editor
        })
        let initialHeight = try XCTUnwrap(controls.documentView?.frame.height)
        XCTAssertTrue(driver.toggle("queued:q1"))
        pumpRunLoop()
        XCTAssertGreaterThan(controls.documentView?.frame.height ?? 0, controls.frame.height)
        XCTAssertTrue(driver.toggle("queued:q1"))
        pumpRunLoop()
        XCTAssertEqual(controls.documentView?.frame.height, initialHeight)
        let textView = try XCTUnwrap(editor.documentView as? PasteTextView)
        textView.setSelectedRange(NSRange(location: 2, length: 0))
        XCTAssertTrue(driver.toggle("queued:q1"))
        window.setContentSize(NSSize(width: 820, height: 560))
        pumpRunLoop(seconds: 0.3)
        XCTAssertEqual(driver.isExpanded("queue"), true)
        XCTAssertEqual(driver.isExpanded("queued:q1"), true)
        XCTAssertTrue(allDescendants(of: PasteTextView.self, in: hosting).first === textView)
        XCTAssertEqual(textView.selectedRange().location, 2)
        XCTAssertEqual(store.selectedThread?.queuedMessages, thread.queuedMessages)
        XCTAssertEqual(store.draftPrompt, "Unsent")
    }

    func testEditorFitsWrappedPlaceholder() throws {
        let (window, hosting) = makeHostedWindow(rootView: PromptEditor(
            text: .constant(""), focusTrigger: 0, isEditable: true, maximumHeight: 76,
            placeholder: "Queue a follow-up, then choose Interrupt and Send to send it now.",
            onError: { XCTFail($0) }
        ).frame(width: 250).fixedSize(horizontal: false, vertical: true))
        defer { window.close() }
        let view = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first)
        let scroll = try XCTUnwrap(view.enclosingScrollView)
        XCTAssertGreaterThan(scroll.frame.height, 35)
        XCTAssertGreaterThanOrEqual(view.bounds.height, scroll.contentSize.height)
    }

    func testCompactEditorRemeasuresMarkedTextWithoutDraftChanges() throws {
        let (window, hosting) = makeHostedWindow(rootView: PromptEditor(
            text: .constant(""), focusTrigger: 0, isEditable: true, maximumHeight: 56,
            placeholder: "Enter a message", onError: { XCTFail($0) }
        ).frame(width: 350).fixedSize(horizontal: false, vertical: true))
        defer { window.close() }
        let view = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first)
        let scroll = try XCTUnwrap(view.enclosingScrollView)
        let empty = scroll.frame.height
        let cursor = NSRange(location: 0, length: 0)
        view.setMarkedText(String(repeating: "\u{3042}", count: 100), selectedRange: cursor, replacementRange: cursor)
        pumpRunLoop()
        XCTAssertEqual(scroll.frame.height, 56)
        view.setMarkedText("", selectedRange: cursor, replacementRange: view.markedRange())
        pumpRunLoop()
        XCTAssertEqual(scroll.frame.height, empty)
    }

    func testComposerGrowsWithDraftAndShrinksWhenCleared() throws {
        // A multiline reply fills the column, while a single paragraph hugs its longest line.
        let message = String(repeating: "All checks passed.\n", count: 40) + "Ready for review."
        let turn = TurnItem(id: "turn", prompt: "Review the changes", sentAt: "",
                            events: [AgentEventItem(type: "text", text: message)], status: "completed")
        let thread = ThreadItem(id: "composer", title: "Review", provider: .codex, cwd: "/tmp",
                                createdAt: "", updatedAt: "", status: .idle, turns: [turn])
        let store = makeTestStore(thread: thread)
        let defaults = UserDefaults(suiteName: UUID().uuidString)!
        defaults.set(13, forKey: "fontSize")
        let (window, hosting) = makeHostedWindow(
            rootView: ContentView(store: store).defaultAppStorage(defaults),
            size: NSSize(width: 1300, height: 820)
        )
        defer { window.close() }
        let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first?.enclosingScrollView)
        let conversation = try XCTUnwrap(conversationScrollView(in: hosting))
        let emptyHeight = editor.frame.height
        let viewport = conversation.frame.height
        let reply = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: conversation).first)
        let replyFrame = reply.convert(reply.bounds, to: hosting)
        let editorFrame = editor.convert(editor.bounds, to: hosting)
        XCTAssertEqual(editorFrame.minX, replyFrame.minX, accuracy: 1)
        XCTAssertEqual(editorFrame.width, replyFrame.width, accuracy: 1)

        store.draftPrompt = "What changed?"
        pumpRunLoop()
        let oneLine = editor.frame.height
        store.draftPrompt += "\n"
        pumpRunLoop()
        XCTAssertGreaterThan(editor.frame.height, oneLine)
        XCTAssertLessThan(conversation.frame.height, viewport)
        store.draftPrompt = String(repeating: "Wrap this line. ", count: 100)
        pumpRunLoop()
        XCTAssertEqual(editor.frame.height, 76)
        XCTAssertGreaterThan(editor.documentView?.frame.height ?? 0, editor.frame.height)
        let document = try XCTUnwrap(conversation.documentView)
        XCTAssertEqual(conversation.documentVisibleRect.maxY, document.frame.height, accuracy: 8)
        store.draftPrompt = ""
        pumpRunLoop()
        XCTAssertEqual(editor.frame.height, emptyHeight)
        XCTAssertEqual(conversation.frame.height, viewport)
        conversation.contentView.scroll(to: .zero)
        conversation.reflectScrolledClipView(conversation.contentView)
        pumpRunLoop()
        store.draftPrompt = "What changed?\r\n"
        pumpRunLoop()
        XCTAssertGreaterThan(editor.frame.height, oneLine)
        XCTAssertEqual(conversation.documentVisibleRect.minY, 0, accuracy: 1)
    }

    func testComposerSurroundUsesTheme() throws {
        let thread = ThreadItem(id: "theme", title: "Theme", provider: .codex, cwd: "/tmp",
                                createdAt: "", updatedAt: "", status: .idle)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: makeTestStore(thread: thread)))
        defer { window.close() }
        let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first)
        // Compare rendered padding on both surfaces in the same display color space.
        func paddingColor(at y: CGFloat) throws -> NSColor {
            let rect = NSRect(x: hosting.bounds.maxX - 10, y: y, width: 2, height: 2)
            let bitmap = try XCTUnwrap(hosting.bitmapImageRepForCachingDisplay(in: rect))
            hosting.cacheDisplay(in: rect, to: bitmap)
            return try XCTUnwrap(bitmap.colorAt(x: 0, y: 0))
        }
        let headerY = hosting.isFlipped ? 20 : hosting.bounds.maxY - 20
        let composerY = editor.convert(editor.bounds, to: hosting).midY
        XCTAssertEqual(try paddingColor(at: composerY), try paddingColor(at: headerY))
    }

    func testJapaneseThemePicker() {
        let picker = PaletteSettings(language: .japanese, draft: .constant(ThemePreferences()),
                                     target: .constant(.dark)) { _ in }
        let (window, hosting) = makeHostedWindow(rootView: picker)
        defer { window.close() }
        let labels = allDescendants(of: NSSegmentedControl.self, in: hosting).flatMap { control in
            (0..<control.segmentCount).compactMap { control.label(forSegment: $0) }
        }
        XCTAssertTrue(labels.contains("固定"), "Rendered labels: \(labels)")
    }

    func testThemePickerPreviewsSelectionInList() throws {
        var preferences = ThemePreferences()
        let picker = PaletteSettings(language: .english, draft: Binding(
            get: { preferences }, set: { preferences = $0 }
        ), target: .constant(.dark)) { _ in }
        let (window, hosting) = makeHostedWindow(rootView: picker)
        defer { window.close() }
        let table = try XCTUnwrap(allDescendants(of: NSTableView.self, in: hosting).first)
        XCTAssertEqual(table.numberOfRows, ColorTheme.catalog.count)
        let index = try XCTUnwrap(ColorTheme.catalog.firstIndex { $0.id == "nightfox" })
        XCTAssertEqual(table.selectedRow, index)
        table.selectRowIndexes(IndexSet(integer: index + 1), byExtendingSelection: false)
        pumpRunLoop()
        XCTAssertEqual(preferences.dark, ColorTheme.catalog[index + 1].id)
    }

    func testBase16PaletteImportAndRendering() throws {
        let yaml = (0..<16).map { String(format: "  base%02X: \"#%06x\"", $0, $0) }.joined(separator: "\n")
        XCTAssertNil(EditorPalette.read(yaml.replacingOccurrences(of: "base0F", with: "missing")))
        let palette = try XCTUnwrap(EditorPalette(try XCTUnwrap(EditorPalette.read(yaml))))
        XCTAssertEqual(palette.syntax(.keyword), palette[14])
        let message = markdownAttributedText("Hello", cwd: "/", fontSize: 13, palette: palette)
        XCTAssertEqual(message.attribute(.foregroundColor, at: 0, effectiveRange: nil) as? NSColor, palette.bodyText)
    }

    func testSettingsFollowsThemeAppearanceAndPreservesAutomaticMode() throws {
        XCTAssertNil(WindowAppearanceSync.AppearanceAnchorView.appearanceName(for: nil, highContrast: false))
        XCTAssertEqual(WindowAppearanceSync.AppearanceAnchorView.appearanceName(for: .dark, highContrast: false), .darkAqua)
        XCTAssertEqual(WindowAppearanceSync.AppearanceAnchorView.appearanceName(for: .dark, highContrast: true), .accessibilityHighContrastDarkAqua)
        XCTAssertEqual(WindowAppearanceSync.AppearanceAnchorView.appearanceName(for: .light, highContrast: false), .aqua)
        XCTAssertEqual(WindowAppearanceSync.AppearanceAnchorView.appearanceName(for: .light, highContrast: true), .accessibilityHighContrastAqua)

        let thread = ThreadItem(id: "appearance", title: "Appearance", provider: .codex, cwd: "/tmp",
                                createdAt: "", updatedAt: "", status: .idle)

        func luminance(in view: NSView) throws -> CGFloat {
            let rect = NSRect(x: view.bounds.midX, y: view.bounds.maxY - 28, width: 4, height: 4)
            let bitmap = try XCTUnwrap(view.bitmapImageRepForCachingDisplay(in: rect))
            view.cacheDisplay(in: rect, to: bitmap)
            let rgb = try XCTUnwrap(bitmap.colorAt(x: 1, y: 1)?.usingColorSpace(.sRGB))
            return rgb.redComponent * 0.299 + rgb.greenComponent * 0.587 + rgb.blueComponent * 0.114
        }

        // Fixed dark theme while macOS is in light mode -> settings render in dark appearance.
        var fixedDark = ThemePreferences()
        fixedDark.mode = .fixed
        fixedDark.fixed = "nightfox"
        let darkStore = makeTestStore(thread: thread)
        darkStore.showsSettings = true
        let (darkWindow, darkHosting) = makeHostedWindow(
            rootView: ContentView(store: darkStore, initialThemes: fixedDark)
                .environment(\.systemAppearanceOverride, .light)
        )
        defer { darkWindow.close() }
        XCTAssertEqual(darkWindow.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]), .darkAqua)
        XCTAssertNil(NSApp.appearance)
        XCTAssertLessThan(try luminance(in: darkHosting), 0.35)

        // Fixed light theme while macOS is in dark mode -> settings render in light appearance.
        var fixedLight = ThemePreferences()
        fixedLight.mode = .fixed
        fixedLight.fixed = "dayfox"
        let lightStore = makeTestStore(thread: thread)
        lightStore.showsSettings = true
        let (lightWindow, lightHosting) = makeHostedWindow(
            rootView: ContentView(store: lightStore, initialThemes: fixedLight)
                .environment(\.systemAppearanceOverride, .dark)
        )
        defer { lightWindow.close() }
        XCTAssertEqual(lightWindow.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]), .aqua)
        XCTAssertNil(NSApp.appearance)
        XCTAssertGreaterThan(try luminance(in: lightHosting), 0.70)

        // Automatic mode tracks system appearance transitions without getting stuck on a prior override.
        struct AutomaticHost: View {
            let store: AppStore
            let themes: ThemePreferences
            let harness: AppearanceTestHarness
            var body: some View {
                ContentView(store: store, initialThemes: themes)
                    .environment(\.systemAppearanceOverride, harness.scheme)
            }
        }

        let harness = AppearanceTestHarness()
        let autoStore = makeTestStore(thread: thread)
        autoStore.showsSettings = true
        let (autoWindow, _) = makeHostedWindow(
            rootView: AutomaticHost(store: autoStore, themes: ThemePreferences(), harness: harness)
        )
        defer { autoWindow.close() }
        let actualOS = SystemAppearanceObserver.resolve(NSApp.effectiveAppearance)

        XCTAssertEqual(autoWindow.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]), .aqua)
        if actualOS == .light { XCTAssertNil(autoWindow.appearance) }

        harness.scheme = .dark
        pumpRunLoop()
        XCTAssertEqual(autoWindow.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]), .darkAqua)
        if actualOS == .dark { XCTAssertNil(autoWindow.appearance) }

        harness.scheme = .light
        pumpRunLoop()
        XCTAssertEqual(autoWindow.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]), .aqua)
        if actualOS == .light { XCTAssertNil(autoWindow.appearance) }
    }

    func testSettingsAppearanceHoldsSteadyDuringThemePreviewUntilSave() throws {
        let standardDefaults = UserDefaults.standard
        let argumentDomain = UserDefaults.argumentDomain
        let originalArguments = standardDefaults.volatileDomain(forName: argumentDomain)
        var argumentOverrides = originalArguments
        argumentOverrides[Keymap.setting] = Keymap.defaults
        standardDefaults.setVolatileDomain(argumentOverrides, forName: argumentDomain)
        defer { standardDefaults.setVolatileDomain(originalArguments, forName: argumentDomain) }

        let suite = "shiori.tests.settings.appearance.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }

        var initial = ThemePreferences()
        initial.mode = .fixed
        initial.fixed = "nightfox"
        initial.save(for: .light, to: defaults)

        let thread = ThreadItem(id: "preview-appearance", title: "Preview", provider: .codex, cwd: "/tmp",
                                createdAt: "", updatedAt: "", status: .idle)
        let dayfoxIndex = try XCTUnwrap(ColorTheme.catalog.firstIndex { $0.id == "dayfox" })

        func catalogTable(in root: NSView) -> NSTableView? {
            allDescendants(of: NSTableView.self, in: root).first {
                $0.numberOfRows == ColorTheme.catalog.count
            }
        }

        func keyEvent(characters: String, keyCode: UInt16, window: NSWindow) -> NSEvent? {
            NSEvent.keyEvent(
                with: .keyDown,
                location: .zero,
                modifierFlags: [],
                timestamp: 0,
                windowNumber: window.windowNumber,
                context: nil,
                characters: characters,
                charactersIgnoringModifiers: characters,
                isARepeat: false,
                keyCode: keyCode
            )
        }

        // Previewing a light theme keeps the window dark, and Cancel preserves dark appearance.
        let cancelStore = makeTestStore(thread: thread)
        cancelStore.showsSettings = true
        let (cancelWindow, cancelHosting) = makeHostedWindow(
            rootView: ContentView(
                store: cancelStore,
                initialThemes: initial,
                initialPreviewThemes: initial,
                themeDefaults: defaults
            )
            .environment(\.systemAppearanceOverride, .light)
        )
        defer { cancelWindow.close() }
        XCTAssertEqual(cancelWindow.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]), .darkAqua)

        let cancelTable = try XCTUnwrap(catalogTable(in: cancelHosting))
        cancelTable.selectRowIndexes(IndexSet(integer: dayfoxIndex), byExtendingSelection: false)
        pumpRunLoop()
        XCTAssertEqual(cancelWindow.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]), .darkAqua)

        let esc = try XCTUnwrap(keyEvent(characters: "\u{1B}", keyCode: 53, window: cancelWindow))
        XCTAssertTrue(cancelWindow.performKeyEquivalent(with: esc))
        pumpRunLoop()
        XCTAssertNil(catalogTable(in: cancelHosting))
        XCTAssertEqual(cancelWindow.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]), .darkAqua)
        XCTAssertEqual(ThemePreferences.load(from: defaults).fixed, "nightfox")

        // Saving the previewed light theme switches the window and settings to light appearance.
        let saveStore = makeTestStore(thread: thread)
        saveStore.showsSettings = true
        let (saveWindow, saveHosting) = makeHostedWindow(
            rootView: ContentView(
                store: saveStore,
                initialThemes: initial,
                initialPreviewThemes: initial,
                themeDefaults: defaults
            )
            .environment(\.systemAppearanceOverride, .light)
        )
        defer { saveWindow.close() }
        XCTAssertEqual(saveWindow.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]), .darkAqua)

        let saveTable = try XCTUnwrap(catalogTable(in: saveHosting))
        saveTable.selectRowIndexes(IndexSet(integer: dayfoxIndex), byExtendingSelection: false)
        pumpRunLoop()
        XCTAssertEqual(saveWindow.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]), .darkAqua)

        let ret = try XCTUnwrap(keyEvent(characters: "\r", keyCode: 36, window: saveWindow))
        XCTAssertTrue(saveWindow.performKeyEquivalent(with: ret))
        pumpRunLoop()
        XCTAssertNil(catalogTable(in: saveHosting))
        XCTAssertEqual(saveWindow.effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]), .aqua)
        XCTAssertEqual(ThemePreferences.load(from: defaults).fixed, "dayfox")
    }

    private func withOffscreenSidebarSelection(
        _ check: (AppStore, NSWindow, NSScrollView, NSView, NSRect) throws -> Void
    ) throws {
        let threads = (0..<30).map { index in
            ThreadItem(id: "t\(index)", title: "Session \(index)", provider: .codex, cwd: "/tmp",
                       createdAt: "", updatedAt: String(200 - index), status: .idle)
        }
        let store = makeTestStore(thread: threads[0])
        defer { store.shutdown() }
        store.threads = threads
        let group = try XCTUnwrap(store.groupedThreads.first)
        store.sidebarExpansion.expandedIds.insert(group.id)
        store.sidebarExpansion.toggleFullList(group.id)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        window.makeKeyAndOrderFront(nil)
        let monitor = try XCTUnwrap(allDescendants(of: SessionShortcutMonitor.MonitorView.self, in: hosting).first)
        monitor.run?(.messages)
        pumpRunLoop()
        let sidebar = try XCTUnwrap(allDescendants(of: NSScrollView.self, in: hosting).first {
            ($0.documentView?.frame.height ?? 0) > $0.frame.height && $0.frame.height > 200
        })
        let document = try XCTUnwrap(sidebar.documentView)
        document.scroll(NSPoint(x: 0, y: document.bounds.height - sidebar.documentVisibleRect.height))
        pumpRunLoop()
        let visible = sidebar.documentVisibleRect
        XCTAssertGreaterThan(visible.minY, visible.height / 2)
        try check(store, window, sidebar, document, visible)
    }

    func testSidebarSearchAppliesOnReturnAndClearsEdits() throws {
        try withOffscreenSidebarSelection { store, window, _, _, _ in
            store.searchFocusTrigger += 1
            XCTAssertTrue(waitForLayout { (window.firstResponder as? NSTextView)?.isFieldEditor == true })
            let editor = try XCTUnwrap(window.firstResponder as? NSTextView)
            sendKey(window, "s", 1)
            XCTAssertEqual(editor.string, "s")
            XCTAssertEqual(store.searchQuery, "")
            sendKey(window, "\r", 36)
            XCTAssertEqual(store.searchQuery, "s")
            sendKey(window, "e", 14)
            XCTAssertEqual(store.searchQuery, "s")
            sendKey(window, "\u{1b}", 53)
            XCTAssertEqual(editor.string, "")
            XCTAssertEqual(store.searchQuery, "")
            sendKey(window, "s", 1)
            sendKey(window, "\r", 36)
            XCTAssertEqual(store.searchQuery, "s")
            store.searchQuery = ""
            XCTAssertTrue(waitForLayout { editor.string.isEmpty })
        }
    }

    func testTabRevealsOffscreenSidebarSelection() throws {
        try withOffscreenSidebarSelection { store, window, sidebar, _, visible in
            store.searchFocusTrigger += 1
            XCTAssertTrue(waitForLayout { (window.firstResponder as? NSTextView)?.isFieldEditor == true })
            sendKey(window, "\t", 48)
            XCTAssertTrue(waitForLayout { sidebar.documentVisibleRect.minY < visible.height / 2 })
        }
    }

    func testSidebarClickKeepsRowUnderPointerWhenSelectionIsOffscreen() throws {
        try withOffscreenSidebarSelection { store, window, sidebar, document, visible in
            let original = try XCTUnwrap(store.selectedThreadId)
            let point = document.convert(NSPoint(x: visible.midX, y: visible.midY), to: nil)
            for type in [NSEvent.EventType.leftMouseDown, .leftMouseUp] {
                window.sendEvent(try XCTUnwrap(NSEvent.mouseEvent(
                    with: type, location: point, modifierFlags: [], timestamp: ProcessInfo.processInfo.systemUptime,
                    windowNumber: window.windowNumber, context: nil, eventNumber: 1, clickCount: 1, pressure: 1)))
                pumpRunLoop()
                XCTAssertEqual(sidebar.documentVisibleRect.minY, visible.minY, accuracy: 1)
            }
            XCTAssertTrue(waitForLayout { store.selectedThreadId != nil && store.selectedThreadId != original })
        }
    }

    func testSidebarFollowsSelectionAcrossCollapsedProjects() throws {
        let threads = (0..<30).map { index in
            ThreadItem(id: "t\(index)", title: "Session", provider: .codex, cwd: "/tmp/p\(index)",
                       createdAt: "", updatedAt: "", status: .idle)
        }
        let store = makeTestStore(thread: threads[0])
        store.threads = threads
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        let sidebar = try XCTUnwrap(allDescendants(of: NSScrollView.self, in: hosting).first {
            ($0.documentView?.frame.height ?? 0) > $0.frame.height && $0.frame.height > 200
        })
        let last = try XCTUnwrap(threads.last)
        store.selectThread(last.id)
        pumpRunLoop()
        XCTAssertTrue(store.sidebarExpansion.expandedIds.contains(last.normalizedCwd))
        XCTAssertGreaterThan(sidebar.documentVisibleRect.minY, 0)

        store.selectThread(threads[0].id)
        pumpRunLoop()
        XCTAssertLessThan(sidebar.documentVisibleRect.minY, sidebar.documentVisibleRect.height / 2)

        store.searchQuery = "p0"
        pumpRunLoop()
        store.selectThread(last.id)
        pumpRunLoop()
        XCTAssertEqual(store.searchQuery, "")
        XCTAssertGreaterThan(sidebar.documentVisibleRect.minY, 0)
    }

    func testMessageThreadLinkSelectsThreadInConversation() throws {
        let source = ThreadItem(
            id: "source", title: "Source", provider: .codex, cwd: "/tmp", createdAt: "", updatedAt: "", status: .idle,
            turns: [TurnItem(id: "turn", prompt: "Question", sentAt: "", events: [
                AgentEventItem(type: "text", text: "#:7b\n\n```\n#:7b\n```"),
            ], status: "completed")]
        )
        let target = ThreadItem(id: "7b123-full", shortId: "7b", title: "Target", provider: .codex,
                                cwd: "/tmp", createdAt: "", updatedAt: "", status: .idle)
        let store = makeTestStore(thread: source)
        store.threads.append(target)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        let link = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: hosting).first)
        let url = try XCTUnwrap(link.textStorage?.attribute(.link, at: 0, effectiveRange: nil) as? URL)
        link.clicked(onLink: url, at: 0)
        XCTAssertEqual(store.selectedThreadId, target.id)
    }

    func testRepeatedMarkdownUpdatesSkippedUnchangedTextAfterFontSubstitution() throws {
        final class Edits: NSObject, NSTextStorageDelegate {
            var replacements = 0

            func textStorage(
                _ storage: NSTextStorage, willProcessEditing editedMask: NSTextStorageEditActions,
                range editedRange: NSRange, changeInLength delta: Int
            ) {
                if editedMask.contains(.editedCharacters) { replacements += 1 }
            }
        }

        let view = makeLinkTextView()
        view.setFrameSize(NSSize(width: 480, height: 320))
        let storage = try XCTUnwrap(view.textStorage)
        let edits = Edits()
        storage.delegate = edits
        let source = String(repeating: "日本語 👋 **text** [link](https://example.com). ", count: 200)
        let original = markdownAttributedText(source, cwd: "/tmp", fontSize: 13)
        let repeated = markdownAttributedText(source, cwd: "/tmp", fontSize: 13)
        view.applyAttributedText(original)
        _ = usedTextHeight(of: view)
        view.needsDisplay = false

        for _ in 0..<100 {
            view.applyAttributedText(repeated)
            _ = usedTextHeight(of: view)
        }
        XCTAssertEqual(edits.replacements, 1)
        XCTAssertFalse(view.needsDisplay)

        let changed = NSMutableAttributedString(attributedString: repeated)
        changed.addAttribute(.foregroundColor, value: NSColor.red, range: NSRange(location: 0, length: 1))
        view.applyAttributedText(changed)
        XCTAssertEqual(storage.attribute(.foregroundColor, at: 0, effectiveRange: nil) as? NSColor, .red)
        changed.append(NSAttributedString(string: " appended"))
        view.applyAttributedText(changed)
        XCTAssertEqual(view.string, changed.string)
    }

    private func makeTestStore(thread: ThreadItem) -> AppStore {
        let suite = "shiori.tests.phase2.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        let store = AppStore(defaults: defaults)
        store.isBooting = false
        store.threads = [thread]
        store.selectedThreadId = thread.id
        store.selectedThread = thread
        return store
    }

    private func makeHostedWindow<V: View>(
        rootView: V,
        size: NSSize = NSSize(width: 1000, height: 680)
    ) -> (NSWindow, NSHostingView<V>) {
        _ = NSApplication.shared
        let hosting = NSHostingView(rootView: rootView)
        hosting.frame = NSRect(origin: .zero, size: size)
        let window = NSWindow(
            contentRect: NSRect(origin: .zero, size: size),
            styleMask: [.titled, .resizable],
            backing: .buffered,
            defer: false
        )
        window.isReleasedWhenClosed = false
        window.contentView = hosting
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.12)
        return (window, hosting)
    }

    private func pumpRunLoop(seconds: TimeInterval = 0.08) {
        let deadline = Date().addingTimeInterval(seconds)
        while Date() < deadline {
            RunLoop.main.run(mode: .default, before: Date().addingTimeInterval(0.01))
        }
    }

    private func waitForLayout(_ reached: () -> Bool) -> Bool {
        let deadline = Date().addingTimeInterval(2)
        while !reached() {
            if Date() >= deadline { return false }
            pumpRunLoop(seconds: 0.02)
        }
        return true
    }

    private func allDescendants<T: NSView>(of type: T.Type, in root: NSView) -> [T] {
        var found: [T] = []
        if let match = root as? T {
            found.append(match)
        }
        for subview in root.subviews {
            found.append(contentsOf: allDescendants(of: type, in: subview))
        }
        return found
    }

    private func allTextStrings(in root: NSView) -> [String] {
        var result: [String] = []
        if let field = root as? NSTextField, !field.stringValue.isEmpty {
            result.append(field.stringValue)
        }
        if let textView = root as? NSTextView, !textView.string.isEmpty {
            result.append(textView.string)
        }
        for subview in root.subviews {
            result.append(contentsOf: allTextStrings(in: subview))
        }
        return result
    }

    private func conversationScrollView(in root: NSView) -> NSScrollView? {
        allDescendants(of: NSScrollView.self, in: root)
            .filter { $0.frame.width > 300 && $0.frame.height > 200 }
            .max { ($0.documentView?.frame.height ?? 0) < ($1.documentView?.frame.height ?? 0) }
    }

    private func usedTextHeight(of textView: LinkTextView) -> CGFloat {
        guard let container = textView.textContainer, let layout = textView.layoutManager else { return 0 }
        layout.ensureLayout(for: container)
        return ceil(layout.usedRect(for: container).height)
    }

    func testFileLinkOpensBesideConversationWithEditorAvailable() throws {
        let file = FileManager.default.temporaryDirectory.appendingPathComponent("\(UUID()).go")
        try Data("package preview".utf8).write(to: file)
        defer { try? FileManager.default.removeItem(at: file) }
        let thread = ThreadItem(
            id: "file-preview", title: "File preview", provider: .codex,
            cwd: file.deletingLastPathComponent().path, createdAt: "", updatedAt: "", status: .idle,
            turns: [TurnItem(id: "turn", prompt: "Show me the notes", sentAt: "", events: [
                AgentEventItem(type: "text", text: "[Notes](\(file.lastPathComponent))"),
            ], status: "completed")]
        )
        let store = makeTestStore(thread: thread)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store), size: NSSize(width: 820, height: 620))
        defer { window.close() }

        let link = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: hosting).first)
        let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first)
        let url = try XCTUnwrap(link.textStorage?.attribute(.link, at: 0, effectiveRange: nil) as? URL)
        link.clicked(onLink: url, at: 0)
        pumpRunLoop(seconds: 0.35)
        window.layoutIfNeeded()

        let codeView = try XCTUnwrap(allDescendants(of: CodePreviewTextView.self, in: hosting).first)
        XCTAssertEqual(codeView.string, "package preview")
        let preview = try XCTUnwrap(codeView.enclosingScrollView)
        XCTAssertEqual(preview.bounds.width, hosting.bounds.width * 0.46, accuracy: 24)
        let previewFrame = preview.convert(preview.bounds, to: hosting)
        let editorScrollView = try XCTUnwrap(editor.enclosingScrollView)
        let editorFrame = editorScrollView.convert(editorScrollView.bounds, to: hosting)
        XCTAssertGreaterThan(previewFrame.minX, link.convert(link.bounds, to: hosting).maxX)
        XCTAssertGreaterThan(previewFrame.minX, editorFrame.maxX)
        XCTAssertGreaterThanOrEqual(editorFrame.width, 300)
        XCTAssertEqual(previewFrame.maxX, hosting.bounds.maxX, accuracy: 4)
        XCTAssertGreaterThan(previewFrame.height, hosting.bounds.height * 0.85)
        XCTAssertTrue(allDescendants(of: LinkTextView.self, in: hosting).contains { $0 === link })
        XCTAssertTrue(allDescendants(of: PasteTextView.self, in: hosting).contains { $0 === editor })
        XCTAssertTrue(editor.isEditable)

        window.makeKeyAndOrderFront(nil)
        XCTAssertTrue(window.makeFirstResponder(editor))
        // The compact preview hides the list. Go back through messages and provider.
        for _ in 0..<3 { sendKey(window, "\u{19}", 48, .shift) }
        XCTAssertTrue(window.firstResponder === editor)
    }

    // MARK: - 2A Condition 1: Turn progresses from empty to first text, wrapped updates, and completion

    func testPhase2A_SameTurnLifecycleUpdatesLinkTextViewWithoutClipping() throws {
        let initialTurn = TurnItem(
            id: "turn-1",
            prompt: "Give me a status update",
            sentAt: "2026-12-03T10:00:00Z",
            events: [AgentEventItem(type: "status", status: "running")],
            status: "running"
        )
        var thread = ThreadItem(
            id: "thread-lifecycle",
            title: "Turn transitions",
            provider: .codex,
            cwd: "/tmp/repo",
            createdAt: "2026-12-03T10:00:00Z",
            updatedAt: "2026-12-03T10:00:00Z",
            status: .running,
            turns: [initialTurn]
        )
        let store = makeTestStore(thread: thread)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }

        // 1. No response text
        XCTAssertTrue(allDescendants(of: LinkTextView.self, in: hosting).isEmpty)

        // 2. First response text
        thread.turns[0].events = [
            AgentEventItem(type: "status", status: "running"),
            AgentEventItem(type: "text", text: "This is the first sentence."),
        ]
        thread.updatedAt = "2026-12-03T10:00:01Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop()

        let firstViews = allDescendants(of: LinkTextView.self, in: hosting)
        XCTAssertEqual(firstViews.count, 1)
        let firstView = try XCTUnwrap(firstViews.first)
        XCTAssertEqual(firstView.string, "This is the first sentence.")
        let initialHeight = firstView.frame.height
        XCTAssertGreaterThan(initialHeight, 0)
        XCTAssertGreaterThanOrEqual(initialHeight + 1, usedTextHeight(of: firstView))

        // 3. Appended text wraps and increases the height of the existing LinkTextView
        // Use Japanese text to exercise CJK line breaking in streamed updates.
        let japaneseAppend = "\u{6298}\u{308A}\u{8FD4}\u{3057}\u{304C}\u{767A}\u{751F}\u{3059}\u{308B}\u{9577}\u{3044}\u{8FFD}\u{8A18}\u{30C6}\u{30AD}\u{30B9}\u{30C8}\u{3092}\u{3053}\u{3053}\u{306B}\u{8FFD}\u{52A0}\u{3057}\u{307E}\u{3059}\u{3002}"
        let longAppend = String(repeating: japaneseAppend, count: 14)
        thread.turns[0].events.append(AgentEventItem(type: "text", text: longAppend))
        thread.updatedAt = "2026-12-03T10:00:02Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop()

        let appendedViews = allDescendants(of: LinkTextView.self, in: hosting)
        XCTAssertEqual(appendedViews.count, 1)
        let appendedView = try XCTUnwrap(appendedViews.first)
        XCTAssertTrue(appendedView === firstView, "Appending to the same turn should reuse the LinkTextView")
        XCTAssertEqual(appendedView.string, "This is the first sentence." + longAppend)
        let appendedHeight = appendedView.frame.height
        XCTAssertGreaterThan(appendedHeight, initialHeight + 20)
        XCTAssertGreaterThanOrEqual(appendedHeight + 1, usedTextHeight(of: appendedView))

        // 4. Turn completed
        thread.turns[0].events.append(AgentEventItem(type: "text", text: "\n\nAll work is complete."))
        thread.turns[0].events.append(AgentEventItem(type: "status", status: "idle"))
        thread.turns[0].status = "completed"
        thread.status = .idle
        thread.updatedAt = "2026-12-03T10:00:03Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop()

        let finalView = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: hosting).first)
        XCTAssertTrue(finalView === firstView)
        XCTAssertTrue(finalView.string.hasSuffix("All work is complete."))
        XCTAssertGreaterThan(finalView.frame.height, appendedHeight)
        XCTAssertGreaterThanOrEqual(finalView.frame.height + 1, usedTextHeight(of: finalView))
    }

    // MARK: - 2A Condition 2: Selection and link hover after text updates

    func testPhase2A_SelectionPreservedAcrossAppendsAndHoverReevaluated() throws {
        // Part A: Appending text through AppStore and ContentView preserves the selection
        var thread = ThreadItem(
            id: "thread-selection",
            title: "Selection persistence",
            provider: .codex,
            cwd: "/tmp/repo",
            createdAt: "2026-12-03T10:00:00Z",
            updatedAt: "2026-12-03T10:00:00Z",
            status: .running,
            turns: [
                TurnItem(
                    id: "turn-sel",
                    prompt: "Investigate",
                    sentAt: "2026-12-03T10:00:00Z",
                    events: [
                        AgentEventItem(type: "text", text: "Key findings from the investigation. More to come."),
                    ],
                    status: "running"
                ),
            ]
        )
        let store = makeTestStore(thread: thread)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }

        let textView = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: hosting).first)
        let targetSubstr = "Key findings from the investigation"
        let range = NSRange(try XCTUnwrap(textView.string.range(of: targetSubstr)), in: textView.string)
        textView.setSelectedRange(range)
        XCTAssertEqual(textView.selectedRange(), range)
        XCTAssertEqual(textView.accessibilitySelectedText(), targetSubstr)

        // Append text through a polling update.
        thread.turns[0].events.append(AgentEventItem(type: "text", text: "\n\nAnother paragraph was appended."))
        thread.updatedAt = "2026-12-03T10:00:01Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop()

        let updatedView = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: hosting).first)
        XCTAssertTrue(updatedView === textView)
        XCTAssertEqual(updatedView.selectedRange(), range, "Appending text should preserve the selection")
        XCTAssertEqual(updatedView.accessibilitySelectedText(), targetSubstr)

        // Replacing the selected text clears the selection.
        thread.turns[0].events = [
            AgentEventItem(type: "text", text: "The response has been replaced."),
        ]
        thread.updatedAt = "2026-12-03T10:00:02Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop()
        XCTAssertEqual(updatedView.selectedRange().length, 0)

        // Part B: LinkTextView hover can stay active, cancel, or move to another link
        let hoverView = makeLinkTextView()
        let hoverWindow = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 480, height: 240),
            styleMask: [.titled],
            backing: .buffered,
            defer: false
        )
        hoverWindow.isReleasedWhenClosed = false
        hoverView.frame = NSRect(x: 0, y: 0, width: 480, height: 200)
        hoverWindow.contentView = hoverView
        // Force the window to act as the key window so hover reevaluation meets the .activeInKeyWindow condition.
        hoverView.keyWindowOverrideForTesting = true
        defer { hoverWindow.close() }

        let firstAttr = markdownAttributedText("[LinkA](https://example.com/a) has an explanation.", cwd: "/tmp", fontSize: 13)
        hoverView.applyAttributedText(firstAttr)
        let linkARange = NSRange(try XCTUnwrap(hoverView.string.range(of: "LinkA")), in: hoverView.string)
        let linkARect = try XCTUnwrap(hoverView.linkRect(at: linkARange.location))
        let linkAPointInView = NSPoint(x: linkARect.midX, y: linkARect.midY)
        let linkAWindowPoint = hoverView.convert(linkAPointInView, to: nil)

        hoverView.reevaluateHover(atWindowPoint: linkAWindowPoint)
        XCTAssertEqual(hoverView.hoveredURL, URL(string: "https://example.com/a"))
        XCTAssertTrue(hoverView.hasActiveHoverTaskForTesting)

        // Appending text leaves the pointer over LinkA and preserves the hover.
        let appendedAttr = markdownAttributedText(
            "[LinkA](https://example.com/a) has an explanation.\n\nText was appended.",
            cwd: "/tmp",
            fontSize: 13
        )
        hoverView.applyAttributedText(appendedAttr, mouseLocationInWindow: linkAWindowPoint)
        XCTAssertEqual(hoverView.hoveredURL, URL(string: "https://example.com/a"))
        XCTAssertTrue(hoverView.hasActiveHoverTaskForTesting)

        // Inserting text before the link moves it away from the pointer and cancels the hover.
        let shiftedAttr = markdownAttributedText(
            "Plain text was inserted above.\n\n[LinkA](https://example.com/a) moved down.",
            cwd: "/tmp",
            fontSize: 13
        )
        hoverView.applyAttributedText(shiftedAttr, mouseLocationInWindow: linkAWindowPoint)
        XCTAssertNil(hoverView.hoveredURL)
        XCTAssertFalse(hoverView.hasActiveHoverTaskForTesting)

        // The hover switches to LinkB when it appears under the pointer.
        let replacedAttr = markdownAttributedText(
            "[LinkB](https://example.com/b) replaced the earlier link.",
            cwd: "/tmp",
            fontSize: 13
        )
        hoverView.applyAttributedText(replacedAttr, mouseLocationInWindow: linkAWindowPoint)
        XCTAssertEqual(hoverView.hoveredURL, URL(string: "https://example.com/b"))
        XCTAssertTrue(hoverView.hasActiveHoverTaskForTesting)
        hoverView.cancelHover()
    }

    // MARK: - 2A Condition 3: Following new text and preserving the position while reading earlier turns

    func testPromptNavigationKeys() {
        XCTAssertEqual(promptJumpStep(key: "K", modifiers: .shift, composing: false), -1)
        XCTAssertEqual(promptJumpStep(key: "j", modifiers: .shift, composing: false), 1)
        XCTAssertEqual(promptJumpStep(key: "J", modifiers: [.shift, .capsLock], composing: false), 1)
        XCTAssertEqual(promptJumpStep(key: "k", modifiers: .capsLock, composing: false), 0)
        XCTAssertEqual(promptJumpStep(key: "j", modifiers: [], composing: false), 0)
        XCTAssertEqual(promptJumpStep(key: "G", modifiers: .shift, composing: false), 0)
        XCTAssertEqual(promptJumpStep(key: "K", modifiers: .shift, composing: true), 0)
    }

    func testPromptNavigationSkipsResultsAndFindsOffscreenTurns() {
        let turns = ["first", "subagent-result-1", "last"].map { id in
            TurnItem(id: id, prompt: "Result\n<subsession_result>\n{\"status\":\"completed\"}\n</subsession_result>",
                     sentAt: "2026-12-03T10:00:00Z", events: [], status: "completed")
        }
        XCTAssertEqual(promptTarget(in: turns, origins: [0: 0], forward: true), 2)
        XCTAssertEqual(promptTarget(in: turns, origins: [2: 0], forward: false), 0)
        XCTAssertEqual(promptTarget(in: turns, origins: [2: -500], forward: false), 2)
        XCTAssertNil(promptTarget(in: turns, origins: [0: 22], forward: false))
        XCTAssertNil(promptTarget(in: turns, origins: [2: 0], forward: true))
    }

    func testPromptButtonsReachedOffscreenLatestTurn() throws {
        let date = "2026-12-03T10:00:00Z"
        let turns = (0..<10).map { index in
            TurnItem(id: "turn-\(index)", prompt: "Question \(index)", sentAt: date,
                     events: [AgentEventItem(type: "text", text: "Reply \(index)\n" + String(repeating: "Long sentence.\n\n", count: 50))],
                     status: "completed")
        }
        let thread = ThreadItem(id: "nav", title: "Nav", provider: .codex, cwd: "/tmp/repo",
                                createdAt: date, updatedAt: date, status: .idle, turns: turns)
        let store = makeTestStore(thread: thread)
        let driver = DisclosureTestDriver()
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store).environment(\.disclosureTestDriver, driver))
        defer { window.close() }
        pumpRunLoop(seconds: 0.4)
        let clip = try XCTUnwrap(conversationScrollView(in: hosting)).contentView
        for (step, index) in [9, 8, 7, 6, 7, 8, 9].enumerated() {
            let direction = step < 4 ? "previous-prompt" : "next-prompt"
            XCTAssertEqual(driver.isExpanded(direction), true)
            XCTAssertTrue(driver.toggle(direction))
            pumpRunLoop(seconds: 0.35)
            let message = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: clip).first { $0.string.hasPrefix("Reply \(index)") }, "Missing \(index)")
            let y = message.convert(message.bounds, to: clip).minY - clip.bounds.minY
            XCTAssertTrue((0...180).contains(y), "Unexpected reply \(index) offset \(y)")
        }
        XCTAssertGreaterThan(clip.documentRect.maxY - clip.bounds.maxY, 8)
        XCTAssertEqual(driver.isExpanded("next-prompt"), true)
        XCTAssertTrue(driver.toggle("next-prompt"))
        pumpRunLoop(seconds: 0.35)
        XCTAssertLessThanOrEqual(clip.documentRect.maxY - clip.bounds.maxY, 8)
        XCTAssertEqual(driver.isExpanded("next-prompt"), false)
    }

    func testPhase2A_ScrollFollowsAtBottomAndPreservesPositionWhenScrolledUp() throws {
        let turns: [TurnItem] = (0..<10).map { i in
            TurnItem(
                id: "turn-\(i)",
                prompt: "Question \(i)",
                sentAt: "2026-12-03T10:0\(i):00Z",
                events: [
                    AgentEventItem(
                        type: "text",
                        text: "Reply for turn \(i).\n\n" + String(repeating: "This is a long explanatory paragraph. ", count: 16)
                    ),
                ],
                status: i == 9 ? "running" : "completed"
            )
        }
        var thread = ThreadItem(
            id: "thread-scroll",
            title: "Conversation scrolling",
            provider: .codex,
            cwd: "/tmp/repo",
            createdAt: "2026-12-03T10:00:00Z",
            updatedAt: "2026-12-03T10:10:00Z",
            status: .running,
            turns: turns
        )
        let store = makeTestStore(thread: thread)
        let (window, hosting) = makeHostedWindow(
            rootView: ContentView(store: store),
            size: NSSize(width: 960, height: 520)
        )
        defer { window.close() }

        pumpRunLoop(seconds: 0.2)
        let scrollView = try XCTUnwrap(conversationScrollView(in: hosting))
        let docView = try XCTUnwrap(scrollView.documentView)
        XCTAssertGreaterThan(docView.frame.height, scrollView.contentView.bounds.height + 100)

        // Appending text keeps the scroll view near the bottom when it is already there.
        thread.turns[9].events.append(
            AgentEventItem(type: "text", text: "\n\n" + String(repeating: "More text was added at the bottom.\n", count: 8))
        )
        thread.updatedAt = "2026-12-03T10:10:01Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.25)

        let distanceFromBottomAfterFollow = docView.frame.maxY - scrollView.contentView.bounds.maxY
        XCTAssertLessThanOrEqual(distanceFromBottomAfterFollow, 8, "New text should remain visible while scrolled to the bottom")

        // Preserve the position when the reader scrolls up, even near the bottom.
        let nearBottomY = docView.frame.maxY - scrollView.contentView.bounds.height - 45
        scrollView.contentView.scroll(to: NSPoint(x: 0, y: nearBottomY))
        scrollView.reflectScrolledClipView(scrollView.contentView)
        pumpRunLoop(seconds: 0.2)
        // Clip-view origin is not comparable across machines. Growing the
        // document rebases that origin by the appended block's height (114
        // points on the hosted runner, inside a 20-point window locally)
        // while the same line stays on screen. Compare the line's position
        // in the visible rect.
        let readingAnchor = try XCTUnwrap(
            allDescendants(of: LinkTextView.self, in: hosting).first { $0.string.hasPrefix("Reply for turn 9.") }
        )
        let readingAnchorY = readingAnchor.convert(readingAnchor.bounds, to: scrollView.contentView).minY
        thread.turns[9].events.append(
            AgentEventItem(type: "text", text: "\n\n" + String(repeating: "More text arrived while reading.\n", count: 8))
        )
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.25)
        let readingAnchorAfter = try XCTUnwrap(
            allDescendants(of: LinkTextView.self, in: hosting).first { $0.string.hasPrefix("Reply for turn 9.") }
        )
        XCTAssertEqual(
            readingAnchorAfter.convert(readingAnchorAfter.bounds, to: scrollView.contentView).minY,
            readingAnchorY,
            accuracy: 4,
            "A reader who is near the bottom keeps the same line in view"
        )

        // Scroll to the top to read earlier turns.
        scrollView.contentView.scroll(to: NSPoint(x: 0, y: 0))
        scrollView.reflectScrolledClipView(scrollView.contentView)
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.2)

        let savedOriginY = scrollView.contentView.bounds.origin.y
        XCTAssertLessThan(savedOriginY, 100)

        // Appending to the final turn preserves the position while the reader is reviewing earlier turns.
        thread.turns[9].events.append(
            AgentEventItem(type: "text", text: "\n\n" + String(repeating: "Another message was appended.\n", count: 8))
        )
        thread.updatedAt = "2026-12-03T10:10:02Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.25)

        let afterOriginY = scrollView.contentView.bounds.origin.y
        XCTAssertLessThan(abs(afterOriginY - savedOriginY), 40, "Preserve the reading position on earlier turns")
        let distanceFromBottomWhileReading = docView.frame.maxY - scrollView.contentView.bounds.maxY
        XCTAssertGreaterThan(distanceFromBottomWhileReading, 120)

        // Keep the reading position when a new turn starts, including queued turns.
        thread.turns[9].status = "completed"
        thread.turns.append(TurnItem(
            id: "queued-turn", prompt: "Queued instruction", sentAt: "2026-12-03T10:10:03Z",
            events: [], status: "running"
        ))
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.25)

        XCTAssertEqual(scrollView.contentView.bounds.origin.y, savedOriginY, accuracy: 40)

        // Scroll to the bottom after lazy rendering updates the estimated content height.
        for _ in 0..<2 {
            let bottomY = docView.frame.maxY - scrollView.contentView.bounds.height
            scrollView.contentView.scroll(to: NSPoint(x: 0, y: bottomY))
            scrollView.reflectScrolledClipView(scrollView.contentView)
            pumpRunLoop(seconds: 0.2)
        }
        XCTAssertLessThanOrEqual(docView.frame.maxY - scrollView.contentView.bounds.maxY, 8, "The view should return to the bottom before the next turn")
        thread.turns[10].status = "completed"
        thread.turns.append(TurnItem(
            id: "next-turn", prompt: "Next instruction", sentAt: "2026-12-03T10:10:04Z",
            events: [], status: "running"
        ))
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.25)

        XCTAssertLessThanOrEqual(docView.frame.maxY - scrollView.contentView.bounds.maxY, 8)
    }

    func testPromptHistoryPausedUntilEditedTextWasCleared() throws {
        let date = "2026-12-03T10:00:00Z"
        let turn = TurnItem(id: "turn", prompt: "Previous", sentAt: date, events: [], status: "completed")
        let thread = ThreadItem(id: "draft", title: "Draft", provider: .codex, cwd: "/tmp/repo",
                                createdAt: date, updatedAt: date, status: .idle, turns: [
                                    turn, TurnItem(id: "subagent-result-42", prompt: "Result\n<subsession_result>\n{\"status\":\"completed\"}\n</subsession_result>",
                                                   sentAt: date, events: [], status: "completed")
                                ])
        let store = makeTestStore(thread: thread)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first)
        func replaceText(_ text: String) {
            editor.string = text
            editor.didChangeText()
            pumpRunLoop()
        }
        replaceText("Draft")
        XCTAssertEqual(editor.onHistoryKey?(true, 0), false)
        replaceText("")
        XCTAssertEqual(editor.onHistoryKey?(true, 0), true)
        pumpRunLoop()
        XCTAssertEqual(editor.string, "Previous")
        replaceText("Previous edited")
        XCTAssertEqual(editor.onHistoryKey?(true, 0), false)
        XCTAssertEqual(editor.onHistoryKey?(false, editor.string.utf16.count), false)
        replaceText("")
        XCTAssertEqual(editor.onHistoryKey?(true, 0), true)
    }

    func testSmallScrollStepsWithinLongLatestReply() throws {
        let date = "2026-12-03T10:00:00Z"
        let turns = [24, 44].enumerated().map { index, paragraphs in
            let reply = "Reply \(index)\n" + String(repeating: "Reply paragraph.\n\n", count: paragraphs)
            return TurnItem(
                id: "turn-\(index)", prompt: "Question \(index)", sentAt: date,
                events: [AgentEventItem(type: "text", text: reply)], status: "completed"
            )
        }
        let thread = ThreadItem(id: "scroll", title: "Scroll", provider: .agy, cwd: "/tmp/repo",
                                createdAt: date, updatedAt: date, status: .idle, turns: turns)
        let store = makeTestStore(thread: thread)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store), size: NSSize(width: 980, height: 720))
        defer { window.close() }
        pumpRunLoop(seconds: 0.2)
        let scroll = try XCTUnwrap(conversationScrollView(in: hosting))
        let clip = scroll.contentView
        let doc = try XCTUnwrap(scroll.documentView)
        _ = waitForLayout { abs(doc.frame.maxY - clip.bounds.maxY) <= 2 }
        XCTAssertEqual(doc.frame.maxY, clip.bounds.maxY, accuracy: 2)
        // Scroll far enough for the preceding turn to reenter the lazy layout.
        for _ in 0..<65 {
            let distance = doc.frame.maxY - clip.bounds.maxY
            clip.scroll(to: NSPoint(x: 0, y: clip.bounds.minY - 12))
            scroll.reflectScrolledClipView(clip)
            pumpRunLoop(seconds: 0.03)
            XCTAssertEqual(doc.frame.maxY - clip.bounds.maxY, distance + 12, accuracy: 2)
        }
        // Return to the end and check the rendered reply after lazy layout settles.
        clip.scroll(to: NSPoint(x: 0, y: doc.frame.maxY - clip.bounds.height))
        scroll.reflectScrolledClipView(clip)
        pumpRunLoop(seconds: 0.2)
        let reply = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: clip).first {
            $0.string.hasPrefix("Reply 1")
        })
        let gap = clip.bounds.maxY - reply.convert(reply.bounds, to: clip).maxY
        XCTAssertTrue((0...100).contains(gap), "Unexpected space below the reply: \(gap)")
        pumpRunLoop(seconds: 0.3)
        XCTAssertEqual(clip.bounds.maxY - reply.convert(reply.bounds, to: clip).maxY, gap, accuracy: 2)

        clip.scroll(to: NSPoint(x: 0, y: clip.bounds.minY - 180))
        scroll.reflectScrolledClipView(clip)
        pumpRunLoop(seconds: 0.2)
        let offset = clip.bounds.minY
        XCTAssertGreaterThan(doc.frame.maxY - clip.bounds.maxY, 100)

        let other = ThreadItem(id: "other", title: "Other", provider: .agy, cwd: "/tmp/repo",
                               createdAt: date, updatedAt: date, status: .idle, turns: [turns[0]])
        store.threads = [thread, other]
        for selected in [other, thread] {
            store.selectedThreadId = selected.id
            store.selectedThread = selected
            window.layoutIfNeeded()
            pumpRunLoop(seconds: 0.3)
        }
        let restored = try XCTUnwrap(conversationScrollView(in: hosting))
        _ = waitForLayout { abs(restored.contentView.bounds.minY - offset) <= 2 }
        XCTAssertEqual(restored.contentView.bounds.minY, offset, accuracy: 2)
    }

    func testComposerAcceptsNextMessageBeforeSaveResponds() async throws {
        let committed = expectation(description: "save waiting for response")
        let started = expectation(description: "turn started")
        let transport = DelayedDraftSaveTransport(firstSaveCommitted: committed, turnStarted: started)
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!, api: APIClient(transport: transport))
        defer { store.shutdown() }
        store.daemonConnected = true
        store.isBooting = false
        store.selectedThreadId = "t"
        store.selectedThread = ThreadItem(id: "t", title: "T", provider: .codex, cwd: "/tmp", createdAt: "", updatedAt: "", status: .draft)
        store.draftPrompt = "first"
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }
        let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first)
        editor.onSubmit?()
        await fulfillment(of: [committed], timeout: 2)
        pumpRunLoop()
        XCTAssertEqual(store.outgoingDraft?.draft.prompt, "first")
        XCTAssertTrue(editor.isEditable && editor.acceptsInput)
        XCTAssertEqual(editor.string, "")
        editor.insertText("next", replacementRange: editor.selectedRange())
        XCTAssertEqual(store.draftPrompt, "next")
        await transport.releaseFirstSaveReply()
        await fulfillment(of: [started], timeout: 2)
        for _ in 0..<100 where store.isSending { try await Task.sleep(for: .milliseconds(10)) }
        pumpRunLoop()
        XCTAssertNil(store.outgoingDraft)
        XCTAssertEqual(editor.string, "next")
    }

    func testSendingAfterLongReplyShowsNewTurnWithoutScrolling() throws {
        let date = "2026-12-03T10:00:00Z"
        let turns = (0..<10).map { index in
            TurnItem(id: "turn-\(index)", prompt: "Question \(index)", sentAt: date,
                     events: [AgentEventItem(type: "text", text: "Reply \(index)\n" + String(repeating: "Reply.\n\n", count: 50))],
                     status: "completed")
        }
        var thread = ThreadItem(id: "send", title: "Send", provider: .codex, cwd: "/tmp/repo",
                                createdAt: date, updatedAt: date, status: .idle, turns: turns)
        let store = makeTestStore(thread: thread)
        let driver = DisclosureTestDriver()
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store).environment(\.disclosureTestDriver, driver))
        defer { window.close() }

        // Follow only starts at the visible end. The lazy stack's estimated document height
        // can change even while the last reply is on screen.
        func previousReplyVisible(spaceBelow minimum: CGFloat) -> Bool {
            guard let clip = conversationScrollView(in: hosting)?.contentView,
                  let reply = allDescendants(of: LinkTextView.self, in: clip).first(where: { $0.string.hasPrefix("Reply 9") })
            else { return false }
            let space = clip.bounds.maxY - reply.convert(reply.bounds, to: clip).maxY
            return space >= minimum && space < clip.bounds.height
        }
        func layoutSummary() -> String {
            guard let clip = conversationScrollView(in: hosting)?.contentView else { return "No clip view" }
            let frames = allDescendants(of: LinkTextView.self, in: clip)
                .filter { $0.string.hasPrefix("Reply 9") || $0.string == "New reply" }
                .map { $0.convert($0.bounds, to: clip) }
            return "clip=\(clip.bounds) document=\(clip.documentRect) replies=\(frames) next=\(String(describing: driver.isExpanded("next-prompt")))"
        }
        func atLastReply() -> Bool {
            driver.isExpanded("next-prompt") == false && previousReplyVisible(spaceBelow: 0)
        }
        guard waitForLayout(atLastReply) else { return XCTFail("Expected to open at the end of the last reply") }
        let editor = try XCTUnwrap(allDescendants(of: PasteTextView.self, in: hosting).first)
        let draft = String(repeating: "Question\n", count: 12)
        store.draftPrompt = draft
        guard waitForLayout({ editor.string == draft && atLastReply() }) else {
            return XCTFail("Expected the multiline draft to render with the conversation still at the end")
        }

        store.draftPrompt = ""
        thread.turns.append(TurnItem(id: "new", prompt: "Next question", sentAt: date,
                                     events: [], status: "running"))
        thread.status = .running
        store.selectedThread = thread
        XCTAssertTrue(waitForLayout {
            editor.string.isEmpty && driver.isExpanded("next-prompt") == false && previousReplyVisible(spaceBelow: 80)
        }, "Expected the new prompt below the previous reply. \(layoutSummary())")

        thread.turns[10].events = [AgentEventItem(type: "text", text: "New reply")]
        store.selectedThread = thread
        XCTAssertTrue(waitForLayout {
            guard let clip = conversationScrollView(in: hosting)?.contentView,
                  let message = allDescendants(of: LinkTextView.self, in: clip).first(where: { $0.string == "New reply" }) else { return false }
            return driver.isExpanded("next-prompt") == false && clip.bounds.contains(message.convert(message.bounds, to: clip))
        }, "Expected the new reply to be visible. \(layoutSummary())")
    }

    func testOpeningUnevenHistoryShowsLatestReplyAndEnablesPreviousPrompt() throws {
        let date = "2026-12-03T10:00:00Z"
        let turns = (0..<37).map { index in
            let reply = String(repeating: "Reply \(index).\n\n", count: index < 2 ? 90 : 14)
            return TurnItem(id: "turn-\(index)", prompt: "Question \(index)", sentAt: date,
                            events: [AgentEventItem(type: "text", text: reply)], status: "completed")
        }
        let thread = ThreadItem(id: "uneven", title: "Uneven", provider: .codex, cwd: "/tmp/repo",
                                createdAt: date, updatedAt: date, status: .idle, turns: turns)
        let store = makeTestStore(thread: thread)
        store.selectedThread = nil
        let driver = DisclosureTestDriver()
        let (window, hosting) = makeHostedWindow(
            rootView: ContentView(store: store).environment(\.disclosureTestDriver, driver),
            size: NSSize(width: 1440, height: 900)
        )
        defer { window.close() }
        store.selectedThread = thread
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.35)

        let clip = try XCTUnwrap(conversationScrollView(in: hosting)).contentView
        let messages = allDescendants(of: LinkTextView.self, in: clip)
        XCTAssertTrue(messages.contains {
            $0.string.hasPrefix("Reply 36.") && clip.bounds.intersects($0.convert($0.bounds, to: clip))
        })
        XCTAssertEqual(driver.isExpanded("previous-prompt"), true)
    }

    func testSwitchingThreadsShowsLatestMessageWithoutManualScroll() throws {
        func thread(_ id: String, turnCount: Int, longResponseCount: Int = 4, longResponseLines: Int = 80) -> ThreadItem {
            let date = "2026-12-03T10:00:00Z"
            let turns = (0..<turnCount).map { turnIndex in
                let isLatest = turnIndex == turnCount - 1
                let response = isLatest
                    ? "Latest message for \(id)"
                    : String(repeating: "Earlier reply.\n", count: turnIndex < longResponseCount ? longResponseLines : 1)
                return TurnItem(
                    id: "turn-\(turnIndex)",
                    prompt: "Question \(turnIndex)",
                    sentAt: date,
                    events: [AgentEventItem(type: "text", text: response)],
                    status: isLatest ? "running" : "completed"
                )
            }
            return ThreadItem(
                id: id, title: id, provider: .codex, cwd: "/tmp/repo",
                createdAt: date, updatedAt: date, status: .running, turns: turns
            )
        }

        let longThread = thread("long-thread", turnCount: 40)
        let shortThread = thread("short-thread", turnCount: 1)
        let unevenThread = thread("uneven-thread", turnCount: 3, longResponseCount: 1, longResponseLines: 150)
        let store = makeTestStore(thread: longThread)
        store.threads = [longThread, shortThread, unevenThread]
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }

        for thread in [shortThread, longThread, unevenThread, shortThread] {
            store.selectedThreadId = thread.id
            store.selectedThread = thread
            window.layoutIfNeeded()
            pumpRunLoop(seconds: 0.2)

            let scrollView = try XCTUnwrap(conversationScrollView(in: hosting))
            let clip = scrollView.contentView
            let renderedMessages = allDescendants(of: LinkTextView.self, in: clip)
            let message = try XCTUnwrap(
                renderedMessages.first { $0.string == "Latest message for \(thread.id)" },
                "The latest message for \(thread.id) should render"
            )
            let messageFrame = message.convert(message.bounds, to: clip)
            XCTAssertTrue(clip.bounds.intersects(messageFrame), "Opening \(thread.id) should show its latest message in the viewport")
        }
    }

    // MARK: - 2A Condition 4: Redisplay after scrolling and reflow after resizing or font changes

    func testPhase2A_OffscreenReappearWidthResizeAndFontSizeChangeKeepHeightIntact() throws {
        let suite = UUID().uuidString
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        defaults.set(13.0, forKey: "fontSize")

        let targetMarker = "\u{30BF}\u{30FC}\u{30B2}\u{30C3}\u{30C8}\u{672B}\u{5C3E}\u{30BF}\u{30FC}\u{30F3}\u{306E}\u{5168}\u{6587}\u{30C6}\u{30B9}\u{30C8}\u{6587}\u{5B57}\u{5217}"
        // Keep the Japanese paragraph to exercise CJK wrapping at each width.
        let japaneseParagraph = "\u{6298}\u{308A}\u{8FD4}\u{3057}\u{3068}\u{9AD8}\u{3055}\u{8A08}\u{7B97}\u{3092}\u{691C}\u{8A3C}\u{3059}\u{308B}\u{305F}\u{3081}\u{306E}\u{5341}\u{5206}\u{306A}\u{9577}\u{3055}\u{3092}\u{6301}\u{3064}\u{65E5}\u{672C}\u{8A9E}\u{30C6}\u{30AD}\u{30B9}\u{30C8}\u{3067}\u{3059}\u{3002}"
        let longBody = targetMarker + "\n\n" + String(repeating: japaneseParagraph, count: 10)
        var turns: [TurnItem] = (0..<8).map { i in
            TurnItem(
                id: "hist-\(i)",
                prompt: "Earlier turn \(i)",
                sentAt: "2026-12-03T09:0\(i):00Z",
                events: [AgentEventItem(type: "text", text: String(repeating: "Response for earlier turn \(i).", count: 16))],
                status: "completed"
            )
        }
        turns.append(TurnItem(
            id: "target-turn",
            prompt: "Final question",
            sentAt: "2026-12-03T09:50:00Z",
            events: [AgentEventItem(type: "text", text: longBody)],
            status: "completed"
        ))
        let thread = ThreadItem(
            id: "thread-layout",
            title: "Conversation reflow",
            provider: .codex,
            cwd: "/tmp/repo",
            createdAt: "2026-12-03T09:00:00Z",
            updatedAt: "2026-12-03T09:50:00Z",
            status: .idle,
            turns: turns
        )
        let store = makeTestStore(thread: thread)
        let (window, hosting) = makeHostedWindow(
            rootView: ContentView(store: store).defaultAppStorage(defaults),
            size: NSSize(width: 1180, height: 560)
        )
        defer { window.close() }
        pumpRunLoop(seconds: 0.2)

        let scrollView = try XCTUnwrap(conversationScrollView(in: hosting))
        let docView = try XCTUnwrap(scrollView.documentView)

        // 1. Scroll to the top to move the final turn offscreen, then scroll back to redisplay it.
        scrollView.contentView.scroll(to: NSPoint(x: 0, y: 0))
        scrollView.reflectScrolledClipView(scrollView.contentView)
        pumpRunLoop(seconds: 0.15)

        func scrollToFinalTurn() {
            let bottomY = max(0, docView.frame.height - scrollView.contentView.bounds.height)
            scrollView.contentView.scroll(to: NSPoint(x: 0, y: bottomY))
            scrollView.reflectScrolledClipView(scrollView.contentView)
            window.layoutIfNeeded()
            pumpRunLoop(seconds: 0.15)
        }
        scrollToFinalTurn()

        let findTargetView: () -> LinkTextView? = {
            self.allDescendants(of: LinkTextView.self, in: hosting).first { $0.string.contains(targetMarker) }
        }
        let wideView = try XCTUnwrap(findTargetView(), "The final turn should render after scrolling back to it")
        XCTAssertTrue(wideView.string.contains(targetMarker))
        XCTAssertTrue(wideView.string.contains(japaneseParagraph))
        let wideHeight = wideView.frame.height
        XCTAssertGreaterThanOrEqual(wideHeight + 1, usedTextHeight(of: wideView))

        // 2. Narrow the window to increase wrapping and height without clipping (minimum width 820).
        window.setContentSize(NSSize(width: 840, height: 560))
        pumpRunLoop(seconds: 0.25)
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.1)

        let narrowView = try XCTUnwrap(findTargetView())
        let narrowHeight = narrowView.frame.height
        XCTAssertGreaterThan(narrowHeight, wideHeight, "A narrower window should wrap the text into a taller view (wide=\(wideHeight), narrow=\(narrowHeight), used=\(usedTextHeight(of: narrowView)))")
        XCTAssertGreaterThanOrEqual(narrowHeight + 1, usedTextHeight(of: narrowView))

        // Restore the original width. Also resize a standalone ScrollView and LazyVStack from 760 to 420 and back.
        window.setContentSize(NSSize(width: 1180, height: 560))
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.25)
        window.layoutIfNeeded()
        let restoredView = try XCTUnwrap(findTargetView())
        XCTAssertGreaterThanOrEqual(restoredView.frame.height + 1, usedTextHeight(of: restoredView))

        // 3. Increase the font size from 13 pt to 18 pt to grow the view without clipping.
        let baseHeight = restoredView.frame.height
        defaults.set(18.0, forKey: "fontSize")
        pumpRunLoop(seconds: 0.2)
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.1)

        // Larger history rows can move the final turn outside the lazy stack's viewport.
        scrollToFinalTurn()
        let largeFontView = try XCTUnwrap(findTargetView())
        XCTAssertGreaterThan(largeFontView.frame.height, baseHeight + 10, "A larger font should increase the height")
        XCTAssertGreaterThanOrEqual(largeFontView.frame.height + 1, usedTextHeight(of: largeFontView))

        // 4. Check narrowing and widening in a standalone ScrollView with a LazyVStack and TurnCardView.
        defaults.set(13.0, forKey: "fontSize")
        let resizeRoot = ScrollView {
            LazyVStack(alignment: .leading, spacing: 16) {
                TurnCardView(turn: turns.last!, cwd: "/tmp/repo")
            }
            .padding(16)
        }
        let (resizeWindow, resizeHosting) = makeHostedWindow(
            rootView: resizeRoot.defaultAppStorage(defaults),
            size: NSSize(width: 760, height: 520)
        )
        defer { resizeWindow.close() }
        let findResizeTarget: () -> LinkTextView? = {
            self.allDescendants(of: LinkTextView.self, in: resizeHosting).first { $0.string.contains(targetMarker) }
        }
        let rWide = try XCTUnwrap(findResizeTarget())
        let rWideHeight = rWide.frame.height
        XCTAssertGreaterThanOrEqual(rWideHeight + 1, usedTextHeight(of: rWide))

        resizeWindow.setContentSize(NSSize(width: 420, height: 520))
        resizeWindow.layoutIfNeeded()
        pumpRunLoop(seconds: 0.2)
        resizeWindow.layoutIfNeeded()
        let rNarrow = try XCTUnwrap(findResizeTarget())
        let rNarrowHeight = rNarrow.frame.height
        XCTAssertGreaterThan(rNarrowHeight, rWideHeight + 20, "Narrowing the view should increase its height")
        XCTAssertGreaterThanOrEqual(rNarrowHeight + 1, usedTextHeight(of: rNarrow))

        resizeWindow.setContentSize(NSSize(width: 760, height: 520))
        resizeWindow.layoutIfNeeded()
        pumpRunLoop(seconds: 0.2)
        resizeWindow.layoutIfNeeded()
        let rExpanded = try XCTUnwrap(findResizeTarget())
        let rScroll = conversationScrollView(in: resizeHosting)
        let sizeWideDirect = linkTextSize(rExpanded, proposedWidth: 728)
        XCTAssertLessThan(
            rExpanded.frame.height,
            rNarrowHeight - 20,
            "Widening the view should restore its original height hosting=\(resizeHosting.frame.size) scrollDoc=\(String(describing: rScroll?.documentView?.frame.size)) rWideH=\(rWideHeight) rNarrowH=\(rNarrowHeight) rExpanded=\(rExpanded.frame.size) container=\(String(describing: rExpanded.textContainer?.containerSize)) tracksW=\(String(describing: rExpanded.textContainer?.widthTracksTextView)) maxSize=\(rExpanded.maxSize) direct728=\(String(describing: sizeWideDirect))"
        )
        XCTAssertGreaterThanOrEqual(rExpanded.frame.height + 1, usedTextHeight(of: rExpanded))
    }

    // MARK: - 2A Condition 5: Activity and tool details stay open through polling updates

    func testPhase2A_ExpandedActivityAndToolRemainOpenAcrossPollingUpdates() throws {
        let tool1 = AgentEventItem(
            type: "tool",
            name: "command_execution",
            input: .object(["command": .string("swift test --filter Foo")]),
            output: .string("running initial step"),
            status: "running"
        )
        var thread = ThreadItem(
            id: "thread-disclosure",
            title: "Disclosure state persistence",
            provider: .codex,
            cwd: "/tmp/repo",
            createdAt: "2026-12-03T10:00:00Z",
            updatedAt: "2026-12-03T10:00:00Z",
            status: .running,
            turns: [
                TurnItem(
                    id: "turn-disc",
                    prompt: "Run the tests",
                    sentAt: "2026-12-03T10:00:00Z",
                    events: [
                        tool1,
                        AgentEventItem(type: "text", text: "Running the tests."),
                    ],
                    status: "running"
                ),
            ]
        )
        let store = makeTestStore(thread: thread)
        let driver = DisclosureTestDriver()
        let (window, hosting) = makeHostedWindow(
            rootView: ContentView(store: store).environment(\.disclosureTestDriver, driver)
        )
        defer { window.close() }

        let answerView = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: hosting).first)

        // The activity starts collapsed.
        XCTAssertEqual(driver.isExpanded("running-activity"), false)

        // Expand the activity.
        XCTAssertTrue(driver.toggle("running-activity"))
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        XCTAssertEqual(driver.isExpanded("running-activity"), true)
        XCTAssertEqual(driver.isExpanded("live-tool:turn-disc:0"), false)

        // Expand the tool row.
        XCTAssertTrue(driver.toggle("live-tool:turn-disc:0"))
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        XCTAssertEqual(driver.isExpanded("live-tool:turn-disc:0"), true)
        let answerXBefore = answerView.convert(answerView.bounds, to: hosting).minX

        let output = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: hosting).first { $0.string == "running initial step" })
        let selected = NSRange(location: 0, length: 7)
        output.setSelectedRange(selected)
        // First poll updates tool output and appends response text.
        thread.turns[0].events[0].output = .string("running initial step\nall passed" + String(repeating: "\nlog line", count: 80))
        thread.turns[0].events[0].status = "completed"
        thread.turns[0].events.append(AgentEventItem(type: "text", text: "\nUpdate 1: Almost done."))
        thread.updatedAt = "2026-12-03T10:00:01Z"
        store.selectedThread = thread
        store.threads = [thread]
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.1)

        // Second poll adds a tool and appends more response text.
        thread.turns[0].events.append(AgentEventItem(
            type: "tool",
            name: "read_file",
            input: .object(["path": .string("README.md")]),
            status: "failed"
        ))
        thread.turns[0].events.append(AgentEventItem(type: "text", text: "\nUpdate 2: Verification complete."))
        thread.updatedAt = "2026-12-03T10:00:02Z"
        store.selectedThread = thread
        store.threads = [thread]
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.1)

        // Activity and tool details stay expanded, and the second tool row is mounted.
        XCTAssertEqual(driver.isExpanded("running-activity"), true, "Activity should stay expanded after polling")
        XCTAssertEqual(driver.isExpanded("live-tool:turn-disc:0"), true, "The first tool should stay expanded after polling")
        XCTAssertEqual(driver.isExpanded("live-tool:turn-disc:3"), false, "The new tool row should render")
        XCTAssertTrue(
            allDescendants(of: LinkTextView.self, in: hosting).contains { $0 === answerView },
            "Polling should keep updating the same response view"
        )
        XCTAssertTrue(answerView.string.contains("Running the tests."))
        XCTAssertTrue(answerView.string.contains("Update 2: Verification complete."), "The response should reflect the latest update")
        XCTAssertEqual(output.selectedRange(), selected)
        XCTAssertTrue(output.string.contains("all passed"))
        XCTAssertTrue(output.isDescendant(of: hosting))
        XCTAssertEqual(answerView.convert(answerView.bounds, to: hosting).minX, answerXBefore, accuracy: 1)
        XCTAssertTrue(driver.toggle("running-activity"))
        pumpRunLoop()
        XCTAssertTrue(allAccessibilityStaticTexts(in: hosting).contains { $0.contains("README.md") })
        thread.status = .idle
        thread.turns[0].status = "completed"
        store.selectedThread = thread
        pumpRunLoop(seconds: 0.2)
        XCTAssertTrue(driver.toggle("activity:turn-disc"))
        pumpRunLoop()
        XCTAssertEqual(driver.isExpanded("tool:turn-disc:0"), false)
    }

    // MARK: - 2B: Thought summaries and running activity priority

    func testPhase2B_ThoughtSummaryExtractionAndRunningPriority() {
        // Use the last bold heading when there are several.
        let multiHeading = """
        **Investigating the build failure**

        Checked ContentView.swift first.

        **Planning the implementation**

        Will update MarkdownLinkText.swift next.
        """
        XCTAssertEqual(extractLatestThoughtSummary(multiHeading), "Planning the implementation")

        // ATX headings also qualify as summaries.
        let atxHeading = """
        Initial notes

        ## \u{30C6}\u{30B9}\u{30C8}\u{8A2D}\u{8A08}\u{3092}\u{8A70}\u{3081}\u{308B}

        List each test condition.
        """
        XCTAssertEqual(extractLatestThoughtSummary(atxHeading), "\u{30C6}\u{30B9}\u{30C8}\u{8A2D}\u{8A08}\u{3092}\u{8A70}\u{3081}\u{308B}")

        // When there is no heading, skip blank lines and dividers and use the last line of text.
        let plain = """
        First line.
        - \u{5DEE}\u{5206}\u{3092}\u{78BA}\u{8A8D}\u{3057}\u{3066}\u{4FEE}\u{6B63}\u{65B9}\u{91DD}\u{3092}\u{6C7A}\u{3081}\u{308B}

        ---

        """
        XCTAssertEqual(extractLatestThoughtSummary(plain), "\u{5DEE}\u{5206}\u{3092}\u{78BA}\u{8A8D}\u{3057}\u{3066}\u{4FEE}\u{6B63}\u{65B9}\u{91DD}\u{3092}\u{6C7A}\u{3081}\u{308B}")

        // A whitespace-only message returns nil.
        XCTAssertNil(extractLatestThoughtSummary("   \n\n  "))

        // runningThoughtSummary only returns a summary for an active turn without a running tool.
        let thinkingTurn = TurnItem(
            id: "t-think",
            prompt: "Make the change",
            sentAt: "2026-12-03T10:00:00Z",
            events: [
                AgentEventItem(type: "thought", text: "**\u{539F}\u{56E0}\u{3092}\u{5207}\u{308A}\u{5206}\u{3051}\u{308B}**\n\n\u{30ED}\u{30B0}\u{3092}\u{78BA}\u{8A8D}\u{3057}\u{3066}\u{3044}\u{307E}\u{3059}\u{3002}"),
            ],
            status: "running"
        )
        let thinkingThread = ThreadItem(
            id: "th-think",
            title: "Investigating the issue",
            provider: .codex,
            cwd: "/repo",
            createdAt: "2026-12-03T10:00:00Z",
            updatedAt: "2026-12-03T10:00:01Z",
            status: .running,
            turns: [thinkingTurn]
        )
        XCTAssertEqual(runningThoughtSummary(for: thinkingThread), "\u{539F}\u{56E0}\u{3092}\u{5207}\u{308A}\u{5206}\u{3051}\u{308B}")

        // A running tool takes precedence and the thought summary is nil.
        var runningToolThread = thinkingThread
        runningToolThread.turns[0].events.append(
            AgentEventItem(type: "tool", name: "command_execution", input: .object(["command": .string("swift test")]), status: "running")
        )
        XCTAssertNotNil(runningActivity(for: runningToolThread))
        XCTAssertNil(runningThoughtSummary(for: runningToolThread))

        // A pending crit review takes priority and suppresses the thought summary.
        var critThread = thinkingThread
        critThread.turns[0].events.append(
            AgentEventItem(
                type: "tool",
                name: "command_execution",
                input: .object(["command": .string("crit")]),
                output: .string("Connected to crit daemon at http://127.0.0.1:43210"),
                status: "running"
            )
        )
        XCTAssertEqual(runningActivity(for: critThread)?.isWaitingReview, true)
        XCTAssertNil(runningThoughtSummary(for: critThread))

        // A thread waiting for approval or already finished has no running thought summary.
        var waitingPermThread = thinkingThread
        waitingPermThread.status = .waitingPermission
        XCTAssertNil(runningThoughtSummary(for: waitingPermThread))

        var idleThread = thinkingThread
        idleThread.status = .idle
        XCTAssertNil(runningThoughtSummary(for: idleThread))
    }

    func testRunningActivityEventsKeepMessagesInOrderAndJoinThoughtChunks() {
        let legacyThought = #"{"params":{"update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"\u78ba\u8a8d\u4e2d"}}}}"#
        let events = runningActivityEvents([
            AgentEventItem(type: "text", text: "Starting work"),
            AgentEventItem(type: "thought", text: "\u{30ED}\u{30B0}\u{3092}"),
            AgentEventItem(type: "usage", used: 42),
            AgentEventItem(type: "raw", line: legacyThought),
            AgentEventItem(type: "tool", name: "command_execution", status: "completed"),
            AgentEventItem(type: "thought", text: " "),
            AgentEventItem(type: "permission", title: "Waiting for approval"),
            AgentEventItem(type: "error", message: "Failed"),
            AgentEventItem(type: "status", status: "running"),
            AgentEventItem(type: "thought", text: "Check the next step"),
        ])

        XCTAssertEqual(events.map(\.type), ["text", "thought", "tool", "permission", "error", "thought"])
        XCTAssertEqual(events.compactMap(\.text), ["Starting work", "\u{30ED}\u{30B0}\u{3092}\u{78BA}\u{8A8D}\u{4E2D}", "Check the next step"])
    }

    // MARK: - 2B: Pending crit review takes priority over concurrent tools

    func testPhase2B_RunningActivityPrefersCritReviewOverConcurrentRunningTools() throws {
        func makeThread(_ events: [AgentEventItem]) -> ThreadItem {
            ThreadItem(
                id: "th-crit-priority",
                title: "crit review priority",
                provider: .codex,
                cwd: "/tmp/repo",
                createdAt: "2026-12-03T10:00:00Z",
                updatedAt: "2026-12-03T10:00:01Z",
                status: .running,
                turns: [
                    TurnItem(
                        id: "turn-crit",
                        prompt: "Review the changes",
                        sentAt: "2026-12-03T10:00:00Z",
                        events: events,
                        status: "running"
                    )
                ]
            )
        }

        let critEvent = AgentEventItem(
            type: "tool",
            name: "command_execution",
            input: .object(["command": .string("crit")]),
            output: .string("Connected to crit daemon at http://127.0.0.1:43210 (session ab12)"),
            status: "running"
        )
        let testEvent = AgentEventItem(
            type: "tool",
            name: "command_execution",
            input: .object(["command": .string("swift test --filter Plan")]),
            status: "running",
            startedAt: "2026-12-03T10:01:00Z"
        )

        // Keep the review action available when swift test starts after crit.
        let critFirst = try XCTUnwrap(runningActivity(for: makeThread([critEvent, testEvent])))
        XCTAssertTrue(critFirst.isWaitingReview)
        XCTAssertEqual(critFirst.command, "crit")
        XCTAssertEqual(critFirst.reviewURL, URL(string: "http://127.0.0.1:43210"))

        // Give crit priority regardless of event order.
        let critLast = try XCTUnwrap(runningActivity(for: makeThread([testEvent, critEvent])))
        XCTAssertTrue(critLast.isWaitingReview)
        XCTAssertEqual(critLast.reviewURL, URL(string: "http://127.0.0.1:43210"))

        // Keep showing the oldest running tool when another starts.
        let readFile = AgentEventItem(
            type: "tool",
            name: "read_file",
            input: .object(["path": .string("README.md")]),
            status: "running",
            startedAt: "2026-12-03T10:00:01Z"
        )
        let oldestTool = try XCTUnwrap(runningActivity(for: makeThread([testEvent, readFile])))
        XCTAssertFalse(oldestTool.isWaitingReview)
        XCTAssertEqual(oldestTool.detail, "README.md")
        XCTAssertEqual(oldestTool.startedAt, parseISO8601Date("2026-12-03T10:00:01Z"))

        // When a polling command is active, a crit connection log in the same turn still takes priority.
        let connectionCompleted = AgentEventItem(
            type: "tool",
            name: "command_execution",
            input: .object(["command": .string("crit")]),
            output: .string("Connected to crit daemon at http://127.0.0.1:43210"),
            status: "completed"
        )
        let watchEvent = AgentEventItem(
            type: "tool",
            name: "command_execution",
            input: .object(["command": .string("sleep 60; cat /tmp/crit-review.log")]),
            status: "running"
        )
        let watching = try XCTUnwrap(runningActivity(for: makeThread([connectionCompleted, watchEvent, testEvent])))
        XCTAssertTrue(watching.isWaitingReview)
        XCTAssertEqual(watching.command, "sleep 60; cat /tmp/crit-review.log")
        XCTAssertEqual(watching.reviewURL, URL(string: "http://127.0.0.1:43210"))

        // Suppress the thought summary while waiting for review.
        XCTAssertNil(runningThoughtSummary(for: makeThread([critEvent, testEvent])))
    }

    // MARK: - 2B: Hover anchor updates and preview cancellation when the window loses focus

    private func makeHoverWindowAndView(width: CGFloat = 480, height: CGFloat = 320) -> (NSWindow, LinkTextView) {
        _ = NSApplication.shared
        let view = makeLinkTextView()
        view.frame = NSRect(x: 0, y: 0, width: width, height: height)
        let window = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: width, height: height),
            styleMask: [.titled],
            backing: .buffered,
            defer: false
        )
        window.isReleasedWhenClosed = false
        window.contentView = view
        return (window, view)
    }

    func testPhase2B_HoverAnchorUpdatesWhileWaitingAndPreviewUsesLatestRect() throws {
        let (window, hoverView) = makeHoverWindowAndView()
        window.makeKeyAndOrderFront(nil)
        hoverView.keyWindowOverrideForTesting = true
        defer { hoverView.cancelHover(); window.orderOut(nil); window.close() }

        let linkA = URL(string: "https://example.com/a")!
        let initial = markdownAttributedText("[LinkA](https://example.com/a) has an explanation.", cwd: "/tmp", fontSize: 13)
        hoverView.applyAttributedText(initial)
        let initialRange = NSRange(try XCTUnwrap(hoverView.string.range(of: "LinkA")), in: hoverView.string)
        let initialRect = try XCTUnwrap(hoverView.linkRect(at: initialRange.location))
        let initialWindowPoint = hoverView.convert(NSPoint(x: initialRect.midX, y: initialRect.midY), to: nil)

        hoverView.reevaluateHover(atWindowPoint: initialWindowPoint)
        XCTAssertEqual(hoverView.hoveredURL, linkA)
        XCTAssertTrue(hoverView.hasActiveHoverTaskForTesting)
        XCTAssertEqual(hoverView.hoveredRectForTesting?.midY ?? -1, initialRect.midY, accuracy: 1)

        // If the link moves during the hover delay, update the anchor and keep the original timer.
        let moved = markdownAttributedText(
            "A paragraph was inserted above the link.\n\n[LinkA](https://example.com/a) has an explanation.",
            cwd: "/tmp",
            fontSize: 13
        )
        // Measure the moved link's rectangle in a separate view of the same width.
        let (measureWindow, measureView) = makeHoverWindowAndView()
        defer { measureWindow.close() }
        measureView.applyAttributedText(moved)
        let movedRange = NSRange(try XCTUnwrap(measureView.string.range(of: "LinkA")), in: measureView.string)
        let movedRect = try XCTUnwrap(measureView.linkRect(at: movedRange.location))
        XCTAssertGreaterThan(movedRect.minY, initialRect.minY + 10)

        let movedWindowPoint = hoverView.convert(NSPoint(x: movedRect.midX, y: movedRect.midY), to: nil)
        hoverView.applyAttributedText(moved, mouseLocationInWindow: movedWindowPoint)
        XCTAssertEqual(hoverView.hoveredURL, linkA, "A stable URL should keep the hover active")
        XCTAssertTrue(hoverView.hasActiveHoverTaskForTesting, "A stable URL should keep the original hover timer")
        XCTAssertEqual(hoverView.hoveredRectForTesting?.midY ?? -1, movedRect.midY, accuracy: 1, "The pending preview should anchor to the moved link")

        // Display the preview at the updated anchor.
        pumpRunLoop(seconds: 0.7)
        let anchor = try XCTUnwrap(hoverView.shownPreviewAnchorRectForTesting)
        XCTAssertEqual(anchor.midY, movedRect.midY, accuracy: 1.5)
        XCTAssertEqual(anchor.midX, movedRect.midX, accuracy: 1.5)
    }

    func testPhase2B_HoverSuppressedInNonKeyWindowAndPendingTaskDoesNotShow() throws {
        let (window, hoverView) = makeHoverWindowAndView()
        window.makeKeyAndOrderFront(nil)
        defer { window.close() }

        let attr = markdownAttributedText("[LinkA](https://example.com/a) has an explanation.", cwd: "/tmp", fontSize: 13)
        hoverView.applyAttributedText(attr)
        let range = NSRange(try XCTUnwrap(hoverView.string.range(of: "LinkA")), in: hoverView.string)
        let rect = try XCTUnwrap(hoverView.linkRect(at: range.location))
        let windowPoint = hoverView.convert(NSPoint(x: rect.midX, y: rect.midY), to: nil)

        // Hovering over a link in an inactive window does not start a preview.
        hoverView.keyWindowOverrideForTesting = false
        hoverView.reevaluateHover(atWindowPoint: windowPoint)
        XCTAssertNil(hoverView.hoveredURL)
        XCTAssertFalse(hoverView.hasActiveHoverTaskForTesting)
        XCTAssertNil(hoverView.shownPreviewAnchorRectForTesting)

        // The hover starts when the window becomes key.
        hoverView.keyWindowOverrideForTesting = true
        hoverView.reevaluateHover(atWindowPoint: windowPoint)
        XCTAssertEqual(hoverView.hoveredURL, URL(string: "https://example.com/a"))
        XCTAssertTrue(hoverView.hasActiveHoverTaskForTesting)

        // Losing key window status before the timer fires cancels the pending preview.
        hoverView.keyWindowOverrideForTesting = false
        pumpRunLoop(seconds: 0.7)
        XCTAssertNil(hoverView.shownPreviewAnchorRectForTesting)
        hoverView.cancelHover()
    }

    // MARK: - 2B: agy plans at the JSON root or in JSON-RPC params.update

    func testPhase2B_OrganizeTurnEventsExtractsAgyPlanFromJSONRPCAndRootFormats() {
        let rootPlan = #"{"sessionUpdate":"plan","entries":[{"content":"Previous plan: investigate","status":"in_progress","priority":"high"}]}"#
        let rpcPlan = #"{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-1","update":{"sessionUpdate":"plan","entries":[{"content":"Inspect the code","status":"completed","priority":"high"},{"content":"Implement phase 2B","status":"in_progress","priority":"medium"},{"content":"Verify the build","status":"pending","priority":"low"}]}}}"#
        let malformedPlan = #"{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"plan"}}}"#
        let unknownRpc = #"{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"future_custom_event","foo":1}}}"#

        let organized = organizeTurnEvents([
            AgentEventItem(type: "thought", text: "Thought only"),
            AgentEventItem(type: "raw", line: rootPlan),
            AgentEventItem(type: "raw", line: rpcPlan),
            AgentEventItem(type: "raw", line: malformedPlan),
            AgentEventItem(type: "raw", line: unknownRpc),
        ])

        XCTAssertEqual(organized.planEntries, [
            PlanEntry(id: 0, content: "Inspect the code", status: .completed, priority: "high"),
            PlanEntry(id: 1, content: "Implement phase 2B", status: .inProgress, priority: "medium"),
            PlanEntry(id: 2, content: "Verify the build", status: .pending, priority: "low"),
        ])
        XCTAssertEqual(organized.otherRaw, [unknownRpc], "Keep only unrecognized events in otherRaw")
        XCTAssertNil(activitySummaryLabel(organized), "A turn with only thought text should have no activity summary")

        // An empty snapshot clears the plan.
        let cleared = organizeTurnEvents([
            AgentEventItem(type: "raw", line: rpcPlan),
            AgentEventItem(type: "raw", line: #"{"sessionUpdate":"plan","entries":[]}"#),
        ])
        XCTAssertTrue(cleared.planEntries.isEmpty)
        XCTAssertTrue(cleared.otherRaw.isEmpty)
    }

    // MARK: - 2B: Malformed updates preserve the previous plan

    func testPhase2B_BrokenPlanSnapshotKeepsPreviousEntries() {
        let validPlan = #"{"sessionUpdate":"plan","entries":[{"content":"Plan A","status":"in_progress","priority":"high"}]}"#
        let brokenRoot = #"{"sessionUpdate":"plan","entries":[null,{"content":" "}]}"#
        let brokenRPC = #"{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"plan","entries":[null,{"content":" "}]}}}"#
        let emptyPlan = #"{"sessionUpdate":"plan","entries":[]}"#
        func raw(_ line: String) -> AgentEventItem {
            AgentEventItem(type: "raw", line: line)
        }

        // A malformed update at the JSON root keeps the last valid plan.
        let keptRoot = organizeTurnEvents([raw(validPlan), raw(brokenRoot)])
        XCTAssertEqual(keptRoot.planEntries, [PlanEntry(id: 0, content: "Plan A", status: .inProgress, priority: "high")])
        XCTAssertTrue(keptRoot.otherRaw.isEmpty, "Recognized plan notifications should be excluded from otherRaw")

        // Malformed updates in JSON-RPC params.update also preserve the plan.
        let keptRPC = organizeTurnEvents([raw(validPlan), raw(brokenRPC)])
        XCTAssertEqual(keptRPC.planEntries.map(\.content), ["Plan A"])
        XCTAssertTrue(keptRPC.otherRaw.isEmpty)

        // An explicit empty array clears the plan.
        let cleared = organizeTurnEvents([raw(validPlan), raw(emptyPlan)])
        XCTAssertTrue(cleared.planEntries.isEmpty)
        XCTAssertTrue(cleared.otherRaw.isEmpty)
    }

    // MARK: - 2B: Heading extraction in thought summaries

    func testPhase2B_ThoughtSummaryHeadingEdgeCases() {
        // Ignore `# shell comment` inside a fenced code block.
        let fenced = """
        ## \u{5B9F}\u{88C5}\u{65B9}\u{91DD}

        ```bash
        # shell comment
        ls -la
        ```
        """
        XCTAssertEqual(extractLatestThoughtSummary(fenced), "\u{5B9F}\u{88C5}\u{65B9}\u{91DD}")

        // Use a heading that follows the code fence.
        let fencedThenHeading = """
        ```bash
        # comment
        ```

        ## \u{3042}\u{3068}\u{306E}\u{898B}\u{51FA}\u{3057}
        """
        XCTAssertEqual(extractLatestThoughtSummary(fencedThenHeading), "\u{3042}\u{3068}\u{306E}\u{898B}\u{51FA}\u{3057}")

        // Recognize bold headings with underscores.
        XCTAssertEqual(extractLatestThoughtSummary("**Review foo_bar.swift**"), "Review foo_bar.swift")

        // Keep the # in C# and remove closing hashes separated by whitespace.
        XCTAssertEqual(extractLatestThoughtSummary("## Understand C#"), "Understand C#")
        XCTAssertEqual(extractLatestThoughtSummary("## \u{898B}\u{51FA}\u{3057} ##"), "\u{898B}\u{51FA}\u{3057}")

        // Without a heading, use the last line of text.
        XCTAssertEqual(extractLatestThoughtSummary("\u{672C}\u{6587}\u{306E}\u{307F}\u{3067}\u{3059}\u{3002}"), "\u{672C}\u{6587}\u{306E}\u{307F}\u{3067}\u{3059}\u{3002}")
    }

    // MARK: - 2B: Separate thought block with secondary Markdown styling and persistent disclosure

    func testPhase2B_ThoughtMarkdownRendersSecondaryColorAndStaysExpandedAcrossPolling() throws {
        let thoughtMD = """
        ## \u{8ABF}\u{67FB}\u{30E1}\u{30E2}

        - `ContentView.swift` \u{3092}\u{78BA}\u{8A8D}
        - **\u{91CD}\u{8981}** \u{306A}\u{5206}\u{5C90}\u{3092}\u{78BA}\u{8A8D}
        """
        let attr13 = markdownAttributedText(thoughtMD, cwd: "/repo", fontSize: 13, isSecondary: true)
        let attr18 = markdownAttributedText(thoughtMD, cwd: "/repo", fontSize: 18, isSecondary: true)

        let headingRange = NSRange(try XCTUnwrap(attr13.string.range(of: "\u{8ABF}\u{67FB}\u{30E1}\u{30E2}")), in: attr13.string)
        let headingColor = try XCTUnwrap(attr13.attribute(.foregroundColor, at: headingRange.location, effectiveRange: nil) as? NSColor)
        XCTAssertEqual(headingColor, NSColor.secondaryLabelColor)

        let codeRange = NSRange(try XCTUnwrap(attr13.string.range(of: "ContentView.swift")), in: attr13.string)
        XCTAssertEqual(attr13.attribute(.shioriInlineCode, at: codeRange.location, effectiveRange: nil) as? Bool, true)

        let font13 = try XCTUnwrap(attr13.attribute(.font, at: headingRange.location, effectiveRange: nil) as? NSFont)
        let font18 = try XCTUnwrap(attr18.attribute(.font, at: headingRange.location, effectiveRange: nil) as? NSFont)
        XCTAssertGreaterThan(font18.pointSize, font13.pointSize, "Thought Markdown should follow the font size setting")

        // In ContentView, a turn with only thoughts has its own expandable block and no activity group.
        var thread = ThreadItem(
            id: "th-thought-ui",
            title: "Separate thought block",
            provider: .agy,
            cwd: "/repo",
            createdAt: "2026-12-03T10:00:00Z",
            updatedAt: "2026-12-03T10:00:00Z",
            status: .running,
            turns: [
                TurnItem(
                    id: "turn-thought",
                    prompt: "Think through the problem",
                    sentAt: "2026-12-03T10:00:00Z",
                    events: [
                        AgentEventItem(type: "thought", text: thoughtMD),
                        AgentEventItem(type: "text", text: "The answer starts here."),
                    ],
                    status: "running"
                ),
            ]
        )
        let store = makeTestStore(thread: thread)
        let driver = DisclosureTestDriver()
        let (window, hosting) = makeHostedWindow(
            rootView: ContentView(store: store).environment(\.disclosureTestDriver, driver)
        )
        defer { window.close() }

        XCTAssertNil(driver.isExpanded("activity:turn-thought"), "A thought-only turn should have no activity group")
        XCTAssertEqual(driver.isExpanded("thought:turn-thought"), false)
        XCTAssertEqual(allDescendants(of: LinkTextView.self, in: hosting).count, 1)

        // Expanding the thought block renders Markdown in a LinkTextView.
        XCTAssertTrue(driver.toggle("thought:turn-thought"))
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        XCTAssertEqual(driver.isExpanded("thought:turn-thought"), true)
        let linkViewsAfterExpand = allDescendants(of: LinkTextView.self, in: hosting)
        XCTAssertEqual(linkViewsAfterExpand.count, 2)
        XCTAssertTrue(linkViewsAfterExpand.contains { $0.string.contains("\u{8ABF}\u{67FB}\u{30E1}\u{30E2}") && $0.string.contains("•  ContentView.swift \u{3092}\u{78BA}\u{8A8D}") })

        // The thought block stays expanded after a polling update.
        thread.turns[0].events.append(AgentEventItem(type: "thought", text: "\n- \u{8FFD}\u{8A18}\u{306E}\u{601D}\u{8003}\u{9805}\u{76EE}"))
        thread.turns[0].events.append(AgentEventItem(type: "text", text: "\nThe answer continues."))
        thread.updatedAt = "2026-12-03T10:00:01Z"
        store.selectedThread = thread
        store.threads = [thread]
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        XCTAssertEqual(driver.isExpanded("thought:turn-thought"), true)
        XCTAssertTrue(allDescendants(of: LinkTextView.self, in: hosting).contains { $0.string.contains("\u{8FFD}\u{8A18}\u{306E}\u{601D}\u{8003}\u{9805}\u{76EE}") })
    }

    func testSpawnToolRendersBesideChildWithoutDuplicateActivity() throws {
        let link = SubagentLink(threadId: "child", parentTurnId: "spawn-turn", requestId: "spawn-1")
        let tool = AgentEventItem(
            type: "tool", name: "mcp__shiori__spawn_subsession",
            input: .object(["request_id": .string("spawn-1")]),
            output: .string("spawn accepted"), status: "completed"
        )
        let turn = TurnItem(id: link.parentTurnId, prompt: "Delegate the task", sentAt: "2026-12-04T00:00:00Z", events: [tool], status: "completed")
        let child = ThreadItem(
            id: link.threadId, title: "Child", provider: .codex, cwd: "/repo",
            createdAt: turn.sentAt, updatedAt: turn.sentAt, status: .waitingPermission
        )
        let driver = DisclosureTestDriver()
        let (window, hosting) = makeHostedWindow(rootView: TurnCardView(
            turn: turn, cwd: child.cwd, subagentLinks: [link], subagentThreads: [child]
        ).environment(\.disclosureTestDriver, driver), size: NSSize(width: 760, height: 400))
        defer { window.orderOut(nil) }
        let toolKey = "subagent-tool:\(turn.id):\(child.id)"
        XCTAssertEqual(driver.isExpanded(toolKey), false, "The spawn tool must render outside the collapsed activity group")
        XCTAssertNil(driver.isExpanded("activity:\(turn.id)"), "The matched tool must not be duplicated in activity")

        let bitmap = try XCTUnwrap(hosting.bitmapImageRepForCachingDisplay(in: hosting.bounds))
        hosting.cacheDisplay(in: hosting.bounds, to: bitmap)
        var orangeXs: [Int] = []
        for x in stride(from: 0, to: bitmap.pixelsWide, by: 3) {
            for y in stride(from: 0, to: bitmap.pixelsHigh, by: 3) {
                guard let color = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.deviceRGB) else { continue }
                let (r, g, b) = (color.redComponent, color.greenComponent, color.blueComponent)
                if r > b + 0.08 && r > g + 0.025 && g > b + 0.03 { orangeXs.append(x) }
            }
        }
        XCTAssertGreaterThan(try XCTUnwrap(orangeXs.min()), bitmap.pixelsWide / 2, "The child approval badge must render to the right of the spawn tool")
        XCTAssertTrue(driver.toggle(toolKey))
        pumpRunLoop(seconds: 0.15)
        XCTAssertEqual(driver.isExpanded(toolKey), true, "Existing tool details must remain expandable")
    }

    func testSubagentConversationTracksListUpdatesWithoutChangingParentDetail() throws {
        let turn = TurnItem(
            id: "origin-turn", prompt: "Delegate the investigation", sentAt: "2026-12-04T00:00:00Z",
            events: [], status: "completed"
        )
        let parent = ThreadItem(
            id: "parent", title: "Parent thread", provider: .codex, cwd: "/repo",
            createdAt: turn.sentAt, updatedAt: turn.sentAt, status: .idle,
            turns: [turn], readOnly: true,
            subagentTo: [SubagentLink(threadId: "child", parentTurnId: turn.id)]
        )
        var child = ThreadItem(
            id: "child", title: "Child status", provider: .claude, cwd: "/repo",
            createdAt: turn.sentAt, updatedAt: turn.sentAt, status: .running,
            subagentFrom: parent.id
        )
        let store = makeTestStore(thread: parent)
        store.threads = [parent, child]
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store).environment(\.systemAppearanceOverride, .light))
        defer { window.orderOut(nil) }
        window.appearance = NSAppearance(named: .aqua)
        let conversation = try XCTUnwrap(conversationScrollView(in: hosting))

        // Dayfox's Base09 hand is muted red. Allow for antialiasing against the badge fill.
        func handPixels() throws -> Int {
            let bitmap = try XCTUnwrap(conversation.bitmapImageRepForCachingDisplay(in: conversation.bounds))
            conversation.cacheDisplay(in: conversation.bounds, to: bitmap)
            var count = 0
            for x in stride(from: 0, to: bitmap.pixelsWide, by: 2) {
                for y in stride(from: 0, to: bitmap.pixelsHigh, by: 2) {
                    guard let color = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.sRGB) else { continue }
                    if color.redComponent > max(color.greenComponent, color.blueComponent) + 0.12 { count += 1 }
                }
            }
            return count
        }
        let running = try handPixels()

        child.status = .waitingPermission
        store.threads = [parent, child]
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        let waiting = try handPixels()

        child.status = .stopped
        store.threads = [parent, child]
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        let stopped = try handPixels()
        XCTAssertGreaterThan(waiting, running + 3)
        XCTAssertGreaterThan(waiting, stopped + 3)
        XCTAssertEqual(store.selectedThread, parent, "List polling must update child state without replacing the parent's detail")
    }

    private func allAccessibilityStaticTexts(in root: NSView) -> [String] {
        var result: [String] = []
        var visited = Set<ObjectIdentifier>()
        func walk(_ node: AnyObject) {
            let id = ObjectIdentifier(node)
            guard visited.insert(id).inserted else { return }
            if let acc = node as? any NSAccessibilityProtocol {
                if let val = acc.accessibilityValue() as? String, !val.isEmpty {
                    result.append(val)
                }
                if let label = acc.accessibilityLabel(), !label.isEmpty {
                    result.append(label)
                }
                if let title = acc.accessibilityTitle(), !title.isEmpty {
                    result.append(title)
                }
                if let children = acc.accessibilityChildren() {
                    for child in children {
                        walk(child as AnyObject)
                    }
                }
            }
            if let view = node as? NSView {
                for subview in view.subviews {
                    walk(subview)
                }
            }
        }
        walk(root)
        return result
    }

    // MARK: - 2B: Plan checklist and running status banner

    func testPhase2B_PlanChecklistAndRunningBannerRenderInConversation() throws {
        let oldPlanRPC = #"{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"plan","entries":[{"content":"Previous plan item","status":"pending"}]}}}"#
        let planRPC = #"{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"plan","entries":[{"content":"Step 1 complete","status":"completed"},{"content":"Step 2 in progress","status":"in_progress"},{"content":"Step 3 pending","status":"pending"}]}}}"#
        let turn = TurnItem(
            id: "turn-plan",
            prompt: "Proceed",
            sentAt: "2026-12-03T10:00:00Z",
            events: [
                AgentEventItem(type: "thought", text: "**Implementing step 2**\n\nChecking the details."),
                AgentEventItem(type: "raw", line: oldPlanRPC),
                AgentEventItem(type: "raw", line: planRPC),
            ],
            status: "running"
        )
        var thread = ThreadItem(
            id: "th-plan",
            title: "Plan rendering",
            provider: .agy,
            cwd: "/repo",
            createdAt: "2026-12-03T10:00:00Z",
            updatedAt: "2026-12-03T10:00:00Z",
            status: .running,
            turns: [turn]
        )
        let store = makeTestStore(thread: thread)
        let driver = DisclosureTestDriver()
        let (window, hosting) = makeHostedWindow(
            rootView: ContentView(store: store).environment(\.disclosureTestDriver, driver)
        )
        defer { window.close() }

        // Show the latest plan checklist and the thought summary in the running status banner.
        let texts = allAccessibilityStaticTexts(in: hosting)
        XCTAssertFalse(texts.contains { $0.contains("Previous plan item") }, "A new plan snapshot should replace the previous one")
        XCTAssertTrue(texts.contains { $0.contains("Step 1 complete") })
        XCTAssertTrue(texts.contains { $0.contains("Step 2 in progress") })
        XCTAssertTrue(texts.contains { $0.contains("Step 3 pending") })
        XCTAssertTrue(texts.contains { $0.contains("Implementing step 2") }, "Thought summary in the banner: \(texts)")

        // When a tool starts, its status replaces the thought summary in the banner.
        thread.turns[0].events.append(AgentEventItem(
            type: "tool",
            name: "command_execution",
            input: .object(["command": .string("swift test --filter Plan")]),
            status: "running"
        ))
        thread.updatedAt = "2026-12-03T10:00:01Z"
        store.selectedThread = thread
        store.threads = [thread]
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()

        let textsWhileToolRunning = allAccessibilityStaticTexts(in: hosting)
        XCTAssertTrue(textsWhileToolRunning.contains { $0.contains("swift test --filter Plan") }, "Command in the banner: \(textsWhileToolRunning)")
        XCTAssertFalse(textsWhileToolRunning.contains { $0.contains("Implementing step 2") })

        func inlineDetailsAreVisible() -> Bool {
            allAccessibilityStaticTexts(in: hosting).contains { $0.contains("Checking the details.") }
        }

        func toggleActivity() {
            XCTAssertTrue(driver.toggle("running-activity"))
            pumpRunLoop(seconds: 0.15)
            window.layoutIfNeeded()
        }

        XCTAssertFalse(inlineDetailsAreVisible())
        toggleActivity()
        XCTAssertTrue(inlineDetailsAreVisible())
        toggleActivity()
        XCTAssertFalse(inlineDetailsAreVisible())
    }

    // MARK: - Deferred hover reevaluation avoids reentering AttributeGraph or layout

    private final class HitTestCountingView: NSView {
        var hitTestCount = 0

        override func hitTest(_ point: NSPoint) -> NSView? {
            hitTestCount += 1
            return super.hitTest(point)
        }
    }

    private func flushMainQueue(timeout: TimeInterval = 2.0) {
        let exp = expectation(description: "flush main queue")
        DispatchQueue.main.async {
            exp.fulfill()
        }
        wait(for: [exp], timeout: timeout)
    }

    func testHoverReevaluationDeferredOutOfApplyAttributedTextAndSetFrameSize() throws {
        _ = NSApplication.shared
        let window = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 480, height: 240),
            styleMask: [.titled],
            backing: .buffered,
            defer: false
        )
        window.isReleasedWhenClosed = false
        let container = HitTestCountingView(frame: NSRect(x: 0, y: 0, width: 480, height: 240))
        let hoverView = makeLinkTextView()
        hoverView.frame = NSRect(x: 0, y: 0, width: 480, height: 200)
        container.addSubview(hoverView)
        window.contentView = container
        window.layoutIfNeeded()
        flushMainQueue()
        hoverView.keyWindowOverrideForTesting = true
        defer { hoverView.cancelHover(); window.close() }

        let linkA = URL(string: "https://example.com/a")!
        let initial = markdownAttributedText("[LinkA](https://example.com/a) has an explanation.", cwd: "/tmp", fontSize: 13)
        hoverView.applyAttributedText(initial)
        let range = NSRange(try XCTUnwrap(hoverView.string.range(of: "LinkA")), in: hoverView.string)
        let rect = try XCTUnwrap(hoverView.linkRect(at: range.location))
        let linkWindowPoint = hoverView.convert(NSPoint(x: rect.midX, y: rect.midY), to: nil)
        hoverView.mouseLocationInWindowOverrideForTesting = linkWindowPoint

        // Drain the main queue until the initial deferred hover check completes.
        flushMainQueue()
        XCTAssertEqual(hoverView.hoveredURL, linkA)
        container.hitTestCount = 0

        // Coalesce consecutive applyAttributedText calls into one hit test on the next run loop turn.
        let appended1 = markdownAttributedText("[LinkA](https://example.com/a) has an explanation.\n\nFirst update.", cwd: "/tmp", fontSize: 13)
        let appended2 = markdownAttributedText("[LinkA](https://example.com/a) has an explanation.\n\nFirst update.\n\nSecond update.", cwd: "/tmp", fontSize: 13)
        hoverView.applyAttributedText(appended1)
        hoverView.applyAttributedText(appended2)
        XCTAssertEqual(container.hitTestCount, 0, "applyAttributedText should defer contentView.hitTest")

        flushMainQueue()
        XCTAssertEqual(container.hitTestCount, 1, "Consecutive updates should trigger one deferred hover check")
        XCTAssertEqual(hoverView.hoveredURL, linkA)

        // A width change also defers the hit test until the next run loop turn.
        container.hitTestCount = 0
        hoverView.setFrameSize(NSSize(width: 420, height: 200))
        XCTAssertEqual(container.hitTestCount, 0, "setFrameSize should defer contentView.hitTest")

        flushMainQueue()
        XCTAssertEqual(container.hitTestCount, 1)
        XCTAssertEqual(hoverView.hoveredURL, linkA)

        // Canceling hover before a deferred check runs should remove the pending check.
        container.hitTestCount = 0
        let appended3 = markdownAttributedText("[LinkA](https://example.com/a) has an explanation.\n\nThird update.", cwd: "/tmp", fontSize: 13)
        hoverView.applyAttributedText(appended3)
        hoverView.cancelHover()
        flushMainQueue()
        XCTAssertEqual(container.hitTestCount, 0, "cancelHover should clear the pending hover check")
        XCTAssertNil(hoverView.hoveredURL)
    }

    func testUpdatingMarkdownTextUnderHostedContentViewWithPointerOverLinkDoesNotReenterHitTest() throws {
        var thread = ThreadItem(
            id: "th-hover-reentry",
            title: "Hover reentrancy regression",
            provider: .codex,
            cwd: "/tmp",
            createdAt: "2026-12-06T14:00:00Z",
            updatedAt: "2026-12-06T14:00:00Z",
            status: .running,
            turns: [
                TurnItem(
                    id: "turn-1",
                    prompt: "Show the link",
                    sentAt: "2026-12-06T14:00:00Z",
                    events: [
                        AgentEventItem(type: "text", text: "[LinkA](https://example.com/a) is being checked."),
                    ],
                    status: "running"
                ),
            ]
        )
        let store = makeTestStore(thread: thread)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }

        let linkView = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: hosting).first { $0.string.contains("LinkA") })
        let range = NSRange(try XCTUnwrap(linkView.string.range(of: "LinkA")), in: linkView.string)
        let rect = try XCTUnwrap(linkView.linkRect(at: range.location))
        let linkWindowPoint = linkView.convert(NSPoint(x: rect.midX, y: rect.midY), to: nil)
        linkView.keyWindowOverrideForTesting = true
        linkView.mouseLocationInWindowOverrideForTesting = linkWindowPoint
        defer { linkView.cancelHover() }

        // Update the text inside NSHostingView while the window is key and the pointer is over the link.
        thread.turns[0].events = [
            AgentEventItem(type: "text", text: "[LinkA](https://example.com/a) is being checked.\n\nStreaming update."),
        ]
        thread.updatedAt = "2026-12-06T14:00:01Z"
        store.selectedThread = thread
        store.threads = [thread]

        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.15)
        flushMainQueue()

        let updatedLinkView = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: hosting).first { $0.string.contains("Streaming update") })
        XCTAssertEqual(updatedLinkView.hoveredURL, URL(string: "https://example.com/a"))
    }
}
