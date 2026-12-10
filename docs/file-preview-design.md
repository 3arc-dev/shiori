# File and Link Preview Design

The macOS app uses its existing AppKit (`NSTextView`) and SwiftUI components for conversation links, previews in the right pane, and syntax highlighting. The right pane renders UTF-8 text and images directly, replacing `QLPreviewView` (Quick Look) without adding external dependencies. The operating system handles other files and web links. [Right pane split](../macos/Sources/ShioriApp/ContentView.swift#L939) · [Link and preview implementation](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L986)

## Link Actions and Routing

| Action | Target | Behavior |
| --- | --- | --- |
| Hover for about 0.5 seconds | File link | Show the full path in a small popover for existing, readable regular files only. Use at most two lines and truncate in the middle. |
| Hover for about 0.5 seconds | Web link (`http` or `https`) | Fetch metadata with `LPMetadataProvider` and show the link card (`LPLinkView`) in a popover. |
| Left-click | UTF-8 text or image | Open it in the right pane. If a text link specifies a line, scroll to it and highlight it. |
| Left-click | Other regular file | Use `NSWorkspace.shared.open` to open the default app. Reveal executables and installers in Finder to prevent accidental execution (`.app`, `UTType.executable`, `.pkg`, `.mpkg`, `.dmg`, and `.command`). |
| Left-click | Missing or unreadable file | Show a small popover with the reason, such as “File not found.” |
| Left-click | Web link (`http` or `https`) | Open it directly in the default browser with `NSWorkspace.shared.open`. |
| `⌘+click` | File link | Open it directly in the default app even if it can be previewed. Reveal executables and installers in Finder. |
| Right-click | File link | Offer **Preview**, **Open in Default App**, **Reveal in Finder**, and **Copy Link**. Omit **Preview** for files the pane cannot render. Omit **Open in Default App** for executables and installers. |
| Right-click | Web link | Offer **Open in Browser** and **Copy Link**. |

## File Type Detection

Resolve symlinks and confirm that the resolved path is a regular file (`isRegularFile`) and is readable (`isReadableFile`). Then classify it in this order.

1. **Image.** The file conforms to `UTType.image` or has a common image extension (`png`, `jpg`, `jpeg`, `gif`, `webp`, `heic`, `tiff`, `tif`, `bmp`, or `ico`), and `NSImage` can load it. Treat an `.svg` as an image if `NSImage` can render it. Otherwise, check it as text.
2. **UTF-8 text.** The first 8 KiB contain no NUL byte (`0x00`) and decode as valid UTF-8 after excluding any incomplete multibyte character at the read boundary. Empty files qualify. This rule works without macOS UTType registration, so it covers files such as `.go`, `go.mod`, `.rb`, `.toml`, `.tsx`, `.jsonl`, `Makefile`, `Dockerfile`, and scripts without extensions.
3. **Operating system.** Hand remaining regular files, including PDF, Office, audio, video, archives, and binaries, to the operating system. Use `activateFileViewerSelecting` for executables and installers, and `NSWorkspace.shared.open` for the others.

The right pane reads up to **1 MiB** of text, stopping at a UTF-8 character boundary. For larger files, indicate that the preview is truncated and offer **Open in Default App**.

## Line References and Scrolling

Parse the link into a file path and an optional one-based line range (`ClosedRange<Int>`). [Link resolution](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L7)

| Syntax | Examples | Interpretation |
| --- | --- | --- |
| Fragment | `file:///a/b.go#L42`, `src/b.go#L42-L58`, `#L42-58`, `#L42C3-L58C1` | Read the start and end lines after `L` or `l`. Ignore column references (`C...`). |
| Colon suffix | `/a/b.go:42`, `src/b.go:42:10`, `src/b.go:42-58`, `README.md:12` | Parse trailing line references introduced by a literal colon. Preserve percent-encoded colons (`%3A`) as part of the filename, as in `file:///tmp/literal%3A12`. |

- If the link contains both forms, use the fragment. Normalize `endLine < startLine` to the single-line range `startLine...startLine`.
- Store a clean file `URL` without line numbers in the `NSAttributedString` `.link` attribute and use it for **Copy Link**. Keep the line range in a separate custom attribute.
- Store pane state as `FilePreviewTarget(id, url, lineRange)` with a unique ID per request. Generate a new ID when the user chooses another line in the same file or clicks the same link again so each action scrolls to its target.
- Clamp the displayed range to the file's line count. Scroll so that `startLine` is near the top with a few lines of context. Highlight the backgrounds of `startLine...endLine`.

## Right Pane Layout and Rendering

Update the header and body of [FileLinkPreviewPane](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L1099).

- **Header.** Show the filename, including line references as `agy.go:42` or `agy.go:42-58`, and reveal the full path on hover. For Markdown (`.md` or `.markdown`), offer **Rendered** and **Source** modes. Provide actions to copy all text when applicable, open in the default app, reveal in Finder, and close the pane.
- **Markdown mode.** Default to **Rendered** using the existing [MarkdownTextView](../macos/Sources/ShioriApp/ContentView.swift#L3079). Open links with line references in **Source** mode so the pane can scroll to the specified line. Apply the same link routing rules inside the pane.
- **Text and code.** Use one read-only `NSTextView` inside an `NSScrollView` to retain native multi-line drag selection, `⌘C`, and `⌘A`. Draw the line number gutter and highlighted line backgrounds in `drawBackground(in:)`, as in [LinkTextView](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L721), so line numbers stay out of selections and copies. Use the configured `fontSize`.
- **Images.** Center the image in the right pane with `scaledToFit`.

## Syntax Highlighting

Implement a lightweight, forward-scanning lexer in `ShioriCore` with pure functions for language detection and token ranges. In `ShioriApp`, apply colors for light and dark appearances. Share the implementation between the right pane's code and source views and [CodeBlockCard](../macos/Sources/ShioriApp/ContentView.swift#L3380) in conversations. This requires no external packages.

- **Language detection.** Use extensions, filenames such as `Makefile`, `Dockerfile`, `Gemfile`, `Rakefile`, and `go.mod`, first-line shebangs, and code-fence language names. Initially support Go, Ruby, Swift, TypeScript, JavaScript, Python, shell, Rust, C, C++, Java, Kotlin, JSON, JSONL, YAML, TOML, SQL, HTML, XML, CSS, and Markdown. Keep using [classifyDiffLines](../macos/Sources/ShioriShared/MessageFormatting.swift) for `diff` and `patch`.
- **Tokens and limits.** Token kinds are `keyword`, `type`, `string`, `number`, `comment`, `function`, and `property`. Display text over 256 KiB and unsupported formats as plain monospaced text.

## Out of Scope

- In-app image zoom and pan. Use the default app, such as Preview, to zoom.
- File editing and saving in the right pane.
- In-app web page rendering with `WKWebView`.
- Changes to [ToolFileView](../macos/Sources/ShioriApp/ContentView.swift#L2928) in the tool details' raw-data section.

## Implementation and Acceptance Checks

| Area | Changes and verification |
| --- | --- |
| Link parsing, file types, and highlighting (`ShioriCore`) | Unit-test path and range extraction (`#L`, `:line`, and preservation of `%3A`), routing for UTF-8 text, images, OS handling, and executables, plus cases including `.go` files, extensionless scripts, binaries with a NUL byte, and files larger than 1 MiB. Check tokenization for major languages such as Go and Ruby. |
| Link actions, right pane, and code blocks (`ShioriApp`) | Remove `QLPreviewView` from `MarkdownLinkText.swift`. Implement left-click, `⌘+click`, right-click, and hover routing, the line number gutter, scrolling and highlighting for line references, Markdown **Rendered** and **Source** modes, and highlighting in `CodeBlockCard`. |
| Integration and manual checks | Run `swift test --package-path macos` to verify opening and closing the right pane, preserving editor width, scrolling again when opening a different line in the same file, and copying selections without line numbers. Build with `mise exec -- ruby macos/build_app.rb`. |
