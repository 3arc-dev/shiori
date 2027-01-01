import SwiftUI
import ShioriShared

struct ThreadDetailView: View {
    let route: AppStore.SessionRoute
    @EnvironmentObject private var store: AppStore
    @State private var prompt = ""
    @State private var draftSettings: SessionSettings?
    @State private var editGeneration: UInt64?
    @State private var editorThreadID: String?
    @State private var editorTurnID: String?
    @State private var edited = false
    @State private var submitting = false
    @State private var saving = false
    @State private var liveOwner: AppStore?
    @State private var ownerEditing: AppStore.OwnerPrompt?
    @State private var confirmingArchive = false
    @State private var editRevision = 0
    @State private var autosaveTask: Task<Void, Never>?
    @State private var attachmentState = DraftAttachmentEditorState()
    @State private var previewedFile: FileLinkTarget?

    var body: some View {
        let language = store.language
        Group {
            let previous = store.history.indices.contains(route.depth) ? store.history[route.depth] : nil
            if let detail = previous?.detail ?? store.details, detail.thread.id == route.id {
                ThreadConversationView(detail: detail, previous: previous,
                                       allowRewind: !saving && !submitting && !attachmentState.isProcessing && !hasAttachmentEdits) { previewedFile = $0 }
                .safeAreaInset(edge: .bottom) { bottom(detail) }
                .navigationTitle(detail.thread.title.isEmpty ? UIString.thread.text(language) : detail.thread.title)
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    if store.ownerRef == nil, detail.thread.rewindTurnId == nil, detail.executionBlock != "scope",
                       !detail.thread.readOnly, !detail.thread.isArchived, !detail.thread.status.isActive {
                        Button(UIString.archive.text(language), systemImage: "archivebox") { confirmingArchive = true }
                            .disabled(edited || saving || submitting || store.busy || store.connection != .online)
                    }
                    if !detail.thread.isArchived, !detail.thread.readOnly,
                       detail.thread.canStop == true, let turnID = detail.turns.last?.id {
                        Button(UIString.stop.text(language), role: .destructive) { Task { await store.stop(id: detail.thread.id, turnID: turnID) } }
                            .disabled(store.busy || store.connection != .online)
                    }
                }
                .confirmationDialog(language == .japanese ? "セッションをアーカイブ" : "Archive Session", isPresented: $confirmingArchive, titleVisibility: .visible) {
                    Button(UIString.archive.text(language), role: .destructive) {
                        submitting = true
                        Task {
                            defer { submitting = false }
                            await store.archive(id: detail.thread.id)
                        }
                    }
                } message: {
                    Text(language == .japanese ? "アーカイブしたセッションは接続先で設定した保存期間が過ぎると削除されます。" : "Archived sessions are deleted after the retention period set on your computer.")
                }
                .onAppear { if !edited || editorThreadID != detail.thread.id { restore(detail) } }
                .onChange(of: detail.thread.id) { restore(detail) }
                .onChange(of: detail.thread.rewindTurnId) {
                    autosaveTask?.cancel()
                    if !edited, !attachmentState.isProcessing, !hasAttachmentEdits { reset(detail) }
                }
                .onChange(of: detail.thread.draftGeneration) {
                    if !edited, !attachmentState.isProcessing, !hasAttachmentEdits,
                       detail.thread.draftGeneration == effectiveGeneration(detail) { reset(detail) }
                }
                .onChange(of: detail.turns.last?.id) {
                    if !edited, !attachmentState.isProcessing, !hasAttachmentEdits { reset(detail) }
                }
                .onChange(of: store.autosaveGenerations[detail.thread.id]) {
                    guard let local = store.localDrafts[detail.thread.id],
                          local.generation == store.autosaveGenerations[detail.thread.id],
                          local.revision == editRevision else { return }
                    editGeneration = local.generation
                    edited = local.dirty
                }
                .onChange(of: store.localDrafts[detail.thread.id]?.revision) {
                    // A send can finish after the editor was reopened.
                    if edited, store.localDrafts[detail.thread.id] == nil { clearSentDraft() }
                }
                .sheet(item: $liveOwner) { owner in
                    OwnerSessionView(store: owner)
                }
                .sheet(item: $previewedFile) { target in
                    MobileFilePreviewView(target: target, onFileLink: { previewedFile = $0 }) {
                        try await store.previewFile(threadID: detail.thread.id, path: target.url.path)
                    }
                }
            } else if let error = store.detailError {
                ContentUnavailableView { Label(language == .japanese ? "セッションの詳細を表示できませんでした" : "Could Not Display Session Details", systemImage: "exclamationmark.circle") }
                    description: { Text(store.message ?? error) }
                    actions: { Button(UIString.contentRefresh.text(language)) { Task { await store.refresh() } } }
            } else if let message = store.message {
                ContentUnavailableView { Label(language == .japanese ? "セッションの詳細" : "Session Details", systemImage: "bubble.left") }
                    description: { Text(message) }
                    actions: { Button(UIString.contentRefresh.text(language)) { Task { await store.refresh() } }.disabled(store.busy) }
            } else { ProgressView(language == .japanese ? "セッションの詳細を読み込み中…" : "Loading session details…") }
        }
    }
    private func effectiveGeneration(_ detail: MobileThreadDetails) -> UInt64? {
        guard let cached = store.localDrafts[detail.thread.id], cached.tailTurnID == detail.turns.last?.id,
              let saved = store.autosaveGenerations[detail.thread.id] else { return detail.thread.draftGeneration }
        return max(saved, detail.thread.draftGeneration ?? 0)
    }
    private func rememberEdit() {
        guard edited, let id = editorThreadID else { return }
        var attachments = attachmentState
        attachments.isProcessing = false
        let attachmentGeneration = store.localDrafts[id]?.attachmentGeneration
        store.localDrafts[id] = .init(prompt: prompt, generation: editGeneration, revision: editRevision, dirty: true,
                                     tailTurnID: editorTurnID, attachments: attachments, attachmentGeneration: attachmentGeneration, settings: draftSettings)
    }
    private func restore(_ detail: MobileThreadDetails) {
        if let local = store.localDrafts[detail.thread.id],
           local.dirty || (local.tailTurnID == detail.turns.last?.id && (local.generation ?? 0) > (detail.thread.draftGeneration ?? 0)) {
            editorThreadID = detail.thread.id
            editorTurnID = local.tailTurnID
            prompt = local.prompt
            draftSettings = local.settings
            editGeneration = local.tailTurnID == detail.turns.last?.id ? local.generation : nil
            editRevision = local.revision
            edited = local.dirty
            attachmentState = local.attachments
        } else { reset(detail) }
    }
    private func reset(_ detail: MobileThreadDetails) {
        autosaveTask?.cancel()
        editorThreadID = detail.thread.id
        editorTurnID = detail.turns.last?.id
        store.localDrafts[detail.thread.id] = nil
        prompt = detail.thread.rewindTurnId == nil ? (detail.draft?.prompt ?? "") : ""
        draftSettings = nil
        editGeneration = detail.thread.draftGeneration
        edited = false
        attachmentState.reset()
        store.autosaveError = nil
    }
    @ViewBuilder private func bottom(_ detail: MobileThreadDetails) -> some View {
        let language = store.language
        VStack(alignment: .leading) {
            if let owner = store.ownerDevice {
                Label(owner.origin.absoluteString + " · " + store.connection.label(language),
                      systemImage: "desktopcomputer").font(.caption).foregroundStyle(.secondary)
            }
            if submitting { ProgressView(language == .japanese ? "送信・保存中…" : "Sending and saving…") }
            if let message = store.message { Text(message).font(.footnote).foregroundStyle(.secondary).textSelection(.enabled) }
            if detail.deviceScope == "full", detail.executionBlock != "project", !detail.thread.readOnly,
               let edit = store.replacements[detail.thread.id], edit.session != store.ownerPrompt {
                Text("Unsent replacement · The owner’s session changed.").font(.footnote)
                Text(verbatim: edit.text).lineLimit(4).textSelection(.enabled)
                Button("Discard unsent replacement", role: .destructive) { store.replacements[detail.thread.id] = nil }
            }
            if detail.thread.readOnly {
                if let target = store.devices.owner(of: detail.thread), let ref = detail.thread.ref,
                   ref.canOpen(in: store.threads) {
                    Button {
                        do {
                            guard liveOwner == nil else { return }
                            liveOwner = try store.openOwner(target, ref: ref)
                        } catch { store.message = error.localizedDescription }
                    } label: {
                        Label(language == .japanese ? "所有マシンで開く · \(target.displayName)" : "Open on Owner · \(target.displayName)",
                              systemImage: "desktopcomputer")
                    }
                } else if detail.thread.ref?.canOpen(in: store.threads) != true || detail.thread.ownerMachineId == store.device?.machineID {
                    Text(language == .japanese ? "所有マシンを確認できません。" : "Could not verify the session owner.").font(.footnote)
                } else {
                    Text(language == .japanese ? "同期した履歴です。操作するには設定で所有マシンと直接ペアリングしてください。" : "Synced history. Pair directly with the owner in Settings to continue.")
                        .font(.footnote).foregroundStyle(.secondary)
                }
            } else if detail.thread.status == .waitingPermission {
                PermissionApprovalCard(
                    detail: detail,
                    connection: store.connection,
                    busy: store.busy,
                    onAnswer: { item, option in
                        await store.answer(
                            id: detail.thread.id,
                            turnID: item.turnID,
                            requestID: item.requestID,
                            optionID: option.optionId
                        )
                    },
                    onRefresh: {
                        _ = await store.refresh()
                    }
                )
                .disabled(detail.thread.canAnswerPermission == true && !store.hasCurrentPermissionDetail)
                if store.ownerRef != nil, detail.thread.canAnswerPermission == true, !store.hasCurrentPermissionDetail {
                    Text(language == .japanese ? "所有側の最新の承認状態を確認できません。" : "Could not verify the current approval on the owner.").font(.footnote)
                    Button(UIString.contentRefresh.text(language)) { Task { await store.refresh() } }.disabled(store.busy)
                }
            } else if detail.thread.rewindTurnId != nil {
                ReplacementComposer(detail: detail)
                    .disabled(store.busy || store.connection != .online)
            } else if store.ownerRef != nil {
                OwnerComposer(detail: detail, prompt: $store.ownerText, editing: $ownerEditing)
            } else if detail.thread.isArchived || detail.executionBlock == "scope" {
                Text(language == .japanese ? "読み取り専用" : "Read Only").font(.footnote).foregroundStyle(.secondary)
            } else if !detail.thread.status.isActive {
                if detail.draftIsTruncated {
                    Text(language == .japanese ? "全文を確認するには、パソコンでこの下書きを編集してください。" : "Edit this draft on your computer to see the full text.").font(.footnote)
                } else {
                    let existing = detail.draft?.attachments ?? []
                    let editorLocked = submitting || store.busy || store.connection != .online
                        || editGeneration == nil || editGeneration != effectiveGeneration(detail) || awaitingAttachmentMetadata(detail)
                    let submittingDisabled = editorLocked || saving || store.autosavingIDs.contains(detail.thread.id)
                    if store.canEditDraftSettings {
                        SessionSettingsButton(provider: detail.draft?.provider ?? detail.thread.provider,
                                              settings: Binding(get: { settings(detail) }, set: { value in
                            draftSettings = value
                            edited = true
                            editRevision += 1
                            rememberEdit()
                            scheduleAutosave(detail)
                        }))
                        .disabled(submittingDisabled)
                    }
                    ImageAttachmentComposerView(
                        state: $attachmentState,
                        prompt: prompt,
                        provider: detail.draft?.provider ?? detail.thread.provider,
                        model: settings(detail).model,
                        existingAttachments: existing,
                        disabled: submittingDisabled
                    ) {
                        edited = true
                        editRevision += 1
                        rememberEdit()
                        scheduleAutosave(detail)
                    }
                    if hasAttachmentEdits {
                        Text(language == .japanese ? "添付ファイルの変更を反映するには、下書きを保存するかメッセージを送信してください。" : "Save the draft or send the message to apply attachment changes.").font(.footnote).foregroundStyle(.secondary)
                    }
                    let input = Binding(get: { prompt }, set: { (value: String) in
                        guard !submitting else { return }
                        prompt = value
                        edited = true
                        editRevision += 1
                        rememberEdit()
                        scheduleAutosave(detail)
                    })
                    if store.queueDrafts[detail.thread.id] != nil {
                        Button(language == .japanese ? "未送信の入力を末尾に追加" : "Append Unsent Queue Text") {
                            input.wrappedValue = store.takeQueueDraft(id: detail.thread.id, appendingTo: prompt)
                        }.disabled(submitting || store.busy)
                    }
                    FollowUpField(detail: detail, prompt: input,
                                  canSuggest: !editorLocked && editorThreadID == detail.thread.id
                                      && editorTurnID == detail.turns.last?.id
                                      && !hasAttachmentEdits && !attachmentState.isProcessing)
                        .disabled(submitting)
                    if let error = store.autosaveError { Text(error).font(.footnote).foregroundStyle(.secondary) }
                    if editGeneration == nil || editGeneration != effectiveGeneration(detail) || awaitingAttachmentMetadata(detail) {
                        let discard = language == .japanese ? "変更を破棄して更新" : "Discard Changes and Refresh"
                        Button(edited ? discard : UIString.contentRefresh.text(language)) {
                            submitting = true
                            Task {
                                defer { submitting = false }
                                if await store.refresh(), let latest = store.details, latest.thread.id == detail.thread.id {
                                    reset(latest)
                                }
                            }
                        }.disabled(submitting || store.busy)
                    }
                    HStack {
                        Button(UIString.saveDraft.text(language)) { submit(detail, send: false) }
                            .disabled(submittingDisabled || !attachmentState.canSave(prompt: prompt, existing: existing, edited: edited))
                        Spacer()
                        Button(UIString.send.text(language)) { submit(detail, send: true) }.buttonStyle(.borderedProminent)
                            .disabled(submittingDisabled || !attachmentState.canSend(prompt: prompt, existing: existing))
                    }
                }
            }
            if store.ownerRef == nil, !detail.thread.readOnly, !detail.thread.isArchived, detail.thread.status == .running,
               detail.thread.executionOwner == "daemon", let turnID = detail.turns.last?.id {
                QueueComposer(threadID: detail.thread.id, turnID: turnID).id(detail.thread.id)
            }
        }.padding().frame(maxWidth: .infinity, alignment: .leading).background(.regularMaterial)
    }
    private var hasAttachmentEdits: Bool {
        !attachmentState.preserveExisting || !attachmentState.newAttachments.isEmpty
    }

    private func awaitingAttachmentMetadata(_ detail: MobileThreadDetails) -> Bool {
        guard let local = store.localDrafts[detail.thread.id], local.tailTurnID == detail.turns.last?.id,
              let expected = local.attachmentGeneration else { return false }
        return (detail.thread.draftGeneration ?? 0) < expected
    }

    private func settings(_ detail: MobileThreadDetails) -> SessionSettings {
        draftSettings ?? SessionSettings(model: detail.draft?.model ?? detail.thread.model ?? "",
                                         effort: detail.draft?.effort ?? detail.thread.effort,
                                         fast: detail.draft?.fast ?? detail.thread.fast ?? false)
    }

    private func scheduleAutosave(_ detail: MobileThreadDetails) {
        autosaveTask?.cancel()
        guard !saving, !hasAttachmentEdits, store.connection == .online, editGeneration != nil else { return }
        autosaveTask = Task {
            try? await Task.sleep(for: .milliseconds(500))
            guard !Task.isCancelled else { return }
            autosaveTask = nil
            await autosave(detail)
        }
    }

    private func autosave(_ detail: MobileThreadDetails) async {
        guard !saving, !submitting, !hasAttachmentEdits, !attachmentState.isProcessing, edited, store.connection == .online,
              let generation = editGeneration, let latest = store.details, latest.thread.id == detail.thread.id,
              latest.thread.rewindTurnId == nil, latest.executionBlock != "scope",
              editorTurnID == latest.turns.last?.id, generation == effectiveGeneration(latest), !awaitingAttachmentMetadata(latest),
              store.selectedID == detail.thread.id else { return }
        let revision = editRevision
        let draft = settings(detail).draft(prompt: prompt, provider: detail.draft?.provider ?? detail.thread.provider)
        saving = true
        let outcome = await store.autosave(id: detail.thread.id, draft: draft, generation: generation, revision: revision,
                                           preserveAttachments: latest.draft?.attachments?.isEmpty == false)
        saving = false
        guard store.selectedID == detail.thread.id, editorThreadID == detail.thread.id else { return }
        switch outcome {
        case .saved(let generation):
            editGeneration = generation
            edited = generation == nil || editRevision != revision
            if let generation, let latest = store.details, latest.thread.id == detail.thread.id {
                if let latestGeneration = latest.thread.draftGeneration, latestGeneration > generation {
                    if !edited { reset(latest) }
                } else if edited {
                    scheduleAutosave(latest)
                }
            }
        case .refreshRequired:
            editGeneration = nil
            rememberEdit()
        case .rejected, .sent:
            break
        }
    }

    private func clearSentDraft() {
        prompt = ""
        draftSettings = nil
        attachmentState.reset()
        editGeneration = 0
        edited = false
    }

    private func submit(_ detail: MobileThreadDetails, send: Bool) {
        autosaveTask?.cancel()
        guard !submitting, !saving, !awaitingAttachmentMetadata(detail), let generation = editGeneration else { return }
        let draft = settings(detail).draft(prompt: prompt, provider: detail.draft?.provider ?? detail.thread.provider,
                                           attachments: attachmentState.draftAttachmentsForSave())
        let preserveAttachments = attachmentState.preserveExisting && detail.draft?.attachments?.isEmpty == false
        let changedAttachments = hasAttachmentEdits
        submitting = true
        Task {
            defer { submitting = false }
            let outcome = await store.save(id: detail.thread.id, draft: draft, generation: generation, send: send, preserveAttachments: preserveAttachments)
            guard store.selectedID == detail.thread.id else { return }
            switch outcome {
            case .sent:
                if store.localDrafts[detail.thread.id] == nil { clearSentDraft() }
            case .saved(let savedGeneration):
                if let savedGeneration {
                    attachmentState.markSaved()
                    store.autosaveGenerations[detail.thread.id] = savedGeneration
                    store.localDrafts[detail.thread.id] = .init(prompt: prompt, generation: savedGeneration, revision: editRevision,
                                                               dirty: false, tailTurnID: editorTurnID,
                                                               attachmentGeneration: changedAttachments ? savedGeneration : nil, settings: draftSettings)
                }
                editGeneration = savedGeneration
                edited = savedGeneration == nil
                if let savedGeneration, let latest = store.details,
                   let latestGeneration = latest.thread.draftGeneration, latestGeneration > savedGeneration {
                    reset(latest)
                }
            case .rejected:
                break
            case .refreshRequired:
                editGeneration = nil
            }
        }
    }
}

private struct OwnerSessionView: View {
    @ObservedObject var store: AppStore
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var phase
    @State private var confirmDiscard = false

    var body: some View {
        NavigationStack {
            if let ref = store.ownerRef {
                ThreadDetailView(route: .init(id: ref.threadId, depth: 0))
                    .environmentObject(store)
                    .toolbar {
                        ToolbarItem(placement: .cancellationAction) {
                            Button(UIString.close.text(store.language)) {
                                if store.ownerText.isEmpty && store.replacements.isEmpty { dismiss() }
                                else { confirmDiscard = true }
                            }
                            .disabled(store.busy)
                            .confirmationDialog(store.language == .japanese ? "入力を破棄しますか？" : "Discard unsent input?",
                                                isPresented: $confirmDiscard, titleVisibility: .visible) {
                                Button(store.language == .japanese ? "破棄" : "Discard", role: .destructive) { dismiss() }
                            }
                        }
                    }
            }
        }
        .interactiveDismissDisabled(store.busy || !store.ownerText.isEmpty || !store.replacements.isEmpty)
        .onChange(of: phase, initial: true) { store.setActive(phase == .active) }
        .onDisappear { store.closeOwner() }
    }
}

struct MarkdownPromptField: View {
    let title: String
    @Binding var text: String
    var prompt: Text?
    @State private var editor = ActiveEditor()

    // iOS 17 lacks TextSelection. Read the active multiline field's selection at edit time.
    private final class ActiveEditor {
        weak var view: UITextView?
    }

    var body: some View {
        if #available(iOS 18, *) {
            SelectionField(title: title, text: $text, prompt: prompt)
        } else {
            TextField(title, text: Binding(get: { text }, set: { value in
                guard value.utf8.count == text.utf8.count + 1,
                      let view = editor.view, view.isFirstResponder,
                      view.selectedRange.length == 0 else {
                    text = continuingMarkdownList(from: text, to: value)
                    return
                }
                let offset = view.selectedRange.location - (view.text == value ? 1 : 0)
                let caret = markdownCaret(in: text, utf16Offset: offset)
                text = continuingMarkdownList(from: text, to: value, caret: caret)
            }), prompt: prompt, axis: .vertical)
            .onReceive(NotificationCenter.default.publisher(for: UITextView.textDidBeginEditingNotification)) {
                editor.view = $0.object as? UITextView
            }
        }
    }

    @available(iOS 18, *)
    private struct SelectionField: View {
        let title: String
        @Binding var text: String
        let prompt: Text?
        @State private var selection: TextSelection?

        var body: some View {
            TextField(title, text: Binding(get: { text }, set: { value in
                if case let .selection(range) = selection?.indices {
                    guard range.isEmpty else { text = value; return }
                    text = continuingMarkdownList(from: text, to: value, caret: range.lowerBound)
                } else {
                    text = continuingMarkdownList(from: text, to: value)
                }
            }), selection: $selection, prompt: prompt, axis: .vertical)
        }
    }
}

func markdownCaret(in text: String, utf16Offset: Int) -> String.Index? {
    guard utf16Offset >= 0, utf16Offset <= text.utf16.count else { return nil }
    return String.Index(utf16Offset: utf16Offset, in: text)
}

func continuingMarkdownList(from old: String, to new: String, caret: String.Index? = nil) -> String {
    guard new.utf8.count == old.utf8.count + 1 else { return new }
    let prefix: String
    if let caret, caret <= old.endIndex {
        prefix = String(old[..<caret])
        guard new.hasPrefix(prefix) else { return new }
    } else {
        prefix = old.commonPrefix(with: new, options: .literal)
    }
    let inserted = new.dropFirst(prefix.count)
    guard inserted.first == "\n", inserted.dropFirst() == old.dropFirst(prefix.count) else { return new }

    let start = prefix.lastIndex(of: "\n").map { prefix.index(after: $0) } ?? prefix.startIndex
    let line = prefix[start...]
    guard let match = line.prefixMatch(of: #/^([ \t]*)([-*+]|[0-9]{1,9}[.)])([ \t]+)/#) else { return new }
    let (_, indent, marker, spacing) = match.output
    if match.range.upperBound == line.endIndex, inserted.dropFirst().first?.isNewline ?? true {
        return String(prefix[..<start]) + inserted.dropFirst()
    }
    let next = Int(marker.dropLast()).map { String($0 + 1) + marker.suffix(1) } ?? String(marker)
    return prefix + "\n" + indent + next + spacing + inserted.dropFirst()
}

private struct FollowUpField: View {
    @EnvironmentObject private var store: AppStore
    let detail: MobileThreadDetails
    @Binding var prompt: String
    let canSuggest: Bool
    @State private var suggestion = PromptSuggestion()
    @FocusState private var focused: Bool

    private var target: PromptSuggestion.Target? {
        let thread = detail.thread
        guard canSuggest, prompt.isEmpty, store.connection == .online, store.selectedID == thread.id,
              detail.deviceScope == "execute" || detail.deviceScope == "full",
              (detail.executionBlock ?? "").isEmpty, store.queueDrafts[thread.id] == nil,
              detail.draft?.attachments?.isEmpty != false, detail.turns.last?.id == thread.turns.last?.id
        else { return nil }
        return PromptSuggestion.Target(thread)
    }

    var body: some View {
        let target = self.target
        let text = suggestion.visible(for: target)
        let title = store.language == .japanese ? "追加の指示" : "Follow-up prompt"
        MarkdownPromptField(title: title, text: $prompt, prompt: Text(text == nil ? title : ""))
            .textFieldStyle(.roundedBorder)
            .lineLimit(2...5)
            .focused($focused)
            .overlay(alignment: .topLeading) {
                if let text {
                    Button {
                        guard prompt.isEmpty, self.target == target, suggestion.visible(for: target) == text else { return }
                        suggestion.dismiss()
                        prompt = text
                        focused = true
                    } label: {
                        HStack(spacing: 4) {
                            Text(verbatim: text).lineLimit(1)
                            Image(systemName: "arrow.up.left")
                        }
                        .foregroundStyle(.secondary)
                        .padding(8)
                    }
                    .buttonStyle(.plain)
                }
            }
            // SwiftUI can defer the binding update while the keyboard has marked text.
            .onReceive(NotificationCenter.default.publisher(for: UITextView.textDidChangeNotification)) { event in
                if focused, let editor = event.object as? UITextView, editor.markedTextRange != nil {
                    suggestion.dismiss()
                }
            }
            .task(id: target) { await store.loadSuggestion(suggestion, for: target) }
    }
}

private struct OwnerComposer: View {
    let detail: MobileThreadDetails
    @EnvironmentObject private var store: AppStore
    @Binding var prompt: String
    @Binding var editing: AppStore.OwnerPrompt?
    @State private var choice: SessionSettings?

    private func summary(_ value: AppStore.OwnerPrompt) -> String {
        let action = value.queue ? (store.language == .japanese ? "キューに追加" : "Queue") : UIString.send.text(store.language)
        let mode = value.mode?.rawValue ?? UIString.defaultValue.text(store.language)
        return "\(action) · \(value.provider.displayName) · \(mode)"
    }

    var body: some View {
        let japanese = store.language == .japanese
        let current = store.ownerPrompt
        if store.connection != .online {
            Text(store.connection.guidance(store.language)).font(.footnote)
        }
        if let current {
            if current.canChangeModel {
                SessionSettingsButton(provider: current.provider, settings: Binding(get: { choice ?? current.settings }, set: {
                    if editing == nil { editing = current }
                    choice = $0
                }))
                .disabled(store.busy || store.connection != .online)
            }
            FollowUpField(detail: detail, prompt: Binding(get: { prompt }, set: {
                if prompt.isEmpty && choice == nil { editing = current }
                prompt = $0
            }), canSuggest: !store.busy && !current.queue && current.turnID == detail.turns.last?.id)
            .disabled(store.busy)
            if !prompt.isEmpty || choice != nil, let editing, editing != current {
                Text(summary(editing) + " → " + summary(current)).font(.footnote)
                if editing.turnID != current.turnID || editing.generation != current.generation {
                    Text(japanese ? "所有側のターンまたは下書きが変わりました。" : "The owner’s turn or draft changed.").font(.footnote)
                }
                Button(japanese ? "変更を確認して入力を引き継ぐ" : "Review Changes and Keep Input") { self.editing = current; choice = nil }
            } else {
                HStack {
                    Text(japanese ? "所有側の下書きは保持されます。" : "The owner’s draft is preserved.")
                        .font(.footnote).foregroundStyle(.secondary)
                    Spacer()
                    Button(current.queue ? (japanese ? "キューに追加" : "Queue") : UIString.send.text(store.language)) {
                        Task {
                            if await store.submitOwnerPrompt(current, text: prompt, settings: choice) {
                                prompt = ""
                                editing = nil
                                choice = nil
                            }
                        }
                    }
                    .buttonStyle(.borderedProminent)
                    .disabled(store.busy || store.connection != .online || prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
        } else {
            let reason = detail.executionBlock == "project"
                ? (japanese ? "所有マシンでプロジェクトの実行を許可してください。" : "Allow this project on the owner to send messages.")
                : (japanese ? "読み取り専用" : "Read Only")
            Text(reason).font(.footnote).foregroundStyle(.secondary)
        }
    }
}

private struct ReplacementComposer: View {
    let detail: MobileThreadDetails
    @EnvironmentObject private var store: AppStore
    @State private var undo: AppStore.OwnerPrompt?

    var body: some View {
        let id = detail.thread.id
        let language = store.language
        if let action = store.rewindAction, action.ref.threadId == id, action.rewindID != nil {
            Button(UIString.undoRewind.text(language), systemImage: "arrow.uturn.forward") { undo = action }
                .confirmationDialog(UIString.undoRewind.text(language),
                                    isPresented: Binding(get: { undo != nil }, set: { if !$0 { undo = nil } }),
                                    presenting: undo) { expected in
                    Button(UIString.undoRewind.text(language), role: .destructive) {
                        Task { await store.changeRewind(expected, target: nil) }
                    }
                } message: { _ in
                    Text("Discard the replacement and restore the original session and draft?")
                }
            if detail.draftIsTruncated {
                Text("Edit this long replacement on the owner to see the full text.").font(.footnote)
            } else if let current = store.ownerPrompt, current == action, let draft = detail.draft,
                      store.replacements[id] == nil || store.replacements[id]?.session == current {
                let edit = Binding(get: {
                    store.replacements[id] ?? AppStore.ReplacementEdit(session: current, text: draft.prompt, settings: current.settings)
                }, set: { store.replacements[id] = $0 })
                if current.canChangeModel {
                    SessionSettingsButton(provider: current.provider, settings: edit.settings)
                }
                TurnAttachmentsSummaryView(attachments: draft.attachments)
                MarkdownPromptField(title: "Replacement prompt", text: edit.text)
                    .textFieldStyle(.roundedBorder).lineLimit(2...5)
                Button("Send replacement") {
                    let value = edit.wrappedValue
                    Task {
                        _ = await store.submitOwnerPrompt(current, text: value.text,
                                                          settings: current.canChangeModel ? value.settings : nil)
                    }
                }
                .buttonStyle(.borderedProminent)
                .disabled(edit.wrappedValue.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        } else {
            Text("Read Only").font(.footnote)
        }
    }
}
