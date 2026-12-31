import SwiftUI
import ShioriShared

struct SessionSettingsButton: View {
    let provider: ProviderKind
    @Binding var settings: SessionSettings
    @EnvironmentObject private var store: AppStore
    @State private var presented = false

    var body: some View {
        let language = store.language
        let label = settings.model.isEmpty ? UIString.defaultValue.text(language) : settings.model
        Button {
            presented = true
        } label: {
            Label([label, settings.effort?.label, settings.fast ? "Fast" : nil].compactMap { $0 }.joined(separator: " · "),
                  systemImage: "slider.horizontal.3")
                .lineLimit(1).font(.footnote)
        }
        .sheet(isPresented: $presented) {
            NavigationStack {
                Form {
                    controls
                    if let error = store.modelLoadError { Text(error).font(.footnote) }
                }
                .navigationTitle(UIString.contentModel.text(language))
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    Button(UIString.close.text(language)) { presented = false }
                }
                .task { await store.loadModels() }
            }
            .presentationDetents([.medium, .large])
        }
    }

    @ViewBuilder private var controls: some View {
        let language = store.language
        let selection = decomposeModelVariant(modelId: settings.model, options: store.models.options(for: provider))
        let model = provider.embedsEffortInModel ? selection.baseId : settings.model
        let effort = provider.embedsEffortInModel ? selection.effort : settings.effort
        let choices = providerUICapabilities(for: provider, selectedModelOrBase: model, catalog: store.models)
        Picker(UIString.contentModel.text(language), selection: Binding(get: { model }, set: { next in
            apply(model: next, effort: nil)
        })) {
            Text(UIString.defaultValue.text(language)).tag("")
            ForEach(choices.modelOptions) { Text($0.label).tag($0.id) }
        }
        if !choices.availableEfforts.isEmpty || effort != nil {
            Picker(UIString.contentEffort.text(language), selection: Binding(get: { effort }, set: { next in
                apply(model: model, effort: next)
            })) {
                if choices.allowsUnspecifiedEffort { Text(UIString.defaultValue.text(language)).tag(EffortLevel?.none) }
                if let effort, !choices.availableEfforts.contains(effort) { Text(effort.label).tag(Optional(effort)) }
                ForEach(choices.availableEfforts) { Text($0.label).tag(Optional($0)) }
            }
        }
        if choices.supportsFast { Toggle(UIString.fast.text(language), isOn: $settings.fast) }
    }

    private func apply(model: String, effort: EffortLevel?) {
        let wire = store.models.wireSettings(for: provider, model: model, effort: effort)
        settings = SessionSettings(model: wire.model ?? "", effort: wire.effort, fast: settings.fast)
    }
}
