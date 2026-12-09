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

    init(provider: ProviderKind, model: String) {
        _provider = State(initialValue: provider)
        _model = State(initialValue: model)
    }

    private var modelOptions: [ModelOption] { store.models.options(for: provider) }
    private var selectedModel: String? {
        modelOptions.first { $0.id == model }?.id
    }

    var body: some View {
        let orderedModels = orderModelOptions(modelOptions, recentIds: store.recentModels(for: provider), query: "")
        NavigationStack {
            Form {
                Picker("プロジェクト", selection: $projectID) {
                    Text("選択してください").tag("")
                    ForEach(store.projects) { Text($0.name).tag($0.id) }
                }
                Picker("プロバイダ", selection: Binding(get: { provider }, set: { next in
                    provider = next
                    model = store.lastModel(for: next)
                    store.recordModelSelection(provider: next, model: model)
                })) {
                    ForEach(ProviderKind.allCases.filter { !$0.isDisabled }) { Text($0.rawValue).tag($0) }
                }
                Picker("モデル", selection: Binding(get: { selectedModel ?? "" }, set: { next in
                    model = next
                    store.recordModelSelection(provider: provider, model: next)
                })) {
                    Text("既定").tag("")
                    if !orderedModels.recent.isEmpty {
                        Section("最近使ったモデル") {
                            ForEach(orderedModels.recent) { Text($0.label).tag($0.id) }
                        }
                    }
                    ForEach(orderedModels.others) { Text($0.label).tag($0.id) }
                }
                if let error = store.modelLoadError {
                    Text(error).font(.footnote).foregroundStyle(.secondary)
                }
                TextField("指示", text: $prompt, axis: .vertical).lineLimit(4...10)
                Section("画像添付") {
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
                    Button("下書き保存") { create(send: false) }
                    Button("保存して送信") { create(send: true) }
                }.disabled(projectID.isEmpty
                    || !attachmentState.canSend(prompt: prompt, existing: [])
                    || (loadingModels && !model.isEmpty && selectedModel == nil))
                if store.busy { ProgressView("保存・送信中") }
                if let creationError { Text(creationError).foregroundStyle(.secondary) }
            }
            .disabled(store.busy || store.connection != .online)
            .navigationTitle("新規スレッド")
            .task {
                await store.loadModels()
                loadingModels = false
            }
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("キャンセル") { dismiss() }.disabled(store.busy) } }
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
