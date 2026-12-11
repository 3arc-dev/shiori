import Foundation
import XCTest
@testable import ShioriCore

final class FilePreviewSupportTests: XCTestCase {
    func testWebAndUnsupportedLinks() throws {
        let web = try XCTUnwrap(URL(string: "HTTPS://example.com/a?x=1#L12"))
        XCTAssertEqual(resolveMarkdownLink(web, cwd: ""), .web(web))
        for raw in ["https:/path", "file://remote/tmp/file", "//remote/path", "mailto:me@example.com",
                    "shiori://thread/12", "#L2"] {
            XCTAssertNil(resolveMarkdownLink(try XCTUnwrap(URL(string: raw)), cwd: "/work"), raw)
        }
        XCTAssertNil(resolveMarkdownLink(try XCTUnwrap(URL(string: "src/a.go")), cwd: "work"))
    }

    func testFileLinkPathsAndLineRanges() throws {
        let cases: [(String, String, ClosedRange<Int>?)] = [
            ("file:///tmp/a.go#L42", "/tmp/a.go", 42...42),
            ("file://localhost/tmp/a.go#l42-58", "/tmp/a.go", 42...58),
            ("src/a.go#L42C3-L58C1", "/work/src/a.go", 42...58),
            ("src/a.go#L42-L12", "/work/src/a.go", 42...42),
            ("src/a.go:42:10", "/work/src/a.go", 42...42),
            ("README.md:12", "/work/README.md", 12...12),
            ("Makefile:10-20#L3", "/work/Makefile", 3...3),
            ("/tmp/a.go:42-58#L0", "/tmp/a.go", 42...58),
            ("/tmp/a.go:0", "/tmp/a.go", nil),
            ("file:///tmp/literal%3A12", "/tmp/literal:12", nil),
            ("src/../some%20file.md#L9C3", "/work/some file.md", 9...9),
            ("~/notes.md#section", NSHomeDirectory() + "/notes.md", nil)
        ]
        for (raw, path, lines) in cases {
            let url = try XCTUnwrap(URL(string: raw))
            guard case .file(let target) = resolveMarkdownLink(url, cwd: "/work") else {
                XCTFail("Expected file link for \(raw)")
                continue
            }
            XCTAssertEqual(target.url.path, path, raw)
            XCTAssertNil(target.url.fragment, raw)
            XCTAssertEqual(target.lineRange, lines, raw)
        }
    }

    func testFileClassification() throws {
        try withDirectory { directory in
            let cases: [(String, Data, FilePreviewClassification)] = [
                ("main.go", Data("package main".utf8), .text(isMarkdown: false)),
                ("script", Data("#!/usr/bin/env ruby\nputs 1".utf8), .text(isMarkdown: false)),
                ("script.command", Data("#!/bin/sh".utf8), .text(isMarkdown: false)),
                ("empty.MARKDOWN", Data(), .text(isMarkdown: true)),
                ("nul.bin", Data([65, 0, 66]), .openExternally),
                ("truncated.bin", Data([65, 0xF0, 0x9F]), .openExternally),
                ("invalid.bin", Data([0xFF, 65, 66]), .openExternally),
                ("binary.command", Data([0]), .revealInFinder),
                ("drawing.SVG", Data("<svg/>".utf8), .image(isSVG: true)),
                ("photo.PNG", Data(), .image(isSVG: false)),
                ("mach", Data([0xCF, 0xFA, 0xED, 0xFE]), .revealInFinder)
            ]
            for (name, data, expected) in cases {
                let url = directory.appendingPathComponent(name)
                try data.write(to: url)
                XCTAssertEqual(classifyFileForPreview(url), expected, name)
            }
            let app = directory.appendingPathComponent("Example.app")
            try FileManager.default.createDirectory(at: app, withIntermediateDirectories: false)
            XCTAssertEqual(classifyFileForPreview(app), .revealInFinder)
            XCTAssertEqual(classifyFileForPreview(directory), .error(UIString.previewUnsupported.text(UILanguage.stored())))

            let link = directory.appendingPathComponent("link")
            let target = directory.appendingPathComponent("empty.MARKDOWN")
            try FileManager.default.createSymbolicLink(at: link, withDestinationURL: target)
            XCTAssertEqual(classifyFileForPreview(link), .text(isMarkdown: true))
            XCTAssertEqual(try loadPreviewText(from: link).get().language, .markdown)
            try FileManager.default.removeItem(at: target)
            XCTAssertEqual(classifyFileForPreview(link), .error(UIString.fileNotFound.text(UILanguage.stored())))
            XCTAssertEqual(loadPreviewText(from: link), .failure(.message(UIString.fileNotFound.text(UILanguage.stored()))))
        }
    }

    func testProbeAndLoadUTF8Boundaries() throws {
        try withDirectory { directory in
            let url = directory.appendingPathComponent("main.go")
            let probePrefix = String(repeating: "a", count: defaultPreviewProbeBytes - 3)
            try Data((probePrefix + "😀").utf8).write(to: url)
            XCTAssertEqual(classifyFileForPreview(url), .text(isMarkdown: false))
            try Data([65, 0xE0, 0x80, 65]).write(to: url)
            XCTAssertEqual(classifyFileForPreview(url, probeBytes: 3), .openExternally)

            let prefix = String(repeating: "a", count: defaultPreviewMaxTextBytes - 2)
            try Data((prefix + "é").utf8).write(to: url)
            let exact = try loadPreviewText(from: url).get()
            XCTAssertEqual(exact.text, prefix + "é")
            XCTAssertFalse(exact.isTruncated)
            try Data((prefix + "😀tail").utf8).write(to: url)
            let truncated = try loadPreviewText(from: url).get()
            XCTAssertEqual(truncated.text, prefix)
            XCTAssertTrue(truncated.isTruncated)
            XCTAssertEqual(truncated.language, .go)
        }
    }

    func testLanguageDetectionPrecedence() {
        XCTAssertEqual(detectSyntaxLanguage(filename: "Makefile", pathExtension: "go",
                                             firstLine: "#!/bin/zsh", fenceLanguage: " \tTyPeScRiPt extra"), .typescript)
        XCTAssertEqual(detectSyntaxLanguage(filename: "Gemfile", pathExtension: "go"), .ruby)
        XCTAssertEqual(detectSyntaxLanguage(filename: "go.sum"), .go)
        XCTAssertEqual(detectSyntaxLanguage(pathExtension: "JSONL", firstLine: "#!/bin/bash"), .json)
        XCTAssertEqual(detectSyntaxLanguage(firstLine: "#!/usr/bin/env -S python3 -u"), .python)
        XCTAssertEqual(detectSyntaxLanguage(firstLine: "#!/bin/zsh"), .shell)
        XCTAssertEqual(detectSyntaxLanguage(fenceLanguage: "udiff"), .diff)
        XCTAssertEqual(detectSyntaxLanguage(), .plain)
    }

    func testSyntaxTokenKindsAndUTF16Ranges() {
        assertTokens(#"func main() { var s string = "😀"; print(42) } // end"#, .go, [
            ("func", .keyword), ("main", .function), ("string", .type),
            (#""😀""#, .string), ("print", .function), ("42", .number), ("// end", .comment)
        ])
        assertTokens("def greet(name)\n  puts(\"hi 😃\") # comment\nend", .ruby, [
            ("def", .keyword), ("greet", .function), ("puts", .function), ("# comment", .comment), ("end", .keyword)
        ])
        assertTokens("let value: String = \"\"\"\n😀\n\"\"\"\n/* ok */", .swift, [
            ("let", .keyword), ("String", .type), ("\"\"\"\n😀\n\"\"\"", .string), ("/* ok */", .comment)
        ])
        assertTokens(#"{"😀": "a\"b", "amount": -1.5e+2, "flag": true}"#, .json, [
            (#""😀""#, .property), (#""a\"b""#, .string), ("-1.5e+2", .number), ("true", .keyword)
        ])
        assertTokens("# Hello 😀\nUse `tool` with [docs](a.md). <!-- note -->", .markdown, [
            ("# Hello 😀", .keyword), ("`tool`", .string), ("[docs](a.md)", .property), ("<!-- note -->", .comment)
        ])
        assertTokens("font-size: 12px", .css, [("font-size", .property), ("12", .number)])
        assertTokens("display-name: '😀'", .yaml, [("display-name", .property), ("'😀'", .string)])
        assertTokens("display-name = '😀'", .toml, [("display-name", .property), ("'😀'", .string)])
        assertTokens("SELECT count(x) -- total", .sql, [("SELECT", .keyword), ("count", .function), ("-- total", .comment)])
        assertTokens(#"fn borrow<'a>(s: &'a str, c: '🦀') -> &'static str { "ok" } // comment"#, .rust, [
            ("fn", .keyword), ("borrow", .function), ("'a", .type), ("str", .type),
            ("'🦀'", .string), ("'static", .type), (#""ok""#, .string), ("// comment", .comment)
        ])
        XCTAssertTrue(tokenizeSyntax("let x = 1", language: .plain).isEmpty)
        XCTAssertTrue(tokenizeSyntax("+let x = 1", language: .diff).isEmpty)
        XCTAssertTrue(tokenizeSyntax("😀", language: .swift, maxBytes: 3).isEmpty)
    }

    private func withDirectory(_ run: (URL) throws -> Void) throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: directory) }
        try run(directory)
    }

    private func assertTokens(_ code: String, _ language: SyntaxLanguage,
                              _ expected: [(String, SyntaxTokenKind)],
                              file: StaticString = #filePath, line: UInt = #line) {
        let source = code as NSString
        var previousEnd = 0
        var actual: [String: SyntaxTokenKind] = [:]
        for token in tokenizeSyntax(code, language: language) {
            let range = token.range
            guard range.location >= previousEnd, range.length > 0, NSMaxRange(range) <= source.length,
                  Range(range, in: code) != nil else {
                XCTFail("Invalid token range: \(range)", file: file, line: line)
                return
            }
            previousEnd = NSMaxRange(range)
            actual[source.substring(with: range)] = token.kind
        }
        for (lexeme, kind) in expected {
            XCTAssertEqual(actual[lexeme], kind, lexeme, file: file, line: line)
        }
    }
}
