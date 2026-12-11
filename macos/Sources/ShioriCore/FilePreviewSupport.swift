import ShioriShared
import Foundation
import UniformTypeIdentifiers

public struct FilePreviewTarget: Equatable, Identifiable, Sendable {
    public let id: UUID
    public let url: URL
    public let lineRange: ClosedRange<Int>?

    public init(id: UUID = UUID(), url: URL, lineRange: ClosedRange<Int>? = nil) {
        self.id = id
        self.url = url
        self.lineRange = lineRange
    }

    public var displayTitle: String {
        FileLinkTarget(url: url, lineRange: lineRange).displayTitle
    }
}

public enum FilePreviewClassification: Equatable, Sendable {
    case image(isSVG: Bool)
    case text(isMarkdown: Bool)
    case openExternally
    case revealInFinder
    case error(String)

    public var opensInRightPane: Bool {
        switch self {
        case .image, .text: true
        case .openExternally, .revealInFinder, .error: false
        }
    }
}

public enum SyntaxLanguage: String, Equatable, CaseIterable, Sendable {
    case plain
    case diff
    case go
    case ruby
    case swift
    case javascript
    case typescript
    case python
    case shell
    case rust
    case cFamily
    case json
    case yaml
    case toml
    case sql
    case markup
    case css
    case markdown
}

public enum SyntaxTokenKind: Equatable, Sendable {
    case keyword
    case type
    case string
    case number
    case comment
    case function
    case property
}

public struct SyntaxToken: Equatable, Sendable {
    public let range: NSRange
    public let kind: SyntaxTokenKind

    public init(range: NSRange, kind: SyntaxTokenKind) {
        self.range = range
        self.kind = kind
    }
}

public struct LoadedPreviewText: Equatable, Sendable {
    public let text: String
    public let isTruncated: Bool
    public let language: SyntaxLanguage

    public init(text: String, isTruncated: Bool, language: SyntaxLanguage) {
        self.text = text
        self.isTruncated = isTruncated
        self.language = language
    }
}

public enum PreviewLoadError: Error, Equatable, Sendable {
    case message(String)
}

public let defaultPreviewProbeBytes = 8 * 1024
public let defaultPreviewMaxTextBytes = 1_048_576
public let defaultSyntaxHighlightMaxBytes = 262_144

private var missingPreviewFile: String { UIString.fileNotFound.text(UILanguage.stored()) }
private var unsupportedPreviewFile: String { UIString.previewUnsupported.text(UILanguage.stored()) }
private var unreadablePreviewFile: String { UIString.fileUnreadable.text(UILanguage.stored()) }

private func resolvedPreviewFile(_ url: URL) throws -> URL {
    let manager = FileManager.default
    guard manager.fileExists(atPath: url.path) else { throw PreviewLoadError.message(missingPreviewFile) }
    let resolved = url.resolvingSymlinksInPath()
    guard manager.fileExists(atPath: resolved.path) else { throw PreviewLoadError.message(missingPreviewFile) }
    return resolved
}

private func checkReadablePreviewFile(_ url: URL) throws {
    guard (try? url.resourceValues(forKeys: [.isRegularFileKey]).isRegularFile) == true else {
        throw PreviewLoadError.message(unsupportedPreviewFile)
    }
    guard FileManager.default.isReadableFile(atPath: url.path) else {
        throw PreviewLoadError.message(unreadablePreviewFile)
    }
}

// Only remove a suffix that is a valid prefix of a multibyte scalar.
private func completeUTF8Prefix(_ data: Data) -> Data {
    for length in 1...min(3, max(1, data.count)) {
        guard data.count >= length else { break }
        let suffix = data.suffix(length)
        guard let lead = suffix.first else { break }
        let width: Int
        switch lead {
        case 0xC2...0xDF: width = 2
        case 0xE0...0xEF: width = 3
        case 0xF0...0xF4: width = 4
        case 0x80...0xBF: continue
        default: return data
        }
        guard length < width, suffix.dropFirst().allSatisfy({ (0x80...0xBF).contains($0) }) else { return data }
        if let second = suffix.dropFirst().first,
           (lead == 0xE0 && second < 0xA0 || lead == 0xED && second > 0x9F ||
            lead == 0xF0 && second < 0x90 || lead == 0xF4 && second > 0x8F) {
            return data
        }
        return data.dropLast(length)
    }
    return data
}

public func classifyFileForPreview(_ url: URL, probeBytes: Int = defaultPreviewProbeBytes) -> FilePreviewClassification {
    do {
        let resolved = try resolvedPreviewFile(url)
        let ext = resolved.pathExtension.lowercased()
        let type = UTType(filenameExtension: ext)
        if ["app", "pkg", "mpkg", "dmg"].contains(ext) ||
            type?.conforms(to: .application) == true || type?.conforms(to: .package) == true ||
            type?.conforms(to: .bundle) == true {
            return .revealInFinder
        }
        try checkReadablePreviewFile(resolved)
        if ["png", "jpg", "jpeg", "gif", "webp", "heic", "tiff", "tif", "bmp", "ico", "svg"].contains(ext) ||
            type?.conforms(to: .image) == true {
            return .image(isSVG: ext == "svg")
        }

        let handle = try FileHandle(forReadingFrom: resolved)
        defer { try? handle.close() }
        let data = try handle.read(upToCount: max(0, probeBytes)) ?? Data()
        let isPartial = try handle.seekToEnd() > UInt64(data.count)
        let prefix = isPartial ? completeUTF8Prefix(data) : data
        if !data.contains(0), String(data: prefix, encoding: .utf8) != nil {
            return .text(isMarkdown: ["md", "markdown"].contains(ext))
        }
        let magic = data.prefix(4).reduce(UInt32(0)) { ($0 << 8) | UInt32($1) }
        if ext == "command" || type?.conforms(to: .executable) == true ||
            (data.count >= 4 && [0xFEEDFACE, 0xFEEDFACF, 0xCEFAEDFE, 0xCFFAEDFE, 0xCAFEBABE].contains(magic)) {
            return .revealInFinder
        }
        return .openExternally
    } catch PreviewLoadError.message(let message) {
        return .error(message)
    } catch {
        return .error(unreadablePreviewFile)
    }
}

public func loadPreviewText(from url: URL, maxBytes: Int = defaultPreviewMaxTextBytes) -> Result<LoadedPreviewText, PreviewLoadError> {
    do {
        let resolved = try resolvedPreviewFile(url)
        try checkReadablePreviewFile(resolved)
        let limit = max(0, maxBytes)
        let handle = try FileHandle(forReadingFrom: resolved)
        defer { try? handle.close() }
        let data = try handle.read(upToCount: limit == Int.max ? limit : limit + 1) ?? Data()
        let isTruncated = data.count > limit
        let slice = isTruncated ? completeUTF8Prefix(data.prefix(limit)) : data
        let text = String(data: slice, encoding: .utf8) ?? String(decoding: slice, as: UTF8.self)
        let language = detectSyntaxLanguage(
            filename: resolved.lastPathComponent,
            pathExtension: resolved.pathExtension,
            firstLine: String(text.prefix { !$0.isNewline })
        )
        return .success(LoadedPreviewText(text: text, isTruncated: isTruncated, language: language))
    } catch let error as PreviewLoadError {
        return .failure(error)
    } catch {
        return .failure(.message(unreadablePreviewFile))
    }
}

private func languageAlias(_ name: String) -> SyntaxLanguage? {
    switch name {
    case "go", "golang": .go
    case "rb", "ruby": .ruby
    case "swift": .swift
    case "js", "jsx", "mjs", "cjs", "javascript": .javascript
    case "ts", "tsx", "mts", "cts", "typescript": .typescript
    case "py", "python": .python
    case "sh", "bash", "zsh", "shell", "console", "command": .shell
    case "rs", "rust": .rust
    case "c", "h", "cpp", "cc", "cxx", "hpp", "objc", "m", "mm", "java", "kt", "kotlin": .cFamily
    case "json", "jsonl", "jsonc": .json
    case "yaml", "yml": .yaml
    case "toml": .toml
    case "sql": .sql
    case "html", "htm", "xml", "svg": .markup
    case "css", "scss": .css
    case "md", "markdown": .markdown
    case "diff", "patch", "udiff": .diff
    default: nil
    }
}

public func detectSyntaxLanguage(
    filename: String = "",
    pathExtension: String = "",
    firstLine: String = "",
    fenceLanguage: String = ""
) -> SyntaxLanguage {
    if let fence = fenceLanguage.split(whereSeparator: \.isWhitespace).first,
       let language = languageAlias(fence.lowercased()) { return language }
    switch filename {
    case "Makefile", "GNUmakefile", "Dockerfile", "Containerfile": return .shell
    case "Gemfile", "Rakefile": return .ruby
    case "go.mod", "go.sum": return .go
    default: break
    }
    if let language = languageAlias(pathExtension.lowercased()) { return language }
    guard firstLine.hasPrefix("#!") else { return .plain }
    let words = firstLine.dropFirst(2).split(whereSeparator: \.isWhitespace)
    for word in words {
        let name = word.split(separator: "/").last ?? word
        switch name {
        case "ruby": return .ruby
        case "node", "deno", "bun": return .javascript
        case "sh", "bash", "zsh": return .shell
        default:
            if name.hasPrefix("python"), name.dropFirst(6).allSatisfy({ $0.isASCII && ($0.isNumber || $0 == ".") }) {
                return .python
            }
        }
    }
    return .plain
}

private let syntaxKeywords: [SyntaxLanguage: Set<String>] = [
    .go: ["package", "import", "func", "var", "const", "type", "struct", "interface", "map", "chan", "go", "defer", "select", "range", "fallthrough", "nil"],
    .ruby: ["def", "end", "class", "module", "require", "do", "unless", "elsif", "begin", "rescue", "ensure", "yield", "nil", "self"],
    .swift: ["import", "func", "let", "var", "struct", "class", "enum", "protocol", "extension", "guard", "defer", "async", "await", "throws", "throw", "try", "public", "private", "init", "nil", "in", "self"],
    .javascript: ["function", "let", "const", "var", "class", "new", "import", "export", "async", "await", "throw", "try", "catch", "null", "undefined", "this", "of"],
    .typescript: ["interface", "type", "enum", "implements", "extends", "declare", "readonly", "as", "keyof", "namespace"],
    .python: ["def", "class", "import", "from", "as", "with", "in", "is", "not", "and", "or", "elif", "pass", "yield", "lambda", "try", "except", "finally", "raise", "async", "await", "None", "True", "False"],
    .shell: ["then", "fi", "do", "done", "in", "esac", "function", "export", "local", "source"],
    .rust: ["fn", "let", "mut", "pub", "use", "mod", "impl", "trait", "struct", "enum", "match", "move", "async", "await", "unsafe", "self", "crate", "where"],
    .cFamily: ["class", "struct", "enum", "union", "typedef", "const", "static", "namespace", "using", "public", "private", "new", "delete", "import", "package", "interface", "fun", "val", "var", "include", "define"],
    .json: ["null", "true", "false"],
    .yaml: ["null", "true", "false"],
    .toml: ["true", "false"],
    .sql: ["select", "from", "where", "join", "left", "right", "inner", "outer", "on", "as", "insert", "into", "values", "update", "set", "delete", "create", "table", "alter", "drop", "group", "order", "by", "having", "limit", "distinct", "and", "or", "not", "null", "is", "union", "with"]
]

private let controlKeywords: Set<String> = [
    "if", "else", "for", "while", "return", "break", "continue", "switch", "case", "default", "true", "false"
]

private let builtinTypes: [SyntaxLanguage: Set<String>] = [
    .go: ["bool", "byte", "rune", "string", "error", "any", "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr", "float32", "float64", "complex64", "complex128"],
    .python: ["int", "str", "bool", "float", "bytes", "list", "dict", "tuple", "set"],
    .typescript: ["string", "number", "boolean", "unknown", "any", "never", "void"],
    .rust: ["bool", "char", "str", "i8", "i16", "i32", "i64", "i128", "isize", "u8", "u16", "u32", "u64", "u128", "usize", "f32", "f64"],
    .cFamily: ["bool", "boolean", "byte", "char", "short", "int", "long", "float", "double", "void", "unsigned", "signed"]
]

public func tokenizeSyntax(
    _ text: String,
    language: SyntaxLanguage,
    maxBytes: Int = defaultSyntaxHighlightMaxBytes
) -> [SyntaxToken] {
    guard language != .plain, language != .diff, !text.isEmpty, text.utf8.count <= maxBytes else { return [] }
    let units = Array(text.utf16)
    let count = units.count
    let slashComments: Set<SyntaxLanguage> = [.go, .swift, .javascript, .typescript, .rust, .cFamily, .json]
    let hashComments: Set<SyntaxLanguage> = [.ruby, .python, .shell, .yaml, .toml]
    let properties: Set<SyntaxLanguage> = [.json, .yaml, .toml, .css]
    let propertySeparator: UInt16 = language == .toml ? 61 : 58
    let functionDeclKeywords: Set<String> = ["func", "fn", "def", "function", "fun"]
    var tokens: [SyntaxToken] = []
    var expectsFunctionName = false
    var index = 0

    func matches(_ marker: [UInt16], at position: Int) -> Bool {
        position + marker.count <= count && units[position..<position + marker.count].elementsEqual(marker)
    }
    func digit(_ unit: UInt16) -> Bool { (48...57).contains(unit) }
    func upper(_ unit: UInt16) -> Bool { (65...90).contains(unit) }
    func identifier(_ unit: UInt16) -> Bool {
        upper(unit) || (97...122).contains(unit) || unit == 95 || unit == 36 || unit >= 128
    }
    func lineEnd(from start: Int) -> Int {
        var end = start
        while end < count, units[end] != 10, units[end] != 13 { end += 1 }
        return end
    }
    func nextNonSpace(from start: Int) -> UInt16? {
        var end = start
        while end < count, units[end] == 32 || units[end] == 9 { end += 1 }
        return end < count ? units[end] : nil
    }
    func delimitedEnd(from start: Int, closing: [UInt16], escapes: Bool = false, singleLine: Bool = false) -> Int {
        var end = start
        while end < count {
            if matches(closing, at: end) { return end + closing.count }
            if singleLine, units[end] == 10 || units[end] == 13 { break }
            if escapes, units[end] == 92 {
                end = min(count, end + 2)
            } else {
                end += 1
            }
        }
        return end
    }
    func emit(_ kind: SyntaxTokenKind, from start: Int) {
        tokens.append(SyntaxToken(range: NSRange(location: start, length: index - start), kind: kind))
    }

    while index < count {
        let start = index
        let unit = units[index]
        index += 1
        if (slashComments.contains(language) && matches([47, 47], at: start)) ||
            (hashComments.contains(language) && unit == 35) ||
            (language == .sql && matches([45, 45], at: start)) {
            index = lineEnd(from: index)
            emit(.comment, from: start)
        } else if (slashComments.contains(language) || language == .css || language == .sql),
                  matches([47, 42], at: start) {
            index = delimitedEnd(from: start + 2, closing: [42, 47])
            emit(.comment, from: start)
        } else if (language == .markup || language == .markdown), matches([60, 33, 45, 45], at: start) {
            index = delimitedEnd(from: start + 4, closing: [45, 45, 62])
            emit(.comment, from: start)
        } else if language == .markdown {
            if unit == 35, start == 0 || units[start - 1] == 10 || units[start - 1] == 13 {
                index = lineEnd(from: index)
                emit(.keyword, from: start)
            } else if unit == 96 {
                while index < count, units[index] == 96 { index += 1 }
                // Scan runs once, including runs whose width differs from the opener.
                let width = index - start
                while index < count, units[index] != 10, units[index] != 13 {
                    if units[index] != 96 {
                        index += 1
                        continue
                    }
                    let runStart = index
                    while index < count, units[index] == 96 { index += 1 }
                    if index - runStart == width { break }
                }
                emit(.string, from: start)
            } else if unit == 91 {
                while index < count, ![10, 13, 91, 93].contains(units[index]) { index += 1 }
                if matches([93, 40], at: index) {
                    index = delimitedEnd(from: index + 2, closing: [41], escapes: true, singleLine: true)
                    emit(.property, from: start)
                }
            }
        } else if language == .rust, unit == 39 {
            // Distinguish Rust char literals ('x', '\n', '\u{...}') from lifetimes ('a, 'static).
            var end = start + 1
            var isCharLiteral = false
            if end < count, units[end] == 92 {
                end += 1
                while end < count, end - start <= 12, units[end] != 10, units[end] != 13 {
                    if units[end] == 39 {
                        index = end + 1
                        isCharLiteral = true
                        break
                    }
                    end += 1
                }
            } else if end + 1 < count, units[end] != 39, units[end] != 10, units[end] != 13 {
                // Handle single BMP unit or surrogate pair followed immediately by closing quote.
                let charUnits = (0xD800...0xDBFF).contains(units[end]) ? 2 : 1
                if end + charUnits < count, units[end + charUnits] == 39 {
                    index = end + charUnits + 1
                    isCharLiteral = true
                }
            }
            if isCharLiteral {
                emit(.string, from: start)
            } else if index < count, identifier(units[index]) {
                while index < count, identifier(units[index]) || digit(units[index]) { index += 1 }
                emit(.type, from: start)
            }
        } else if unit == 34 || unit == 39 || unit == 96 {
            let triple = (language == .swift && unit == 34 || language == .python && unit != 96) &&
                matches([unit, unit, unit], at: start)
            let width = triple ? 3 : 1
            let rawGo = language == .go && unit == 96
            index = delimitedEnd(from: start + width, closing: Array(repeating: unit, count: width),
                                 escapes: !rawGo, singleLine: !triple && unit != 96 && language != .sql)
            let isKey = properties.contains(language) && nextNonSpace(from: index) == propertySeparator
            emit(isKey ? .property : .string, from: start)
        } else if digit(unit) || (unit == 45 && index < count && digit(units[index])) {
            let numberStart = unit == 45 ? index : start
            if matches([48, 120], at: numberStart) || matches([48, 88], at: numberStart) {
                index = numberStart + 2
                while index < count, digit(units[index]) || (65...70).contains(units[index]) ||
                    (97...102).contains(units[index]) || units[index] == 95 { index += 1 }
            } else {
                while index < count, digit(units[index]) || units[index] == 95 { index += 1 }
                if index + 1 < count, units[index] == 46, digit(units[index + 1]) {
                    index += 1
                    while index < count, digit(units[index]) || units[index] == 95 { index += 1 }
                }
                if index < count, units[index] == 69 || units[index] == 101 {
                    var exponent = index + 1
                    if exponent < count, units[exponent] == 43 || units[exponent] == 45 { exponent += 1 }
                    if exponent < count, digit(units[exponent]) {
                        index = exponent + 1
                        while index < count, digit(units[index]) { index += 1 }
                    }
                }
            }
            emit(.number, from: start)
        } else if identifier(unit) || (language == .css && unit == 45) {
            while index < count, identifier(units[index]) || digit(units[index]) ||
                ([.css, .yaml, .toml, .markup].contains(language) && units[index] == 45) { index += 1 }
            let word = String(decoding: units[start..<index], as: UTF16.self)
            let key = language == .sql ? word.lowercased() : word
            let next = nextNonSpace(from: index)
            let isDeclFunction = expectsFunctionName
            expectsFunctionName = false
            if properties.contains(language), next == propertySeparator {
                emit(.property, from: start)
            } else if syntaxKeywords[language]?.contains(key) == true ||
                        (language == .typescript && syntaxKeywords[.javascript]?.contains(key) == true) ||
                        (!properties.contains(language) && language != .markup && controlKeywords.contains(key)) {
                emit(.keyword, from: start)
                expectsFunctionName = functionDeclKeywords.contains(key)
            } else if builtinTypes[language]?.contains(word) == true ||
                        (upper(unit) && !isDeclFunction && !properties.contains(language) && language != .markup && language != .sql) {
                emit(.type, from: start)
            } else if isDeclFunction || next == 40 {
                emit(.function, from: start)
            } else if language == .markup, start > 0, units[start - 1] == 60 || units[start - 1] == 47 {
                emit(.keyword, from: start)
            } else if language == .markup, next == 61 {
                emit(.property, from: start)
            }
        } else if unit != 32, unit != 9, unit != 10, unit != 13 {
            expectsFunctionName = false
        }
    }
    return tokens
}
