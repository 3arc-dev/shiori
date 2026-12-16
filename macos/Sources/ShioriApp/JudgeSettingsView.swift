import Foundation
import ShioriShared
import SwiftUI

private let judgeDefaults: [String: JudgeJSON] = [
    "enabled": .bool(false), "preset": .string("session"), "baseURL": .string(""),
    "model": .string(""), "timeoutSeconds": .number(30), "minConfidence": .number(0.95),
    "exclusions": .array([]),
]

private let judgePresetURLs = [
    "opencodeGo": "https://opencode.ai/inference/go/v1",
    "openRouter": "https://openrouter.ai/api/v1",
]

struct JudgeDraft: Equatable {
    var settings: [String: JudgeJSON]

    var isWellFormed: Bool {
        func validFields(_ fields: [String: JudgeJSON]) -> Bool {
            for (key, value) in fields {
                switch key {
                case "enabled": if case .bool = value {} else { return false }
                case "preset", "baseURL", "model", "provider", "effort", "prompt", "consentProvider": if case .string = value {} else { return false }
                case "timeoutSeconds", "minConfidence": if case .number = value {} else { return false }
                case "exclusions":
                    guard case .array(let values) = value, values.allSatisfy({ if case .string = $0 { return true }; return false }) else { return false }
                default: break
                }
            }
            return true
        }
        guard validFields(settings) else { return false }
        if let value = settings["projects"] {
            guard case .object(let projects) = value else { return false }
            for value in projects.values {
                guard case .object(let fields) = value, validFields(fields) else { return false }
            }
        }
        for key in ["candidates", "evidence"] {
            if let value = settings[key] {
                guard case .array(let values) = value, values.allSatisfy({ if case .object = $0 { return true }; return false }) else { return false }
            }
        }
        return true
    }

    func overrides(_ id: String) -> [String: JudgeJSON] {
        guard case .object(let projects) = settings["projects"],
              case .object(let project) = projects[id] else { return [:] }
        return project
    }

    func effective(_ key: String, project: String) -> JudgeJSON {
        if key == "preset" || key == "baseURL" {
            var preset = settings["preset"] ?? judgeDefaults["preset"]!
            var url = settings["baseURL"] ?? judgeDefaults["baseURL"]!
            let globalPreset = preset, globalURL = url
            if !project.isEmpty {
                let fields = overrides(project)
                if let value = fields["preset"] { preset = value }
                if let value = fields["baseURL"] {
                    url = value
                    if value != globalURL {
                        let matchesPreset: Bool
                        if case .string(let name) = fields["preset"], let pinnedURL = judgePresetURLs[name] {
                            matchesPreset = value == .string(pinnedURL)
                        } else {
                            matchesPreset = false
                        }
                        if !matchesPreset { preset = .string("custom") }
                    }
                } else if fields["preset"] != nil && preset != globalPreset {
                    url = .string("")
                }
            }
            if case .string(let presetName) = preset, case .string("") = url,
               let pinnedURL = judgePresetURLs[presetName] { url = .string(pinnedURL) }
            return key == "preset" ? preset : url
        }
        if !project.isEmpty, let value = overrides(project)[key] {
            if key == "prompt", case .string(let global) = settings[key], case .string(let extra) = value {
                return .string([global, extra].filter { !$0.isEmpty }.joined(separator: "\n"))
            }
            return value
        }
        return settings[key] ?? judgeDefaults[key] ?? .null
    }

    mutating func selectPreset(_ preset: String, project: String) {
        let currentURL = effective("baseURL", project: project)
        set("preset", value: .string(preset), project: project)
        if preset == "session" {
            set("baseURL", value: .string(""), project: project)
        } else if project.isEmpty {
            set("baseURL", value: judgePresetURLs[preset].map(JudgeJSON.string) ?? currentURL, project: project)
        } else if preset == "custom" {
            set("baseURL", value: currentURL, project: project)
        } else {
            // The preset alone resolves to its pinned URL.
            set("baseURL", value: nil, project: project)
        }
    }

    mutating func editURL(_ url: String, project: String) {
        set("baseURL", value: .string(url), project: project)
        set("preset", value: .string("custom"), project: project)
    }

    mutating func set(_ key: String, value: JudgeJSON?, project: String) {
        if project.isEmpty { settings[key] = value; return }
        var projects: [String: JudgeJSON] = [:]
        if case .object(let existing) = settings["projects"] { projects = existing }
        var override = overrides(project)
        override[key] = value
        projects[project] = override.isEmpty ? nil : .object(override)
        settings["projects"] = .object(projects)
    }

    func destinationMatchesGlobal(project: String) -> Bool {
        effective("preset", project: project) == effective("preset", project: "") &&
        effective("baseURL", project: project) == effective("baseURL", project: "")
    }

    func string(_ key: String, project: String = "") -> String {
        if case .string(let value) = effective(key, project: project) { return value }
        return ""
    }

    var cleanedSettings: [String: JudgeJSON] {
        var result = self
        for scope in scopes {
            let fields = scope.isEmpty ? settings : overrides(scope)
            if case .array(let values) = fields["exclusions"] {
                result.set("exclusions", value: .array(values.filter { $0 != .string("") }), project: scope)
            }
        }
        return result.settings
    }

    var session: Bool { string("preset") == "session" }

    var scopes: Set<String> {
        guard case .object(let projects) = settings["projects"] else { return [""] }
        return Set(projects.keys).union([""])
    }

    func isEnabled(_ project: String) -> Bool {
        effective("enabled", project: project) == .bool(true)
    }

    func destination(_ project: String) -> String {
        string("preset", project: project) == "session"
            ? string("provider", project: project) : string("baseURL", project: project)
    }

    var destinations: Set<String> { Set(scopes.filter(isEnabled).map(destination)) }

    var hasProviderConsent: Bool {
        !session || (!string("provider").isEmpty && string("provider") == string("consentProvider"))
    }

    mutating func confirm() {
        if session { settings["consentProvider"] = settings["provider"] }
    }
}

@Observable
final class AutoApprovalForm {
    struct Command: Identifiable {
        let id = UUID()
        var exact: Bool
        var value: String
    }

    struct MCP: Identifiable {
        let id = UUID()
        var value: ApprovalSettings.MCPRule
    }

    var commands: [Command] = []
    var mcp: [MCP] = []
    var savedRules: ApprovalSettings?
    var draft = JudgeDraft(settings: [:])
    var saved = JudgeDraft(settings: [:])
    var keyConfigured = false
    var project = ""
    var error: String?
    var busy = false
    var didSave = false
    var result: AutoApprovalTestResult?
    var testCommand = ""
    var confirmed: Set<String> = []

    var rules: ApprovalSettings {
        ApprovalSettings(
            mcp: mcp.map(\.value),
            commands: commands.filter { !$0.exact }.map(\.value),
            exactCommands: savedRules?.exactCommands.map { _ in commands.filter(\.exact).map(\.value) }
        )
    }

    var changed: Bool { rules != savedRules || draft != saved }

    func loadRules(_ rules: ApprovalSettings) {
        mcp = rules.mcp.map { MCP(value: $0) }
        commands = (rules.exactCommands ?? []).map { Command(exact: true, value: $0) }
            + rules.commands.map { Command(exact: false, value: $0) }
        savedRules = rules
    }

    func apply(_ response: JudgeSettingsResponse) {
        saved = JudgeDraft(settings: response.settings)
        draft = saved
        keyConfigured = response.keyConfigured
        confirmed = saved.hasProviderConsent ? saved.destinations : []
    }

    func needsConsent(_ next: JudgeDraft) -> Bool {
        let destinations = next.destinations
        guard !destinations.isEmpty else { return false }
        return !next.hasProviderConsent || !destinations.isSubset(of: confirmed)
            || draft.scopes.union(next.scopes).contains { next.isEnabled($0) && !draft.isEnabled($0) }
    }
}

struct JudgeSettingsView: View {
    let store: AppStore
    let language: UILanguage
    @Bindable var form: AutoApprovalForm
    @State private var key = ""
    @State private var pending: JudgeDraft?
    @State private var afterConsent: Action?

    private enum Action { case save, test }
    private var draft: JudgeDraft { form.draft }
    private var project: String { form.project }
    private var availableJudgeProviders: [ProviderKind] {
        [.codex, .claude, .pi].filter { !$0.isDisabled }
    }
    private var provider: ProviderKind {
        let selected = ProviderKind(rawValue: draft.string("provider")) ?? ProviderKind.enabledDefault(store.draftProvider)
        if availableJudgeProviders.contains(selected) { return selected }
        return availableJudgeProviders.first ?? .codex
    }

    var body: some View {
        Group {
            if form.savedRules != nil {
                fixedRules
                judgeControls
                if !draft.session && project.isEmpty { credentialSection }
                testSection
                HStack {
                    Button(UIString.save.text(language)) { request(draft, action: .save) }
                        .disabled(!form.changed)
                    if form.busy { ProgressView().controlSize(.small) }
                    if form.didSave && !form.changed {
                        Text(UIString.saved.text(language)).foregroundStyle(.secondary)
                    }
                }
            } else if form.error == nil && store.fatalError == nil {
                ProgressView(UIString.loadingRules.text(language))
                    .task(id: store.isBooting) {
                        if !store.isBooting && !form.busy { await load() }
                    }
            }
            if let error = store.fatalError ?? form.error {
                Text(error).foregroundStyle(.red)
                if form.savedRules == nil {
                    Button(UIString.reload.text(language)) { Task { await load() } }
                }
            }
        }
        .disabled(form.busy || store.isBooting || store.fatalError != nil)
    }

    private var judgeControls: some View {
        judgeSection
        .onChange(of: form.rules) { form.result = nil }
        .onChange(of: form.draft) { form.result = nil }
        .onChange(of: project) { form.result = nil }
        .onChange(of: form.testCommand) { form.result = nil }
        .alert(UIString.judgeConfirmTitle.text(language),
               isPresented: Binding(get: { pending != nil }, set: { if !$0 { pending = nil } }),
               presenting: pending) { next in
            Button(UIString.judgeConfirm.text(language)) {
                var accepted = next
                accepted.confirm()
                form.confirmed = accepted.destinations
                form.draft = accepted
                if let action = afterConsent { perform(action) }
            }
            Button(UIString.cancel.text(language), role: .cancel) {}
        } message: { next in
            Text(UIString.judgeConsent.text(language) + "\n\n" + next.destinations.sorted().joined(separator: "\n"))
        }
    }

    @ViewBuilder private var fixedRules: some View {
        Section {
            DisclosureGroup("\(UIString.approvalRules.text(language)) (\(form.commands.count))") {
                ForEach($form.commands) { $row in
                    let id = row.id
                    HStack {
                        Picker(UIString.approvalRules.text(language), selection: $row.exact) {
                            if form.savedRules?.exactCommands != nil {
                                Text(UIString.approvalExact.text(language)).tag(true)
                            }
                            Text(UIString.approvalRegex.text(language)).tag(false)
                        }
                        .labelsHidden().frame(width: 94)
                        TextField((row.exact ? UIString.command : .regularExpression).text(language),
                                  text: $row.value, axis: .vertical)
                            .font(.system(.body, design: .monospaced))
                            .textFieldStyle(.roundedBorder)
                        removeButton(row.exact ? .removeExactRule : .removeShellRule) {
                            form.commands.removeAll { $0.id == id }
                        }
                    }
                }
                HStack {
                    if form.savedRules?.exactCommands != nil {
                        Button(UIString.addExactRule.text(language), systemImage: "plus") {
                            form.commands.append(.init(exact: true, value: ""))
                        }
                    }
                    Button(UIString.addShellRule.text(language), systemImage: "plus") {
                        form.commands.append(.init(exact: false, value: ""))
                    }
                }
            }
            DisclosureGroup("\(UIString.mcpCodex.text(language)) (\(form.mcp.count))") {
                ForEach($form.mcp) { $row in
                    let id = row.id
                    HStack {
                        TextField(UIString.serverName.text(language), text: $row.value.server)
                        TextField(UIString.toolName.text(language), text: $row.value.tool)
                        removeButton(.removeMCPRule) { form.mcp.removeAll { $0.id == id } }
                    }
                    .textFieldStyle(.roundedBorder)
                }
                Button(UIString.addMCPRule.text(language), systemImage: "plus") {
                    form.mcp.append(.init(value: .init(server: "", tool: "")))
                }
                Text(UIString.mcpRulesInfo.text(language)).font(.caption).foregroundStyle(.secondary)
            }
        } footer: {
            Text(UIString.shellRegexInfo.text(language))
        }
    }

    private func removeButton(_ label: UIString, action: @escaping () -> Void) -> some View {
        Button(role: .destructive, action: action) {
            Label(label.text(language), systemImage: "minus.circle").labelStyle(.iconOnly)
        }
        .buttonStyle(.borderless).help(label.text(language))
    }

    private var judgeSection: some View {
        Section {
            Picker(UIString.judgeProject.text(language), selection: $form.project) {
                Text(UIString.judgeGlobalSettings.text(language)).tag("")
                ForEach(store.projects) { item in Text("\(item.name) — \(item.cwd)").tag(item.id) }
            }
            overrideRow("enabled") {
                Toggle(UIString.judgeEnable.text(language), isOn: Binding(
                    get: { draft.isEnabled(project) },
                    set: { enabled in
                        var next = draft
                        next.set("enabled", value: .bool(enabled), project: project)
                        request(next)
                    }
                ))
            }
            if project.isEmpty {
                destinationPicker
                DisclosureGroup(UIString.judgeLimits.text(language)) {
                    TextField(UIString.judgeTimeout.text(language), value: number("timeoutSeconds"),
                              format: .number.precision(.fractionLength(0)))
                    TextField(UIString.judgeConfidence.text(language), value: number("minConfidence"), format: .number)
                }
            } else {
                LabeledContent(UIString.judgeEffectiveDestination.text(language),
                               value: "\(draft.destination(project)) — \(draft.string("model", project: project))")
                if !draft.destinationMatchesGlobal(project: project) {
                    Text(UIString.judgeNoInheritedKey.text(language)).font(.caption).foregroundStyle(.secondary)
                }
            }
            if draft.isEnabled(project), !form.needsConsent(draft) {
                Label(UIString.judgeConsented.text(language), systemImage: "checkmark.shield")
                    .font(.caption).foregroundStyle(.secondary)
            }
            TextField((project.isEmpty ? UIString.judgePrompt : .judgeAppend).text(language),
                      text: prompt, axis: .vertical)
                .lineLimit(2...6).textFieldStyle(.roundedBorder)
            overrideRow("exclusions") {
                TextField(UIString.judgeExclusions.text(language), text: exclusions, axis: .vertical)
                    .font(.system(.body, design: .monospaced))
                    .lineLimit(2...6).textFieldStyle(.roundedBorder)
            }
        } header: { Text(UIString.judgeTitle.text(language)) }
    }

    private func overrideRow<Content: View>(_ field: String, @ViewBuilder content: () -> Content) -> some View {
        let active = draft.overrides(project)[field] != nil
        return HStack {
            content().disabled(!project.isEmpty && !active)
            if !project.isEmpty {
                Toggle(UIString.judgeOverride.text(language), isOn: Binding(get: { active }, set: { enabled in
                    var next = draft
                    next.set(field, value: enabled ? draft.effective(field, project: "") : nil, project: project)
                    request(next)
                }))
                .toggleStyle(.checkbox).fixedSize()
            }
        }
    }

    private var prompt: Binding<String> {
        Binding(get: {
            if project.isEmpty { return draft.string("prompt") }
            if case .string(let value) = draft.overrides(project)["prompt"] { return value }
            return ""
        }, set: { text in
            form.draft.set("prompt", value: !project.isEmpty && text.isEmpty ? nil : .string(text), project: project)
        })
    }

    private var exclusions: Binding<String> {
        Binding(get: {
            guard case .array(let values) = draft.effective("exclusions", project: project) else { return "" }
            return values.compactMap { if case .string(let s) = $0 { return s }; return nil }.joined(separator: "\n")
        }, set: { text in
            let lines = text.components(separatedBy: "\n").map(JudgeJSON.string)
            form.draft.set("exclusions", value: .array(lines), project: project)
        })
    }

    private func number(_ field: String) -> Binding<Double> {
        Binding(get: {
            if case .number(let value) = draft.effective(field, project: "") { return value }
            return 0
        }, set: { form.draft.settings[field] = .number($0) })
    }

    @ViewBuilder private var destinationPicker: some View {
        Picker(UIString.judgePreset.text(language), selection: Binding(
            get: { draft.string("preset") },
            set: { preset in
                var next = draft
                next.selectPreset(preset, project: "")
                if next.session {
                    selectModel(&next, provider: provider, model: store.preferredModelId(for: provider))
                } else if draft.session {
                    for field in ["provider", "model", "effort", "consentProvider"] {
                        next.settings[field] = .string("")
                    }
                }
                request(next)
            }
        )) {
            Text(UIString.judgeSession.text(language)).tag("session")
            Text("OpenCode Go").tag("opencodeGo")
            Text("OpenRouter").tag("openRouter")
            Text(UIString.judgeCustom.text(language)).tag("custom")
        }
        if draft.session {
            sessionPicker
        } else {
            TextField(UIString.judgeBaseURL.text(language), text: Binding(
                get: { draft.string("baseURL") },
                set: { url in
                    form.draft.editURL(url, project: "")
                }
            ))
            TextField(UIString.judgeModelID.text(language), text: Binding(
                get: { draft.string("model") },
                set: { form.draft.settings["model"] = .string($0) }
            ))
        }
    }

    private var sessionPicker: some View {
        let selection = provider.embedsEffortInModel
            ? decomposeModelVariant(modelId: draft.string("model"), options: store.modelCatalog.options(for: provider))
            : (baseId: draft.string("model"), effort: EffortLevel(rawValue: draft.string("effort")))
        let caps = providerUICapabilities(for: provider, selectedModelOrBase: selection.baseId, catalog: store.modelCatalog)
        return HStack {
            if availableJudgeProviders.isEmpty {
                Text(UIString.contentNoModels.text(language))
                    .foregroundStyle(.secondary)
            } else {
                Picker(UIString.provider.text(language), selection: Binding(get: { provider }, set: { value in
                    var next = draft
                    selectModel(&next, provider: value, model: store.preferredModelId(for: value))
                    request(next)
                })) {
                    ForEach(availableJudgeProviders) { item in
                        Text(item.displayName).tag(item)
                    }
                }
                .labelsHidden().frame(width: 120)
                ModelPickerButton(
                    selection: .constant(selection.baseId),
                    options: caps.modelOptions,
                    recentIds: store.recentModels(for: provider),
                    isLoading: store.isLoadingModels,
                    disabled: false
                ) { model in
                    var next = draft
                    selectModel(&next, provider: provider, model: model)
                    request(next)
                }
                if !caps.availableEfforts.isEmpty {
                    Picker(UIString.reasoningEffort.text(language), selection: Binding(
                        get: { selection.effort },
                        set: { effort in
                            var next = draft
                            setModel(&next, provider: provider, model: selection.baseId, effort: effort)
                            request(next)
                        }
                    )) {
                        if caps.allowsUnspecifiedEffort {
                            Text(UIString.defaultValue.text(language)).tag(EffortLevel?.none)
                        }
                        ForEach(caps.availableEfforts) { level in
                            Text(level.label).tag(Optional(level))
                        }
                    }
                    .labelsHidden().frame(width: 110)
                }
            }
            Button(UIString.reloadModels.text(language), systemImage: "arrow.clockwise") {
                Task { await store.loadModels(refresh: true) }
            }
            .labelStyle(.iconOnly).buttonStyle(.borderless).disabled(store.isLoadingModels)
        }
    }

    private func selectModel(_ next: inout JudgeDraft, provider: ProviderKind, model: String) {
        let caps = providerUICapabilities(for: provider, selectedModelOrBase: model, catalog: store.modelCatalog)
        setModel(&next, provider: provider, model: model, effort: caps.defaultEffort)
    }

    private func setModel(_ next: inout JudgeDraft, provider: ProviderKind, model: String, effort: EffortLevel?) {
        let wire = store.modelCatalog.wireSettings(for: provider, model: model, effort: effort)
        next.settings["provider"] = .string(provider.rawValue)
        next.settings["model"] = .string(wire.model ?? "")
        next.settings["effort"] = .string(wire.effort?.rawValue ?? "")
        if !next.hasProviderConsent { next.settings["consentProvider"] = .string("") }
    }

    private var credentialSection: some View {
        Section {
            Text((form.keyConfigured ? UIString.judgeKeyConfigured : .judgeKeyMissing).text(language))
            SecureField(UIString.judgeNewKey.text(language), text: $key)
            HStack {
                Button(UIString.judgeReplaceKey.text(language)) { Task { await updateKey(clear: false) } }
                    .disabled(key.isEmpty)
                Button(UIString.judgeClearKey.text(language)) { Task { await updateKey(clear: true) } }
            }
            .disabled(form.saved != draft)
        } header: {
            Text(UIString.judgeCredential.text(language))
        } footer: {
            Text(UIString.judgeKeyInfo.text(language))
        }
    }

    private var testSection: some View {
        Section {
            HStack {
                TextField(UIString.command.text(language), text: $form.testCommand, axis: .vertical)
                    .font(.system(.body, design: .monospaced)).textFieldStyle(.roundedBorder)
                Button(UIString.judgeTest.text(language)) { request(draft, action: .test) }
                    .disabled(form.testCommand.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
            if let result = form.result {
                VStack(alignment: .leading) {
                    let outcome = result.allow ? UIString.judgeAllow : .judgeAsk
                    Text("\(outcome.text(language)) · \(result.durationMs) ms").bold()
                    if !result.summary.isEmpty { Text(verbatim: language.approvalMessage(result.summary)) }
                    Text(verbatim: language.approvalMessage(result.reason)).foregroundStyle(.secondary)
                }
                .textSelection(.enabled)
            }
        } footer: { Text(UIString.judgeTestInfo.text(language)) }
    }

    private func request(_ next: JudgeDraft, action: Action? = nil) {
        // Wait for a custom URL and model before asking for consent.
        if action == nil && !next.session && (next.string("baseURL").isEmpty || next.string("model").isEmpty) {
            form.draft = next
        } else if form.needsConsent(next) {
            afterConsent = action
            pending = next
        } else {
            form.draft = next
            if let action { perform(action) }
        }
    }

    private func perform(_ action: Action) {
        form.busy = true
        form.error = nil
        form.result = nil
        Task {
            defer { form.busy = false }
            do {
                let settings = draft.cleanedSettings
                switch action {
                case .save:
                    let rules = form.rules
                    let response = try await store.saveAutoApproval(
                        rules, previousExactCommands: form.savedRules?.exactCommands ?? [], judge: settings
                    )
                    form.savedRules = rules
                    form.apply(response)
                    form.didSave = true
                case .test:
                    form.result = try await store.testAutoApproval(
                        form.rules, judge: settings, projectID: project, command: form.testCommand
                    )
                }
            } catch { form.error = error.localizedDescription }
        }
    }

    private func load() async {
        form.busy = true
        form.error = nil
        defer { form.busy = false }
        do {
            let rules = try await store.loadApprovalSettings()
            let response = try await store.loadJudgeSettings()
            guard JudgeDraft(settings: response.settings).isWellFormed else {
                throw APIError.invalidResponse(UIString.judgeSettingsError.text(language))
            }
            form.loadRules(rules)
            form.apply(response)
            if draft.session && draft.string("provider").isEmpty {
                var initial = draft
                selectModel(&initial, provider: provider, model: store.preferredModelId(for: provider))
                form.draft = initial
                form.saved = initial
            }
        } catch { form.error = error.localizedDescription }
    }

    private func updateKey(clear: Bool) async {
        guard draft == form.saved else { return }
        let value = key
        key = ""
        form.busy = true
        form.error = nil
        defer { form.busy = false }
        do {
            let response = clear ? try await store.clearJudgeKey()
                : try await store.setJudgeKey(value, baseURL: draft.string("baseURL"), preset: draft.string("preset"))
            form.apply(response)
        } catch { form.error = error.localizedDescription }
    }
}
