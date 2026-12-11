import Foundation

// MARK: - Diff Line Classification

public enum DiffLineKind: Equatable, Sendable {
    case fileHeader
    case hunkHeader
    case added
    case removed
    case context
    case meta
}

public struct DiffLine: Equatable, Sendable, Identifiable {
    public let id: Int
    public let kind: DiffLineKind
    public let text: String

    public init(id: Int, kind: DiffLineKind, text: String) {
        self.id = id
        self.kind = kind
        self.text = text
    }
}

/// Classifies each line of a diff or patch.
/// Inside a hunk (within the range specified by @@ -a,b +c,d @@), lines
/// beginning with +++ or --- are additions or deletions.
public func classifyDiffLines(_ text: String) -> [DiffLine] {
    let rawLines = diffTextLines(text)
    var result: [DiffLine] = []
    result.reserveCapacity(rawLines.count)

    var inHunk = false
    var remainingOld = 0
    var remainingNew = 0

    for (index, line) in rawLines.enumerated() {
        if let counts = parseUnifiedHunkCounts(line) {
            remainingOld = counts.oldCount
            remainingNew = counts.newCount
            inHunk = remainingOld > 0 || remainingNew > 0
            result.append(DiffLine(id: index, kind: .hunkHeader, text: line))
            continue
        }

        if inHunk {
            if line.hasPrefix("\\") {
                result.append(DiffLine(id: index, kind: .meta, text: line))
                continue
            }
            if line.hasPrefix("+") {
                result.append(DiffLine(id: index, kind: .added, text: line))
                remainingNew -= 1
                if remainingOld <= 0 && remainingNew <= 0 { inHunk = false }
                continue
            }
            if line.hasPrefix("-") {
                result.append(DiffLine(id: index, kind: .removed, text: line))
                remainingOld -= 1
                if remainingOld <= 0 && remainingNew <= 0 { inHunk = false }
                continue
            }
            if line.hasPrefix(" ") || line.isEmpty {
                result.append(DiffLine(id: index, kind: .context, text: line))
                remainingOld -= 1
                remainingNew -= 1
                if remainingOld <= 0 && remainingNew <= 0 { inHunk = false }
                continue
            }
            // An unexpected header ended the hunk.
            inHunk = false
        }

        if isDiffFileHeaderLine(line) {
            result.append(DiffLine(id: index, kind: .fileHeader, text: line))
        } else if line.hasPrefix("+") {
            result.append(DiffLine(id: index, kind: .added, text: line))
        } else if line.hasPrefix("-") {
            result.append(DiffLine(id: index, kind: .removed, text: line))
        } else if line.hasPrefix("\\") {
            result.append(DiffLine(id: index, kind: .meta, text: line))
        } else {
            result.append(DiffLine(id: index, kind: .context, text: line))
        }
    }

    return result
}

public func countDiffChanges(_ lines: [DiffLine]) -> (added: Int, removed: Int) {
    var added = 0
    var removed = 0
    for line in lines {
        switch line.kind {
        case .added: added += 1
        case .removed: removed += 1
        default: break
        }
    }
    return (added, removed)
}

/// Checks whether the text is in unified diff format.
/// Codex file_change events may include the full contents of an added or deleted file.
public func isUnifiedDiffText(_ text: String) -> Bool {
    let lines = diffTextLines(text)
    var hasMinusHeader = false
    for line in lines {
        if parseUnifiedHunkCounts(line) != nil {
            return true
        }
        if line.hasPrefix("--- ") || line.hasPrefix("---\t") {
            hasMinusHeader = true
        } else if hasMinusHeader && (line.hasPrefix("+++ ") || line.hasPrefix("+++\t")) {
            return true
        }
    }
    return false
}

public func isDiffLanguage(_ language: String) -> Bool {
    let normalized = language.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    return normalized == "diff" || normalized == "patch"
}

private func isDiffFileHeaderLine(_ line: String) -> Bool {
    if line.hasPrefix("diff --git ")
        || line.hasPrefix("index ")
        || line.hasPrefix("new file mode ")
        || line.hasPrefix("deleted file mode ")
        || line.hasPrefix("old mode ")
        || line.hasPrefix("new mode ")
        || line.hasPrefix("rename from ")
        || line.hasPrefix("rename to ")
        || line.hasPrefix("Binary files ")
        || line.hasPrefix("*** ")
        || line.hasPrefix("--- ")
        || line.hasPrefix("---\t")
        || line.hasPrefix("+++ ")
        || line.hasPrefix("+++\t")
    {
        return true
    }
    return false
}

private func diffTextLines(_ text: String) -> [String] {
    text.replacingOccurrences(of: "\r\n", with: "\n").components(separatedBy: "\n")
}

private let unifiedHunkRegex = try! NSRegularExpression(pattern: #"^@@ -\d+(?:,(\d+))? \+\d+(?:,(\d+))? @@"#)

private func parseUnifiedHunkCounts(_ line: String) -> (oldCount: Int, newCount: Int)? {
    guard line.hasPrefix("@@ ") else { return nil }
    guard let match = unifiedHunkRegex.firstMatch(in: line, range: NSRange(line.startIndex..., in: line))
    else {
        return nil
    }
    let oldCount: Int
    if let r = Range(match.range(at: 1), in: line), let n = Int(line[r]) {
        oldCount = n
    } else {
        oldCount = 1
    }
    let newCount: Int
    if let r = Range(match.range(at: 2), in: line), let n = Int(line[r]) {
        newCount = n
    } else {
        newCount = 1
    }
    return (oldCount, newCount)
}

// MARK: - Tool Presentation & Turn Summary

public enum ToolCategory: Equatable, Sendable {
    case command
    case edit
    case read
    case search
    case mcp
    case other
}

public enum ToolVisualStatus: Equatable, Sendable {
    case running
    case pending
    case completed
    case failed
}

public struct ToolFileChangeDetail: Equatable, Sendable, Identifiable {
    public var id: String { "\(rawPath)::\(kindLabel ?? "")" }
    public var rawPath: String
    public var displayName: String
    public var kindLabel: String?
    public var diffLines: [DiffLine]?
    public var addedLines: Int
    public var removedLines: Int
    public var rawContentPreview: String?

    public init(
        rawPath: String,
        displayName: String,
        kindLabel: String? = nil,
        diffLines: [DiffLine]? = nil,
        addedLines: Int = 0,
        removedLines: Int = 0,
        rawContentPreview: String? = nil
    ) {
        self.rawPath = rawPath
        self.displayName = displayName
        self.kindLabel = kindLabel
        self.diffLines = diffLines
        self.addedLines = addedLines
        self.removedLines = removedLines
        self.rawContentPreview = rawContentPreview
    }
}

public struct ToolEditRequestDetail: Equatable, Sendable {
    public var rawPath: String
    public var displayName: String
    public var actionLabel: String
    public var targetText: String?
    public var replacementText: String?
    public var contentText: String?
    fileprivate var usesDisplayNameOnly = false

    public init(
        rawPath: String,
        displayName: String,
        actionLabel: String,
        targetText: String? = nil,
        replacementText: String? = nil,
        contentText: String? = nil
    ) {
        self.rawPath = rawPath
        self.displayName = displayName
        self.actionLabel = actionLabel
        self.targetText = targetText
        self.replacementText = replacementText
        self.contentText = contentText
    }
}

public struct ToolPresentation: Equatable, Sendable {
    public var category: ToolCategory
    public var iconName: String
    public var title: String
    public var subtitle: String?
    public var status: ToolVisualStatus
    public var commandText: String?
    public var fileChanges: [ToolFileChangeDetail]
    public var editRequest: ToolEditRequestDetail?
    public var outputText: String?

    public init(
        category: ToolCategory,
        iconName: String,
        title: String,
        subtitle: String? = nil,
        status: ToolVisualStatus,
        commandText: String? = nil,
        fileChanges: [ToolFileChangeDetail] = [],
        editRequest: ToolEditRequestDetail? = nil,
        outputText: String? = nil
    ) {
        self.category = category
        self.iconName = iconName
        self.title = title
        self.subtitle = subtitle
        self.status = status
        self.commandText = commandText
        self.fileChanges = fileChanges
        self.editRequest = editRequest
        self.outputText = outputText
    }
}

public struct TurnFileSummaryItem: Equatable, Sendable, Identifiable {
    public enum Role: Equatable, Sendable {
        case changed     // Completed Codex file_change
        case editTarget  // File targeted by a completed ACP or similar tool call

        public var label: String {
            switch self {
            case .changed: UIString.sharedChanged.text(UILanguage.stored())
            case .editTarget: UIString.sharedEditTarget.text(UILanguage.stored())
            }
        }
    }

    public var id: String { dedupKey }
    public var dedupKey: String
    public var displayName: String
    public var role: Role

    public init(dedupKey: String, displayName: String, role: Role) {
        self.dedupKey = dedupKey
        self.displayName = displayName
        self.role = role
    }
}

public struct TurnFileSummary: Equatable, Sendable {
    public var files: [TurnFileSummaryItem]
    public var failedToolTitles: [String]

    public var isEmpty: Bool {
        files.isEmpty && failedToolTitles.isEmpty
    }

    public init(files: [TurnFileSummaryItem] = [], failedToolTitles: [String] = []) {
        self.files = files
        self.failedToolTitles = failedToolTitles
    }
}

public func toolVisualStatus(from rawStatus: String?) -> ToolVisualStatus {
    switch (rawStatus ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
    case "running", "in_progress", "inprogress":
        return .running
    case "pending", "queued":
        return .pending
    case "failed", "error", "declined", "interrupted", "cancelled", "canceled":
        return .failed
    default:
        return .completed
    }
}

/// Builds the tool row from the event's name, status, input, and output.
public func summarizeToolEvent(_ event: AgentEventItem, cwd: String, includeOutput: Bool = true) -> ToolPresentation {
    var presentation = toolPresentation(event, cwd: cwd, includeDiffs: true)
    if includeOutput, let output = event.output, output != .null {
        let formatted = output.formattedString
        if !formatted.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            presentation.outputText = formatted
        }
    }
    return presentation
}

private func toolPresentation(_ event: AgentEventItem, cwd: String, includeDiffs: Bool) -> ToolPresentation {
    let rawName = event.name?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    let lowerName = rawName.lowercased()
    let status = toolVisualStatus(from: event.status)
    let isSearch = isSearchToolName(lowerName)
    let isRead = isReadToolName(lowerName)
    let isCommand = isCommandToolName(lowerName)

    if lowerName.hasPrefix("mcp") {
        return ToolPresentation(category: .mcp, iconName: "puzzlepiece.extension", title: rawName, status: status)
    }

    let codexChanges = (isSearch || isRead || isCommand) ? [] : extractCodexFileChanges(
        from: event.input, cwd: cwd, isFileChangeTool: lowerName == "file_change", includeDiffs: includeDiffs
    )

    if !codexChanges.isEmpty {
        let first = codexChanges[0].displayName
        let title = codexChanges.count == 1 ? first : String(format: UIString.sharedFilesMore.text(UILanguage.stored()), first, Int64(codexChanges.count - 1))
        let hasUnifiedDiff = codexChanges.contains { $0.diffLines != nil }
        let totalAdded = codexChanges.reduce(0) { $0 + $1.addedLines }
        let totalRemoved = codexChanges.reduce(0) { $0 + $1.removedLines }
        let subtitle: String?
        if hasUnifiedDiff {
            subtitle = "+\(totalAdded) -\(totalRemoved)"
        } else if codexChanges.count == 1, let kind = codexChanges[0].kindLabel {
            subtitle = kind
        } else {
            subtitle = String(format: UIString.sharedFiles.text(UILanguage.stored()), Int64(codexChanges.count))
        }
        return ToolPresentation(
            category: .edit,
            iconName: "pencil.line",
            title: title,
            subtitle: subtitle,
            status: status,
            fileChanges: codexChanges
        )
    }

    if !isSearch && !isRead && !isCommand,
       let editRequest = extractEditRequestDetail(name: rawName, input: event.input, cwd: cwd) {
        return ToolPresentation(
            category: .edit,
            iconName: "pencil.line",
            title: editRequest.displayName,
            subtitle: editRequest.actionLabel,
            status: status,
            editRequest: editRequest
        )
    }

    let command = extractToolEventCommand(name: lowerName, input: event.input)
    if isCommand || command != nil {
        let title = command.map { runningCommandPreview($0, maxLength: 90) } ?? (rawName.isEmpty ? UIString.command.text(UILanguage.stored()) : rawName)
        return ToolPresentation(
            category: .command,
            iconName: "terminal",
            title: title,
            subtitle: nil,
            status: status,
            commandText: command
        )
    }

    let query = isRead ? nil : extractSearchSummary(from: event.input, allowString: isSearch)
    if isSearch || query != nil {
        let title = query.map { runningCommandPreview($0, maxLength: 90) } ?? (rawName.isEmpty ? UIString.sharedSearch.text(UILanguage.stored()) : rawName)
        return ToolPresentation(
            category: .search,
            iconName: "magnifyingglass",
            title: title,
            subtitle: nil,
            status: status
        )
    }

    let target = extractPathDisplayName(name: rawName, input: event.input, cwd: cwd, allowString: isRead)
    if isRead || target != nil {
        let title = target ?? (rawName.isEmpty ? UIString.sharedRead.text(UILanguage.stored()) : rawName)
        return ToolPresentation(
            category: .read,
            iconName: "doc.text",
            title: title,
            subtitle: nil,
            status: status
        )
    }

    let fallbackTitle = rawName.isEmpty ? UIString.sharedTool.text(UILanguage.stored()) : rawName
    return ToolPresentation(
        category: .other,
        iconName: "wrench",
        title: fallbackTitle,
        subtitle: nil,
        status: status
    )
}

/// Lists unique changed or targeted files and failed tools from the turn's completed tool calls.
public func summarizeTurnActivity(_ events: [AgentEventItem], cwd: String) -> TurnFileSummary {
    var fileIndex: [String: Int] = [:]
    var files: [TurnFileSummaryItem] = []
    var failedTitles: [String] = []

    for event in events where event.type == "tool" {
        let status = toolVisualStatus(from: event.status)
        guard status == .completed || status == .failed else { continue }
        let presentation = toolPresentation(event, cwd: cwd, includeDiffs: false)
        if presentation.status == .failed {
            failedTitles.append(presentation.title)
            continue
        }

        if !presentation.fileChanges.isEmpty {
            for change in presentation.fileChanges {
                let key = "path:" + normalizedDedupKey(change.rawPath, cwd: cwd)
                if let existingIdx = fileIndex[key] {
                    // Prefer confirmed changes over edit targets.
                    if files[existingIdx].role == .editTarget {
                        files[existingIdx].role = .changed
                    }
                } else {
                    fileIndex[key] = files.count
                    files.append(TurnFileSummaryItem(dedupKey: key, displayName: change.displayName, role: .changed))
                }
            }
        } else if let editReq = presentation.editRequest {
            let key = editReq.usesDisplayNameOnly
                ? "display:" + editReq.displayName
                : "path:" + normalizedDedupKey(editReq.rawPath, cwd: cwd)
            if fileIndex[key] == nil {
                fileIndex[key] = files.count
                files.append(TurnFileSummaryItem(dedupKey: key, displayName: editReq.displayName, role: .editTarget))
            }
        }
    }

    return TurnFileSummary(files: files, failedToolTitles: failedTitles)
}

// MARK: - Private Extraction Helpers

private func isCommandToolName(_ lower: String) -> Bool {
    ["command_execution", "run_command", "bash", "shell", "exec", "terminal"].contains(lower)
}

private func isSearchToolName(_ lower: String) -> Bool {
    ["web_search", "search_web", "grep", "grep_search", "glob", "find_by_name", "ripgrep"].contains(lower)
}

private func isReadToolName(_ lower: String) -> Bool {
    ["read_file", "view_file", "view_file_outline", "view_code_item", "image_view", "view_image", "list_dir"].contains(lower)
}

func extractToolEventCommand(name: String?, input: JSONValue?) -> String? {
    let lowerName = (name ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    if lowerName.hasPrefix("mcp") || isSearchToolName(lowerName) || isReadToolName(lowerName) { return nil }
    if case .string? = input, !lowerName.isEmpty, !isCommandToolName(lowerName) { return nil }
    if let existing = extractToolCommand(from: input) {
        return existing
    }
    guard case .object(let obj)? = input else { return nil }
    return trimmedToolString(obj["CommandLine"])
}

func extractToolEventDetail(_ event: AgentEventItem, cwd: String) -> String? {
    let name = event.name ?? ""
    let lowerName = name.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    return extractToolDetail(from: event.input)
        ?? extractPathDisplayName(name: name, input: event.input, cwd: cwd, allowString: isReadToolName(lowerName))
        ?? extractSearchSummary(from: event.input, allowString: isSearchToolName(lowerName))
}

private func extractSearchSummary(from input: JSONValue?, allowString: Bool) -> String? {
    if allowString, case .string = input {
        return trimmedToolString(input)
    }
    guard case .object(let obj)? = input else { return nil }
    for key in ["query", "Query", "pattern", "Pattern"] {
        if case .string(let text)? = obj[key] {
            let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty { return trimmed }
        }
    }
    return nil
}

private func extractCodexFileChanges(
    from input: JSONValue?, cwd: String, isFileChangeTool: Bool, includeDiffs: Bool
) -> [ToolFileChangeDetail] {
    guard let input else { return [] }
    let items: [JSONValue]
    switch input {
    case .array(let arr) where isFileChangeTool:
        items = arr
    case .object(let obj):
        if case .array(let arr)? = obj["changes"] {
            items = arr
        } else {
            return []
        }
    default:
        return []
    }

    var results: [ToolFileChangeDetail] = []
    for item in items {
        guard case .object(let obj) = item,
              case .string(let rawPath)? = obj["path"]
        else { continue }
        let trimmedPath = rawPath.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedPath.isEmpty else { continue }

        let kindRaw = extractChangeKind(from: obj["kind"])
        let kindLabel = localizedChangeKind(kindRaw)
        let display = displayPathName(trimmedPath, cwd: cwd)

        var diffLines: [DiffLine]? = nil
        var added = 0
        var removed = 0
        var rawContentPreview: String? = nil

        if includeDiffs, case .string(let diffText)? = obj["diff"], !diffText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            let isAddOrDelete = kindRaw == "add" || kindRaw == "create" || kindRaw == "delete" || kindRaw == "remove"
            if isUnifiedDiffText(diffText) {
                let classified = classifyDiffLines(diffText)
                let counts = countDiffChanges(classified)
                diffLines = classified
                added = counts.added
                removed = counts.removed
            } else if !isAddOrDelete && hasSimpleDiffLines(diffText) {
                let classified = classifyDiffLines(diffText)
                let counts = countDiffChanges(classified)
                diffLines = classified
                added = counts.added
                removed = counts.removed
            } else {
                rawContentPreview = diffText
            }
        }

        results.append(ToolFileChangeDetail(
            rawPath: trimmedPath,
            displayName: display,
            kindLabel: kindLabel,
            diffLines: diffLines,
            addedLines: added,
            removedLines: removed,
            rawContentPreview: rawContentPreview
        ))
    }
    return results
}

private func hasSimpleDiffLines(_ text: String) -> Bool {
    let lines = diffTextLines(text)
    return lines.contains { $0.hasPrefix("+") || $0.hasPrefix("-") }
}

private func extractChangeKind(from value: JSONValue?) -> String? {
    switch value {
    case .string(let s):
        return s.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    case .object(let obj):
        if case .string(let t)? = obj["type"] {
            return t.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        }
        return nil
    default:
        return nil
    }
}

private func localizedChangeKind(_ raw: String?) -> String? {
    switch raw {
    case "add", "create": return UIString.sharedAdded.text(UILanguage.stored())
    case "delete", "remove": return UIString.sharedDeleted.text(UILanguage.stored())
    case "update", "modify", "edit": return UIString.sharedChanged.text(UILanguage.stored())
    case "move", "rename": return UIString.sharedMoved.text(UILanguage.stored())
    default: return nil
    }
}

private func extractEditRequestDetail(name: String, input: JSONValue?, cwd: String) -> ToolEditRequestDetail? {
    guard case .object(let obj)? = input else { return nil }
    let targetText = nonEmptyString(obj["Target"]) ?? nonEmptyString(obj["old_string"])
    let replacementText = nonEmptyString(obj["Replacement"]) ?? nonEmptyString(obj["new_string"])
    let contentText = nonEmptyString(obj["Content"]) ?? nonEmptyString(obj["content"])
    let hasEditEvidence = targetText != nil || replacementText != nil || contentText != nil
    guard hasEditEvidence else { return nil }

    let structuredPath = trimmedToolString(obj["Path"])
        ?? trimmedToolString(obj["path"])
        ?? trimmedToolString(obj["file_path"])
    let displayName = trimmedToolString(obj["displayName"])
    let rawPath = structuredPath ?? displayName
        ?? fileTitleFallbackPath(name)
    guard let rawPath else { return nil }

    let isAppend: Bool = {
        if case .bool(let flag)? = obj["Append"] { return flag }
        return false
    }()
    let isCreate = targetText == nil && replacementText == nil && contentText != nil && !isAppend
    let actionLabel = isCreate ? UIString.sharedCreateSummary.text(UILanguage.stored()) : UIString.sharedEditSummary.text(UILanguage.stored())

    var detail = ToolEditRequestDetail(
        rawPath: rawPath,
        displayName: displayPathName(rawPath, cwd: cwd),
        actionLabel: actionLabel,
        targetText: targetText,
        replacementText: replacementText,
        contentText: contentText
    )
    detail.usesDisplayNameOnly = structuredPath == nil && displayName != nil
    return detail
}

private func extractPathDisplayName(name: String, input: JSONValue?, cwd: String, allowString: Bool) -> String? {
    if allowString, case .string = input, let path = trimmedToolString(input) {
        return displayPathName(path, cwd: cwd)
    }
    if case .object(let obj)? = input {
        for key in ["Path", "path", "file_path", "image_path", "displayName"] {
            if let value = trimmedToolString(obj[key]) {
                return displayPathName(value, cwd: cwd)
            }
        }
    }
    if let fromTitle = fileTitleFallbackPath(name) {
        return displayPathName(fromTitle, cwd: cwd)
    }
    return nil
}

private func fileTitleFallbackPath(_ name: String) -> String? {
    guard name.hasPrefix("File ") else { return nil }
    let trimmed = String(name.dropFirst("File ".count)).trimmingCharacters(in: .whitespacesAndNewlines)
    return trimmed.isEmpty ? nil : trimmed
}

private func nonEmptyString(_ value: JSONValue?) -> String? {
    guard case .string(let s)? = value else { return nil }
    return s.isEmpty ? nil : s
}

private func trimmedToolString(_ value: JSONValue?) -> String? {
    guard case .string(let text)? = value else { return nil }
    let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
    return trimmed.isEmpty ? nil : trimmed
}

/// Normalizes the path for deduplication before converting it to a display name.
private func normalizedDedupKey(_ rawPath: String, cwd: String) -> String {
    let trimmed = rawPath.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !trimmed.isEmpty else { return "" }
    let normalizedCwd = normalizeDirectoryPath(cwd)
    if trimmed.hasPrefix("/") {
        return URL(fileURLWithPath: trimmed).standardizedFileURL.path
    }
    if !normalizedCwd.isEmpty {
        return URL(fileURLWithPath: normalizedCwd, isDirectory: true)
            .appendingPathComponent(trimmed)
            .standardizedFileURL.path
    }
    return trimmed
}

/// Uses paths relative to the working directory and shows only the filename for paths outside it.
public func displayPathName(_ rawPath: String, cwd: String) -> String {
    let trimmed = rawPath.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !trimmed.isEmpty else { return "" }
    let normalizedCwd = normalizeDirectoryPath(cwd)

    if trimmed.hasPrefix("~") {
        return (trimmed as NSString).lastPathComponent
    }
    if !normalizedCwd.isEmpty {
        let prefix = normalizedCwd.hasSuffix("/") ? normalizedCwd : normalizedCwd + "/"
        if trimmed.hasPrefix("/") {
            let standardized = URL(fileURLWithPath: trimmed).standardizedFileURL.path
            if standardized.hasPrefix(prefix) {
                return String(standardized.dropFirst(prefix.count))
            }
            let base = (standardized as NSString).lastPathComponent
            return base.isEmpty ? standardized : base
        } else {
            let joined = URL(fileURLWithPath: normalizedCwd, isDirectory: true)
                .appendingPathComponent(trimmed)
                .standardizedFileURL.path
            if joined.hasPrefix(prefix) {
                return String(joined.dropFirst(prefix.count))
            }
            let base = (joined as NSString).lastPathComponent
            return base.isEmpty ? trimmed : base
        }
    }

    if trimmed.hasPrefix("/") || trimmed.hasPrefix("../") || trimmed == ".." {
        let base = (trimmed as NSString).lastPathComponent
        return base.isEmpty ? trimmed : base
    }
    return trimmed
}

// MARK: - Thought Summary

private let thoughtATXHeadingRegex = try! NSRegularExpression(pattern: #"^#{1,6}\s+(.+?)(?:\s+#*)?$"#)
private let thoughtBoldHeadingRegex = try! NSRegularExpression(pattern: #"^(?:\*\*|__)([^*\n]+?)(?:\*\*|__)\s*[:\#u{FF1A}]?$"#)
private let thoughtListPrefixRegex = try! NSRegularExpression(pattern: #"^(?:[-*+]\s+|\d+\.\s+|>\s+)"#)

/// Extracts the latest one-line summary from the thought text.
/// Prefers the last standalone bold line (**...** or __...__) or Markdown heading (# ...).
/// Otherwise, uses the last nonblank line of content.
public func extractLatestThoughtSummary(_ thought: String, maxLength: Int = 120) -> String? {
    let lines = thought
        .replacingOccurrences(of: "\r\n", with: "\n")
        .components(separatedBy: "\n")

    // Skip lines in code fences so shell comments don't become headings.
    var inFence = false
    var fencedLines: [Bool] = []
    fencedLines.reserveCapacity(lines.count)
    for rawLine in lines {
        let trimmedLine = rawLine.trimmingCharacters(in: .whitespaces)
        if trimmedLine.hasPrefix("```") || trimmedLine.hasPrefix("~~~") {
            fencedLines.append(false)
            inFence.toggle()
        } else {
            fencedLines.append(inFence)
        }
    }

    for (index, rawLine) in lines.enumerated().reversed() {
        guard !fencedLines[index] else { continue }
        let trimmed = rawLine.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { continue }
        if let heading = extractThoughtHeadingLine(trimmed) {
            return runningCommandPreview(heading, maxLength: maxLength)
        }
    }

    for rawLine in lines.reversed() {
        let trimmed = rawLine.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { continue }
        if isIgnorableThoughtSeparatorLine(trimmed) { continue }
        let cleaned = cleanThoughtFallbackLine(trimmed)
        if !cleaned.isEmpty {
            return runningCommandPreview(cleaned, maxLength: maxLength)
        }
    }

    return nil
}

/// Returns the latest thought summary for the running banner while no tool is running.
public func runningThoughtSummary(for thread: ThreadItem, maxLength: Int = 120) -> String? {
    guard thread.status == .running, let turn = thread.turns.last else { return nil }
    guard runningActivity(for: thread) == nil else { return nil }
    guard let thought = organizeTurnEvents(turn.events).thought else { return nil }
    return extractLatestThoughtSummary(thought, maxLength: maxLength)
}

private func extractThoughtHeadingLine(_ trimmed: String) -> String? {
    let range = NSRange(trimmed.startIndex..., in: trimmed)
    if let match = thoughtATXHeadingRegex.firstMatch(in: trimmed, range: range),
       let r = Range(match.range(at: 1), in: trimmed) {
        let inner = stripThoughtEmphasis(String(trimmed[r]))
        return inner.isEmpty ? nil : inner
    }
    if let match = thoughtBoldHeadingRegex.firstMatch(in: trimmed, range: range),
       let r = Range(match.range(at: 1), in: trimmed) {
        let inner = String(trimmed[r]).trimmingCharacters(in: .whitespacesAndNewlines)
        return inner.isEmpty ? nil : inner
    }
    return nil
}

private func stripThoughtEmphasis(_ text: String) -> String {
    var result = text.trimmingCharacters(in: .whitespacesAndNewlines)
    if (result.hasPrefix("**") && result.hasSuffix("**")) || (result.hasPrefix("__") && result.hasSuffix("__")),
       result.count > 4 {
        result = String(result.dropFirst(2).dropLast(2)).trimmingCharacters(in: .whitespacesAndNewlines)
    }
    return result
}

private func isIgnorableThoughtSeparatorLine(_ trimmed: String) -> Bool {
    if trimmed.hasPrefix("```") || trimmed.hasPrefix("~~~") {
        return true
    }
    let stripped = trimmed.replacingOccurrences(of: " ", with: "")
    return stripped.count >= 3 && stripped.allSatisfy { $0 == "-" || $0 == "*" || $0 == "_" }
}

private func cleanThoughtFallbackLine(_ trimmed: String) -> String {
    let range = NSRange(trimmed.startIndex..., in: trimmed)
    let withoutList = thoughtListPrefixRegex.stringByReplacingMatches(in: trimmed, range: range, withTemplate: "")
    return withoutList
        .replacingOccurrences(of: "**", with: "")
        .replacingOccurrences(of: "__", with: "")
        .trimmingCharacters(in: .whitespacesAndNewlines)
}

// MARK: - Markdown Table Column Layout

/// Calculates column widths from the preferred widths, including padding, and the available space.
/// - Use the preferred widths when every column fits.
/// - When space is tight, keep narrow columns at their preferred width and give wider columns the rest.
/// - Allow horizontal scrolling when even the sum of minimum widths exceeds the available width.
public func computeMarkdownTableColumnWidths(
    idealWidths: [CGFloat],
    availableWidth: CGFloat?,
    minColumnWidth: CGFloat = 88,
    minNarrowWidth: CGFloat = 32
) -> [CGFloat] {
    guard !idealWidths.isEmpty else { return [] }
    let desired = idealWidths.map { max(ceil($0), minNarrowWidth) }
    guard let availableWidth, availableWidth.isFinite, availableWidth > 0 else {
        return desired
    }

    let totalDesired = desired.reduce(0, +)
    if totalDesired <= availableWidth {
        return desired
    }

    let mins = desired.map { min($0, max(minColumnWidth, minNarrowWidth)) }
    let totalMin = mins.reduce(0, +)
    if totalMin >= availableWidth {
        return mins
    }

    var widths = mins
    var remaining = availableWidth - totalMin
    var activeIndices = Array(desired.indices.filter { widths[$0] < desired[$0] })

    // Keep columns that fit in an equal share at their preferred widths to avoid wrapping them.
    while !activeIndices.isEmpty && remaining > 0.5 {
        let activePool = remaining + activeIndices.reduce(0) { $0 + widths[$1] }
        let fairShare = activePool / CGFloat(activeIndices.count)
        let satisfied = activeIndices.filter { desired[$0] <= fairShare + 0.5 }
        if satisfied.isEmpty {
            break
        }
        for idx in satisfied {
            let delta = desired[idx] - widths[idx]
            widths[idx] = desired[idx]
            remaining = max(0, remaining - delta)
        }
        activeIndices.removeAll { widths[$0] >= desired[$0] - 0.5 }
    }

    // Allocate the remaining width in proportion to the square root of each column's remaining need.
    while !activeIndices.isEmpty && remaining > 0.5 {
        let weights = activeIndices.map { sqrt(max(1, desired[$0] - widths[$0])) }
        let totalWeight = weights.reduce(0, +)
        guard totalWeight > 0 else { break }

        var cappedAny = false
        var distributed: CGFloat = 0
        for (offset, idx) in activeIndices.enumerated() {
            let share = remaining * (weights[offset] / totalWeight)
            let cap = desired[idx] - widths[idx]
            if share >= cap {
                widths[idx] = desired[idx]
                distributed += cap
                cappedAny = true
            } else {
                widths[idx] += share
                distributed += share
            }
        }
        remaining = max(0, remaining - distributed)
        activeIndices.removeAll { widths[$0] >= desired[$0] - 0.5 }
        if !cappedAny {
            break
        }
    }

    return widths.map { floor($0) }
}
