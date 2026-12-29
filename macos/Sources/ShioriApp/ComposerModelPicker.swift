import AppKit
import ShioriCore
import SwiftUI

private extension ProviderKind {
    var composerName: String {
        switch self {
        case .codex: "Codex"
        case .pi: "Pi"
        case .agy: "Antigravity"
        case .claude: "Claude Code"
        case .cursor: displayName
        }
    }
}

func composerQuotaReset(_ reset: Date, now: Date, language: UILanguage) -> String {
    let japanese = language.resolved() == .japanese
    let date = reset.formatted(.dateTime.month(.defaultDigits).day().hour().minute()
        .locale(Locale(identifier: japanese ? "ja_JP" : "en_US")))
    let remaining = quotaRemainingTimeText(until: reset, now: now, language: language)
    return japanese ? "\(date)（\(remaining)）" : "\(date) (\(remaining))"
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

    struct Row: Identifiable {
        let provider: ProviderKind
        let model: ModelOption
        var id: String { provider.rawValue + ":" + model.id }
    }

    private func options(_ provider: ProviderKind) -> [ModelOption] {
        let current = provider == store.draftProvider ? store.draftModel : ""
        return providerUICapabilities(for: provider, selectedModelOrBase: current, catalog: store.modelCatalog).modelOptions
    }

    func rows(tab: ProviderKind?, query: String) -> [Row] {
        let filter = query.trimmingCharacters(in: .whitespacesAndNewlines)
        var all: [Row]
        if let tab {
            let models = options(tab)
            all = (models.isEmpty ? [ModelOption(id: "", label: UIString.defaultValue.text(language))] : models)
                .map { Row(provider: tab, model: $0) }
        } else {
            let providers = store.sessionProviders
            let recent = store.sentModels
            let catalogs = Dictionary(uniqueKeysWithValues: providers.compactMap { provider -> (ProviderKind, [ModelOption])? in
                guard !filter.isEmpty || recent.contains(where: { $0.provider == provider }) else { return nil }
                return (provider, options(provider))
            })
            all = recent.compactMap { choice in
                guard let available = catalogs[choice.provider], let id = choice.model else { return nil }
                guard let model = available.first(where: { $0.id == id }) ?? (available.isEmpty ? ModelOption(id: id, label: id) : nil)
                else { return nil }
                return Row(provider: choice.provider, model: model)
            }
            if !filter.isEmpty {
                for provider in providers {
                    all += (catalogs[provider] ?? []).map { Row(provider: provider, model: $0) }
                }
            }
        }
        guard !filter.isEmpty else { return all }
        var seen = Set<String>()
        return all.filter { row in
            seen.insert(row.id).inserted && [row.provider.composerName, row.provider.displayName, row.model.id, row.model.label]
                .joined(separator: " ").localizedCaseInsensitiveContains(filter)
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
                Text(provider.composerName).fixedSize()
                    .overlay { fieldFocus(.provider) }
                Text(name).truncationMode(.middle)
                    .overlay { fieldFocus(.model) }
                if effort != nil || focusedField == .effort {
                    Text(effort ?? UIString.defaultValue.text(language)).foregroundStyle(.secondary).fixedSize()
                        .overlay { fieldFocus(.effort) }
                }
                if store.draftFast { Text(UIString.fast.text(language)).fixedSize() }
                Image(systemName: "chevron.down").font(.caption2)
            }
            .lineLimit(1)
            .padding(.vertical, 4)
            .padding(.horizontal, 5)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .help([provider.composerName, name, effort, store.draftFast ? UIString.fast.text(language) : nil].compactMap { $0 }.joined(separator: " · "))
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
        let items = rows(tab: tab, query: query)
        let flat = items.map { ModelOption(id: $0.id, label: $0.model.label) }
        return VStack(spacing: 10) {
            Picker(UIString.provider.text(language), selection: $tab) {
                Text(UIString.contentRecentModels.text(language)).tag(ProviderKind?.none)
                ForEach(store.sessionProviders) { provider in
                    Text(provider.composerName).tag(Optional(provider))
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
                            let showHint = tab == nil && query.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                            Text((showHint ? UIString.contentChooseProvider : .contentNoMatchingModels).text(language))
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
        .frame(width: 580, height: 400)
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
                    Image(systemName: "checkmark").opacity(current ? 1 : 0).frame(width: 14).accessibilityHidden(!current)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(row.model.label).lineLimit(1).truncationMode(.middle)
                        Text([row.provider.composerName, choice.effort?.label, choice.fast ? UIString.fast.text(language) : nil]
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
                        Toggle(UIString.fast.text(language), isOn: Binding(get: { choice.fast }, set: { fast in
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
            TimelineView(.everyMinute) { context in
                VStack(alignment: .trailing, spacing: 2) {
                    ForEach(store.quotaRows(for: row.provider, model: row.model.id, snapshot: snapshot)) { window in
                        if let value = QuotaReading(row: window, now: context.date).remaining {
                            let reset = window.reset.flatMap(parseISO8601Date).map {
                                composerQuotaReset($0, now: context.date, language: language)
                            } ?? window.reset
                            let period = quotaWindowName(window.window, language: language)
                            Text([period, quotaRemainingPercentText(value), reset.map { "↻ " + $0 }]
                                .compactMap { $0 }.joined(separator: "  "))
                                .font(.caption).foregroundStyle(.secondary).monospacedDigit()
                        }
                    }
                }.fixedSize()
            }
        }
    }
}
