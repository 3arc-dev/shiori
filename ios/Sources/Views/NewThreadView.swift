import SwiftUI
import ShioriShared

struct NewThreadView: View {
    @EnvironmentObject private var store: AppStore
    @Environment(\.dismiss) private var dismiss
    @State private var projectID = ""
    @State private var prompt = ""
    @State private var provider: ProviderKind
    @State private var settings: SessionSettings
    @State private var loadingModels = true
    @State private var attachmentState = DraftAttachmentEditorState()
    @State private var creationError: String?

    init(projectID: String, provider: ProviderKind, model: String, recovery: AppStore.UnconfirmedCreation?) {
        if let recovery {
            let draft = recovery.draft
            _projectID = State(initialValue: recovery.projectID)
            _prompt = State(initialValue: draft.prompt)
            _provider = State(initialValue: draft.provider)
            _settings = State(initialValue: SessionSettings(model: draft.model ?? "", effort: draft.effort, fast: false))
            _attachmentState = State(initialValue: DraftAttachmentEditorState(newAttachments: draft.attachments ?? []))
        } else {
            _provider = State(initialValue: provider)
            _projectID = State(initialValue: projectID)
            _settings = State(initialValue: SessionSettings(model: model, effort: nil, fast: false))
        }
    }

    private var selectedModel: String? {
        store.models.options(for: provider, including: settings.model).first { $0.id == settings.model }?.id
    }

    private var selectedSettings: SessionSettings {
        SessionSettings(model: selectedModel ?? "", effort: selectedModel == nil ? nil : settings.effort, fast: false)
    }

    var body: some View {
        let language = store.language
        NavigationStack {
            Form {
                Picker(UIString.judgeProject.text(language), selection: $projectID) {
                    Text(language == .japanese ? "プロジェクトを選択" : "Select a project").tag("")
                    ForEach(store.projects) { Text($0.name).tag($0.id) }
                }
                Picker(UIString.provider.text(language), selection: Binding(get: { provider }, set: { next in
                    provider = next
                    settings = SessionSettings(model: store.lastModel(for: next), effort: nil, fast: false)
                    store.recordModelSelection(provider: next, model: settings.model)
                })) {
                    ForEach(ProviderKind.allCases.filter { !$0.isDisabled }) { Text($0.displayName).tag($0) }
                }
                ModelEffortPickers(provider: provider, settings: Binding(get: { selectedSettings }, set: { next in
                    settings = next
                    store.recordModelSelection(provider: provider, model: next.model)
                }), recentIDs: store.recentModels(for: provider))
                if let error = store.modelLoadError {
                    Text(error).font(.footnote).foregroundStyle(.secondary)
                }
                TextField(language == .japanese ? "指示" : "Prompt", text: $prompt.continuingMarkdownLists, axis: .vertical).lineLimit(4...10)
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
                    || (loadingModels && !settings.model.isEmpty && selectedModel == nil))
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
                                     effort: selectedSettings.effort,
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
