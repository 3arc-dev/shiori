import AppKit
import LinkPresentation
import ShioriCore
import SwiftUI

func markdownLinkTarget(_ url: URL, cwd: String) -> URL? {
    switch resolveMarkdownLink(url, cwd: cwd) {
    case .web(let url): url
    case .file(let target): target.url
    case nil: nil
    }
}

struct MarkdownRichText: View {
    @Environment(\.messageThreadLinks) private var threadLinks
    let content: String
    let cwd: String
    var isSecondary: Bool = false

    var body: some View {
        let segments = markdownSegments(content, threadLinks: threadLinks)
        if let segments {
            if segments.count == 1, case .paragraphs(let paragraphs) = segments[0] {
                MarkdownLinkText(paragraphs: paragraphs, cwd: cwd, isSecondary: isSecondary)
            } else {
                VStack(alignment: .leading, spacing: isSecondary ? 8 : 12) {
                    ForEach(Array(segments.enumerated()), id: \.offset) { _, segment in
                        switch segment {
                        case .paragraphs(let paragraphs):
                            MarkdownLinkText(paragraphs: paragraphs, cwd: cwd, isSecondary: isSecondary)
                        case .table(let table):
                            MarkdownTableView(table: table, cwd: cwd, isSecondary: isSecondary)
                        }
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        } else {
            MarkdownLinkText(content: content, cwd: cwd, isSecondary: isSecondary)
        }
    }
}

struct MarkdownLinkText: View {
    @Environment(\.editorPalette) private var palette
    private enum Source {
        case raw(String)
        case paragraphs([MarkdownParagraph])
    }

    private let source: Source
    let cwd: String
    var isSecondary: Bool = false
    @AppStorage("fontFamily") private var fontFamily = ""
    @AppStorage("fontSize") private var fontSize: Double = 13

    init(content: String, cwd: String, isSecondary: Bool = false) {
        self.source = .raw(content)
        self.cwd = cwd
        self.isSecondary = isSecondary
    }

    init(paragraphs: [MarkdownParagraph], cwd: String, isSecondary: Bool = false) {
        self.source = .paragraphs(paragraphs)
        self.cwd = cwd
        self.isSecondary = isSecondary
    }

    var body: some View {
        let attributed: NSAttributedString
        switch source {
        case .raw(let content):
            attributed = markdownAttributedText(content, cwd: cwd, fontSize: fontSize, fontFamily: fontFamily, isSecondary: isSecondary, palette: palette)
        case .paragraphs(let paragraphs):
            attributed = markdownAttributedText(paragraphs: paragraphs, cwd: cwd, fontSize: fontSize, fontFamily: fontFamily, isSecondary: isSecondary, palette: palette)
        }
        return LinkTextRepresentable(text: attributed)
    }
}

extension NSAttributedString.Key {
    static let shioriFileLineRange = NSAttributedString.Key("shiori.fileLineRange")
    static let shioriInlineCode = NSAttributedString.Key("shiori.inlineCode")
    static let shioriBlockQuote = NSAttributedString.Key("shiori.blockQuote")
    static let shioriThematicBreak = NSAttributedString.Key("shiori.thematicBreak")
}

private func isMarkdownListStyle(_ style: MarkdownParagraph.Style) -> Bool {
    switch style {
    case .list, .taskList: true
    default: false
    }
}

@MainActor
func markdownAttributedText(_ content: String, cwd: String, fontSize: Double, fontFamily: String = "", isSecondary: Bool = false, palette: EditorPalette? = nil) -> NSAttributedString {
    let paragraphs = markdownParagraphs(content) ?? [MarkdownParagraph(
        text: (try? AttributedString(markdown: content, options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace)))
            ?? AttributedString(content),
        style: .body
    )]
    return markdownAttributedText(paragraphs: paragraphs, cwd: cwd, fontSize: fontSize, fontFamily: fontFamily, isSecondary: isSecondary, palette: palette)
}

@MainActor
func markdownAttributedText(
    paragraphs: [MarkdownParagraph], cwd: String, fontSize: Double, fontFamily: String = "", isSecondary: Bool = false, palette: EditorPalette? = nil
) -> NSAttributedString {
    let result = NSMutableAttributedString()
    let bodyFont = shioriTextFont(fontFamily, ofSize: shioriFontPointSize(isSecondary ? .callout : .body, fontSize: fontSize))
    let baseTextColor: NSColor = palette.map { $0.text(on: $0[0], secondary: isSecondary) } ?? (isSecondary ? .secondaryLabelColor : .labelColor)
    let mutedColor: NSColor = isSecondary ? .tertiaryLabelColor : .secondaryLabelColor
    for (index, paragraph) in paragraphs.enumerated() {
        let style = NSMutableParagraphStyle()
        style.lineSpacing = shioriLineSpacing(base: isSecondary ? 2 : 3, fontSize: fontSize)
        var font = bodyFont
        var color = baseTextColor
        var markerColor = mutedColor
        var prefix = ""
        var extraAttributes: [NSAttributedString.Key: Any] = [:]

        switch paragraph.style {
        case .heading(let level):
            switch level {
            case ...1:
                font = shioriTextFont(
                    fontFamily,
                    ofSize: shioriFontPointSize(isSecondary ? .headline : .title2, fontSize: fontSize),
                    weight: .bold
                )
            case 2:
                font = shioriTextFont(
                    fontFamily,
                    ofSize: shioriFontPointSize(isSecondary ? .callout : .title3, fontSize: fontSize),
                    weight: .semibold
                )
            default:
                font = shioriTextFont(
                    fontFamily,
                    ofSize: shioriFontPointSize(isSecondary ? .callout : .headline, fontSize: fontSize),
                    weight: .semibold
                )
            }
            style.headerLevel = level
            style.lineSpacing = 0
            if index > 0 {
                let beforeBase: Double = isSecondary ? (level <= 2 ? 12 : 10) : (level <= 2 ? 18 : 14)
                style.paragraphSpacingBefore = shioriLineSpacing(base: beforeBase, fontSize: fontSize)
            }
        case .list(let marker, let depth):
            prefix = marker.isEmpty ? "" : "\(marker)  "
            style.firstLineHeadIndent = CGFloat(depth) * 14
            style.headIndent = style.firstLineHeadIndent + (prefix as NSString).size(withAttributes: [.font: font]).width
        case .taskList(let checked, let depth):
            prefix = checked ? "☑  " : "☐  "
            markerColor = checked ? .controlAccentColor : mutedColor
            style.firstLineHeadIndent = CGFloat(depth) * 14
            style.headIndent = style.firstLineHeadIndent + (prefix as NSString).size(withAttributes: [.font: font]).width
        case .quote:
            color = mutedColor
            style.firstLineHeadIndent = 14
            style.headIndent = 14
            extraAttributes[.shioriBlockQuote] = true
        case .thematicBreak:
            font = .systemFont(ofSize: max(6, shioriFontPointSize(.caption2, fontSize: fontSize) * 0.7))
            color = .clear
            style.lineSpacing = 0
            if index > 0 {
                style.paragraphSpacingBefore = shioriLineSpacing(base: 8, fontSize: fontSize)
            }
            extraAttributes[.shioriThematicBreak] = true
        case .body:
            break
        }

        let hasNext = index + 1 < paragraphs.count
        if hasNext {
            switch paragraph.style {
            case .heading:
                style.paragraphSpacing = shioriLineSpacing(base: isSecondary ? 4 : 6, fontSize: fontSize)
            case .list, .taskList:
                let nextIsList = isMarkdownListStyle(paragraphs[index + 1].style)
                let endSpacing: Double = isSecondary ? 8 : 12
                style.paragraphSpacing = shioriLineSpacing(base: nextIsList ? 4 : endSpacing, fontSize: fontSize)
            case .thematicBreak:
                style.paragraphSpacing = shioriLineSpacing(base: 8, fontSize: fontSize)
            default:
                style.paragraphSpacing = shioriLineSpacing(base: isSecondary ? 8 : 12, fontSize: fontSize)
            }
        } else {
            style.paragraphSpacing = 0
        }

        var attributes: [NSAttributedString.Key: Any] = [
            .font: font,
            .foregroundColor: color,
            .paragraphStyle: style,
        ]
        for (k, v) in extraAttributes {
            attributes[k] = v
        }

        if case .thematicBreak = paragraph.style {
            result.append(NSAttributedString(string: "---", attributes: attributes))
        } else {
            if !prefix.isEmpty {
                var markerAttributes = attributes
                markerAttributes[.foregroundColor] = markerColor
                result.append(NSAttributedString(string: prefix, attributes: markerAttributes))
            }
            result.append(formattedMarkdownInline(paragraph.text, cwd: cwd, font: font, heading: style.headerLevel > 0, attributes: attributes))
        }
        if hasNext {
            var newlineAttributes = attributes
            newlineAttributes.removeValue(forKey: .shioriInlineCode)
            newlineAttributes.removeValue(forKey: .shioriThematicBreak)
            if case .quote = paragraph.style, paragraphs[index + 1].style != .quote {
                newlineAttributes.removeValue(forKey: .shioriBlockQuote)
            }
            result.append(NSAttributedString(string: "\n", attributes: newlineAttributes))
        }
    }
    return result
}

private let webLinkDetector = try? NSDataDetector(types: NSTextCheckingResult.CheckingType.link.rawValue)

@MainActor
private func formattedMarkdownInline(
    _ text: AttributedString, cwd: String, font: NSFont, heading: Bool, attributes: [NSAttributedString.Key: Any]
) -> NSAttributedString {
    let plain = String(text.characters)
    let result = NSMutableAttributedString(string: plain, attributes: attributes)
    var explicitRanges: [NSRange] = []
    var location = 0
    for run in text.runs {
        let length = String(text[run.range].characters).utf16.count
        let range = NSRange(location: location, length: length)
        location += length
        if let url = run.link {
            explicitRanges.append(range)
            if parseShioriThreadURL(url) != nil {
                result.addAttribute(.link, value: url, range: range)
            } else {
                switch resolveMarkdownLink(url, cwd: cwd) {
                case .web(let url):
                    result.addAttribute(.link, value: url, range: range)
                case .file(let target):
                    result.addAttribute(.link, value: target.url, range: range)
                    if let lineRange = target.lineRange {
                        result.addAttribute(.shioriFileLineRange, value: lineRange, range: range)
                    }
                case nil:
                    break
                }
            }
        }
        guard let intent = run.inlinePresentationIntent else { continue }
        let bold = heading || intent.contains(.stronglyEmphasized)
        var inlineFont = font
        if intent.contains(.code) {
            explicitRanges.append(range)
            inlineFont = .monospacedSystemFont(ofSize: font.pointSize * 0.92, weight: bold ? .semibold : .regular)
            result.addAttribute(.shioriInlineCode, value: true, range: range)
        } else if intent.contains(.stronglyEmphasized) {
            inlineFont = NSFontManager.shared.convert(font, toHaveTrait: .boldFontMask)
        }
        if intent.contains(.emphasized) {
            inlineFont = NSFontManager.shared.convert(inlineFont, toHaveTrait: .italicFontMask)
        }
        result.addAttribute(.font, value: inlineFont, range: range)
        if intent.contains(.strikethrough) {
            result.addAttribute(.strikethroughStyle, value: NSUnderlineStyle.single.rawValue, range: range)
        }
    }

    if plain.localizedCaseInsensitiveContains("http://") || plain.localizedCaseInsensitiveContains("https://") {
        webLinkDetector?.enumerateMatches(in: plain, range: NSRange(location: 0, length: result.length)) { match, _, _ in
            guard let match, let url = match.url, let range = Range(match.range, in: plain),
                  let scheme = url.scheme?.lowercased(), scheme == "http" || scheme == "https",
                  plain[range].lowercased().hasPrefix("\(scheme)://"),
                  !explicitRanges.contains(where: { NSIntersectionRange($0, match.range).length > 0 }) else { return }
            result.addAttribute(.link, value: url, range: match.range)
        }
    }
    return result
}

@MainActor
func markdownTableCellAttributedText(
    _ text: AttributedString,
    cwd: String,
    fontSize: Double,
    fontFamily: String = "",
    isHeader: Bool,
    isSecondary: Bool = false,
    alignment: MarkdownTable.Alignment = .left
) -> NSAttributedString {
    let pointSize = shioriFontPointSize(isSecondary ? .callout : .body, fontSize: fontSize)
    let font = shioriTextFont(fontFamily, ofSize: pointSize, weight: isHeader ? .semibold : .regular)
    let color: NSColor = isSecondary ? .secondaryLabelColor : .labelColor
    let style = NSMutableParagraphStyle()
    style.lineSpacing = shioriLineSpacing(base: isSecondary ? 1.5 : 2.5, fontSize: fontSize)
    switch alignment {
    case .left:
        style.alignment = .left
    case .center:
        style.alignment = .center
    case .right:
        style.alignment = .right
    }
    let attributes: [NSAttributedString.Key: Any] = [
        .font: font,
        .foregroundColor: color,
        .paragraphStyle: style,
    ]
    return formattedMarkdownInline(text, cwd: cwd, font: font, heading: isHeader, attributes: attributes)
}

private struct MarkdownTableContainerWidthKey: PreferenceKey {
    static let defaultValue: CGFloat = 0

    static func reduce(value: inout CGFloat, nextValue: () -> CGFloat) {
        let next = nextValue()
        if next > 0 {
            value = next
        }
    }
}

private struct MarkdownTableView: View {
    let table: MarkdownTable
    let cwd: String
    var isSecondary: Bool = false
    @AppStorage("fontFamily") private var fontFamily = ""
    @AppStorage("fontSize") private var fontSize: Double = 13
    @State private var containerWidth: CGFloat = 0

    private var columnCount: Int {
        table.alignments.count
    }

    private var totalRows: Int {
        1 + table.rows.count
    }

    private var cellHorizontalPadding: CGFloat {
        isSecondary ? 8 : 10
    }

    private var cellVerticalPadding: CGFloat {
        isSecondary ? 5 : 7
    }

    private var minRowHeight: CGFloat {
        let lineHeight = shioriFontPointSize(isSecondary ? .callout : .body, fontSize: fontSize) * 1.35
        return ceil(lineHeight + cellVerticalPadding * 2)
    }

    private func cellText(row: Int, col: Int) -> AttributedString {
        if row == 0 {
            return col < table.header.count ? table.header[col] : AttributedString()
        }
        let bodyRow = row - 1
        guard bodyRow < table.rows.count, col < table.rows[bodyRow].count else {
            return AttributedString()
        }
        return table.rows[bodyRow][col]
    }

    private func cellAlignment(col: Int) -> Alignment {
        guard col < table.alignments.count else { return .topLeading }
        switch table.alignments[col] {
        case .left: return .topLeading
        case .center: return .top
        case .right: return .topTrailing
        }
    }

    private func rowBackground(row: Int) -> Color {
        if row == 0 {
            return Color(nsColor: .controlBackgroundColor)
        }
        return row % 2 == 0 ? Color.primary.opacity(0.025) : Color.clear
    }

    var body: some View {
        if columnCount > 0 {
            let effectiveAvailableWidth = containerWidth > 0 ? containerWidth : 600
            ScrollView(.horizontal, showsIndicators: true) {
                MarkdownTableGridLayout(
                    columnCount: columnCount,
                    rowCount: totalRows,
                    availableWidth: effectiveAvailableWidth,
                    minRowHeight: minRowHeight
                ) {
                    ForEach(0..<totalRows, id: \.self) { row in
                        ForEach(0..<columnCount, id: \.self) { col in
                            let content = cellText(row: row, col: col)
                            let align = col < table.alignments.count ? table.alignments[col] : .left
                            Group {
                                if content.characters.isEmpty {
                                    Color.clear.frame(width: 0, height: 0)
                                } else {
                                    LinkTextRepresentable(
                                        text: markdownTableCellAttributedText(
                                            content,
                                            cwd: cwd,
                                            fontSize: fontSize,
                                            fontFamily: fontFamily,
                                            isHeader: row == 0,
                                            isSecondary: isSecondary,
                                            alignment: align
                                        )
                                    )
                                }
                            }
                            .padding(.horizontal, cellHorizontalPadding)
                            .padding(.vertical, cellVerticalPadding)
                            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: cellAlignment(col: col))
                            .background(rowBackground(row: row))
                            .overlay(alignment: .bottom) {
                                if row < totalRows - 1 {
                                    Rectangle()
                                        .fill(row == 0 ? Color(nsColor: .separatorColor) : Color(nsColor: .separatorColor).opacity(0.55))
                                        .frame(height: 1)
                                }
                            }
                            .overlay(alignment: .trailing) {
                                if col < columnCount - 1 {
                                    Rectangle()
                                        .fill(Color(nsColor: .separatorColor).opacity(0.45))
                                        .frame(width: 1)
                                }
                            }
                        }
                    }
                }
                .background(Color.primary.opacity(0.02))
                .clipShape(RoundedRectangle(cornerRadius: 6))
                .overlay(
                    RoundedRectangle(cornerRadius: 6)
                        .strokeBorder(Color(nsColor: .separatorColor), lineWidth: 1)
                )
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                GeometryReader { proxy in
                    Color.clear.preference(key: MarkdownTableContainerWidthKey.self, value: proxy.size.width)
                }
            )
            .onPreferenceChange(MarkdownTableContainerWidthKey.self) { width in
                if width > 0, abs(containerWidth - width) > 0.5 {
                    containerWidth = width
                }
            }
        }
    }
}

private struct MarkdownTableGridLayout: Layout {
    let columnCount: Int
    let rowCount: Int
    let availableWidth: CGFloat?
    let minRowHeight: CGFloat

    struct Cache {
        var columnWidths: [CGFloat] = []
        var rowHeights: [CGFloat] = []
        var targetWidth: CGFloat?
    }

    func makeCache(subviews: Subviews) -> Cache {
        Cache()
    }

    func updateCache(_ cache: inout Cache, subviews: Subviews) {
        cache = Cache()
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout Cache) -> CGSize {
        guard columnCount > 0, rowCount > 0, subviews.count == columnCount * rowCount else {
            cache = Cache()
            return .zero
        }

        let targetWidth = availableWidth ?? proposal.width.flatMap { $0.isFinite ? $0 : nil }
        if cache.columnWidths.count == columnCount, cache.rowHeights.count == rowCount,
           cache.targetWidth == targetWidth {
            return CGSize(width: max(1, cache.columnWidths.reduce(0, +)), height: max(1, cache.rowHeights.reduce(0, +)))
        }

        var idealWidths = Array(repeating: CGFloat(0), count: columnCount)
        for row in 0..<rowCount {
            for col in 0..<columnCount {
                let size = subviews[row * columnCount + col].sizeThatFits(.unspecified)
                if size.width.isFinite {
                    idealWidths[col] = max(idealWidths[col], ceil(size.width))
                }
            }
        }

        let columnWidths = computeMarkdownTableColumnWidths(
            idealWidths: idealWidths,
            availableWidth: targetWidth
        )

        var rowHeights = Array(repeating: minRowHeight, count: rowCount)
        for row in 0..<rowCount {
            for col in 0..<columnCount {
                let measured = subviews[row * columnCount + col].sizeThatFits(
                    ProposedViewSize(width: columnWidths[col], height: nil)
                )
                if measured.height.isFinite {
                    rowHeights[row] = max(rowHeights[row], ceil(measured.height))
                }
            }
        }

        cache.columnWidths = columnWidths
        cache.rowHeights = rowHeights
        cache.targetWidth = targetWidth

        let totalWidth = columnWidths.reduce(0, +)
        let totalHeight = rowHeights.reduce(0, +)
        return CGSize(width: max(1, totalWidth), height: max(1, totalHeight))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout Cache) {
        guard columnCount > 0, rowCount > 0, subviews.count == columnCount * rowCount else { return }
        let targetWidth = availableWidth ?? proposal.width.flatMap { $0.isFinite ? $0 : nil }
        if cache.columnWidths.count != columnCount
            || cache.rowHeights.count != rowCount
            || cache.targetWidth != targetWidth
        {
            _ = sizeThatFits(proposal: proposal, subviews: subviews, cache: &cache)
        }
        var y = bounds.minY
        for row in 0..<rowCount {
            let rowHeight = cache.rowHeights[row]
            var x = bounds.minX
            for col in 0..<columnCount {
                let colWidth = cache.columnWidths[col]
                subviews[row * columnCount + col].place(
                    at: CGPoint(x: x, y: y),
                    anchor: .topLeading,
                    proposal: ProposedViewSize(width: colWidth, height: rowHeight)
                )
                x += colWidth
            }
            y += rowHeight
        }
    }
}

private struct OpenFileLinkPreviewKey: EnvironmentKey {
    static let defaultValue: (@MainActor (FilePreviewTarget) -> Void)? = nil
}

extension EnvironmentValues {
    var openFileLinkPreview: (@MainActor (FilePreviewTarget) -> Void)? {
        get { self[OpenFileLinkPreviewKey.self] }
        set { self[OpenFileLinkPreviewKey.self] = newValue }
    }
}

struct LinkTextRepresentable: NSViewRepresentable {
    let text: NSAttributedString
    @Environment(\.messageThreadLinks) private var threadLinks
    @Environment(\.openFileLinkPreview) private var openFileLinkPreview

    func makeNSView(context: Context) -> LinkTextView {
        makeLinkTextView()
    }

    func updateNSView(_ view: LinkTextView, context: Context) {
        view.threadLinks = threadLinks
        view.openFileLinkPreview = openFileLinkPreview
        view.applyAttributedText(text)
    }

    func sizeThatFits(_ proposal: ProposedViewSize, nsView view: LinkTextView, context: Context) -> CGSize? {
        linkTextSize(view, proposedWidth: proposal.width)
    }
}

@MainActor
func makeLinkTextView() -> LinkTextView {
    let storage = NSTextStorage()
    let layout = NSLayoutManager()
    let container = NSTextContainer(size: CGSize(width: 100_000, height: CGFloat.greatestFiniteMagnitude))
    container.widthTracksTextView = false
    container.lineFragmentPadding = 0
    layout.addTextContainer(container)
    storage.addLayoutManager(layout)
    let view = LinkTextView(frame: .zero, textContainer: container)
    view.isEditable = false
    view.isSelectable = true
    view.drawsBackground = false
    view.textContainerInset = .zero
    view.isHorizontallyResizable = false
    view.isVerticallyResizable = false
    view.minSize = .zero
    view.maxSize = NSSize(width: CGFloat.greatestFiniteMagnitude, height: CGFloat.greatestFiniteMagnitude)
    // Set widthTracksTextView to false explicitly afterward because isHorizontallyResizable = false resets it to true.
    container.widthTracksTextView = false
    return view
}

@MainActor
func linkTextSize(_ view: LinkTextView, proposedWidth: CGFloat?) -> CGSize? {
    guard let storage = view.textStorage else { return nil }
    return view.measureText(storage, proposedWidth: proposedWidth)
}

final class LinkTextMeasurement {
    private let storage = NSTextStorage()
    private let layout = NSLayoutManager()
    private let container = NSTextContainer(size: .zero)
    private struct Key: Hashable { let width: CGFloat; let constrained: Bool }
    private var sizes: [Key: CGSize] = [:]
    private(set) var layoutCount = 0

    init() {
        container.lineFragmentPadding = 0
        container.widthTracksTextView = false
        layout.addTextContainer(container)
        storage.addLayoutManager(layout)
    }

    func size(_ text: NSAttributedString, proposedWidth: CGFloat?) -> CGSize {
        if !storage.isEqual(to: text) {
            storage.setAttributedString(text)
            sizes.removeAll()
        }
        let finiteWidth = proposedWidth.flatMap { $0.isFinite ? $0 : nil }
        let targetWidth = max(1, finiteWidth ?? 100_000)
        let key = Key(width: finiteWidth ?? targetWidth, constrained: finiteWidth != nil)
        if let cached = sizes[key] { return cached }
        let nextSize = CGSize(width: targetWidth, height: .greatestFiniteMagnitude)
        if container.containerSize != nextSize {
            container.containerSize = nextSize
        }
        layout.ensureLayout(for: container)
        layoutCount += 1
        let used = layout.usedRect(for: container).size
        var width = finiteWidth.map { min(ceil(used.width), $0) } ?? ceil(used.width)
        if let finiteWidth {
            storage.enumerateAttribute(.shioriThematicBreak, in: NSRange(location: 0, length: storage.length)) { value, _, stop in
                if value != nil {
                    width = finiteWidth
                    stop.pointee = true
                }
            }
        }
        let result = CGSize(width: max(1, width), height: max(1, ceil(used.height)))
        if sizes.count >= 8 { sizes.removeAll() }
        sizes[key] = result
        return result
    }
}

final class LinkTextView: NSTextView {
    private struct Link {
        let url: URL
        let rect: NSRect
        let lineRange: ClosedRange<Int>?
    }

    // TextKit substituted fallback fonts in storage, so it differed from unchanged Markdown input.
    private var lastAppliedText: NSAttributedString?
    private let measurement = LinkTextMeasurement()
    func measureText(_ text: NSAttributedString, proposedWidth: CGFloat?) -> CGSize {
        measurement.size(text, proposedWidth: proposedWidth)
    }
    var openFileLinkPreview: (@MainActor (FilePreviewTarget) -> Void)?
    var threadLinks = MessageThreadLinks([]) { _ in }
    var openExternalURL: (URL) -> Void = { NSWorkspace.shared.open($0) }
    var revealFileInFinder: (URL) -> Void = { NSWorkspace.shared.activateFileViewerSelecting([$0]) }
    var commandClickOverrideForTesting: Bool?
    /// Lets tests override the key-window state. With nil, use window?.isKeyWindow.
    var keyWindowOverrideForTesting: Bool?
    /// Lets tests override the pointer location in window coordinates. With nil, use mouseLocationOutsideOfEventStream.
    var mouseLocationInWindowOverrideForTesting: NSPoint?
    private var tracking: NSTrackingArea?
    private var hover: Task<Void, Never>?
    private(set) var hoveredURL: URL?
    private var hoveredRect: NSRect?
    private var preview: NSPopover?
    private var hoverReevaluationGeneration: UInt64 = 0
    private var hoverReevaluationScheduled = false

    /// Enable hover under the same conditions as the .activeInKeyWindow tracking area.
    private var isKeyWindowForHover: Bool {
        keyWindowOverrideForTesting ?? (window?.isKeyWindow == true)
    }

    override func setFrameSize(_ newSize: NSSize) {
        let widthChanged = abs(frame.size.width - newSize.width) > 0.5
        super.setFrameSize(newSize)
        if let container = textContainer, newSize.width > 0 {
            let next = CGSize(width: newSize.width, height: .greatestFiniteMagnitude)
            if abs(container.containerSize.width - next.width) > 0.5 || container.containerSize.height != next.height {
                container.containerSize = next
            }
        }
        if widthChanged {
            if hoveredURL != nil {
                scheduleHoverReevaluation()
            }
        }
    }

    func applyAttributedText(_ text: NSAttributedString, mouseLocationInWindow: NSPoint? = nil) {
        guard let storage = textStorage, lastAppliedText?.isEqual(to: text) != true else { return }
        lastAppliedText = NSAttributedString(attributedString: text)

        let previousSelection = selectedRange()
        let previousSelectedText: String?
        if previousSelection.location != NSNotFound,
           previousSelection.length > 0,
           NSMaxRange(previousSelection) <= (storage.string as NSString).length {
            previousSelectedText = (storage.string as NSString).substring(with: previousSelection)
        } else {
            previousSelectedText = nil
        }

        storage.setAttributedString(text)

        if let previousSelectedText {
            let nextString = storage.string as NSString
            if NSMaxRange(previousSelection) <= nextString.length,
               nextString.substring(with: previousSelection) == previousSelectedText {
                setSelectedRange(previousSelection)
            }
        }

        invalidateIntrinsicContentSize()
        needsDisplay = true
        if let mouseLocationInWindow {
            reevaluateHover(atWindowPoint: mouseLocationInWindow)
        } else {
            scheduleHoverReevaluation()
        }
    }

    override func drawBackground(in rect: NSRect) {
        drawMarkdownDecorations(in: rect)
        super.drawBackground(in: rect)
    }

    private func drawMarkdownDecorations(in rect: NSRect) {
        guard let layout = layoutManager, let container = textContainer, let storage = textStorage,
              storage.length > 0 else { return }
        let origin = textContainerOrigin
        let leftEdge = bounds.minX
        let containerRect = rect.offsetBy(dx: -origin.x, dy: -origin.y)
        let visibleGlyphRange = layout.glyphRange(forBoundingRect: containerRect, in: container)
        guard visibleGlyphRange.length > 0 else { return }
        let visibleCharRange = layout.characterRange(forGlyphRange: visibleGlyphRange, actualGlyphRange: nil)

        let isDark = effectiveAppearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
        let pillColor = isDark
            ? NSColor.white.withAlphaComponent(0.10)
            : NSColor.black.withAlphaComponent(0.06)
        let quoteBarColor = NSColor.secondaryLabelColor.withAlphaComponent(0.42)
        let ruleColor = NSColor.separatorColor

        // Use the whole quote so a partial redraw only clips the existing bar.
        let textRange = NSRange(location: 0, length: storage.length)
        storage.enumerateAttribute(.shioriBlockQuote, in: visibleCharRange) { value, range, _ in
            guard value != nil else { return }
            var quoteRange = NSRange()
            _ = storage.attribute(.shioriBlockQuote, at: range.location, longestEffectiveRange: &quoteRange, in: textRange)
            let glyphRange = layout.glyphRange(forCharacterRange: quoteRange, actualCharacterRange: nil)
            guard glyphRange.length > 0 else { return }
            let minY = layout.lineFragmentUsedRect(forGlyphAt: glyphRange.location, effectiveRange: nil).minY
            let maxY = layout.lineFragmentUsedRect(forGlyphAt: NSMaxRange(glyphRange) - 1, effectiveRange: nil).maxY
            guard minY < maxY else { return }
            let barRect = NSRect(
                x: origin.x + 2,
                y: origin.y + minY + 1,
                width: 3,
                height: max(2, maxY - minY - 2)
            )
            quoteBarColor.setFill()
            NSBezierPath(roundedRect: barRect, xRadius: 1.5, yRadius: 1.5).fill()
        }

        // Thematic break hairline
        storage.enumerateAttribute(.shioriThematicBreak, in: visibleCharRange) { value, range, _ in
            guard value != nil else { return }
            let glyphRange = layout.glyphRange(forCharacterRange: range, actualCharacterRange: nil)
            guard glyphRange.length > 0 else { return }
            let lineRect = layout.lineFragmentRect(forGlyphAt: glyphRange.location, effectiveRange: nil)
            let ruleWidth = max(0, min(bounds.width - origin.x, container.containerSize.width))
            let y = floor(origin.y + lineRect.midY) + 0.5
            let ruleRect = NSRect(x: origin.x, y: y, width: ruleWidth, height: 1)
            ruleColor.setFill()
            ruleRect.fill()
        }

        // Inline code rounded background pills (drawn beneath selection highlight)
        storage.enumerateAttribute(.shioriInlineCode, in: visibleCharRange) { value, range, _ in
            guard value != nil else { return }
            let glyphRange = layout.glyphRange(forCharacterRange: range, actualCharacterRange: nil)
            guard glyphRange.length > 0 else { return }
            pillColor.setFill()
            layout.enumerateEnclosingRects(
                forGlyphRange: glyphRange,
                withinSelectedGlyphRange: NSRange(location: NSNotFound, length: 0),
                in: container
            ) { enclosingRect, _ in
                var pillRect = enclosingRect
                    .offsetBy(dx: origin.x, dy: origin.y)
                    .insetBy(dx: -2, dy: 0.5)
                let left = max(pillRect.minX, leftEdge)
                guard left < pillRect.maxX else { return }
                pillRect.size.width = pillRect.maxX - left
                pillRect.origin.x = left
                NSBezierPath(roundedRect: pillRect, xRadius: 4, yRadius: 4).fill()
            }
        }
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let tracking { removeTrackingArea(tracking) }
        let area = NSTrackingArea(rect: .zero, options: [.activeInKeyWindow, .inVisibleRect, .mouseMoved, .mouseEnteredAndExited], owner: self)
        addTrackingArea(area)
        tracking = area
    }

    override func viewWillMove(toWindow newWindow: NSWindow?) {
        cancelHover()
        preview?.close()
        super.viewWillMove(toWindow: newWindow)
    }

    override func mouseEntered(with event: NSEvent) {
        updateHover(event)
    }

    override func mouseMoved(with event: NSEvent) {
        super.mouseMoved(with: event)
        updateHover(event)
    }

    override func mouseExited(with event: NSEvent) {
        cancelHover()
    }

    override func mouseDown(with event: NSEvent) {
        cancelHover()
        super.mouseDown(with: event)
    }

    override func scrollWheel(with event: NSEvent) {
        cancelHover()
        super.scrollWheel(with: event)
    }

    func cancelHover() {
        cancelScheduledHoverReevaluation()
        hover?.cancel()
        hover = nil
        hoveredURL = nil
        hoveredRect = nil
        if preview?.behavior == .applicationDefined {
            preview?.close()
            preview = nil
        }
    }

    /// Defer hit testing to the next run loop turn when called from updateNSView (during an
    /// AttributeGraph update) or setFrameSize (during layout). Calling contentView.hitTest
    /// synchronously reenters AttributeGraph through NSHostingView.hitTest and hangs in AG::Graph::print_cycle.
    func scheduleHoverReevaluation() {
        guard !hoverReevaluationScheduled else { return }
        hoverReevaluationScheduled = true
        let generation = hoverReevaluationGeneration
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            guard self.hoverReevaluationScheduled, self.hoverReevaluationGeneration == generation else { return }
            self.hoverReevaluationScheduled = false
            guard self.window != nil else { return }
            self.reevaluateHover()
        }
    }

    private func cancelScheduledHoverReevaluation() {
        hoverReevaluationGeneration &+= 1
        hoverReevaluationScheduled = false
    }

    func reevaluateHover(atWindowPoint explicitWindowPoint: NSPoint? = nil) {
        cancelScheduledHoverReevaluation()
        // Apply the .activeInKeyWindow tracking area rule when reevaluating hover after text
        // changes or resizing. Hover starts only in the key window, even if the pointer is over a link.
        // Keep open previews and cancel pending tasks.
        guard isKeyWindowForHover else {
            if preview?.isShown != true {
                cancelHover()
            } else {
                hover?.cancel()
                hover = nil
            }
            return
        }
        let windowPoint: NSPoint
        if let explicitWindowPoint {
            windowPoint = explicitWindowPoint
        } else if let override = mouseLocationInWindowOverrideForTesting {
            windowPoint = override
        } else if let window {
            windowPoint = window.mouseLocationOutsideOfEventStream
        } else {
            cancelHover()
            return
        }
        let point = convert(windowPoint, from: nil)
        guard visibleRect.contains(point) else {
            cancelHover()
            return
        }
        if explicitWindowPoint == nil, let window, let contentView = window.contentView {
            let hitPoint = contentView.superview?.convert(windowPoint, from: nil) ?? windowPoint
            if let hit = contentView.hitTest(hitPoint), hit !== self && !hit.isDescendant(of: self) {
                cancelHover()
                return
            }
        }
        updateHover(at: point)
    }

    private func updateHover(_ event: NSEvent) {
        cancelScheduledHoverReevaluation()
        updateHover(at: convert(event.locationInWindow, from: nil))
    }

    private func updateHover(at point: NSPoint) {
        guard preview?.isShown != true || preview?.behavior == .applicationDefined,
              let target = link(at: point), parseShioriThreadURL(target.url) == nil else {
            cancelHover()
            return
        }
        if hoveredURL == target.url {
            // For the same pending URL, update the anchor without restarting the timer.
            // Use the latest rectangle when showing the preview and move open previews to it.
            if let popover = preview, popover.isShown, popover.behavior == .applicationDefined,
               let prevRect = hoveredRect,
               abs(prevRect.minX - target.rect.minX) > 1 || abs(prevRect.minY - target.rect.minY) > 1 {
                popover.positioningRect = target.rect
            }
            hoveredRect = target.rect
            return
        }
        cancelHover()
        hoveredURL = target.url
        hoveredRect = target.rect
        hover = Task { [weak self] in
            try? await Task.sleep(for: .milliseconds(500))
            guard !Task.isCancelled, let self else { return }
            // Cancel the preview if the window loses key status while the task is waiting.
            guard self.isKeyWindowForHover else { return }
            if self.hoverReevaluationScheduled {
                self.reevaluateHover()
                guard !Task.isCancelled else { return }
            }
            guard let url = self.hoveredURL, let anchor = self.hoveredRect else { return }
            self.showHoverPreview(url, at: anchor)
        }
    }

    func linkRect(at charIndex: Int) -> NSRect? {
        guard let layout = layoutManager, let container = textContainer, let storage = textStorage,
              charIndex >= 0, charIndex < storage.length else { return nil }
        layout.ensureLayout(for: container)
        let glyphs = layout.glyphRange(forCharacterRange: NSRange(location: charIndex, length: 1), actualCharacterRange: nil)
        guard glyphs.length > 0 else { return nil }
        return layout.boundingRect(forGlyphRange: glyphs, in: container)
            .offsetBy(dx: textContainerOrigin.x, dy: textContainerOrigin.y)
    }

    var hasActiveHoverTaskForTesting: Bool {
        hover != nil
    }

    var hoveredRectForTesting: NSRect? {
        hoveredRect
    }

    var shownPreviewAnchorRectForTesting: NSRect? {
        guard let preview, preview.isShown, preview.behavior == .applicationDefined else { return nil }
        return preview.positioningRect
    }

    private func link(at point: NSPoint) -> Link? {
        guard let layout = layoutManager, let container = textContainer, let storage = textStorage,
              layout.numberOfGlyphs > 0 else { return nil }
        let origin = textContainerOrigin
        let relative = NSPoint(x: point.x - origin.x, y: point.y - origin.y)
        let glyph = layout.glyphIndex(for: relative, in: container)
        guard glyph < layout.numberOfGlyphs else { return nil }
        let bounds = layout.boundingRect(forGlyphRange: NSRange(location: glyph, length: 1), in: container)
        let index = layout.characterIndexForGlyph(at: glyph)
        guard bounds.contains(relative), index < storage.length,
              let url = storage.attribute(.link, at: index, effectiveRange: nil) as? URL else { return nil }
        return Link(url: url, rect: bounds.offsetBy(dx: origin.x, dy: origin.y), lineRange: fileLineRange(at: index))
    }

    private func fileLineRange(at index: Int) -> ClosedRange<Int>? {
        textStorage?.attribute(.shioriFileLineRange, at: index, effectiveRange: nil) as? ClosedRange<Int>
    }

    override func clicked(onLink link: Any, at charIndex: Int) {
        guard let url = link as? URL, let rect = linkRect(at: charIndex) else { return }
        cancelHover()
        preview?.close()
        if parseShioriThreadURL(url) != nil {
            _ = threadLinks.open(url)
            return
        }
        guard url.isFileURL else {
            openExternalURL(url)
            return
        }

        let isCommandClick = commandClickOverrideForTesting ?? (NSApp.currentEvent?.modifierFlags.contains(.command) == true)
        switch classifyFileForPreview(url) {
        case .error(let message):
            showFilePopover(message, at: rect, onHover: false)
        case .revealInFinder:
            revealFileInFinder(url)
        case .text, .image:
            if isCommandClick {
                openExternalURL(url)
            } else {
                openFileLinkPreview?(FilePreviewTarget(url: url, lineRange: fileLineRange(at: charIndex)))
            }
        case .openExternally:
            openExternalURL(url)
        }
    }

    override func menu(for event: NSEvent) -> NSMenu? {
        if let target = link(at: convert(event.locationInWindow, from: nil)) {
            cancelHover()
            return linkMenu(for: target.url, at: target.rect, lineRange: target.lineRange)
        }
        return super.menu(for: event)
    }

    func linkMenu(for url: URL, at rect: NSRect, lineRange: ClosedRange<Int>? = nil) -> NSMenu {
        let target = Link(url: url, rect: rect, lineRange: lineRange)
        let menu = NSMenu()
        let language = UILanguage.stored()

        func addItem(_ title: String, action: Selector) {
            let item = NSMenuItem(title: title, action: action, keyEquivalent: "")
            item.target = self
            item.representedObject = target
            menu.addItem(item)
        }

        if url.isFileURL {
            let kind = classifyFileForPreview(url)
            if kind.opensInRightPane {
                addItem(UIString.preview.text(language), action: #selector(previewLink(_:)))
            }
            switch kind {
            case .image, .text, .openExternally:
                addItem(UIString.openDefault.text(language), action: #selector(openLink(_:)))
            case .error, .revealInFinder:
                break
            }
            addItem(UIString.showFinder.text(language), action: #selector(revealLink(_:)))
        } else if parseShioriThreadURL(url) == nil {
            addItem(UIString.openBrowser.text(language), action: #selector(openLink(_:)))
        }
        addItem(UIString.copyLink.text(language), action: #selector(copyMarkdownLink(_:)))
        return menu
    }

    @objc private func copyMarkdownLink(_ item: NSMenuItem) {
        guard let target = item.representedObject as? Link else { return }
        copyToPasteboard(target.url.absoluteString)
    }

    @objc private func previewLink(_ item: NSMenuItem) {
        guard let target = item.representedObject as? Link else { return }
        openFileLinkPreview?(FilePreviewTarget(url: target.url, lineRange: target.lineRange))
    }

    @objc private func openLink(_ item: NSMenuItem) {
        guard let target = item.representedObject as? Link else { return }
        openExternalURL(target.url)
    }

    @objc private func revealLink(_ item: NSMenuItem) {
        guard let target = item.representedObject as? Link else { return }
        guard FileManager.default.fileExists(atPath: target.url.path) else {
            showFilePopover(UIString.fileNotFound.text(UILanguage.stored()), at: target.rect, onHover: false)
            return
        }
        revealFileInFinder(target.url)
    }

    private func showHoverPreview(_ url: URL, at anchor: NSRect) {
        if url.isFileURL {
            if case .error = classifyFileForPreview(url) { return }
            showFilePopover(url.path, at: anchor, onHover: true)
        } else {
            showPopover(WebLinkPreview(url: url), at: anchor, onHover: true)
        }
    }

    private func showFilePopover(_ message: String, at anchor: NSRect, onHover: Bool) {
        showPopover(
            Text(message)
                .shioriFont(.caption)
                .lineLimit(2)
                .truncationMode(.middle)
                .frame(maxWidth: 320, alignment: .leading)
                .padding(8),
            at: anchor, onHover: onHover
        )
    }

    private func showPopover(_ content: some View, at anchor: NSRect, onHover: Bool) {
        guard window != nil, visibleRect.intersects(anchor) else { return }
        preview?.close()
        let popover = NSPopover()
        popover.behavior = onHover ? .applicationDefined : .transient
        popover.animates = false
        popover.contentViewController = NSHostingController(rootView: content)
        preview = popover
        popover.show(relativeTo: anchor, of: self, preferredEdge: .maxY)
        popover.positioningRect = anchor
    }
}

struct FileLinkPreviewPane: View {
    let target: FilePreviewTarget
    let onClose: () -> Void

    var body: some View {
        FileLinkPreviewRequest(target: target, onClose: onClose)
            .id(target.id)
    }
}

private struct FileLinkPreviewRequest: View {
    @Environment(\.editorPalette) private var palette
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    private enum Content {
        case image(NSImage)
        case text(LoadedPreviewText, isMarkdown: Bool)
        case error(String)
    }

    let target: FilePreviewTarget
    let onClose: () -> Void
    @State private var content: Content
    @State private var showSource: Bool
    @State private var copied = false
    @AppStorage("fontSize") private var fontSize: Double = 13
    @Environment(\.colorScheme) private var colorScheme

    init(target: FilePreviewTarget, onClose: @escaping () -> Void) {
        self.target = target
        self.onClose = onClose
        _content = State(initialValue: Self.loadContent(from: target.url))
        _showSource = State(initialValue: target.lineRange != nil)
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Text(target.displayTitle)
                    .shioriFont(.callout, weight: .semibold)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(target.url.path)
                Spacer(minLength: 0)
                if case .text(let loaded, let isMarkdown) = content {
                    if isMarkdown {
                        Picker("Markdown", selection: $showSource) {
                            Text(UIString.rendered.text(language)).tag(false)
                            Text(UIString.source.text(language)).tag(true)
                        }
                        .labelsHidden()
                        .pickerStyle(.segmented)
                        .controlSize(.small)
                        .fixedSize()
                    }
                    Button {
                        copyToPasteboard(loaded.text)
                        copied = true
                    } label: {
                        Label(copied ? UIString.copied.text(language) : UIString.copyText.text(language), systemImage: copied ? "checkmark" : "doc.on.doc")
                            .labelStyle(.iconOnly)
                    }
                    .help(copied ? UIString.copied.text(language) : UIString.copyText.text(language))
                    .task(id: copied) {
                        guard copied else { return }
                        try? await Task.sleep(for: .seconds(1.5))
                        if !Task.isCancelled { copied = false }
                    }
                }
                if case .image = content {
                    openInAppButton
                } else if case .text = content {
                    openInAppButton
                }
                Button {
                    NSWorkspace.shared.activateFileViewerSelecting([target.url])
                } label: {
                    Label(UIString.showFinder.text(language), systemImage: "folder").labelStyle(.iconOnly)
                }
                .help(UIString.showFinder.text(language))
                Button(action: onClose) {
                    Label(UIString.closePreview.text(language), systemImage: "xmark").labelStyle(.iconOnly)
                }
                .help(UIString.closePreview.text(language))
            }
            .buttonStyle(.borderless)
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .background(Color(nsColor: palette?[1] ?? .windowBackgroundColor))

            Divider()
            previewBody
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .onChange(of: languageRaw) {
            if case .error = content { content = Self.loadContent(from: target.url) }
        }
    }

    private var openInAppButton: some View {
        Button {
            NSWorkspace.shared.open(target.url)
        } label: {
            Label(UIString.openDefault.text(language), systemImage: "arrow.up.forward.app").labelStyle(.iconOnly)
        }
        .help(UIString.openDefault.text(language))
    }

    @ViewBuilder
    private var previewBody: some View {
        switch content {
        case .image(let image):
            Image(nsImage: image).resizable().scaledToFit().padding(12)
        case .error(let message):
            Text(message).padding()
        case .text(let loaded, let isMarkdown):
            VStack(spacing: 0) {
                if loaded.isTruncated {
                    HStack {
                        Text(UIString.firstMB.text(language))
                            .foregroundStyle(.secondary)
                        Spacer()
                        Button(UIString.openDefault.text(language)) { NSWorkspace.shared.open(target.url) }
                            .buttonStyle(.borderless)
                    }
                    .shioriFont(.caption)
                    .padding(8)
                    .background(Color(nsColor: palette?[0] ?? .controlBackgroundColor))
                }
                if isMarkdown && !showSource {
                    ScrollView {
                        MarkdownTextView(text: loaded.text, cwd: target.url.deletingLastPathComponent().path)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(12)
                    }
                } else {
                    CodePreviewScrollView(
                        loaded: loaded, lineRange: target.lineRange, requestID: target.id,
                        pointSize: shioriFontPointSize(.callout, fontSize: fontSize), isDark: colorScheme == .dark
                    )
                }
            }
        }
    }

    private static func loadContent(from url: URL) -> Content {
        let language = UILanguage.stored()
        let isMarkdown: Bool
        switch classifyFileForPreview(url) {
        case .error(let message):
            return .error(message)
        case .image(let isSVG):
            if let image = NSImage(contentsOf: url.resolvingSymlinksInPath()) {
                return .image(image)
            }
            guard isSVG else { return .error(UIString.imageUnreadable.text(language)) }
            isMarkdown = false
        case .text(let markdown):
            isMarkdown = markdown
        case .openExternally, .revealInFinder:
            return .error(UIString.previewUnsupported.text(language))
        }
        switch loadPreviewText(from: url) {
        case .success(let loaded): return .text(loaded, isMarkdown: isMarkdown)
        case .failure(.message(let message)): return .error(message)
        }
    }
}

func syntaxColor(_ kind: SyntaxTokenKind, isDark: Bool) -> NSColor {
    let rgb: UInt32
    switch kind {
    case .keyword:  rgb = isDark ? 0xE5A4F5 : 0x8B258C
    case .type:     rgb = isDark ? 0x85D9E5 : 0x146673
    case .string:   rgb = isDark ? 0xA8D88C : 0x3D702C
    case .number:   rgb = isDark ? 0xF8C687 : 0x8E480F
    case .comment:  rgb = isDark ? 0xA0A6AC : 0x59626D
    case .function: rgb = isDark ? 0xA4C4FF : 0x264E9B
    case .property: rgb = isDark ? 0xF1AFB9 : 0x913C54
    }
    return NSColor(srgbRed: CGFloat(rgb >> 16) / 255, green: CGFloat((rgb >> 8) & 255) / 255,
                   blue: CGFloat(rgb & 255) / 255, alpha: 1)
}

struct CodePreviewScrollView: NSViewRepresentable {
    @Environment(\.editorPalette) private var palette
    let loaded: LoadedPreviewText
    let lineRange: ClosedRange<Int>?
    let requestID: UUID
    let pointSize: CGFloat
    let isDark: Bool

    func makeNSView(context: Context) -> NSScrollView {
        let scroll = CodePreviewViewport()
        scroll.hasVerticalScroller = true
        scroll.hasHorizontalScroller = true
        scroll.autohidesScrollers = true
        scroll.drawsBackground = true
        scroll.backgroundColor = .textBackgroundColor

        let sizeLimit = NSSize(width: 100_000_000, height: 100_000_000)
        let view = CodePreviewTextView(frame: .zero)
        view.isEditable = false
        view.isSelectable = true
        view.isRichText = false
        view.importsGraphics = false
        view.drawsBackground = false
        view.isHorizontallyResizable = true
        view.isVerticallyResizable = true
        view.minSize = .zero
        view.maxSize = sizeLimit
        view.textContainer?.containerSize = sizeLimit
        view.textContainer?.widthTracksTextView = false
        view.textContainer?.heightTracksTextView = false
        scroll.documentView = view
        return scroll
    }

    func updateNSView(_ scroll: NSScrollView, context: Context) {
        guard let view = scroll.documentView as? CodePreviewTextView else { return }
        scroll.backgroundColor = palette?[0] ?? .textBackgroundColor
        view.update(loaded: loaded, lineRange: lineRange, requestID: requestID, pointSize: pointSize, isDark: isDark, palette: palette)
        scroll.needsLayout = true
    }
}

private final class CodePreviewViewport: NSScrollView {
    override func layout() {
        super.layout()
        guard let view = documentView as? CodePreviewTextView else { return }
        view.layoutDocument(in: self)
    }
}

final class CodePreviewTextView: NSTextView {
    private var lineStarts = [0]
    private var gutterWidth: CGFloat = 0
    private var numberAttributes: [NSAttributedString.Key: Any] = [:]
    private var loadedText: LoadedPreviewText?
    private var requestID: UUID?
    private var pointSize: CGFloat = 0
    private var isDark = false
    private var palette: EditorPalette?
    private var needsLineScroll = false
    private(set) var highlightedLineRange: ClosedRange<Int>?

    func update(loaded: LoadedPreviewText, lineRange: ClosedRange<Int>?, requestID: UUID, pointSize: CGFloat, isDark: Bool, palette: EditorPalette? = nil) {
        if loadedText != loaded || self.pointSize != pointSize || self.isDark != isDark || self.palette != palette {
            self.palette = palette
            let font = NSFont.monospacedSystemFont(ofSize: pointSize, weight: .regular)
            let source = loaded.text as NSString
            lineStarts = [0]
            var offset = 0
            while offset < source.length {
                var end = 0
                var contentsEnd = 0
                source.getLineStart(nil, end: &end, contentsEnd: &contentsEnd, for: NSRange(location: offset, length: 0))
                if contentsEnd < end { lineStarts.append(end) }
                offset = end
            }
            numberAttributes = [.font: font, .foregroundColor: palette?[4] ?? NSColor.secondaryLabelColor]
            gutterWidth = ceil((String(lineStarts.count) as NSString).size(withAttributes: numberAttributes).width) + 20
            textContainerInset = NSSize(width: gutterWidth, height: 10)

            let styled = NSMutableAttributedString(string: loaded.text, attributes: [.font: font, .foregroundColor: palette?[5] ?? NSColor.textColor])
            for token in tokenizeSyntax(loaded.text, language: loaded.language) {
                styled.addAttribute(.foregroundColor, value: palette?.syntax(token.kind) ?? syntaxColor(token.kind, isDark: isDark), range: token.range)
            }
            if loaded.language == .diff, loaded.text.utf8.count <= defaultSyntaxHighlightMaxBytes {
                var offset = 0
                for line in classifyDiffLines(loaded.text) {
                    let range = NSRange(location: offset, length: line.text.utf16.count)
                    guard NSMaxRange(range) <= source.length else { break }
                    offset = NSMaxRange(range)
                    if offset < source.length {
                        let isCRLF = source.character(at: offset) == 13
                            && offset + 1 < source.length
                            && source.character(at: offset + 1) == 10
                        offset += isCRLF ? 2 : 1
                    }
                    let color: NSColor
                    switch line.kind {
                    case .added: color = palette?[11] ?? syntaxColor(.string, isDark: isDark)
                    case .removed: color = palette?[8] ?? syntaxColor(.property, isDark: isDark)
                    case .hunkHeader: color = .controlAccentColor
                    case .fileHeader, .meta: color = .secondaryLabelColor
                    case .context: continue
                    }
                    styled.addAttribute(.foregroundColor, value: color, range: range)
                }
            }
            let selection = selectedRange()
            textStorage?.setAttributedString(styled)
            if loadedText == loaded, NSMaxRange(selection) <= styled.length {
                setSelectedRange(selection)
            } else {
                setSelectedRange(NSRange(location: 0, length: 0))
            }
            loadedText = loaded
            self.pointSize = pointSize
            self.isDark = isDark
        }
        highlightedLineRange = lineRange.map { $0.clamped(to: 1...lineStarts.count) }
        if self.requestID != requestID {
            self.requestID = requestID
            needsLineScroll = true
        }
        needsDisplay = true
    }

    func layoutDocument(in scroll: NSScrollView) {
        let clip = scroll.contentView
        guard clip.bounds.height > 0, let layout = layoutManager, let container = textContainer else { return }
        layout.ensureLayout(for: container)
        let used = layout.usedRect(for: container)
        let lastRow = rowRect(lineStarts.count - 1, layout: layout)
        let size = NSSize(width: max(clip.bounds.width, ceil(used.maxX + 2 * textContainerInset.width)),
                          height: max(clip.bounds.height, ceil(lastRow.maxY + textContainerInset.height)))
        if frame.size != size { setFrameSize(size) }

        guard needsLineScroll else { return }
        needsLineScroll = false
        let row = rowRect(max(0, (highlightedLineRange?.lowerBound ?? 1) - 3), layout: layout)
        let destination = NSRect(x: 0, y: max(0, row.minY - textContainerInset.height),
                                 width: clip.bounds.width, height: clip.bounds.height)
        clip.scroll(to: clip.constrainBoundsRect(destination).origin)
        scroll.reflectScrolledClipView(clip)
    }

    private func rowRect(_ index: Int, layout: NSLayoutManager) -> NSRect {
        let offset = lineStarts[index]
        let rect: NSRect
        if offset == textStorage?.length {
            let extra = layout.extraLineFragmentRect
            rect = extra.height > 0 ? extra : NSRect(x: 0, y: 0, width: 0, height: pointSize + 4)
        } else {
            let glyph = layout.glyphIndexForCharacter(at: offset)
            rect = layout.lineFragmentRect(forGlyphAt: glyph, effectiveRange: nil)
        }
        return rect.offsetBy(dx: 0, dy: textContainerOrigin.y)
    }

    override func drawBackground(in rect: NSRect) {
        super.drawBackground(in: rect)
        guard let layout = layoutManager, let container = textContainer else { return }
        layout.ensureLayout(for: container)

        (palette?[1] ?? NSColor.controlBackgroundColor).setFill()
        NSRect(x: 0, y: rect.minY, width: gutterWidth, height: rect.height).fill()
        NSColor.separatorColor.setFill()
        NSRect(x: gutterWidth - 1, y: rect.minY, width: 1, height: rect.height).fill()

        // Find the first intersecting row even when horizontally scrolled past the text.
        var first = 0
        var end = lineStarts.count
        while first < end {
            let mid = first + (end - first) / 2
            if rowRect(mid, layout: layout).maxY <= rect.minY {
                first = mid + 1
            } else {
                end = mid
            }
        }
        for index in first..<lineStarts.count {
            let row = rowRect(index, layout: layout)
            if row.minY >= rect.maxY { break }
            if highlightedLineRange?.contains(index + 1) == true {
                NSColor.controlAccentColor.withAlphaComponent(0.14).setFill()
                NSRect(x: rect.minX, y: row.minY, width: rect.width, height: row.height).fill()
                NSColor.controlAccentColor.setFill()
                NSRect(x: 0, y: row.minY, width: 3, height: row.height).fill()
            }
            if rect.minX < gutterWidth {
                let number = String(index + 1) as NSString
                let size = number.size(withAttributes: numberAttributes)
                number.draw(at: NSPoint(x: gutterWidth - size.width - 8, y: row.midY - size.height / 2),
                            withAttributes: numberAttributes)
            }
        }
    }
}

private struct WebLinkPreview: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    let url: URL
    @State private var metadata: LPLinkMetadata?
    @State private var failed = false

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            if let metadata {
                WebLinkCard(metadata: metadata).frame(width: 320, height: 140)
            } else {
                Text(failed ? UIString.previewFailed.text(language) : UIString.previewLoading.text(language))
            }
            Text(url.absoluteString)
                .font(.caption)
                .foregroundStyle(.secondary)
                .lineLimit(2)
        }
        .frame(width: 320, alignment: .leading)
        .padding(12)
        .task {
            let provider = LPMetadataProvider()
            provider.timeout = 10
            do {
                metadata = try await withTaskCancellationHandler {
                    try await provider.startFetchingMetadata(for: url)
                } onCancel: {
                    provider.cancel()
                }
            } catch {
                if !Task.isCancelled { failed = true }
            }
        }
    }
}

private struct WebLinkCard: NSViewRepresentable {
    let metadata: LPLinkMetadata

    func makeNSView(context: Context) -> LPLinkView {
        LPLinkView(metadata: metadata)
    }

    func updateNSView(_ view: LPLinkView, context: Context) {}
}
