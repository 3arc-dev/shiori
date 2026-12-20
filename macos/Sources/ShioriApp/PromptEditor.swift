import AppKit
import ShioriCore
import SwiftUI
import UniformTypeIdentifiers

enum PromptCompletionKey {
    case moveUp
    case moveDown
    case confirm
    case cancel
}

struct PromptEditor: NSViewRepresentable {
    @Environment(\.editorPalette) private var palette
    @AppStorage("fontFamily") private var fontFamily = ""
    @AppStorage("fontSize") private var fontSize: Double = 13
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    @Binding var text: String
    var focusTrigger: Int
    var isEditable: Bool
    var onFocusChange: (Bool) -> Void = { _ in }
    var onTab: ((Bool) -> Void)? = nil
    var pendingCursorUTF16: Int? = nil
    var onConsumePendingCursor: () -> Void = {}
    var onCursorChange: (Int) -> Void = { _ in }
    var onCompletionKey: (PromptCompletionKey) -> Bool = { _ in false }
    var onRewindKey: (UInt16, Bool) -> Bool = { _, _ in false }
    var onHistoryKey: (_ older: Bool, _ cursor: Int) -> Bool = { _, _ in false }
    var onAttachments: ([PromptAttachment]) -> Void
    var onError: (String) -> Void
    var onSubmit: () -> Void = {}

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeNSView(context: Context) -> NSScrollView {
        let scroll = NSTextView.scrollableTextView()
        guard let field = scroll.documentView as? NSTextView else { return scroll }
        let editor = PasteTextView(frame: field.frame)
        editor.autoresizingMask = [.width]
        editor.isVerticallyResizable = true
        editor.textContainer?.widthTracksTextView = true
        editor.textContainerInset = NSSize(width: 6, height: 7)
        editor.isRichText = false
        editor.allowsUndo = true
        editor.drawsBackground = false
        editor.setAccessibilityLabel(UIString.message.text(language))
        editor.delegate = context.coordinator
        editor.string = text
        editor.markdownFontFamily = fontFamily
        editor.markdownFontSize = fontSize
        editor.refreshMarkdownStyle()
        context.coordinator.lastKnownText = text
        editor.onFocusChange = onFocusChange
        editor.onPaste = { [weak coordinator = context.coordinator] pasteboard in
            coordinator?.paste(pasteboard) ?? false
        }
        scroll.documentView = editor
        scroll.drawsBackground = false
        scroll.autohidesScrollers = true
        editor.onCompletionKey = { [weak coordinator = context.coordinator] key in
            coordinator?.parent.onCompletionKey(key) ?? false
        }
        editor.onRewindKey = { [weak coordinator = context.coordinator] key, doubleEscape in
            coordinator?.parent.onRewindKey(key, doubleEscape) ?? false
        }
        editor.onHistoryKey = { [weak coordinator = context.coordinator] older, cursor in
            coordinator?.parent.onHistoryKey(older, cursor) ?? false
        }
        editor.onSubmit = { [weak coordinator = context.coordinator] in
            coordinator?.parent.onSubmit()
        }
        return scroll
    }

    func updateNSView(_ scroll: NSScrollView, context: Context) {
        guard let editor = scroll.documentView as? PasteTextView else { return }
        let coordinator = context.coordinator
        editor.setAccessibilityLabel(UIString.message.text(language))
        coordinator.parent = self
        if editor.markdownFontFamily != fontFamily || editor.markdownFontSize != CGFloat(fontSize) || editor.palette != palette {
            editor.palette = palette
            editor.insertionPointColor = palette?.bodyText ?? .textColor
            editor.markdownFontFamily = fontFamily
            editor.markdownFontSize = fontSize
            editor.refreshMarkdownStyle()
        }
        editor.onTab = onTab
        editor.acceptsInput = isEditable
        coordinator.desiredIsEditable = isEditable
        if editor.isEditable != isEditable {
            // Changing NSTextView.isEditable synchronously during updateNSView can deactivate
            // the Japanese IME, which runs a nested run loop while waiting for XPC.
            // This reenters the SwiftUI graph update and deadlocks in AG::Graph::print_cycle.
            DispatchQueue.main.async { [weak editor, weak coordinator] in
                guard let editor, let coordinator else { return }
                let target = coordinator.desiredIsEditable
                if editor.isEditable != target {
                    editor.isEditable = target
                }
            }
        }
        coordinator.syncText(text, to: editor, pendingCursorUTF16: pendingCursorUTF16)
        if focusTrigger > 0, coordinator.lastFocusTrigger != focusTrigger {
            coordinator.lastFocusTrigger = focusTrigger
            DispatchQueue.main.async { [weak editor] in
                guard let editor, editor.isEditable else { return }
                editor.window?.makeFirstResponder(editor)
            }
        }
    }

    final class Coordinator: NSObject, NSTextViewDelegate {
        var parent: PromptEditor
        var lastFocusTrigger: Int?
        var lastKnownText: String
        var desiredIsEditable: Bool

        @MainActor
        init(_ parent: PromptEditor) {
            self.parent = parent
            self.lastKnownText = parent.text
            self.desiredIsEditable = parent.isEditable
        }

        @MainActor
        func syncText(_ text: String, to editor: NSTextView, pendingCursorUTF16: Int? = nil) {
            let textChanged = text != lastKnownText
            if textChanged {
                lastKnownText = text
                if editor.hasMarkedText() {
                    editor.unmarkText()
                }
                if editor.string != text {
                    editor.string = text
                    editor.breakUndoCoalescing()
                    (editor as? PasteTextView)?.refreshMarkdownStyle()
                }
            }
            if let cursor = pendingCursorUTF16 {
                let maxLoc = (editor.string as NSString).length
                let clamped = max(0, min(cursor, maxLoc))
                editor.setSelectedRange(NSRange(location: clamped, length: 0))
                let consume = parent.onConsumePendingCursor
                let report = parent.onCursorChange
                DispatchQueue.main.async {
                    consume()
                    report(clamped)
                }
            }
        }

        func textDidChange(_ notification: Notification) {
            guard let editor = notification.object as? NSTextView else { return }
            let current = editor.string
            lastKnownText = current
            if parent.text != current {
                parent.text = current
            }
            parent.onCursorChange(editor.selectedRange().location)
        }

        func textViewDidChangeSelection(_ notification: Notification) {
            guard let editor = notification.object as? NSTextView else { return }
            let loc = editor.selectedRange().location
            DispatchQueue.main.async { [weak self] in
                self?.parent.onCursorChange(loc)
            }
        }

        @MainActor
        func paste(_ pasteboard: NSPasteboard) -> Bool {
            let imageURLs = pasteboard.readObjects(forClasses: [NSURL.self], options: [
                .urlReadingFileURLsOnly: true,
                .urlReadingContentsConformToTypes: [UTType.image.identifier],
            ]) as? [URL] ?? []
            if !imageURLs.isEmpty {
                do {
                    guard imageURLs.count <= 4 else { throw ImageAttachmentError.tooMany }
                    parent.onAttachments(try imageURLs.map { try PromptAttachment(image: attachmentImage(at: $0)) })
                } catch {
                    parent.onError(error.localizedDescription)
                }
                return true
            }
            guard let item = pasteboard.pasteboardItems?.first else { return false }
            return paste(item)
        }

        @MainActor
        func paste(_ item: NSPasteboardItem) -> Bool {
            if let data = item.data(forType: .png) ?? item.data(forType: .tiff)
                ?? item.data(forType: NSPasteboard.PasteboardType(UTType.jpeg.identifier)) {
                do {
                    parent.onAttachments([PromptAttachment(image: try attachmentImage(from: data))])
                } catch {
                    parent.onError(error.localizedDescription)
                }
                return true
            }
            if let text = item.string(forType: .string),
               isLongPrompt(text), !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                parent.onAttachments([PromptAttachment(text: text)])
                return true
            }
            return false
        }
    }
}

final class PasteTextView: NSTextView {
    var onFocusChange: (Bool) -> Void = { _ in }

    override func becomeFirstResponder() -> Bool {
        guard super.becomeFirstResponder() else { return false }
        onFocusChange(true)
        return true
    }

    override func resignFirstResponder() -> Bool {
        guard super.resignFirstResponder() else { return false }
        onFocusChange(false)
        return true
    }

    private var lastStyledText = ""
    var palette: EditorPalette?
    var markdownFontFamily = ""
    var markdownFontSize: CGFloat = 13
    var acceptsInput = true
    var onPaste: ((NSPasteboard) -> Bool)?
    var onTab: ((Bool) -> Void)?
    var onCompletionKey: ((PromptCompletionKey) -> Bool)?
    private var lastEscape: TimeInterval?
    var onRewindKey: ((UInt16, Bool) -> Bool)?
    var onHistoryKey: ((_ older: Bool, _ cursor: Int) -> Bool)?
    var onSubmit: (() -> Void)?

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        let center = NotificationCenter.default
        for name in [Notification.Name.NSUndoManagerDidUndoChange, .NSUndoManagerDidRedoChange] {
            center.removeObserver(self, name: name, object: nil)
            if window != nil {
                center.addObserver(self, selector: #selector(undoHistoryDidChange(_:)), name: name, object: nil)
            }
        }
    }

    // AppKit's undo actions can replace the text without calling didChangeText().
    @objc private func undoHistoryDidChange(_ notification: Notification) {
        guard let manager = notification.object as? UndoManager, manager === undoManager,
              !hasMarkedText(), string != lastStyledText else { return }
        didChangeText()
    }

    override func didChangeText() {
        super.didChangeText()
        refreshMarkdownStyle()
    }

    override func unmarkText() {
        let wasComposing = hasMarkedText()
        super.unmarkText()
        guard wasComposing else { return }
        DispatchQueue.main.async { [weak self] in self?.refreshMarkdownStyle() }
    }

    func refreshMarkdownStyle() {
        guard !hasMarkedText(), let storage = textStorage else { return }
        let source = storage.string
        lastStyledText = source
        let baseFont = shioriTextFont(markdownFontFamily, ofSize: markdownFontSize)
        let base: [NSAttributedString.Key: Any] = [.font: baseFont, .foregroundColor: palette?.bodyText ?? NSColor.textColor]
        guard storage.length > 0 else {
            typingAttributes = base
            return
        }
        let lines = source as NSString
        let markdown = try? AttributedString(markdown: source, options: .init(appliesSourcePositionAttributes: true))

        // Apply only attributes to source ranges so selection, copy, and undo use the original Markdown.
        let undo = undoManager
        undo?.disableUndoRegistration()
        storage.beginEditing()
        defer {
            storage.endEditing()
            undo?.enableUndoRegistration()
        }
        storage.setAttributes(base, range: NSRange(location: 0, length: storage.length))
        guard let markdown else { return }
        var lastLineStart: Int?
        for run in markdown.runs {
            guard let position = run.markdownSourcePosition,
                  let sourceRange = Range(position, in: source) else { continue }
            let range = NSRange(sourceRange, in: source)
            guard range.length > 0 else { continue }

            let inline = run.inlinePresentationIntent ?? []
            var size = markdownFontSize
            var bold = inline.contains(.stronglyEmphasized)
            var code = inline.contains(.code)
            var isQuote = false
            var hasMarker = false
            for component in run.presentationIntent?.components ?? [] {
                switch component.kind {
                case .header(let level):
                    size *= max(1.05, 1.4 - 0.07 * CGFloat(level - 1))
                    bold = true
                    hasMarker = true
                case .codeBlock:
                    code = true
                case .blockQuote:
                    isQuote = true
                    hasMarker = true
                case .listItem:
                    hasMarker = true
                default:
                    break
                }
            }
            if hasMarker {
                let lineStart = lines.lineRange(for: NSRange(location: range.location, length: 0)).location
                if lineStart != lastLineStart, range.location > lineStart {
                    let prefix = NSRange(location: lineStart, length: range.location - lineStart)
                    storage.addAttribute(.foregroundColor, value: NSColor.secondaryLabelColor, range: prefix)
                }
                lastLineStart = lineStart
            }

            var attributes: [NSAttributedString.Key: Any] = [:]
            if code || bold || inline.contains(.emphasized) {
                let weight: NSFont.Weight = bold ? .bold : .regular
                var font: NSFont = code ? .monospacedSystemFont(ofSize: size, weight: weight)
                    : shioriTextFont(markdownFontFamily, ofSize: size, weight: weight)
                if inline.contains(.emphasized) {
                    font = NSFontManager.shared.convert(font, toHaveTrait: .italicFontMask)
                }
                attributes[.font] = font
            }
            if code {
                attributes[.backgroundColor] = NSColor.quaternaryLabelColor
            }
            if run.link != nil {
                attributes[.foregroundColor] = NSColor.linkColor
                attributes[.underlineStyle] = NSUnderlineStyle.single.rawValue
            } else if isQuote {
                attributes[.foregroundColor] = NSColor.secondaryLabelColor
            }
            if inline.contains(.strikethrough) {
                attributes[.strikethroughStyle] = NSUnderlineStyle.single.rawValue
            }
            storage.addAttributes(attributes, range: range)
        }
    }

    private func hasAdjacentDisplayLine(from cursor: Int, older: Bool) -> Bool {
        guard let layoutManager, let textContainer else { return false }
        layoutManager.ensureLayout(for: textContainer)
        let glyphs = layoutManager.glyphRange(for: textContainer)
        guard glyphs.length > 0 else { return false }
        let text = string as NSString
        let hasTrailingLine = layoutManager.extraLineFragmentTextContainer === textContainer
            && layoutManager.extraLineFragmentRect.height > 0
        if cursor == text.length && hasTrailingLine { return older }

        var character = min(cursor, text.length - 1)
        if selectionAffinity == .upstream, cursor > 0, cursor < text.length {
            let preceding = text.rangeOfCharacter(from: .newlines, options: [], range: NSRange(location: cursor - 1, length: 1))
            if preceding.location == NSNotFound { character -= 1 }
        }
        let glyph = layoutManager.glyphIndexForCharacter(at: character)
        var line = NSRange()
        layoutManager.lineFragmentRect(forGlyphAt: glyph, effectiveRange: &line)
        return older ? line.location > glyphs.location : NSMaxRange(line) < NSMaxRange(glyphs) || hasTrailingLine
    }

    override func keyDown(with event: NSEvent) {
        let previousEscape = lastEscape
        lastEscape = nil
        guard acceptsInput else { return }
        guard isEditable, !hasMarkedText() else {
            super.keyDown(with: event)
            return
        }
        let modifiers = event.modifierFlags.intersection([.shift, .control, .option, .command])
        if event.keyCode == 48, modifiers.isEmpty || modifiers == .shift {
            guard !event.isARepeat else { return }
            if modifiers.isEmpty, onCompletionKey?(.confirm) == true { return }
            if let onTab {
                onTab(modifiers == .shift)
                return
            }
        }
        if modifiers.isEmpty {
            if event.keyCode == 53 {
                guard !event.isARepeat else { return }
                if onCompletionKey?(.cancel) == true { return }
                let twice = previousEscape.map { event.timestamp - $0 <= 0.5 } ?? false
                if onRewindKey?(53, twice) == true {
                    if !twice { lastEscape = event.timestamp }
                    return
                }
            } else if onRewindKey?(event.keyCode, false) == true {
                return
            }
            switch event.keyCode {
            case 125, 126: // Down / Up Arrow
                let older = event.keyCode == 126
                if onCompletionKey?(older ? .moveUp : .moveDown) == true { return }
                let selection = selectedRange()
                if selection.length == 0, !hasAdjacentDisplayLine(from: selection.location, older: older),
                   onHistoryKey?(older, selection.location) == true { return }
            case 36, 76: // Return / Keypad Enter
                if !event.isARepeat {
                    if onCompletionKey?(.confirm) == true { return }
                    onSubmit?()
                }
                return
            default:
                break
            }
        } else if (event.keyCode == 36 || event.keyCode == 76), modifiers == .shift {
            insertNewline(self)
            return
        }
        super.keyDown(with: event)
    }

    override func paste(_ sender: Any?) {
        guard acceptsInput, isEditable else { return }
        if onPaste?(.general) != true { super.paste(sender) }
    }

    override func pasteAsPlainText(_ sender: Any?) {
        guard acceptsInput, isEditable else { return }
        if onPaste?(.general) != true { super.pasteAsPlainText(sender) }
    }
}

func isLongPrompt(_ text: String) -> Bool {
    text.count > 1000 || text.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline).count > 12
}

struct PromptAttachmentsView: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    var attachments: [PromptAttachment]
    var onRemove: ((Int) -> Void)? = nil

    var body: some View {
        ViewThatFits(in: .horizontal) {
            tiles
            ScrollView(.horizontal) {
                tiles
            }
            .scrollIndicators(.hidden)
        }
        .frame(height: 58 + (onRemove == nil ? 0 : 6))
    }

    private var tiles: some View {
        HStack(spacing: 8) {
            ForEach(Array(attachments.enumerated()), id: \.offset) { index, item in
                AttachmentPreview(attachment: item)
                    .padding(.trailing, onRemove == nil ? 0 : 6)
                    .padding(.top, onRemove == nil ? 0 : 6)
                    .overlay(alignment: .topTrailing) {
                        if let onRemove {
                            Button {
                                onRemove(index)
                            } label: {
                                Image(systemName: "xmark.circle.fill")
                                    .symbolRenderingMode(.palette)
                                    .foregroundStyle(.white, .gray)
                            }
                            .buttonStyle(.plain)
                            .help(UIString.removeAttachment.text(language))
                            .accessibilityLabel(Text(UIString.removeAttachment.text(language)))
                        }
                    }
            }
        }
        .fixedSize(horizontal: true, vertical: false)
    }
}

private struct AttachmentPreview: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    let attachment: PromptAttachment
    @State private var isPresented = false

    var body: some View {
        let image = attachment.image.flatMap(NSImage.init(data:))
        Button {
            isPresented.toggle()
        } label: {
            if let image {
                Image(nsImage: image)
                    .resizable()
                    .scaledToFill()
                    .frame(width: 84, height: 58)
                    .clipShape(RoundedRectangle(cornerRadius: 7))
                    .accessibilityLabel(Text(UIString.enlargeImage.text(language)))
            } else if let text = attachment.text {
                let lineCount = text.trimmingCharacters(in: .newlines)
                    .split(omittingEmptySubsequences: false, whereSeparator: \.isNewline).count
                HStack(spacing: 8) {
                    Image(systemName: "doc.text")
                        .foregroundStyle(.secondary)
                    VStack(alignment: .leading, spacing: 3) {
                        Text(lineCount > 1
                             ? String(format: UIString.pastedLines.text(language), Int64(lineCount))
                             : String(format: (text.count == 1 ? UIString.pastedCharacter : .pastedCharacters).text(language), Int64(text.count)))
                            .shioriFont(.caption)
                        Text(text.trimmingCharacters(in: .whitespacesAndNewlines))
                            .shioriFont(.caption)
                            .foregroundStyle(.secondary)
                            .lineLimit(1)
                    }
                    .frame(width: 152, alignment: .leading)
                }
                .padding(.horizontal, 9)
                .frame(height: 54)
                .background(.quaternary, in: RoundedRectangle(cornerRadius: 7))
            }
        }
        .buttonStyle(.plain)
        .popover(isPresented: $isPresented) {
            if let image {
                Image(nsImage: image)
                    .resizable()
                    .scaledToFit()
                    .frame(maxWidth: 640, maxHeight: 440)
                    .padding(10)
            } else if let text = attachment.text {
                ScrollView {
                    Text(text)
                        .shioriFont(.callout, design: .monospaced)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(14)
                }
                .frame(width: 460, height: 280)
            }
        }
    }
}
