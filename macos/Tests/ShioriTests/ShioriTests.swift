import AppKit
import Darwin
@testable import ShioriApp
import ShioriCore
import SwiftUI
import XCTest

final class ShioriTests: XCTestCase {
    func testAutoArchiveSettingsRequireExplicitValidSave() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: root) }
        let url = root.appendingPathComponent("local/auto-archive.json")
        XCTAssertEqual(try AutoArchiveSettings.load(from: url), AutoArchiveSettings(keep: 5, hours: 24))
        XCTAssertFalse(FileManager.default.fileExists(atPath: root.path))
        let settings = AutoArchiveSettings(keep: 2, hours: 48)
        try settings.save(to: url)
        XCTAssertThrowsError(try AutoArchiveSettings(keep: 0, hours: 1).save(to: url))
        XCTAssertEqual(try AutoArchiveSettings.load(from: url), settings)
        for invalid in [#"{"keep":1,"hours":0}"#, #"{"keep":1,"hours":1,"extra":2}"#] {
            try Data(invalid.utf8).write(to: url)
            XCTAssertThrowsError(try AutoArchiveSettings.load(from: url))
        }
    }

    func testArchiveSaveWaitsForCoreConfigLock() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: root) }
        let url = root.appendingPathComponent("local/auto-archive.json")
        try AutoArchiveSettings().save(to: url)
        let fd = Darwin.open(root.appendingPathComponent("local/locks/config.lock").path, O_RDWR | O_CLOEXEC)
        XCTAssertGreaterThanOrEqual(fd, 0)
        defer { Darwin.close(fd) }
        XCTAssertEqual(flock(fd, LOCK_EX), 0)
        let saved = DispatchSemaphore(value: 0)
        let draft = AutoArchiveSettings(keep: 3, hours: 12)
        DispatchQueue.global().async {
            defer { saved.signal() }
            do { try draft.save(to: url) } catch { XCTFail("Save failed: \(error)") }
        }
        XCTAssertEqual(saved.wait(timeout: .now() + 0.1), .timedOut)
        XCTAssertEqual(flock(fd, LOCK_UN), 0)
        XCTAssertEqual(saved.wait(timeout: .now() + 3), .success)
        XCTAssertEqual(try AutoArchiveSettings.load(from: url), draft)
    }

    func testSettingsSaveFeedbackIsLocalAndClearsAfterEditing() {
        var visibility = SettingsSaveState.idle
        var credential = SettingsSaveState.idle
        XCTAssertNil(visibility.label(changed: false))
        XCTAssertEqual(visibility.label(changed: true), .unsaved)
        visibility = .saved
        XCTAssertEqual(credential.label(changed: true), .unsaved)
        credential = .saving
        XCTAssertEqual(credential.label(changed: true), .saving)
        credential = .failed
        XCTAssertEqual(credential.label(changed: true), .settingsSaveFailed)
        XCTAssertEqual(visibility.label(changed: false), .saved)
        credential.draftChanged(false)
        XCTAssertNil(credential.label(changed: false))
        visibility.draftChanged(true)
        XCTAssertEqual(visibility.label(changed: true), .unsaved)
        XCTAssertNil(visibility.label(changed: false))
    }

    @MainActor
    func testFocusRingTracksKeyWindowWithoutMovingSelection() throws {
        let palette = try XCTUnwrap(EditorPalette(Array(repeating: "ffffff", count: 16).joined(separator: " ")))
        XCTAssertEqual(KeyboardFocusRing.stroke(palette, against: .white), .black)
        for target in [-1, 0, 1, 2, 3] {
            for active in [true, false] {
                let content = VStack(spacing: 0) {
                    ForEach(0..<4) { index in
                        Color.white.frame(width: 120, height: 40)
                            .overlay {
                                if index == 1 {
                                    Color.gray.frame(width: 100, height: 18)
                                }
                            }
                            .overlay { KeyboardFocusRing(focused: index == target, surface: .white) }
                    }
                }
                .environment(\.editorPalette, palette)
                .environment(\.controlActiveState, active ? .key : .inactive)
                let image = NSBitmapImageRep(cgImage: try XCTUnwrap(ImageRenderer(content: content).cgImage))
                XCTAssertEqual(image.pixelsHigh, 160)
                XCTAssertEqual(image.pixelsWide, 120)
                for index in 0..<4 {
                    let y = index * 40 + 20
                    for x in 0...2 {
                        let pixel = try XCTUnwrap(image.colorAt(x: x, y: y)?.usingColorSpace(.sRGB))
                        XCTAssertEqual(pixel.redComponent, active && index == target && x < 2 ? 0 : 1, accuracy: 0.01)
                    }
                }
                let selected = (0..<160).filter { y in
                    let value = image.colorAt(x: 60, y: y)?.usingColorSpace(.sRGB)?.redComponent ?? 1
                    return (0.1...0.9).contains(value)
                }
                XCTAssertEqual(selected, Array(51..<69))
            }
        }
    }

    @MainActor
    func testEmptyPromptReportsResponderChanges() {
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 300, height: 120),
                              styleMask: [.titled], backing: .buffered, defer: false)
        let editor = PasteTextView(frame: window.contentView!.bounds)
        window.contentView?.addSubview(editor)
        var changes: [Bool] = []
        editor.onFocusChange = { changes.append($0) }
        XCTAssertTrue(window.makeFirstResponder(editor))
        XCTAssertTrue(window.makeFirstResponder(nil))
        XCTAssertEqual(changes, [true, false])
    }

    @MainActor
    func testSidebarStatusAndUnreadKeepTitleInPlace() throws {
        let suite = "SidebarRow.\(UUID())"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        var item = ThreadItem(id: "s", title: "Example session", provider: .codex, cwd: "/tmp",
                              createdAt: "", updatedAt: "", status: .idle, lastTurnStatus: "completed")
        for size in [13, 20] {
            defaults.set(Double(size), forKey: "fontSize")
            var reference: Int?
            for status in [ThreadStatus.idle, .running, .waitingPermission, .needsPermission, .draft, .stopped, .error] {
                item.status = status
                for unread in [true, false] {
                    let row = SidebarSessionLabel(
                        thread: item, selected: false, unread: unread, isChild: true, childCount: 0,
                        hidden: [], isUnread: { _ in false }, time: "4m", language: .english
                    )
                    .frame(width: 138)
                    .environment(\.colorScheme, .light)
                    .defaultAppStorage(defaults)
                    let bitmap = NSBitmapImageRep(cgImage: try XCTUnwrap(ImageRenderer(content: row).cgImage))
                    XCTAssertEqual(bitmap.pixelsHigh, size == 13 ? 18 : 28)
                    // Skip the unread and symbol slots and locate the first ink of the title.
                    let start = try XCTUnwrap(((size == 13 ? 34 : 44)..<60).first { x in
                        (0..<bitmap.pixelsHigh).contains { (bitmap.colorAt(x: x, y: $0)?.alphaComponent ?? 0) > 0.5 }
                    })
                    if let reference { XCTAssertEqual(start, reference, accuracy: 1) }
                    reference = start
                }
            }
        }
    }

    @MainActor
    func testProviderAndQuotaSelectionsPersistIndependently() throws {
        let suite = "ProviderPreferences.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = AppStore(defaults: defaults)
        store.hiddenQuotaTools = ["codex"]
        store.hiddenProviders = ["agy"]
        let reopened = AppStore(defaults: defaults)
        XCTAssertTrue(reopened.sessionProviders.contains(.codex))
        XCTAssertFalse(reopened.sessionProviders.contains(.agy))
        XCTAssertEqual(reopened.hiddenQuotaTools, ["codex"])
        let settings = resolveNewSessionSettings(last: nil, catalog: reopened.modelCatalog,
                                                 recentModels: { _ in [] }, providers: reopened.sessionProviders)
        XCTAssertEqual(settings.provider, .codex)
    }

    func testToolFilePreviewHelpers() throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }
        let image = dir.appendingPathComponent("image.PNG")
        let text = dir.appendingPathComponent("note.txt")
        try Data([0]).write(to: image)
        try Data("test".utf8).write(to: text)
        let input: JSONValue = .object([
            "image_path": .string("image.PNG"),
            "changes": .array([.object(["path": .string("note.txt")]), .object([:])]),
            "input": .string("{\"file_path\":\"image.PNG\"}")
        ])
        let urls = toolFileURLs(input: input, cwd: dir.path)
        XCTAssertEqual(Set(urls), Set([image, text]))
        XCTAssertTrue(isPreviewImage(image))
        XCTAssertFalse(isPreviewImage(text))
        XCTAssertNil(filePreviewError(image))
        XCTAssertEqual(filePreviewError(dir.appendingPathComponent("missing.png")), UIString.contentFileNotFound.text(UILanguage.stored()))
        XCTAssertTrue(toolFileURLs(input: .object([:]), cwd: dir.path).isEmpty)
        XCTAssertTrue(toolFileURLs(input: .object(["path": .string("relative")]), cwd: "").isEmpty)
    }

    func testParseShioriThreadURLAndPathMarker() {
        XCTAssertEqual(parseShioriThreadURL(URL(string: "shiori://session/AB1")!), "AB1")
        XCTAssertNil(parseShioriThreadURL(URL(string: "shiori://session/ab1?x=1")!))
        let ids = ["ab12-1234", "ab13-5678", "cd34-5678"]
        XCTAssertEqual(resolveSessionLink("AB12", ids: ids), .found("ab12-1234"))
        XCTAssertEqual(resolveSessionLink("ab", ids: ids), .ambiguous)
        XCTAssertEqual(resolveSessionLink("ee", ids: ids), .missing)
        XCTAssertEqual(resolveSessionLink("ab12-1234", ids: ids), .found("ab12-1234"))
        XCTAssertEqual(
            parseShioriThreadURL(URL(string: "shiori://thread/11111111-1111-4111-8111-111111111111")!),
            "11111111-1111-4111-8111-111111111111"
        )
        for invalid in [
            "http://127.0.0.1:43170/#/thread/11111111-1111-4111-8111-111111111111",
            "shiori://other/11111111-1111-4111-8111-111111111111",
            "shiori://thread/",
            "shiori://thread/a/b",
            "shiori://thread/bad%20id",
        ] {
            if let url = URL(string: invalid) {
                XCTAssertNil(parseShioriThreadURL(url), invalid)
            }
        }

        XCTAssertEqual(
            extractPathMarker("banner\n__SHIORI_PATH__/a:/b__END__\ntrailer"),
            "/a:/b"
        )
        XCTAssertNil(extractPathMarker("no marker here"))
    }

    func testVerifyLocalPeerCredentialOnSocketpair() throws {
        var fds: [Int32] = [-1, -1]
        XCTAssertEqual(Darwin.socketpair(AF_UNIX, SOCK_STREAM, 0, &fds), 0)
        defer {
            Darwin.close(fds[0])
            Darwin.close(fds[1])
        }
        try verifyLocalPeerCredential(fd: fds[0])
        try verifyLocalPeerCredential(fd: fds[1])
    }

    @MainActor
    func testPromptPasteKeepsLongTextAndImagesOutOfTheEditor() throws {
        var received: [PromptAttachment] = []
        let editor = PromptEditor(text: .constant("Prompt"), focusTrigger: 0, isEditable: true, onAttachments: {
            received.append(contentsOf: $0)
        }, onError: {
            XCTFail($0)
        })
        let coordinator = editor.makeCoordinator()
        let shortPaste = NSPasteboardItem()
        shortPaste.setString("Short input", forType: .string)
        XCTAssertFalse(coordinator.paste(shortPaste))
        XCTAssertTrue(received.isEmpty)

        let text = String(repeating: "Paste a long log excerpt\n", count: 90)
        let longPaste = NSPasteboardItem()
        longPaste.setString(text, forType: .string)
        XCTAssertTrue(coordinator.paste(longPaste))
        XCTAssertEqual(received, [PromptAttachment(text: text)])
        let liveEditor = PromptEditor(text: .constant(""), focusTrigger: 0, isEditable: true,
                                      onAttachments: nil, onError: { XCTFail($0) })
        XCTAssertFalse(liveEditor.makeCoordinator().paste(longPaste))

        let png = try XCTUnwrap(testBitmap().representation(using: .png, properties: [:]))
        let imagePaste = NSPasteboardItem()
        imagePaste.setData(png, forType: .png)
        XCTAssertTrue(coordinator.paste(imagePaste))
        let data = try XCTUnwrap(received.last?.image)
        XCTAssertEqual(Array(data.prefix(2)), [0xff, 0xd8])
        XCTAssertEqual(received.count, 2)
    }

    @MainActor
    func testPromptEditorPreservesMarkedTextOnRedundantSync() {
        var boundText = ""
        let promptEditor = PromptEditor(
            text: Binding(get: { boundText }, set: { boundText = $0 }),
            focusTrigger: 0,
            isEditable: true,
            onAttachments: { _ in },
            onError: { XCTFail($0) }
        )
        let coordinator = promptEditor.makeCoordinator()
        let textView = PasteTextView()
        textView.delegate = coordinator
        textView.string = ""

        textView.placeholder = "Enter a message"
        XCTAssertTrue(textView.showsPlaceholder)

        // Simulate IME (e.g. SKK) inserting marked text without triggering textDidChange yet.
        textView.setMarkedText(
            "▽\u{305D}\u{3046}\u{3057}\u{3093}",
            selectedRange: NSRange(location: 5, length: 0),
            replacementRange: NSRange(location: 0, length: 0)
        )
        XCTAssertTrue(textView.hasMarkedText())
        XCTAssertFalse(textView.showsPlaceholder)
        XCTAssertEqual(textView.string, "▽\u{305D}\u{3046}\u{3057}\u{3093}")

        // Redundant SwiftUI update with unchanged binding must not wipe marked text.
        coordinator.syncText(boundText, to: textView)
        textView.refreshMarkdownStyle()
        XCTAssertTrue(textView.hasMarkedText())
        XCTAssertFalse(textView.showsPlaceholder)
        XCTAssertEqual(textView.string, "▽\u{305D}\u{3046}\u{3057}\u{3093}")

        // External text update (e.g. draft cleared after send) should still apply.
        textView.unmarkText()
        textView.string = "\u{9001}\u{4FE1}"
        coordinator.textDidChange(Notification(name: NSText.didChangeNotification, object: textView))
        XCTAssertEqual(boundText, "\u{9001}\u{4FE1}")

        boundText = ""
        coordinator.syncText(boundText, to: textView)
        XCTAssertEqual(textView.string, "")
        XCTAssertTrue(textView.showsPlaceholder)

        // Cancelling a composition that replaced a selection must clear the draft too.
        boundText = "hello"
        coordinator.syncText(boundText, to: textView)
        textView.setMarkedText("▽", selectedRange: NSRange(location: 1, length: 0),
                               replacementRange: NSRange(location: 0, length: 5))
        textView.setMarkedText("", selectedRange: NSRange(location: 0, length: 0),
                               replacementRange: textView.markedRange())
        XCTAssertTrue(textView.showsPlaceholder)
        XCTAssertEqual(boundText, "")

        // Unmarking during external replacement must not write the old composition back.
        textView.setMarkedText("▽", selectedRange: NSRange(location: 1, length: 0),
                               replacementRange: NSRange(location: 0, length: 0))
        boundText = "/"
        coordinator.syncText(boundText, to: textView)
        XCTAssertEqual(textView.string, "/")
        XCTAssertEqual(boundText, "/")
        XCTAssertEqual(coordinator.lastKnownText, "/")
        XCTAssertEqual(textView.accessibilityPlaceholderValue(), "Enter a message")
    }

    @MainActor
    func testPromptMarkdownStylesOriginalTextDuringEditingAndUndo() throws {
        _ = NSApplication.shared
        let source = "# Heading\n\n- **Bold🌱** and `**Code**`, [Reference](https://example.com)\n"
        var draft = ""
        let promptEditor = PromptEditor(
            text: Binding(get: { draft }, set: { draft = $0 }),
            focusTrigger: 0, isEditable: true, onAttachments: { _ in }, onError: { XCTFail($0) }
        )
        let coordinator = promptEditor.makeCoordinator()
        let editor = PasteTextView(frame: NSRect(x: 0, y: 0, width: 420, height: 120))
        editor.isRichText = false
        editor.allowsUndo = true
        editor.delegate = coordinator
        let window = NSWindow(contentRect: editor.frame, styleMask: [.titled], backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        window.contentView = editor
        defer { window.close() }

        let undo = try XCTUnwrap(editor.undoManager)
        undo.groupsByEvent = false
        undo.beginUndoGrouping()
        editor.insertText(source, replacementRange: NSRange(location: 0, length: 0))
        editor.breakUndoCoalescing()
        undo.endUndoGrouping()
        let raw = source as NSString
        XCTAssertEqual(draft, source)
        XCTAssertEqual(editor.selectedRange(), NSRange(location: raw.length, length: 0))
        let storage = try XCTUnwrap(editor.textStorage)
        func font(at text: String) throws -> NSFont {
            try XCTUnwrap(storage.attribute(.font, at: raw.range(of: text).location, effectiveRange: nil) as? NSFont)
        }
        editor.markdownFontFamily = "Georgia"
        editor.refreshMarkdownStyle()
        XCTAssertEqual(try font(at: "Heading").familyName, "Georgia")
        XCTAssertGreaterThan(try font(at: "Heading").pointSize, editor.markdownFontSize)
        XCTAssertTrue(NSFontManager.shared.traits(of: try font(at: "Bold🌱")).contains(.boldFontMask))
        XCTAssertTrue(try font(at: "Code").isFixedPitch)
        XCTAssertNotNil(storage.attribute(.underlineStyle, at: raw.range(of: "Reference").location, effectiveRange: nil))

        editor.setSelectedRange(NSRange(location: 0, length: raw.length))
        let pasteboard = NSPasteboard.withUniqueName()
        defer { pasteboard.releaseGlobally() }
        let writableTypes = editor.writablePasteboardTypes
        if pasteboard.declareTypes(writableTypes, owner: nil) > 0 {
            XCTAssertTrue(editor.writeSelection(to: pasteboard, types: writableTypes))
            XCTAssertEqual(pasteboard.string(forType: .string), source)
        } else {
            let selected = editor.attributedSubstring(forProposedRange: editor.selectedRange(), actualRange: nil)
            XCTAssertEqual(selected?.string, source)
        }
        XCTAssertTrue(undo.canUndo)
        undo.undo()
        XCTAssertEqual(editor.string, "")
        XCTAssertEqual(draft, "")
        undo.redo()
        XCTAssertEqual(draft, source)
        XCTAssertTrue(try font(at: "Code").isFixedPitch)
    }

    @MainActor
    func testUserPromptBubbleRendersAtTheRightEdge() throws {
        let turn = try JSONDecoder().decode(TurnItem.self, from: Data("""
        {"id":"test","prompt":"Short prompt","sentAt":"2026-11-27T06:00:00Z","status":"completed","events":[]}
        """.utf8))
        let width = 560
        let renderer = ImageRenderer(content: TurnCardView(turn: turn)
            .frame(width: CGFloat(width))
            .accentColor(.blue)
            .background(.white)
            .environment(\.colorScheme, .light))
        let bitmap = NSBitmapImageRep(cgImage: try XCTUnwrap(renderer.cgImage))
        let tintedColumns = (0 ..< width).filter { x in
            (0 ..< bitmap.pixelsHigh).contains { y in
                guard let color = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.deviceRGB) else { return false }
                return color.redComponent > 0.7 && color.blueComponent - color.redComponent > 0.05
            }
        }
        XCTAssertGreaterThan(try XCTUnwrap(tintedColumns.first), width / 2)
        XCTAssertGreaterThan(try XCTUnwrap(tintedColumns.last), width - 12)
    }

    @MainActor
    func testPromptTabPrioritizesCompositionAndCompletion() throws {
        _ = NSApplication.shared
        let editor = PasteTextView()
        let tab = try XCTUnwrap(NSEvent.keyEvent(
            with: .keyDown, location: .zero, modifierFlags: [], timestamp: 0, windowNumber: 0,
            context: nil, characters: "\t", charactersIgnoringModifiers: "\t", isARepeat: false, keyCode: 48
        ))
        var actions: [String] = []
        editor.onTab = { _ in actions.append("move") }
        editor.onCompletionKey = { key in
            guard case .confirm = key else { return false }
            actions.append("confirm")
            return true
        }
        editor.keyDown(with: tab)
        XCTAssertEqual(actions, ["confirm"])
        editor.setMarkedText("かな", selectedRange: NSRange(location: 2, length: 0),
                             replacementRange: NSRange(location: 0, length: 0))
        XCTAssertTrue(editor.hasMarkedText())
        editor.keyDown(with: tab)
        XCTAssertEqual(actions, ["confirm"])
    }

    @MainActor
    func testPromptSuggestionTabEditsWithoutSendingAndEscapeDismisses() throws {
        _ = NSApplication.shared
        let editor = PasteTextView()
        editor.placeholder = "⇥ Tab  ·  Review changes"
        var dismissals = 0
        var moves = 0
        editor.onDismissSuggestion = { dismissals += 1 }
        editor.onTab = { _ in moves += 1 }
        editor.onSubmit = { XCTFail("Adoption must not submit") }
        func press(_ code: UInt16) throws {
            editor.keyDown(with: try XCTUnwrap(NSEvent.keyEvent(
                with: .keyDown, location: .zero, modifierFlags: [], timestamp: 0, windowNumber: 0,
                context: nil, characters: "", charactersIgnoringModifiers: "", isARepeat: false, keyCode: code
            )))
        }
        editor.suggestion = "Review changes"
        try press(53)
        XCTAssertEqual(editor.string, "")
        XCTAssertEqual(dismissals, 1)
        editor.suggestion = "Review changes"
        try press(48)
        XCTAssertEqual(editor.string, "Review changes")
        XCTAssertEqual(moves, 0)
        try press(48)
        XCTAssertEqual(moves, 1)
    }

    @MainActor
    func testTabDismissesRewindBeforeMovingFocus() throws {
        _ = NSApplication.shared
        for backwards in [false, true] {
            let editor = PasteTextView()
            var selecting = true
            var actions: [String] = []
            editor.onRewindKey = { key in
                guard selecting else { return false }
                if key == .confirm {
                    actions.append("rewind")
                    return true
                }
                selecting = false
                return false
            }
            editor.onTab = { reverse in
                XCTAssertFalse(selecting)
                XCTAssertEqual(reverse, backwards)
                actions.append("move")
            }
            editor.onSubmit = { actions.append("submit") }
            for key: UInt16 in [48, 36] {
                let event = try XCTUnwrap(NSEvent.keyEvent(
                    with: .keyDown, location: .zero, modifierFlags: key == 48 && backwards ? .shift : [],
                    timestamp: 0, windowNumber: 0, context: nil, characters: "", charactersIgnoringModifiers: "",
                    isARepeat: false, keyCode: key
                ))
                editor.keyDown(with: event)
            }
            XCTAssertEqual(actions, ["move", "submit"])
        }
    }

    @MainActor
    func testPromptEditorReturnSendsAndShiftReturnInsertsNewline() throws {
        _ = NSApplication.shared
        let editor = PasteTextView()
        var sends = 0
        editor.onSubmit = { sends += 1 }
        editor.string = "Go"
        editor.setSelectedRange(NSRange(location: 2, length: 0))

        func returnKey(_ modifiers: NSEvent.ModifierFlags = [], isRepeat: Bool = false) throws -> NSEvent {
            try XCTUnwrap(NSEvent.keyEvent(
                with: .keyDown, location: .zero, modifierFlags: modifiers, timestamp: 0, windowNumber: 0,
                context: nil, characters: "\r", charactersIgnoringModifiers: "\r", isARepeat: isRepeat, keyCode: 36
            ))
        }

        editor.keyDown(with: try returnKey())
        editor.keyDown(with: try returnKey(isRepeat: true))
        XCTAssertEqual(sends, 1)
        XCTAssertEqual(editor.string, "Go")

        editor.keyDown(with: try returnKey(.shift))
        XCTAssertEqual(sends, 1)
        XCTAssertEqual(editor.string, "Go\n")

        editor.setMarkedText(
            "\u{305D}\u{3046}\u{3057}\u{3093}",
            selectedRange: NSRange(location: 4, length: 0),
            replacementRange: NSRange(location: 3, length: 0)
        )
        XCTAssertTrue(editor.hasMarkedText())
        editor.keyDown(with: try returnKey())
        XCTAssertEqual(sends, 1)
    }

    @MainActor
    func testPromptEditorRoutesArrowsToHistoryAfterCompletion() throws {
        _ = NSApplication.shared
        let editor = PasteTextView(frame: NSRect(x: 0, y: 0, width: 320, height: 180))
        editor.string = "Draft"
        editor.setSelectedRange(NSRange(location: 0, length: 0))
        var historyKeys: [String] = []
        editor.onHistoryKey = { older, cursor in
            historyKeys.append("\(older ? "up" : "down"):\(cursor)")
            return true
        }

        func arrow(_ older: Bool) throws -> NSEvent {
            let character = older ? "\u{f700}" : "\u{f701}"
            return try XCTUnwrap(NSEvent.keyEvent(
                with: .keyDown, location: .zero, modifierFlags: [.function], timestamp: 0, windowNumber: 0,
                context: nil, characters: character, charactersIgnoringModifiers: character,
                isARepeat: false, keyCode: older ? 126 : 125
            ))
        }

        editor.onCompletionKey = { _ in true }
        editor.keyDown(with: try arrow(true))
        XCTAssertTrue(historyKeys.isEmpty)

        editor.onCompletionKey = { _ in false }
        editor.keyDown(with: try arrow(true))
        editor.setSelectedRange(NSRange(location: 2, length: 0))
        editor.keyDown(with: try arrow(false))
        XCTAssertEqual(historyKeys, ["up:0", "down:2"])

        historyKeys.removeAll()
        editor.string = "A1\nB\n"
        editor.setSelectedRange(NSRange(location: 1, length: 0))
        editor.keyDown(with: try arrow(false))
        editor.setSelectedRange(NSRange(location: 4, length: 0))
        editor.keyDown(with: try arrow(true))
        editor.setSelectedRange(NSRange(location: 5, length: 0))
        editor.keyDown(with: try arrow(true))
        XCTAssertTrue(historyKeys.isEmpty)
        editor.setSelectedRange(NSRange(location: 5, length: 0))
        editor.keyDown(with: try arrow(false))
        XCTAssertEqual(historyKeys, ["down:5"])

        historyKeys.removeAll()
        editor.textContainer?.containerSize = NSSize(width: 45, height: 180)
        editor.string = "multiple wrapped words"
        editor.setSelectedRange(NSRange(location: 1, length: 0))
        editor.keyDown(with: try arrow(false))
        XCTAssertTrue(historyKeys.isEmpty)
    }

    @MainActor
    func testRewindKeysRespectCompletionAndConsumeReturn() throws {
        _ = NSApplication.shared
        let editor = PasteTextView()
        editor.isEditable = true
        editor.string = "Unsent"
        editor.onSubmit = { XCTFail("Rewind must not submit") }
        var keys: [RewindKey] = []
        editor.onRewindKey = { key in
            if key == .cancel { return false }
            keys.append(key)
            return true
        }
        func press(_ key: UInt16, at time: TimeInterval) throws {
            let event = try XCTUnwrap(NSEvent.keyEvent(
                with: .keyDown, location: .zero, modifierFlags: [], timestamp: time, windowNumber: 0,
                context: nil, characters: "", charactersIgnoringModifiers: "", isARepeat: false, keyCode: key
            ))
            editor.keyDown(with: event)
        }
        editor.onCompletionKey = { $0 == .cancel }
        try press(53, at: 1)
        editor.onCompletionKey = nil
        try press(53, at: 1.01)
        try press(126, at: 5)
        try press(125, at: 6)
        try press(36, at: 7)
        XCTAssertEqual(keys, [.messages, .moveUp, .moveDown, .confirm])
        XCTAssertEqual(editor.string, "Unsent")
    }

    @MainActor
    func testEscapeInPromptEditorDoesNotSubmit() throws {
        _ = NSApplication.shared
        let editor = PasteTextView()
        var sends = 0
        editor.onSubmit = { sends += 1 }
        editor.isEditable = true
        editor.string = "Go"
        let escape = try XCTUnwrap(NSEvent.keyEvent(
            with: .keyDown, location: .zero, modifierFlags: [], timestamp: 0, windowNumber: 0,
            context: nil, characters: "\u{1b}", charactersIgnoringModifiers: "\u{1b}", isARepeat: false, keyCode: 53
        ))
        editor.keyDown(with: escape)
        XCTAssertEqual(sends, 0, "Escape must not send the draft")
        XCTAssertEqual(editor.string, "Go", "Escape must not wipe the draft")
    }

    func testOrganizeTurnEventsHandlesNewAndLegacyRawFormats() {
        let events: [AgentEventItem] = [
            AgentEventItem(type: "status", status: "running"),
            AgentEventItem(type: "raw", line: "agy ACP initialized"),
            AgentEventItem(type: "raw", line: #"{"sessionUpdate":"available_commands_update","availableCommands":[]}"#),
            AgentEventItem(type: "raw", line: #"{"sessionUpdate":"session_info_update","title":"Automatic title"}"#),
            AgentEventItem(type: "raw", line: #"{"sessionUpdate":"usage_update","used":100,"size":1000}"#),
            AgentEventItem(type: "raw", line: #"{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"Thought 1. "}}"#),
            AgentEventItem(type: "thought", text: "Thought 2."),
            AgentEventItem(type: "text", text: "Answer body"),
            AgentEventItem(type: "tool", name: "command_execution", status: "completed"),
            AgentEventItem(type: "tool", name: "web_search", status: "failed"),
            AgentEventItem(type: "permission", title: "Permission Request"),
            AgentEventItem(type: "error", message: "Execution failed"),
            AgentEventItem(type: "usage", used: 250, size: 1000),
            AgentEventItem(type: "raw", line: #"{"sessionUpdate":"unknown_future_event"}"#),
            AgentEventItem(type: "status", status: "idle"),
        ]

        let organized = organizeTurnEvents(events)
        XCTAssertEqual(organized.thought, "Thought 1. Thought 2.")
        XCTAssertEqual(organized.usage, UsageSummary(used: 250, size: 1000))
        XCTAssertEqual(organized.usage?.displayText, String(format: UIString.sharedUsageFull.text(UILanguage.stored()), "250", "1,000", Int64(25)))
        XCTAssertEqual(organized.otherRaw, [
            "agy ACP initialized",
            #"{"sessionUpdate":"unknown_future_event"}"#,
        ])
        XCTAssertEqual(organized.messages.compactMap(\.text), ["Answer body"])
        XCTAssertEqual(organized.activity.map(\.type), ["tool", "tool", "permission", "error"])
        XCTAssertFalse(organized.activity.contains { $0.type == "status" })
        XCTAssertEqual(activitySummaryLabel(organized), [String(format: UIString.sharedCommandSearches.text(UILanguage.stored()), Int64(2)), UIString.sharedOneError.text(UILanguage.stored())].joined(separator: " · "))

        let quiet = organizeTurnEvents([
            AgentEventItem(type: "status", status: "idle"),
            AgentEventItem(type: "text", text: "Answer"),
        ])
        XCTAssertNil(activitySummaryLabel(quiet))
        XCTAssertFalse(quiet.activity.contains { $0.type == "status" })
    }

    func testOrganizeTurnEventsShowsAgyQuotaNoticeAsUsageLimit() {
        let answer = "This is a partial answer."
        let notice = "Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 72h15m30s."
        let warning = "\n⚠ \(notice)\n"
        for textChunks in [[answer, warning], [answer + warning], [warning]] {
            let events = textChunks.map { AgentEventItem(type: "text", text: $0) }
                + [AgentEventItem(type: "status", status: "idle")]
            let agy = organizeTurnEvents(events, provider: .agy)
            let expectedAnswer = textChunks == [warning] ? "" : answer
            XCTAssertEqual(agy.messages.compactMap(\.text).joined(), expectedAnswer)
            XCTAssertEqual(agy.segments.flatMap(\.messages).compactMap(\.text).joined(), expectedAnswer)
            XCTAssertEqual(agy.activity, [AgentEventItem(type: "error", message: notice, kind: .usageLimit, resetAt: "72h15m30s")])

            let codex = organizeTurnEvents(events, provider: .codex)
            XCTAssertEqual(codex.messages.compactMap(\.text), textChunks)
            XCTAssertTrue(codex.activity.isEmpty)
        }
    }

    func testTurnRenderIdentityChangesWhenReplyArrives() {
        let running = TurnItem(
            id: "t1",
            prompt: "ping",
            attachments: nil,
            sentAt: "2026-11-27T12:18:06.646Z",
            events: [AgentEventItem(type: "status", status: "running")],
            status: "running"
        )
        let finished = TurnItem(
            id: "t1",
            prompt: "ping",
            attachments: nil,
            sentAt: "2026-11-27T12:18:06.646Z",
            events: [
                AgentEventItem(type: "text", text: "pong"),
                AgentEventItem(type: "status", status: "idle"),
            ],
            status: "completed"
        )
        XCTAssertNotEqual(
            turnRenderIdentity(running),
            turnRenderIdentity(finished),
            "When a turn receives a reply, its render ID must change so an open card updates"
        )
        XCTAssertEqual(turnRenderIdentity(finished), turnRenderIdentity(finished))
        XCTAssertEqual(organizeTurnEvents(finished.events).messages.compactMap(\.text), ["pong"])
        XCTAssertFalse(organizeTurnEvents(finished.events).activity.contains { $0.type == "status" })
    }

    func testDaemonAutostartAndConnectionReuse() async throws {
        let dir = URL(fileURLWithPath: "/tmp").appendingPathComponent("shiori-daemon-\(UUID().uuidString.prefix(8))")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }
        let root = dir.appendingPathComponent("state")
        let repo = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
        let binary = dir.appendingPathComponent("shiori")
        try buildGoBinary(repoRoot: repo, output: binary)
        let launcher = dir.appendingPathComponent("launcher")
        let attempts = dir.appendingPathComponent("attempts")
        let ready = dir.appendingPathComponent("allow-start")
        let pidFile = dir.appendingPathComponent("daemon.pid")
        // Exercise daemon startup without invoking the user's LaunchAgent.
        let script = """
        #!/bin/sh
        if [ "$1" = daemon ] && [ "$2" = start ]; then
            echo start >> "\(attempts.path)"
            if [ ! -f "\(ready.path)" ]; then
                echo 'LaunchAgent unavailable for test' >&2
                exit 1
            fi
            # Reproduce a launch accepted before the daemon is ready to accept connections.
            (sleep 4; exec "\(binary.path)" daemon) </dev/null >/dev/null 2>&1 &
            echo "$!" > "\(pidFile.path)"
            exit 0
        fi
        exec "\(binary.path)" "$@"
        """
        try Data(script.utf8).write(to: launcher)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: launcher.path)
        defer {
            if let pidText = try? String(contentsOf: pidFile, encoding: .utf8),
               let pid = Int32(pidText.trimmingCharacters(in: .whitespacesAndNewlines)), pid > 0 {
                kill(pid, SIGTERM)
            }
        }
        setenv("SHIORI_STATE_DIR", root.path, 1)
        setenv("SHIORI_BIN", launcher.path, 1)
        defer { unsetenv("SHIORI_STATE_DIR"); unsetenv("SHIORI_BIN") }
        _ = try runCommand(executable: binary, arguments: ["status"])
        try Data("{\"daemon\":{\"enabled\":true}}".utf8).write(to: root.appendingPathComponent("local/config.json"))
        XCTAssertThrowsError(try ServerProcess().start(), "enabled daemon must not fall back to a child core") { error in
            XCTAssertTrue(error.localizedDescription.contains("LaunchAgent unavailable for test"))
        }
        XCTAssertEqual(try String(contentsOf: attempts, encoding: .utf8), "start\n")

        try Data().write(to: ready)
        let server = ServerProcess()
        let info = try server.start()
        XCTAssertEqual(info.daemonStateRoot, root.path)
        let client = APIClient(socketFD: info.socketFD)
        let status = try await client.fetchStatus()
        XCTAssertEqual(status.stateRoot, root.path)
        XCTAssertNotNil(status.daemonInstanceId)
        // A pull-only desktop has no HTTPS listener or stored registrations.
        let sharing = try await client.deviceSharing()
        XCTAssertFalse(sharing.enabled)
        XCTAssertFalse(sharing.handoffWrites)
        XCTAssertEqual(sharing.machineName, "")
        let renamed = try await client.deviceSharing("rename", machineName: "Studio Mac")
        XCTAssertFalse(renamed.enabled)
        XCTAssertEqual(renamed.machineName, "Studio Mac")
        let targets = try await client.listTargets()
        let sync = try await client.syncStatus()
        let devices = try await client.listRemoteDevices()
        let incoming = try await client.listPendingPairings()
        XCTAssertTrue(targets.isEmpty && sync.isEmpty && devices.isEmpty && incoming.isEmpty)
        var watch = try await client.changes().makeAsyncIterator()
        let first = try await watch.next()
        XCTAssertEqual(first?.daemonInstanceId, status.daemonInstanceId)
        let draft = try await client.createDraft(provider: .pi, cwd: root.path, prompt: "stream test")
        let update = try await watch.next()
        XCTAssertGreaterThan(try XCTUnwrap(update?.generation), try XCTUnwrap(first?.generation))
        // The same HTTP/2 connection carries the watch and both detail replies.
        // Session IDs in the payload must never be used for response routing.
        let other = try await client.createDraft(provider: .pi, cwd: root.path, prompt: "second session")
        async let left = client.getThread(id: draft.id)
        async let right = client.getThread(id: other.id)
        let (detail, second) = try await (left, right)
        XCTAssertEqual(detail.id, draft.id)
        XCTAssertEqual(detail.draft?.prompt, "stream test")
        XCTAssertEqual(second.id, other.id)
        XCTAssertEqual(second.draft?.prompt, "second session")
        await client.close()
        server.stop()

        let secondInfo = try ServerProcess().start()
        let secondClient = APIClient(socketFD: secondInfo.socketFD)
        let secondStatus = try await secondClient.fetchStatus()
        XCTAssertEqual(secondStatus.daemonInstanceId, status.daemonInstanceId)
        await secondClient.close()
        XCTAssertEqual(try String(contentsOf: attempts, encoding: .utf8), "start\nstart\n")
    }

    func testServerProcessAndAPIClientEndToEndWithFakeAgy() async throws {
        let tempDir = URL(fileURLWithPath: "/tmp")
            .appendingPathComponent("shiori-swift-stage4-\(UUID().uuidString.prefix(8))")
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }

        let stateDir = tempDir.appendingPathComponent("state")
        let workDir = tempDir.appendingPathComponent("work")
        try FileManager.default.createDirectory(at: workDir, withIntermediateDirectories: true)

        let repoRoot = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()

        let goBinary = tempDir.appendingPathComponent("shiori")
        try buildGoBinary(repoRoot: repoRoot, output: goBinary)

        let traceFile = tempDir.appendingPathComponent("agy.trace")
        let fakeAgy = tempDir.appendingPathComponent("fake-agy")
        try writeFakeAgyScript(at: fakeAgy, traceFile: traceFile)

        setenv("SHIORI_STATE_DIR", stateDir.path, 1)
        setenv("SHIORI_BIN", goBinary.path, 1)
        setenv("SHIORI_AGY_BIN", fakeAgy.path, 1)
        // Enable agy for the mock ACP flow.
        // testDisabledProviderContracts covers the disabled-provider behavior.
        setenv("SHIORI_DISABLED_PROVIDERS", "", 1)
        defer {
            unsetenv("SHIORI_STATE_DIR")
            unsetenv("SHIORI_BIN")
            unsetenv("SHIORI_AGY_BIN")
            unsetenv("SHIORI_DISABLED_PROVIDERS")
        }

        // 1. CLI draft creates a draft without starting fake agy.
        let link = try runCommand(
            executable: goBinary,
            arguments: ["draft", "--provider", "agy", "--cwd", workDir.path, "first prompt"]
        ).trimmingCharacters(in: .whitespacesAndNewlines)
        guard let url = URL(string: link), let cliThreadId = parseShioriThreadURL(url) else {
            XCTFail("invalid draft link: \(link)")
            return
        }
        XCTAssertFalse(FileManager.default.fileExists(atPath: traceFile.path))

        // 2. Start Go core over socketpair and inspect CLI draft without starting agy.
        let server = ServerProcess()
        let info = try server.start()
        let client = APIClient(socketFD: info.socketFD)
        defer {
            Task { await client.close() }
            server.stop()
        }

        var changes = try await client.changes().makeAsyncIterator()
        let initial = try await changes.next()
        XCTAssertFalse(try XCTUnwrap(initial?.daemonInstanceId).isEmpty)
        try await client.verifyConnection()
        let status = try await client.fetchStatus()
        XCTAssertEqual(status.stateRoot, stateDir.path)
        XCTAssertFalse(status.machineId.isEmpty)
        XCTAssertTrue(status.serveLockHeld)
        XCTAssertEqual(status.stateRootName, "state")
        let initialJudge = try await client.fetchJudgeSettings()
        XCTAssertEqual(initialJudge.settings["preset"], .string("session"))
        var review = initialJudge.settings
        review["prompt"] = .string("Ask before publishing.\nAsk before deleting files.")
        let rules = ApprovalSettings(mcp: [], commands: [], exactCommands: [], patterns: ["shell git status"], previousPatterns: [])
        let preview = try await client.testAutoApproval(rules, judge: review, projectID: "", command: "git status")
        XCTAssertTrue(preview.allow)
        let beforeSave = try await client.fetchApprovalSettings()
        XCTAssertEqual(beforeSave.exactCommands, [])
        _ = try await client.saveAutoApproval(rules, previousExactCommands: [], judge: review)
        let savedRules = try await client.fetchApprovalSettings()
        let savedJudge = try await client.fetchJudgeSettings()
        XCTAssertEqual(savedRules.patterns, rules.patterns)
        XCTAssertEqual(savedRules.exactCommands, [])
        XCTAssertEqual(savedJudge.settings["prompt"], review["prompt"])

        let listed = try await client.listThreads()
        XCTAssertEqual(listed.count, 1)
        XCTAssertEqual(listed[0].id, cliThreadId)
        XCTAssertFalse(listed[0].readOnly)

        var detail = try await client.getThread(id: cliThreadId)
        XCTAssertEqual(detail.provider, .agy)
        XCTAssertEqual(detail.effectivePermissionMode, .inherit)
        XCTAssertEqual(detail.draft?.prompt, "first prompt")
        guard let gen1 = detail.draftGeneration, gen1 > 0 else {
            XCTFail("missing draftGeneration")
            return
        }
        XCTAssertFalse(FileManager.default.fileExists(atPath: traceFile.path))

        // 3. Explicit send (1st turn) with permission confirmation.
        detail = try await client.setPermissionMode(id: cliThreadId, mode: .inherit)
        _ = try await client.sendThread(id: cliThreadId, draftGeneration: gen1)

        // Duplicate send with consumed generation must fail with conflict.
        do {
            _ = try await client.sendThread(id: cliThreadId, draftGeneration: gen1)
            XCTFail("duplicate send unexpectedly succeeded")
        } catch let error as APIError {
            XCTAssertTrue(error.isConflict, "expected conflict, got \(error)")
        }

        let waiting = try await waitForStatus(client: client, id: cliThreadId, target: .waitingPermission)
        guard let turnId = waiting.turns.last?.id else {
            XCTFail("missing turnId")
            return
        }
        // The core issues opaque public request and option IDs; the fixture's
        // private ACP IDs must never appear in the returned permission card.
        let permissionEvent = try XCTUnwrap(waiting.turns.last?.events.last(where: { $0.type == "permission" }))
        let publicRequestId = try XCTUnwrap(permissionEvent.requestId)
        let allowOption = try XCTUnwrap(permissionEvent.options?.first(where: { $0.kind == "allow_once" }))
        let denyOption = try XCTUnwrap(permissionEvent.options?.first(where: { $0.kind == "reject_once" }))
        XCTAssertNotEqual(publicRequestId, "p1")
        XCTAssertNotEqual(allowOption.optionId, "allow")
        XCTAssertNotEqual(denyOption.optionId, "deny")
        _ = try await client.answerPermission(id: cliThreadId, turnId: turnId, requestId: publicRequestId, optionId: allowOption.optionId)
        let afterFirst = try await waitForStatus(client: client, id: cliThreadId, target: .idle)
        XCTAssertEqual(afterFirst.turns.count, 1)
        XCTAssertTrue(afterFirst.turns[0].events.contains { $0.type == "tool" && $0.name == "pwd" && $0.status == "completed" })
        XCTAssertTrue(afterFirst.turns[0].events.contains { $0.type == "text" && $0.text == "first answer" })
        // The decision echo uses the opaque public option ID, never the fixture's private ID.
        let decided = afterFirst.turns[0].events.last(where: { $0.type == "permission" && $0.requestId == publicRequestId })
        XCTAssertEqual(decided?.decision, allowOption.optionId)

        // 4. Explicit follow-up send (2nd turn) reuses the same ACP session.
        let longPaste = String(repeating: "Full log excerpt\n", count: 240)
        let image = try XCTUnwrap(testBitmap().representation(using: .jpeg, properties: [:]))
        let attachments = [PromptAttachment(text: longPaste), PromptAttachment(image: image)]
        let saved2 = try await client.saveDraft(
            id: cliThreadId,
            draft: DraftPayload(prompt: "second prompt", provider: .agy, model: nil, attachments: attachments),
            cwd: nil
        )
        XCTAssertEqual(saved2.draft?.attachments, attachments)
        guard let gen2 = saved2.draftGeneration, gen2 > gen1 else {
            XCTFail("draftGeneration did not advance")
            return
        }
        _ = try await client.sendThread(id: cliThreadId, draftGeneration: gen2)
        let afterSecond = try await waitForStatus(client: client, id: cliThreadId, target: .idle)
        XCTAssertEqual(afterSecond.turns.count, 2)
        XCTAssertEqual(afterSecond.turns.last?.attachments, attachments)

        let trace = (try? String(contentsOf: traceFile, encoding: .utf8)) ?? ""
        XCTAssertEqual(countOccurrences(of: "acp\n", in: trace), 1, trace)
        XCTAssertEqual(countOccurrences(of: "session/new\n", in: trace), 1, trace)
        XCTAssertEqual(countOccurrences(of: "session/prompt\n", in: trace), 2, trace)
        XCTAssertTrue(trace.contains("second prompt\n\n\(longPaste)"))
        XCTAssertTrue(trace.contains("image/jpeg \(image.base64EncodedString())"))

        // 4b. Mid-thread permission change (inherit -> agy_plan) keeps the ACP session,
        // and mid-thread provider switch (agy -> codex) resets the session and translates permission.
        let permUpdated = try await client.setPermissionMode(id: cliThreadId, mode: .agyPlan)
        XCTAssertEqual(permUpdated.permissionMode, .agyPlan)
        XCTAssertNotNil(permUpdated.providerSessionId)

        let switched = try await client.saveDraft(
            id: cliThreadId,
            draft: DraftPayload(prompt: "switch to codex", provider: .codex, model: nil),
            cwd: nil
        )
        XCTAssertEqual(switched.provider, .codex)
        XCTAssertNil(switched.providerSessionId)
        XCTAssertEqual(switched.permissionMode, .sandboxReadOnly)
        XCTAssertEqual(switched.turns.count, 2)

        let codexPermUpdated = try await client.setPermissionMode(id: cliThreadId, mode: .sandboxWorkspaceWrite)
        XCTAssertEqual(codexPermUpdated.permissionMode, .sandboxWorkspaceWrite)

        // 5. Closing socket disconnects and stops the core cleanly; restart does not launch agy.
        await client.close()
        server.stop()

        let server2 = ServerProcess()
        let info2 = try server2.start()
        let client2 = APIClient(socketFD: info2.socketFD)
        _ = try await client2.listThreads()
        let replayed = try await client2.getThread(id: cliThreadId)
        XCTAssertEqual(replayed.turns.last?.attachments, attachments)
        await client2.close()
        server2.stop()

        let traceAfterRestart = (try? String(contentsOf: traceFile, encoding: .utf8)) ?? ""
        XCTAssertEqual(traceAfterRestart, trace)
    }

    func testSavedClaudeFixedModelKeepsItsIDAndAliasEfforts() throws {
        let data = Data(#"{"claude":[{"id":"opus","label":"Opus","resolvedModel":"opus-test","efforts":["low","max"],"defaultEffort":"low"}]}"#.utf8)
        let catalog = try JSONDecoder().decode(ModelCatalog.self, from: data)
        XCTAssertEqual(catalog.options(for: .claude, including: "opus"), catalog.claude)
        let fixed = "opus-test"
        let picker = catalog.options(for: .claude, including: fixed)
        XCTAssertEqual(picker.map(\.id), [fixed, "opus"])
        let caps = providerUICapabilities(for: .claude, selectedModelOrBase: fixed, catalog: catalog)
        XCTAssertEqual(caps.modelOptions, picker)
        XCTAssertEqual(caps.availableEfforts, [.low, .max])
        XCTAssertEqual(caps.defaultEffort, .low)
        XCTAssertEqual(catalog.wireSettings(for: .claude, model: fixed, effort: .max).model, fixed)
    }

    func testProviderUICapabilitiesAndAgyModelGrouping() {
        let catalog = ModelCatalog(
            codex: [ModelOption(id: "gpt-6.1-sol", label: "gpt-6.1-sol", efforts: [.low, .medium, .high, .xhigh], defaultEffort: .low)],
            pi: [ModelOption(id: "opencode-go/glm-5.3", label: "opencode-go/glm-5.3", efforts: [.high, .max])],
            agy: [
                ModelOption(id: "gemini-4-neon-high", label: "Gemini 4 Neon (High)"),
                ModelOption(id: "gemini-4-neon-medium", label: "Gemini 4 Neon (Medium)"),
                ModelOption(id: "gemini-4-neon-low", label: "Gemini 4 Neon (Low)"),
                ModelOption(id: "gemini-pro-orchestrator-neon", label: "Orchestrator (Neon)"),
                ModelOption(id: "gpt-oss-120b-medium", label: "GPT-OSS 120B (Medium)"),
            ],
            claude: [ModelOption(id: "opus", label: "Opus", efforts: [.low, .medium, .high]), ModelOption(id: "sonnet", label: "Sonnet")],
            cursor: [ModelOption(id: "auto", label: "Auto (default)")]
        )

        let agyNeon = providerUICapabilities(for: .agy, selectedModelOrBase: "gemini-4-neon", catalog: catalog)
        XCTAssertEqual(agyNeon.modelOptions.map(\.label), ["Gemini 4 Neon", "Orchestrator (Neon)", "GPT-OSS 120B"])
        XCTAssertEqual(agyNeon.availableEfforts, [.low, .medium, .high])
        XCTAssertFalse(agyNeon.supportsFast)
        XCTAssertTrue(agyNeon.supportsPermissionMode)

        let agyOrch = providerUICapabilities(for: .agy, selectedModelOrBase: "gemini-pro-orchestrator-neon", catalog: catalog)
        XCTAssertTrue(agyOrch.availableEfforts.isEmpty)
        let agySingle = providerUICapabilities(for: .agy, selectedModelOrBase: "gpt-oss-120b", catalog: catalog)
        XCTAssertTrue(agySingle.availableEfforts.isEmpty)

        let parts = decomposeModelVariant(modelId: "gemini-4-neon-high", options: catalog.agy)
        XCTAssertEqual(parts.baseId, "gemini-4-neon")
        XCTAssertEqual(parts.effort, .high)
        XCTAssertEqual(resolveModelVariant(baseId: "gemini-4-neon", effort: .low, options: catalog.agy), "gemini-4-neon-low")
        XCTAssertEqual(resolveModelVariant(baseId: "gpt-oss-120b", effort: nil, options: catalog.agy), "gpt-oss-120b-medium")

        let codexCaps = providerUICapabilities(for: .codex, selectedModelOrBase: "gpt-6.1-sol", catalog: catalog)
        XCTAssertTrue(codexCaps.supportsFast)
        XCTAssertTrue(codexCaps.supportsPermissionMode)
        XCTAssertEqual(codexCaps.availableEfforts, [.low, .medium, .high, .xhigh])

        let piCaps = providerUICapabilities(for: .pi, selectedModelOrBase: "opencode-go/glm-5.3", catalog: catalog)
        XCTAssertFalse(piCaps.supportsFast)
        XCTAssertTrue(piCaps.supportsPermissionMode)
        XCTAssertEqual(piCaps.availableEfforts, [.high, .max])

        let claudeCaps = providerUICapabilities(for: .claude, selectedModelOrBase: "opus", catalog: catalog)
        XCTAssertFalse(claudeCaps.supportsFast)
        XCTAssertTrue(claudeCaps.supportsPermissionMode)
        XCTAssertEqual(claudeCaps.availableEfforts, [.low, .medium, .high])

        XCTAssertEqual(ProviderKind.cursor.displayName, "Grok Build")
        XCTAssertEqual(ProviderKind.cursor.rawValue, "cursor")
        let cursorCaps = providerUICapabilities(for: .cursor, selectedModelOrBase: "auto", catalog: catalog)
        XCTAssertFalse(cursorCaps.supportsFast)
        XCTAssertTrue(cursorCaps.supportsPermissionMode)
        XCTAssertTrue(cursorCaps.availableEfforts.isEmpty)

        // Decode legacy core responses with missing claude and cursor keys.
        let legacyCatalog = try? JSONDecoder().decode(ModelCatalog.self, from: Data(#"{"codex":[],"pi":[],"agy":[]}"#.utf8))
        XCTAssertEqual(legacyCatalog, .empty)
    }

    func testModelEffortDefaultsAndWireValues() throws {
        let catalog = try JSONDecoder().decode(ModelCatalog.self, from: Data(#"""
        {"codex":[{"id":"large","label":"Large","efforts":["low","max","ultra","persistent"],"defaultEffort":"low"},
                  {"id":"small","label":"Small","efforts":["minimal","medium"],"defaultEffort":"medium"}],
         "cursor":[{"id":"grok-4.7","label":"Grok","efforts":["low","high","xhigh"],"defaultEffort":"high"},
                   {"id":"other","label":"Other","efforts":[]}]}
        """#.utf8))
        func settings(_ provider: ProviderKind, _ model: String, _ effort: EffortLevel?) -> ResolvedNewSessionSettings {
            let last = LastModelSettings(provider: provider, model: model, effort: effort, hasExplicitEffort: effort != nil, fast: false)
            return resolveNewSessionSettings(last: last, catalog: catalog, recentModels: { _ in [] })
        }
        XCTAssertEqual(settings(.codex, "large", nil).wireEffort, .low)
        XCTAssertEqual(settings(.codex, "small", .ultra).wireEffort, .medium)
        for effort in [EffortLevel.max, .ultra, .persistent] {
            XCTAssertEqual(settings(.codex, "large", effort).wireEffort, effort)
            XCTAssertEqual(catalog.wireSettings(for: .codex, model: "large", effort: effort).effort, effort)
        }
        let grok = providerUICapabilities(for: .cursor, selectedModelOrBase: "grok-4.7", catalog: catalog)
        XCTAssertEqual(grok.availableEfforts, [.low, .high, .xhigh])
        XCTAssertEqual(settings(.cursor, "grok-4.7", nil).wireEffort, .high)
        let selected = catalog.wireSettings(for: .cursor, model: "grok-4.7", effort: .xhigh)
        XCTAssertEqual(selected.model, "grok-4.7")
        XCTAssertEqual(selected.effort, .xhigh)
        XCTAssertNil(settings(.cursor, "other", .high).wireEffort)
    }

    func testVariantDefaultDoesNotHideBareModelOrLoseSavedSuffix() {
        let bare = ModelOption(id: "model", label: "Model")
        let high = ModelOption(id: "model-high", label: "Model High (default)")
        for options in [[bare, high], [high, bare]] {
            let catalog = ModelCatalog(codex: [], pi: [], agy: options)
            let caps = providerUICapabilities(for: .agy, selectedModelOrBase: "model", catalog: catalog)
            XCTAssertTrue(caps.allowsUnspecifiedEffort)
            XCTAssertEqual(caps.availableEfforts, [.high])
            XCTAssertEqual(caps.defaultEffort, .high)
            XCTAssertNil(decomposeModelVariant(modelId: "model", options: options).effort)
            XCTAssertEqual(catalog.wireSettings(for: .agy, model: "model", effort: nil).model, "model")
            let last = LastModelSettings(provider: .agy, model: "model-high", effort: nil, hasExplicitEffort: true)
            let settings = resolveNewSessionSettings(last: last, catalog: catalog, recentModels: { _ in [] })
            XCTAssertEqual(settings.editorEffort, .high)
            XCTAssertEqual(settings.wireModel, "model-high")
        }
    }

    @MainActor
    func testDraftEffortRestorationWhileLoadingModels() {
        let store = AppStore(defaults: UserDefaults(suiteName: "shiori.tests.effort.\(UUID().uuidString)")!)
        store.draftProvider = .claude
        store.draftModel = "opus"
        func restore(_ saved: EffortLevel?, _ levels: [EffortLevel]?) -> EffortLevel? {
            let option = ModelOption(id: "opus", label: "Opus", efforts: levels, defaultEffort: .medium)
            let catalog = ModelCatalog(codex: [], pi: [], agy: [], claude: [option])
            let caps = providerUICapabilities(for: .claude, selectedModelOrBase: "opus", catalog: catalog)
            return store.restoredEffort(saved, caps: caps, useDefault: true)
        }
        XCTAssertEqual(restore(.max, nil), .max)
        XCTAssertNil(restore(.max, []))
        XCTAssertEqual(restore(nil, [.medium, .max]), .medium)
        store.lastModelSettings = LastModelSettings(provider: .claude, model: "opus", effort: nil, hasExplicitEffort: true)
        XCTAssertNil(restore(nil, [.medium, .max]))
    }

    func testPermissionModesPerProviderAndCompatibility() throws {
        XCTAssertEqual(permissionModes(for: .agy), [.inherit, .agyPlan, .agyAcceptEdits, .agyAuto, .allowAll, .agyTurbo])
        XCTAssertEqual(permissionModes(for: .codex), [.inherit, .sandboxReadOnly, .sandboxWorkspaceWrite, .sandboxDangerFullAccess])
        XCTAssertEqual(permissionModes(for: .pi), [.inherit, .toolsReadOnly])
        XCTAssertEqual(permissionModes(for: .claude), [.inherit, .claudePlan, .claudeAcceptEdits, .claudeAuto, .claudeDontAsk, .claudeBypass])
        XCTAssertEqual(permissionModes(for: .cursor), [.inherit, .cursorAsk, .cursorPlan, .cursorSandbox, .cursorForce])

        // Display legacy values as the default (inherit).
        XCTAssertEqual(PermissionMode.displayed(stored: .readOnly, provider: .codex), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .ask, provider: .pi), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .allowAll, provider: .codex), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .readOnly, provider: .claude), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .allowAll, provider: .cursor), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .sandboxWorkspaceWrite, provider: .codex), .sandboxWorkspaceWrite)
        XCTAssertEqual(PermissionMode.displayed(stored: .toolsReadOnly, provider: .pi), .toolsReadOnly)
        XCTAssertEqual(PermissionMode.displayed(stored: .claudePlan, provider: .claude), .claudePlan)
        XCTAssertEqual(PermissionMode.displayed(stored: .cursorSandbox, provider: .cursor), .cursorSandbox)

        // Display the six supported agy values and use the default (inherit) for other values.
        XCTAssertEqual(PermissionMode.displayed(stored: .inherit, provider: .agy), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .agyPlan, provider: .agy), .agyPlan)
        XCTAssertEqual(PermissionMode.displayed(stored: .agyAcceptEdits, provider: .agy), .agyAcceptEdits)
        XCTAssertEqual(PermissionMode.displayed(stored: .agyAuto, provider: .agy), .agyAuto)
        XCTAssertEqual(PermissionMode.displayed(stored: .allowAll, provider: .agy), .allowAll)
        XCTAssertEqual(PermissionMode.displayed(stored: .agyTurbo, provider: .agy), .agyTurbo)
        XCTAssertEqual(PermissionMode.displayed(stored: .readOnly, provider: .agy), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .ask, provider: .agy), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .sandboxDangerFullAccess, provider: .agy), .inherit)

        XCTAssertEqual(PermissionMode.defaultMode(for: .agy), .inherit)
        XCTAssertEqual(PermissionMode.inherit.label(for: .agy), UIString.modeDefaultAgy.text(UILanguage.stored()))
        XCTAssertEqual(PermissionMode.agyPlan.label(for: .agy), UIString.modePlan.text(UILanguage.stored()))
        XCTAssertEqual(PermissionMode.agyAcceptEdits.label(for: .agy), UIString.modeEdits.text(UILanguage.stored()))
        XCTAssertEqual(PermissionMode.agyAuto.label(for: .agy), UIString.modeAuto.text(UILanguage.stored()))
        XCTAssertEqual(PermissionMode.allowAll.label(for: .agy), UIString.modeSandbox.text(UILanguage.stored()))
        XCTAssertEqual(PermissionMode.agyTurbo.label(for: .agy), UIString.modeTurbo.text(UILanguage.stored()))
        XCTAssertEqual(PermissionMode.defaultMode(for: .codex), .inherit)
        XCTAssertEqual(PermissionMode.defaultMode(for: .pi), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: nil, provider: .pi), .inherit)

        // Decode an unknown raw value as inherit.
        let unknown = try JSONDecoder().decode(PermissionMode.self, from: Data("\"bogus\"".utf8))
        XCTAssertEqual(unknown, .inherit)
        XCTAssertEqual(try JSONDecoder().decode(PermissionMode.self, from: Data("\"sandbox_read_only\"".utf8)), .sandboxReadOnly)
        XCTAssertEqual(try JSONDecoder().decode(PermissionMode.self, from: Data("\"agy_turbo\"".utf8)), .agyTurbo)

        XCTAssertFalse(PermissionMode.allowAll.isDangerous)
        XCTAssertTrue(PermissionMode.agyTurbo.isDangerous)
        XCTAssertTrue(PermissionMode.sandboxDangerFullAccess.isDangerous)
        XCTAssertTrue(PermissionMode.claudeBypass.isDangerous)
        XCTAssertTrue(PermissionMode.cursorForce.isDangerous)
        XCTAssertFalse(PermissionMode.agyPlan.isDangerous)
        XCTAssertFalse(PermissionMode.agyAcceptEdits.isDangerous)
        XCTAssertFalse(PermissionMode.agyAuto.isDangerous)
        XCTAssertFalse(PermissionMode.readOnly.isDangerous)
        XCTAssertFalse(PermissionMode.inherit.isDangerous)
        XCTAssertFalse(PermissionMode.sandboxWorkspaceWrite.isDangerous)
        XCTAssertFalse(PermissionMode.cursorSandbox.isDangerous)

        // Resolve the thread's effective value by provider.
        let codexLegacy = ThreadItem(
            id: "t-codex", title: "codex", provider: .codex,
            cwd: "/tmp", createdAt: "", updatedAt: "", status: .idle, permissionMode: .readOnly
        )
        XCTAssertEqual(codexLegacy.effectivePermissionMode, .inherit)
        let agyLegacy = ThreadItem(
            id: "t-agy", title: "agy", provider: .agy,
            cwd: "/tmp", createdAt: "", updatedAt: "", status: .idle, permissionMode: .readOnly
        )
        XCTAssertEqual(agyLegacy.effectivePermissionMode, .inherit)
        let piReadOnly = ThreadItem(
            id: "t-pi", title: "pi", provider: .pi,
            cwd: "/tmp", createdAt: "", updatedAt: "", status: .idle, permissionMode: .toolsReadOnly
        )
        XCTAssertEqual(piReadOnly.effectivePermissionMode, .toolsReadOnly)
        XCTAssertEqual(PermissionMode.inherit.label(for: .codex), UIString.modeDefaultCodex.text(UILanguage.stored()))
        XCTAssertEqual(PermissionMode.inherit.label(for: .pi), UIString.modeDefaultPi.text(UILanguage.stored()))
        XCTAssertEqual(PermissionMode.sandboxDangerFullAccess.label(for: .codex), UIString.modeFull.text(UILanguage.stored()))
    }

    func testEmptyDraftReuseAndEventEquatableAndDateParsing() {
        let empty = ThreadItem(
            id: "t1",
            title: "Untitled draft",
            provider: .agy,
            model: nil,
            effort: nil,
            fast: false,
            cwd: "/tmp/proj/",
            createdAt: "2026-11-25T10:00:00.000Z",
            updatedAt: "2026-11-25T10:00:00.000Z",
            status: .draft,
            permissionMode: .readOnly,
            providerSessionId: nil,
            turns: [],
            draft: DraftPayload(prompt: "   ", provider: .agy, model: nil)
        )
        let nonEmpty = ThreadItem(
            id: "t2",
            title: "Draft with input",
            provider: .agy,
            model: nil,
            effort: nil,
            fast: false,
            cwd: "/tmp/proj",
            createdAt: "2026-11-25T10:00:00.000Z",
            updatedAt: "2026-11-25T10:00:00.000Z",
            status: .draft,
            permissionMode: .readOnly,
            providerSessionId: nil,
            turns: [],
            draft: DraftPayload(prompt: "hello", provider: .agy, model: nil)
        )
        XCTAssertTrue(empty.isEmptyDraft)
        var summary = empty
        summary.draft = nil
        summary.hasDraft = true
        XCTAssertFalse(summary.isEmptyDraft)
        XCTAssertFalse(nonEmpty.isEmptyDraft)
        XCTAssertEqual(findReusableEmptyDraft(in: [nonEmpty, empty], cwd: "/tmp/proj")?.id, "t1")
        XCTAssertNil(findReusableEmptyDraft(in: [nonEmpty], cwd: "/tmp/proj"))

        let e1 = AgentEventItem(id: "uuid-1", type: "text", text: "same")
        let e2 = AgentEventItem(id: "uuid-2", type: "text", text: "same")
        XCTAssertEqual(e1, e2)

        XCTAssertNotNil(parseISO8601Date("2026-11-25T10:00:00.123Z"))
        XCTAssertNotNil(parseISO8601Date("2026-11-25T15:00:00+09:00"))

        let archivedEmpty = ThreadItem(
            id: "t3",
            title: "Archived empty draft",
            provider: .agy,
            cwd: "/tmp/proj",
            createdAt: "2026-11-20T10:00:00.000Z",
            updatedAt: "2026-11-20T10:00:00.000Z",
            status: .draft,
            archivedAt: "2026-11-20T10:00:00.000Z",
            turns: [],
            draft: DraftPayload(prompt: "", provider: .agy, model: nil)
        )
        XCTAssertTrue(archivedEmpty.isArchived)
        XCTAssertFalse(archivedEmpty.isEmptyDraft)
        XCTAssertNil(findReusableEmptyDraft(in: [archivedEmpty], cwd: "/tmp/proj"))
        let refNow = parseISO8601Date("2026-11-25T10:00:00.000Z")!
        XCTAssertEqual(archivedEmpty.archiveDaysRemaining(retentionDays: 30, now: refNow), 25)
    }

    func testModelPickerIgnoresStationaryHoverAfterKeyboardScroll() {
        let options = ["a", "b"].map { ModelOption(id: $0, label: $0) }
        var highlight = ModelPickerHighlight(highlightedId: "a")
        XCTAssertNil(highlight.consumeScrollTarget())
        highlight.move(delta: 1, in: options, pointer: .zero)
        XCTAssertEqual(highlight.consumeScrollTarget(), "b")
        highlight.hover("a", pointer: .zero)
        XCTAssertEqual(highlight.highlightedId, "b")
        highlight.move(delta: 1, in: options, pointer: .zero)
        XCTAssertEqual(highlight.consumeScrollTarget(), "b")
        highlight.hover("a", pointer: CGPoint(x: 1, y: 0))
        XCTAssertEqual(highlight.highlightedId, "a")
        XCTAssertNil(highlight.consumeScrollTarget())
    }

    func testModelPickerRevealsRetainedHighlightWhenFilterClears() {
        let options = ["a", "b"].map { ModelOption(id: $0, label: $0) }
        var highlight = ModelPickerHighlight(highlightedId: "a")
        highlight.filter([options[1]], pointer: .zero)
        XCTAssertEqual(highlight.consumeScrollTarget(), "b")
        XCTAssertNil(highlight.consumeScrollTarget())
        highlight.filter(options, pointer: .zero)
        highlight.hover("a", pointer: .zero)
        XCTAssertEqual(highlight.highlightedId, "b")
        XCTAssertEqual(highlight.consumeScrollTarget(), "b")
        highlight.filter([], pointer: .zero)
        XCTAssertNil(highlight.highlightedId)
        XCTAssertNil(highlight.consumeScrollTarget())
    }

    func testOrderModelOptionsAndDefaultModelId() {
        let options = [
            ModelOption(id: "gpt-6.1-sol", label: "GPT 6.1 Sol"),
            ModelOption(id: "claude-opus-5-5", label: "Claude Opus 5.5"),
            ModelOption(id: "gemini-4-neon", label: "Gemini 4 Neon"),
        ]
        let ordered = orderModelOptions(options, recentIds: ["gemini-4-neon", "unknown", "gpt-6.1-sol"], query: "")
        XCTAssertEqual(ordered.recent.map(\.id), ["gemini-4-neon", "gpt-6.1-sol"])
        XCTAssertEqual(ordered.others.map(\.id), ["claude-opus-5-5"])

        let filtered = orderModelOptions(options, recentIds: ["gemini-4-neon"], query: "claude 5.5")
        XCTAssertEqual(filtered.recent.map(\.id), [])
        XCTAssertEqual(filtered.others.map(\.id), ["claude-opus-5-5"])

        let catalog = ModelCatalog(codex: options, pi: [], agy: [])
        XCTAssertEqual(defaultModelId(for: .codex, catalog: catalog, recentIds: ["missing", "claude-opus-5-5"]), "claude-opus-5-5")
        XCTAssertEqual(defaultModelId(for: .codex, catalog: catalog, recentIds: []), "gpt-6.1-sol")
    }

    @MainActor
    func testPopoverSearchFieldFocusesAndAcceptsTextInNSPopover() {
        _ = NSApplication.shared
        let window = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 400, height: 300),
            styleMask: [.titled, .closable],
            backing: .buffered,
            defer: false
        )
        let anchor = NSView(frame: NSRect(x: 40, y: 40, width: 120, height: 30))
        window.contentView?.addSubview(anchor)
        window.makeKeyAndOrderFront(nil)
        defer { window.orderOut(nil) }

        var query = ""
        var focused = false
        var cancelled = false
        var movedDown = 0
        var submitted = 0
        let binding = Binding<String>(get: { query }, set: { query = $0 })
        let hosting = NSHostingController(
            rootView: PopoverSearchField(
                text: binding,
                placeholder: "Filter models…",
                focusTrigger: 1,
                onFocusChange: { focused = $0 },
                onMoveDown: { movedDown += 1 },
                onMoveUp: {},
                onSubmit: { submitted += 1 },
                onCancel: { cancelled = true }
            )
            .frame(width: 240, height: 24)
        )

        let popover = NSPopover()
        popover.behavior = .transient
        popover.contentViewController = hosting
        popover.show(relativeTo: anchor.bounds, of: anchor, preferredEdge: .minY)
        defer { popover.close() }

        RunLoop.main.run(until: Date().addingTimeInterval(0.25))

        guard let popWin = hosting.view.window,
              let editor = popWin.firstResponder as? NSTextView else {
            XCTFail("popover search field did not become firstResponder")
            return
        }
        XCTAssertTrue(focused)
        editor.insertText("gpt", replacementRange: NSRange(location: 0, length: 0))
        XCTAssertEqual(query, "gpt")
        editor.doCommand(by: #selector(NSResponder.moveDown(_:)))
        editor.doCommand(by: #selector(NSResponder.insertNewline(_:)))
        XCTAssertEqual(movedDown, 1)
        XCTAssertEqual(submitted, 1)
        editor.doCommand(by: #selector(NSResponder.cancelOperation(_:)))
        XCTAssertTrue(cancelled)
        XCTAssertTrue(popWin.makeFirstResponder(nil))
        XCTAssertFalse(focused)
    }

    @MainActor
    func testCoreStatusDecodingAndCoreWarningDedup() throws {
        let status = try JSONDecoder().decode(CoreStatus.self, from: Data("""
        {"stateRoot":"/tmp/state/shiori","machineId":"11111111-1111-4111-8111-111111111111","version":"dev-abc123","sessions":3,"ownSessions":2,"otherSessions":1,"archivedSessions":1,"activeSessions":0,"runningRecords":0,"completionLogRows":5,"webhookConfigured":true,"serveLockHeld":true}
        """.utf8))
        XCTAssertEqual(status.stateRootName, "shiori")
        XCTAssertTrue(status.webhookConfigured)
        XCTAssertTrue(status.serveLockHeld)

        let store = AppStore()
        store.handleCoreWarning("[shiori] Created a new state directory: /tmp/x")
        XCTAssertEqual(store.coreNotice, "[shiori] Created a new state directory: /tmp/x")
        XCTAssertEqual(store.recentCoreWarnings.count, 1)
        store.handleCoreWarning("[shiori] Created a new state directory: /tmp/x")
        XCTAssertEqual(store.recentCoreWarnings.count, 1, "repeated warnings should be deduplicated")
        store.handleCoreWarning("  ")
        XCTAssertEqual(store.recentCoreWarnings.count, 1)
        store.handleCoreWarning("webhook request failed")
        XCTAssertEqual(store.coreNotice, "webhook request failed")
        store.dismissCoreNotice()
        XCTAssertNil(store.coreNotice)
        XCTAssertEqual(store.recentCoreWarnings.count, 2)
    }

    @MainActor
    func testWaitingPermissionBadgeRendersOrangeInSidebarRow() throws {
        let badge = WaitingPermissionBadge()
            .background(.white)
        let renderer = ImageRenderer(content: badge.frame(width: 90, height: 26))
        let bitmap = NSBitmapImageRep(cgImage: try XCTUnwrap(renderer.cgImage))
        var orangePixels = 0
        for x in 0..<bitmap.pixelsWide {
            for y in 0..<bitmap.pixelsHigh {
                guard let color = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.deviceRGB) else { continue }
                if color.redComponent > 0.7 && color.greenComponent > 0.35 && color.greenComponent < 0.8 && color.blueComponent < 0.35 {
                    orangePixels += 1
                }
            }
        }
        XCTAssertGreaterThan(orangePixels, 0, "waiting badge should render orange")
    }

    @MainActor
    func testAppDelegateKeepsRunningAfterLastWindowClosedAndReopensOnDockClick() {
        _ = NSApplication.shared
        let delegate = AppDelegate()
        XCTAssertFalse(delegate.applicationShouldTerminateAfterLastWindowClosed(NSApplication.shared))
        var reopened = false
        delegate.onReopenWindow = { reopened = true }
        XCTAssertTrue(delegate.applicationShouldHandleReopen(NSApplication.shared, hasVisibleWindows: false))
        XCTAssertTrue(reopened, "Dock click with no visible window should request a reopen")
        reopened = false
        XCTAssertTrue(delegate.applicationShouldHandleReopen(NSApplication.shared, hasVisibleWindows: true))
        XCTAssertFalse(reopened, "visible windows do not need a reopen")
    }

    func testParseMarkdownBlocksAndCodeHeightLimit() {
        let raw = """
        Opening paragraph.

        ```rust
        fn main() {
            println!("hello");
        }
        ```

        Closing paragraph.
        """
        let blocks = parseMarkdownBlocks(raw)
        XCTAssertEqual(blocks.map(\.isCode), [false, true, false])
        XCTAssertEqual(blocks[1].language, "rust")
        XCTAssertTrue(blocks[1].content.contains("fn main()"))

        let noLang = parseMarkdownBlocks("```\ncode\n```")
        XCTAssertEqual(noLang.first?.language, "")

        let indented = parseMarkdownBlocks("""
        - Steps to apply changes:
          ```sh
          echo hello
            echo indented
          ```
        - Continue
        """)
        XCTAssertEqual(indented.map(\.isCode), [false, true, false])
        XCTAssertEqual(indented[1].language, "sh")
        XCTAssertEqual(indented[1].content, "echo hello\n  echo indented")

        let inlineTicks = parseMarkdownBlocks("Inline ```code``` stays inline")
        XCTAssertEqual(inlineTicks.map(\.isCode), [false])

        XCTAssertNil(codeBlockMaxHeight(lineCount: 24))
        XCTAssertEqual(codeBlockMaxHeight(lineCount: 25), 420)
    }

    func testMarkdownParagraphsKeepInlineFormattingAndNestedListMarkers() throws {
        let paragraphs = try XCTUnwrap(markdownParagraphs("""
        ## Checklist

        1. **Send**
           - Insert a line break
        2. Restore

        > Verified
        """))
        XCTAssertEqual(paragraphs.map(\.style), [
            .heading(2), .list(marker: "1.", depth: 1), .list(marker: "•", depth: 2),
            .list(marker: "2.", depth: 1), .quote,
        ])
        XCTAssertEqual(paragraphs.map { String($0.text.characters) }, ["Checklist", "Send", "Insert a line break", "Restore", "Verified"])
        XCTAssertTrue(paragraphs[1].text.runs.first?.inlinePresentationIntent?.contains(.stronglyEmphasized) == true)
        XCTAssertNil(markdownParagraphs("| Name | Status |\n| --- | --- |\n| Send | Completed |"))
    }

    func testMarkdownLinksResolveFileReferencesAndKeepWebURLFragments() throws {
        let content = """
        [Absolute path](/tmp/Some%20File.swift:12:3)
        [Relative path](Sources/Main.swift#L12)
        [Filename](README.md:12)
        [File URL](file:///tmp/literal%3A12)
        [Web](https://example.com/search?q=shiori#results)
        [Another app](shiori://thread/example)
        """
        let paragraphs = try XCTUnwrap(markdownParagraphs(content))
        let links = paragraphs.flatMap { $0.text.runs.compactMap { $0.link } }
        let targets = links.map { markdownLinkTarget($0, cwd: "/project") }
        XCTAssertEqual(targets, [
            URL(fileURLWithPath: "/tmp/Some File.swift"),
            URL(fileURLWithPath: "/project/Sources/Main.swift"),
            URL(fileURLWithPath: "/project/README.md"),
            URL(fileURLWithPath: "/tmp/literal:12"),
            URL(string: "https://example.com/search?q=shiori#results"),
            nil,
        ])
    }

    @MainActor
    func testLinkMenuKeepsCopyEnabledWithoutTextSelection() throws {
        _ = NSApplication.shared
        let view = makeLinkTextView()
        let webURL = try XCTUnwrap(URL(string: "https://example.com/page#section"))
        let missingFileURL = FileManager.default.temporaryDirectory.appendingPathComponent("\(UUID()).md")

        for url in [webURL, missingFileURL] {
            let menu = view.linkMenu(for: url, at: .zero)
            menu.update()
            let copyItem = try XCTUnwrap(menu.item(withTitle: UIString.copyLink.text(UILanguage.stored())))
            XCTAssertTrue(copyItem.isEnabled, url.absoluteString)
        }
    }

    @MainActor
    func testMarkdownTurnRendersSplitFenceAndSelectsSeveralListItems() throws {
        _ = NSApplication.shared
        let turn = TurnItem(id: "markdown", prompt: "", sentAt: "", events: [
            AgentEventItem(type: "text", text: "Introduction\n\n```text\nLog investigation:\n- Check whether the log contains "),
            AgentEventItem(type: "text", text: "direct requests.\n- Check for delayed delivery too.\n```\n\nNext steps:\n\n- Summarize the logs.\n- [Review the results](/tmp/report.txt:10).\n- Document the steps."),
        ], status: "completed")
        let hosting = NSHostingView(rootView: TurnCardView(turn: turn).frame(width: 520))
        hosting.frame.size = hosting.fittingSize
        hosting.layoutSubtreeIfNeeded()

        func textViews(in view: NSView) -> [LinkTextView] {
            if let textView = view as? LinkTextView { return [textView] }
            return view.subviews.flatMap { textViews(in: $0) }
        }

        let list = "•  Summarize the logs.\n•  Review the results.\n•  Document the steps."
        let views = textViews(in: hosting)
        XCTAssertEqual(views.map(\.string), ["Introduction", "Next steps:\n\(list)"])
        let textView = try XCTUnwrap(views.last)
        let link = try XCTUnwrap(textView.string.range(of: "Review the results"))
        let linkLocation = NSRange(link, in: textView.string).location
        XCTAssertEqual(textView.textStorage?.attribute(.link, at: linkLocation, effectiveRange: nil) as? URL,
                       URL(fileURLWithPath: "/tmp/report.txt"))

        let selection = try XCTUnwrap(textView.string.range(of: list))
        textView.setSelectedRange(NSRange(selection, in: textView.string))
        XCTAssertEqual(textView.accessibilitySelectedText(), list)
    }

    @MainActor
    func testLongLinkMeasurementsReuseLayoutAndKeepDrawingGeometry() throws {
        let content = String(repeating: "A long paragraph with [a link](https://example.com) and text. ", count: 300)
        let text = markdownAttributedText(content, cwd: "/tmp", fontSize: 13)
        let view = makeLinkTextView()
        view.applyAttributedText(text)
        view.setFrameSize(NSSize(width: 320, height: 500))
        let original = try XCTUnwrap(view.textContainer).containerSize
        let measurement = LinkTextMeasurement()
        let first = measurement.size(text, proposedWidth: 200)
        for _ in 0..<20 { XCTAssertEqual(measurement.size(text, proposedWidth: 200), first) }
        XCTAssertEqual(measurement.layoutCount, 1)
        XCTAssertGreaterThan(first.height, 500)
        XCTAssertGreaterThan(measurement.size(text, proposedWidth: 100).height, first.height)
        _ = linkTextSize(view, proposedWidth: 200)
        XCTAssertEqual(view.textContainer?.containerSize, original)
        _ = measurement.size(NSAttributedString(string: "Changed", attributes: [.font: NSFont.systemFont(ofSize: 13)]), proposedWidth: 200)
        XCTAssertEqual(measurement.layoutCount, 3)

        let cell = markdownTableCellAttributedText(AttributedString(String(repeating: "Table link text ", count: 100)), cwd: "/tmp", fontSize: 13, isHeader: false)
        let cellSize = measurement.size(cell, proposedWidth: 140)
        XCTAssertGreaterThan(cellSize.height, 100)
        XCTAssertEqual(measurement.size(cell, proposedWidth: 140), cellSize)
        XCTAssertEqual(measurement.layoutCount, 4)
    }

    @MainActor
    func testLinkTextViewHasTextKitStackAndComputesNonZeroSize() throws {
        let view = makeLinkTextView()
        XCTAssertNotNil(view.textStorage)
        XCTAssertNotNil(view.layoutManager)
        XCTAssertNotNil(view.textContainer)

        let attr = NSMutableAttributedString(
            string: "The modes differ in what shell commands they allow and when they ask for approval. See agy.go for details.",
            attributes: [.font: NSFont.systemFont(ofSize: 13)]
        )
        attr.addAttribute(.link, value: URL(fileURLWithPath: "/project/internal/runner/agy.go"), range: NSRange(location: 35, length: 6))
        view.textStorage?.setAttributedString(attr)
        XCTAssertEqual(view.string, attr.string)

        let wide = try XCTUnwrap(linkTextSize(view, proposedWidth: 600))
        let narrow = try XCTUnwrap(linkTextSize(view, proposedWidth: 120))
        XCTAssertGreaterThan(wide.width, 0)
        XCTAssertGreaterThan(wide.height, 0)
        XCTAssertLessThanOrEqual(narrow.width, 120)
        XCTAssertGreaterThan(narrow.height, wide.height)
    }

    func testShioriLineSpacingScalesWithFontSize() {
        XCTAssertEqual(shioriLineSpacing(base: 3, fontSize: 13), 3)
        XCTAssertEqual(shioriLineSpacing(base: 3, fontSize: 20), 20.0 * 3 / 13, accuracy: 0.001)
        // Use the default size when the setting is unset (0).
        XCTAssertEqual(shioriLineSpacing(base: 3, fontSize: 0), 3)
        XCTAssertEqual(shioriLineSpacing(base: 2, fontSize: 11), 22.0 / 13, accuracy: 0.001)
    }

    func testTurnDateDividerLabelOnlyOnDayChange() {
        XCTAssertNil(turnDateDividerLabel(previousSentAt: nil, currentSentAt: "2026-11-27T06:00:00Z"))
        XCTAssertNil(turnDateDividerLabel(
            previousSentAt: "2026-11-27T06:00:00Z",
            currentSentAt: "2026-11-27T08:00:00Z"
        ))
        let label = turnDateDividerLabel(
            previousSentAt: "2026-11-27T06:00:00Z",
            currentSentAt: "2026-11-28T06:00:00Z"
        )
        XCTAssertNotNil(label)
        XCTAssertTrue(label?.contains("28") == true)
    }

    @MainActor
    func testShutdownWithoutConnectionReturnsImmediately() {
        let store = AppStore()
        let start = Date()
        store.shutdown()
        XCTAssertLessThan(Date().timeIntervalSince(start), 0.5, "shutdown without a booted core must not block")
    }

    @MainActor
    func testExplicitlySavedDraftsStaySeparateFromNewDraftsAfterRelaunch() async throws {
        let tempDir = URL(fileURLWithPath: "/tmp").appendingPathComponent("shiori-saved-drafts-\(UUID().uuidString.prefix(8))")
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }
        let repoRoot = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
            .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
        let binary = tempDir.appendingPathComponent("shiori")
        try buildGoBinary(repoRoot: repoRoot, output: binary)

        let suite = "shiori.saved-drafts.\(UUID())"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        setenv("SHIORI_STATE_DIR", tempDir.appendingPathComponent("state").path, 1)
        setenv("SHIORI_BIN", binary.path, 1)
        defer {
            unsetenv("SHIORI_STATE_DIR")
            unsetenv("SHIORI_BIN")
            defaults.removePersistentDomain(forName: suite)
        }

        func connect() async throws -> (AppStore, ServerProcess) {
            let server = ServerProcess()
            let info = try server.start()
            let api = APIClient(socketFD: info.socketFD)
            do {
                try await api.verifyConnection()
            } catch {
                await api.close()
                server.stop()
                throw error
            }
            return (AppStore(defaults: defaults, api: api), server)
        }

        func waitForSelection(in store: AppStore, after previous: String? = nil) async throws -> String {
            let deadline = Date().addingTimeInterval(5)
            while Date() < deadline {
                if let id = store.selectedThread?.id, id != previous, !store.isSelectingThread { return id }
                try await Task.sleep(for: .milliseconds(20))
            }
            let message = "Draft did not open (previous: \(previous ?? "none"), selected: \(store.selectedThreadId ?? "none"), error: \(store.alertMessage ?? store.detailError ?? store.connectionNotice ?? "none"))"
            XCTFail(message)
            throw ServerProcessError.message(message)
        }

        let (store, server) = try await connect()
        defer { store.shutdown(); server.stop() }
        let projectError = await store.saveProject(id: nil, name: "Draft verification", cwd: tempDir.path, additionalDirs: [])
        XCTAssertNil(projectError)
        let project = try XCTUnwrap(store.projects.first)
        store.createNewDraft(project: project)
        let first = try await waitForSelection(in: store)
        store.draftPrompt = "first saved draft"
        XCTAssertTrue(store.canSaveCurrentDraft)
        store.saveCurrentDraft()
        store.createNewDraft()
        let second = try await waitForSelection(in: store, after: first)
        XCTAssertTrue(store.isSavedDraft(first))
        XCTAssertTrue(store.draftPrompt.isEmpty)

        store.draftPrompt = "second saved draft"
        store.saveCurrentDraft()
        store.createNewDraft(project: project)
        let scratch = try await waitForSelection(in: store, after: second)
        XCTAssertNotEqual(scratch, first)
        XCTAssertTrue(store.isSavedDraft(second))
        XCTAssertEqual(Set(store.threads.map(\.id)), [first, second, scratch])

        store.shutdown()
        server.stop()
        let (relaunched, reopenedServer) = try await connect()
        defer { relaunched.shutdown(); reopenedServer.stop() }
        await relaunched.refreshList()
        await relaunched.loadProjects()
        XCTAssertTrue(relaunched.isSavedDraft(first))
        XCTAssertTrue(relaunched.isSavedDraft(second))
        relaunched.createNewDraft(project: project)
        let reused = try await waitForSelection(in: relaunched)
        XCTAssertEqual(reused, scratch)

        relaunched.draftPrompt = "in progress"
        relaunched.scheduleDraftSave()
        relaunched.createNewDraft(project: project)
        let blank = try await waitForSelection(in: relaunched, after: scratch)
        XCTAssertTrue(relaunched.draftPrompt.isEmpty)
        relaunched.selectThread(scratch)
        _ = try await waitForSelection(in: relaunched, after: blank)
        XCTAssertEqual(relaunched.draftPrompt, "in progress")

        relaunched.selectThread(first)
        _ = try await waitForSelection(in: relaunched, after: scratch)
        XCTAssertEqual(relaunched.draftPrompt, "first saved draft")
        relaunched.selectThread(second)
        _ = try await waitForSelection(in: relaunched, after: first)
        XCTAssertEqual(relaunched.draftPrompt, "second saved draft")

        let group = try XCTUnwrap(relaunched.groupedThreads.first { $0.project == project })
        XCTAssertGreaterThan(group.threads.count, 1)
        relaunched.requestArchiveGroup(group)
        relaunched.confirmPendingAction()
        let deadline = Date().addingTimeInterval(5)
        while (relaunched.projects.contains(project) || relaunched.threads.contains { !$0.isArchived && $0.cwd == project.cwd })
            && Date() < deadline {
            try await Task.sleep(for: .milliseconds(20))
        }
        XCTAssertNil(relaunched.alertMessage)
        XCTAssertFalse(relaunched.projects.contains(project))
        XCTAssertEqual(Set(relaunched.threads.filter(\.isArchived).map(\.id)), Set(group.threads.map(\.id)))
    }

    @MainActor
    func testRecentDraftEditsSurviveArchivingAndImmediateShutdown() async throws {
        let tempDir = URL(fileURLWithPath: "/tmp")
            .appendingPathComponent("shiori-swift-shutdown-\(UUID().uuidString.prefix(8))")
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }
        let stateDir = tempDir.appendingPathComponent("state")
        let workDir = tempDir.appendingPathComponent("work")
        try FileManager.default.createDirectory(at: workDir, withIntermediateDirectories: true)
        let repoRoot = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
        let goBinary = tempDir.appendingPathComponent("shiori")
        try buildGoBinary(repoRoot: repoRoot, output: goBinary)
        let traceFile = tempDir.appendingPathComponent("agy.trace")
        let fakeAgy = tempDir.appendingPathComponent("fake-agy")
        try writeFakeAgyScript(at: fakeAgy, traceFile: traceFile)
        setenv("SHIORI_STATE_DIR", stateDir.path, 1)
        setenv("SHIORI_BIN", goBinary.path, 1)
        setenv("SHIORI_AGY_BIN", fakeAgy.path, 1)
        // Enable agy for the mock ACP flow.
        setenv("SHIORI_DISABLED_PROVIDERS", "", 1)
        let previousDisabled = ProviderKind.disabled
        ProviderKind.disabled = []
        defer {
            unsetenv("SHIORI_STATE_DIR")
            unsetenv("SHIORI_BIN")
            unsetenv("SHIORI_AGY_BIN")
            unsetenv("SHIORI_DISABLED_PROVIDERS")
            ProviderKind.disabled = previousDisabled
        }

        let link = try runCommand(
            executable: goBinary,
            arguments: ["draft", "--provider", "agy", "--cwd", workDir.path, "old prompt"]
        ).trimmingCharacters(in: .whitespacesAndNewlines)
        guard let url = URL(string: link), let threadId = parseShioriThreadURL(url) else {
            XCTFail("invalid draft link: \(link)")
            return
        }

        let store = AppStore()
        store.boot()
        let deadline = Date().addingTimeInterval(20)
        while store.isBooting && Date() < deadline {
            try await Task.sleep(for: .milliseconds(50))
        }
        XCTAssertNil(store.fatalError)
        store.selectThread(threadId, focusPrompt: false)
        while store.selectedThread?.id != threadId && Date() < deadline {
            try await Task.sleep(for: .milliseconds(50))
        }
        XCTAssertEqual(store.selectedThread?.id, threadId)

        let originallySelected = try XCTUnwrap(store.selectedThread)
        store.draftPrompt = "typed just before archiving"
        store.scheduleDraftSave()
        store.toggleThreadPin(threadId)
        store.archiveThread(originallySelected)
        XCTAssertEqual(store.pendingConfirmation, .archivePinnedThread(originallySelected))
        store.pendingConfirmation = nil
        XCTAssertTrue(store.pinnedThreadIds.contains(threadId))
        store.archiveThread(originallySelected)
        store.confirmPendingAction()
        while !store.threads.contains(where: { $0.id == threadId && $0.isArchived }) && Date() < deadline {
            try await Task.sleep(for: .milliseconds(30))
        }
        let archived = try XCTUnwrap(store.threads.first { $0.id == threadId && $0.isArchived })
        XCTAssertEqual(archived.title, "typed just before archiving")
        XCTAssertFalse(store.pinnedThreadIds.contains(threadId))
        store.unarchiveThread(archived)
        while (store.selectedThread?.id != threadId || store.selectedThread?.isArchived != false) && Date() < deadline {
            try await Task.sleep(for: .milliseconds(30))
        }
        XCTAssertEqual(store.draftPrompt, "typed just before archiving")
        XCTAssertFalse(store.pinnedThreadIds.contains(threadId))

        // Quitting immediately after submission preserves the draft, even before the pre-submit save begins.
        store.draftPrompt = "typed just before quit"
        store.sendCurrentDraft()
        store.shutdown()

        let server = ServerProcess()
        let info = try server.start()
        let client = APIClient(socketFD: info.socketFD)
        let detail = try await client.getThread(id: threadId)
        await client.close()
        server.stop()
        XCTAssertEqual(detail.draft?.prompt, "typed just before quit")
    }

    func testListPollIntervalBacksOffWithoutActiveThreads() {
        XCTAssertEqual(listPollInterval(hasActiveThread: true), .seconds(2))
        XCTAssertEqual(listPollInterval(hasActiveThread: false), .seconds(5))
    }

    func testPollFailureMonitorSignalsDegradedConnectionAfterStreak() {
        var monitor = PollFailureMonitor()
        XCTAssertFalse(monitor.isDegraded)
        XCTAssertNil(monitor.noticeText)
        for _ in 0..<4 {
            monitor.recordFailure()
        }
        XCTAssertFalse(monitor.isDegraded)
        monitor.recordFailure()
        XCTAssertTrue(monitor.isDegraded)
        XCTAssertEqual(monitor.noticeText, String(format: UIString.storePollFailure.text(UILanguage.stored()), Int64(5)))
        monitor.recordSuccess()
        XCTAssertFalse(monitor.isDegraded)
        XCTAssertNil(monitor.noticeText)
    }

    // MARK: - Helpers

    private func waitForStatus(client: APIClient, id: String, target: ThreadStatus) async throws -> ThreadItem {
        let deadline = Date().addingTimeInterval(6.0)
        var last: ThreadItem?
        while Date() < deadline {
            let current = try await client.getThread(id: id)
            if current.status == target {
                return current
            }
            last = current
            try await Task.sleep(for: .milliseconds(30))
        }
        XCTFail("thread status = \(last?.status.rawValue ?? "nil"), want \(target.rawValue)")
        return try await client.getThread(id: id)
    }

    private func countOccurrences(of needle: String, in haystack: String) -> Int {
        guard !needle.isEmpty else { return 0 }
        var count = 0
        var range = haystack.startIndex..<haystack.endIndex
        while let found = haystack.range(of: needle, range: range) {
            count += 1
            range = found.upperBound..<haystack.endIndex
        }
        return count
    }

    private static func executableOnPath(_ name: String) -> String? {
        let paths = (ProcessInfo.processInfo.environment["PATH"] ?? "").split(separator: ":")
        for directory in paths {
            let candidate = "\(directory)/\(name)"
            if FileManager.default.isExecutableFile(atPath: candidate) {
                return candidate
            }
        }
        return nil
    }

    /// Uses mise when it is installed, so a local pin is honored. CI puts Go
    /// on PATH with setup-go and does not install mise.
    private func buildGoBinary(repoRoot: URL, output: URL) throws {
        // CI has already built the core. Keep an isolated copy for each fixture.
        if let core = ProcessInfo.processInfo.environment["SHIORI_TEST_CORE"] {
            try FileManager.default.copyItem(atPath: core, toPath: output.path)
            return
        }
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: "/usr/bin/env")
        let goBuild = ["go", "build", "-o", output.path, "./cmd/shiori"]
        proc.arguments = Self.executableOnPath("mise") == nil ? goBuild : ["mise", "exec", "--"] + goBuild
        proc.currentDirectoryURL = repoRoot
        var env = ProcessInfo.processInfo.environment
        env["GOTOOLCHAIN"] = "local"
        env["GOCACHE"] = env["GOCACHE"] ?? "/tmp/shiori-gocache"
        env["GOMODCACHE"] = env["GOMODCACHE"] ?? "/tmp/shiori-gomodcache"
        proc.environment = env
        let errPipe = Pipe()
        proc.standardError = errPipe
        try proc.run()
        proc.waitUntilExit()
        guard proc.terminationStatus == 0 else {
            let errText = String(data: errPipe.fileHandleForReading.readDataToEndOfFile(), encoding: .utf8) ?? ""
            throw ServerProcessError.message("go build failed: \(errText)")
        }
    }


    // MARK: Handoff between providers

    func testThreadItemDecodesHandoffLinksAndToleratesMissing() throws {
        let json = """
        {
          "id": "child-id", "title": "t", "provider": "pi",
          "updatedAt": "2026-01-01T00:00:00.000Z", "status": "draft",
          "handoffFrom": "parent-id", "handoffTo": ["a", "b"]
        }
        """.data(using: .utf8)!
        let item = try JSONDecoder().decode(ThreadItem.self, from: json)
        XCTAssertEqual(item.handoffFrom, "parent-id")
        XCTAssertEqual(item.handoffTo, ["a", "b"])

        let legacy = """
        {
          "id": "child-id", "title": "t", "provider": "pi",
          "updatedAt": "2026-01-01T00:00:00.000Z", "status": "draft"
        }
        """.data(using: .utf8)!
        let legacyItem = try JSONDecoder().decode(ThreadItem.self, from: legacy)
        XCTAssertNil(legacyItem.handoffFrom)
        XCTAssertNil(legacyItem.handoffTo)
    }

    func testSharedHandoffRequiresUniqueMatchingOwnerAndPreservesEmptyChild() throws {
        let json = """
        {
          "id": "child", "title": "Untitled draft", "provider": "pi", "status": "draft",
          "updatedAt": "2026-01-01T00:00:00.000Z", "cwd": "/tmp/proj",
          "ref": {"machineId":"B","threadId":"child"},
          "parentHandoff": {"handoffId":"one","parent":{"machineId":"A","threadId":"parent"},
                            "child":{"machineId":"B","threadId":"child"}},
          "childHandoffs": [{"handoffId":"two","parent":{"machineId":"B","threadId":"child"},
                             "child":{"machineId":"C","threadId":"next"}}]
        }
        """
        var item = try JSONDecoder().decode(ThreadItem.self, from: Data(json.utf8))
        let link = try XCTUnwrap(item.parentHandoff)
        XCTAssertEqual(link.parent, ThreadRef(machineId: "A", threadId: "parent"))
        XCTAssertEqual(item.childHandoffs?.first?.parent, link.child)
        XCTAssertTrue(link.child.canOpen(in: [item]))
        var other = item
        other.ref = ThreadRef(machineId: "C", threadId: item.id)
        XCTAssertFalse(link.child.canOpen(in: [other]))
        XCTAssertFalse(link.child.canOpen(in: [other, item]))
        XCTAssertNil(findReusableEmptyDraft(in: [item], cwd: "/tmp/proj"))
        item.parentHandoff = nil
        XCTAssertTrue(item.isEmptyDraft)
    }

    func testHandoffSheetConfigPerParentProvider() {
        let codex = handoffSheetConfig(parentProvider: .codex)
        XCTAssertTrue(codex.memoEnabled)
        XCTAssertNil(codex.memoNote)
        XCTAssertEqual(codex.childProviders, [.pi, .agy, .claude, .cursor])

        let claude = handoffSheetConfig(parentProvider: .claude)
        XCTAssertTrue(claude.memoEnabled)
        XCTAssertEqual(claude.childProviders, [.codex, .pi, .agy, .cursor])

        let cursor = handoffSheetConfig(parentProvider: .cursor)
        XCTAssertTrue(cursor.memoEnabled)
        XCTAssertEqual(cursor.childProviders, [.codex, .pi, .agy, .claude])

        let agy = handoffSheetConfig(parentProvider: .agy)
        XCTAssertFalse(agy.memoEnabled)
        XCTAssertEqual(agy.defaultMode, .quick)
        XCTAssertNotNil(agy.memoNote)
        XCTAssertTrue(agy.memoNote?.contains("Antigravity") == true)
        XCTAssertEqual(agy.childProviders, [.codex, .pi, .claude, .cursor])

        // A usage limit defaults to Quick Handoff, which skips the memo. The mode remains selectable.
        let limited = handoffSheetConfig(parentProvider: .codex, parentErrorKind: .usageLimit)
        XCTAssertTrue(limited.memoEnabled)
        XCTAssertEqual(limited.defaultMode, .quick)
        XCTAssertNotNil(limited.memoNote)
        XCTAssertTrue(limited.memoNote == UIString.sharedHandoffLimit.text(UILanguage.stored()))

        // A preferredMode of .quick selects Quick Handoff for a normal turn as well.
        let preferredQuick = handoffSheetConfig(parentProvider: .codex, preferredMode: .quick)
        XCTAssertEqual(preferredQuick.defaultMode, .quick)
    }

    func testResolvedHandoffPromptForQuickAndStandardModes() {
        let failedParent = ThreadItem(
            id: "failed", title: "Limit", provider: .codex,
            cwd: "", createdAt: "", updatedAt: "", status: .error,
            turns: [
                TurnItem(id: "t1", prompt: "Failed request", sentAt: "", events: [], status: "error", errorKind: .usageLimit)
            ],
            errorKind: .usageLimit
        )
        let idleParent = ThreadItem(
            id: "idle", title: "Completed", provider: .codex,
            cwd: "", createdAt: "", updatedAt: "", status: .idle,
            turns: [
                TurnItem(id: "t1", prompt: "Completed request", sentAt: "", events: [], status: "completed")
            ]
        )

        // A blank Quick Handoff instruction uses the default prompt.
        let failedDefault = resolvedHandoffPrompt(instruction: "  \n ", mode: .quick, parent: failedParent)
        XCTAssertNotNil(failedDefault)
        XCTAssertTrue(failedDefault?.contains("last unfinished turn") == true)

        let idleDefault = resolvedHandoffPrompt(instruction: "", mode: .quick, parent: idleParent)
        XCTAssertNotNil(idleDefault)
        XCTAssertTrue(idleDefault?.contains("most recent turns") == true)

        // Quick Handoff keeps an explicit instruction verbatim.
        XCTAssertEqual(
            resolvedHandoffPrompt(instruction: "Fix this", mode: .quick, parent: failedParent),
            "Fix this"
        )

        // Standard Handoff requires an instruction.
        XCTAssertNil(resolvedHandoffPrompt(instruction: "   ", mode: .standard, parent: idleParent))
        XCTAssertEqual(
            resolvedHandoffPrompt(instruction: "Continue the work", mode: .standard, parent: idleParent),
            "Continue the work"
        )
    }

    func testHandoffLinkRowsResolveTitlesAndExtraCount() {
        let parent = ThreadItem(
            id: "parent", title: "Parent", provider: .codex,
            cwd: "", createdAt: "", updatedAt: "", status: .idle,
            handoffTo: ["old-child", "new-child"]
        )
        let rows = handoffLinkRows(for: parent) { id in
            id == "new-child" ? "New child" : nil
        }
        XCTAssertEqual(rows.count, 1)
        XCTAssertEqual(rows[0].id, "new-child")
        XCTAssertTrue(rows[0].toChild)
        XCTAssertEqual(rows[0].extraCount, 1)
        XCTAssertTrue(rows[0].label.contains("New child"))
        XCTAssertTrue(rows[0].label.contains(String(format: UIString.sharedMore.text(UILanguage.stored()), Int64(1))))

        let child = ThreadItem(
            id: "child", title: "Child", provider: .pi,
            cwd: "", createdAt: "", updatedAt: "", status: .draft,
            handoffFrom: "parent"
        )
        let childRows = handoffLinkRows(for: child) { _ in nil }
        XCTAssertEqual(childRows.count, 1)
        XCTAssertFalse(childRows[0].toChild)
        XCTAssertTrue(childRows[0].label.contains("parent"))
    }

    func testHandoffParamsBuilderAndMutationDecode() throws {
        let params = APIClient.handoffParams(
            id: "parent", provider: .pi, model: "opencode-go/glm-5.3",
            effort: .xhigh, fast: false, noMemo: false, turns: 5,
            newChild: false, prompt: "Next prompt"
        )
        XCTAssertEqual(params["id"] as? String, "parent")
        XCTAssertEqual(params["provider"] as? String, "pi")
        XCTAssertEqual(params["model"] as? String, "opencode-go/glm-5.3")
        XCTAssertEqual(params["effort"] as? String, "xhigh")
        XCTAssertEqual(params["turns"] as? Int, 5)
        XCTAssertEqual(params["prompt"] as? String, "Next prompt")

        // The request has a null effort for agy child threads.
        let agy = APIClient.handoffParams(
            id: "parent", provider: .agy, model: "agy-model",
            effort: .high, fast: false, noMemo: true, turns: 3,
            newChild: false, prompt: "Prompt"
        )
        XCTAssertTrue(agy["effort"] is NSNull)

        let cursor = APIClient.handoffParams(
            id: "parent", provider: .cursor, model: "grok-4.7",
            effort: .high, fast: false, noMemo: false, turns: 5,
            newChild: false, prompt: "Prompt"
        )
        XCTAssertEqual(cursor["effort"] as? String, "high")

        // Decode the threads.handoff response.
        let reply = """
        {"id": "child", "memoTurnId": "turn-1", "memoFailed": false, "draftGeneration": 1}
        """.data(using: .utf8)!
        let mutation = try JSONDecoder().decode(HandoffMutation.self, from: reply)
        XCTAssertEqual(mutation.id, "child")
        XCTAssertEqual(mutation.memoTurnId, "turn-1")
        XCTAssertEqual(mutation.memoFailed, false)
        XCTAssertEqual(mutation.draftGeneration, 1)
    }

    @MainActor
    func testHandoffAutoSendsTheChildThread() async throws {
        let tempDir = URL(fileURLWithPath: "/tmp")
            .appendingPathComponent("shiori-swift-handoff-\(UUID().uuidString.prefix(8))")
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }
        let stateDir = tempDir.appendingPathComponent("state")
        let workDir = tempDir.appendingPathComponent("work")
        try FileManager.default.createDirectory(at: workDir, withIntermediateDirectories: true)
        let repoRoot = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
        let goBinary = tempDir.appendingPathComponent("shiori")
        try buildGoBinary(repoRoot: repoRoot, output: goBinary)
        let traceFile = tempDir.appendingPathComponent("agy.trace")
        let fakeAgy = tempDir.appendingPathComponent("fake-agy")
        try writeFakeAgyScript(at: fakeAgy, traceFile: traceFile)
        let fakeCodex = tempDir.appendingPathComponent("fake-codex")
        try writeFakeCodexScript(at: fakeCodex)
        let fakeQuota = tempDir.appendingPathComponent("fake-quota")
        try "#!/bin/sh\necho '[]'\n".write(to: fakeQuota, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: fakeQuota.path)
        setenv("SHIORI_STATE_DIR", stateDir.path, 1)
        setenv("SHIORI_BIN", goBinary.path, 1)
        setenv("SHIORI_AGY_BIN", fakeAgy.path, 1)
        setenv("SHIORI_CODEX_BIN", fakeCodex.path, 1)
        setenv("SHIORI_QUOTA_BIN", fakeQuota.path, 1)
        // Enable agy for the mock ACP flow.
        setenv("SHIORI_DISABLED_PROVIDERS", "", 1)
        let previousDisabled = ProviderKind.disabled
        ProviderKind.disabled = []
        defer {
            unsetenv("SHIORI_STATE_DIR")
            unsetenv("SHIORI_BIN")
            unsetenv("SHIORI_AGY_BIN")
            unsetenv("SHIORI_CODEX_BIN")
            unsetenv("SHIORI_QUOTA_BIN")
            unsetenv("SHIORI_DISABLED_PROVIDERS")
            ProviderKind.disabled = previousDisabled
        }

        let link = try runCommand(
            executable: goBinary,
            arguments: ["draft", "--provider", "agy", "--cwd", workDir.path, "Parent task"]
        ).trimmingCharacters(in: .whitespacesAndNewlines)
        guard let url = URL(string: link), let parentID = parseShioriThreadURL(url) else {
            XCTFail("invalid draft link: \(link)")
            return
        }

        let suite = "shiori.tests.handoff.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = AppStore(defaults: defaults)
        defer { store.shutdown() }
        store.boot()
        let deadline = Date().addingTimeInterval(20)
        while store.isBooting && Date() < deadline {
            try await Task.sleep(for: .milliseconds(50))
        }
        XCTAssertNil(store.fatalError)
        store.selectThread(parentID, focusPrompt: false)
        while store.selectedThread?.id != parentID && Date() < deadline {
            try await Task.sleep(for: .milliseconds(50))
        }
        XCTAssertEqual(store.selectedThread?.id, parentID)

        // Run the parent thread to completion using the mock agy provider.
        guard store.sendCurrentDraft() else {
            XCTFail("Could not submit the parent thread")
            return
        }
        while !(store.selectedThread?.status == .idle && (store.selectedThread?.turns.count ?? 0) == 1) && Date() < deadline {
            try await Task.sleep(for: .milliseconds(50))
        }
        XCTAssertEqual(store.selectedThread?.status, .idle, "The parent turn did not finish")

        // Hand off from agy to Codex. The agy parent cannot generate an automatic memo.
        let error = await store.performHandoff(
            parentID: parentID,
            provider: .codex,
            model: "gpt-test",
            effort: .high,
            noMemo: true,
            turns: 5,
            prompt: "Next prompt"
        )
        XCTAssertNil(error)

        // Wait for the automatically submitted child thread to finish with mock Codex.
        let childID = try XCTUnwrap(store.selectedThread?.id)
        XCTAssertNotEqual(childID, parentID)
        let finish = Date().addingTimeInterval(30)
        while !(store.selectedThread?.id == childID && store.selectedThread?.status == .idle && (store.selectedThread?.turns.count ?? 0) == 1) && Date() < finish {
            try await Task.sleep(for: .milliseconds(50))
        }
        let child = try XCTUnwrap(store.selectedThread)
        XCTAssertEqual(child.status, .idle, "The child thread was not submitted and completed automatically: \(child.status)")
        let turn = try XCTUnwrap(child.turns.first)
        XCTAssertTrue(turn.prompt.contains("## 1. Handoff memo from the previous provider"), "The handoff package should be the child's first prompt: \(turn.prompt.prefix(120))")
        XCTAssertTrue(turn.prompt.contains("No handoff memo was created"))
        XCTAssertTrue(turn.prompt.contains("Next prompt"))
        XCTAssertTrue(
            turn.events.contains { $0.type == "text" && ($0.text ?? "").contains("reply handoff-ok") },
            "The turn should contain the Codex reply"
        )
        // Map the parent's default agy permission mode to the child provider's default.
        XCTAssertEqual(child.effectivePermissionMode, .inherit)

        let backDeadline = Date().addingTimeInterval(3)
        store.visitSession(older: true)
        while store.selectedThread?.id != parentID && Date() < backDeadline {
            try await Task.sleep(for: .milliseconds(30))
        }
        XCTAssertEqual(store.selectedThread?.id, parentID)

        let forwardDeadline = Date().addingTimeInterval(3)
        store.visitSession(older: false)
        while store.selectedThread?.id != childID && Date() < forwardDeadline {
            try await Task.sleep(for: .milliseconds(30))
        }
        XCTAssertEqual(store.selectedThread?.id, childID)
    }

    private func writeFakeCodexScript(at url: URL) throws {
        let script = """
        #!/usr/bin/env python3
        import json, sys
        if sys.argv[1:] != ["app-server"]:
            sys.exit(1)
        def send(message):
            print(json.dumps(message), flush=True)
        for line in sys.stdin:
            request = json.loads(line)
            method = request.get("method")
            if method == "initialize":
                send({"id": request["id"], "result": {}})
            elif method in ("thread/start", "thread/resume"):
                send({"id": request["id"], "result": {"thread": {"id": "swift-handoff-session"}}})
            elif method == "turn/start":
                send({"id": request["id"], "result": {"turn": {"id": "turn-1"}}})
                send({"method": "item/completed", "params": {"threadId": "swift-handoff-session", "item": {"type": "agentMessage", "id": "sample", "text": "reply handoff-ok"}}})
                send({"method": "turn/completed", "params": {"threadId": "swift-handoff-session", "turn": {"id": "turn-1", "status": "completed"}}})
        """
        try script.write(to: url, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
    }

    private func testBitmap() throws -> NSBitmapImageRep {
        let bitmap = try XCTUnwrap(NSBitmapImageRep(
            bitmapDataPlanes: nil, pixelsWide: 2, pixelsHigh: 2, bitsPerSample: 8,
            samplesPerPixel: 3, hasAlpha: false, isPlanar: false, colorSpaceName: .deviceRGB,
            bytesPerRow: 0, bitsPerPixel: 0
        ))
        for y in 0 ..< 2 {
            for x in 0 ..< 2 {
                bitmap.setColor(NSColor(deviceRed: 0, green: 0.4, blue: 1, alpha: 1), atX: x, y: y)
            }
        }
        return bitmap
    }

    private func runCommand(executable: URL, arguments: [String]) throws -> String {
        let proc = Process()
        proc.executableURL = executable
        proc.arguments = arguments
        let outPipe = Pipe()
        let errPipe = Pipe()
        proc.standardOutput = outPipe
        proc.standardError = errPipe
        try proc.run()
        let outData = outPipe.fileHandleForReading.readDataToEndOfFile()
        proc.waitUntilExit()
        guard proc.terminationStatus == 0 else {
            let errText = String(data: errPipe.fileHandleForReading.readDataToEndOfFile(), encoding: .utf8) ?? ""
            throw ServerProcessError.message("CLI failed: \(errText)")
        }
        return String(data: outData, encoding: .utf8) ?? ""
    }

    private func writeFakeAgyScript(at url: URL, traceFile: URL) throws {
        let script = #"""
        #!/usr/bin/swift
        import Foundation

        typealias Object = [String: Any]
        func emit(_ message: Object) {
            var data = try! JSONSerialization.data(withJSONObject: message)
            data.append(10)
            FileHandle.standardOutput.write(data)
        }

        let trace = fopen(\#(String(reflecting: traceFile.path)), "a")!
        func log(_ text: String) {
            fputs(text + "\n", trace)
            fflush(trace)
        }

        let command = CommandLine.arguments.dropFirst().first ?? ""
        log(command)
        guard command == "acp" else { exit(0) }
        var promptID: Any?
        while let line = readLine() {
            let message = try JSONSerialization.jsonObject(with: Data(line.utf8)) as! Object
            let method = message["method"] as? String
            if let method { log(method) }
            func reply(_ result: Object, id: Any? = nil) {
                emit(["jsonrpc": "2.0", "id": id ?? message["id"]!, "result": result])
            }
            func update(_ value: Object) {
                emit(["jsonrpc": "2.0", "method": "session/update", "params": ["update": value]])
            }
            func answer(_ text: String) {
                update(["sessionUpdate": "agent_message_chunk", "content": ["type": "text", "text": text]])
                reply(["stopReason": "end_turn"], id: promptID)
            }
            switch method {
            case "initialize":
                reply(["agentCapabilities": ["promptCapabilities": ["image": true]]])
            case "session/set_model":
                reply([:])
            case "session/new", "session/load":
                reply(["sessionId": "swift-acp-session"])
            case "session/prompt":
                promptID = message["id"]
                let params = message["params"] as! Object
                let prompt = params["prompt"] as! [Object]
                let text = prompt.first?["text"] as? String ?? ""
                if text == "first prompt" {
                    let tool: Object = ["toolCallId": "tc-pwd", "kind": "execute", "rawInput": ["command": "pwd"]]
                    update(tool.merging(["sessionUpdate": "tool_call", "title": "pwd", "status": "running"]) { _, new in new })
                    let params: Object = [
                        "requestId": "p1", "sessionId": "swift-acp-session", "title": "Fake permission",
                        "toolCall": tool, "options": [
                            ["optionId": "allow", "name": "Allow", "kind": "allow_once"],
                            ["optionId": "deny", "name": "Deny", "kind": "reject_once"]
                        ]
                    ]
                    emit(["jsonrpc": "2.0", "id": "p1", "method": "session/request_permission", "params": params])
                } else {
                    log(text)
                    if prompt.count > 1, prompt[1]["type"] as? String == "image" {
                        log((prompt[1]["mimeType"] as! String) + " " + (prompt[1]["data"] as! String))
                    }
                    answer("second answer")
                }
            case "session/cancel":
                if let promptID { reply(["stopReason": "cancelled"], id: promptID) }
            case nil where message["id"] as? String == "p1":
                update(["sessionUpdate": "tool_call_update", "toolCallId": "tc-pwd", "kind": "execute",
                        "title": "pwd", "rawInput": ["command": "pwd"], "status": "completed"])
                answer("first answer")
            default:
                continue
            }
        }
        """#
        try script.write(to: url, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
    }


    func testSidebarGroupsDefaultCollapsedAndPersistExpandedChoice() {
        var expansion = SidebarProjectExpansion()
        XCTAssertFalse(expansion.isExpanded(groupId: "proj-a", selectedGroupId: nil, isSearching: false))
        XCTAssertFalse(expansion.isExpanded(groupId: "proj-b", selectedGroupId: nil, isSearching: false))

        expansion.toggle(groupId: "proj-a", selectedGroupId: nil)
        XCTAssertTrue(expansion.isExpanded(groupId: "proj-a", selectedGroupId: nil, isSearching: false))
        XCTAssertFalse(expansion.isExpanded(groupId: "proj-b", selectedGroupId: nil, isSearching: false))

        let suite = "shiori.tests.sidebar.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        expansion.save(to: defaults)

        let loaded = SidebarProjectExpansion.load(from: defaults)
        XCTAssertEqual(loaded.expandedIds, ["proj-a"])
        XCTAssertTrue(loaded.isExpanded(groupId: "proj-a", selectedGroupId: nil, isSearching: false))
        XCTAssertFalse(loaded.isExpanded(groupId: "proj-b", selectedGroupId: nil, isSearching: false))
        defaults.removePersistentDomain(forName: suite)
    }

    func testSidebarDefaultCollapsedEvenForSelectedThreadAndExpandsOnlyOnToggleOrSearch() {
        var expansion = SidebarProjectExpansion()
        // Collapse the project by default, including when one of its threads is selected.
        XCTAssertFalse(expansion.isExpanded(groupId: "proj-a", selectedGroupId: "proj-a", isSearching: false))
        XCTAssertFalse(expansion.isExpanded(groupId: "proj-b", selectedGroupId: "proj-a", isSearching: false))

        expansion.toggle(groupId: "proj-a", selectedGroupId: "proj-a")
        XCTAssertTrue(expansion.isExpanded(groupId: "proj-a", selectedGroupId: "proj-a", isSearching: false))
        XCTAssertTrue(expansion.expandedIds.contains("proj-a"))

        expansion.toggle(groupId: "proj-a", selectedGroupId: "proj-a")
        XCTAssertFalse(expansion.isExpanded(groupId: "proj-a", selectedGroupId: "proj-a", isSearching: false))
        XCTAssertFalse(expansion.expandedIds.contains("proj-a"))

        expansion.revealGroupForSelection("proj-a")
        XCTAssertFalse(expansion.isExpanded(groupId: "proj-a", selectedGroupId: "proj-a", isSearching: false))

        XCTAssertTrue(expansion.isExpanded(groupId: "proj-a", selectedGroupId: nil, isSearching: true))
        XCTAssertEqual(sidebarSessionRowLeadingPadding, 16)
    }

    @MainActor
    func testSidebarWaitingPermissionCountAndGroupLookup() {
        let waiting = ThreadItem(
            id: "w1",
            title: "Permission Request",
            provider: .agy,
            cwd: "/tmp/a",
            createdAt: "2026-11-27T00:00:00.000Z",
            updatedAt: "2026-11-27T00:00:00.000Z",
            status: .waitingPermission
        )
        let waiting2 = ThreadItem(
            id: "w2",
            title: "Another request",
            provider: .codex,
            cwd: "/tmp/a",
            createdAt: "2026-11-27T00:00:00.000Z",
            updatedAt: "2026-11-27T00:00:00.000Z",
            status: .waitingPermission
        )
        let idle = ThreadItem(
            id: "i1",
            title: "Waiting",
            provider: .codex,
            cwd: "/tmp/a",
            createdAt: "2026-11-27T00:00:00.000Z",
            updatedAt: "2026-11-27T00:00:00.000Z",
            status: .idle
        )
        XCTAssertEqual(sidebarWaitingPermissionCount(in: [idle]), 0)
        XCTAssertEqual(sidebarWaitingPermissionCount(in: [waiting, idle]), 1)
        XCTAssertEqual(sidebarWaitingPermissionCount(in: [waiting, waiting2, idle]), 2)
        var ended = idle
        ended.status = .needsPermission
        XCTAssertEqual(sidebarWaitingPermissionCount(in: [waiting, ended]), 1)

        var remote = waiting
        remote.readOnly = true
        XCTAssertNil(remote.desktopStatus)
        XCTAssertEqual(waiting.desktopStatus, .run(.waitingPermission))
        var remoteRunning = remote
        remoteRunning.status = .running
        XCTAssertNil(remoteRunning.desktopStatus)
        XCTAssertEqual(remoteRunning.status, .running)
        var runs = [idle, waiting2]
        for index in runs.indices {
            runs[index].id = "run-\(index)"
            runs[index].status = .running
        }
        let badges = HiddenSessionBadges(threads: runs + [remote, ended], isUnread: { $0.id == remote.id }, language: .english)
        XCTAssertEqual([badges.running, badges.waiting, badges.ended, badges.unread], [2, 1, 1, 1])
        let expanded = HiddenSessionBadges(threads: [], isUnread: { _ in true }, language: .english)
        XCTAssertEqual([expanded.running, expanded.waiting, expanded.ended, expanded.unread], [0, 0, 0, 0])

        var newer = idle
        newer.id = "newer"
        var hidden = idle
        hidden.id = "hidden"
        XCTAssertEqual(
            sidebarPreviewThreads([newer, idle, hidden, waiting, waiting2], selectedId: hidden.id).map(\.id),
            [newer.id, idle.id, hidden.id, waiting.id, waiting2.id]
        )
        XCTAssertEqual(
            sidebarPreviewThreads([newer, idle, hidden, waiting, waiting2], selectedId: nil).map(\.id),
            [newer.id, idle.id, waiting.id, waiting2.id]
        )

        let groups = [
            (id: "proj-a", threadIds: ["w1", "i1"]),
            (id: "proj-b", threadIds: ["w2"]),
        ]
        XCTAssertEqual(sidebarGroupId(containingThreadId: "w2", in: groups), "proj-b")
        XCTAssertEqual(sidebarGroupId(containingThreadId: "i1", in: groups), "proj-a")
        XCTAssertNil(sidebarGroupId(containingThreadId: "missing", in: groups))
        XCTAssertNil(sidebarGroupId(containingThreadId: nil, in: groups))
    }

    func testThreadCompletionTrackerDetectsTerminalTransitionsOnce() {
        func makeThread(
            id: String,
            status: ThreadStatus,
            readOnly: Bool = false,
            archivedAt: String? = nil,
            updatedAt: String = "2026-11-28T07:00:00.000Z"
        ) -> ThreadItem {
            ThreadItem(
                id: id,
                title: "Thread \(id)",
                provider: .codex,
                cwd: "/tmp/shiori",
                createdAt: "2026-11-28T07:00:00.000Z",
                updatedAt: updatedAt,
                status: status,
                archivedAt: archivedAt,
                readOnly: readOnly
            )
        }

        var tracker = ThreadCompletionTracker()

        // Skip notifications for existing threads on initial load.
        XCTAssertTrue(tracker.ingestList([
            makeThread(id: "t-run", status: .running),
            makeThread(id: "t-wait", status: .waitingPermission),
            makeThread(id: "t-stop", status: .running),
            makeThread(id: "t-idle", status: .idle),
            makeThread(id: "t-ro", status: .running, readOnly: true),
        ]).isEmpty)

        // Avoid duplicate notifications when the detail poll detects completion before the list poll.
        let detailFinished = tracker.ingestThread(makeThread(id: "t-run", status: .idle, updatedAt: "2026-11-28T07:01:00.000Z"))
        XCTAssertEqual(detailFinished?.id, "t-run")

        // Notify when pending approval ends in error. Skip stopped and read-only threads.
        let listFinished = tracker.ingestList([
            makeThread(id: "t-run", status: .idle, updatedAt: "2026-11-28T07:01:00.000Z"),
            makeThread(id: "t-wait", status: .error, updatedAt: "2026-11-28T07:01:05.000Z"),
            makeThread(id: "t-stop", status: .stopped, updatedAt: "2026-11-28T07:01:05.000Z"),
            makeThread(id: "t-idle", status: .idle),
            makeThread(id: "t-ro", status: .idle, readOnly: true),
        ])
        XCTAssertEqual(listFinished.map(\.id), ["t-wait"])

        // Skip notifications for repeated states.
        XCTAssertTrue(tracker.ingestList([
            makeThread(id: "t-run", status: .idle, updatedAt: "2026-11-28T07:01:00.000Z"),
            makeThread(id: "t-wait", status: .error, updatedAt: "2026-11-28T07:01:05.000Z"),
        ]).isEmpty)

        // Record .running at submission so the next list update detects even an immediate .idle.
        XCTAssertNil(tracker.ingestThread(makeThread(id: "t-fast", status: .running)))
        let fastFinished = tracker.ingestList([
            makeThread(id: "t-fast", status: .idle, updatedAt: "2026-11-28T07:02:00.000Z"),
        ])
        XCTAssertEqual(fastFinished.map(\.id), ["t-fast"])
    }

    func testPermissionTransitionIsNotifiedOnceAcrossPolling() {
        func thread(_ status: ThreadStatus) -> ThreadItem {
            ThreadItem(id: "permission", title: "test", provider: .codex, cwd: "/tmp",
                       createdAt: "2026-11-28T07:00:00.000Z", updatedAt: "2026-11-28T07:00:00.000Z", status: status)
        }
        var tracker = ThreadCompletionTracker()
        XCTAssertTrue(tracker.ingestList([thread(.running)]).isEmpty)
        XCTAssertEqual(tracker.ingestThread(thread(.waitingPermission))?.id, "permission")
        XCTAssertTrue(tracker.ingestList([thread(.waitingPermission)]).isEmpty)
        XCTAssertNil(tracker.ingestThread(thread(.running)))
        XCTAssertEqual(tracker.ingestList([thread(.waitingPermission)]).count, 1)
        XCTAssertNil(tracker.ingestThread(thread(.running)))
        XCTAssertEqual(tracker.ingestThread(thread(.needsPermission))?.status, .needsPermission)
        XCTAssertTrue(tracker.ingestList([thread(.needsPermission)]).isEmpty)
    }

    func testThreadCompletionNotificationContentFormatsIdleAndError() {
        let completed = ThreadItem(
            id: "t1",
            title: "Implement notifications",
            provider: .agy,
            cwd: "/Users/example/apps/shiori",
            createdAt: "2026-11-28T07:00:00.000Z",
            updatedAt: "2026-11-28T07:05:00.000Z",
            status: .idle,
            turns: [
                TurnItem(
                    id: "turn1",
                    prompt: "Show a notification",
                    sentAt: "2026-11-28T07:00:00.000Z",
                    events: [AgentEventItem(type: "text", text: "Completion notifications are now available.")],
                    status: "completed"
                )
            ],
            project: ProjectRef(id: "p1", name: "shiori")
        )
        let idlePayload = threadCompletionNotificationContent(for: completed)
        XCTAssertEqual(idlePayload.identifier, "thread-finished-t1-2026-11-28T07:05:00.000Z")
        XCTAssertEqual(idlePayload.title, String(format: UIString.storeTaskCompleted.text(UILanguage.stored()), "agy"))
        XCTAssertEqual(idlePayload.subtitle, "Implement notifications")
        XCTAssertEqual(idlePayload.body, "Completion notifications are now available.")

        let summaryOnly = ThreadItem(
            id: "t2",
            title: "Check the build",
            provider: .codex,
            cwd: "/Users/example/apps/shiori",
            createdAt: "2026-11-28T07:00:00.000Z",
            updatedAt: "2026-11-28T07:06:00.000Z",
            status: .error,
            turns: [],
            project: ProjectRef(id: "p1", name: "shiori")
        )
        let errorPayload = threadCompletionNotificationContent(for: summaryOnly)
        XCTAssertEqual(errorPayload.title, String(format: UIString.storeTaskFailed.text(UILanguage.stored()), "codex"))
        XCTAssertEqual(errorPayload.subtitle, "Check the build")
        XCTAssertEqual(errorPayload.body, "shiori")
    }

    func testSkillInvocationAndTriggerDetection() {
        XCTAssertEqual(skillInvocationText(name: "project-commit", provider: .codex), "/project-commit")
        XCTAssertEqual(skillInvocationText(name: "project-commit", provider: .pi), "/skill:project-commit")
        XCTAssertEqual(skillInvocationText(name: "project-commit", provider: .claude), "/project-commit")
        XCTAssertEqual(skillInvocationText(name: "project-commit", provider: .cursor), "/project-commit")
        XCTAssertEqual(skillInvocationText(name: "project-commit", provider: .agy), "/project-commit")

        // Detect a slash trigger at the start.
        let m1 = detectSkillTrigger(in: "/com", cursorUTF16: 4, provider: .claude)
        XCTAssertEqual(m1, SkillTriggerMatch(range: NSRange(location: 0, length: 4), query: "com", trigger: "/"))

        // Detect both dollar and slash triggers for Codex.
        let m2 = detectSkillTrigger(in: "\u{4F9D}\u{983C} $rev", cursorUTF16: 7, provider: .codex)
        XCTAssertEqual(m2, SkillTriggerMatch(range: NSRange(location: 3, length: 4), query: "rev", trigger: "$"))
        XCTAssertNil(detectSkillTrigger(in: "\u{4F9D}\u{983C} $rev", cursorUTF16: 7, provider: .claude))

        // Strip pi's /skill: prefix from the query.
        let m3 = detectSkillTrigger(in: "/skill:rev", cursorUTF16: 10, provider: .pi)
        XCTAssertEqual(m3, SkillTriggerMatch(range: NSRange(location: 0, length: 10), query: "rev", trigger: "/"))

        // Ignore slashes inside URLs and paths.
        XCTAssertNil(detectSkillTrigger(in: "https://example.com/foo", cursorUTF16: 23, provider: .claude))
        XCTAssertNil(detectSkillTrigger(in: "/foo/bar", cursorUTF16: 8, provider: .claude))

        // Rank name prefixes before name substrings, then match descriptions.
        let skills = [
            SkillOption(name: "z-helper", description: "commit helper", source: "user"),
            SkillOption(name: "project-commit", description: "git workflow", source: "user"),
            SkillOption(name: "commit-check", description: "lint", source: "project"),
        ]
        let filtered = filterSkillOptions(skills, query: "commit")
        XCTAssertEqual(filtered.map(\.name), ["commit-check", "project-commit", "z-helper"])

        // Replace the selection with slash syntax and a trailing space.
        let match = try! XCTUnwrap(detectSkillTrigger(in: "\u{4FEE}\u{6B63}\u{3057}\u{3066} /com", cursorUTF16: 9, provider: .codex))
        let appliedCodex = applySkillSelection(skills[1], match: match, in: "\u{4FEE}\u{6B63}\u{3057}\u{3066} /com", provider: .codex)
        XCTAssertEqual(appliedCodex.text, "\u{4FEE}\u{6B63}\u{3057}\u{3066} /project-commit ")
        XCTAssertEqual(appliedCodex.cursorUTF16, ("\u{4FEE}\u{6B63}\u{3057}\u{3066} /project-commit " as NSString).length)

        let piMatch = try! XCTUnwrap(detectSkillTrigger(in: "/com", cursorUTF16: 4, provider: .pi))
        let appliedPi = applySkillSelection(skills[1], match: piMatch, in: "/com \u{3088}\u{308D}\u{3057}\u{304F}", provider: .pi)
        XCTAssertEqual(appliedPi.text, "/skill:project-commit \u{3088}\u{308D}\u{3057}\u{304F}")
        XCTAssertEqual(appliedPi.cursorUTF16, ("/skill:project-commit" as NSString).length)
    }

    func testErrorKindDecodingLegacyFallbackAndNotification() throws {
        // Decode structured errors with a kind, message, and reset time.
        let structuredJSON = """
        {
          "id": "err-1", "title": "Codex run", "provider": "codex",
          "updatedAt": "2026-11-28T10:00:00.000Z", "status": "error",
          "errorKind": "usage_limit",
          "error": "You've hit your usage limit. Try again at 2026-11-29T03:00:00Z.",
          "errorResetAt": "2026-11-29T03:00:00Z"
        }
        """.data(using: .utf8)!
        let thread = try JSONDecoder().decode(ThreadItem.self, from: structuredJSON)
        XCTAssertEqual(thread.errorKind, .usageLimit)
        XCTAssertEqual(thread.resolvedErrorKind, .usageLimit)
        XCTAssertEqual(thread.resolvedErrorResetAt, "2026-11-29T03:00:00Z")
        XCTAssertEqual(thread.resolvedErrorKind?.label, UIString.errorUsage.text(UILanguage.stored()))

        let notif = threadCompletionNotificationContent(for: thread)
        XCTAssertEqual(notif.title, String(format: UIString.storeNotificationError.text(UILanguage.stored()), UIString.errorUsage.text(UILanguage.stored()), "codex"))
        XCTAssertTrue(notif.body.contains("usage limit"))

        // Treat a legacy error without a kind as unknown.
        let legacyJSON = """
        {
          "id": "err-old", "title": "Legacy error", "provider": "codex",
          "updatedAt": "2026-11-28T10:00:00.000Z", "status": "error"
        }
        """.data(using: .utf8)!
        let legacy = try JSONDecoder().decode(ThreadItem.self, from: legacyJSON)
        XCTAssertNil(legacy.errorKind)
        XCTAssertEqual(legacy.resolvedErrorKind, .unknown)

        // Decode unrecognized errorKind strings as unknown.
        let futureJSON = """
        {
          "id": "err-future", "title": "Future error kind", "provider": "claude",
          "updatedAt": "2026-11-28T10:00:00.000Z", "status": "error",
          "errorKind": "some_future_kind"
        }
        """.data(using: .utf8)!
        let future = try JSONDecoder().decode(ThreadItem.self, from: futureJSON)
        XCTAssertEqual(future.errorKind, .unknown)
    }

    @MainActor
    func testLongErrorBannerDoesNotInflateWindowMinimumHeight() {
        let store = AppStore()
        store.isBooting = false
        let longError = String(repeating: "You've hit your usage limit. Upgrade to Pro or try again later. ", count: 10)
        let thread = ThreadItem(
            id: "err-long",
            title: "Failed thread",
            provider: .codex,
            cwd: "/tmp",
            createdAt: "2026-11-28T10:00:00.000Z",
            updatedAt: "2026-11-28T10:00:00.000Z",
            status: .error,
            errorKind: .usageLimit,
            error: longError
        )
        store.threads = [thread]
        store.selectedThreadId = thread.id
        store.selectedThread = thread

        let hosting = NSHostingController(rootView: ContentView(store: store))
        let window = NSWindow(contentViewController: hosting)
        window.setContentSize(NSSize(width: 1200, height: 800))
        window.layoutIfNeeded()
        RunLoop.main.run(until: Date().addingTimeInterval(0.1))
        window.layoutIfNeeded()
        func findSplitViews(_ view: NSView) -> [NSSplitView] {
            var res: [NSSplitView] = []
            if let sv = view as? NSSplitView { res.append(sv) }
            for sub in view.subviews { res.append(contentsOf: findSplitViews(sub)) }
            return res
        }
        let splitViews = findSplitViews(hosting.view)
        XCTAssertFalse(splitViews.isEmpty)
        for sv in splitViews {
            for sub in sv.subviews {
                XCTAssertLessThan(sub.frame.height, 1000, "NSSplitView subview height inflated: \(sub.frame)")
            }
        }
        XCTAssertLessThan(window.contentMinSize.height, 1000, "The error banner should not increase the window's minimum height: contentMinSize=\(window.contentMinSize) frame=\(window.frame)")
        XCTAssertLessThan(window.frame.height, 1000, "The error banner should not increase the window height: frame=\(window.frame)")
    }
    func testDisabledProviderContracts() {
        // All providers are enabled by default.
        XCTAssertEqual(ProviderKind.disabled, [])
        for provider in ProviderKind.allCases {
            XCTAssertFalse(provider.isDisabled, "\(provider) must stay enabled by default")
        }
        XCTAssertEqual(ProviderKind.enabledDefault(nil), .codex)
        XCTAssertEqual(ProviderKind.enabledDefault(.agy), .agy)
        // Include agy as a handoff destination. Only an agy parent cannot create a memo.
        XCTAssertTrue(handoffSheetConfig(parentProvider: .codex).childProviders.contains(.agy))
        XCTAssertFalse(handoffSheetConfig(parentProvider: .agy).childProviders.contains(.agy))
        // Exclude disabled providers from the default and handoff choices.
        let previous = ProviderKind.disabled
        ProviderKind.disabled = [.agy]
        defer { ProviderKind.disabled = previous }
        XCTAssertTrue(ProviderKind.agy.isDisabled)
        for provider in [ProviderKind.codex, .pi, .claude, .cursor] {
            XCTAssertFalse(provider.isDisabled, "\(provider) must stay enabled")
        }
        XCTAssertEqual(ProviderKind.enabledDefault(nil), .codex)
        XCTAssertEqual(ProviderKind.enabledDefault(.agy), .codex)
        XCTAssertEqual(ProviderKind.enabledDefault(.pi), .pi)
        XCTAssertFalse(handoffSheetConfig(parentProvider: .codex).childProviders.contains(.agy))
        let agyParent = handoffSheetConfig(parentProvider: .agy)
        XCTAssertFalse(agyParent.childProviders.contains(.agy))
        XCTAssertFalse(agyParent.memoEnabled)
    }

    func testNeedsPermissionIsTerminalAndReadable() throws {
        let status = try JSONDecoder().decode(ThreadStatus.self, from: Data("\"needs_permission\"".utf8))
        XCTAssertEqual(status, .needsPermission)
        XCTAssertEqual(status.label, UIString.statusNeedsPermission.text(UILanguage.stored()))
        XCTAssertFalse(status.isActive)
        XCTAssertEqual(SessionStatus.run(status).symbol, "hand.raised.slash.fill")
    }

    func testSessionStatusPrecedenceAndCompletion() {
        var session = ThreadItem(id: "s", title: "Example", provider: .codex, cwd: "/tmp",
                                 createdAt: "", updatedAt: "", status: .idle)
        let cases: [(ThreadStatus, String)] = [
            (.draft, "pencil"), (.running, "arrow.triangle.2.circlepath"), (.idle, "circle"),
            (.waitingPermission, "hand.raised.fill"), (.needsPermission, "hand.raised.slash.fill"),
            (.error, "exclamationmark.circle.fill"), (.stopped, "stop.circle"),
        ]
        for (status, symbol) in cases {
            session.status = status
            XCTAssertEqual(session.displayStatus.symbol, symbol)
            XCTAssertNotNil(NSImage(systemSymbolName: symbol, accessibilityDescription: nil))
        }
        session.status = .idle
        session.lastTurnStatus = "completed"
        XCTAssertEqual(session.displayStatus.symbol, "checkmark")
        XCTAssertEqual(session.displayStatus.label(.japanese), "完了")
        session.turns = [TurnItem(id: "1", prompt: "", sentAt: "", events: [], status: "stopped")]
        XCTAssertEqual(session.displayStatus, .run(.idle))
        session.turns[0].status = "completed"
        XCTAssertEqual(session.displayStatus, .completed)
        session.status = .stopped
        XCTAssertEqual(session.displayStatus, .run(.stopped))
        session.crashRecovery = CrashRecoveryInfo(originTurnId: "1", interruptedTurnId: "1",
            status: "manual_required", attempts: 1, maxAttempts: 1, updatedAt: "")
        XCTAssertEqual(session.displayStatus, .manualRecovery)
        session.crashRecovery?.reason = "approval_outcome_unknown"
        XCTAssertEqual(session.displayStatus, .outcomeUnknown)
        XCTAssertFalse(session.needsManualCrashResume)
    }

    func testThreadItemDecodesQueuedMessagesAndCount() throws {
        let json = """
        {
          "id": "th-1",
          "title": "Test",
          "provider": "codex",
          "cwd": "/tmp",
          "createdAt": "2026-12-01T00:00:00Z",
          "updatedAt": "2026-12-01T00:00:00Z",
          "status": "running",
          "turns": [],
          "queuedMessages": [
            {"id": "q-1", "prompt": "Next prompt", "createdAt": "2026-12-01T00:00:01Z"}
          ]
        }
        """
        let item = try JSONDecoder().decode(ThreadItem.self, from: Data(json.utf8))
        XCTAssertNil(item.canSteerQueued)
        XCTAssertTrue(item.allowsQueuedSteer)
        XCTAssertEqual(item.queuedMessages?.count, 1)
        XCTAssertEqual(item.queuedMessages?.first?.prompt, "Next prompt")
        XCTAssertEqual(item.effectiveQueuedCount, 1)

        let listJson = """
        {
          "id": "th-2",
          "title": "List",
          "provider": "claude",
          "cwd": "/tmp",
          "updatedAt": "2026-12-01T00:00:00Z",
          "status": "running",
          "queuedCount": 2
        }
        """
        let listItem = try JSONDecoder().decode(ThreadItem.self, from: Data(listJson.utf8))
        XCTAssertNil(listItem.queuedMessages)
        XCTAssertEqual(listItem.effectiveQueuedCount, 2)

        var external = listItem
        external.executionOwner = "cli"
        XCTAssertFalse(external.allowsQueuedSteer)
        external.canSteerQueued = true
        XCTAssertTrue(external.allowsQueuedSteer)
        external.canSteerQueued = false
        XCTAssertFalse(external.allowsQueuedSteer)
    }

    func testIsCritWaitPollingCommandDetection() {
        // A sleep and cat/tail polling loop counts as waiting when the turn contains a crit connection log.
        XCTAssertTrue(isCritWaitPollingCommand("sleep 600; cat /tmp/crit-mm.out", hasCritConnection: true))
        XCTAssertTrue(isCritWaitPollingCommand("sleep 60 && tail -5 /tmp/crit.out", hasCritConnection: true))
        // A command that references crit also counts as waiting without the connection log.
        XCTAssertTrue(isCritWaitPollingCommand("sleep 600; cat /tmp/crit-mm.out", hasCritConnection: false))
        // Ordinary sleep commands are unrelated to crit.
        XCTAssertFalse(isCritWaitPollingCommand("sleep 600; cat /tmp/result.out", hasCritConnection: false))
        XCTAssertFalse(isCritWaitPollingCommand("cat /tmp/crit-mm.out", hasCritConnection: true))
        XCTAssertFalse(isCritWaitPollingCommand("", hasCritConnection: true))
    }

    func testCritWaitConnectionURLAndSessionID() {
        let output = JSONValue.string("Connected to crit daemon at http://localhost:63519 (session dfd2aaecb7b9)\n")
        XCTAssertEqual(critWaitConnectionURL(from: output), URL(string: "http://localhost:63519"))
        XCTAssertEqual(critWaitSessionID(from: output), "dfd2aaecb7b9")
        XCTAssertNil(critWaitConnectionURL(from: .string("no crit here")))
        XCTAssertNil(critWaitConnectionURL(from: .null))
        XCTAssertNil(critWaitSessionID(from: .null))
    }

    func testRunningActivityDetectsCritPollingLoop() {
        // The crit process is already running in the background, leaving a sleep-and-cat polling loop.
        // The preceding cat output contains only the crit daemon connection log.
        let turn = TurnItem(
            id: "t1",
            prompt: "Review this",
            sentAt: "2026-12-01T10:00:00Z",
            events: [
                AgentEventItem(
                    type: "tool",
                    name: "bash",
                    input: .object(["command": .string("sleep 600; cat /tmp/crit-mm.out")]),
                    output: .string("Connected to crit daemon at http://localhost:63519 (session dfd2aaecb7b9)\n"),
                    status: "completed",
                    startedAt: "2026-12-01T10:00:01Z"
                ),
                AgentEventItem(
                    type: "tool",
                    name: "bash",
                    input: .object(["command": .string("sleep 600; cat /tmp/crit-mm.out")]),
                    output: .null,
                    status: "running",
                    startedAt: "2026-12-01T10:10:01Z"
                ),
            ],
            status: "running"
        )
        let thread = ThreadItem(
            id: "th-poll",
            title: "joinus",
            provider: .pi,
            cwd: "/repo",
            createdAt: "2026-12-01T10:00:00Z",
            updatedAt: "2026-12-01T10:10:01Z",
            status: .running,
            turns: [turn]
        )

        let activity = runningActivity(for: thread)
        XCTAssertEqual(activity?.isWaitingReview, true)
        XCTAssertEqual(activity?.reviewURL, URL(string: "http://localhost:63519"))
    }

    func testCritWaitRecoveryHintForStoppedTurn() {
        let turn = TurnItem(
            id: "t1",
            prompt: "Review this",
            sentAt: "2026-12-01T10:00:00Z",
            events: [
                AgentEventItem(
                    type: "tool",
                    name: "bash",
                    input: .object(["command": .string("crit > /tmp/crit-mm.out 2>&1 &")]),
                    output: .null,
                    status: "completed",
                    startedAt: "2026-12-01T10:00:01Z"
                ),
                AgentEventItem(
                    type: "tool",
                    name: "bash",
                    input: .object(["command": .string("sleep 600; cat /tmp/crit-mm.out")]),
                    output: .string("Connected to crit daemon at http://localhost:63519 (session dfd2aaecb7b9)\n"),
                    status: "completed",
                    startedAt: "2026-12-01T10:00:02Z"
                ),
            ],
            status: "stopped",
            errorKind: .canceled
        )

        let hint = critWaitRecoveryHint(in: turn)
        XCTAssertNotNil(hint)
        XCTAssertTrue(hint?.contains("crit comments --session dfd2aaecb7b9") ?? false)
        XCTAssertTrue(hint?.contains("/tmp/crit-mm.out") ?? false)

        // Hide the message for completed and running turns.
        var completed = turn
        completed.status = "completed"
        XCTAssertNil(critWaitRecoveryHint(in: completed))
        // Hide it for stopped turns unrelated to crit.
        let unrelated = TurnItem(
            id: "t2",
            prompt: "test",
            sentAt: "2026-12-01T10:00:00Z",
            events: [
                AgentEventItem(
                    type: "tool",
                    name: "bash",
                    input: .object(["command": .string("sleep 600; cat /tmp/result.out")]),
                    status: "completed"
                ),
            ],
            status: "stopped"
        )
        XCTAssertNil(critWaitRecoveryHint(in: unrelated))
    }

    func testIsCritReviewCommandDetection() {
        XCTAssertTrue(isCritReviewCommand("crit"))
        XCTAssertTrue(isCritReviewCommand("cd /Users/example/apps/repo && crit 2>&1 | tail -30"))
        XCTAssertTrue(isCritReviewCommand("crit --session abc123"))
        XCTAssertTrue(isCritReviewCommand("/bin/zsh -lc \"cd /repo && crit\""))
        XCTAssertTrue(isCritReviewCommand("FOO=1 /opt/homebrew/bin/crit main"))

        XCTAssertFalse(isCritReviewCommand("crit status"))
        XCTAssertFalse(isCritReviewCommand("crit comment --reply-to 1 ok"))
        XCTAssertFalse(isCritReviewCommand("crit share"))
        XCTAssertFalse(isCritReviewCommand("crit --help"))
        XCTAssertFalse(isCritReviewCommand("echo crit"))
        XCTAssertFalse(isCritReviewCommand("rg crit internal/"))
    }

    func testRunningActivityExtractsCritReviewAndLocalURL() {
        let turn = TurnItem(
            id: "t1",
            prompt: "Review this",
            sentAt: "2026-12-01T10:00:00Z",
            events: [
                AgentEventItem(
                    type: "tool",
                    name: "bash",
                    input: .object(["command": .string("cd /repo && crit 2>&1 | tail -30")]),
                    output: .string("Listening on http://127.0.0.1:63519/ (press Finish Review)"),
                    status: "running",
                    startedAt: "2026-12-01T10:04:27Z"
                ),
            ],
            status: "running"
        )
        let thread = ThreadItem(
            id: "th-run",
            title: "joinus",
            provider: .pi,
            cwd: "/repo",
            createdAt: "2026-12-01T10:00:00Z",
            updatedAt: "2026-12-01T10:04:27Z",
            status: .running,
            turns: [turn]
        )

        let activity = runningActivity(for: thread)
        XCTAssertEqual(activity?.toolName, "bash")
        XCTAssertEqual(activity?.command, "cd /repo && crit 2>&1 | tail -30")
        XCTAssertEqual(activity?.isWaitingReview, true)
        XCTAssertEqual(activity?.reviewURL, URL(string: "http://127.0.0.1:63519/"))
        XCTAssertEqual(activity?.startedAt, parseISO8601Date("2026-12-01T10:04:27Z"))
    }

    func testRunningActivityFallsBackToTurnSentAtAndFormatElapsed() {
        let turn = TurnItem(
            id: "t1",
            prompt: "test",
            sentAt: "2026-12-01T10:00:00Z",
            events: [
                AgentEventItem(
                    type: "tool",
                    name: "command_execution",
                    input: .string("go test ./..."),
                    status: "running"
                ),
            ],
            status: "running"
        )
        let thread = ThreadItem(
            id: "th-run2",
            title: "test",
            provider: .codex,
            cwd: "/repo",
            createdAt: "2026-12-01T10:00:00Z",
            updatedAt: "2026-12-01T10:00:00Z",
            status: .running,
            turns: [turn]
        )

        let activity = runningActivity(for: thread)
        XCTAssertEqual(activity?.toolName, "command_execution")
        XCTAssertEqual(activity?.command, "go test ./...")
        XCTAssertEqual(activity?.isWaitingReview, false)
        XCTAssertNil(activity?.reviewURL)
        XCTAssertEqual(activity?.startedAt, parseISO8601Date("2026-12-01T10:00:00Z"))

        XCTAssertEqual(formatElapsedDuration(9), "9s")
        XCTAssertEqual(formatElapsedDuration(312), "5m 12s")
        XCTAssertEqual(formatElapsedDuration(3665), "1h 01m")
    }

    func testRunningActivityDecodesSidebarSummaryWithoutTurnHistory() throws {
        let data = Data(#"""
            {
              "id":"th-search","title":"Search","provider":"codex","status":"running",
              "updatedAt":"2026-12-01T11:15:00Z","thinkingSince":"2026-12-01T10:00:00Z",
              "runningTools":[
                {"type":"tool","name":"command_execution","input":"/bin/zsh -lc 'find ~ -name report'",
                 "status":"running","startedAt":"2026-12-01T10:00:00Z"},
                {"type":"tool","name":"read_file","input":{"path":"README.md"},
                 "status":"in_progress","startedAt":"2026-12-01T11:14:58Z"}
              ]
            }
            """#.utf8)
        var thread = try JSONDecoder().decode(ThreadItem.self, from: data)
        XCTAssertTrue(thread.turns.isEmpty)
        let scan = try XCTUnwrap(runningActivity(for: thread))
        XCTAssertEqual(scan.displayText, "find ~ -name report")
        let now = try XCTUnwrap(parseISO8601Date(thread.updatedAt))
        XCTAssertEqual(formatElapsedDuration(now.timeIntervalSince(try XCTUnwrap(scan.startedAt))), "1h 15m")

        thread.runningTools?.removeFirst()
        XCTAssertEqual(runningActivity(for: thread)?.detail, "README.md")

        thread.runningTools = nil
        thread.thinkingSince = "2026-12-01T11:14:59Z"
        XCTAssertNil(runningActivity(for: thread))
        XCTAssertEqual(thinkingStartedAt(for: thread), parseISO8601Date("2026-12-01T11:14:59Z"))
    }

    func testOrganizeTurnEventsSplitsSteerSegmentsAndDecodesAttachments() throws {
        let json = """
        [
          {"type": "text", "text": "I will investigate first."},
          {
            "type": "raw",
            "line": "Additional instruction: Add tests too",
            "subtype": "steer",
            "prompt": "Add tests too",
            "sentAt": "2026-12-02T01:02:03.000Z",
            "attachments": "[{\\"text\\":\\"Additional notes\\"}]"
          },
          {"type": "text", "text": "I will add tests too."}
        ]
        """
        let events = try JSONDecoder().decode([AgentEventItem].self, from: Data(json.utf8))
        let organized = organizeTurnEvents(events)

        XCTAssertTrue(organized.otherRaw.isEmpty)
        XCTAssertEqual(organized.messages.compactMap(\.text), ["I will investigate first.", "I will add tests too."])
        XCTAssertEqual(organized.segments.count, 2)
        XCTAssertNil(organized.segments[0].steer)
        XCTAssertEqual(organized.segments[0].messages.compactMap(\.text), ["I will investigate first."])
        XCTAssertEqual(organized.segments[1].steer?.prompt, "Add tests too")
        XCTAssertEqual(organized.segments[1].steer?.sentAt, "2026-12-02T01:02:03.000Z")
        XCTAssertEqual(organized.segments[1].steer?.attachments?.first?.text, "Additional notes")
        XCTAssertEqual(organized.segments[1].messages.compactMap(\.text), ["I will add tests too."])

        let beforeTurn = TurnItem(id: "t1", prompt: "Start", sentAt: "2026-12-02T01:00:00Z", events: [events[0]], status: "running")
        let afterTurn = TurnItem(id: "t1", prompt: "Start", sentAt: "2026-12-02T01:00:00Z", events: [events[0], events[1]], status: "running")
        XCTAssertNotEqual(turnRenderIdentity(beforeTurn), turnRenderIdentity(afterTurn))
    }

    @MainActor
    func testProviderSwitchWarnsOnlyWhenSessionContextExists() {
        let draftThread = ThreadItem(
            id: "th-draft",
            title: "draft",
            provider: .agy,
            cwd: "/repo",
            createdAt: "2026-12-02T10:00:00Z",
            updatedAt: "2026-12-02T10:00:00Z",
            status: .draft,
            providerSessionId: nil
        )
        let activeSessionThread = ThreadItem(
            id: "th-session",
            title: "session",
            provider: .agy,
            cwd: "/repo",
            createdAt: "2026-12-02T10:00:00Z",
            updatedAt: "2026-12-02T10:05:00Z",
            status: .idle,
            providerSessionId: "ses-agy-123",
            turns: [TurnItem(id: "t1", prompt: "hi", sentAt: "2026-12-02T10:00:00Z", events: [], status: "completed")]
        )

        XCTAssertFalse(needsProviderSwitchWarning(thread: draftThread, from: .agy, to: .codex))
        XCTAssertFalse(needsProviderSwitchWarning(thread: activeSessionThread, from: .agy, to: .agy))
        XCTAssertTrue(needsProviderSwitchWarning(thread: activeSessionThread, from: .agy, to: .codex))

        // 1. Apply the change immediately for a draft without a session.
        let store = AppStore()
        store.selectedThreadId = draftThread.id
        store.selectedThread = draftThread
        store.draftProvider = .agy
        store.requestProviderChange(to: .codex)
        XCTAssertNil(store.pendingConfirmation)
        XCTAssertEqual(store.draftProvider, .codex)

        // 2. Ask for confirmation during a session and preserve the selection if canceled.
        store.selectedThreadId = activeSessionThread.id
        store.selectedThread = activeSessionThread
        store.draftProvider = .agy
        store.requestProviderChange(to: .codex)
        XCTAssertEqual(
            store.pendingConfirmation,
            .switchProvider(threadId: activeSessionThread.id, from: .agy, to: .codex)
        )
        XCTAssertEqual(store.draftProvider, .agy)

        store.pendingConfirmation = nil
        XCTAssertEqual(store.draftProvider, .agy)

        // 3. Apply the entire selection only once confirmed.
        let choice = LastModelSettings(provider: .codex, model: "model-b", effort: .medium, fast: true)
        store.requestProviderChange(to: .codex, choice: choice)
        XCTAssertNotEqual(store.draftModel, "model-b")
        store.confirmPendingAction()
        XCTAssertEqual(store.draftModel, "model-b")
        XCTAssertEqual(store.draftEffort, .medium)
        XCTAssertTrue(store.draftFast)
        XCTAssertNil(store.pendingConfirmation)
        XCTAssertEqual(store.draftProvider, .codex)

        // 4. Keep the other thread's settings if the selection changes while confirmation is pending.
        store.selectedThreadId = activeSessionThread.id
        store.selectedThread = activeSessionThread
        store.draftProvider = .agy
        store.requestProviderChange(to: .codex)
        store.selectedThreadId = draftThread.id
        store.selectedThread = draftThread
        store.draftProvider = .pi
        store.confirmPendingAction()
        XCTAssertNil(store.pendingConfirmation)
        XCTAssertEqual(store.draftProvider, .pi)
    }

    func testSidebarRunningCount() {
        func makeThread(id: String, status: ThreadStatus) -> ThreadItem {
            ThreadItem(
                id: id, title: id, provider: .codex, cwd: "/tmp/a",
                createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-02T00:00:00Z", status: status
            )
        }
        XCTAssertEqual(sidebarRunningCount(in: [makeThread(id: "i1", status: .idle)]), 0)
        XCTAssertEqual(sidebarRunningCount(in: [makeThread(id: "w1", status: .waitingPermission)]), 0)
        XCTAssertEqual(sidebarRunningCount(in: [makeThread(id: "r1", status: .running), makeThread(id: "i1", status: .idle)]), 1)
        XCTAssertEqual(sidebarRunningCount(in: [makeThread(id: "r1", status: .running), makeThread(id: "r2", status: .running)]), 2)
    }

    func testDefaultEffortLevelAndAgyDefaultHigh() {
        XCTAssertEqual(defaultEffortLevel(in: [.low, .medium, .high, .xhigh]), .high)
        XCTAssertEqual(defaultEffortLevel(in: [.low, .medium]), .medium)
        XCTAssertEqual(defaultEffortLevel(in: [.low]), .low)
        XCTAssertNil(defaultEffortLevel(in: []))

        let agyOptions = [
            ModelOption(id: "gemini-4-neon-low", label: "Gemini 4 Neon (Low)"),
            ModelOption(id: "gemini-4-neon-medium", label: "Gemini 4 Neon (Medium)"),
            ModelOption(id: "gemini-4-neon-high", label: "Gemini 4 Neon (High)"),
        ]
        let families = groupModelVariants(agyOptions)
        XCTAssertEqual(families.first?.defaultModelId, "gemini-4-neon-high")
        let decomposed = decomposeModelVariant(modelId: "gemini-4-neon", options: agyOptions)
        XCTAssertEqual(decomposed.baseId, "gemini-4-neon")
        XCTAssertEqual(decomposed.effort, .high)
        XCTAssertEqual(resolveModelVariant(baseId: "gemini-4-neon", effort: nil, options: agyOptions), "gemini-4-neon-high")
    }

    @MainActor
    func testLastModelSettingsInheritanceAndPersistence() {
        let catalog = ModelCatalog(
            codex: [
                ModelOption(id: "gpt-5.4", label: "GPT-5.4"),
                ModelOption(id: "gpt-6.1-sol", label: "GPT-6.1 Sol", efforts: [.low, .xhigh]),
            ],
            pi: [ModelOption(id: "opencode-go/glm-5.3", label: "GLM 5.3")],
            agy: [
                ModelOption(id: "gemini-4-neon-low", label: "Gemini 4 Neon (Low)"),
                ModelOption(id: "gemini-4-neon-medium", label: "Gemini 4 Neon (Medium)"),
                ModelOption(id: "gemini-4-neon-high", label: "Gemini 4 Neon (High)"),
            ],
            claude: [ModelOption(id: "opus", label: "Opus", efforts: [.low, .medium, .high]), ModelOption(id: "sonnet", label: "Sonnet")],
            cursor: [ModelOption(id: "auto", label: "Auto")]
        )

        // 1. Default to High reasoning and inherit permissions when no preferences have been saved.
        let initial = resolveNewSessionSettings(last: nil, catalog: catalog, recentModels: { _ in [] })
        XCTAssertEqual(initial.provider, .agy)
        XCTAssertEqual(initial.editorModel, "gemini-4-neon")
        XCTAssertEqual(initial.editorEffort, .high)
        XCTAssertEqual(initial.wireModel, "gemini-4-neon-high")
        XCTAssertEqual(initial.permissionMode, .inherit)

        // 2. Reuse the most recently selected model and permission mode.
        let lastCodex = LastModelSettings(
            provider: .codex,
            model: "gpt-6.1-sol",
            effort: .xhigh,
            hasExplicitEffort: true,
            fast: true,
            permissionMode: .sandboxWorkspaceWrite
        )
        let inherited = resolveNewSessionSettings(last: lastCodex, catalog: catalog, recentModels: { _ in [] })
        XCTAssertEqual(inherited.provider, .codex)
        XCTAssertEqual(inherited.editorModel, "gpt-6.1-sol")
        XCTAssertEqual(inherited.editorEffort, .xhigh)
        XCTAssertTrue(inherited.fast)
        XCTAssertEqual(inherited.wireModel, "gpt-6.1-sol")
        XCTAssertEqual(inherited.wireEffort, .xhigh)
        XCTAssertEqual(inherited.permissionMode, .sandboxWorkspaceWrite)

        let lastAgyInherit = LastModelSettings(
            provider: .agy,
            model: "gemini-4-neon",
            effort: .high,
            hasExplicitEffort: true,
            fast: false,
            permissionMode: .inherit
        )
        let inheritedAgy = resolveNewSessionSettings(last: lastAgyInherit, catalog: catalog, recentModels: { _ in [] })
        XCTAssertEqual(inheritedAgy.permissionMode, .inherit)

        // Decode legacy ProjectItem JSON with keys such as defaultProvider.
        let legacyProjectJSON = Data(#"{"id":"p1","name":"proj","cwd":"/tmp/proj","defaultProvider":"agy","defaultModel":"gemini-4-neon-low","defaultEffort":"low","defaultFast":true,"defaultPermissionMode":"agy_plan","createdAt":"2026-01-01T00:00:00.000Z"}"#.utf8)
        let decodedLegacyProject = try? JSONDecoder().decode(ProjectItem.self, from: legacyProjectJSON)
        XCTAssertEqual(decodedLegacyProject?.id, "p1")
        XCTAssertEqual(decodedLegacyProject?.name, "proj")
        XCTAssertEqual(decodedLegacyProject?.cwd, "/tmp/proj")

        // Decode legacy JSON without a permissionMode key.
        let legacyJSON = Data(#"{"provider":"claude","model":"sonnet","effort":"high","hasExplicitEffort":true,"fast":false}"#.utf8)
        let decodedLegacy = try? JSONDecoder().decode(LastModelSettings.self, from: legacyJSON)
        XCTAssertEqual(decodedLegacy?.provider, .claude)
        XCTAssertNil(decodedLegacy?.permissionMode)

        // Map permissions when changing providers.
        XCTAssertEqual(
            PermissionMode.translatedForProviderSwitch(stored: .sandboxReadOnly, from: .codex, to: .agy),
            .agyPlan
        )
        XCTAssertEqual(
            PermissionMode.translatedForProviderSwitch(stored: .allowAll, from: .agy, to: .codex),
            .inherit
        )
        XCTAssertEqual(
            PermissionMode.translatedForProviderSwitch(stored: .allowAll, from: .agy, to: .agy),
            .allowAll
        )

        // Check default permissions by provider.
        let configuredDefaults: [ProviderKind: PermissionMode] = [.agy: .allowAll, .codex: .sandboxDangerFullAccess]
        XCTAssertEqual(PermissionMode.defaultMode(for: .agy, defaults: configuredDefaults), .allowAll)
        XCTAssertEqual(PermissionMode.defaultMode(for: .codex, defaults: configuredDefaults), .inherit)
        XCTAssertEqual(
            PermissionMode.translatedForProviderSwitch(stored: .inherit, from: .codex, to: .agy, defaults: configuredDefaults),
            .allowAll
        )
        XCTAssertEqual(
            PermissionMode.translatedForProviderSwitch(stored: .sandboxReadOnly, from: .codex, to: .agy, defaults: configuredDefaults),
            .agyPlan
        )
        XCTAssertEqual(
            PermissionMode.translatedForProviderSwitch(stored: .inherit, from: .agy, to: .agy, defaults: configuredDefaults),
            .inherit
        )
        XCTAssertFalse(defaultSelectablePermissionModes(for: .agy).contains(.agyTurbo))
        XCTAssertTrue(defaultSelectablePermissionModes(for: .agy).contains(.allowAll))
        XCTAssertFalse(defaultSelectablePermissionModes(for: .codex).contains(.sandboxDangerFullAccess))
        XCTAssertFalse(defaultSelectablePermissionModes(for: .claude).contains(.claudeBypass))
        XCTAssertFalse(defaultSelectablePermissionModes(for: .cursor).contains(.cursorForce))
        let newWithDefaults = resolveNewSessionSettings(
            last: nil,
            catalog: catalog,
            recentModels: { _ in [] },
            defaultPermissionModes: [.agy: .allowAll]
        )
        XCTAssertEqual(newWithDefaults.provider, .agy)
        XCTAssertEqual(newWithDefaults.permissionMode, .allowAll)

        // 3. Persist and restore preferences through AppStore, applying them only to empty drafts.
        let suite = "shiori.tests.lastModel.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        defer { defaults.removePersistentDomain(forName: suite) }

        let store1 = AppStore(defaults: defaults)
        store1.modelCatalog = catalog
        let editingThread = ThreadItem(
            id: "d-edit", title: "Editing", provider: .claude, cwd: "/tmp/proj",
            createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-02T00:00:00Z",
            status: .draft, permissionMode: .inherit,
            draft: DraftPayload(prompt: "", provider: .claude, model: "sonnet", effort: .high)
        )
        store1.selectedThreadId = editingThread.id
        store1.selectedThread = editingThread
        store1.draftProvider = .claude
        store1.draftModel = "sonnet"
        store1.draftEffort = .high
        store1.setPermissionMode(.claudeAcceptEdits)
        // Keep the selected permission mode when the model changes.
        store1.draftModel = "opus"
        store1.recordCurrentEditorModelSettings()

        let store2 = AppStore(defaults: defaults)
        store2.modelCatalog = catalog
        XCTAssertEqual(store2.lastModelSettings?.provider, .claude)
        XCTAssertEqual(store2.lastModelSettings?.model, "opus")
        XCTAssertEqual(store2.lastModelSettings?.effort, .high)
        XCTAssertEqual(store2.lastModelSettings?.permissionMode, .claudeAcceptEdits)

        let emptyDraft = ThreadItem(
            id: "d-empty", title: "\u{7121}\u{984C}\u{306E}\u{4E0B}\u{66F8}\u{304D}", provider: .agy, cwd: "/tmp/proj",
            createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-02T00:00:00Z",
            status: .draft, permissionMode: .inherit,
            draft: DraftPayload(prompt: "", provider: .agy, model: "gemini-4-neon-medium")
        )
        store2.selectedThreadId = emptyDraft.id
        store2.selectedThread = emptyDraft
        store2.draftProvider = .agy
        store2.draftModel = "gemini-4-neon"
        store2.draftEffort = .medium
        store2.applyLastModelSettingsIfEmptyDraft(emptyDraft)
        XCTAssertEqual(store2.draftProvider, .claude)
        XCTAssertEqual(store2.draftModel, "opus")
        XCTAssertEqual(store2.draftEffort, .high)
        XCTAssertEqual(store2.selectedThread?.permissionMode, .claudeAcceptEdits)

        let nonEmptyDraft = ThreadItem(
            id: "d-text", title: "In progress", provider: .codex, cwd: "/tmp/proj",
            createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-02T00:00:00Z",
            status: .draft, permissionMode: .sandboxReadOnly,
            draft: DraftPayload(prompt: "Working", provider: .codex, model: "gpt-5.4")
        )
        store2.selectedThreadId = nonEmptyDraft.id
        store2.selectedThread = nonEmptyDraft
        store2.draftProvider = .codex
        store2.draftModel = "gpt-5.4"
        store2.applyLastModelSettingsIfEmptyDraft(nonEmptyDraft)
        XCTAssertEqual(store2.draftProvider, .codex)
        XCTAssertEqual(store2.draftModel, "gpt-5.4")
        XCTAssertEqual(store2.selectedThread?.permissionMode, .sandboxReadOnly)
    }

    @MainActor
    func testPermissionPopupMessageScrollsAndSelectsEntireText() throws {
        _ = NSApplication.shared
        let message = String(repeating: "xcodebuild -destination platform=macOS \n", count: 20) + "Last line"
        let hosting = NSHostingView(rootView: PermissionMessageView(text: message, pointSize: 13)
            .frame(width: 316, height: 64))
        hosting.frame.size = hosting.fittingSize
        hosting.layoutSubtreeIfNeeded()

        func messageScroll(in view: NSView) -> NSScrollView? {
            if let scroll = view as? NSScrollView { return scroll }
            return view.subviews.lazy.compactMap { messageScroll(in: $0) }.first
        }
        let scroll = try XCTUnwrap(messageScroll(in: hosting))
        let textView = try XCTUnwrap(scroll.documentView as? NSTextView)
        textView.layoutSubtreeIfNeeded()
        XCTAssertTrue(scroll.hasVerticalScroller)
        XCTAssertGreaterThan(textView.frame.height, scroll.contentSize.height)
        XCTAssertFalse(textView.isEditable)
        textView.selectAll(nil)
        XCTAssertEqual(textView.accessibilitySelectedText(), message)
    }

    @MainActor
    func testPermissionPopupExtractionOptionsAndVisibility() {
        let options = [
            PermissionOption(optionId: "allow_always", name: "Always allow", kind: "allow_always"),
            PermissionOption(optionId: "allow_once", name: "Allow once", kind: "allow_once"),
            PermissionOption(optionId: "reject_once", name: "Reject", kind: "reject_once"),
        ]
        XCTAssertEqual(resolveApprovalOption(in: options)?.optionId, "allow_once")
        XCTAssertEqual(resolveRejectionOption(in: options)?.optionId, "reject_once")

        let codexOptions = [
            PermissionOption(optionId: "accept", name: "Allow for this turn", kind: "allow_once"),
            PermissionOption(optionId: "decline", name: "Reject", kind: "reject_once"),
        ]
        XCTAssertEqual(resolveApprovalOption(in: codexOptions)?.optionId, "accept")
        XCTAssertEqual(resolveRejectionOption(in: codexOptions)?.optionId, "decline")

        let turn = TurnItem(
            id: "turn-1",
            prompt: "Run this",
            sentAt: "2026-12-02T00:00:00Z",
            events: [
                AgentEventItem(type: "permission", requestId: "req-done", title: "Already answered", options: options, decision: "allow_once"),
                AgentEventItem(type: "permission", requestId: "req-auto", title: "Auto-approved", options: options, autoApproved: true),
                AgentEventItem(
                    type: "permission", requestId: "req-open", title: "pwd && git status", options: options
                ),
            ],
            status: "running"
        )
        let threadA = ThreadItem(
            id: "th-a", title: "Thread A", provider: .agy, cwd: "/repo",
            createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-02T00:01:00Z",
            status: .waitingPermission, turns: [turn], project: ProjectRef(id: "p1", name: "shiori")
        )
        let extracted = extractPendingPermissionRequests(from: threadA)
        XCTAssertEqual(extracted.count, 1)
        XCTAssertEqual(extracted[0].requestId, "req-open")
        XCTAssertEqual(extracted[0].projectName, "shiori")

        var mixed = threadA
        mixed.turns[0].events += [
            AgentEventItem(type: "permission", requestId: "model", autoApprovedReason: " MODEL "),
            AgentEventItem(type: "permission", requestId: "rule", autoApproved: true, autoApprovedReason: "allowed_list"),
            AgentEventItem(type: "permission", requestId: "second", options: options),
        ]
        XCTAssertEqual(sidebarWaitingPermissionCount(in: [mixed]), 1)
        XCTAssertEqual(extractPendingPermissionRequests(from: mixed).map(\.requestId), ["req-open", "second"])
        mixed.turns[0].events[2].decision = "allow_once"
        XCTAssertEqual(extractPendingPermissionRequests(from: mixed).map(\.requestId), ["second"])
        mixed.readOnly = true
        XCTAssertTrue(extractPendingPermissionRequests(from: mixed).isEmpty)
        mixed.readOnly = false
        mixed.archivedAt = "2026-12-02T01:00:00Z"
        XCTAssertTrue(extractPendingPermissionRequests(from: mixed).isEmpty)
        mixed.archivedAt = nil
        mixed.turns[0].events.removeLast()
        XCTAssertTrue(mixed.turns[0].events.compactMap(\.unansweredPermissionID).isEmpty)
        XCTAssertTrue(extractPendingPermissionRequests(from: mixed).isEmpty)
        mixed.status = .running
        var tracker = ThreadCompletionTracker()
        XCTAssertTrue(tracker.ingestList([mixed]).isEmpty)
        XCTAssertNil(tracker.ingestThread(mixed))
        XCTAssertEqual(mixed.displayStatus, .run(.running))
        XCTAssertEqual(sidebarWaitingPermissionCount(in: [mixed]), 0)

        let secondPopup = PendingPermissionRequest(
            threadId: "th-b", threadTitle: "Thread B", projectName: "shiori",
            provider: .codex, turnId: "turn-2", requestId: "req-open-2",
            title: "Run command", options: codexOptions
        )
        XCTAssertEqual(extracted[0].quickApproval?.optionId, "allow_once")
        var persistent = extracted[0]
        persistent.options.removeAll { $0.kind == "allow_once" }
        XCTAssertNil(persistent.quickApproval)
        persistent.options.append(PermissionOption(optionId: "guess", name: "Allow"))
        XCTAssertEqual(persistent.quickOptions.map(\.optionId), ["reject_once"])
        XCTAssertEqual(extracted[0].quickOptions.map { $0.approvalLabel(.english) }, ["Allow", "Deny"])
        let cancel = PermissionOption(optionId: "opaque", name: "Cancel", kind: "reject_once")
        XCTAssertEqual(cancel.approvalLabel(.english), "Deny")
        XCTAssertEqual(cancel.approvalLabel(.japanese), "拒否")
        let deny = PermissionOption(optionId: "no", name: "Deny", kind: "reject_once")
        let choices = [cancel, deny]
        XCTAssertEqual(choices.map { $0.approvalLabel(.english, among: choices) }, ["Cancel", "Deny"])
        for name in ["Deny once", "Reject once", "Decline"] {
            let option = PermissionOption(optionId: "no", name: name, kind: "reject_once")
            XCTAssertEqual(option.approvalLabel(.english), "Deny")
            XCTAssertEqual(option.approvalLabel(.japanese), "拒否")
        }
        let scoped = PermissionOption(optionId: "scope", name: "Always allow git status", kind: "allow_always")
        XCTAssertEqual(scoped.approvalLabel(.japanese), scoped.name)
        let never = PermissionOption(optionId: "never", name: "Reject always", kind: "reject_always")
        XCTAssertEqual(never.approvalLabel(.english), "Always deny")
        XCTAssertEqual(never.approvalLabel(.japanese), "常に拒否")
        XCTAssertEqual(extracted[0].quickApproval?.approvalLabel(.japanese), "許可")
        XCTAssertEqual(persistent.options.first?.approvalLabel(.english), "Always allow")
        XCTAssertEqual(codexOptions[0].approvalLabel(.english), "Allow for this turn")
        let both = extracted + [secondPopup]

        // Show all undismissed requests, including multiple requests from the active session.
        XCTAssertEqual(visiblePermissionPopups(from: both, dismissedKeys: []).map(\.requestId), ["req-open", "req-open-2"])
        // Exclude only requests that were dismissed.
        XCTAssertEqual(visiblePermissionPopups(from: both, dismissedKeys: [extracted[0].id]).map(\.requestId), ["req-open-2"])

        // Keep the popup until the selected session can show the request inline.
        let store = AppStore()
        store.selectedThreadId = "th-a"
        store.threads = [threadA]
        store.pendingPermissionPopups = both
        XCTAssertEqual(store.visiblePermissionPopups.map(\.requestId), ["req-open", "req-open-2"])
        store.selectedThread = threadA
        XCTAssertEqual(store.visiblePermissionPopups.map(\.requestId), ["req-open-2"])
        XCTAssertTrue(store.canAnswer(extracted[0]))
        store.threads[0].canAnswerPermission = false
        XCTAssertFalse(store.canAnswer(extracted[0]))
        store.threads[0] = threadA
        store.threads[0].currentTurnId = "next"
        XCTAssertTrue(store.inlinePermissionRequests.isEmpty)
        XCTAssertFalse(store.canAnswer(extracted[0]))
        store.threads[0] = threadA
        store.selectedThreadId = nil
        store.dismissPermissionPopup(id: extracted[0].id)
        XCTAssertFalse(store.canAnswer(extracted[0]))
        store.selectedThreadId = threadA.id
        XCTAssertTrue(store.canAnswer(extracted[0]))
        var reused = extracted[0]
        reused.turnId = "next"
        XCTAssertNotEqual(reused.id, extracted[0].id)
        XCTAssertEqual(store.visiblePermissionPopups.map(\.requestId), ["req-open-2"])
    }

    @MainActor
    func testRunningBadgesRenderBlue() throws {
        for view in [AnyView(ProjectRunningBadge(count: 2)), AnyView(RunningThreadBadge())] {
            let renderer = ImageRenderer(content: view.background(.white).frame(width: 90, height: 26))
            let bitmap = NSBitmapImageRep(cgImage: try XCTUnwrap(renderer.cgImage))
            var bluePixels = 0
            for x in 0..<bitmap.pixelsWide {
                for y in 0..<bitmap.pixelsHigh {
                    guard let color = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.deviceRGB) else { continue }
                    if color.blueComponent > 0.7 && color.blueComponent - color.redComponent > 0.3 {
                        bluePixels += 1
                    }
                }
            }
            XCTAssertGreaterThan(bluePixels, 0, "running badge should render prominently in blue")
        }
    }

    func testSidebarProjectPinningOrderPersistenceAndMigration() {
        var pinning = SidebarProjectPinning()
        XCTAssertFalse(pinning.isPinned(groupId: "/tmp/a"))

        // Keep pin order and normalize trailing slashes.
        pinning.toggle(groupId: "/tmp/c/")
        pinning.toggle(groupId: "/tmp/a")
        XCTAssertTrue(pinning.isPinned(groupId: "/tmp/c"))
        XCTAssertTrue(pinning.isPinned(groupId: "/tmp/a/"))
        XCTAssertEqual(pinning.pinnedIds, ["/tmp/c", "/tmp/a"])

        let ordered = pinning.ordered(["/tmp/a", "/tmp/b", "/tmp/c", "/tmp/d"], id: { $0 })
        XCTAssertEqual(ordered, ["/tmp/c", "/tmp/a", "/tmp/b", "/tmp/d"])

        // Keep the pin's position when its working directory changes.
        pinning.migrate(from: "/tmp/c", to: "/tmp/c-moved/")
        XCTAssertEqual(pinning.pinnedIds, ["/tmp/c-moved", "/tmp/a"])
        XCTAssertFalse(pinning.isPinned(groupId: "/tmp/c"))
        XCTAssertTrue(pinning.isPinned(groupId: "/tmp/c-moved"))

        // Merge pins when the destination directory is already pinned.
        pinning.migrate(from: "/tmp/c-moved", to: "/tmp/a")
        XCTAssertEqual(pinning.pinnedIds, ["/tmp/a"])

        // Persist and restore pins through UserDefaults.
        let suite = "shiori.tests.pinning.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        defer { defaults.removePersistentDomain(forName: suite) }

        pinning.toggle(groupId: "/tmp/b")
        pinning.save(to: defaults)
        let loaded = SidebarProjectPinning.load(from: defaults)
        XCTAssertEqual(loaded.pinnedIds, ["/tmp/a", "/tmp/b"])

        var reordered = loaded
        XCTAssertFalse(reordered.move("/tmp/a", onto: "/tmp/missing"))
        XCTAssertFalse(reordered.move("/tmp/a", onto: "/tmp/a/"))
        XCTAssertTrue(reordered.move("/tmp/b/", onto: "/tmp/a"))
        reordered.save(to: defaults)
        XCTAssertEqual(SidebarProjectPinning.load(from: defaults).pinnedIds, ["/tmp/b", "/tmp/a"])
        XCTAssertTrue(reordered.move("/tmp/b", onto: "/tmp/a"))
        XCTAssertEqual(reordered.pinnedIds, ["/tmp/a", "/tmp/b"])

        // Return the project to the end when it is unpinned.
        var mutableLoaded = loaded
        mutableLoaded.toggle(groupId: "/tmp/a/")
        XCTAssertEqual(mutableLoaded.pinnedIds, ["/tmp/b"])

        // Switch the project row icon between pin and unpin.
        XCTAssertNil(sidebarProjectPinButtonIcon(isPinned: false, isHovered: false))
        XCTAssertEqual(sidebarProjectPinButtonIcon(isPinned: false, isHovered: true), "pin")
        XCTAssertEqual(sidebarProjectPinButtonIcon(isPinned: true, isHovered: false), "pin.fill")
        XCTAssertEqual(sidebarProjectPinButtonIcon(isPinned: true, isHovered: true), "pin.slash")
    }

    func testQuotaUrgencyAndFractionalPercent() {
        for amount in [35.0, 15, 10.01] {
            XCTAssertEqual(QuotaReading(amount), .normal(amount))
        }
        XCTAssertEqual(QuotaReading(10), .low(10))
        XCTAssertEqual(QuotaReading(0.01), .low(0.01))
        XCTAssertEqual(QuotaReading(0), .exhausted)
        XCTAssertEqual(quotaRemainingPercentText(0.01), "<1%")
        XCTAssertEqual(quotaRemainingPercentText(0.99), "<1%")
    }

    @MainActor
    func testLowQuotaUsesSelectedModelsActiveWindows() throws {
        let suite = "shiori.tests.lowQuota.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = AppStore(defaults: defaults)
        let now = try XCTUnwrap(parseISO8601Date("2026-12-04T00:00:00Z"))
        let rows = try JSONDecoder().decode([QuotaRow].self, from: Data("""
        [{"tool":"agy","window":"gemini-weekly","remaining":10},
         {"tool":"agy","window":"gemini-5h","remaining":0,"reset":"2026-12-04T00:00:00Z"},
         {"tool":"agy","window":"3p-weekly","remaining":0},
         {"tool":"agy","window":"3p-5h","note":"disabled"},
         {"tool":"codex","window":"weekly","remaining":10.01},
         {"tool":"grokbot","window":"weekly","remaining":0,"note":"stale, bot read"},
         {"tool":"opencode","window":"weekly","remaining":0.01}]
        """.utf8))
        store.recordQuota(rows, fetchedAt: now)

        XCTAssertEqual(QuotaReading(row: rows[1], now: now), .stale)
        XCTAssertEqual(QuotaReading(row: rows[5], now: now), .stale)
        store.draftProvider = .agy
        store.draftModel = "claude-sonnet"
        store.hiddenQuotaTools = ["agy"]
        XCTAssertNil(store.editorQuotaTool)
        XCTAssertEqual(store.editorQuotaReading, .exhausted)
        XCTAssertEqual(store.editorLowQuota, 0)

        XCTAssertEqual(store.remainingQuota(for: .agy, model: "gemini-4-neon", now: now), 10)
        XCTAssertEqual(store.remainingQuota(for: .codex, model: nil, now: now), 10.01)
        XCTAssertEqual(store.lowQuota(for: .agy, model: "gemini-4-neon", now: now), 10)
        XCTAssertEqual(store.lowQuota(for: .agy, model: "claude-sonnet", now: now), 0)
        XCTAssertNil(store.lowQuota(for: .agy, model: nil, now: now))
        XCTAssertNil(store.lowQuota(for: .claude, model: "claude-sonnet", now: now))
        XCTAssertNil(store.lowQuota(for: .codex, model: nil, now: now))
        XCTAssertNil(store.lowQuota(for: .cursor, model: "auto", now: now))
        XCTAssertEqual(store.lowQuota(for: .pi, model: "opencode-go/glm-5.3", now: now), 0.01)
        XCTAssertNil(store.lowQuota(for: .pi, model: "anthropic/claude-sonnet", now: now))
    }

    @MainActor
    func testAppStoreRestoresQuotaAndKeepsPreviousValueOnProviderFailure() throws {
        let suite = "shiori.tests.quota.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }

        let first = Date(timeIntervalSince1970: 100)
        let second = Date(timeIntervalSince1970: 200)
        let decoder = JSONDecoder()
        let initialRows = try decoder.decode([QuotaRow].self, from: Data("""
        [{"tool":"codex","window":"5h","remaining":30},
         {"tool":"opencode","window":"weekly","remaining":50}]
        """.utf8))
        AppStore(defaults: defaults).recordQuota(initialRows, fetchedAt: first)

        let store = AppStore(defaults: defaults)
        XCTAssertEqual(store.quotaSnapshots["codex"]?.rows.first?.remaining, 30)
        XCTAssertEqual(store.quotaSnapshots["codex"]?.fetchedAt, first)

        let updatedRows = try decoder.decode([QuotaRow].self, from: Data("""
        [{"tool":"codex","window":"-","note":"timeout"},
         {"tool":"opencode","window":"weekly","remaining":0}]
        """.utf8))
        store.recordQuota(updatedRows, fetchedAt: second)
        XCTAssertEqual(store.quotaProviderErrors["codex"], "timeout")

        let reopened = AppStore(defaults: defaults)
        XCTAssertEqual(reopened.quotaSnapshots["codex"]?.rows.first?.remaining, 30)
        XCTAssertEqual(reopened.quotaSnapshots["codex"]?.fetchedAt, first)
        XCTAssertEqual(reopened.quotaSnapshots["opencode"]?.rows.first?.remaining, 0)
        XCTAssertEqual(reopened.quotaSnapshots["opencode"]?.fetchedAt, second)

        let third = Date(timeIntervalSince1970: 300)
        let scopedRows = try decoder.decode([QuotaRow].self, from: Data("""
        [{"tool":"codex","window":"5h","remaining":80},
         {"tool":"opencode","window":"weekly","remaining":25}]
        """.utf8))
        store.recordQuota(scopedRows, tool: "opencode", fetchedAt: third)
        XCTAssertEqual(store.quotaProviderErrors["codex"], "timeout")
        XCTAssertEqual(store.quotaSnapshots["codex"]?.rows.first?.remaining, 30)
        XCTAssertEqual(store.quotaSnapshots["codex"]?.fetchedAt, first)
        XCTAssertEqual(store.quotaSnapshots["opencode"]?.rows.first?.remaining, 25)
        XCTAssertEqual(store.quotaSnapshots["opencode"]?.fetchedAt, third)
    }

    @MainActor
    func testAppStoreOrdersAntigravityQuotaRowsOnRecordAndRestore() throws {
        let suite = "shiori.tests.quotaOrder.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }

        let decoder = JSONDecoder()
        let unsorted = try decoder.decode([QuotaRow].self, from: Data("""
        [{"tool":"agy","window":"gemini-weekly","remaining":10},
         {"tool":"agy","window":"3p-5h","remaining":100},
         {"tool":"agy","window":"gemini-5h","remaining":50},
         {"tool":"agy","window":"3p-weekly","remaining":100}]
        """.utf8))

        // Sort correctly when loading a cache saved in the old order.
        let legacySnapshots = ["agy": QuotaSnapshot(rows: unsorted, fetchedAt: Date(timeIntervalSince1970: 100))]
        defaults.set(try JSONEncoder().encode(legacySnapshots), forKey: "shiori.quotaSnapshots.v1")
        let restored = AppStore(defaults: defaults)
        XCTAssertEqual(
            restored.quotaSnapshots["agy"]?.rows.map(\.window),
            ["3p-5h", "3p-weekly", "gemini-5h", "gemini-weekly"]
        )

        // Use the same order when recording quota.
        restored.recordQuota(unsorted, fetchedAt: Date(timeIntervalSince1970: 200))
        XCTAssertEqual(
            restored.quotaSnapshots["agy"]?.rows.map(\.window),
            ["3p-5h", "3p-weekly", "gemini-5h", "gemini-weekly"]
        )
    }

    func testComposerQuotaResetUsesPickerLanguage() throws {
        let reset = try XCTUnwrap(Calendar(identifier: .gregorian).date(from:
            DateComponents(year: 2026, month: 12, day: 30, hour: 12, minute: 12)))
        let now = reset.addingTimeInterval(-843 * 60)
        XCTAssertEqual(composerQuotaReset(reset, now: now, language: .japanese), "12/30 12:12（14時間3分後）")
        XCTAssertTrue(composerQuotaReset(reset, now: now, language: .english).hasSuffix(" (in 14h 3m)"))
    }

    func testQuotaRemainingTimeTextAndPercent() throws {
        let now = try XCTUnwrap(parseISO8601Date("2030-01-01T00:00:00Z"))
        let inDays = try XCTUnwrap(parseISO8601Date("2030-01-05T12:00:00Z"))
        let inHours = try XCTUnwrap(parseISO8601Date("2030-01-01T01:30:00Z"))
        let inMinutes = try XCTUnwrap(parseISO8601Date("2030-01-01T00:30:00Z"))
        let past = try XCTUnwrap(parseISO8601Date("2029-12-31T23:30:00Z"))

        XCTAssertEqual(quotaRemainingTimeText(until: inDays, now: now), String(format: UIString.tailInDaysHours.text(UILanguage.stored()), Int64(4), Int64(12)))
        XCTAssertEqual(quotaRemainingTimeText(until: inHours, now: now), String(format: UIString.tailInHoursMinutes.text(UILanguage.stored()), Int64(1), Int64(30)))
        XCTAssertEqual(quotaRemainingTimeText(until: inMinutes, now: now), String(format: UIString.tailInMinutes.text(UILanguage.stored()), Int64(30)))
        XCTAssertEqual(quotaRemainingTimeText(until: past, now: now), UIString.contentElapsed.text(UILanguage.stored()))

        let weeklyRow = try JSONDecoder().decode(QuotaRow.self, from: Data("""
        {"tool":"agy","window":"gemini-weekly","remaining":10,"reset":"2030-01-05T12:00:00Z","note":"live"}
        """.utf8))
        let weeklyPercent = try XCTUnwrap(quotaTimeLeftPercent(for: weeklyRow, now: now))
        XCTAssertEqual(weeklyPercent, 64.29, accuracy: 0.1)

        let fiveHourRow = try JSONDecoder().decode(QuotaRow.self, from: Data("""
        {"tool":"agy","window":"gemini-5h","remaining":50,"reset":"2030-01-01T01:30:00Z","note":"live"}
        """.utf8))
        let fiveHourPercent = try XCTUnwrap(quotaTimeLeftPercent(for: fiveHourRow, now: now))
        XCTAssertEqual(fiveHourPercent, 30.0, accuracy: 0.1)

        let disabledRow = try JSONDecoder().decode(QuotaRow.self, from: Data("""
        {"tool":"agy","window":"3p-5h","note":"disabled"}
        """.utf8))
        XCTAssertNil(quotaTimeLeftPercent(for: disabledRow, now: now))
    }

    @MainActor
    func testWorktreeThreadUsesResolvedProjectGroup() {
        let store = AppStore()
        store.projects = [ProjectItem(id: "project", name: "Project", cwd: "/tmp/repository")]
        store.threads = [ThreadItem(
            id: "thread", title: "Worktree", provider: .codex, cwd: "/tmp/worktree",
            createdAt: "2026-01-01T00:00:00Z", updatedAt: "2026-01-01T00:00:00Z", status: .idle,
            project: ProjectRef(id: "project", name: "Project")
        )]
        XCTAssertEqual(store.groupedThreads.count, 1)
        XCTAssertEqual(store.groupedThreads.first?.threads.map(\.id), ["thread"])
    }

    @MainActor
    func testAppStoreGroupedThreadsOrdersPinnedProjectsFirstAndPersists() throws {
        let suite = "shiori.tests.storePinning.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        defer { defaults.removePersistentDomain(forName: suite) }

        let projA = ProjectItem(id: "p-a", name: "alpha", cwd: "/tmp/alpha")
        let projB = ProjectItem(id: "p-b", name: "beta", cwd: "/tmp/beta")
        let unregisteredThread = ThreadItem(
            id: "t-unreg", title: "Unregistered work", provider: .codex, cwd: "/tmp/gamma",
            createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-02T00:00:00Z", status: .idle
        )
        let alphaThread = ThreadItem(
            id: "t-alpha", title: "Alpha investigation", provider: .codex, cwd: "/tmp/alpha",
            createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-02T00:01:00Z", status: .idle
        )

        let store1 = AppStore(defaults: defaults)
        store1.projects = [projA, projB]
        store1.threads = [alphaThread, unregisteredThread]
        XCTAssertEqual(store1.groupedThreads.map(\.id), ["/tmp/alpha", "/tmp/beta", "/tmp/gamma"])
        XCTAssertEqual(store1.groupedThreads.map(\.isPinned), [false, false, false])

        // Pin both an unregistered directory and a registered project.
        store1.toggleProjectPin(groupId: "/tmp/gamma")
        store1.toggleProjectPin(groupId: "/tmp/beta")
        XCTAssertEqual(store1.groupedThreads.map(\.id), ["/tmp/gamma", "/tmp/beta", "/tmp/alpha"])
        XCTAssertEqual(store1.groupedThreads.map(\.isPinned), [true, true, false])

        // Show pinned groups first in search results too.
        store1.searchQuery = "a"
        XCTAssertEqual(store1.groupedThreads.map(\.id), ["/tmp/gamma", "/tmp/beta", "/tmp/alpha"])
        store1.searchQuery = "beta"
        XCTAssertEqual(store1.groupedThreads.map(\.id), ["/tmp/beta"])
        store1.searchQuery = ""

        store1.movePinnedProject("/tmp/beta", onto: "/tmp/gamma")
        XCTAssertEqual(store1.groupedThreads.map(\.id), ["/tmp/beta", "/tmp/gamma", "/tmp/alpha"])

        // Reflect thread updates from pinned projects in groupedThreads.
        var updatedAlpha = alphaThread
        updatedAlpha.title = "Updated title"
        updatedAlpha.status = .waitingPermission
        store1.toggleProjectPin(groupId: "/tmp/alpha")
        store1.threads = [updatedAlpha, unregisteredThread]
        let pinnedAlpha = try XCTUnwrap(store1.groupedThreads.first(where: { $0.id == "/tmp/alpha" }))
        XCTAssertTrue(pinnedAlpha.isPinned)
        XCTAssertEqual(pinnedAlpha.threads.map(\.title), ["Updated title"])
        XCTAssertEqual(pinnedAlpha.threads.map(\.status), [.waitingPermission])
        store1.toggleProjectPin(groupId: "/tmp/alpha")

        // Restore the saved pin order in a different instance.
        let store2 = AppStore(defaults: defaults)
        store2.projects = [projA, projB]
        store2.threads = [alphaThread, unregisteredThread]
        XCTAssertEqual(store2.groupedThreads.map(\.id), ["/tmp/beta", "/tmp/gamma", "/tmp/alpha"])
        XCTAssertEqual(store2.groupedThreads.map(\.isPinned), [true, true, false])

        // Restore the original order when pins are removed.
        store2.toggleProjectPin(groupId: "/tmp/gamma")
        XCTAssertEqual(store2.groupedThreads.map(\.id), ["/tmp/beta", "/tmp/alpha", "/tmp/gamma"])
        XCTAssertEqual(store2.groupedThreads.map(\.isPinned), [true, false, false])
    }

    @MainActor
    func testMarkdownPhase1TypographyThematicBreakReferenceLinksAndTaskLists() throws {
        let md = """
        The opening paragraph mentions `inline_code`.

        ## Section heading

        - [ ] Open task
        - [x] Completed task and [Results][ref]

        ---

        > Block quote

        [ref]: https://example.com/result
        """
        let paragraphs = try XCTUnwrap(markdownParagraphs(md))
        XCTAssertEqual(paragraphs.map(\.style), [
            .body,
            .heading(2),
            .taskList(checked: false, depth: 1),
            .taskList(checked: true, depth: 1),
            .thematicBreak,
            .quote,
        ])

        let attr = markdownAttributedText(md, cwd: "/project", fontSize: 13, fontFamily: "Georgia")
        XCTAssertEqual((attr.attribute(.font, at: 0, effectiveRange: nil) as? NSFont)?.familyName, "Georgia")
        let plain = attr.string

        // Use inline code attributes and a monospace font at 92% size.
        let codeRange = try XCTUnwrap(plain.range(of: "inline_code"))
        let codeLoc = NSRange(codeRange, in: plain).location
        XCTAssertEqual(attr.attribute(.shioriInlineCode, at: codeLoc, effectiveRange: nil) as? Bool, true)
        XCTAssertEqual((attr.attribute(.font, at: codeLoc, effectiveRange: nil) as? NSFont)?.isFixedPitch, true)

        // Add space before noninitial headings and keep tighter spacing immediately after them.
        let headingRange = try XCTUnwrap(plain.range(of: "Section heading"))
        let headingStyle = try XCTUnwrap(
            attr.attribute(.paragraphStyle, at: NSRange(headingRange, in: plain).location, effectiveRange: nil) as? NSParagraphStyle
        )
        XCTAssertEqual(headingStyle.paragraphSpacingBefore, 18, accuracy: 0.01)
        XCTAssertEqual(headingStyle.paragraphSpacing, 6, accuracy: 0.01)

        // Space consecutive list items by 4 pt, with 12 pt after the list.
        let task1Range = try XCTUnwrap(plain.range(of: "Open task"))
        let task1Style = try XCTUnwrap(
            attr.attribute(.paragraphStyle, at: NSRange(task1Range, in: plain).location, effectiveRange: nil) as? NSParagraphStyle
        )
        XCTAssertEqual(task1Style.paragraphSpacing, 4, accuracy: 0.01)
        XCTAssertTrue(plain.contains("☐  Open task"))
        XCTAssertTrue(plain.contains("☑  Completed task and Results"))

        let task2Range = try XCTUnwrap(plain.range(of: "☑  Completed task"))
        let task2Style = try XCTUnwrap(
            attr.attribute(.paragraphStyle, at: NSRange(task2Range, in: plain).location, effectiveRange: nil) as? NSParagraphStyle
        )
        XCTAssertEqual(task2Style.paragraphSpacing, 12, accuracy: 0.01)

        // Drag across the horizontal rule within a single LinkTextView.
        let textView = makeLinkTextView()
        textView.textStorage?.setAttributedString(attr)
        let crossStart = try XCTUnwrap(plain.range(of: "Results")).lowerBound
        let crossEnd = try XCTUnwrap(plain.range(of: "Block quote")).upperBound
        let crossRange = NSRange(crossStart..<crossEnd, in: plain)
        textView.setSelectedRange(crossRange)
        XCTAssertEqual(textView.accessibilitySelectedText(), String(plain[crossStart..<crossEnd]))

        // Keep the reference link resolved across the horizontal rule.
        let refRange = try XCTUnwrap(plain.range(of: "Results"))
        let refURL = attr.attribute(.link, at: NSRange(refRange, in: plain).location, effectiveRange: nil) as? URL
        XCTAssertEqual(refURL, URL(string: "https://example.com/result"))

        // Check horizontal rule and quote attributes.
        let ruleRange = try XCTUnwrap(plain.range(of: "---"))
        XCTAssertEqual(attr.attribute(.shioriThematicBreak, at: NSRange(ruleRange, in: plain).location, effectiveRange: nil) as? Bool, true)

        let quoteRange = try XCTUnwrap(plain.range(of: "Block quote"))
        let quoteLoc = NSRange(quoteRange, in: plain).location
        XCTAssertEqual(attr.attribute(.shioriBlockQuote, at: quoteLoc, effectiveRange: nil) as? Bool, true)
        let quoteStyle = try XCTUnwrap(attr.attribute(.paragraphStyle, at: quoteLoc, effectiveRange: nil) as? NSParagraphStyle)
        XCTAssertEqual(quoteStyle.headIndent, 14, accuracy: 0.01)

        // Parse a Setext underline as a heading.
        let setext = try XCTUnwrap(markdownParagraphs("Setext heading\n---\n\nBody"))
        XCTAssertEqual(setext.map(\.style), [.heading(2), .body])

        // Return nil for fragments with tables so the caller handles the whole fragment.
        XCTAssertNil(markdownParagraphs("## Title\n\n| A | B |\n| --- | --- |\n| 1 | 2 |"))
    }

    @MainActor
    func testMarkdownThematicBreakFillsProposedWidth() throws {
        let view = makeLinkTextView()
        for markdown in ["---", "Short paragraph\n\n---"] {
            view.textStorage?.setAttributedString(markdownAttributedText(markdown, cwd: "/repo", fontSize: 13))
            for width: CGFloat in [120, 600] {
                XCTAssertEqual(try XCTUnwrap(linkTextSize(view, proposedWidth: width)).width, width)
            }
        }
        view.textStorage?.setAttributedString(markdownAttributedText("Short paragraph", cwd: "/repo", fontSize: 13))
        XCTAssertLessThan(try XCTUnwrap(linkTextSize(view, proposedWidth: 600)).width, 600)
    }

    func testComputeMarkdownTableColumnWidths() {
        XCTAssertEqual(computeMarkdownTableColumnWidths(idealWidths: [], availableWidth: 600), [])

        // Keep ideal widths when all columns fit.
        let compact = computeMarkdownTableColumnWidths(idealWidths: [40, 120, 180], availableWidth: 600)
        XCTAssertEqual(compact, [40, 120, 180])

        // Allocate remaining space to the longest column while preserving the narrow column.
        let mixed = computeMarkdownTableColumnWidths(idealWidths: [36, 190, 1800], availableWidth: 680)
        XCTAssertEqual(mixed.count, 3)
        XCTAssertEqual(mixed[0], 36)
        XCTAssertEqual(mixed[1], 190)
        XCTAssertEqual(mixed[2], 454)
        XCTAssertLessThanOrEqual(mixed.reduce(0, +), 680)

        // Share the available width across multiple wide columns.
        let twoWide = computeMarkdownTableColumnWidths(idealWidths: [400, 1600], availableWidth: 680)
        XCTAssertEqual(twoWide.count, 2)
        XCTAssertGreaterThan(twoWide[0], 180)
        XCTAssertGreaterThan(twoWide[1], twoWide[0])
        XCTAssertLessThanOrEqual(twoWide.reduce(0, +), 680)

        // Keep minimum widths and scroll horizontally if the columns cannot fit.
        let manyCols = computeMarkdownTableColumnWidths(
            idealWidths: Array(repeating: 200, count: 10),
            availableWidth: 600,
            minColumnWidth: 88
        )
        XCTAssertEqual(manyCols, Array(repeating: 88, count: 10))
    }

    func testMarkdownSegmentsParseTablesWithSurroundingBlocksAndReferenceLinks() throws {
        let md = """
        ## Changes

        | # | Finding | Fix |
        | :--- | :---: | ---: |
        | 1 | `code` and **bold** | [Details][ref] |
        | 2 | | After empty cell |
        | | | |
        | 4 | a\\|b | Regular cell |

        The history uses the existing schema.[Reference][ref]

        ## Verification

        | A | B |
        |---|---|
        | x | y |

        | C | D |
        |---|---|

        [ref]: https://example.com/spec
        """
        let segments = try XCTUnwrap(markdownSegments(md))
        XCTAssertEqual(segments.count, 5)

        guard case .paragraphs(let before) = segments[0] else {
            return XCTFail("expected leading heading paragraphs")
        }
        XCTAssertEqual(before.map(\.style), [.heading(2)])
        XCTAssertEqual(String(before[0].text.characters), "Changes")

        guard case .table(let firstTable) = segments[1] else {
            return XCTFail("expected first table")
        }
        XCTAssertEqual(firstTable.alignments, [.left, .center, .right])
        XCTAssertEqual(firstTable.header.map { String($0.characters) }, ["#", "Finding", "Fix"])
        XCTAssertEqual(firstTable.rows.count, 4)
        XCTAssertEqual(firstTable.rows[0].map { String($0.characters) }, ["1", "code and bold", "Details"])
        XCTAssertEqual(firstTable.rows[1].map { String($0.characters) }, ["2", "", "After empty cell"])
        XCTAssertEqual(firstTable.rows[2].map { String($0.characters) }, ["", "", ""])
        XCTAssertEqual(firstTable.rows[3].map { String($0.characters) }, ["4", "a|b", "Regular cell"])

        // Preserve reference links and inline code in cells.
        let cellLink = firstTable.rows[0][2].runs.compactMap(\.link).first
        XCTAssertEqual(cellLink, URL(string: "https://example.com/spec"))
        XCTAssertTrue(firstTable.rows[0][1].runs.contains { $0.inlinePresentationIntent?.contains(.code) == true })
        XCTAssertTrue(firstTable.rows[0][1].runs.contains { $0.inlinePresentationIntent?.contains(.stronglyEmphasized) == true })

        // Preserve paragraphs, reference links, and headings after the table.
        guard case .paragraphs(let middle) = segments[2] else {
            return XCTFail("expected paragraphs after table")
        }
        XCTAssertEqual(middle.map(\.style), [.body, .heading(2)])
        XCTAssertEqual(String(middle[1].text.characters), "Verification")
        XCTAssertEqual(middle[0].text.runs.compactMap(\.link).first, URL(string: "https://example.com/spec"))

        // Keep consecutive tables separate when one has data and the other has only a header.
        guard case .table(let secondTable) = segments[3],
              case .table(let thirdTable) = segments[4] else {
            return XCTFail("expected two adjacent tables")
        }
        XCTAssertEqual(secondTable.header.map { String($0.characters) }, ["A", "B"])
        XCTAssertEqual(secondTable.rows.map { $0.map { String($0.characters) } }, [["x", "y"]])
        XCTAssertEqual(thirdTable.header.map { String($0.characters) }, ["C", "D"])
        XCTAssertTrue(thirdTable.rows.isEmpty)
    }

    @MainActor
    func testMarkdownTableCellAttributedTextAppliesHeaderStyleCodeAndAlignment() throws {
        let md = """
        | Item | Value |
        | --- | ---: |
        | `key` | [Models.swift](Models.swift:12) |
        """
        let segments = try XCTUnwrap(markdownSegments(md))
        guard case .table(let table) = segments.first else {
            return XCTFail("expected table")
        }

        let headerAttr = markdownTableCellAttributedText(
            table.header[1], cwd: "/repo", fontSize: 13, isHeader: true, alignment: table.alignments[1]
        )
        let headerStyle = try XCTUnwrap(headerAttr.attribute(.paragraphStyle, at: 0, effectiveRange: nil) as? NSParagraphStyle)
        XCTAssertEqual(headerStyle.alignment, .right)
        let headerFont = try XCTUnwrap(headerAttr.attribute(.font, at: 0, effectiveRange: nil) as? NSFont)
        XCTAssertTrue(NSFontManager.shared.traits(of: headerFont).contains(.boldFontMask) || headerFont.fontDescriptor.symbolicTraits.contains(.bold) || headerFont.fontName.lowercased().contains("semibold") || headerFont.fontName.lowercased().contains("bold"))

        let codeAttr = markdownTableCellAttributedText(
            table.rows[0][0], cwd: "/repo", fontSize: 13, isHeader: false, alignment: table.alignments[0]
        )
        XCTAssertEqual(codeAttr.attribute(.shioriInlineCode, at: 0, effectiveRange: nil) as? Bool, true)

        let linkAttr = markdownTableCellAttributedText(
            table.rows[0][1], cwd: "/repo", fontSize: 13, isHeader: false, alignment: table.alignments[1]
        )
        XCTAssertEqual(
            linkAttr.attribute(.link, at: 0, effectiveRange: nil) as? URL,
            URL(fileURLWithPath: "/repo/Models.swift")
        )
    }

    @MainActor
    func testMarkdownTurnRendersTableAndFollowingHeadingWithoutRawPipes() throws {
        _ = NSApplication.shared
        let md = """
        | # | Finding | Fix |
        |---|---|---|
        | 1 | Prioritize crit during concurrent runs | Prioritize matches in `runningActivity(for:)` ([Models.swift](Models.swift:10)) |
        | 2 | Update the anchor while waiting | Update `hoveredRect` |

        The history uses the existing schema.

        ## Verification
        """
        let turn = TurnItem(id: "table-turn", prompt: "", sentAt: "", events: [
            AgentEventItem(type: "text", text: md),
        ], status: "completed")
        let hosting = NSHostingView(rootView: TurnCardView(turn: turn, cwd: "/repo").frame(width: 640))
        hosting.frame.size = hosting.fittingSize
        hosting.layoutSubtreeIfNeeded()

        func textViews(in view: NSView) -> [LinkTextView] {
            if let textView = view as? LinkTextView { return [textView] }
            return view.subviews.flatMap { textViews(in: $0) }
        }

        let views = textViews(in: hosting)
        let strings = views.map(\.string)

        // Render the Markdown instead of showing its raw table and heading syntax.
        XCTAssertFalse(strings.contains { $0.contains("|---|---|") })
        XCTAssertFalse(strings.contains { $0.contains("## Verification") })

        // Render each table header and data cell in its own LinkTextView.
        XCTAssertTrue(strings.contains("#"))
        XCTAssertTrue(strings.contains("Finding"))
        XCTAssertTrue(strings.contains("Fix"))
        XCTAssertTrue(strings.contains("Prioritize crit during concurrent runs"))

        let fixCell = try XCTUnwrap(views.first { $0.string.contains("runningActivity(for:)") })
        let codeRange = try XCTUnwrap(fixCell.string.range(of: "runningActivity(for:)"))
        let codeLoc = NSRange(codeRange, in: fixCell.string).location
        XCTAssertEqual(fixCell.textStorage?.attribute(.shioriInlineCode, at: codeLoc, effectiveRange: nil) as? Bool, true)
        let linkRange = try XCTUnwrap(fixCell.string.range(of: "Models.swift"))
        let linkLoc = NSRange(linkRange, in: fixCell.string).location
        XCTAssertEqual(
            fixCell.textStorage?.attribute(.link, at: linkLoc, effectiveRange: nil) as? URL,
            URL(fileURLWithPath: "/repo/Models.swift")
        )

        // Render the paragraph and styled heading after the table in one LinkTextView.
        let afterView = try XCTUnwrap(views.first { $0.string.contains("The history uses the existing schema.") })
        XCTAssertTrue(afterView.string.contains("Verification"))
        let headingRange = try XCTUnwrap(afterView.string.range(of: "Verification"))
        let headingStyle = try XCTUnwrap(
            afterView.textStorage?.attribute(.paragraphStyle, at: NSRange(headingRange, in: afterView.string).location, effectiveRange: nil) as? NSParagraphStyle
        )
        XCTAssertEqual(headingStyle.headerLevel, 2)

        // Give every LinkTextView a nonzero size.
        XCTAssertGreaterThan(hosting.fittingSize.height, 120)
        for tv in views {
            XCTAssertGreaterThan(tv.frame.width, 0)
            XCTAssertGreaterThan(tv.frame.height, 0)
        }
    }

    func testDiffClassificationKeepsChangesAfterCRLFContextAndShortHunk() {
        let diff = [
            "@@ -1,2 +1,2 @@", "", "--- old text", "+++ new text", "-extra", "+extra",
            "--- a/next.txt", "+++ b/next.txt", "@@ -1 +1 @@", "-before", "+after",
        ].joined(separator: "\r\n")
        let lines = classifyDiffLines(diff)
        XCTAssertEqual(lines.map(\.kind), [
            .hunkHeader, .context, .removed, .added, .removed, .added,
            .fileHeader, .fileHeader, .hunkHeader, .removed, .added,
        ])
        XCTAssertEqual(lines[1].text, "")
        XCTAssertEqual(countDiffChanges(lines).added, 3)
        XCTAssertEqual(countDiffChanges(lines).removed, 3)
    }

    func testNamedToolsTakePriorityOverInputInference() {
        let search = AgentEventItem(type: "tool", name: "web_search", input: .string("swift test"), status: "completed")
        let image = AgentEventItem(type: "tool", name: "image_view", input: .string("~/Pictures/result.png"), status: "failed")
        let command = AgentEventItem(type: "tool", name: "command_execution", input: .string("ls"), status: "completed")
        let generic = AgentEventItem(type: "tool", name: "custom_tool", input: .string("input"), status: "completed")
        let fileInput: JSONValue = .object(["path": .string("notes.md"), "content": .string("notes")])
        let otherTools = ["mcp_tool_call", "mcp__notes__query", "read_file", "grep"].map {
            AgentEventItem(type: "tool", name: $0, input: fileInput, status: "completed")
        }

        let presentations = ([search, image, command, generic] + otherTools).map { summarizeToolEvent($0, cwd: "/repo") }
        XCTAssertEqual(presentations.map(\.category), [.search, .read, .command, .other, .mcp, .mcp, .read, .search])
        XCTAssertEqual(presentations.map(\.commandText), [nil, nil, "ls", nil, nil, nil, nil, nil])
        XCTAssertEqual(presentations[0].title, "swift test")
        XCTAssertEqual(presentations[1].title, "result.png")
        let summary = summarizeTurnActivity([search, image, command, generic] + otherTools, cwd: "/repo")
        XCTAssertTrue(summary.files.isEmpty)
        XCTAssertEqual(summary.failedToolTitles, ["result.png"])
    }

    func testRunningSearchDoesNotLookLikeCritCommand() {
        let query = "sleep 60; cat /tmp/crit-result.txt"
        let event = AgentEventItem(type: "tool", name: "web_search", input: .string(query), status: "running")
        let turn = TurnItem(id: "t1", prompt: "Search", sentAt: "2026-12-01T10:00:00Z", events: [event], status: "running")
        let thread = ThreadItem(
            id: "thread", title: "Search", provider: .codex, cwd: "/repo",
            createdAt: turn.sentAt, updatedAt: turn.sentAt, status: .running, turns: [turn]
        )

        let activity = runningActivity(for: thread)
        XCTAssertNil(activity?.command)
        XCTAssertEqual(activity?.detail, query)
        XCTAssertEqual(activity?.isWaitingReview, false)
    }

    func testTurnSummaryKeepsOutsideDisplayNameSeparateFromStructuredPath() {
        let events = [
            AgentEventItem(type: "tool", name: "File notes.md", input: .object([
                "displayName": .string("notes.md"), "Content": .string("outside"),
            ]), status: "completed"),
            AgentEventItem(type: "tool", name: "File notes.md", input: .object([
                "Path": .string("notes.md"), "Content": .string("inside"),
            ]), status: "completed"),
            AgentEventItem(type: "tool", name: "file_change", input: .array([
                .object(["path": .string("/repo/notes.md")]),
            ]), status: "completed"),
        ]

        let files = summarizeTurnActivity(events, cwd: "/repo").files
        XCTAssertEqual(files.map(\.displayName), ["notes.md", "notes.md"])
        XCTAssertEqual(files.map(\.role), [.editTarget, .changed])
        XCTAssertEqual(Set(files.map(\.id)).count, 2)
    }

    func testDiffClassificationHandlesHunkTriplePlusAndMinusDataLines() {
        let diff = """
        --- a/README.md
        +++ b/README.md
        @@ -1,3 +1,3 @@
         intro
        ----
        +---
        +---end
        """
        XCTAssertTrue(isUnifiedDiffText(diff))
        let lines = classifyDiffLines(diff)
        XCTAssertEqual(lines.map(\.kind), [
            .fileHeader,
            .fileHeader,
            .hunkHeader,
            .context,
            .removed,
            .added,
            .added,
        ])
        let counts = countDiffChanges(lines)
        XCTAssertEqual(counts.added, 2)
        XCTAssertEqual(counts.removed, 1)

        // Treat full file contents in additions and deletions as ordinary text.
        let rawFileContent = "package main\n\nfunc main() {}\n"
        XCTAssertFalse(isUnifiedDiffText(rawFileContent))
    }

    func testToolSummaryAndTurnFileSummaryAcrossCodexAndACP() {
        let cwd = "/repo"

        // 1. Codex App Server file_change (array input) with unified diff + add raw content
        let codexAppServer = AgentEventItem(
            type: "tool",
            name: "file_change",
            input: .array([
                .object([
                    "path": .string("/repo/Sources/Main.swift"),
                    "kind": .string("update"),
                    "diff": .string("@@ -1,2 +1,2 @@\n-old\n+new"),
                ]),
                .object([
                    "path": .string("/repo/Sources/New.swift"),
                    "kind": .string("add"),
                    "diff": .string("struct New {}\n"),
                ]),
            ]),
            status: "completed"
        )
        let codexPres = summarizeToolEvent(codexAppServer, cwd: cwd)
        XCTAssertEqual(codexPres.category, .edit)
        XCTAssertEqual(codexPres.fileChanges.count, 2)
        XCTAssertEqual(codexPres.fileChanges[0].displayName, "Sources/Main.swift")
        XCTAssertNotNil(codexPres.fileChanges[0].diffLines)
        XCTAssertEqual(codexPres.fileChanges[0].addedLines, 1)
        XCTAssertEqual(codexPres.fileChanges[0].removedLines, 1)
        // Use rawContentPreview for the full contents of an added file.
        XCTAssertNil(codexPres.fileChanges[1].diffLines)
        XCTAssertEqual(codexPres.fileChanges[1].rawContentPreview, "struct New {}\n")

        // 2. Codex legacy JSONL file_change (object input with changes) duplicating Main.swift
        let codexLegacy = AgentEventItem(
            type: "tool",
            name: "file_change",
            input: .object([
                "changes": .array([
                    .object(["path": .string("Sources/Main.swift"), "kind": .string("update")]),
                ]),
            ]),
            status: "completed"
        )

        // 3. ACP read_file (Path only -> NOT edit)
        let acpRead = AgentEventItem(
            type: "tool",
            name: "File README.md",
            input: .object(["Path": .string("README.md")]),
            status: "completed"
        )
        XCTAssertEqual(summarizeToolEvent(acpRead, cwd: cwd).category, .read)

        // 4. ACP edit_file (Path + Target/Replacement -> edit request summary)
        let acpEdit = AgentEventItem(
            type: "tool",
            name: "File internal/app/acp.go",
            input: .object([
                "Path": .string("internal/app/acp.go"),
                "Target": .string("before"),
                "Replacement": .string("after"),
            ]),
            status: "completed"
        )
        let acpEditPres = summarizeToolEvent(acpEdit, cwd: cwd)
        XCTAssertEqual(acpEditPres.category, .edit)
        XCTAssertEqual(acpEditPres.editRequest?.actionLabel, UIString.sharedEditSummary.text(UILanguage.stored()))
        XCTAssertEqual(acpEditPres.editRequest?.displayName, "internal/app/acp.go")

        // 5. Failed & running edit tools must NOT count as succeeded changes
        let failedCmd = AgentEventItem(
            type: "tool",
            name: "command_execution",
            input: .object(["command": .string("swift test")]),
            status: "failed"
        )
        let runningEdit = AgentEventItem(
            type: "tool",
            name: "file_change",
            input: .array([.object(["path": .string("Sources/InProgress.swift"), "kind": .string("update")])]),
            status: "running"
        )

        // 6. Outside-cwd files with same basename must not collide on dedup
        let outsideEdits = AgentEventItem(
            type: "tool",
            name: "file_change",
            input: .array([
                .object(["path": .string("/elsewhere/a/notes.md"), "kind": .string("update")]),
                .object(["path": .string("/elsewhere/b/notes.md"), "kind": .string("update")]),
            ]),
            status: "completed"
        )

        let summary = summarizeTurnActivity(
            [codexAppServer, codexLegacy, acpRead, acpEdit, failedCmd, runningEdit, outsideEdits],
            cwd: cwd
        )
        XCTAssertEqual(summary.failedToolTitles, ["swift test"])
        XCTAssertEqual(summary.files.map(\.displayName), [
            "Sources/Main.swift",
            "Sources/New.swift",
            "internal/app/acp.go",
            "notes.md",
            "notes.md",
        ])
        XCTAssertEqual(summary.files.map(\.role), [.changed, .changed, .editTarget, .changed, .changed])
    }

    @MainActor
    func testCrashRecoveryDecodingAndManualResumeFilter() throws {
        let json = """
        {
          "id": "t-crash",
          "title": "Interrupted task",
          "provider": "codex",
          "cwd": "/tmp/proj",
          "createdAt": "2026-12-06T00:00:00Z",
          "updatedAt": "2026-12-06T00:01:00Z",
          "status": "stopped",
          "readOnly": false,
          "turns": [],
          "crashRecovery": {
            "originTurnId": "turn-1",
            "interruptedTurnId": "turn-3",
            "status": "manual_required",
            "attempts": 2,
            "maxAttempts": 2,
            "reason": "retry_limit",
            "error": "Stopped after reaching the automatic resume limit (2 attempts).",
            "updatedAt": "2026-12-06T00:01:00Z"
          }
        }
        """
        let thread = try JSONDecoder().decode(ThreadItem.self, from: Data(json.utf8))
        XCTAssertEqual(thread.crashRecovery?.status, "manual_required")
        XCTAssertEqual(thread.crashRecovery?.attempts, 2)
        XCTAssertEqual(thread.crashRecovery?.maxAttempts, 2)
        XCTAssertEqual(thread.crashRecovery?.interruptedTurnId, "turn-3")
        XCTAssertTrue(thread.needsManualCrashResume)

        var archived = thread
        archived.archivedAt = "2026-12-06T00:02:00Z"
        XCTAssertFalse(archived.needsManualCrashResume)

        var resuming = thread
        resuming.status = .running
        resuming.crashRecovery?.status = "resuming"
        XCTAssertFalse(resuming.needsManualCrashResume)

        let suite = "shiori.tests.crashRecovery.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = AppStore(defaults: defaults)
        store.threads = [thread, archived, resuming]
        XCTAssertEqual(store.manualResumeThreads.map(\.id), ["t-crash"])
    }
}
