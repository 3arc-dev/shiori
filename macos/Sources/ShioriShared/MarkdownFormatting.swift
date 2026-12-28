import SwiftUI

public struct MessageThreadLinks: Sendable {
    private let ids: [String: String]
    private let select: @MainActor @Sendable (String) -> Void

    public init(_ threads: [ThreadItem], select: @escaping @MainActor @Sendable (String) -> Void) {
        let owners = Dictionary(grouping: threads, by: { $0.ownerPrefix ?? "" })
        var references: [String: String] = [:]
        for (prefix, group) in owners {
            guard prefix.isEmpty || Set(group.map(\.ownerMachineId)).count == 1 else { continue }
            let grouped = Dictionary(grouping: group) { $0.displayShortId.lowercased() }
            for (short, matches) in grouped where matches.count == 1 {
                references[prefix + "#:" + short] = matches[0].id
            }
        }
        ids = references
        self.select = select
    }

    @MainActor public func open(_ url: URL) -> Bool {
        guard let ref = parseShioriThreadURL(url) else { return false }
        if let id = ids[ref.lowercased()] { select(id) }
        else if ids.values.contains(ref) { select(ref) }
        else { return false }
        return true
    }

    // Only match standalone references. Allow adjacent Japanese text, but exclude URL fragments.
    // Keep legacy references containing letters, but leave GitHub issue numbers alone.
    private static let pattern = try! NSRegularExpression(
        pattern: #"(?<![A-Za-z0-9_#/\\])(?:([A-Za-z0-9]{0,2})#:|#(?=[0-9]*[A-Za-z]))([A-Za-z0-9][A-Za-z0-9_-]+)(?![A-Za-z0-9_-])"#
    )

    // Prompts retain their literal Markdown, so only decorate source ranges belonging to prose.
    public func prompt(_ source: String) -> AttributedString {
        var result = AttributedString(source)
        guard !ids.isEmpty, source.contains("#"),
              let parsed = try? AttributedString(markdown: source, options: .init(appliesSourcePositionAttributes: true))
        else { return result }
        for run in parsed.runs {
            guard run.link == nil, run.inlinePresentationIntent?.contains(.code) != true,
                  run.presentationIntent?.components.contains(where: {
                      if case .codeBlock = $0.kind { return true }
                      return false
                  }) != true,
                  let position = run.markdownSourcePosition, let range = Range<String.Index>(position, in: source) else { continue }
            decorate(&result, source: source, range: NSRange(range, in: source))
        }
        return result
    }

    func markdown(_ text: AttributedString) -> AttributedString {
        guard !ids.isEmpty, text.characters.contains("#") else { return text }
        var result = text
        let source = String(text.characters)
        for run in text.runs where run.link == nil && run.inlinePresentationIntent?.contains(.code) != true {
            decorate(&result, source: source, range: NSRange(run.range, in: text))
        }
        return result
    }

    private func decorate(_ text: inout AttributedString, source: String, range: NSRange) {
        for match in Self.pattern.matches(in: source, options: .withTransparentBounds, range: range) {
            let prefix = Range(match.range(at: 1), in: source).map { source[$0].lowercased() } ?? ""
            guard let key = Range(match.range(at: 2), in: source),
                  let id = ids[prefix + "#:" + source[key].lowercased()],
                  let span = Range(match.range, in: text) else { continue }
            text[span].link = URL(string: "shiori://thread/\(id)")
        }
    }
}

extension EnvironmentValues {
    @Entry public var messageThreadLinks = MessageThreadLinks([]) { _ in }
}

public struct MarkdownParagraph: Equatable {
    public enum Style: Equatable {
        case body, heading(Int), list(marker: String, depth: Int), taskList(checked: Bool, depth: Int), quote, thematicBreak
    }

    public let text: AttributedString
    public let style: Style

    public init(text: AttributedString, style: Style) {
        self.text = text
        self.style = style
    }
}

public struct MarkdownTable: Equatable {
    public enum Alignment: Equatable {
        case left, center, right
    }

    public let alignments: [Alignment]
    public let header: [AttributedString]
    public let rows: [[AttributedString]]
}

public enum MarkdownSegment: Equatable {
    case paragraphs([MarkdownParagraph])
    case table(MarkdownTable)
}

private func stripTaskListPrefix(_ text: AttributedString) -> (checked: Bool, stripped: AttributedString)? {
    let raw = String(text.characters)
    let checked: Bool
    if raw.hasPrefix("[ ] ") {
        checked = false
    } else if raw.hasPrefix("[x] ") || raw.hasPrefix("[X] ") {
        checked = true
    } else {
        return nil
    }
    let prefixEnd = text.characters.index(text.startIndex, offsetBy: 4)
    return (checked, AttributedString(text[prefixEnd...]))
}

public func markdownSegments(_ content: String, threadLinks: MessageThreadLinks? = nil) -> [MarkdownSegment]? {
    guard let attributed = try? AttributedString(markdown: content), !attributed.characters.isEmpty else { return nil }
    var segments: [MarkdownSegment] = []
    var currentParagraphs: [MarkdownParagraph] = []
    var renderedListItems: Set<Int> = []

    struct ActiveTable {
        let identity: Int
        let alignments: [MarkdownTable.Alignment]
        var header: [AttributedString]
        var rows: [Int: [AttributedString]]
    }
    var activeTable: ActiveTable?

    func flushParagraphs() {
        if !currentParagraphs.isEmpty {
            segments.append(.paragraphs(currentParagraphs))
            currentParagraphs.removeAll()
        }
    }

    func flushTable() {
        guard let table = activeTable else { return }
        activeTable = nil
        let emptyRow = Array(repeating: AttributedString(), count: table.alignments.count)
        var orderedRows: [[AttributedString]] = []
        if let minIdx = table.rows.keys.min(), let maxIdx = table.rows.keys.max() {
            let startIdx = min(1, minIdx)
            orderedRows.reserveCapacity(maxIdx - startIdx + 1)
            for idx in startIdx...maxIdx {
                orderedRows.append(table.rows[idx] ?? emptyRow)
            }
        }
        segments.append(.table(MarkdownTable(
            alignments: table.alignments,
            header: table.header,
            rows: orderedRows
        )))
    }

    for (intent, range) in attributed.runs[\.presentationIntent] {
        guard let components = intent?.components, let component = components.first else { return nil }
        var slice = AttributedString(attributed[range])
        if let threadLinks { slice = threadLinks.markdown(slice) }

        if case .tableCell(let columnIndex) = component.kind {
            guard let tableComp = components.first(where: {
                if case .table = $0.kind { return true }
                return false
            }), case .table(let columns) = tableComp.kind, !columns.isEmpty else {
                return nil
            }
            flushParagraphs()
            if activeTable?.identity != tableComp.identity {
                flushTable()
                let alignments: [MarkdownTable.Alignment] = columns.map { col in
                    switch col.alignment {
                    case .left: .left
                    case .center: .center
                    case .right: .right
                    @unknown default: .left
                    }
                }
                activeTable = ActiveTable(
                    identity: tableComp.identity,
                    alignments: alignments,
                    header: Array(repeating: AttributedString(), count: alignments.count),
                    rows: [:]
                )
            }
            guard var table = activeTable, columnIndex >= 0, columnIndex < table.alignments.count else {
                return nil
            }
            if components.contains(where: { $0.kind == .tableHeaderRow }) {
                table.header[columnIndex].append(slice)
            } else if let rowComp = components.first(where: {
                if case .tableRow = $0.kind { return true }
                return false
            }), case .tableRow(let rowIndex) = rowComp.kind, rowIndex >= 0 {
                var row = table.rows[rowIndex] ?? Array(repeating: AttributedString(), count: table.alignments.count)
                row[columnIndex].append(slice)
                table.rows[rowIndex] = row
            } else {
                return nil
            }
            activeTable = table
            continue
        }

        flushTable()

        var style: MarkdownParagraph.Style
        switch component.kind {
        case .header(let level):
            style = .heading(level)
        case .thematicBreak:
            style = .thematicBreak
        case .paragraph:
            let lists = components.filter {
                switch $0.kind {
                case .orderedList, .unorderedList: true
                default: false
                }
            }
            if let list = lists.first, let item = components.first(where: {
                if case .listItem = $0.kind { return true }
                return false
            }), case .listItem(let ordinal) = item.kind {
                let firstParagraph = renderedListItems.insert(item.identity).inserted
                if firstParagraph, case .unorderedList = list.kind,
                   let task = stripTaskListPrefix(slice) {
                    slice = task.stripped
                    style = .taskList(checked: task.checked, depth: lists.count)
                } else {
                    let marker: String
                    if !firstParagraph {
                        marker = ""
                    } else if case .orderedList = list.kind {
                        marker = "\(ordinal)."
                    } else {
                        marker = "•"
                    }
                    style = .list(marker: marker, depth: lists.count)
                }
            } else if components.contains(where: { $0.kind == .blockQuote }) {
                style = .quote
            } else {
                style = .body
            }
        default:
            // Keep the original text for unsupported block types (e.g. indented code blocks).
            return nil
        }
        currentParagraphs.append(MarkdownParagraph(text: slice, style: style))
    }

    flushTable()
    flushParagraphs()
    return segments.isEmpty ? nil : segments
}

public func markdownParagraphs(_ content: String) -> [MarkdownParagraph]? {
    guard let segments = markdownSegments(content),
          segments.count == 1,
          case .paragraphs(let paragraphs) = segments[0] else {
        return nil
    }
    return paragraphs
}

public struct MarkdownBlock: Identifiable {
    public let id: Int
    public let isCode: Bool
    public let language: String
    public let content: String
}

public func parseMarkdownBlocks(_ raw: String) -> [MarkdownBlock] {
    var blocks: [MarkdownBlock] = []
    let lines = raw.components(separatedBy: "\n")
    var inCode = false
    var codeLang = ""
    var fenceIndent = 0
    var fenceLength = 0
    var buffer: [String] = []

    func flush(isCode: Bool) {
        let joined = buffer.joined(separator: "\n")
        if !joined.isEmpty {
            blocks.append(MarkdownBlock(id: blocks.count, isCode: isCode, language: codeLang, content: joined))
        }
        buffer.removeAll()
    }

    func stripIndent(_ line: String, count: Int) -> String {
        guard count > 0 else { return line }
        var removed = 0
        var idx = line.startIndex
        while removed < count && idx < line.endIndex && (line[idx] == " " || line[idx] == "\t") {
            idx = line.index(after: idx)
            removed += 1
        }
        return String(line[idx...])
    }

    for line in lines {
        let trimmed = line.drop(while: { $0 == " " || $0 == "\t" })
        let backticks = trimmed.prefix(while: { $0 == "`" }).count
        let afterFence = trimmed.dropFirst(backticks)
        if inCode {
            if backticks >= fenceLength && afterFence.allSatisfy({ $0 == " " || $0 == "\t" }) {
                flush(isCode: true)
                inCode = false
                codeLang = ""
                fenceIndent = 0
                fenceLength = 0
            } else {
                buffer.append(stripIndent(line, count: fenceIndent))
            }
        } else if backticks >= 3 && !afterFence.contains("`") {
            flush(isCode: false)
            inCode = true
            fenceIndent = line.prefix(while: { $0 == " " || $0 == "\t" }).count
            fenceLength = backticks
            codeLang = String(afterFence).trimmingCharacters(in: .whitespaces)
        } else {
            buffer.append(line)
        }
    }
    flush(isCode: inCode)
    return blocks
}

public enum MarkdownLinkDestination: Equatable, Sendable {
    case web(URL)
    case file(FileLinkTarget)
}

public struct FileLinkTarget: Equatable, Hashable, Identifiable, Sendable {
    public let url: URL
    public let lineRange: ClosedRange<Int>?
    public var id: Self { self }

    public init(url: URL, lineRange: ClosedRange<Int>? = nil) {
        self.url = url
        self.lineRange = lineRange
    }

    public var displayTitle: String {
        let name = url.lastPathComponent
        guard let lineRange else { return name }
        if lineRange.lowerBound == lineRange.upperBound {
            return "\(name):\(lineRange.lowerBound)"
        }
        return "\(name):\(lineRange.lowerBound)-\(lineRange.upperBound)"
    }
}

public func resolveMarkdownLink(_ url: URL, cwd: String) -> MarkdownLinkDestination? {
    var path: String
    let fragment: String?
    switch url.scheme?.lowercased() {
    case "http", "https":
        return url.host?.isEmpty == false ? .web(url) : nil
    case "file", nil:
        guard url.host == nil || url.host == "" || (url.isFileURL && url.host == "localhost"),
              let components = URLComponents(url: url, resolvingAgainstBaseURL: true) else { return nil }
        path = components.percentEncodedPath
        fragment = components.fragment
    default:
        let raw = url.absoluteString
        guard raw.range(of: #"\A[^/?#:]+:[0-9]+(?:-[0-9]+|:[0-9]+)?(?:#.*)?\z"#,
                        options: .regularExpression) != nil else { return nil }
        let parts = raw.split(separator: "#", maxSplits: 1, omittingEmptySubsequences: false)
        path = String(parts[0])
        fragment = parts.dropFirst().first.map(String.init)?.removingPercentEncoding
    }

    let suffix = lineMatch(in: path, pattern: #":([0-9]+)(?:-([0-9]+)|:[0-9]+)?\z"#)
    if let suffix { path.removeSubrange(suffix.match) }
    let anchor = fragment.flatMap {
        lineMatch(in: $0, pattern: #"\A[Ll]([0-9]+)(?:[Cc][0-9]+)?(?:-[Ll]?([0-9]+)(?:[Cc][0-9]+)?)?\z"#)?.lines
    }
    guard let decoded = path.removingPercentEncoding, !decoded.isEmpty else { return nil }
    #if os(macOS)
    let expanded = (decoded as NSString).expandingTildeInPath
    #else
    guard !decoded.hasPrefix("~/") else { return nil }
    let expanded = decoded
    #endif
    let file: URL
    if expanded.hasPrefix("/") {
        file = URL(fileURLWithPath: expanded)
    } else {
        guard cwd.hasPrefix("/") else { return nil }
        file = URL(fileURLWithPath: cwd, isDirectory: true).appendingPathComponent(expanded)
    }
    return .file(FileLinkTarget(url: file.standardizedFileURL, lineRange: anchor ?? suffix?.lines))
}

private func lineMatch(in value: String, pattern: String) -> (match: Range<String.Index>, lines: ClosedRange<Int>?)? {
    let regex = try! NSRegularExpression(pattern: pattern)
    guard let match = regex.firstMatch(in: value, range: NSRange(value.startIndex..., in: value)),
          let whole = Range(match.range, in: value) else { return nil }
    func number(_ group: Int) -> Int? {
        Range(match.range(at: group), in: value).flatMap { Int(value[$0]) }
    }
    guard let start = number(1), start > 0 else { return (whole, nil) }
    return (whole, start...max(start, number(2) ?? start))
}
