import AppKit
import ShioriCore
import SwiftUI

struct ReviewPane: View {
    let cwd: String
    let file: FilePreviewTarget?
    @Binding var draft: ReviewDraft
    let language: UILanguage
    let canSubmit: Bool
    let onSubmit: (String) -> Bool
    let onClose: () -> Void

    private enum Scope: Hashable { case file, working, branch }
    @State private var scope: Scope = .working
    @State private var changes: ReviewChanges?
    @State private var branches: ReviewChanges.Branches?
    @State private var base = ""
    @State private var target = ""
    @State private var lines: [ReviewLine]?
    @State private var error: String?
    @State private var refresh = 0
    @State private var showComments = false
    @FocusState private var focused: UUID?
    @State private var anchor: UUID?
    @AppStorage("fontSize") private var fontSize: Double = 13
    @Environment(\.editorPalette) private var palette

    private var ja: Bool { language.resolved() == .japanese }

    var body: some View {
        VStack(spacing: 0) {
            header
            Divider()
            if showComments {
                ScrollView {
                    LazyVStack(spacing: 8) {
                        ForEach(draft.comments) { comment in
                            editor(comment)
                        }
                    }.padding(8)
                }
            } else if let error {
                Text(error).foregroundStyle(.secondary).padding()
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if let changes, !changes.paths.isEmpty {
                differences(changes).id(refresh)
            } else if let lines {
                if lines.isEmpty {
                    Text(ja ? "変更はありません" : "No changes")
                        .foregroundStyle(.secondary).frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    ScrollViewReader { reader in
                        ScrollView {
                            rows(lines, path: file?.url.path ?? "")
                        }.onAppear {
                            if let start = file?.lineRange?.lowerBound {
                                reader.scrollTo(start - 1, anchor: .center)
                            }
                        }
                    }
                }
            } else {
                ProgressView().controlSize(.small).frame(maxWidth: .infinity, maxHeight: .infinity)
            }
            Divider()
            footer
        }
        .background(Color(nsColor: palette?[0] ?? .textBackgroundColor))
        .onAppear { if file != nil { scope = .file } }
        .task(id: refresh) { await load() }
        .onChange(of: scope) { reload() }
    }

    private var header: some View {
        VStack(spacing: 8) {
            HStack {
                Label(ja ? "レビュー" : "Review", systemImage: "text.bubble")
                    .shioriFont(.callout, weight: .semibold)
                Spacer()
                Button { reload() } label: { Image(systemName: "arrow.clockwise") }
                    .help(ja ? "再読み込み" : "Refresh")
                Button(action: onClose) { Image(systemName: "xmark") }
                    .help(UIString.closePreview.text(language))
            }
            .buttonStyle(.borderless)
            Picker("", selection: $scope) {
                if file != nil { Text(ja ? "ファイル" : "File").tag(Scope.file) }
                Text(ja ? "未コミット" : "Uncommitted").tag(Scope.working)
                Text(ja ? "ブランチ" : "Branch").tag(Scope.branch)
            }.labelsHidden().pickerStyle(.segmented).controlSize(.small)
            if scope == .branch, let branches {
                branchPicker(ja ? "比較元" : "Base", selection: $base, refs: branches.refs, working: false)
                branchPicker(ja ? "比較先" : "Target", selection: $target, refs: branches.refs, working: true)
            } else if scope == .file, let file {
                fileHeader(file.url.path)
            }
        }
        .padding(10)
        .background(Color(nsColor: palette?[1] ?? .windowBackgroundColor))
    }

    private func branchPicker(_ title: String, selection: Binding<String>, refs: [String], working: Bool) -> some View {
        Picker(title, selection: Binding(get: { selection.wrappedValue }, set: {
            selection.wrappedValue = $0
            reload()
        })) {
            if working { Text(ja ? "作業ツリー" : "Working tree").tag("") }
            Text("HEAD").tag("HEAD")
            ForEach(refs, id: \.self) { ref in
                Text(verbatim: ReviewChanges.Branches.label(ref)).tag(ref)
            }
        }.controlSize(.small)
    }

    private func differences(_ changes: ReviewChanges) -> some View {
        ScrollViewReader { reader in
            VStack(spacing: 0) {
                let count = changes.paths.count
                let unit = ja ? "ファイル" : (count == 1 ? "file" : "files")
                Menu("\(count) \(unit)") {
                    ForEach(changes.paths, id: \.self) { path in
                        Button { reader.scrollTo(path, anchor: .top) } label: { Text(verbatim: path) }
                    }
                }.controlSize(.small).padding(6)
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        ForEach(changes.paths, id: \.self) { path in
                            ReviewPatch(changes: changes, path: path, ja: ja) { patch in
                                fileHeader(path, patch: patch)
                                rows(patch ?? [], path: path)
                            }
                        }
                    }
                }
            }
        }
    }

    private func fileHeader(_ path: String, patch: [ReviewLine]? = nil) -> some View {
        HStack(spacing: 6) {
            Text(verbatim: path).lineLimit(1).truncationMode(.middle).help(path)
                .frame(maxWidth: .infinity, alignment: .leading)
            if let patch {
                Text("+\(patch.count(where: \.isAddition))").foregroundStyle(.green)
                Text("−\(patch.count(where: \.isDeletion))").foregroundStyle(.red)
            }
            Button { addComment(nil, path: path) } label: { Image(systemName: "plus.bubble") }
                .buttonStyle(.borderless)
                .help(ja ? "ファイルにコメント" : "Comment on file")
        }
        .shioriFont(.caption, weight: .semibold).monospacedDigit()
        .padding(8)
        .background(Color(nsColor: palette?[1] ?? .windowBackgroundColor))
    }

    private func rows(_ lines: [ReviewLine], path: String) -> some View {
        LazyVStack(alignment: .leading, spacing: 0) {
            ForEach(draft.comments) { comment in
                if comment.path == path && comment.start == nil {
                    editor(comment)
                }
            }
            ForEach(lines) { line in
                let comments = draft.comments.filter {
                    $0.path == path && $0.start == (line.new ?? line.old) &&
                    $0.start != nil && $0.deleted == line.isDeletion
                }
                VStack(spacing: 0) {
                    row(line, path: path)
                    ForEach(comments) { comment in
                        editor(comment)
                    }
                }
            }
        }
    }

    private func row(_ line: ReviewLine, path: String) -> some View {
        let color: Color = line.isAddition ? .green : line.isDeletion ? .red : .clear
        let number = line.new ?? line.old
        let selected = (scope == .file && file?.lineRange?.contains(number ?? 0) == true) ||
            draft.comments.contains { note in
                guard let number, note.path == path, note.deleted == line.isDeletion,
                      let start = note.start, let end = note.end else { return false }
                return (start...end).contains(number)
            }
        return HStack(alignment: .firstTextBaseline, spacing: 6) {
            if let number {
                Button { addComment(line, path: path) } label: {
                    HStack(spacing: 4) {
                        Image(systemName: "plus.circle").font(.caption)
                        if scope != .file {
                            Text(line.old.map(String.init) ?? "").frame(minWidth: 30, alignment: .trailing)
                        }
                        Text(line.new.map(String.init) ?? "").frame(minWidth: 30, alignment: .trailing)
                    }
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(.secondary)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel((ja ? "コメント " : "Comment on line ") + String(number))
                .help(ja ? "クリックでコメント、Shift クリックで範囲を指定" : "Click to comment, Shift-click to extend")
                if scope != .file {
                    Text(line.isAddition ? "+" : line.isDeletion ? "−" : " ").foregroundStyle(color)
                }
            }
            Text(verbatim: line.text.isEmpty ? " " : line.text)
                .font(.system(size: shioriFontPointSize(.callout, fontSize: fontSize), design: .monospaced))
                .foregroundStyle(number == nil ? Color.secondary : Color.primary)
                .textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.horizontal, 6).padding(.vertical, 2)
        .background((number == nil ? Color.secondary : color).opacity(0.13))
        .overlay(alignment: .leading) {
            if selected { Rectangle().fill(Color.accentColor).frame(width: 3) }
        }
    }

    private func editor(_ note: ReviewComment) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack {
                Text(verbatim: note.location).lineLimit(1).truncationMode(.middle)
                    .shioriFont(.caption, weight: .semibold)
                Spacer()
                Button {
                    draft.comments.removeAll { $0.id == note.id }
                    if draft.comments.isEmpty { showComments = false }
                } label: { Image(systemName: "trash") }
                .buttonStyle(.borderless)
                .help(ja ? "コメントを削除" : "Delete comment")
            }
            TextField(ja ? "コメント" : "Comment", text: $draft[commentID: note.id], axis: .vertical)
                .lineLimit(1...8).focused($focused, equals: note.id)
        }
        .padding(8).background(Color.accentColor.opacity(0.09), in: RoundedRectangle(cornerRadius: 7))
        .padding(5)
    }

    private var footer: some View {
        HStack {
            Button { showComments.toggle() } label: {
                Label(showComments ? (ja ? "戻る" : "Back") : String(draft.comments.count),
                      systemImage: showComments ? "chevron.left" : "bubble.left.and.bubble.right")
            }
            .buttonStyle(.borderless).disabled(draft.comments.isEmpty)
            .help(ja ? "コメント一覧" : "All comments")
            Spacer()
            Button(ja ? "入力欄に追加" : "Add to prompt") {
                guard onSubmit(draft.feedback) else { return }
                draft = ReviewDraft()
                showComments = false
            }
            .buttonStyle(.borderedProminent).disabled(!canSubmit || draft.feedback.isEmpty)
        }.padding(10)
    }

    private func addComment(_ line: ReviewLine?, path: String) {
        if showComments { showComments = false }
        let number = line?.new ?? line?.old
        let deleted = line?.isDeletion == true
        if let number, NSEvent.modifierFlags.contains(.shift),
           let i = draft.comments.firstIndex(where: { $0.id == anchor && $0.path == path && $0.deleted == deleted }),
           let start = draft.comments[i].start {
            draft.comments[i].start = min(start, number)
            draft.comments[i].end = max(start, number)
            focused = anchor
            return
        }
        if let empty = draft.comments.first(where: {
            $0.path == path && $0.start == number && $0.deleted == deleted && $0.body.isEmpty
        }) {
            focused = empty.id
            anchor = empty.id
            return
        }
        let comment = ReviewComment(path: path, start: number, end: number, deleted: deleted)
        draft.comments.append(comment)
        anchor = comment.id
        focused = comment.id
    }

    private func reload() {
        changes = nil
        lines = nil
        error = nil
        anchor = nil
        showComments = false
        refresh += 1
    }

    private func load() async {
        do {
            if scope == .file, let file {
                let source = try await Task.detached { try ReviewLine.source(file) }.value
                if !Task.isCancelled { lines = source }
                return
            }
            var from: String?
            var to: String?
            if scope == .branch {
                let options = try await Task.detached { [cwd] in try ReviewChanges.branches(cwd: cwd) }.value
                guard !Task.isCancelled else { return }
                branches = options
                if base != "HEAD" && !options.refs.contains(base) { base = options.defaultBase }
                if target != "HEAD" && !options.refs.contains(target) { target = "" }
                from = base
                to = target.isEmpty ? nil : target
            }
            let result = try await Task.detached { [cwd, from, to] in
                try ReviewChanges.load(cwd: cwd, base: from, target: to)
            }.value
            guard !Task.isCancelled else { return }
            changes = result
            if result.paths.isEmpty { lines = [] }
        } catch {
            guard !Task.isCancelled else { return }
            if case ReviewChanges.Failure.tooLarge = error {
                self.error = ja ? "1 MiB を超えるため表示できません" : "Review exceeds the 1 MiB limit"
            } else {
                self.error = ja ? "ファイルまたは Git 差分を読み込めません" : "Cannot load the file or Git comparison"
            }
        }
    }
}

private struct ReviewPatch<Content: View>: View {
    let changes: ReviewChanges
    let path: String
    let ja: Bool
    @ViewBuilder let content: ([ReviewLine]?) -> Content
    @State private var lines: [ReviewLine]?
    @State private var error: String?

    var body: some View {
        VStack(spacing: 0) {
            content(lines)
            if let error {
                Text(error).foregroundStyle(.secondary).padding()
            } else if lines == nil {
                ProgressView().controlSize(.small).padding()
            }
        }
        .task {
            guard lines == nil, error == nil else { return }
            do {
                lines = try await Task.detached { [changes, path] in try changes.lines(for: path) }.value
            } catch ReviewChanges.Failure.tooLarge {
                error = ja ? "1 MiB を超えるため表示できません" : "Diff exceeds the 1 MiB limit"
            } catch {
                self.error = ja ? "差分を読み込めません" : "Cannot load diff"
            }
        }
    }
}
