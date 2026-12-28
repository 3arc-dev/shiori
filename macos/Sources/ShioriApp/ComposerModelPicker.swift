import AppKit
import ShioriCore
import SwiftUI

private extension ProviderKind {
    var composerSymbol: String {
        switch self {
        case .codex: "terminal"
        case .pi: "p.circle"
        case .agy: "triangle"
        case .claude: "sun.max"
        case .cursor: "bolt.circle"
        }
    }
}

struct ComposerModelPicker: View {
    let store: AppStore
    let language: UILanguage
    enum Field { case provider, model, effort }
    let focusedField: Field?
    let openTrigger: Int
    let disabled: Bool
    @State private var presented = false
    @State private var tab: ProviderKind?
    @State private var query = ""
    @State private var highlight = ModelPickerHighlight()
    @State private var previousResponder: NSResponder?
    @State private var previousWindow: NSWindow?
    @State private var selected = false

    private struct Row: Identifiable {
        let provider: ProviderKind
        let model: ModelOption
        var id: String { provider.rawValue + ":" + model.id }
    }

    private func options(_ provider: ProviderKind) -> [ModelOption] {
        let current = provider == store.draftProvider ? store.draftModel : ""
        return providerUICapabilities(for: provider, selectedModelOrBase: current, catalog: store.modelCatalog).modelOptions
    }

    private var rows: [Row] {
        let all: [Row]
        if let tab {
            let models = options(tab)
            all = (models.isEmpty ? [ModelOption(id: "", label: UIString.defaultValue.text(language))] : models)
                .map { Row(provider: tab, model: $0) }
        } else {
            all = store.sentModels.compactMap { choice in
                guard store.sessionProviders.contains(choice.provider), let id = choice.model else { return nil }
                let available = options(choice.provider)
                guard let model = available.first(where: { $0.id == id }) ?? (available.isEmpty ? ModelOption(id: id, label: id) : nil)
                else { return nil }
                return Row(provider: choice.provider, model: model)
            }
        }
        let filter = query.trimmingCharacters(in: .whitespacesAndNewlines)
        return filter.isEmpty ? all : all.filter {
            [$0.provider.displayName, $0.model.id, $0.model.label].joined(separator: " ").localizedCaseInsensitiveContains(filter)
        }
    }

    private func open() {
        guard !disabled, !presented else { return }
        previousWindow = NSApp.keyWindow
        previousResponder = previousWindow?.firstResponder
        selected = false
        tab = nil
        query = ""
        highlight = ModelPickerHighlight()
        presented = true
    }

    var body: some View {
        let provider = store.activeEditorProvider
        let name = options(provider).first { $0.id == store.draftModel }?.label
            ?? (store.draftModel.isEmpty ? UIString.defaultValue.text(language) : store.draftModel)
        let effort = store.draftEffort?.label
        Button(action: open) {
            HStack(spacing: 5) {
                Image(systemName: provider.composerSymbol).accessibilityLabel(provider.displayName)
                    .overlay { fieldFocus(.provider) }
                Text(name).truncationMode(.middle)
                    .overlay { fieldFocus(.model) }
                if effort != nil || focusedField == .effort {
                    Text(effort ?? UIString.defaultValue.text(language)).foregroundStyle(.secondary).fixedSize()
                        .overlay { fieldFocus(.effort) }
                }
                if store.draftFast { Text("Fast").fixedSize() }
                Image(systemName: "chevron.down").font(.caption2)
            }
            .lineLimit(1)
            .padding(.vertical, 4)
            .padding(.horizontal, 5)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .help([provider.displayName, name, effort, store.draftFast ? "Fast" : nil].compactMap { $0 }.joined(separator: " · "))
        .onChange(of: openTrigger) { open() }
        .popover(isPresented: $presented, arrowEdge: .bottom) { chooser }
        .onChange(of: presented) { _, visible in
            guard !visible else { return }
            let window = previousWindow
            let responder = previousResponder
            previousWindow = nil
            previousResponder = nil
            DispatchQueue.main.async {
                guard store.pendingConfirmation == nil else { return }
                window?.makeKey()
                if selected { store.focusPromptTrigger += 1 }
                else if let responder { window?.makeFirstResponder(responder) }
            }
        }
    }

    private func fieldFocus(_ field: Field) -> some View {
        KeyboardFocusRing(focused: focusedField == field, surface: .controlBackgroundColor)
            .padding(-3)
    }

    private var chooser: some View {
        let items = rows
        let flat = items.map { ModelOption(id: $0.id, label: $0.model.label) }
        return VStack(spacing: 10) {
            Picker(UIString.provider.text(language), selection: $tab) {
                Text(UIString.contentRecentModels.text(language)).tag(ProviderKind?.none)
                ForEach(store.sessionProviders) { provider in
                    Text(provider.displayName).tag(Optional(provider))
                }
            }
            .pickerStyle(.segmented).labelsHidden()
            HStack {
                Image(systemName: "magnifyingglass")
                PopoverSearchField(text: $query, placeholder: UIString.contentFilterModels.text(language),
                    focusTrigger: 0,
                    onMoveDown: { highlight.move(delta: 1, in: flat, pointer: NSEvent.mouseLocation) },
                    onMoveUp: { highlight.move(delta: -1, in: flat, pointer: NSEvent.mouseLocation) },
                    onSubmit: {
                        if let row = items.first(where: { $0.id == highlight.highlightedId }) ?? items.first {
                            select(store.modelChoice(row.provider, row.model.id))
                        }
                    }, onCancel: { presented = false })
                    .frame(height: 22)
                Button { Task { await store.loadModels(refresh: true) } } label: {
                    Image(systemName: "arrow.clockwise")
                }
                .help(UIString.reloadModelsHelp.text(language))
                .disabled(store.isLoadingModels)
            }
            Divider()
            ScrollViewReader { proxy in
                ScrollView {
                    LazyVStack(spacing: 2) {
                        if items.isEmpty {
                            Text(tab == nil && query.isEmpty ? "Choose a provider to browse models." : UIString.contentNoMatchingModels.text(language))
                                .foregroundStyle(.secondary).padding()
                        }
                        ForEach(items) { row in option(row).id(row.id) }
                    }
                }
                .onChange(of: flat, initial: true) {
                    highlight.filter(flat, pointer: NSEvent.mouseLocation)
                }
                .onChange(of: highlight.scrollTarget) {
                    if let id = highlight.consumeScrollTarget() { proxy.scrollTo(id) }
                }
            }
        }
        .padding(12)
        .frame(width: 520, height: 400)
    }

    private func select(_ choice: LastModelSettings) {
        selected = true
        presented = false
        store.requestProviderChange(to: choice.provider, choice: choice)
    }

    private func option(_ row: Row) -> some View {
        let choice = store.modelChoice(row.provider, row.model.id)
        let caps = providerUICapabilities(for: row.provider, selectedModelOrBase: row.model.id, catalog: store.modelCatalog)
        let current = store.draftProvider == row.provider && store.draftModel == row.model.id
        return HStack(spacing: 6) {
            Button { select(choice) } label: {
                HStack {
                    Image(systemName: current ? "checkmark" : row.provider.composerSymbol).frame(width: 20)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(row.model.label).lineLimit(1).truncationMode(.middle)
                        Text([row.provider.displayName, choice.effort?.label, choice.fast ? "Fast" : nil]
                            .compactMap { $0 }.joined(separator: " · ")).font(.caption).foregroundStyle(.secondary)
                    }
                    Spacer(minLength: 2)
                    quota(row)
                }.contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            if !caps.availableEfforts.isEmpty || caps.supportsFast {
                Menu {
                    if caps.allowsUnspecifiedEffort && !caps.availableEfforts.isEmpty {
                        effortOption(nil, choice)
                    }
                    ForEach(caps.availableEfforts) { effort in effortOption(effort, choice) }
                    if caps.supportsFast {
                        Divider()
                        Toggle("Fast", isOn: Binding(get: { choice.fast }, set: { fast in
                            var updated = choice
                            updated.fast = fast
                            select(updated)
                        }))
                    }
                } label: {
                    Image(systemName: "chevron.right").frame(width: 22, height: 24)
                }
                .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize()
                .help(UIString.reasoningEffort.text(language))
            }
        }
        .padding(.horizontal, 6).padding(.vertical, 4)
        .background(highlight.highlightedId == row.id ? Color.accentColor.opacity(0.15) : .clear,
                    in: RoundedRectangle(cornerRadius: 6))
        .onHover { if $0 { highlight.hover(row.id, pointer: NSEvent.mouseLocation) } }
    }

    private func effortOption(_ effort: EffortLevel?, _ choice: LastModelSettings) -> some View {
        Button {
            var updated = choice
            updated.effort = effort
            select(updated)
        } label: {
            let title = effort?.label ?? UIString.defaultValue.text(language)
            if choice.effort == effort { Label(title, systemImage: "checkmark") } else { Text(title) }
        }
    }

    @ViewBuilder private func quota(_ row: Row) -> some View {
        if store.remoteDraft == nil, let tool = store.quotaTool(for: row.provider, model: row.model.id),
           !store.hiddenQuotaTools.contains(tool), let snapshot = store.quotaSnapshots[tool] {
            VStack(alignment: .trailing, spacing: 2) {
                ForEach(store.quotaRows(for: row.provider, model: row.model.id, snapshot: snapshot)) { window in
                    if let value = QuotaReading(row: window, now: .now).remaining {
                        let reset = window.reset.flatMap(parseISO8601Date).map { $0.formatted(date: .abbreviated, time: .shortened) }
                        Text([window.window, quotaRemainingPercentText(value), (reset ?? window.reset).map { "↻ " + $0 }]
                            .compactMap { $0 }.joined(separator: "  "))
                            .font(.caption).foregroundStyle(.secondary).monospacedDigit()
                    }
                }
            }.fixedSize()
        }
    }
}
