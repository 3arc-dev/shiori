import SwiftUI
import ShioriShared

struct NewThreadView: View {
    @EnvironmentObject private var store: AppStore
    @Environment(\.dismiss) private var dismiss
    @State private var projectID = ""
    @State private var prompt = ""
    @State private var provider: ProviderKind
    @State private var model: String
    @State private var loadingModels = true
    @State private var attachmentState = DraftAttachmentEditorState()
    @State private var creationError: String?

    init(provider: ProviderKind, model: String, recovery: AppStore.UnconfirmedCreation?) {
        if let recovery {
            let draft = recovery.draft
            _projectID = State(initialValue: recovery.projectID)
            _prompt = State(initialValue: draft.prompt)
            _provider = State(initialValue: draft.provider)
            _model = State(initialValue: draft.model ?? "")
            _attachmentState = State(initialValue: DraftAttachmentEditorState(newAttachments: draft.attachments ?? []))
        } else {
            _provider = State(initialValue: provider)
            _model = State(initialValue: model)
        }
    }

    private var modelOptions: [ModelOption] { store.models.options(for: provider, including: model) }
    private var selectedModel: String? {
        modelOptions.first { $0.id == model }?.id
    }

    var body: some View {
        let language = store.language
        let orderedModels = orderModelOptions(modelOptions, recentIds: store.recentModels(for: provider), query: "")
        NavigationStack {
            Form {
                Picker(UIString.judgeProject.text(language), selection: $projectID) {
                    Text(language == .japanese ? "プロジェクトを選択" : "Select a project").tag("")
                    ForEach(store.projects) { Text($0.name).tag($0.id) }
                }
                Picker(UIString.provider.text(language), selection: Binding(get: { provider }, set: { next in
                    provider = next
                    model = store.lastModel(for: next)
                    store.recordModelSelection(provider: next, model: model)
                })) {
                    ForEach(ProviderKind.allCases.filter { !$0.isDisabled }) { Text($0.displayName).tag($0) }
                }
                Picker(UIString.contentModel.text(language), selection: Binding(get: { selectedModel ?? "" }, set: { next in
                    model = next
                    store.recordModelSelection(provider: provider, model: next)
                })) {
                    Text(UIString.defaultValue.text(language)).tag("")
                    if !orderedModels.recent.isEmpty {
                        Section(UIString.contentRecentModels.text(language)) {
                            ForEach(orderedModels.recent) { Text($0.label).tag($0.id) }
                        }
                    }
                    ForEach(orderedModels.others) { Text($0.label).tag($0.id) }
                }
                if let error = store.modelLoadError {
                    Text(error).font(.footnote).foregroundStyle(.secondary)
                }
                TextField(language == .japanese ? "指示" : "Prompt", text: $prompt, axis: .vertical).lineLimit(4...10)
                Section(language == .japanese ? "画像の添付" : "Image Attachments") {
                    ImageAttachmentComposerView(
                        state: $attachmentState,
                        prompt: prompt,
                        provider: provider,
                        model: selectedModel,
                        existingAttachments: [],
                        disabled: store.busy || store.connection != .online
                    )
                }
                Section {
                    Button(UIString.saveDraft.text(language)) { create(send: false) }
                    Button(language == .japanese ? "保存して送信" : "Save and Send") { create(send: true) }
                }.disabled(projectID.isEmpty
                    || !attachmentState.canSend(prompt: prompt, existing: [])
                    || (loadingModels && !model.isEmpty && selectedModel == nil))
                if store.busy { ProgressView(language == .japanese ? "保存して送信中…" : "Saving and sending…") }
                if let creationError { Text(creationError).foregroundStyle(.secondary) }
            }
            .disabled(store.busy || store.connection != .online)
            .navigationTitle(UIString.newSession.text(language))
            .task {
                await store.loadModels()
                loadingModels = false
            }
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button(UIString.cancel.text(language)) { dismiss() }.disabled(store.busy) } }
            .interactiveDismissDisabled(store.busy)
        }
    }
    private func create(send: Bool) {
        guard !projectID.isEmpty, attachmentState.canSend(prompt: prompt, existing: []) else { return }
        Task {
            creationError = nil
            let draft = DraftPayload(prompt: prompt, provider: provider, model: selectedModel,
                                     attachments: attachmentState.draftAttachmentsForSave())
            if await store.create(projectID: projectID, draft: draft, send: send) {
                dismiss()
            } else {
                creationError = store.message
                store.message = nil
            }
        }
    }
}
