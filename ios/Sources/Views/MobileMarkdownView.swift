import ShioriShared
import SwiftUI
import UIKit

struct MobileMarkdownView: View {
    @Environment(\.messageThreadLinks) private var threadLinks
    let content: String
    let cwd: String
    let onFileLink: (FileLinkTarget) -> Void

    var body: some View {
        LazyVStack(alignment: .leading, spacing: 10) {
            ForEach(parseMarkdownBlocks(content)) { block in
                if block.isCode && block.language.lowercased() == "mermaid" {
                    MermaidPreview(block.content) { code(block) }
                } else if block.isCode {
                    code(block)
                } else if let segments = markdownSegments(block.content, threadLinks: threadLinks) {
                    ForEach(Array(segments.enumerated()), id: \.offset) { _, segment in
                        switch segment {
                        case .paragraphs(let paragraphs):
                            ForEach(Array(paragraphs.enumerated()), id: \.offset) { _, paragraph in
                                paragraphView(paragraph)
                            }
                        case .table(let table):
                            tableView(table)
                        }
                    }
                } else {
                    Text(.init(block.content)).textSelection(.enabled)
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .contextMenu {
            Button("Copy Reply", systemImage: "doc.on.doc") { UIPasteboard.general.string = content }
        }
        .environment(\.openURL, OpenURLAction { url in
            if threadLinks.open(url) { return .handled }
            switch resolveMarkdownLink(url, cwd: cwd) {
            case .web(let destination): return .systemAction(destination)
            case .file(let target): onFileLink(target); return .handled
            case nil: return .discarded
            }
        })
    }

    @ViewBuilder private func paragraphView(_ paragraph: MarkdownParagraph) -> some View {
        let text = Text(paragraph.text).textSelection(.enabled)
        switch paragraph.style {
        case .body:
            text
        case .heading(let level):
            text.font(level <= 2 ? .title3.weight(.semibold) : .headline)
                .accessibilityAddTraits(.isHeader)
        case .list(let marker, let depth):
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(marker).foregroundStyle(.secondary)
                text
            }.padding(.leading, CGFloat(max(0, depth - 1)) * 12)
        case .taskList(let checked, let depth):
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Image(systemName: checked ? "checkmark.square" : "square")
                    .accessibilityLabel(checked ? "Completed" : "Incomplete")
                text
            }.padding(.leading, CGFloat(max(0, depth - 1)) * 12)
        case .quote:
            text.padding(.leading, 10)
                .foregroundStyle(.secondary)
                .overlay(alignment: .leading) { Rectangle().fill(.quaternary).frame(width: 2) }
        case .thematicBreak:
            Divider()
        }
    }

    private func tableView(_ table: MarkdownTable) -> some View {
        ScrollView(.horizontal) {
            Grid(alignment: .leading, horizontalSpacing: 14, verticalSpacing: 8) {
                tableRow(table.header, alignments: table.alignments).fontWeight(.semibold)
                Divider().gridCellUnsizedAxes(.horizontal)
                ForEach(Array(table.rows.enumerated()), id: \.offset) { _, row in
                    tableRow(row, alignments: table.alignments)
                }
            }.padding(10)
        }
        .background(.quaternary, in: RoundedRectangle(cornerRadius: 8))
    }

    private func tableRow(_ cells: [AttributedString], alignments: [MarkdownTable.Alignment]) -> some View {
        GridRow {
            ForEach(Array(cells.enumerated()), id: \.offset) { index, cell in
                Text(cell).textSelection(.enabled).fixedSize(horizontal: true, vertical: false)
                    .gridColumnAlignment(alignments[index] == .right ? .trailing : alignments[index] == .center ? .center : .leading)
            }
        }
    }

    private func code(_ block: MarkdownBlock) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                if !block.language.isEmpty { Text(block.language).foregroundStyle(.secondary) }
                Spacer(minLength: 0)
                Button("Copy Code", systemImage: "doc.on.doc") { UIPasteboard.general.string = block.content }
                    .labelStyle(.iconOnly)
                    .frame(minWidth: 44, minHeight: 44)
            }
            .font(.caption)
            ScrollView(.horizontal) {
                Text(verbatim: block.content)
                    .font(.body.monospaced())
                    .textSelection(.enabled)
                    .fixedSize(horizontal: true, vertical: false)
            }
        }
        .padding(.horizontal, 10)
        .padding(.bottom, 10)
        .background(.quaternary, in: RoundedRectangle(cornerRadius: 8))
    }
}
