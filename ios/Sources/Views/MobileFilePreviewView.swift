import ImageIO
import SwiftUI
import UIKit
import ShioriShared

struct MobileFilePreviewView: View {
    let target: FileLinkTarget
    let onFileLink: (FileLinkTarget) -> Void
    let loadPreview: () async throws -> MobileFilePreview

    @Environment(\.dismiss) private var dismiss
    @State private var preview: MobileFilePreview?
    @State private var error: String?
    @State private var loading = true
    @State private var lineInput = ""
    @State private var showSource = false

    private var isMarkdown: Bool { ["md", "markdown"].contains(target.url.pathExtension.lowercased()) }

    var body: some View {
        NavigationStack {
            Group {
                if loading {
                    ProgressView("Loading…")
                } else if let error {
                    ContentUnavailableView("Preview Unavailable", systemImage: "doc.questionmark", description: Text(error))
                } else if let preview {
                    if preview.kind == "image", let image = thumbnail(preview.data) {
                        Image(uiImage: image).resizable().scaledToFit().padding()
                    } else if preview.kind == "text", let text = String(data: preview.data, encoding: .utf8) {
                        if isMarkdown && target.lineRange == nil && !showSource {
                            ScrollView {
                                MobileMarkdownView(content: text, cwd: target.url.deletingLastPathComponent().path, onFileLink: onFileLink)
                                    .padding()
                            }
                        } else {
                            textView(text)
                        }
                    } else {
                        ContentUnavailableView("Unsupported File Format", systemImage: "doc.questionmark")
                    }
                }
            }
            .navigationTitle(target.displayTitle)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) { Button("Close") { dismiss() } }
                ToolbarItemGroup(placement: .topBarTrailing) {
                    if isMarkdown, target.lineRange == nil {
                        Button(showSource ? "Preview" : "Source") { showSource.toggle() }
                    }
                    Button("Copy Path", systemImage: "doc.on.doc") {
                        UIPasteboard.general.string = preview?.path ?? target.url.path
                    }.labelStyle(.iconOnly)
                }
            }
            .task(id: target) { await load() }
        }
    }

    private func thumbnail(_ data: Data) -> UIImage? {
        guard let source = CGImageSourceCreateWithData(data as CFData, nil),
              let image = CGImageSourceCreateThumbnailAtIndex(source, 0, [
                kCGImageSourceCreateThumbnailFromImageAlways: true,
                kCGImageSourceCreateThumbnailWithTransform: true,
                kCGImageSourceThumbnailMaxPixelSize: 2048
              ] as CFDictionary) else { return nil }
        return UIImage(cgImage: image)
    }

    private func textView(_ text: String) -> some View {
        let lines = text.components(separatedBy: "\n")
        return ScrollViewReader { proxy in
            VStack {
                HStack {
                    TextField("Line Number", text: $lineInput).keyboardType(.numberPad)
                    Button("Go") {
                        if let target = Int(lineInput), target > 0, target <= lines.count {
                            proxy.scrollTo(target, anchor: .center)
                        }
                    }
                }.padding(.horizontal)
                ScrollView([.vertical, .horizontal]) {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        ForEach(lines.indices, id: \.self) { index in
                            HStack(alignment: .top, spacing: 12) {
                                Text("\(index + 1)").foregroundStyle(.secondary).frame(minWidth: 36, alignment: .trailing)
                                Text(verbatim: lines[index].isEmpty ? " " : lines[index]).textSelection(.enabled)
                            }
                            .background(target.lineRange?.contains(index + 1) == true ? Color.accentColor.opacity(0.15) : .clear)
                            .id(index + 1)
                        }
                    }.font(.system(.body, design: .monospaced)).padding()
                }
            }
            .onAppear {
                let line = target.lineRange?.lowerBound
                if let line, line > 0, line <= lines.count { proxy.scrollTo(line, anchor: .center) }
            }
        }
    }

    private func load() async {
        loading = true
        error = nil
        preview = nil
        defer { if !Task.isCancelled { loading = false } }
        do {
            let value = try await loadPreview()
            if !Task.isCancelled { preview = value }
        } catch let APIError.rpc(_, message) {
            if !Task.isCancelled { error = message }
        } catch {
            if !Task.isCancelled { self.error = error.localizedDescription }
        }
    }
}
