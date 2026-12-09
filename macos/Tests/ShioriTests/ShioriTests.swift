import AppKit
import Darwin
@testable import ShioriApp
import ShioriCore
import SwiftUI
import XCTest

final class ShioriTests: XCTestCase {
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
        XCTAssertEqual(filePreviewError(dir.appendingPathComponent("missing.png")), "ファイルが見つかりません")
        XCTAssertTrue(toolFileURLs(input: .object([:]), cwd: dir.path).isEmpty)
        XCTAssertTrue(toolFileURLs(input: .object(["path": .string("relative")]), cwd: "").isEmpty)
    }

    func testParseShioriThreadURLAndPathMarker() {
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
        let editor = PromptEditor(text: .constant("指示"), focusTrigger: 0, isEditable: true) {
            received.append(contentsOf: $0)
        } onError: {
            XCTFail($0)
        }
        let coordinator = editor.makeCoordinator()
        let shortPaste = NSPasteboardItem()
        shortPaste.setString("短い入力", forType: .string)
        XCTAssertFalse(coordinator.paste(shortPaste))
        XCTAssertTrue(received.isEmpty)

        let text = String(repeating: "日本語のログを貼り付ける\n", count: 90)
        let longPaste = NSPasteboardItem()
        longPaste.setString(text, forType: .string)
        XCTAssertTrue(coordinator.paste(longPaste))
        XCTAssertEqual(received, [PromptAttachment(text: text)])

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
        textView.string = ""

        // Simulate IME (e.g. SKK) inserting marked text without triggering textDidChange yet.
        textView.setMarkedText(
            "▽そうしん",
            selectedRange: NSRange(location: 5, length: 0),
            replacementRange: NSRange(location: 0, length: 0)
        )
        XCTAssertTrue(textView.hasMarkedText())
        XCTAssertEqual(textView.string, "▽そうしん")

        // Redundant SwiftUI update with unchanged binding must not wipe marked text.
        coordinator.syncText(boundText, to: textView)
        textView.refreshMarkdownStyle()
        XCTAssertTrue(textView.hasMarkedText())
        XCTAssertEqual(textView.string, "▽そうしん")

        // External text update (e.g. draft cleared after send) should still apply.
        textView.unmarkText()
        textView.string = "送信"
        coordinator.textDidChange(Notification(name: NSText.didChangeNotification, object: textView))
        XCTAssertEqual(boundText, "送信")

        boundText = ""
        coordinator.syncText(boundText, to: textView)
        XCTAssertEqual(textView.string, "")
    }

    @MainActor
    func testPromptMarkdownStylesOriginalTextDuringEditingAndUndo() throws {
        _ = NSApplication.shared
        let source = "# 見出し\n\n- **太字🌱** と `**コード**`、[参照](https://example.com)\n"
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
        XCTAssertGreaterThan(try font(at: "見出し").pointSize, editor.markdownFontSize)
        XCTAssertTrue(NSFontManager.shared.traits(of: try font(at: "太字🌱")).contains(.boldFontMask))
        XCTAssertTrue(try font(at: "コード").isFixedPitch)
        XCTAssertNotNil(storage.attribute(.underlineStyle, at: raw.range(of: "参照").location, effectiveRange: nil))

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
        XCTAssertTrue(try font(at: "コード").isFixedPitch)
    }

    @MainActor
    func testUserPromptBubbleRendersAtTheRightEdge() throws {
        let turn = try JSONDecoder().decode(TurnItem.self, from: Data("""
        {"id":"test","prompt":"短い指示","sentAt":"2026-11-27T06:00:00Z","status":"completed","events":[]}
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
    func testPromptEditorReturnSendsAndShiftReturnInsertsNewline() throws {
        _ = NSApplication.shared
        let editor = PasteTextView()
        var sends = 0
        editor.onSubmit = { sends += 1 }
        editor.string = "指示"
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
        XCTAssertEqual(editor.string, "指示")

        editor.keyDown(with: try returnKey(.shift))
        XCTAssertEqual(sends, 1)
        XCTAssertEqual(editor.string, "指示\n")

        editor.setMarkedText(
            "そうしん",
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
        editor.string = "下書き"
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
        editor.string = "最初\n次\n"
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
    func testEscapeInPromptEditorDoesNotSubmit() throws {
        _ = NSApplication.shared
        let editor = PasteTextView()
        var sends = 0
        editor.onSubmit = { sends += 1 }
        editor.isEditable = true
        editor.string = "指示"
        let escape = try XCTUnwrap(NSEvent.keyEvent(
            with: .keyDown, location: .zero, modifierFlags: [], timestamp: 0, windowNumber: 0,
            context: nil, characters: "\u{1b}", charactersIgnoringModifiers: "\u{1b}", isARepeat: false, keyCode: 53
        ))
        editor.keyDown(with: escape)
        XCTAssertEqual(sends, 0, "Escape must not send the draft")
        XCTAssertEqual(editor.string, "指示", "Escape must not wipe the draft")
    }

    func testOrganizeTurnEventsHandlesNewAndLegacyRawFormats() {
        let events: [AgentEventItem] = [
            AgentEventItem(type: "status", status: "running"),
            AgentEventItem(type: "raw", line: "agy ACP を初期化しました"),
            AgentEventItem(type: "raw", line: #"{"sessionUpdate":"available_commands_update","availableCommands":[]}"#),
            AgentEventItem(type: "raw", line: #"{"sessionUpdate":"session_info_update","title":"自動タイトル"}"#),
            AgentEventItem(type: "raw", line: #"{"sessionUpdate":"usage_update","used":100,"size":1000}"#),
            AgentEventItem(type: "raw", line: #"{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"思考1。"}}"#),
            AgentEventItem(type: "thought", text: "思考2。"),
            AgentEventItem(type: "text", text: "回答本文"),
            AgentEventItem(type: "tool", name: "command_execution", status: "completed"),
            AgentEventItem(type: "tool", name: "web_search", status: "failed"),
            AgentEventItem(type: "permission", title: "承認が必要"),
            AgentEventItem(type: "error", message: "実行に失敗しました"),
            AgentEventItem(type: "usage", used: 250, size: 1000),
            AgentEventItem(type: "raw", line: #"{"sessionUpdate":"unknown_future_event"}"#),
            AgentEventItem(type: "status", status: "idle"),
        ]

        let organized = organizeTurnEvents(events)
        XCTAssertEqual(organized.thought, "思考1。思考2。")
        XCTAssertEqual(organized.usage, UsageSummary(used: 250, size: 1000))
        XCTAssertEqual(organized.usage?.displayText, "使用量 250/1,000 (25%)")
        XCTAssertEqual(organized.otherRaw, [
            "agy ACP を初期化しました",
            #"{"sessionUpdate":"unknown_future_event"}"#,
        ])
        XCTAssertEqual(organized.messages.compactMap(\.text), ["回答本文"])
        XCTAssertEqual(organized.activity.map(\.type), ["tool", "tool", "permission", "error"])
        XCTAssertFalse(organized.activity.contains { $0.type == "status" })
        XCTAssertEqual(activitySummaryLabel(organized), "コマンド・検索 2 件 · エラー 1 件")

        let quiet = organizeTurnEvents([
            AgentEventItem(type: "status", status: "idle"),
            AgentEventItem(type: "text", text: "回答"),
        ])
        XCTAssertNil(activitySummaryLabel(quiet))
        XCTAssertFalse(quiet.activity.contains { $0.type == "status" })
    }

    func testOrganizeTurnEventsShowsAgyQuotaNoticeAsUsageLimit() {
        let answer = "途中までの回答です。"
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
            "同じターンに返事が着いたら描画用 ID が変わらないと、開いたままのカードが古いまま残る"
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
        // 既定の agy 無効化を外して偽 ACP フローを検証する。
        // 無効化本番は testDisabledProviderContracts で検証する。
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

        try await client.verifyConnection()
        let status = try await client.fetchStatus()
        XCTAssertEqual(status.stateRoot, stateDir.path)
        XCTAssertFalse(status.machineId.isEmpty)
        XCTAssertTrue(status.serveLockHeld)
        XCTAssertEqual(status.stateRootName, "state")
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
        _ = try await client.answerPermission(id: cliThreadId, turnId: turnId, requestId: "p1", optionId: "allow")
        let afterFirst = try await waitForStatus(client: client, id: cliThreadId, target: .idle)
        XCTAssertEqual(afterFirst.turns.count, 1)

        // 4. Explicit follow-up send (2nd turn) reuses the same ACP session.
        let longPaste = String(repeating: "ログの全文\n", count: 240)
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

    func testProviderUICapabilitiesAndAgyModelGrouping() {
        let catalog = ModelCatalog(
            codex: [ModelOption(id: "gpt-6.1-sol", label: "gpt-6.1-sol")],
            pi: [ModelOption(id: "opencode-go/glm-5.3", label: "opencode-go/glm-5.3")],
            agy: [
                ModelOption(id: "gemini-4-neon-high", label: "Gemini 4 Neon (High)"),
                ModelOption(id: "gemini-4-neon-medium", label: "Gemini 4 Neon (Medium)"),
                ModelOption(id: "gemini-4-neon-low", label: "Gemini 4 Neon (Low)"),
                ModelOption(id: "gemini-pro-orchestrator-neon", label: "Orchestrator (Neon)"),
                ModelOption(id: "gpt-oss-120b-medium", label: "GPT-OSS 120B (Medium)"),
            ],
            claude: [ModelOption(id: "opus", label: "Opus"), ModelOption(id: "sonnet", label: "Sonnet")],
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

        let parts = decomposeAgyModel(modelId: "gemini-4-neon-high", options: catalog.agy)
        XCTAssertEqual(parts.baseId, "gemini-4-neon")
        XCTAssertEqual(parts.effort, .high)
        XCTAssertEqual(resolveAgyModel(baseId: "gemini-4-neon", effort: .low, options: catalog.agy), "gemini-4-neon-low")
        XCTAssertEqual(resolveAgyModel(baseId: "gpt-oss-120b", effort: nil, options: catalog.agy), "gpt-oss-120b-medium")

        let codexCaps = providerUICapabilities(for: .codex, selectedModelOrBase: "gpt-6.1-sol", catalog: catalog)
        XCTAssertTrue(codexCaps.supportsFast)
        XCTAssertTrue(codexCaps.supportsPermissionMode)
        XCTAssertEqual(codexCaps.availableEfforts, [.low, .medium, .high, .xhigh])

        let piCaps = providerUICapabilities(for: .pi, selectedModelOrBase: "opencode-go/glm-5.3", catalog: catalog)
        XCTAssertFalse(piCaps.supportsFast)
        XCTAssertTrue(piCaps.supportsPermissionMode)
        XCTAssertEqual(piCaps.availableEfforts, EffortLevel.allCases)

        let claudeCaps = providerUICapabilities(for: .claude, selectedModelOrBase: "opus", catalog: catalog)
        XCTAssertFalse(claudeCaps.supportsFast)
        XCTAssertTrue(claudeCaps.supportsPermissionMode)
        XCTAssertEqual(claudeCaps.availableEfforts, EffortLevel.allCases)

        let cursorCaps = providerUICapabilities(for: .cursor, selectedModelOrBase: "auto", catalog: catalog)
        XCTAssertFalse(cursorCaps.supportsFast)
        XCTAssertTrue(cursorCaps.supportsPermissionMode)
        XCTAssertTrue(cursorCaps.availableEfforts.isEmpty)

        // 旧コア応答（claude / cursor キー欠落）でもデコードできる。
        let legacyCatalog = try? JSONDecoder().decode(ModelCatalog.self, from: Data(#"{"codex":[],"pi":[],"agy":[]}"#.utf8))
        XCTAssertEqual(legacyCatalog, .empty)
    }

    func testPermissionModesPerProviderAndCompatibility() throws {
        XCTAssertEqual(permissionModes(for: .agy), [.inherit, .agyPlan, .agyAcceptEdits, .agyAuto, .allowAll, .agyTurbo])
        XCTAssertEqual(permissionModes(for: .codex), [.inherit, .sandboxReadOnly, .sandboxWorkspaceWrite, .sandboxDangerFullAccess])
        XCTAssertEqual(permissionModes(for: .pi), [.inherit, .toolsReadOnly])
        XCTAssertEqual(permissionModes(for: .claude), [.inherit, .claudePlan, .claudeAcceptEdits, .claudeAuto, .claudeDontAsk, .claudeBypass])
        XCTAssertEqual(permissionModes(for: .cursor), [.inherit, .cursorAsk, .cursorPlan, .cursorSandbox, .cursorForce])

        // 互換: 旧値は既定（inherit）として表示する。
        XCTAssertEqual(PermissionMode.displayed(stored: .readOnly, provider: .codex), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .ask, provider: .pi), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .allowAll, provider: .codex), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .readOnly, provider: .claude), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .allowAll, provider: .cursor), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: .sandboxWorkspaceWrite, provider: .codex), .sandboxWorkspaceWrite)
        XCTAssertEqual(PermissionMode.displayed(stored: .toolsReadOnly, provider: .pi), .toolsReadOnly)
        XCTAssertEqual(PermissionMode.displayed(stored: .claudePlan, provider: .claude), .claudePlan)
        XCTAssertEqual(PermissionMode.displayed(stored: .cursorSandbox, provider: .cursor), .cursorSandbox)

        // agy: 新 6 値をそのまま表示し、旧値・他プロバイダ値は既定（inherit）へ落とす。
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
        XCTAssertEqual(PermissionMode.inherit.label(for: .agy), "既定（Antigravity の設定に従う）")
        XCTAssertEqual(PermissionMode.agyPlan.label(for: .agy), "計画のみ（plan）")
        XCTAssertEqual(PermissionMode.agyAcceptEdits.label(for: .agy), "編集を自動許可")
        XCTAssertEqual(PermissionMode.agyAuto.label(for: .agy), "自動（auto）")
        XCTAssertEqual(PermissionMode.allowAll.label(for: .agy), "サンドボックス内で自動許可")
        XCTAssertEqual(PermissionMode.agyTurbo.label(for: .agy), "Turbo（サンドボックスなし・危険）")
        XCTAssertEqual(PermissionMode.defaultMode(for: .codex), .inherit)
        XCTAssertEqual(PermissionMode.defaultMode(for: .pi), .inherit)
        XCTAssertEqual(PermissionMode.displayed(stored: nil, provider: .pi), .inherit)

        // 未知 rawValue でもデコードは落とさず inherit へ。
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

        // スレッドの実効値はプロバイダを見て決める。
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
        XCTAssertEqual(PermissionMode.inherit.label(for: .codex), "既定（Codex の設定に従う）")
        XCTAssertEqual(PermissionMode.inherit.label(for: .pi), "既定（pi のツール設定に従う）")
        XCTAssertEqual(PermissionMode.sandboxDangerFullAccess.label(for: .codex), "サンドボックスなし（危険）")
    }

    func testEmptyDraftReuseAndEventEquatableAndDateParsing() {
        let empty = ThreadItem(
            id: "t1",
            title: "無題の下書き",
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
            title: "入力済み",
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
            title: "アーカイブ空",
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
        var movedDown = 0
        var submitted = 0
        let binding = Binding<String>(get: { query }, set: { query = $0 })
        let hosting = NSHostingController(
            rootView: PopoverSearchField(
                text: binding,
                placeholder: "モデルを絞り込み…",
                focusTrigger: 1,
                onMoveDown: { movedDown += 1 },
                onMoveUp: {},
                onSubmit: { submitted += 1 },
                onCancel: {}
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
        editor.insertText("gpt", replacementRange: NSRange(location: 0, length: 0))
        XCTAssertEqual(query, "gpt")
        editor.doCommand(by: #selector(NSResponder.moveDown(_:)))
        editor.doCommand(by: #selector(NSResponder.insertNewline(_:)))
        XCTAssertEqual(movedDown, 1)
        XCTAssertEqual(submitted, 1)
    }

    @MainActor
    func testCoreStatusDecodingAndCoreWarningDedup() throws {
        let status = try JSONDecoder().decode(CoreStatus.self, from: Data("""
        {"stateRoot":"/tmp/state/shiori","machineId":"11111111-1111-4111-8111-111111111111","version":"dev-abc123","threads":3,"ownThreads":2,"otherThreads":1,"archivedThreads":1,"activeThreads":0,"runningRecords":0,"completionLogRows":5,"webhookConfigured":true,"serveLockHeld":true}
        """.utf8))
        XCTAssertEqual(status.stateRootName, "shiori")
        XCTAssertTrue(status.webhookConfigured)
        XCTAssertTrue(status.serveLockHeld)

        let store = AppStore()
        store.handleCoreWarning("[shiori] 新しい状態ディレクトリを作成しました: /tmp/x")
        XCTAssertEqual(store.coreNotice, "[shiori] 新しい状態ディレクトリを作成しました: /tmp/x")
        XCTAssertEqual(store.recentCoreWarnings.count, 1)
        store.handleCoreWarning("[shiori] 新しい状態ディレクトリを作成しました: /tmp/x")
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
        導入の段落。

        ```rust
        fn main() {
            println!("hello");
        }
        ```

        締めの段落。
        """
        let blocks = parseMarkdownBlocks(raw)
        XCTAssertEqual(blocks.map(\.isCode), [false, true, false])
        XCTAssertEqual(blocks[1].language, "rust")
        XCTAssertTrue(blocks[1].content.contains("fn main()"))

        let noLang = parseMarkdownBlocks("```\ncode\n```")
        XCTAssertEqual(noLang.first?.language, "")

        let indented = parseMarkdownBlocks("""
        - 反映手順:
          ```sh
          echo hello
            echo indented
          ```
        - 次へ
        """)
        XCTAssertEqual(indented.map(\.isCode), [false, true, false])
        XCTAssertEqual(indented[1].language, "sh")
        XCTAssertEqual(indented[1].content, "echo hello\n  echo indented")

        let inlineTicks = parseMarkdownBlocks("インライン ```code``` はコードブロックにしない")
        XCTAssertEqual(inlineTicks.map(\.isCode), [false])

        XCTAssertNil(codeBlockMaxHeight(lineCount: 24))
        XCTAssertEqual(codeBlockMaxHeight(lineCount: 25), 420)
    }

    func testMarkdownParagraphsKeepInlineFormattingAndNestedListMarkers() throws {
        let paragraphs = try XCTUnwrap(markdownParagraphs("""
        ## 確認項目

        1. **送信**
           - 改行
        2. 復元

        > 検証済み
        """))
        XCTAssertEqual(paragraphs.map(\.style), [
            .heading(2), .list(marker: "1.", depth: 1), .list(marker: "•", depth: 2),
            .list(marker: "2.", depth: 1), .quote,
        ])
        XCTAssertEqual(paragraphs.map { String($0.text.characters) }, ["確認項目", "送信", "改行", "復元", "検証済み"])
        XCTAssertTrue(paragraphs[1].text.runs.first?.inlinePresentationIntent?.contains(.stronglyEmphasized) == true)
        XCTAssertNil(markdownParagraphs("| 名称 | 状態 |\n| --- | --- |\n| 送信 | 完了 |"))
    }

    func testMarkdownLinksResolveFileReferencesAndKeepWebURLFragments() throws {
        let content = """
        [絶対パス](/tmp/Some%20File.swift:12:3)
        [相対パス](Sources/Main.swift#L12)
        [ファイル名](README.md:12)
        [ファイルURL](file:///tmp/literal%3A12)
        [Web](https://example.com/search?q=shiori#results)
        [別のアプリ](shiori://thread/example)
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
            let copyItem = try XCTUnwrap(menu.item(withTitle: "リンクをコピー"))
            XCTAssertTrue(copyItem.isEnabled, url.absoluteString)
        }
    }

    @MainActor
    func testMarkdownTurnRendersSplitFenceAndSelectsSeveralListItems() throws {
        _ = NSApplication.shared
        let turn = TurnItem(id: "markdown", prompt: "", sentAt: "", events: [
            AgentEventItem(type: "text", text: "導入\n\n```text\nログ調査:\n- 正規利用かは未確定。直接利用はないと"),
            AgentEventItem(type: "text", text: "断定しない。\n- 遅延配信も確認する。\n```\n\n次回の作業:\n\n- ログを集計する。\n- [結果を確認](/tmp/report.txt:10)する。\n- 手順をまとめる。"),
        ], status: "completed")
        let hosting = NSHostingView(rootView: TurnCardView(turn: turn).frame(width: 520))
        hosting.frame.size = hosting.fittingSize
        hosting.layoutSubtreeIfNeeded()

        func textViews(in view: NSView) -> [LinkTextView] {
            if let textView = view as? LinkTextView { return [textView] }
            return view.subviews.flatMap { textViews(in: $0) }
        }

        let list = "•  ログを集計する。\n•  結果を確認する。\n•  手順をまとめる。"
        let views = textViews(in: hosting)
        XCTAssertEqual(views.map(\.string), ["導入", "次回の作業:\n\(list)"])
        let textView = try XCTUnwrap(views.last)
        let link = try XCTUnwrap(textView.string.range(of: "結果を確認"))
        let linkLocation = NSRange(link, in: textView.string).location
        XCTAssertEqual(textView.textStorage?.attribute(.link, at: linkLocation, effectiveRange: nil) as? URL,
                       URL(fileURLWithPath: "/tmp/report.txt"))

        let selection = try XCTUnwrap(textView.string.range(of: list))
        textView.setSelectedRange(NSRange(selection, in: textView.string))
        XCTAssertEqual(textView.accessibilitySelectedText(), list)
    }

    @MainActor
    func testLinkTextViewHasTextKitStackAndComputesNonZeroSize() throws {
        let view = makeLinkTextView()
        XCTAssertNotNil(view.textStorage)
        XCTAssertNotNil(view.layoutManager)
        XCTAssertNotNil(view.textContainer)

        let attr = NSMutableAttributedString(
            string: "一番の違いはシェルコマンドの実行に承認を求めるかどうかと対象範囲です。agy.go を参照してください。",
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
        // 未設定（0）は既定サイズ扱い。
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
            let message = "下書きが開かなかった（直前 \(previous ?? "なし")、表示中 \(store.selectedThreadId ?? "なし")、エラー \(store.alertMessage ?? store.detailError ?? store.connectionNotice ?? "なし")）"
            XCTFail(message)
            throw ServerProcessError.message(message)
        }

        let (store, server) = try await connect()
        defer { store.shutdown(); server.stop() }
        let projectError = await store.saveProject(id: nil, name: "下書きの検証", cwd: tempDir.path, additionalDirs: [])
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

        relaunched.selectThread(first)
        _ = try await waitForSelection(in: relaunched, after: scratch)
        XCTAssertEqual(relaunched.draftPrompt, "first saved draft")
        relaunched.selectThread(second)
        _ = try await waitForSelection(in: relaunched, after: first)
        XCTAssertEqual(relaunched.draftPrompt, "second saved draft")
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
        // 既定の agy 無効化を外して偽 ACP フローを検証する。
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
        store.archiveThread(originallySelected)
        while !store.threads.contains(where: { $0.id == threadId && $0.isArchived }) && Date() < deadline {
            try await Task.sleep(for: .milliseconds(30))
        }
        let archived = try XCTUnwrap(store.threads.first { $0.id == threadId && $0.isArchived })
        XCTAssertEqual(archived.title, "typed just before archiving")
        store.unarchiveThread(archived)
        while (store.selectedThread?.id != threadId || store.selectedThread?.isArchived != false) && Date() < deadline {
            try await Task.sleep(for: .milliseconds(30))
        }
        XCTAssertEqual(store.draftPrompt, "typed just before archiving")

        // 送信直後（送信前の保存が始まる前）に終了しても、打ち込んだ指示が下書きとして残ること。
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
        XCTAssertTrue(monitor.noticeText?.contains("5 回連続") == true)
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

    private func buildGoBinary(repoRoot: URL, output: URL) throws {
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: "/usr/bin/env")
        proc.arguments = ["mise", "exec", "--", "go", "build", "-o", output.path, "./cmd/shiori"]
        proc.currentDirectoryURL = repoRoot
        var env = ProcessInfo.processInfo.environment
        env["GOTOOLCHAIN"] = "local"
        env["GOCACHE"] = "/tmp/shiori-gocache"
        env["GOMODCACHE"] = "/tmp/shiori-gomodcache"
        proc.environment = env
        let errPipe = Pipe()
        proc.standardError = errPipe
        try proc.run()
        proc.waitUntilExit()
        guard proc.terminationStatus == 0 else {
            let errText = String(data: errPipe.fileHandleForReading.readDataToEndOfFile(), encoding: .utf8) ?? ""
            throw ServerProcessError.message("go build 失敗: \(errText)")
        }
    }


    // MARK: Handoff（別のプロバイダで続ける）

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
        XCTAssertTrue(agy.memoNote?.contains("agy") == true)
        XCTAssertEqual(agy.childProviders, [.codex, .pi, .claude, .cursor])

        // 使用量上限エラー時はメモ作成をオフにする簡易引き継ぎが既定になる（切替は可能）。
        let limited = handoffSheetConfig(parentProvider: .codex, parentErrorKind: .usageLimit)
        XCTAssertTrue(limited.memoEnabled)
        XCTAssertEqual(limited.defaultMode, .quick)
        XCTAssertNotNil(limited.memoNote)
        XCTAssertTrue(limited.memoNote?.contains("使用量上限") == true)

        // 通常時でも preferredMode: .quick なら簡易引き継ぎが既定になる。
        let preferredQuick = handoffSheetConfig(parentProvider: .codex, preferredMode: .quick)
        XCTAssertEqual(preferredQuick.defaultMode, .quick)
    }

    func testResolvedHandoffPromptForQuickAndStandardModes() {
        let failedParent = ThreadItem(
            id: "failed", title: "上限", provider: .codex,
            cwd: "", createdAt: "", updatedAt: "", status: .error,
            turns: [
                TurnItem(id: "t1", prompt: "失敗した依頼", sentAt: "", events: [], status: "error", errorKind: .usageLimit)
            ],
            errorKind: .usageLimit
        )
        let idleParent = ThreadItem(
            id: "idle", title: "完了", provider: .codex,
            cwd: "", createdAt: "", updatedAt: "", status: .idle,
            turns: [
                TurnItem(id: "t1", prompt: "完了した依頼", sentAt: "", events: [], status: "completed")
            ]
        )

        // 簡易引き継ぎでは空欄でも既定指示が補われる。
        let failedDefault = resolvedHandoffPrompt(instruction: "  \n ", mode: .quick, parent: failedParent)
        XCTAssertNotNil(failedDefault)
        XCTAssertTrue(failedDefault?.contains("未完了ターン") == true)

        let idleDefault = resolvedHandoffPrompt(instruction: "", mode: .quick, parent: idleParent)
        XCTAssertNotNil(idleDefault)
        XCTAssertTrue(idleDefault?.contains("直近のやり取り") == true)

        // 入力があれば簡易引き継ぎでもそのまま使う。
        XCTAssertEqual(
            resolvedHandoffPrompt(instruction: "ここを直して", mode: .quick, parent: failedParent),
            "ここを直して"
        )

        // 通常引き継ぎでは空欄を許可しない。
        XCTAssertNil(resolvedHandoffPrompt(instruction: "   ", mode: .standard, parent: idleParent))
        XCTAssertEqual(
            resolvedHandoffPrompt(instruction: "続きをお願い", mode: .standard, parent: idleParent),
            "続きをお願い"
        )
    }

    func testHandoffLinkRowsResolveTitlesAndExtraCount() {
        let parent = ThreadItem(
            id: "parent", title: "親", provider: .codex,
            cwd: "", createdAt: "", updatedAt: "", status: .idle,
            handoffTo: ["old-child", "new-child"]
        )
        let rows = handoffLinkRows(for: parent) { id in
            id == "new-child" ? "新しい子" : nil
        }
        XCTAssertEqual(rows.count, 1)
        XCTAssertEqual(rows[0].id, "new-child")
        XCTAssertTrue(rows[0].toChild)
        XCTAssertEqual(rows[0].extraCount, 1)
        XCTAssertTrue(rows[0].label.contains("新しい子"))
        XCTAssertTrue(rows[0].label.contains("ほか 1 件"))

        let child = ThreadItem(
            id: "child", title: "子", provider: .pi,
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
            newChild: false, prompt: "次の指示"
        )
        XCTAssertEqual(params["id"] as? String, "parent")
        XCTAssertEqual(params["provider"] as? String, "pi")
        XCTAssertEqual(params["model"] as? String, "opencode-go/glm-5.3")
        XCTAssertEqual(params["effort"] as? String, "xhigh")
        XCTAssertEqual(params["turns"] as? Int, 5)
        XCTAssertEqual(params["prompt"] as? String, "次の指示")

        // agy / cursor 子は effort を送らない（NSNull）。
        let agy = APIClient.handoffParams(
            id: "parent", provider: .agy, model: "agy-model",
            effort: .high, fast: false, noMemo: true, turns: 3,
            newChild: false, prompt: "指示"
        )
        XCTAssertTrue(agy["effort"] is NSNull)

        let cursor = APIClient.handoffParams(
            id: "parent", provider: .cursor, model: "auto",
            effort: .high, fast: false, noMemo: false, turns: 5,
            newChild: false, prompt: "指示"
        )
        XCTAssertTrue(cursor["effort"] is NSNull)

        // 通常サイズの要求は 1 MiB 以内に収まる（既存保護の前提）。
        let body = try JSONSerialization.data(withJSONObject: params, options: [.withoutEscapingSlashes])
        XCTAssertLessThan(body.count, 1 << 20)

        // threads.handoff の応答デコード。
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
        // 既定の agy 無効化を外して偽 ACP フローを検証する。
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
            arguments: ["draft", "--provider", "agy", "--cwd", workDir.path, "親の作業"]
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

        // 親を実行済みにする（フェイク agy はターンを完了させる）。
        guard store.sendCurrentDraft() else {
            XCTFail("親スレッドを送信できませんでした")
            return
        }
        while !(store.selectedThread?.status == .idle && (store.selectedThread?.turns.count ?? 0) == 1) && Date() < deadline {
            try await Task.sleep(for: .milliseconds(50))
        }
        XCTAssertEqual(store.selectedThread?.status, .idle, "親ターンが完了していません")

        // ハンドオフ: 親 agy → 子 codex（メモは親 agy のため自動作成されない）。
        let error = await store.performHandoff(
            parentID: parentID,
            provider: .codex,
            model: "gpt-test",
            effort: .high,
            noMemo: true,
            turns: 5,
            prompt: "次の指示"
        )
        XCTAssertNil(error)

        // 子は自動送信され、codex（フェイク）の実行を待って完了する。
        let childID = try XCTUnwrap(store.selectedThread?.id)
        XCTAssertNotEqual(childID, parentID)
        let finish = Date().addingTimeInterval(30)
        while !(store.selectedThread?.id == childID && store.selectedThread?.status == .idle && (store.selectedThread?.turns.count ?? 0) == 1) && Date() < finish {
            try await Task.sleep(for: .milliseconds(50))
        }
        let child = try XCTUnwrap(store.selectedThread)
        XCTAssertEqual(child.status, .idle, "子が自動送信されて完了していない: \(child.status)")
        let turn = try XCTUnwrap(child.turns.first)
        XCTAssertTrue(turn.prompt.contains("## 1. 引き継ぎメモ"), "パッケージが子の最初のプロンプト: \(turn.prompt.prefix(120))")
        XCTAssertTrue(turn.prompt.contains("引き継ぎメモは作成できませんでした"))
        XCTAssertTrue(turn.prompt.contains("次の指示"))
        XCTAssertTrue(
            turn.events.contains { $0.type == "text" && ($0.text ?? "").contains("reply handoff-ok") },
            "codex の回答がターンに入っている"
        )
        // 親（agy 既定 inherit）の権限モードは子プロバイダの既定へ翻訳される。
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
            throw ServerProcessError.message("CLI 失敗: \(errText)")
        }
        return String(data: outData, encoding: .utf8) ?? ""
    }

    private func writeFakeAgyScript(at url: URL, traceFile: URL) throws {
        let script = """
        #!/usr/bin/env ruby
        require "json"
        $stdout.sync = true
        trace_path = "\(traceFile.path)"
        File.open(trace_path, "a") { |f| f.puts(ARGV[0] || "") }
        exit 0 unless ARGV[0] == "acp"
        prompt_id = nil
        $stdin.each_line do |line|
          msg = JSON.parse(line) rescue next
          method = msg["method"]
          File.open(trace_path, "a") { |f| f.puts(method) } if method
          case method
          when "initialize"
            puts JSON.generate({ jsonrpc: "2.0", id: msg["id"], result: { agentCapabilities: { promptCapabilities: { image: true } } } })
          when "session/set_model"
            puts JSON.generate({ jsonrpc: "2.0", id: msg["id"], result: {} })
          when "session/new", "session/load"
            puts JSON.generate({ jsonrpc: "2.0", id: msg["id"], result: { sessionId: "swift-acp-session" } })
          when "session/prompt"
            prompt_id = msg["id"]
            text = msg.dig("params", "prompt", 0, "text") || ""
            if text == "first prompt"
              puts JSON.generate({
                jsonrpc: "2.0",
                id: "p1",
                method: "session/request_permission",
                params: {
                  requestId: "p1",
                  title: "Fake permission",
                  options: [{ optionId: "allow", name: "Allow", kind: "allow_once" }]
                }
              })
            else
              image = msg.dig("params", "prompt", 1)
              File.open(trace_path, "a") do |f|
                f.puts(text)
                f.puts([image["mimeType"], image["data"]].join(" ")) if image && image["type"] == "image"
              end
              puts JSON.generate({
                jsonrpc: "2.0",
                method: "session/update",
                params: { update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "second answer" } } }
              })
              puts JSON.generate({ jsonrpc: "2.0", id: prompt_id, result: { stopReason: "end_turn" } })
            end
          when "session/cancel"
            puts JSON.generate({ jsonrpc: "2.0", id: prompt_id, result: { stopReason: "cancelled" } }) if prompt_id
          when nil
            if msg["id"] == "p1"
              puts JSON.generate({
                jsonrpc: "2.0",
                method: "session/update",
                params: { update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "first answer" } } }
              })
              puts JSON.generate({ jsonrpc: "2.0", id: prompt_id, result: { stopReason: "end_turn" } }) if prompt_id
            end
          end
        end
        """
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
        // 選択中スレッドがあってもプロジェクト自体はデフォルトで閉じる。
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

    func testSidebarWaitingPermissionCountAndGroupLookup() {
        let waiting = ThreadItem(
            id: "w1",
            title: "承認が必要",
            provider: .agy,
            cwd: "/tmp/a",
            createdAt: "2026-11-27T00:00:00.000Z",
            updatedAt: "2026-11-27T00:00:00.000Z",
            status: .waitingPermission
        )
        let waiting2 = ThreadItem(
            id: "w2",
            title: "もう一件",
            provider: .codex,
            cwd: "/tmp/a",
            createdAt: "2026-11-27T00:00:00.000Z",
            updatedAt: "2026-11-27T00:00:00.000Z",
            status: .waitingPermission
        )
        let idle = ThreadItem(
            id: "i1",
            title: "待機",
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
                title: "スレッド \(id)",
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

        // 初回ロードでは既存スレッドに対して通知しない
        XCTAssertTrue(tracker.ingestList([
            makeThread(id: "t-run", status: .running),
            makeThread(id: "t-wait", status: .waitingPermission),
            makeThread(id: "t-stop", status: .running),
            makeThread(id: "t-idle", status: .idle),
            makeThread(id: "t-ro", status: .running, readOnly: true),
        ]).isEmpty)

        // 詳細ポーリングで先に完了を検知した直後に一覧ポーリングが来ても二重通知しない
        let detailFinished = tracker.ingestThread(makeThread(id: "t-run", status: .idle, updatedAt: "2026-11-28T07:01:00.000Z"))
        XCTAssertEqual(detailFinished?.id, "t-run")

        // waitingPermission -> error は通知、running -> stopped と readOnly は通知しない
        let listFinished = tracker.ingestList([
            makeThread(id: "t-run", status: .idle, updatedAt: "2026-11-28T07:01:00.000Z"),
            makeThread(id: "t-wait", status: .error, updatedAt: "2026-11-28T07:01:05.000Z"),
            makeThread(id: "t-stop", status: .stopped, updatedAt: "2026-11-28T07:01:05.000Z"),
            makeThread(id: "t-idle", status: .idle),
            makeThread(id: "t-ro", status: .idle, readOnly: true),
        ])
        XCTAssertEqual(listFinished.map(\.id), ["t-wait"])

        // 同じ状態が再度来ても再通知しない
        XCTAssertTrue(tracker.ingestList([
            makeThread(id: "t-run", status: .idle, updatedAt: "2026-11-28T07:01:00.000Z"),
            makeThread(id: "t-wait", status: .error, updatedAt: "2026-11-28T07:01:05.000Z"),
        ]).isEmpty)

        // 送信直後に ingestThread(.running) を記録すれば、次の一覧更新で即 .idle でも取りこぼさない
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
    }

    func testThreadCompletionNotificationContentFormatsIdleAndError() {
        let completed = ThreadItem(
            id: "t1",
            title: "通知の実装",
            provider: .agy,
            cwd: "/Users/example/apps/shiori",
            createdAt: "2026-11-28T07:00:00.000Z",
            updatedAt: "2026-11-28T07:05:00.000Z",
            status: .idle,
            turns: [
                TurnItem(
                    id: "turn1",
                    prompt: "通知を出して",
                    sentAt: "2026-11-28T07:00:00.000Z",
                    events: [AgentEventItem(type: "text", text: "完了通知を追加しました。")],
                    status: "completed"
                )
            ],
            project: ProjectRef(id: "p1", name: "shiori")
        )
        let idlePayload = threadCompletionNotificationContent(for: completed)
        XCTAssertEqual(idlePayload.identifier, "thread-finished-t1-2026-11-28T07:05:00.000Z")
        XCTAssertEqual(idlePayload.title, "作業が完了しました（agy）")
        XCTAssertEqual(idlePayload.subtitle, "通知の実装")
        XCTAssertEqual(idlePayload.body, "完了通知を追加しました。")

        let summaryOnly = ThreadItem(
            id: "t2",
            title: "ビルド確認",
            provider: .codex,
            cwd: "/Users/example/apps/shiori",
            createdAt: "2026-11-28T07:00:00.000Z",
            updatedAt: "2026-11-28T07:06:00.000Z",
            status: .error,
            turns: [],
            project: ProjectRef(id: "p1", name: "shiori")
        )
        let errorPayload = threadCompletionNotificationContent(for: summaryOnly)
        XCTAssertEqual(errorPayload.title, "エラーで終了しました（codex）")
        XCTAssertEqual(errorPayload.subtitle, "ビルド確認")
        XCTAssertEqual(errorPayload.body, "shiori")
    }

    func testSkillInvocationAndTriggerDetection() {
        XCTAssertEqual(skillInvocationText(name: "project-commit", provider: .codex), "$project-commit")
        XCTAssertEqual(skillInvocationText(name: "project-commit", provider: .pi), "/skill:project-commit")
        XCTAssertEqual(skillInvocationText(name: "project-commit", provider: .claude), "/project-commit")
        XCTAssertEqual(skillInvocationText(name: "project-commit", provider: .cursor), "/project-commit")
        XCTAssertEqual(skillInvocationText(name: "project-commit", provider: .agy), "/project-commit")

        // 先頭 `/` でトリガー検出
        let m1 = detectSkillTrigger(in: "/com", cursorUTF16: 4, provider: .claude)
        XCTAssertEqual(m1, SkillTriggerMatch(range: NSRange(location: 0, length: 4), query: "com", trigger: "/"))

        // codex は `$` と `/` の両方で検出
        let m2 = detectSkillTrigger(in: "依頼 $rev", cursorUTF16: 7, provider: .codex)
        XCTAssertEqual(m2, SkillTriggerMatch(range: NSRange(location: 3, length: 4), query: "rev", trigger: "$"))
        XCTAssertNil(detectSkillTrigger(in: "依頼 $rev", cursorUTF16: 7, provider: .claude))

        // pi は `/skill:` プレフィックスを剥がして絞り込みクエリにする
        let m3 = detectSkillTrigger(in: "/skill:rev", cursorUTF16: 10, provider: .pi)
        XCTAssertEqual(m3, SkillTriggerMatch(range: NSRange(location: 0, length: 10), query: "rev", trigger: "/"))

        // URL やパスの途中の `/` では誤爆しない
        XCTAssertNil(detectSkillTrigger(in: "https://example.com/foo", cursorUTF16: 23, provider: .claude))
        XCTAssertNil(detectSkillTrigger(in: "/foo/bar", cursorUTF16: 8, provider: .claude))

        // フィルタ順: 名前前方一致 -> 名前部分一致 -> 説明一致
        let skills = [
            SkillOption(name: "z-helper", description: "commit helper", source: "user"),
            SkillOption(name: "project-commit", description: "git workflow", source: "user"),
            SkillOption(name: "commit-check", description: "lint", source: "project"),
        ]
        let filtered = filterSkillOptions(skills, query: "commit")
        XCTAssertEqual(filtered.map(\.name), ["commit-check", "project-commit", "z-helper"])

        // 選択適用: プロバイダ別のネイティブ記法に置換し末尾スペースを付与
        let match = try! XCTUnwrap(detectSkillTrigger(in: "修正して /com", cursorUTF16: 9, provider: .codex))
        let appliedCodex = applySkillSelection(skills[1], match: match, in: "修正して /com", provider: .codex)
        XCTAssertEqual(appliedCodex.text, "修正して $project-commit ")
        XCTAssertEqual(appliedCodex.cursorUTF16, ("修正して $project-commit " as NSString).length)

        let piMatch = try! XCTUnwrap(detectSkillTrigger(in: "/com", cursorUTF16: 4, provider: .pi))
        let appliedPi = applySkillSelection(skills[1], match: piMatch, in: "/com よろしく", provider: .pi)
        XCTAssertEqual(appliedPi.text, "/skill:project-commit よろしく")
        XCTAssertEqual(appliedPi.cursorUTF16, ("/skill:project-commit" as NSString).length)
    }

    func testErrorKindDecodingLegacyFallbackAndNotification() throws {
        // 構造化エラー（種別・メッセージ・リセット時刻）を正しくデコードできる
        let structuredJSON = """
        {
          "id": "err-1", "title": "Codex 実行", "provider": "codex",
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
        XCTAssertEqual(thread.resolvedErrorKind?.label, "使用量上限")

        let notif = threadCompletionNotificationContent(for: thread)
        XCTAssertEqual(notif.title, "エラー: 使用量上限（codex）")
        XCTAssertTrue(notif.body.contains("usage limit"))

        // 種別が無い古い error スレッドは unknown として扱う
        let legacyJSON = """
        {
          "id": "err-old", "title": "古いエラー", "provider": "codex",
          "updatedAt": "2026-11-28T10:00:00.000Z", "status": "error"
        }
        """.data(using: .utf8)!
        let legacy = try JSONDecoder().decode(ThreadItem.self, from: legacyJSON)
        XCTAssertNil(legacy.errorKind)
        XCTAssertEqual(legacy.resolvedErrorKind, .unknown)

        // 未知の errorKind 文字列でもクラッシュせず unknown へフォールバックする
        let futureJSON = """
        {
          "id": "err-future", "title": "将来の種別", "provider": "claude",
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
            title: "エラーになったスレッド",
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
        XCTAssertLessThan(window.contentMinSize.height, 1000, "エラーバナーでウィンドウ最小高さが膨張してはならない: contentMinSize=\(window.contentMinSize) frame=\(window.frame)")
        XCTAssertLessThan(window.frame.height, 1000, "エラーバナーでウィンドウ高さが膨張してはならない: frame=\(window.frame)")
    }
    func testDisabledProviderContracts() {
        // 既定は無効化なし。
        XCTAssertEqual(ProviderKind.disabled, [])
        for provider in ProviderKind.allCases {
            XCTAssertFalse(provider.isDisabled, "\(provider) must stay enabled by default")
        }
        XCTAssertEqual(ProviderKind.enabledDefault(nil), .codex)
        XCTAssertEqual(ProviderKind.enabledDefault(.agy), .agy)
        // ハンドオフ先候補には既定で agy が含まれる（親 agy のみメモ作成不可は維持）。
        XCTAssertTrue(handoffSheetConfig(parentProvider: .codex).childProviders.contains(.agy))
        XCTAssertFalse(handoffSheetConfig(parentProvider: .agy).childProviders.contains(.agy))
        // 無効化リストに入れたプロバイダは既定値にもハンドオフ先にも選べない。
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
        XCTAssertEqual(status.label, "承認できず終了")
        XCTAssertFalse(status.isActive)
    }

    func testThreadItemDecodesQueuedMessagesAndCount() throws {
        let json = """
        {
          "id": "th-1",
          "title": "テスト",
          "provider": "codex",
          "cwd": "/tmp",
          "createdAt": "2026-12-01T00:00:00Z",
          "updatedAt": "2026-12-01T00:00:00Z",
          "status": "running",
          "turns": [],
          "queuedMessages": [
            {"id": "q-1", "prompt": "次の指示", "createdAt": "2026-12-01T00:00:01Z"}
          ]
        }
        """
        let item = try JSONDecoder().decode(ThreadItem.self, from: Data(json.utf8))
        XCTAssertNil(item.canSteerQueued)
        XCTAssertTrue(item.allowsQueuedSteer)
        XCTAssertEqual(item.queuedMessages?.count, 1)
        XCTAssertEqual(item.queuedMessages?.first?.prompt, "次の指示")
        XCTAssertEqual(item.effectiveQueuedCount, 1)

        let listJson = """
        {
          "id": "th-2",
          "title": "一覧",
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
        // 同一ターンに crit 接続ログがある場合: sleep + cat/tail で監視していれば crit 待ち
        XCTAssertTrue(isCritWaitPollingCommand("sleep 600; cat /tmp/crit-mm.out", hasCritConnection: true))
        XCTAssertTrue(isCritWaitPollingCommand("sleep 60 && tail -5 /tmp/crit.out", hasCritConnection: true))
        // 接続ログがなくても、コマンド自体が crit を参照していれば crit 待ち
        XCTAssertTrue(isCritWaitPollingCommand("sleep 600; cat /tmp/crit-mm.out", hasCritConnection: false))
        // crit も接続ログもない sleep は crit 待ちではない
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
        // 実案件の再現: crit はバックグラウンド済みで、実行中は sleep + cat の監視ループ。
        // 直前の cat の出力に crit デーモンへの接続ログだけが残る。
        let turn = TurnItem(
            id: "t1",
            prompt: "レビューして",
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
            prompt: "レビューして",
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

        // 完了・実行中のターンでは出ない
        var completed = turn
        completed.status = "completed"
        XCTAssertNil(critWaitRecoveryHint(in: completed))
        // crit 無関係の停止ターンでも出ない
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
            prompt: "レビューして",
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

        XCTAssertEqual(formatElapsedDuration(9), "9秒")
        XCTAssertEqual(formatElapsedDuration(312), "5分12秒")
        XCTAssertEqual(formatElapsedDuration(3665), "1時間01分")
    }

    func testRunningActivityDecodesSidebarSummaryWithoutTurnHistory() throws {
        let data = Data(#"""
            {
              "id":"th-search","title":"検索","provider":"codex","status":"running",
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
        XCTAssertEqual(formatElapsedDuration(now.timeIntervalSince(try XCTUnwrap(scan.startedAt))), "1時間15分")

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
          {"type": "text", "text": "まず調査します。"},
          {
            "type": "raw",
            "line": "追加指示: テストも書いて",
            "subtype": "steer",
            "prompt": "テストも書いて",
            "sentAt": "2026-12-02T01:02:03.000Z",
            "attachments": "[{\\"text\\":\\"補足メモ\\"}]"
          },
          {"type": "text", "text": "承知しました。テストも追加します。"}
        ]
        """
        let events = try JSONDecoder().decode([AgentEventItem].self, from: Data(json.utf8))
        let organized = organizeTurnEvents(events)

        XCTAssertTrue(organized.otherRaw.isEmpty)
        XCTAssertEqual(organized.messages.compactMap(\.text), ["まず調査します。", "承知しました。テストも追加します。"])
        XCTAssertEqual(organized.segments.count, 2)
        XCTAssertNil(organized.segments[0].steer)
        XCTAssertEqual(organized.segments[0].messages.compactMap(\.text), ["まず調査します。"])
        XCTAssertEqual(organized.segments[1].steer?.prompt, "テストも書いて")
        XCTAssertEqual(organized.segments[1].steer?.sentAt, "2026-12-02T01:02:03.000Z")
        XCTAssertEqual(organized.segments[1].steer?.attachments?.first?.text, "補足メモ")
        XCTAssertEqual(organized.segments[1].messages.compactMap(\.text), ["承知しました。テストも追加します。"])

        let beforeTurn = TurnItem(id: "t1", prompt: "開始", sentAt: "2026-12-02T01:00:00Z", events: [events[0]], status: "running")
        let afterTurn = TurnItem(id: "t1", prompt: "開始", sentAt: "2026-12-02T01:00:00Z", events: [events[0], events[1]], status: "running")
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

        // 1. セッション未確立の下書きでは警告なしで即変更される
        let store = AppStore()
        store.selectedThreadId = draftThread.id
        store.selectedThread = draftThread
        store.draftProvider = .agy
        store.requestProviderChange(to: .codex)
        XCTAssertNil(store.pendingConfirmation)
        XCTAssertEqual(store.draftProvider, .codex)

        // 2. セッション中は確認ダイアログを出し、キャンセル時は変更されない
        store.selectedThreadId = activeSessionThread.id
        store.selectedThread = activeSessionThread
        store.draftProvider = .agy
        let revBefore = store.providerPickerRevision
        store.requestProviderChange(to: .codex)
        XCTAssertEqual(
            store.pendingConfirmation,
            .switchProvider(threadId: activeSessionThread.id, from: .agy, to: .codex)
        )
        XCTAssertEqual(store.draftProvider, .agy)
        XCTAssertEqual(store.providerPickerRevision, revBefore + 1)

        store.pendingConfirmation = nil
        XCTAssertEqual(store.draftProvider, .agy)

        // 3. 承認すると変更が適用される
        store.requestProviderChange(to: .codex)
        store.confirmPendingAction()
        XCTAssertNil(store.pendingConfirmation)
        XCTAssertEqual(store.draftProvider, .codex)

        // 4. 確認待ち中に別スレッドへ切り替わった場合は誤適用しない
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
        let families = groupAgyModels(agyOptions)
        XCTAssertEqual(families.first?.defaultModelId, "gemini-4-neon-high")
        let decomposed = decomposeAgyModel(modelId: "gemini-4-neon", options: agyOptions)
        XCTAssertEqual(decomposed.baseId, "gemini-4-neon")
        XCTAssertEqual(decomposed.effort, .high)
        XCTAssertEqual(resolveAgyModel(baseId: "gemini-4-neon", effort: nil, options: agyOptions), "gemini-4-neon-high")
    }

    @MainActor
    func testLastModelSettingsInheritanceAndPersistence() {
        let catalog = ModelCatalog(
            codex: [
                ModelOption(id: "gpt-5.4", label: "GPT-5.4"),
                ModelOption(id: "gpt-6.1-sol", label: "GPT-6.1 Sol"),
            ],
            pi: [ModelOption(id: "opencode-go/glm-5.3", label: "GLM 5.3")],
            agy: [
                ModelOption(id: "gemini-4-neon-low", label: "Gemini 4 Neon (Low)"),
                ModelOption(id: "gemini-4-neon-medium", label: "Gemini 4 Neon (Medium)"),
                ModelOption(id: "gemini-4-neon-high", label: "Gemini 4 Neon (High)"),
            ],
            claude: [ModelOption(id: "opus", label: "Opus"), ModelOption(id: "sonnet", label: "Sonnet")],
            cursor: [ModelOption(id: "auto", label: "Auto")]
        )

        // 1. 最後の設定がないときは推論量デフォルトが High、許可モードは inherit になる
        let initial = resolveNewSessionSettings(last: nil, catalog: catalog, recentModels: { _ in [] })
        XCTAssertEqual(initial.provider, .agy)
        XCTAssertEqual(initial.editorModel, "gemini-4-neon")
        XCTAssertEqual(initial.editorEffort, .high)
        XCTAssertEqual(initial.wireModel, "gemini-4-neon-high")
        XCTAssertEqual(initial.permissionMode, .inherit)

        // 2. 最後に設定されたモデル・許可モード設定をそのまま引き継ぐ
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

        // 旧形式（defaultProvider 等を含む）の ProjectItem JSON も後方互換でデコードできる
        let legacyProjectJSON = Data(#"{"id":"p1","name":"proj","cwd":"/tmp/proj","defaultProvider":"agy","defaultModel":"gemini-4-neon-low","defaultEffort":"low","defaultFast":true,"defaultPermissionMode":"agy_plan","createdAt":"2026-01-01T00:00:00.000Z"}"#.utf8)
        let decodedLegacyProject = try? JSONDecoder().decode(ProjectItem.self, from: legacyProjectJSON)
        XCTAssertEqual(decodedLegacyProject?.id, "p1")
        XCTAssertEqual(decodedLegacyProject?.name, "proj")
        XCTAssertEqual(decodedLegacyProject?.cwd, "/tmp/proj")

        // 旧形式（permissionMode キーなし）の JSON も後方互換でデコードできる
        let legacyJSON = Data(#"{"provider":"claude","model":"sonnet","effort":"high","hasExplicitEffort":true,"fast":false}"#.utf8)
        let decodedLegacy = try? JSONDecoder().decode(LastModelSettings.self, from: legacyJSON)
        XCTAssertEqual(decodedLegacy?.provider, .claude)
        XCTAssertNil(decodedLegacy?.permissionMode)

        // プロバイダ切替時の許可モード変換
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

        // プロバイダ別の既定権限モード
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

        // 3. AppStore 経由で永続化・復元でき、空の下書きへ引き継がれる（非空の下書きは上書きしない）
        let suite = "shiori.tests.lastModel.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        defer { defaults.removePersistentDomain(forName: suite) }

        let store1 = AppStore(defaults: defaults)
        store1.modelCatalog = catalog
        let editingThread = ThreadItem(
            id: "d-edit", title: "編集中", provider: .claude, cwd: "/tmp/proj",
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
        // 別のモデルに変えても選択中の許可モードが維持される
        store1.draftModel = "opus"
        store1.recordCurrentEditorModelSettings()

        let store2 = AppStore(defaults: defaults)
        store2.modelCatalog = catalog
        XCTAssertEqual(store2.lastModelSettings?.provider, .claude)
        XCTAssertEqual(store2.lastModelSettings?.model, "opus")
        XCTAssertEqual(store2.lastModelSettings?.effort, .high)
        XCTAssertEqual(store2.lastModelSettings?.permissionMode, .claudeAcceptEdits)

        let emptyDraft = ThreadItem(
            id: "d-empty", title: "無題の下書き", provider: .agy, cwd: "/tmp/proj",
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
            id: "d-text", title: "書きかけ", provider: .codex, cwd: "/tmp/proj",
            createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-02T00:00:00Z",
            status: .draft, permissionMode: .sandboxReadOnly,
            draft: DraftPayload(prompt: "作業中", provider: .codex, model: "gpt-5.4")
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
        let message = String(repeating: "xcodebuild -destination platform=macOS \n", count: 20) + "最後の行"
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
            PermissionOption(optionId: "allow_always", name: "常に許可", kind: "allow_always"),
            PermissionOption(optionId: "allow_once", name: "1回許可", kind: "allow_once"),
            PermissionOption(optionId: "reject_once", name: "拒否", kind: "reject_once"),
        ]
        XCTAssertEqual(resolveApprovalOption(in: options)?.optionId, "allow_once")
        XCTAssertEqual(resolveRejectionOption(in: options)?.optionId, "reject_once")

        let codexOptions = [
            PermissionOption(optionId: "accept", name: "このターン中は許可", kind: "allow_once"),
            PermissionOption(optionId: "decline", name: "拒否", kind: "reject_once"),
        ]
        XCTAssertEqual(resolveApprovalOption(in: codexOptions)?.optionId, "accept")
        XCTAssertEqual(resolveRejectionOption(in: codexOptions)?.optionId, "decline")

        let turn = TurnItem(
            id: "turn-1",
            prompt: "実行して",
            sentAt: "2026-12-02T00:00:00Z",
            events: [
                AgentEventItem(type: "permission", requestId: "req-done", title: "回答済み", options: options, decision: "allow_once"),
                AgentEventItem(type: "permission", requestId: "req-auto", title: "自動許可", options: options, autoApproved: true),
                AgentEventItem(
                    type: "permission", requestId: "req-open", title: "pwd && git status", options: options,
                    commandCandidates: ["pwd", "git status"]
                ),
            ],
            status: "running"
        )
        let threadA = ThreadItem(
            id: "th-a", title: "スレッドA", provider: .agy, cwd: "/repo",
            createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-02T00:01:00Z",
            status: .waitingPermission, turns: [turn], project: ProjectRef(id: "p1", name: "shiori")
        )
        let extracted = extractPendingPermissionRequests(from: threadA)
        XCTAssertEqual(extracted.count, 1)
        XCTAssertEqual(extracted[0].requestId, "req-open")
        XCTAssertEqual(extracted[0].projectName, "shiori")
        XCTAssertEqual(extracted[0].commandCandidates, ["pwd", "git status"])

        let secondPopup = PendingPermissionRequest(
            threadId: "th-b", threadTitle: "スレッドB", projectName: "shiori",
            provider: .codex, turnId: "turn-2", requestId: "req-open-2",
            title: "コマンド実行", options: codexOptions
        )
        let both = extracted + [secondPopup]

        // 閉じていないリクエストは作業中セッションを含めてすべて出る（2個以上もそのまま出る）
        XCTAssertEqual(visiblePermissionPopups(from: both, dismissedKeys: []).map(\.requestId), ["req-open", "req-open-2"])
        // 「閉じる」したリクエストだけ除外される
        XCTAssertEqual(visiblePermissionPopups(from: both, dismissedKeys: [extracted[0].id]).map(\.requestId), ["req-open-2"])

        // AppStore で作業中セッションを開いていてもポップアップが出る
        let store = AppStore()
        store.selectedThreadId = "th-a"
        store.pendingPermissionPopups = both
        XCTAssertEqual(store.visiblePermissionPopups.map(\.requestId), ["req-open", "req-open-2"])
        store.dismissPermissionPopup(id: extracted[0].id)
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

        // ピン留めした順を保持し、末尾スラッシュの差異は同一パスとして扱う
        pinning.toggle(groupId: "/tmp/c/")
        pinning.toggle(groupId: "/tmp/a")
        XCTAssertTrue(pinning.isPinned(groupId: "/tmp/c"))
        XCTAssertTrue(pinning.isPinned(groupId: "/tmp/a/"))
        XCTAssertEqual(pinning.pinnedIds, ["/tmp/c", "/tmp/a"])

        let ordered = pinning.ordered(["/tmp/a", "/tmp/b", "/tmp/c", "/tmp/d"], id: { $0 })
        XCTAssertEqual(ordered, ["/tmp/c", "/tmp/a", "/tmp/b", "/tmp/d"])

        // 作業ディレクトリ変更時は順位を保って移行する
        pinning.migrate(from: "/tmp/c", to: "/tmp/c-moved/")
        XCTAssertEqual(pinning.pinnedIds, ["/tmp/c-moved", "/tmp/a"])
        XCTAssertFalse(pinning.isPinned(groupId: "/tmp/c"))
        XCTAssertTrue(pinning.isPinned(groupId: "/tmp/c-moved"))

        // 移行先がすでにピン済みなら重複せず統合される
        pinning.migrate(from: "/tmp/c-moved", to: "/tmp/a")
        XCTAssertEqual(pinning.pinnedIds, ["/tmp/a"])

        // UserDefaults への永続化と復元
        let suite = "shiori.tests.pinning.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        defer { defaults.removePersistentDomain(forName: suite) }

        pinning.toggle(groupId: "/tmp/b")
        pinning.save(to: defaults)
        let loaded = SidebarProjectPinning.load(from: defaults)
        XCTAssertEqual(loaded.pinnedIds, ["/tmp/a", "/tmp/b"])

        // ピン解除で末尾へ戻る
        var mutableLoaded = loaded
        mutableLoaded.toggle(groupId: "/tmp/a/")
        XCTAssertEqual(mutableLoaded.pinnedIds, ["/tmp/b"])

        // プロジェクト行のピン留め／解除ボタンのアイコン表示切替
        XCTAssertNil(sidebarProjectPinButtonIcon(isPinned: false, isHovered: false))
        XCTAssertEqual(sidebarProjectPinButtonIcon(isPinned: false, isHovered: true), "pin")
        XCTAssertEqual(sidebarProjectPinButtonIcon(isPinned: true, isHovered: false), "pin.fill")
        XCTAssertEqual(sidebarProjectPinButtonIcon(isPinned: true, isHovered: true), "pin.slash")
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

        // 古い順番で保存済みのキャッシュを読み込んでも正しい順に並ぶこと
        let legacySnapshots = ["agy": QuotaSnapshot(rows: unsorted, fetchedAt: Date(timeIntervalSince1970: 100))]
        defaults.set(try JSONEncoder().encode(legacySnapshots), forKey: "shiori.quotaSnapshots.v1")
        let restored = AppStore(defaults: defaults)
        XCTAssertEqual(
            restored.quotaSnapshots["agy"]?.rows.map(\.window),
            ["3p-5h", "3p-weekly", "gemini-5h", "gemini-weekly"]
        )

        // recordQuota でも同じ順に並ぶこと
        restored.recordQuota(unsorted, fetchedAt: Date(timeIntervalSince1970: 200))
        XCTAssertEqual(
            restored.quotaSnapshots["agy"]?.rows.map(\.window),
            ["3p-5h", "3p-weekly", "gemini-5h", "gemini-weekly"]
        )
    }

    func testQuotaRemainingTimeTextAndPercent() throws {
        let now = try XCTUnwrap(parseISO8601Date("2030-01-01T00:00:00Z"))
        let inDays = try XCTUnwrap(parseISO8601Date("2030-01-05T12:00:00Z"))
        let inHours = try XCTUnwrap(parseISO8601Date("2030-01-01T01:30:00Z"))
        let inMinutes = try XCTUnwrap(parseISO8601Date("2030-01-01T00:30:00Z"))
        let past = try XCTUnwrap(parseISO8601Date("2029-12-31T23:30:00Z"))

        XCTAssertEqual(quotaRemainingTimeText(until: inDays, now: now), "あと4日12時間")
        XCTAssertEqual(quotaRemainingTimeText(until: inHours, now: now), "あと1時間30分")
        XCTAssertEqual(quotaRemainingTimeText(until: inMinutes, now: now), "あと30分")
        XCTAssertEqual(quotaRemainingTimeText(until: past, now: now), "経過済み")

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
    func testAppStoreGroupedThreadsOrdersPinnedProjectsFirstAndPersists() throws {
        let suite = "shiori.tests.storePinning.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        defer { defaults.removePersistentDomain(forName: suite) }

        let projA = ProjectItem(id: "p-a", name: "alpha", cwd: "/tmp/alpha")
        let projB = ProjectItem(id: "p-b", name: "beta", cwd: "/tmp/beta")
        let unregisteredThread = ThreadItem(
            id: "t-unreg", title: "未登録の作業", provider: .codex, cwd: "/tmp/gamma",
            createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-02T00:00:00Z", status: .idle
        )
        let alphaThread = ThreadItem(
            id: "t-alpha", title: "alpha の調査", provider: .codex, cwd: "/tmp/alpha",
            createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-02T00:01:00Z", status: .idle
        )

        let store1 = AppStore(defaults: defaults)
        store1.projects = [projA, projB]
        store1.threads = [alphaThread, unregisteredThread]
        XCTAssertEqual(store1.groupedThreads.map(\.id), ["/tmp/alpha", "/tmp/beta", "/tmp/gamma"])
        XCTAssertEqual(store1.groupedThreads.map(\.isPinned), [false, false, false])

        // 未登録ディレクトリと登録済みプロジェクトをピン留め
        store1.toggleProjectPin(groupId: "/tmp/gamma")
        store1.toggleProjectPin(groupId: "/tmp/beta")
        XCTAssertEqual(store1.groupedThreads.map(\.id), ["/tmp/gamma", "/tmp/beta", "/tmp/alpha"])
        XCTAssertEqual(store1.groupedThreads.map(\.isPinned), [true, true, false])

        // 検索時も一致したグループの中でピン留めが上に来る
        store1.searchQuery = "a"
        XCTAssertEqual(store1.groupedThreads.map(\.id), ["/tmp/gamma", "/tmp/beta", "/tmp/alpha"])
        store1.searchQuery = "beta"
        XCTAssertEqual(store1.groupedThreads.map(\.id), ["/tmp/beta"])
        store1.searchQuery = ""

        // ピン留めしたプロジェクト配下のスレッド更新もそのまま groupedThreads に反映される
        var updatedAlpha = alphaThread
        updatedAlpha.title = "更新後のタイトル"
        updatedAlpha.status = .waitingPermission
        store1.toggleProjectPin(groupId: "/tmp/alpha")
        store1.threads = [updatedAlpha, unregisteredThread]
        let pinnedAlpha = try XCTUnwrap(store1.groupedThreads.first(where: { $0.id == "/tmp/alpha" }))
        XCTAssertTrue(pinnedAlpha.isPinned)
        XCTAssertEqual(pinnedAlpha.threads.map(\.title), ["更新後のタイトル"])
        XCTAssertEqual(pinnedAlpha.threads.map(\.status), [.waitingPermission])
        store1.toggleProjectPin(groupId: "/tmp/alpha")

        // 別インスタンスでも永続化されたピン留め順が復元される
        let store2 = AppStore(defaults: defaults)
        store2.projects = [projA, projB]
        store2.threads = [alphaThread, unregisteredThread]
        XCTAssertEqual(store2.groupedThreads.map(\.id), ["/tmp/gamma", "/tmp/beta", "/tmp/alpha"])
        XCTAssertEqual(store2.groupedThreads.map(\.isPinned), [true, true, false])

        // ピン解除で元の並びへ戻る
        store2.toggleProjectPin(groupId: "/tmp/gamma")
        XCTAssertEqual(store2.groupedThreads.map(\.id), ["/tmp/beta", "/tmp/alpha", "/tmp/gamma"])
        XCTAssertEqual(store2.groupedThreads.map(\.isPinned), [true, false, false])
    }

    @MainActor
    func testMarkdownPhase1TypographyThematicBreakReferenceLinksAndTaskLists() throws {
        let md = """
        最初の段落で `inline_code` を参照します。

        ## セクション見出し

        - [ ] 未完了タスク
        - [x] 完了タスクと [結果][ref]

        ---

        > 引用ブロック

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

        let attr = markdownAttributedText(md, cwd: "/project", fontSize: 13)
        let plain = attr.string

        // インラインコード属性と 0.92x 等幅フォント
        let codeRange = try XCTUnwrap(plain.range(of: "inline_code"))
        let codeLoc = NSRange(codeRange, in: plain).location
        XCTAssertEqual(attr.attribute(.shioriInlineCode, at: codeLoc, effectiveRange: nil) as? Bool, true)

        // 見出し前余白（先頭以外の見出し）と見出し直後の詰まった余白
        let headingRange = try XCTUnwrap(plain.range(of: "セクション見出し"))
        let headingStyle = try XCTUnwrap(
            attr.attribute(.paragraphStyle, at: NSRange(headingRange, in: plain).location, effectiveRange: nil) as? NSParagraphStyle
        )
        XCTAssertEqual(headingStyle.paragraphSpacingBefore, 18, accuracy: 0.01)
        XCTAssertEqual(headingStyle.paragraphSpacing, 6, accuracy: 0.01)

        // 連続リスト項目間は 4pt、末尾は 12pt
        let task1Range = try XCTUnwrap(plain.range(of: "未完了タスク"))
        let task1Style = try XCTUnwrap(
            attr.attribute(.paragraphStyle, at: NSRange(task1Range, in: plain).location, effectiveRange: nil) as? NSParagraphStyle
        )
        XCTAssertEqual(task1Style.paragraphSpacing, 4, accuracy: 0.01)
        XCTAssertTrue(plain.contains("☐  未完了タスク"))
        XCTAssertTrue(plain.contains("☑  完了タスクと 結果"))

        let task2Range = try XCTUnwrap(plain.range(of: "☑  完了タスク"))
        let task2Style = try XCTUnwrap(
            attr.attribute(.paragraphStyle, at: NSRange(task2Range, in: plain).location, effectiveRange: nil) as? NSParagraphStyle
        )
        XCTAssertEqual(task2Style.paragraphSpacing, 12, accuracy: 0.01)

        // 水平線をまたいだドラッグ選択（単一 LinkTextView 維持）
        let textView = makeLinkTextView()
        textView.textStorage?.setAttributedString(attr)
        let crossStart = try XCTUnwrap(plain.range(of: "結果")).lowerBound
        let crossEnd = try XCTUnwrap(plain.range(of: "引用ブロック")).upperBound
        let crossRange = NSRange(crossStart..<crossEnd, in: plain)
        textView.setSelectedRange(crossRange)
        XCTAssertEqual(textView.accessibilitySelectedText(), String(plain[crossStart..<crossEnd]))

        // 水平線をまたぐ参照リンクが解決されたまま維持される
        let refRange = try XCTUnwrap(plain.range(of: "結果"))
        let refURL = attr.attribute(.link, at: NSRange(refRange, in: plain).location, effectiveRange: nil) as? URL
        XCTAssertEqual(refURL, URL(string: "https://example.com/result"))

        // 水平線と引用の属性
        let ruleRange = try XCTUnwrap(plain.range(of: "---"))
        XCTAssertEqual(attr.attribute(.shioriThematicBreak, at: NSRange(ruleRange, in: plain).location, effectiveRange: nil) as? Bool, true)

        let quoteRange = try XCTUnwrap(plain.range(of: "引用ブロック"))
        let quoteLoc = NSRange(quoteRange, in: plain).location
        XCTAssertEqual(attr.attribute(.shioriBlockQuote, at: quoteLoc, effectiveRange: nil) as? Bool, true)
        let quoteStyle = try XCTUnwrap(attr.attribute(.paragraphStyle, at: quoteLoc, effectiveRange: nil) as? NSParagraphStyle)
        XCTAssertEqual(quoteStyle.headIndent, 14, accuracy: 0.01)

        // Setext 見出しは水平線ではなく見出しとして解釈される
        let setext = try XCTUnwrap(markdownParagraphs("Setext 見出し\n---\n\n本文"))
        XCTAssertEqual(setext.map(\.style), [.heading(2), .body])

        // 表を含む断片は現行どおり全体フォールバック（nil）
        XCTAssertNil(markdownParagraphs("## タイトル\n\n| A | B |\n| --- | --- |\n| 1 | 2 |"))
    }

    @MainActor
    func testMarkdownThematicBreakFillsProposedWidth() throws {
        let view = makeLinkTextView()
        for markdown in ["---", "短い段落\n\n---"] {
            view.textStorage?.setAttributedString(markdownAttributedText(markdown, cwd: "/repo", fontSize: 13))
            for width: CGFloat in [120, 600] {
                XCTAssertEqual(try XCTUnwrap(linkTextSize(view, proposedWidth: width)).width, width)
            }
        }
        view.textStorage?.setAttributedString(markdownAttributedText("短い段落", cwd: "/repo", fontSize: 13))
        XCTAssertLessThan(try XCTUnwrap(linkTextSize(view, proposedWidth: 600)).width, 600)
    }

    func testComputeMarkdownTableColumnWidths() {
        XCTAssertEqual(computeMarkdownTableColumnWidths(idealWidths: [], availableWidth: 600), [])

        // 全列が利用可能幅に収まる場合は希望幅をそのまま返す（無駄に引き伸ばさない）
        let compact = computeMarkdownTableColumnWidths(idealWidths: [40, 120, 180], availableWidth: 600)
        XCTAssertEqual(compact, [40, 120, 180])

        // 添付画面のような「狭い列 + 中程度の列 + 長文列」では狭い列を潰さず長文列へ残余幅を寄せる
        let mixed = computeMarkdownTableColumnWidths(idealWidths: [36, 190, 1800], availableWidth: 680)
        XCTAssertEqual(mixed.count, 3)
        XCTAssertEqual(mixed[0], 36)
        XCTAssertEqual(mixed[1], 190)
        XCTAssertEqual(mixed[2], 454)
        XCTAssertLessThanOrEqual(mixed.reduce(0, +), 680)

        // 広い列が複数ある場合は均等に潰しすぎず配分する
        let twoWide = computeMarkdownTableColumnWidths(idealWidths: [400, 1600], availableWidth: 680)
        XCTAssertEqual(twoWide.count, 2)
        XCTAssertGreaterThan(twoWide[0], 180)
        XCTAssertGreaterThan(twoWide[1], twoWide[0])
        XCTAssertLessThanOrEqual(twoWide.reduce(0, +), 680)

        // 多列で最小幅合計が利用可能幅を超える場合は最小幅を維持して横スクロールに逃がす
        let manyCols = computeMarkdownTableColumnWidths(
            idealWidths: Array(repeating: 200, count: 10),
            availableWidth: 600,
            minColumnWidth: 88
        )
        XCTAssertEqual(manyCols, Array(repeating: 88, count: 10))
    }

    func testMarkdownSegmentsParseTablesWithSurroundingBlocksAndReferenceLinks() throws {
        let md = """
        ## 変更概要

        | # | 指摘 | 修正 |
        | :--- | :---: | ---: |
        | 1 | `code` と **bold** | [詳細][ref] |
        | 2 | | 空セルの次 |
        | | | |
        | 4 | a\\|b | 通常セル |

        履歴スキーマは無変更です。[参照][ref]

        ## 検証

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
        XCTAssertEqual(String(before[0].text.characters), "変更概要")

        guard case .table(let firstTable) = segments[1] else {
            return XCTFail("expected first table")
        }
        XCTAssertEqual(firstTable.alignments, [.left, .center, .right])
        XCTAssertEqual(firstTable.header.map { String($0.characters) }, ["#", "指摘", "修正"])
        XCTAssertEqual(firstTable.rows.count, 4)
        XCTAssertEqual(firstTable.rows[0].map { String($0.characters) }, ["1", "code と bold", "詳細"])
        XCTAssertEqual(firstTable.rows[1].map { String($0.characters) }, ["2", "", "空セルの次"])
        XCTAssertEqual(firstTable.rows[2].map { String($0.characters) }, ["", "", ""])
        XCTAssertEqual(firstTable.rows[3].map { String($0.characters) }, ["4", "a|b", "通常セル"])

        // セル内の参照リンクとインラインコードが保持されている
        let cellLink = firstTable.rows[0][2].runs.compactMap(\.link).first
        XCTAssertEqual(cellLink, URL(string: "https://example.com/spec"))
        XCTAssertTrue(firstTable.rows[0][1].runs.contains { $0.inlinePresentationIntent?.contains(.code) == true })
        XCTAssertTrue(firstTable.rows[0][1].runs.contains { $0.inlinePresentationIntent?.contains(.stronglyEmphasized) == true })

        // 表の後ろの段落・参照リンク・見出しも壊れず復元される
        guard case .paragraphs(let middle) = segments[2] else {
            return XCTFail("expected paragraphs after table")
        }
        XCTAssertEqual(middle.map(\.style), [.body, .heading(2)])
        XCTAssertEqual(String(middle[1].text.characters), "検証")
        XCTAssertEqual(middle[0].text.runs.compactMap(\.link).first, URL(string: "https://example.com/spec"))

        // 連続する2つのテーブル（データあり・ヘッダのみ）が別テーブルとして分離される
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
        | 項目 | 値 |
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
        | # | 指摘 | 修正 |
        |---|---|---|
        | 1 | 同時実行中も crit 待ちを最優先 | `runningActivity(for:)` を走査して優先選択 ([Models.swift](Models.swift:10)) |
        | 2 | 待機中アンカー更新 | `hoveredRect` を更新 |

        履歴スキーマは無変更です。

        ## 検証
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

        // 生の Markdown 表記（パイプ区切り・見出し記号）へフォールバックしていないこと
        XCTAssertFalse(strings.contains { $0.contains("|---|---|") })
        XCTAssertFalse(strings.contains { $0.contains("## 検証") })

        // 表のヘッダ・データセルが個別の LinkTextView として描画されていること
        XCTAssertTrue(strings.contains("#"))
        XCTAssertTrue(strings.contains("指摘"))
        XCTAssertTrue(strings.contains("修正"))
        XCTAssertTrue(strings.contains("同時実行中も crit 待ちを最優先"))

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

        // 表の後ろの段落・見出しも単一 LinkTextView として正しく見出しスタイルで描画されていること
        let afterView = try XCTUnwrap(views.first { $0.string.contains("履歴スキーマは無変更です。") })
        XCTAssertTrue(afterView.string.contains("検証"))
        let headingRange = try XCTUnwrap(afterView.string.range(of: "検証"))
        let headingStyle = try XCTUnwrap(
            afterView.textStorage?.attribute(.paragraphStyle, at: NSRange(headingRange, in: afterView.string).location, effectiveRange: nil) as? NSParagraphStyle
        )
        XCTAssertEqual(headingStyle.headerLevel, 2)

        // すべての LinkTextView が非ゼロサイズでレイアウトされていること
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
        let turn = TurnItem(id: "t1", prompt: "検索", sentAt: "2026-12-01T10:00:00Z", events: [event], status: "running")
        let thread = ThreadItem(
            id: "thread", title: "検索", provider: .codex, cwd: "/repo",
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

        // 追加・削除時の生ファイル全文は unified diff と誤認しない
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
        // add 時の生全文は diffLines にせず rawContentPreview に回す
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
        XCTAssertEqual(acpEditPres.editRequest?.actionLabel, "編集要求の要約")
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
          "title": "中断された作業",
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
            "error": "自動再開の上限（2回）に達したため停止しました。",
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
