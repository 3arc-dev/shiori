import AppKit
@testable import ShioriApp
import ShioriCore
import SwiftUI
import XCTest

@MainActor
final class MessageVisibilityPhase2Tests: XCTestCase {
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
            id: "file-preview", title: "ファイルプレビュー", provider: .codex,
            cwd: file.deletingLastPathComponent().path, createdAt: "", updatedAt: "", status: .idle,
            turns: [TurnItem(id: "turn", prompt: "メモを見せて", sentAt: "", events: [
                AgentEventItem(type: "text", text: "[メモ](\(file.lastPathComponent))"),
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
    }

    // MARK: - 2A Condition 1: 同一ターンの状態遷移（本文なし → 初回表示 → 折り返す追記 → 完了）

    func testPhase2A_SameTurnLifecycleUpdatesLinkTextViewWithoutClipping() throws {
        let initialTurn = TurnItem(
            id: "turn-1",
            prompt: "状態を教えてください",
            sentAt: "2026-12-03T10:00:00Z",
            events: [AgentEventItem(type: "status", status: "running")],
            status: "running"
        )
        var thread = ThreadItem(
            id: "thread-lifecycle",
            title: "遷移テスト",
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

        // 1. 本文なし
        XCTAssertTrue(allDescendants(of: LinkTextView.self, in: hosting).isEmpty)

        // 2. 初回表示
        thread.turns[0].events = [
            AgentEventItem(type: "status", status: "running"),
            AgentEventItem(type: "text", text: "初回の一文です。"),
        ]
        thread.updatedAt = "2026-12-03T10:00:01Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop()

        let firstViews = allDescendants(of: LinkTextView.self, in: hosting)
        XCTAssertEqual(firstViews.count, 1)
        let firstView = try XCTUnwrap(firstViews.first)
        XCTAssertEqual(firstView.string, "初回の一文です。")
        let initialHeight = firstView.frame.height
        XCTAssertGreaterThan(initialHeight, 0)
        XCTAssertGreaterThanOrEqual(initialHeight + 1, usedTextHeight(of: firstView))

        // 3. 折り返す追記（同一 LinkTextView が再利用され高さが伸びる）
        let longAppend = String(repeating: "折り返しが発生する長い追記テキストをここに追加します。", count: 14)
        thread.turns[0].events.append(AgentEventItem(type: "text", text: longAppend))
        thread.updatedAt = "2026-12-03T10:00:02Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop()

        let appendedViews = allDescendants(of: LinkTextView.self, in: hosting)
        XCTAssertEqual(appendedViews.count, 1)
        let appendedView = try XCTUnwrap(appendedViews.first)
        XCTAssertTrue(appendedView === firstView, "同一ターンの追記で LinkTextView が再生成されないこと")
        XCTAssertEqual(appendedView.string, "初回の一文です。" + longAppend)
        let appendedHeight = appendedView.frame.height
        XCTAssertGreaterThan(appendedHeight, initialHeight + 20)
        XCTAssertGreaterThanOrEqual(appendedHeight + 1, usedTextHeight(of: appendedView))

        // 4. 完了
        thread.turns[0].events.append(AgentEventItem(type: "text", text: "\n\nすべての作業が完了しました。"))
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
        XCTAssertTrue(finalView.string.hasSuffix("すべての作業が完了しました。"))
        XCTAssertGreaterThan(finalView.frame.height, appendedHeight)
        XCTAssertGreaterThanOrEqual(finalView.frame.height + 1, usedTextHeight(of: finalView))
    }

    // MARK: - 2A Condition 2: 追記前後の選択維持とリンクホバー再評価

    func testPhase2A_SelectionPreservedAcrossAppendsAndHoverReevaluated() throws {
        // Part A: 実 AppStore + ContentView 経由の追記で選択範囲が維持される
        var thread = ThreadItem(
            id: "thread-selection",
            title: "選択維持テスト",
            provider: .codex,
            cwd: "/tmp/repo",
            createdAt: "2026-12-03T10:00:00Z",
            updatedAt: "2026-12-03T10:00:00Z",
            status: .running,
            turns: [
                TurnItem(
                    id: "turn-sel",
                    prompt: "調査して",
                    sentAt: "2026-12-03T10:00:00Z",
                    events: [
                        AgentEventItem(type: "text", text: "重要な調査結果の抜粋です。続きを待っています。"),
                    ],
                    status: "running"
                ),
            ]
        )
        let store = makeTestStore(thread: thread)
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.close() }

        let textView = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: hosting).first)
        let targetSubstr = "重要な調査結果の抜粋"
        let range = NSRange(try XCTUnwrap(textView.string.range(of: targetSubstr)), in: textView.string)
        textView.setSelectedRange(range)
        XCTAssertEqual(textView.selectedRange(), range)
        XCTAssertEqual(textView.accessibilitySelectedText(), targetSubstr)

        // 末尾へ追記（ポーリング更新）
        thread.turns[0].events.append(AgentEventItem(type: "text", text: "\n\nさらに追記された段落です。"))
        thread.updatedAt = "2026-12-03T10:00:01Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop()

        let updatedView = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: hosting).first)
        XCTAssertTrue(updatedView === textView)
        XCTAssertEqual(updatedView.selectedRange(), range, "追記後も同一テキスト上の選択範囲を維持すること")
        XCTAssertEqual(updatedView.accessibilitySelectedText(), targetSubstr)

        // 選択箇所のテキスト自体が別テキストに書き換わった場合は選択が外れる
        thread.turns[0].events = [
            AgentEventItem(type: "text", text: "まったく異なる内容に差し替わりました。"),
        ]
        thread.updatedAt = "2026-12-03T10:00:02Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop()
        XCTAssertEqual(updatedView.selectedRange().length, 0)

        // Part B: LinkTextView 単体のホバー再評価（維持・キャンセル・切替）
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
        // 再評価パスは .activeInKeyWindow と同じ条件を適用するため、テストではキーウィンドウ状態を強制する
        hoverView.keyWindowOverrideForTesting = true
        defer { hoverWindow.close() }

        let firstAttr = markdownAttributedText("[LinkA](https://example.com/a) の説明です。", cwd: "/tmp", fontSize: 13)
        hoverView.applyAttributedText(firstAttr)
        let linkARange = NSRange(try XCTUnwrap(hoverView.string.range(of: "LinkA")), in: hoverView.string)
        let linkARect = try XCTUnwrap(hoverView.linkRect(at: linkARange.location))
        let linkAPointInView = NSPoint(x: linkARect.midX, y: linkARect.midY)
        let linkAWindowPoint = hoverView.convert(linkAPointInView, to: nil)

        hoverView.reevaluateHover(atWindowPoint: linkAWindowPoint)
        XCTAssertEqual(hoverView.hoveredURL, URL(string: "https://example.com/a"))
        XCTAssertTrue(hoverView.hasActiveHoverTaskForTesting)

        // 末尾追記してもマウスは LinkA 上にとどまる → ホバー維持
        let appendedAttr = markdownAttributedText(
            "[LinkA](https://example.com/a) の説明です。\n\n後ろに追記しました。",
            cwd: "/tmp",
            fontSize: 13
        )
        hoverView.applyAttributedText(appendedAttr, mouseLocationInWindow: linkAWindowPoint)
        XCTAssertEqual(hoverView.hoveredURL, URL(string: "https://example.com/a"))
        XCTAssertTrue(hoverView.hasActiveHoverTaskForTesting)

        // 先頭へ別テキストを挿入して元のマウス座標がリンク外になった → ホバーキャンセル
        let shiftedAttr = markdownAttributedText(
            "通常のテキストが先頭に入りました。\n\n[LinkA](https://example.com/a) は下に移動しました。",
            cwd: "/tmp",
            fontSize: 13
        )
        hoverView.applyAttributedText(shiftedAttr, mouseLocationInWindow: linkAWindowPoint)
        XCTAssertNil(hoverView.hoveredURL)
        XCTAssertFalse(hoverView.hasActiveHoverTaskForTesting)

        // 元の座標に別リンク B が現れた → リンク B へホバー切替
        let replacedAttr = markdownAttributedText(
            "[LinkB](https://example.com/b) に置き換わりました。",
            cwd: "/tmp",
            fontSize: 13
        )
        hoverView.applyAttributedText(replacedAttr, mouseLocationInWindow: linkAWindowPoint)
        XCTAssertEqual(hoverView.hoveredURL, URL(string: "https://example.com/b"))
        XCTAssertTrue(hoverView.hasActiveHoverTaskForTesting)
        hoverView.cancelHover()
    }

    // MARK: - 2A Condition 3: 末尾追随と過去閲覧時のスクロール位置保持

    func testPhase2A_ScrollFollowsAtBottomAndPreservesPositionWhenScrolledUp() throws {
        let turns: [TurnItem] = (0..<10).map { i in
            TurnItem(
                id: "turn-\(i)",
                prompt: "質問 \(i)",
                sentAt: "2026-12-03T10:0\(i):00Z",
                events: [
                    AgentEventItem(
                        type: "text",
                        text: "ターン \(i) の回答です。\n\n" + String(repeating: "長い説明文の段落です。", count: 16)
                    ),
                ],
                status: i == 9 ? "running" : "completed"
            )
        }
        var thread = ThreadItem(
            id: "thread-scroll",
            title: "スクロールテスト",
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

        // 末尾にいる状態で追記 → 末尾付近に追随する
        thread.turns[9].events.append(
            AgentEventItem(type: "text", text: "\n\n" + String(repeating: "末尾への長い追記テキストです。\n", count: 8))
        )
        thread.updatedAt = "2026-12-03T10:10:01Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.25)

        let distanceFromBottomAfterFollow = docView.frame.maxY - scrollView.contentView.bounds.maxY
        XCTAssertLessThanOrEqual(distanceFromBottomAfterFollow, 8, "末尾にいる間は追記に追随すること")

        // 末尾の近くでも、上へ戻った位置を回答の更新で動かさない。
        let nearBottomY = docView.frame.maxY - scrollView.contentView.bounds.height - 45
        scrollView.contentView.scroll(to: NSPoint(x: 0, y: nearBottomY))
        scrollView.reflectScrolledClipView(scrollView.contentView)
        pumpRunLoop(seconds: 0.2)
        let nearBottomOriginY = scrollView.contentView.bounds.origin.y
        thread.turns[9].events.append(
            AgentEventItem(type: "text", text: "\n\n" + String(repeating: "閲覧中の追記テキストです。\n", count: 8))
        )
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.25)
        XCTAssertEqual(scrollView.contentView.bounds.origin.y, nearBottomOriginY, accuracy: 20)

        // 先頭へスクロールして過去を読む状態にする
        scrollView.contentView.scroll(to: NSPoint(x: 0, y: 0))
        scrollView.reflectScrolledClipView(scrollView.contentView)
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.2)

        let savedOriginY = scrollView.contentView.bounds.origin.y
        XCTAssertLessThan(savedOriginY, 100)

        // 過去を読んでいる間に最終ターンへさらに追記 → 末尾へ飛ばず過去位置を維持
        thread.turns[9].events.append(
            AgentEventItem(type: "text", text: "\n\n" + String(repeating: "さらに追記されたメッセージです。\n", count: 8))
        )
        thread.updatedAt = "2026-12-03T10:10:02Z"
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.25)

        let afterOriginY = scrollView.contentView.bounds.origin.y
        XCTAssertLessThan(abs(afterOriginY - savedOriginY), 40, "過去閲覧中はスクロール位置を保持すること")
        let distanceFromBottomWhileReading = docView.frame.maxY - scrollView.contentView.bounds.maxY
        XCTAssertGreaterThan(distanceFromBottomWhileReading, 120)

        // キューなどから次のターンが始まっても閲覧位置に留まる。
        thread.turns[9].status = "completed"
        thread.turns.append(TurnItem(
            id: "queued-turn", prompt: "キューの指示", sentAt: "2026-12-03T10:10:03Z",
            events: [], status: "running"
        ))
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.25)

        XCTAssertEqual(scrollView.contentView.bounds.origin.y, savedOriginY, accuracy: 40)

        // 遅延描画が見積もりを更新した後の末尾までスクロールする。
        for _ in 0..<2 {
            let bottomY = docView.frame.maxY - scrollView.contentView.bounds.height
            scrollView.contentView.scroll(to: NSPoint(x: 0, y: bottomY))
            scrollView.reflectScrolledClipView(scrollView.contentView)
            pumpRunLoop(seconds: 0.2)
        }
        XCTAssertLessThanOrEqual(docView.frame.maxY - scrollView.contentView.bounds.maxY, 8, "次のターンの前に末尾へ戻っていること")
        thread.turns[10].status = "completed"
        thread.turns.append(TurnItem(
            id: "next-turn", prompt: "次の指示", sentAt: "2026-12-03T10:10:04Z",
            events: [], status: "running"
        ))
        store.selectedThread = thread
        store.threads = [thread]
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.25)

        XCTAssertLessThanOrEqual(docView.frame.maxY - scrollView.contentView.bounds.maxY, 8)
    }

    func testSwitchingThreadsShowsLatestMessageWithoutManualScroll() throws {
        func thread(_ id: String, turnCount: Int, longResponseCount: Int = 4, longResponseLines: Int = 80) -> ThreadItem {
            let date = "2026-12-03T10:00:00Z"
            let turns = (0..<turnCount).map { turnIndex in
                let isLatest = turnIndex == turnCount - 1
                let response = isLatest
                    ? "\(id) の最新メッセージ"
                    : String(repeating: "過去の回答です。\n", count: turnIndex < longResponseCount ? longResponseLines : 1)
                return TurnItem(
                    id: "turn-\(turnIndex)",
                    prompt: "質問 \(turnIndex)",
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
                renderedMessages.first { $0.string == "\(thread.id) の最新メッセージ" },
                "\(thread.id) の最新メッセージが描画されること"
            )
            let messageFrame = message.convert(message.bounds, to: clip)
            XCTAssertTrue(clip.bounds.intersects(messageFrame), "\(thread.id) を開くと最新メッセージが画面内に表示されること")
        }
    }

    // MARK: - 2A Condition 4: 画面外スクロールからの再表示・ウィンドウ幅変更・文字サイズ変更

    func testPhase2A_OffscreenReappearWidthResizeAndFontSizeChangeKeepHeightIntact() throws {
        let previousFontSize = UserDefaults.standard.object(forKey: "fontSize")
        UserDefaults.standard.set(13.0, forKey: "fontSize")
        defer {
            if let previousFontSize {
                UserDefaults.standard.set(previousFontSize, forKey: "fontSize")
            } else {
                UserDefaults.standard.removeObject(forKey: "fontSize")
            }
        }

        let targetMarker = "ターゲット末尾ターンの全文テスト文字列"
        let longBody = targetMarker + "\n\n" + String(repeating: "折り返しと高さ計算を検証するための十分な長さを持つ日本語テキストです。", count: 10)
        var turns: [TurnItem] = (0..<8).map { i in
            TurnItem(
                id: "hist-\(i)",
                prompt: "履歴 \(i)",
                sentAt: "2026-12-03T09:0\(i):00Z",
                events: [AgentEventItem(type: "text", text: String(repeating: "履歴ターン \(i) の本文。", count: 16))],
                status: "completed"
            )
        }
        turns.append(TurnItem(
            id: "target-turn",
            prompt: "最後の質問",
            sentAt: "2026-12-03T09:50:00Z",
            events: [AgentEventItem(type: "text", text: longBody)],
            status: "completed"
        ))
        let thread = ThreadItem(
            id: "thread-layout",
            title: "再レイアウトテスト",
            provider: .codex,
            cwd: "/tmp/repo",
            createdAt: "2026-12-03T09:00:00Z",
            updatedAt: "2026-12-03T09:50:00Z",
            status: .idle,
            turns: turns
        )
        let store = makeTestStore(thread: thread)
        let (window, hosting) = makeHostedWindow(
            rootView: ContentView(store: store),
            size: NSSize(width: 1180, height: 560)
        )
        defer { window.close() }
        pumpRunLoop(seconds: 0.2)

        let scrollView = try XCTUnwrap(conversationScrollView(in: hosting))
        let docView = try XCTUnwrap(scrollView.documentView)

        // 1. 先頭へスクロール（末尾ターンを画面外へ）→ 再び末尾へスクロールして再表示
        scrollView.contentView.scroll(to: NSPoint(x: 0, y: 0))
        scrollView.reflectScrolledClipView(scrollView.contentView)
        pumpRunLoop(seconds: 0.15)

        let bottomY = max(0, docView.frame.height - scrollView.contentView.bounds.height)
        scrollView.contentView.scroll(to: NSPoint(x: 0, y: bottomY))
        scrollView.reflectScrolledClipView(scrollView.contentView)
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.15)

        let findTargetView: () -> LinkTextView? = {
            self.allDescendants(of: LinkTextView.self, in: hosting).first { $0.string.contains(targetMarker) }
        }
        let wideView = try XCTUnwrap(findTargetView(), "画面外スクロール後に末尾ターンが再表示されること")
        XCTAssertTrue(wideView.string.contains(targetMarker))
        XCTAssertTrue(wideView.string.contains("折り返しと高さ計算を検証するための十分な長さを持つ日本語テキストです。"))
        let wideHeight = wideView.frame.height
        XCTAssertGreaterThanOrEqual(wideHeight + 1, usedTextHeight(of: wideView))

        // 2. ウィンドウ幅を狭める（minWidth 820 以上）→ 折り返しが増えて高さが伸び、欠けない
        window.setContentSize(NSSize(width: 840, height: 560))
        pumpRunLoop(seconds: 0.25)
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.1)

        let narrowView = try XCTUnwrap(findTargetView())
        let narrowHeight = narrowView.frame.height
        XCTAssertGreaterThan(narrowHeight, wideHeight, "幅を狭めると折り返しにより高さが増えること (wide=\(wideHeight), narrow=\(narrowHeight), used=\(usedTextHeight(of: narrowView)))")
        XCTAssertGreaterThanOrEqual(narrowHeight + 1, usedTextHeight(of: narrowView))

        // 幅を元に戻す（ContentView の NavigationSplitView に加え、幅 760 -> 420 -> 760 の純 ScrollView+LazyVStack 経路でも伸縮を検証）
        window.setContentSize(NSSize(width: 1180, height: 560))
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.25)
        window.layoutIfNeeded()
        let restoredView = try XCTUnwrap(findTargetView())
        XCTAssertGreaterThanOrEqual(restoredView.frame.height + 1, usedTextHeight(of: restoredView))

        // 3. 文字サイズを変更（13pt → 18pt）→ 高さが増え、欠けない
        let baseHeight = restoredView.frame.height
        UserDefaults.standard.set(18.0, forKey: "fontSize")
        pumpRunLoop(seconds: 0.2)
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.1)

        let largeFontView = try XCTUnwrap(findTargetView())
        XCTAssertGreaterThan(largeFontView.frame.height, baseHeight + 10, "文字サイズ変更で高さが増えること")
        XCTAssertGreaterThanOrEqual(largeFontView.frame.height + 1, usedTextHeight(of: largeFontView))

        // 4. 純 ScrollView + LazyVStack + TurnCardView で幅の縮小・拡大の双方向を厳密検証
        UserDefaults.standard.set(13.0, forKey: "fontSize")
        let resizeRoot = ScrollView {
            LazyVStack(alignment: .leading, spacing: 16) {
                TurnCardView(turn: turns.last!, cwd: "/tmp/repo")
            }
            .padding(16)
        }
        let (resizeWindow, resizeHosting) = makeHostedWindow(
            rootView: resizeRoot,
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
        XCTAssertGreaterThan(rNarrowHeight, rWideHeight + 20, "幅縮小で高さが増えること")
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
            "幅拡大で高さが元に戻ること hosting=\(resizeHosting.frame.size) scrollDoc=\(String(describing: rScroll?.documentView?.frame.size)) rWideH=\(rWideHeight) rNarrowH=\(rNarrowHeight) rExpanded=\(rExpanded.frame.size) container=\(String(describing: rExpanded.textContainer?.containerSize)) tracksW=\(String(describing: rExpanded.textContainer?.widthTracksTextView)) maxSize=\(rExpanded.maxSize) direct728=\(String(describing: sizeWideDirect))"
        )
        XCTAssertGreaterThanOrEqual(rExpanded.frame.height + 1, usedTextHeight(of: rExpanded))
    }

    // MARK: - 2A Condition 5: ポーリング更新・追記中に展開済みのツール・アクティビティが閉じない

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
            title: "展開維持テスト",
            provider: .codex,
            cwd: "/tmp/repo",
            createdAt: "2026-12-03T10:00:00Z",
            updatedAt: "2026-12-03T10:00:00Z",
            status: .running,
            turns: [
                TurnItem(
                    id: "turn-disc",
                    prompt: "テスト実行して",
                    sentAt: "2026-12-03T10:00:00Z",
                    events: [
                        tool1,
                        AgentEventItem(type: "text", text: "テストを実行しています。"),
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

        // 初期状態では閉じている
        XCTAssertEqual(driver.isExpanded("activity:turn-disc"), false)

        // アクティビティを展開する
        XCTAssertTrue(driver.toggle("activity:turn-disc"))
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        XCTAssertEqual(driver.isExpanded("activity:turn-disc"), true)
        XCTAssertEqual(driver.isExpanded("tool:turn-disc:0"), false)

        // ツール行を展開する
        XCTAssertTrue(driver.toggle("tool:turn-disc:0"))
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        XCTAssertEqual(driver.isExpanded("tool:turn-disc:0"), true)
        let expandedAnswerY = answerView.convert(answerView.bounds, to: nil).maxY

        // ポーリング更新 1: 出力更新とテキスト追記
        thread.turns[0].events[0].output = .string("running initial step\nall passed")
        thread.turns[0].events[0].status = "completed"
        thread.turns[0].events.append(AgentEventItem(type: "text", text: "\n追記 1: 完了に近づいています。"))
        thread.updatedAt = "2026-12-03T10:00:01Z"
        store.selectedThread = thread
        store.threads = [thread]
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.1)

        // ポーリング更新 2: 2 つ目のツール追加とさらに追記
        thread.turns[0].events.append(AgentEventItem(
            type: "tool",
            name: "read_file",
            input: .object(["path": .string("README.md")]),
            status: "completed"
        ))
        thread.turns[0].events.append(AgentEventItem(type: "text", text: "\n追記 2: 確認完了。"))
        thread.updatedAt = "2026-12-03T10:00:02Z"
        store.selectedThread = thread
        store.threads = [thread]
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.1)

        // 更新後もアクティビティと展開済みツールの状態が閉じず、2 件目のツール行もマウントされていること
        XCTAssertEqual(driver.isExpanded("activity:turn-disc"), true, "ポーリング更新後もアクティビティが閉じないこと")
        XCTAssertEqual(driver.isExpanded("tool:turn-disc:0"), true, "ポーリング更新後も展開済みツールが閉じないこと")
        XCTAssertEqual(driver.isExpanded("tool:turn-disc:1"), false, "追加された 2 件目のツール行が描画されていること")
        XCTAssertLessThanOrEqual(answerView.convert(answerView.bounds, to: nil).maxY, expandedAnswerY + 5)
        XCTAssertTrue(answerView.string.contains("追記 2: 確認完了。"), "同時に回答本文も最新へ更新されていること")
    }

    // MARK: - 2B: 思考要約抽出・進行停止理由優先

    func testPhase2B_ThoughtSummaryExtractionAndRunningPriority() {
        // 複数見出しがあるときは最新（最後）の太字見出しを優先
        let multiHeading = """
        **Investigating the build failure**

        Checked ContentView.swift first.

        **Planning the implementation**

        Will update MarkdownLinkText.swift next.
        """
        XCTAssertEqual(extractLatestThoughtSummary(multiHeading), "Planning the implementation")

        // ATX 見出しも優先対象
        let atxHeading = """
        最初の確認メモ

        ## テスト設計を詰める

        各条件を書き出す。
        """
        XCTAssertEqual(extractLatestThoughtSummary(atxHeading), "テスト設計を詰める")

        // 見出しが無いときは末尾の意味のある非空 1 行（空行・区切り線はスキップ）
        let plain = """
        最初の行です。
        - 差分を確認して修正方針を決める

        ---

        """
        XCTAssertEqual(extractLatestThoughtSummary(plain), "差分を確認して修正方針を決める")

        // 空白のみは nil
        XCTAssertNil(extractLatestThoughtSummary("   \n\n  "))

        // runningThoughtSummary はツールなし実行中ターンでのみ返す
        let thinkingTurn = TurnItem(
            id: "t-think",
            prompt: "実装して",
            sentAt: "2026-12-03T10:00:00Z",
            events: [
                AgentEventItem(type: "thought", text: "**原因を切り分ける**\n\nログを確認しています。"),
            ],
            status: "running"
        )
        let thinkingThread = ThreadItem(
            id: "th-think",
            title: "思考中",
            provider: .codex,
            cwd: "/repo",
            createdAt: "2026-12-03T10:00:00Z",
            updatedAt: "2026-12-03T10:00:01Z",
            status: .running,
            turns: [thinkingTurn]
        )
        XCTAssertEqual(runningThoughtSummary(for: thinkingThread), "原因を切り分ける")

        // 実行中ツールがある場合は nil（ツール実行表示を優先）
        var runningToolThread = thinkingThread
        runningToolThread.turns[0].events.append(
            AgentEventItem(type: "tool", name: "command_execution", input: .object(["command": .string("swift test")]), status: "running")
        )
        XCTAssertNotNil(runningActivity(for: runningToolThread))
        XCTAssertNil(runningThoughtSummary(for: runningToolThread))

        // crit レビュー待ちがある場合は最優先（runningActivity.isWaitingReview == true, thought summary は nil）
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

        // 承認待ち・完了スレッドでは nil
        var waitingPermThread = thinkingThread
        waitingPermThread.status = .waitingPermission
        XCTAssertNil(runningThoughtSummary(for: waitingPermThread))

        var idleThread = thinkingThread
        idleThread.status = .idle
        XCTAssertNil(runningThoughtSummary(for: idleThread))
    }

    func testRunningActivityEventsKeepMessagesInOrderAndJoinThoughtChunks() {
        let legacyThought = #"{"params":{"update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"確認中"}}}}"#
        let events = runningActivityEvents([
            AgentEventItem(type: "text", text: "作業を開始"),
            AgentEventItem(type: "thought", text: "ログを"),
            AgentEventItem(type: "usage", used: 42),
            AgentEventItem(type: "raw", line: legacyThought),
            AgentEventItem(type: "tool", name: "command_execution", status: "completed"),
            AgentEventItem(type: "thought", text: " "),
            AgentEventItem(type: "permission", title: "承認を待機"),
            AgentEventItem(type: "error", message: "失敗"),
            AgentEventItem(type: "status", status: "running"),
            AgentEventItem(type: "thought", text: "次の手順を確認"),
        ])

        XCTAssertEqual(events.map(\.type), ["text", "thought", "tool", "permission", "error", "thought"])
        XCTAssertEqual(events.compactMap(\.text), ["作業を開始", "ログを確認中", "次の手順を確認"])
    }

    // MARK: - 2B: 同時実行中でも crit レビュー待ちを最優先

    func testPhase2B_RunningActivityPrefersCritReviewOverConcurrentRunningTools() throws {
        func makeThread(_ events: [AgentEventItem]) -> ThreadItem {
            ThreadItem(
                id: "th-crit-priority",
                title: "crit 優先テスト",
                provider: .codex,
                cwd: "/tmp/repo",
                createdAt: "2026-12-03T10:00:00Z",
                updatedAt: "2026-12-03T10:00:01Z",
                status: .running,
                turns: [
                    TurnItem(
                        id: "turn-crit",
                        prompt: "レビューして",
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

        // crit の後に swift test が始まってもレビュー待ちの導線を維持する
        let critFirst = try XCTUnwrap(runningActivity(for: makeThread([critEvent, testEvent])))
        XCTAssertTrue(critFirst.isWaitingReview)
        XCTAssertEqual(critFirst.command, "crit")
        XCTAssertEqual(critFirst.reviewURL, URL(string: "http://127.0.0.1:43210"))

        // 逆順でも crit を優先する
        let critLast = try XCTUnwrap(runningActivity(for: makeThread([testEvent, critEvent])))
        XCTAssertTrue(critLast.isWaitingReview)
        XCTAssertEqual(critLast.reviewURL, URL(string: "http://127.0.0.1:43210"))

        // 後から別のツールが開始しても、先に始まった処理が見える。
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

        // 監視形式（sleep + cat）でも、同一ターンに crit 接続ログがあればレビュー待ちを優先する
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

        // レビュー待ちが優先される間は思考要約ではなくツール表示を優先する
        XCTAssertNil(runningThoughtSummary(for: makeThread([critEvent, testEvent])))
    }

    // MARK: - 2B: 待機中のアンカー更新と非キーウィンドウでの表示抑止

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
        let initial = markdownAttributedText("[LinkA](https://example.com/a) の説明です。", cwd: "/tmp", fontSize: 13)
        hoverView.applyAttributedText(initial)
        let initialRange = NSRange(try XCTUnwrap(hoverView.string.range(of: "LinkA")), in: hoverView.string)
        let initialRect = try XCTUnwrap(hoverView.linkRect(at: initialRange.location))
        let initialWindowPoint = hoverView.convert(NSPoint(x: initialRect.midX, y: initialRect.midY), to: nil)

        hoverView.reevaluateHover(atWindowPoint: initialWindowPoint)
        XCTAssertEqual(hoverView.hoveredURL, linkA)
        XCTAssertTrue(hoverView.hasActiveHoverTaskForTesting)
        XCTAssertEqual(hoverView.hoveredRectForTesting?.midY ?? -1, initialRect.midY, accuracy: 1)

        // 待機中に同じ URL のリンク位置が変わる → 待ち直さずアンカーを更新する
        let moved = markdownAttributedText(
            "先頭に挿入された段落が入りました。\n\n[LinkA](https://example.com/a) の説明です。",
            cwd: "/tmp",
            fontSize: 13
        )
        // 移動後のリンク矩形は、同幅の計測用ビューで先に求めておく
        let (measureWindow, measureView) = makeHoverWindowAndView()
        defer { measureWindow.close() }
        measureView.applyAttributedText(moved)
        let movedRange = NSRange(try XCTUnwrap(measureView.string.range(of: "LinkA")), in: measureView.string)
        let movedRect = try XCTUnwrap(measureView.linkRect(at: movedRange.location))
        XCTAssertGreaterThan(movedRect.minY, initialRect.minY + 10)

        let movedWindowPoint = hoverView.convert(NSPoint(x: movedRect.midX, y: movedRect.midY), to: nil)
        hoverView.applyAttributedText(moved, mouseLocationInWindow: movedWindowPoint)
        XCTAssertEqual(hoverView.hoveredURL, linkA, "同じ URL ならホバーを維持する")
        XCTAssertTrue(hoverView.hasActiveHoverTaskForTesting, "同じ URL なら待機をやり直さない")
        XCTAssertEqual(hoverView.hoveredRectForTesting?.midY ?? -1, movedRect.midY, accuracy: 1, "待機中のアンカーは移動後の矩形に更新する")

        // 表示は待機中に移動したアンカー（表示直前の矩形）を使う
        pumpRunLoop(seconds: 0.7)
        let anchor = try XCTUnwrap(hoverView.shownPreviewAnchorRectForTesting)
        XCTAssertEqual(anchor.midY, movedRect.midY, accuracy: 1.5)
        XCTAssertEqual(anchor.midX, movedRect.midX, accuracy: 1.5)
    }

    func testPhase2B_HoverSuppressedInNonKeyWindowAndPendingTaskDoesNotShow() throws {
        let (window, hoverView) = makeHoverWindowAndView()
        window.makeKeyAndOrderFront(nil)
        defer { window.close() }

        let attr = markdownAttributedText("[LinkA](https://example.com/a) の説明です。", cwd: "/tmp", fontSize: 13)
        hoverView.applyAttributedText(attr)
        let range = NSRange(try XCTUnwrap(hoverView.string.range(of: "LinkA")), in: hoverView.string)
        let rect = try XCTUnwrap(hoverView.linkRect(at: range.location))
        let windowPoint = hoverView.convert(NSPoint(x: rect.midX, y: rect.midY), to: nil)

        // 非キーウィンドウではポインタがリンク上でもホバーを開始しない
        hoverView.keyWindowOverrideForTesting = false
        hoverView.reevaluateHover(atWindowPoint: windowPoint)
        XCTAssertNil(hoverView.hoveredURL)
        XCTAssertFalse(hoverView.hasActiveHoverTaskForTesting)
        XCTAssertNil(hoverView.shownPreviewAnchorRectForTesting)

        // キーウィンドウになれば開始する
        hoverView.keyWindowOverrideForTesting = true
        hoverView.reevaluateHover(atWindowPoint: windowPoint)
        XCTAssertEqual(hoverView.hoveredURL, URL(string: "https://example.com/a"))
        XCTAssertTrue(hoverView.hasActiveHoverTaskForTesting)

        // 待機中にキーウィンドウでなくなれば、古いタスクからプレビューを表示しない
        hoverView.keyWindowOverrideForTesting = false
        pumpRunLoop(seconds: 0.7)
        XCTAssertNil(hoverView.shownPreviewAnchorRectForTesting)
        hoverView.cancelHover()
    }

    // MARK: - 2B: agy plan 抽出（JSON-RPC params.update とルート直下の両対応）

    func testPhase2B_OrganizeTurnEventsExtractsAgyPlanFromJSONRPCAndRootFormats() {
        let rootPlan = #"{"sessionUpdate":"plan","entries":[{"content":"旧計画: 調査","status":"in_progress","priority":"high"}]}"#
        let rpcPlan = #"{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-1","update":{"sessionUpdate":"plan","entries":[{"content":"コード調査","status":"completed","priority":"high"},{"content":"フェーズ2B実装","status":"in_progress","priority":"medium"},{"content":"ビルド検証","status":"pending","priority":"low"}]}}}"#
        let malformedPlan = #"{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"plan"}}}"#
        let unknownRpc = #"{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"future_custom_event","foo":1}}}"#

        let organized = organizeTurnEvents([
            AgentEventItem(type: "thought", text: "思考のみ"),
            AgentEventItem(type: "raw", line: rootPlan),
            AgentEventItem(type: "raw", line: rpcPlan),
            AgentEventItem(type: "raw", line: malformedPlan),
            AgentEventItem(type: "raw", line: unknownRpc),
        ])

        XCTAssertEqual(organized.planEntries, [
            PlanEntry(id: 0, content: "コード調査", status: .completed, priority: "high"),
            PlanEntry(id: 1, content: "フェーズ2B実装", status: .inProgress, priority: "medium"),
            PlanEntry(id: 2, content: "ビルド検証", status: .pending, priority: "low"),
        ])
        XCTAssertEqual(organized.otherRaw, [unknownRpc], "plan 通知は otherRaw から除外し、未知イベントのみ残すこと")
        XCTAssertNil(activitySummaryLabel(organized), "思考のみのターンではアクティビティ要約は nil になること")

        // 空配列スナップショットでクリアされることも確認
        let cleared = organizeTurnEvents([
            AgentEventItem(type: "raw", line: rpcPlan),
            AgentEventItem(type: "raw", line: #"{"sessionUpdate":"plan","entries":[]}"#),
        ])
        XCTAssertTrue(cleared.planEntries.isEmpty)
        XCTAssertTrue(cleared.otherRaw.isEmpty)
    }

    // MARK: - 2B: 壊れた plan では直前の計画を保持する

    func testPhase2B_BrokenPlanSnapshotKeepsPreviousEntries() {
        let validPlan = #"{"sessionUpdate":"plan","entries":[{"content":"計画A","status":"in_progress","priority":"high"}]}"#
        let brokenRoot = #"{"sessionUpdate":"plan","entries":[null,{"content":" "}]}"#
        let brokenRPC = #"{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"plan","entries":[null,{"content":" "}]}}}"#
        let emptyPlan = #"{"sessionUpdate":"plan","entries":[]}"#
        func raw(_ line: String) -> AgentEventItem {
            AgentEventItem(type: "raw", line: line)
        }

        // ルート直下形式: 壊れた plan では直前の計画を保持する
        let keptRoot = organizeTurnEvents([raw(validPlan), raw(brokenRoot)])
        XCTAssertEqual(keptRoot.planEntries, [PlanEntry(id: 0, content: "計画A", status: .inProgress, priority: "high")])
        XCTAssertTrue(keptRoot.otherRaw.isEmpty, "認識済み plan は otherRaw から除外すること")

        // JSON-RPC params.update 形式でも同様に保持する
        let keptRPC = organizeTurnEvents([raw(validPlan), raw(brokenRPC)])
        XCTAssertEqual(keptRPC.planEntries.map(\.content), ["計画A"])
        XCTAssertTrue(keptRPC.otherRaw.isEmpty)

        // 明示的な空配列は計画をクリアする
        let cleared = organizeTurnEvents([raw(validPlan), raw(emptyPlan)])
        XCTAssertTrue(cleared.planEntries.isEmpty)
        XCTAssertTrue(cleared.otherRaw.isEmpty)
    }

    // MARK: - 2B: 思考要約の見出し抽出エッジケース

    func testPhase2B_ThoughtSummaryHeadingEdgeCases() {
        // コードフェンス内の `# shell comment` は見出し候補に含めない
        let fenced = """
        ## 実装方針

        ```bash
        # shell comment
        ls -la
        ```
        """
        XCTAssertEqual(extractLatestThoughtSummary(fenced), "実装方針")

        // フェンスより後ろの見出しを優先する
        let fencedThenHeading = """
        ```bash
        # comment
        ```

        ## あとの見出し
        """
        XCTAssertEqual(extractLatestThoughtSummary(fencedThenHeading), "あとの見出し")

        // アンダースコアを含む太字見出しも認識する
        XCTAssertEqual(extractLatestThoughtSummary("**Review foo_bar.swift**"), "Review foo_bar.swift")

        // 末尾の C# は保持し、空白で区切られた末尾 # は除く
        XCTAssertEqual(extractLatestThoughtSummary("## Understand C#"), "Understand C#")
        XCTAssertEqual(extractLatestThoughtSummary("## 見出し ##"), "見出し")

        // 見出しがなければ末尾の意味のある非空行（既存方針を維持）
        XCTAssertEqual(extractLatestThoughtSummary("本文のみです。"), "本文のみです。")
    }

    // MARK: - 2B: 思考の独立表示（セカンダリ色 Markdown + 展開維持）

    func testPhase2B_ThoughtMarkdownRendersSecondaryColorAndStaysExpandedAcrossPolling() throws {
        let thoughtMD = """
        ## 調査メモ

        - `ContentView.swift` を確認
        - **重要** な分岐を確認
        """
        let attr13 = markdownAttributedText(thoughtMD, cwd: "/repo", fontSize: 13, isSecondary: true)
        let attr18 = markdownAttributedText(thoughtMD, cwd: "/repo", fontSize: 18, isSecondary: true)

        let headingRange = NSRange(try XCTUnwrap(attr13.string.range(of: "調査メモ")), in: attr13.string)
        let headingColor = try XCTUnwrap(attr13.attribute(.foregroundColor, at: headingRange.location, effectiveRange: nil) as? NSColor)
        XCTAssertEqual(headingColor, NSColor.secondaryLabelColor)

        let codeRange = NSRange(try XCTUnwrap(attr13.string.range(of: "ContentView.swift")), in: attr13.string)
        XCTAssertEqual(attr13.attribute(.shioriInlineCode, at: codeRange.location, effectiveRange: nil) as? Bool, true)

        let font13 = try XCTUnwrap(attr13.attribute(.font, at: headingRange.location, effectiveRange: nil) as? NSFont)
        let font18 = try XCTUnwrap(attr18.attribute(.font, at: headingRange.location, effectiveRange: nil) as? NSFont)
        XCTAssertGreaterThan(font18.pointSize, font13.pointSize, "思考 Markdown もフォントサイズ設定に連動すること")

        // 実 ContentView 上で思考のみのターンはアクティビティを出さず、独立した思考ブロックを展開・維持できる
        var thread = ThreadItem(
            id: "th-thought-ui",
            title: "思考独立テスト",
            provider: .agy,
            cwd: "/repo",
            createdAt: "2026-12-03T10:00:00Z",
            updatedAt: "2026-12-03T10:00:00Z",
            status: .running,
            turns: [
                TurnItem(
                    id: "turn-thought",
                    prompt: "考えて",
                    sentAt: "2026-12-03T10:00:00Z",
                    events: [
                        AgentEventItem(type: "thought", text: thoughtMD),
                        AgentEventItem(type: "text", text: "回答の先頭です。"),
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

        XCTAssertNil(driver.isExpanded("activity:turn-thought"), "思考のみのターンではアクティビティブロックを出さないこと")
        XCTAssertEqual(driver.isExpanded("thought:turn-thought"), false)
        XCTAssertEqual(allDescendants(of: LinkTextView.self, in: hosting).count, 1)

        // 思考を展開すると Markdown の LinkTextView が現れる
        XCTAssertTrue(driver.toggle("thought:turn-thought"))
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        XCTAssertEqual(driver.isExpanded("thought:turn-thought"), true)
        let linkViewsAfterExpand = allDescendants(of: LinkTextView.self, in: hosting)
        XCTAssertEqual(linkViewsAfterExpand.count, 2)
        XCTAssertTrue(linkViewsAfterExpand.contains { $0.string.contains("調査メモ") && $0.string.contains("•  ContentView.swift を確認") })

        // ポーリング追記後も思考ブロックが閉じないこと
        thread.turns[0].events.append(AgentEventItem(type: "thought", text: "\n- 追記の思考項目"))
        thread.turns[0].events.append(AgentEventItem(type: "text", text: "\n回答の続き。"))
        thread.updatedAt = "2026-12-03T10:00:01Z"
        store.selectedThread = thread
        store.threads = [thread]
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        XCTAssertEqual(driver.isExpanded("thought:turn-thought"), true)
        XCTAssertTrue(allDescendants(of: LinkTextView.self, in: hosting).contains { $0.string.contains("追記の思考項目") })
    }

    func testSpawnToolRendersBesideChildWithoutDuplicateActivity() throws {
        let link = SubagentLink(threadId: "child", parentTurnId: "spawn-turn", requestId: "spawn-1")
        let tool = AgentEventItem(
            type: "tool", name: "mcp__shiori__spawn_subsession",
            input: .object(["request_id": .string("spawn-1")]),
            output: .string("spawn accepted"), status: "completed"
        )
        let turn = TurnItem(id: link.parentTurnId, prompt: "委任する", sentAt: "2026-12-04T00:00:00Z", events: [tool], status: "completed")
        let child = ThreadItem(
            id: link.threadId, title: "子", provider: .codex, cwd: "/repo",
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
            id: "origin-turn", prompt: "調査を委任", sentAt: "2026-12-04T00:00:00Z",
            events: [], status: "completed"
        )
        let parent = ThreadItem(
            id: "parent", title: "親スレッド", provider: .codex, cwd: "/repo",
            createdAt: turn.sentAt, updatedAt: turn.sentAt, status: .idle,
            turns: [turn], readOnly: true,
            subagentTo: [SubagentLink(threadId: "child", parentTurnId: turn.id)]
        )
        var child = ThreadItem(
            id: "child", title: "子の状態表示", provider: .claude, cwd: "/repo",
            createdAt: turn.sentAt, updatedAt: turn.sentAt, status: .running,
            subagentFrom: parent.id
        )
        let store = makeTestStore(thread: parent)
        store.threads = [parent, child]
        let (window, hosting) = makeHostedWindow(rootView: ContentView(store: store))
        defer { window.orderOut(nil) }
        window.appearance = NSAppearance(named: .aqua)
        let conversation = try XCTUnwrap(conversationScrollView(in: hosting))

        func approvalBadgePixels() throws -> Int {
            let bitmap = try XCTUnwrap(conversation.bitmapImageRepForCachingDisplay(in: conversation.bounds))
            conversation.cacheDisplay(in: conversation.bounds, to: bitmap)
            // サイドバーの承認表示を除き、親会話のバッジだけを判定する。
            var waiting = 0
            for x in stride(from: 0, to: bitmap.pixelsWide, by: 2) {
                for y in stride(from: 0, to: bitmap.pixelsHigh, by: 2) {
                    guard let color = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.deviceRGB) else { continue }
                    let (r, g, b) = (color.redComponent, color.greenComponent, color.blueComponent)
                    if r > b + 0.08 && r > g + 0.025 && g > b + 0.03 { waiting += 1 }
                }
            }
            return waiting
        }
        let running = try approvalBadgePixels()

        child.status = .waitingPermission
        store.threads = [parent, child]
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        let waiting = try approvalBadgePixels()

        child.status = .stopped
        store.threads = [parent, child]
        pumpRunLoop(seconds: 0.15)
        window.layoutIfNeeded()
        let stopped = try approvalBadgePixels()
        XCTAssertGreaterThan(waiting, running + 20, "The child badge must reflect the new permission request")
        XCTAssertGreaterThan(waiting, stopped + 20, "Stopping the child must clear the permission badge")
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

    // MARK: - 2B: 計画チェックリストと実行中バナーの描画

    func testPhase2B_PlanChecklistAndRunningBannerRenderInConversation() throws {
        let oldPlanRPC = #"{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"plan","entries":[{"content":"古い計画項目","status":"pending"}]}}}"#
        let planRPC = #"{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"plan","entries":[{"content":"手順1完了","status":"completed"},{"content":"手順2進行中","status":"in_progress"},{"content":"手順3待機","status":"pending"}]}}}"#
        let turn = TurnItem(
            id: "turn-plan",
            prompt: "進めて",
            sentAt: "2026-12-03T10:00:00Z",
            events: [
                AgentEventItem(type: "thought", text: "**手順2を実装中**\n\n細部を確認しています。"),
                AgentEventItem(type: "raw", line: oldPlanRPC),
                AgentEventItem(type: "raw", line: planRPC),
            ],
            status: "running"
        )
        var thread = ThreadItem(
            id: "th-plan",
            title: "計画テスト",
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

        // 最新スナップショットの計画チェックリストと、実行中バナーの思考要約が描画される
        let texts = allAccessibilityStaticTexts(in: hosting)
        XCTAssertFalse(texts.contains { $0.contains("古い計画項目") }, "古い計画スナップショットは上書きされること")
        XCTAssertTrue(texts.contains { $0.contains("手順1完了") })
        XCTAssertTrue(texts.contains { $0.contains("手順2進行中") })
        XCTAssertTrue(texts.contains { $0.contains("手順3待機") })
        XCTAssertTrue(texts.contains { $0.contains("手順2を実装中") }, "バナーの思考要約: \(texts)")

        // 実行中ツールが始まると、バナーは思考要約ではなくツール表示を優先する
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
        XCTAssertTrue(textsWhileToolRunning.contains { $0.contains("swift test --filter Plan") }, "バナーのコマンド: \(textsWhileToolRunning)")
        XCTAssertFalse(textsWhileToolRunning.contains { $0.contains("手順2を実装中") })

        func inlineDetailsAreVisible() -> Bool {
            allAccessibilityStaticTexts(in: hosting).contains { $0.contains("細部を確認しています。") }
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

    // MARK: - ホバー再評価の AttributeGraph / レイアウト再入防止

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
        let initial = markdownAttributedText("[LinkA](https://example.com/a) の説明です。", cwd: "/tmp", fontSize: 13)
        hoverView.applyAttributedText(initial)
        let range = NSRange(try XCTUnwrap(hoverView.string.range(of: "LinkA")), in: hoverView.string)
        let rect = try XCTUnwrap(hoverView.linkRect(at: range.location))
        let linkWindowPoint = hoverView.convert(NSPoint(x: rect.midX, y: rect.midY), to: nil)
        hoverView.mouseLocationInWindowOverrideForTesting = linkWindowPoint

        // 初期化時の遅延再評価が完了するまでメインキューを消化して基準を作る
        flushMainQueue()
        XCTAssertEqual(hoverView.hoveredURL, linkA)
        container.hitTestCount = 0

        // 連続した applyAttributedText では同期 hitTest を呼ばず、次ターンに1回へまとめる
        let appended1 = markdownAttributedText("[LinkA](https://example.com/a) の説明です。\n\n追記1。", cwd: "/tmp", fontSize: 13)
        let appended2 = markdownAttributedText("[LinkA](https://example.com/a) の説明です。\n\n追記1。\n\n追記2。", cwd: "/tmp", fontSize: 13)
        hoverView.applyAttributedText(appended1)
        hoverView.applyAttributedText(appended2)
        XCTAssertEqual(container.hitTestCount, 0, "applyAttributedText 中に同期で contentView.hitTest を呼んではいけない")

        flushMainQueue()
        XCTAssertEqual(container.hitTestCount, 1, "連続更新の遅延再評価は1回にまとめられる")
        XCTAssertEqual(hoverView.hoveredURL, linkA)

        // setFrameSize（幅変更）でも同期 hitTest を呼ばず次ターンで再評価する
        container.hitTestCount = 0
        hoverView.setFrameSize(NSSize(width: 420, height: 200))
        XCTAssertEqual(container.hitTestCount, 0, "setFrameSize 中に同期で contentView.hitTest を呼んではいけない")

        flushMainQueue()
        XCTAssertEqual(container.hitTestCount, 1)
        XCTAssertEqual(hoverView.hoveredURL, linkA)

        // 遅延再評価の実行前に cancelHover されたら古い予約は発火しない
        container.hitTestCount = 0
        let appended3 = markdownAttributedText("[LinkA](https://example.com/a) の説明です。\n\n追記3。", cwd: "/tmp", fontSize: 13)
        hoverView.applyAttributedText(appended3)
        hoverView.cancelHover()
        flushMainQueue()
        XCTAssertEqual(container.hitTestCount, 0, "cancelHover 後に古い遅延再評価が走ってはいけない")
        XCTAssertNil(hoverView.hoveredURL)
    }

    func testUpdatingMarkdownTextUnderHostedContentViewWithPointerOverLinkDoesNotReenterHitTest() throws {
        var thread = ThreadItem(
            id: "th-hover-reentry",
            title: "ホバー再入回帰",
            provider: .codex,
            cwd: "/tmp",
            createdAt: "2026-12-06T14:00:00Z",
            updatedAt: "2026-12-06T14:00:00Z",
            status: .running,
            turns: [
                TurnItem(
                    id: "turn-1",
                    prompt: "リンクを出して",
                    sentAt: "2026-12-06T14:00:00Z",
                    events: [
                        AgentEventItem(type: "text", text: "[LinkA](https://example.com/a) の確認中です。"),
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

        // キーウィンドウかつカーソルがリンク上にある状態で、NSHostingView 配下の本文を更新する
        thread.turns[0].events = [
            AgentEventItem(type: "text", text: "[LinkA](https://example.com/a) の確認中です。\n\nストリーミング追記。"),
        ]
        thread.updatedAt = "2026-12-06T14:00:01Z"
        store.selectedThread = thread
        store.threads = [thread]

        window.layoutIfNeeded()
        pumpRunLoop(seconds: 0.15)
        flushMainQueue()

        let updatedLinkView = try XCTUnwrap(allDescendants(of: LinkTextView.self, in: hosting).first { $0.string.contains("ストリーミング追記") })
        XCTAssertEqual(updatedLinkView.hoveredURL, URL(string: "https://example.com/a"))
    }
}
