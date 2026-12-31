import ApprovalPrompts
import Foundation
import ShioriShared
import SwiftUI

private let judgeDefaults: [String: JudgeJSON] = [
    "enabled": .bool(false), "preset": .string("session"), "baseURL": .string(""),
    "model": .string(""), "timeoutSeconds": .number(30), "dangerThreshold": .number(50),
    "exclusions": .array([]),
]

private let judgePresetURLs = [
    "opencodeGo": "https://opencode.ai/inference/go/v1",
    "openRouter": "https://openrouter.ai/api/v1",
]

struct JudgeDraft: Equatable {
    var settings: [String: JudgeJSON]

    static func validThreshold(_ value: JudgeJSON) -> Bool {
        guard case .number(let number) = value else { return false }
        return (0...100).contains(number) && number.rounded() == number
    }

    var isWellFormed: Bool {
        func validFields(_ fields: [String: JudgeJSON]) -> Bool {
            for (key, value) in fields {
                switch key {
                case "enabled", "suggestNext": if case .bool = value {} else { return false }
                case "preset", "baseURL", "model", "provider", "effort", "prompt", "consentProvider", "suggestConsentProvider", "assistantProvider", "assistantModel", "assistantEffort": if case .string = value {} else { return false }
                case "timeoutSeconds": if case .number = value {} else { return false }
                case "dangerThreshold":
                    guard Self.validThreshold(value) else { return false }
                case "exclusions", "patterns":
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
            for field in ["exclusions", "patterns"] {
                if case .array(let values) = fields[field] {
                    result.set(field, value: .array(values.filter { $0 != .string("") }), project: scope)
                }
            }
        }
        return result.settings
    }

    var session: Bool { string("preset") == "session" }

    var suggests: Bool { settings["suggestNext"] == .bool(true) }
    var providerKey: String { session ? "provider" : "assistantProvider" }
    var modelKey: String { session ? "model" : "assistantModel" }
    var effortKey: String { session ? "effort" : "assistantEffort" }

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
    private var globalPatterns = "" { didSet { error = nil } }
    var savedRules: ApprovalSettings?
    var draft = JudgeDraft(settings: [:]) { didSet { error = nil } }
    var saved = JudgeDraft(settings: [:])
    private var hasStoredProvider = false
    var keyConfigured = false
    var project = ""
    var error: String?
    var busy = false
    var saveState = SettingsSaveState.idle
    var result: AutoApprovalTestResult?
    var testCommand = ""
    var confirmed: Set<String> = []

    var patternText: String {
        get {
            if project.isEmpty { return globalPatterns }
            guard case .array(let values) = draft.overrides(project)["patterns"] else { return "" }
            return values.compactMap { if case .string(let s) = $0 { return s }; return nil }.joined(separator: "\n")
        }
        set {
            if project.isEmpty {
                globalPatterns = newValue
            } else {
                let lines = newValue.components(separatedBy: "\n").map(JudgeJSON.string)
                draft.set("patterns", value: newValue.isEmpty ? nil : .array(lines), project: project)
            }
        }
    }

    static func lines(_ text: String) -> [String] {
        text.split(separator: "\n").map(String.init)
    }

    var effectivePatterns: [String] {
        Self.lines(globalPatterns) + (project.isEmpty ? [] : Self.lines(patternText))
    }

    func addPatterns(_ text: String) {
        var existing = Set(effectivePatterns)
        let additions = Self.lines(text).filter { existing.insert($0).inserted }
        patternText = (Self.lines(patternText) + additions).joined(separator: "\n")
    }

    var rules: ApprovalSettings {
        ApprovalSettings(mcp: [], commands: [], exactCommands: [],
                         patterns: Self.lines(globalPatterns), previousPatterns: savedRules?.patterns ?? [])
    }

    var changed: Bool { rules.patterns != savedRules?.patterns || draft != saved }

    func loadRules(_ rules: ApprovalSettings) {
        globalPatterns = (rules.patterns ?? []).joined(separator: "\n")
        savedRules = rules
    }

    private func withSessionDefaults(_ response: JudgeSettingsResponse) -> JudgeDraft {
        var value = JudgeDraft(settings: response.settings)
        if value.session, value.string("provider").isEmpty, saved.session, !saved.string("provider").isEmpty {
            for key in ["provider", "model", "effort"] { value.settings[key] = saved.settings[key] }
        }
        return value
    }

    func apply(_ response: JudgeSettingsResponse) {
        hasStoredProvider = !JudgeDraft(settings: response.settings).string("provider").isEmpty
        saved = withSessionDefaults(response)
        draft = saved
        keyConfigured = response.keyConfigured
        confirmed = saved.hasProviderConsent ? saved.destinations : []
    }

    private static func mergeRules<T: Equatable>(_ old: [T], _ local: [T], into current: [T]) -> [T] {
        if current == old { return local }
        return current.filter { !old.contains($0) || local.contains($0) }
            + local.filter { !old.contains($0) && !current.contains($0) }
    }

    private func mergedPatch(_ patch: [String: JudgeJSON], edited: JudgeDraft,
                             latest: JudgeDraft) throws -> [String: JudgeJSON] {
        let assistantFields = ["suggestNext", "suggestConsentProvider", saved.providerKey, saved.modelKey, saved.effortKey]
        if patch["preset"] != nil || assistantFields.contains(where: { patch[$0] != nil }) {
            guard saved.session == latest.session,
                  !assistantFields.contains(where: { saved.settings[$0] != latest.settings[$0] }) else {
                throw APIError.invalidResponse("The assistant destination changed. Reopen settings and confirm the new selection.")
            }
        }
        var result = latest
        func items(_ value: JudgeJSON?) -> [JudgeJSON] {
            if case .array(let items) = value { return items }
            return []
        }
        for id in saved.scopes.union(edited.scopes) {
            let before = id.isEmpty ? saved.settings : saved.overrides(id)
            let after = id.isEmpty ? patch : edited.overrides(id)
            let current = id.isEmpty ? latest.settings : latest.overrides(id)
            let keys = id.isEmpty ? Set(after.keys) : Set(before.keys).union(after.keys)
            for key in keys where key != "projects" && (id.isEmpty || before[key] != after[key]) {
                var value = after[key]
                if key == "patterns" || key == "exclusions" {
                    let merged = Self.mergeRules(items(before[key]), items(value), into: items(current[key]))
                    // An explicit empty exclusion list disables inheritance.
                    value = merged.isEmpty && (key == "patterns" || value == nil) ? nil : .array(merged)
                }
                result.set(key, value: value, project: id)
            }
        }
        for id in result.scopes.union(edited.scopes).union(saved.scopes) {
            let enabling = edited.isEnabled(id) && !saved.isEnabled(id)
            let changingDestination = edited.destination(id) != saved.destination(id)
                || result.destination(id) != latest.destination(id)
            let changingSelection = ["model", "effort"].contains { key in
                edited.effective(key, project: id) != saved.effective(key, project: id)
                    || result.effective(key, project: id) != latest.effective(key, project: id)
            }
            guard enabling || changingDestination || changingSelection else { continue }
            if (changingDestination && result.isEnabled(id) && !edited.isEnabled(id))
                || result.destination(id) != edited.destination(id)
                || (latest.destination(id) != saved.destination(id) && latest.destination(id) != edited.destination(id)) {
                throw APIError.invalidResponse("The approval destination changed. Reopen settings and confirm the new destination.")
            }
        }
        return result.settings.filter { patch[$0.key] != nil }
    }

    @MainActor
    func save(using store: AppStore) async throws {
        guard var baseline = savedRules else { return }
        let original = saved.cleanedSettings
        let edited = JudgeDraft(settings: draft.cleanedSettings)
        for scope in edited.scopes {
            let before = scope.isEmpty ? original : saved.overrides(scope)
            let after = scope.isEmpty ? edited.settings : edited.overrides(scope)
            if after["timeoutSeconds"] != before["timeoutSeconds"],
               case .number(let seconds) = after["timeoutSeconds"],
               !(1...30).contains(seconds) || seconds.rounded() != seconds {
                throw APIError.invalidResponse("Timeout must be a whole number between 1 and 30 seconds.")
            }
            if let threshold = after["dangerThreshold"], !JudgeDraft.validThreshold(threshold) {
                throw APIError.invalidResponse("Danger threshold must be a whole number between 0 and 100.")
            }
        }
        var patch = edited.settings.filter { original[$0.key] != $0.value }
        // A UI default provider is absent from the diff until the selection is persisted.
        let selectionChanged = patch["model"] != nil || patch["effort"] != nil
        if edited.session, patch["consentProvider"] != nil || patch["suggestConsentProvider"] != nil || (!hasStoredProvider && selectionChanged) {
            for key in ["provider", "model", "effort"] { patch[key] = edited.settings[key] }
        }
        var next = rules
        let rulesChanged = next.patterns != baseline.patterns
        let needsLatest = selectionChanged || !Set(patch.keys).isDisjoint(with: [
            "suggestNext", "suggestConsentProvider", "assistantProvider", "assistantModel", "assistantEffort",
            "projects", "exclusions", "enabled", "consentProvider", "provider", "preset", "baseURL",
        ])
        for attempt in 0...1 {
            var revision: String?
            var changes = patch
            if needsLatest {
                let response = try await store.loadJudgeSettings()
                revision = response.revision
                changes = try mergedPatch(patch, edited: edited, latest: withSessionDefaults(response))
            }
            do {
                if !rulesChanged {
                    if patch.isEmpty { draft = saved }
                    else { apply(try await store.saveJudgeSettings(changes, expectedRevision: revision)) }
                } else {
                    let previous = baseline.exactCommands ?? []
                    if patch.isEmpty {
                        try await store.saveApprovalSettings(next, previousExactCommands: previous)
                        draft = saved
                    } else {
                        apply(try await store.saveAutoApproval(next, previousExactCommands: previous,
                                                               judge: changes, expectedRevision: revision))
                    }
                    loadRules(next)
                }
                return
            } catch let error as APIError where attempt == 0 && (error.isConflict ||
                error.localizedDescription == "Approval rules have changed. Reopen settings" ||
                error.localizedDescription == "Exact-match rules have changed. Reopen settings") {
                guard rulesChanged else { continue }
                let latest = try await store.loadApprovalSettings()
                guard let current = latest.patterns else { throw error }
                next.patterns = Self.mergeRules(baseline.patterns ?? [], next.patterns ?? [], into: current)
                next.previousPatterns = current
                baseline = latest
                savedRules = latest
                globalPatterns = (next.patterns ?? []).joined(separator: "\n")
            }
        }
    }

    func togglingSuggestions(_ enabled: Bool) -> JudgeDraft {
        var next = draft
        next.settings["suggestNext"] = enabled == saved.suggests ? saved.settings["suggestNext"] : .bool(enabled)
        if !enabled { next.settings["suggestConsentProvider"] = saved.settings["suggestConsentProvider"] }
        return next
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
    var assistantOnly = false
    var openAssistant: () -> Void = {}
    @State private var key = ""
    @State private var keySave = SettingsSaveState.idle
    @State private var pending: JudgeDraft?
    @State private var afterConsent: Action?

    private enum Action { case save, test }
    private var draft: JudgeDraft { form.draft }
    private var project: String { form.project }
    private var availableJudgeProviders: [ProviderKind] {
        [.codex, .claude, .pi].filter { !$0.isDisabled }
    }
    private var provider: ProviderKind {
        let selected = ProviderKind(rawValue: draft.string(draft.providerKey)) ?? ProviderKind.enabledDefault(store.draftProvider)
        if availableJudgeProviders.contains(selected) { return selected }
        return availableJudgeProviders.first ?? .codex
    }

    var body: some View {
        Group {
            if form.savedRules != nil {
                if !assistantOnly { fixedRules }
                judgeControls
                if !assistantOnly {
                    if !draft.session && project.isEmpty { credentialSection }
                    testSection
                }
                HStack {
                    SettingsSaveRow(language: language, state: $form.saveState, changed: form.changed) {
                        request(draft, action: .save)
                    }
                    if form.busy && form.saveState != .saving { ProgressView().controlSize(.small) }
                }
            } else if form.error == nil && store.fatalError == nil {
                ProgressView(UIString.loadingRules.text(language))
                    .task(id: store.isBooting) {
                        if !store.isBooting && !form.busy { await load() }
                    }
            }
            if let error = store.fatalError ?? form.error {
                Text(language.approvalMessage(error)).foregroundStyle(.red)
                if form.savedRules == nil {
                    Button(UIString.reload.text(language)) { Task { await load() } }
                }
            }
        }
        .disabled(form.busy || store.isBooting || store.fatalError != nil)
    }

    private var judgeControls: some View {
        Group {
            if assistantOnly {
                Section { sessionPicker }
                Section {
                    Toggle(UIString.suggestNext.text(language), isOn: Binding(get: { draft.suggests }, set: { enabled in
                        request(form.togglingSuggestions(enabled))
                    }))
                    .disabled(!draft.suggests && (draft.string(draft.modelKey).isEmpty || availableJudgeProviders.isEmpty))
                    Text(UIString.suggestionHelp.text(language)).font(.caption).foregroundStyle(.secondary)
                    if draft.session {
                        LabeledContent(UIString.autoApproval.text(language)) {
                            Image(systemName: draft.isEnabled("") ? "checkmark.circle" : "minus.circle")
                        }
                    }
                }
            } else { judgeSection }
        }
        .onChange(of: form.rules) { form.result = nil }
        .onChange(of: form.draft) { form.result = nil }
        .onChange(of: project) { form.result = nil }
        .onChange(of: [draft.string("baseURL"), draft.string("preset")]) {
            key = ""
            keySave = .idle
        }
        .onChange(of: form.testCommand) { form.result = nil }
        .alert(pending.map { needsSuggestionsConsent($0) && !form.needsConsent($0) } == true ? UIString.suggestNext.text(language) : UIString.judgeConfirmTitle.text(language),
               isPresented: Binding(get: { pending != nil }, set: { if !$0 { pending = nil } }),
               presenting: pending) { next in
            Button(UIString.judgeConfirm.text(language)) {
                var accepted = next
                if form.needsConsent(next) {
                    accepted.confirm()
                    form.confirmed = accepted.destinations
                }
                if needsSuggestionsConsent(next) {
                    accepted.settings["suggestConsentProvider"] = .string(next.string(next.providerKey))
                }
                form.draft = accepted
                if let action = afterConsent { perform(action) }
            }
            Button(UIString.cancel.text(language), role: .cancel) {}
        } message: { next in
            Text(consentMessage(next))
        }
    }

    private func needsSuggestionsConsent(_ next: JudgeDraft) -> Bool {
        next.suggests && (!draft.suggests || next.string(next.providerKey) != next.string("suggestConsentProvider"))
    }

    private func consentMessage(_ next: JudgeDraft) -> String {
        var messages: [String] = []
        if form.needsConsent(next) {
            messages.append(UIString.judgeConsent.text(language) + "\n" + next.destinations.sorted().joined(separator: "\n"))
        }
        if needsSuggestionsConsent(next) {
            messages.append(UIString.suggestionConsent.text(language) + "\n" + next.string(next.providerKey))
        }
        return messages.joined(separator: "\n\n")
    }

    private var assistantSummary: some View {
        LabeledContent(UIString.assistantModel.text(language)) {
            Button(action: openAssistant) {
                Text(provider.displayName + " / " + draft.string("model") + " ›")
            }.buttonStyle(.link)
        }
    }

    private var fixedRules: some View {
        Section {
            Picker(UIString.judgeProject.text(language), selection: $form.project) {
                Text(UIString.judgeGlobalSettings.text(language)).tag("")
                ForEach(store.projects) { item in Text("\(item.name) — \(item.cwd)").tag(item.id) }
            }
            multilineEditor(project.isEmpty ? .approvalRules : .approvalProjectRules, text: $form.patternText, height: 110)
            overrideRow("exclusions") {
                multilineEditor(.judgeExclusions, text: exclusions, height: 64)
            }
            DisclosureGroup(UIString.approvalRuleHelp.text(language)) {
                Text(UIString.approvalRulesInfo.text(language))
                    .font(.callout).foregroundStyle(.secondary)
                Text(verbatim: """
                    shell git status
                    shell cat 'meeting notes[.]txt'
                    mcp shiori read_session [{]"session":"#:[0-9]+"[}]
                    tool Read [{]"file_path":"/docs/[a-zA-Z0-9_-]+[.]md"[}]
                    """)
                    .font(.system(.callout, design: .monospaced)).textSelection(.enabled)
            }
            DisclosureGroup(UIString.approvalHistory.text(language)) {
                ApprovalHistoryView(store: store, language: language, form: form)
            }
        }
    }

    private func multilineEditor(_ label: UIString, text: Binding<String>, height: CGFloat) -> some View {
        VStack(alignment: .leading) {
            Text(label.text(language))
            TextEditor(text: text)
                .font(.system(.body, design: .monospaced))
                .frame(height: height)
                .border(.separator)
                .accessibilityLabel(label.text(language))
        }
    }

    private var judgeSection: some View {
        Section {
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
                }
            } else {
                LabeledContent(UIString.judgeEffectiveDestination.text(language),
                               value: "\(draft.destination(project)) — \(draft.string("model", project: project))")
                if !draft.destinationMatchesGlobal(project: project) {
                    Text(UIString.judgeNoInheritedKey.text(language)).font(.caption).foregroundStyle(.secondary)
                }
            }
            overrideRow("dangerThreshold") {
                let threshold = number("dangerThreshold")
                VStack(alignment: .leading) {
                    HStack {
                        Text(UIString.judgeDangerThreshold.text(language))
                        Slider(value: threshold, in: 0...100, step: 1)
                            .accessibilityLabel(UIString.judgeDangerThreshold.text(language))
                            .accessibilityValue(String(Int(threshold.wrappedValue)))
                        Text(String(Int(threshold.wrappedValue))).monospacedDigit()
                    }
                    Text(language.resolved() == .japanese
                         ? "モデルが判定した危険度が閾値未満なら自動承認し、閾値以上なら手動承認を求めます。"
                         : "Model scores below the threshold are auto-approved. Scores at or above it require manual approval.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            if draft.isEnabled(project), !form.needsConsent(draft) {
                Label(UIString.judgeConsented.text(language), systemImage: "checkmark.shield")
                    .font(.caption).foregroundStyle(.secondary)
            }
            let session = draft.string("preset", project: project) == "session"
            let ja = language.resolved() == .japanese
            DisclosureGroup(ja ? "デフォルトプロンプト" : "Default prompt") {
                Text(verbatim: ApprovalPrompts.template(session: session, japanese: ja))
                    .font(.callout).textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            if session {
                Text(ja ? "{{notes}} に全体、プロジェクトの順で追加指示を挿入し、{{operation}} に審査対象の JSON を挿入します。"
                        : "Global instructions come first, followed by project instructions at {{notes}}. {{operation}} contains the request JSON.")
                    .font(.caption).foregroundStyle(.secondary)
            } else {
                Text(ja ? "HTTP 判定では操作 JSON を別のメッセージで送り、追加指示は送りません。"
                        : "HTTP reviewers receive operation JSON separately. Additional instructions are not sent.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            multilineEditor(project.isEmpty ? .judgePrompt : .judgeAppend, text: prompt, height: 110)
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
            if case .number(let value) = draft.effective(field, project: project) { return value }
            return 0
        }, set: { form.draft.set(field, value: .number($0), project: project) })
    }

    @ViewBuilder private var destinationPicker: some View {
        Picker(UIString.judgePreset.text(language), selection: Binding(
            get: { draft.string("preset") },
            set: { preset in
                var next = draft
                next.selectPreset(preset, project: "")
                if next.session && !draft.session && draft.string(draft.providerKey).isEmpty {
                    selectModel(&next, provider: provider, model: store.preferredModelId(for: provider))
                } else if next.session != draft.session {
                    next.settings[next.providerKey] = .string(draft.string(draft.providerKey))
                    next.settings[next.modelKey] = .string(draft.string(draft.modelKey))
                    next.settings[next.effortKey] = .string(draft.string(draft.effortKey))
                }
                if !next.session && draft.session {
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
            assistantSummary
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
            ? decomposeModelVariant(modelId: draft.string(draft.modelKey), options: store.modelCatalog.options(for: provider))
            : (baseId: draft.string(draft.modelKey), effort: EffortLevel(rawValue: draft.string(draft.effortKey)))
        let caps = providerUICapabilities(for: provider, selectedModelOrBase: selection.baseId, catalog: store.modelCatalog)
        return Group {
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
                LabeledContent(UIString.judgeModel.text(language)) {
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
                }
            }
            Button(UIString.reloadModels.text(language), systemImage: "arrow.clockwise") {
                Task { await store.loadModels(refresh: true) }
            }
            .disabled(store.isLoadingModels)
        }
    }

    private func selectModel(_ next: inout JudgeDraft, provider: ProviderKind, model: String) {
        let caps = providerUICapabilities(for: provider, selectedModelOrBase: model, catalog: store.modelCatalog)
        setModel(&next, provider: provider, model: model, effort: caps.defaultEffort)
    }

    private func setModel(_ next: inout JudgeDraft, provider: ProviderKind, model: String, effort: EffortLevel?) {
        let wire = store.modelCatalog.wireSettings(for: provider, model: model, effort: effort)
        next.settings[next.providerKey] = .string(provider.rawValue)
        next.settings[next.modelKey] = .string(wire.model ?? "")
        next.settings[next.effortKey] = .string(wire.effort?.rawValue ?? "")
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
                    .disabled(!key.isEmpty)
                if let label = keySave.label(changed: !key.isEmpty) {
                    Text(label.text(language))
                        .foregroundStyle(keySave == .failed ? Color.red : Color.secondary)
                }
            }
            .disabled(form.saved != draft)
            .onChange(of: key) {
                if keySave == .failed { form.error = nil }
                keySave.draftChanged(!key.isEmpty)
            }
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
            if project.isEmpty {
                Text(language.resolved() == .japanese
                     ? "プロジェクト未選択のため、作業範囲を不明とした仮の判定です。"
                     : "Hypothetical preview with unknown directory scope. Select a project to use its settings.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            if let result = form.result {
                VStack(alignment: .leading) {
                    let outcome = result.allow ? UIString.judgeAllow : .judgeAsk
                    Text("\(outcome.text(language)) · \(language.approvalRoute(result.route)) · \(result.durationMs) ms").bold()
                    if let score = result.score { Text(verbatim: language.approvalInsight(score)) }
                    if !result.summary.isEmpty { Text(verbatim: language.approvalMessage(result.summary)) }
                    Text(verbatim: language.approvalMessage(result.reason)).foregroundStyle(.secondary)
                }
                .textSelection(.enabled)
            }
        } footer: { Text(UIString.judgeTestInfo.text(language)) }
    }

    private func request(_ next: JudgeDraft, action: Action? = nil) {
        // Wait for a custom URL and model before asking for consent.
        if action == nil && !needsSuggestionsConsent(next) && !next.session && (next.string("baseURL").isEmpty || next.string("model").isEmpty) {
            form.draft = next
        } else if form.needsConsent(next) || needsSuggestionsConsent(next) {
            afterConsent = action
            pending = next
        } else {
            form.draft = next
            if let action { perform(action) }
        }
    }

    private func perform(_ action: Action) {
        if action == .save { form.saveState = .saving }
        form.busy = true
        form.error = nil
        form.result = nil
        Task {
            defer { form.busy = false }
            do {
                switch action {
                case .save:
                    let previous = form.saved
                    try await form.save(using: store)
                    if previous.suggests != form.saved.suggests ||
                        previous.string(previous.providerKey) != form.saved.string(form.saved.providerKey) ||
                        previous.string(previous.modelKey) != form.saved.string(form.saved.modelKey) ||
                        previous.string(previous.effortKey) != form.saved.string(form.saved.effortKey) {
                        store.suggestionSettingsRevision += 1
                    }
                    form.saveState = .saved
                case .test:
                    form.result = try await store.testAutoApproval(
                        form.rules, judge: draft.cleanedSettings, projectID: project, command: form.testCommand
                    )
                }
            } catch {
                if action == .save { form.saveState = .failed }
                form.error = error.localizedDescription
            }
        }
    }

    private func load() async {
        form.busy = true
        form.error = nil
        defer { form.busy = false }
        do {
            let rules = try await store.loadApprovalSettings()
            let response = try await store.loadJudgeSettings()
            guard rules.patterns != nil, JudgeDraft(settings: response.settings).isWellFormed else {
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
        keySave = .saving
        form.busy = true
        form.error = nil
        defer { form.busy = false }
        do {
            let response = clear ? try await store.clearJudgeKey()
                : try await store.setJudgeKey(value, baseURL: draft.string("baseURL"), preset: draft.string("preset"))
            form.apply(response)
            key = ""
            keySave = .saved
        } catch {
            keySave = .failed
            form.error = error.localizedDescription
        }
    }
}

struct ApprovalRuleSelection {
    private(set) var ids = Set<String>()
    var text = ""

    static func canSelect(_ entry: ApprovalHistoryEntry) -> Bool {
        entry.source == "manual" && entry.outcome == "allowed" && !entry.suggestions.isEmpty
    }

    mutating func append(_ entries: [ApprovalHistoryEntry], excluding matchedIds: [String] = [], existing: [String] = []) {
        let matched = Set(matchedIds)
        var lines = AutoApprovalForm.lines(text)
        var seen = Set(existing + lines)
        for entry in entries where Self.canSelect(entry) && !matched.contains(entry.id) {
            guard ids.insert(entry.id).inserted else { continue }
            lines += entry.suggestions.filter { seen.insert($0).inserted }
        }
        text = lines.joined(separator: "\n")
    }
}

private struct ApprovalHistoryView: View {
    let store: AppStore
    let language: UILanguage
    let form: AutoApprovalForm

    @State private var entries: [ApprovalHistoryEntry] = []
    @State private var selection = ApprovalRuleSelection()
    @State private var organizing = false
    @State private var original: [String]?
    @State private var organizeMessage: UIString?
    @State private var checked: (patterns: [String], result: ApprovalMatches)?

    private var matches: ApprovalMatches? {
        checked?.patterns == preview ? checked?.result : nil
    }
    @State private var loadError: String?
    @State private var matchError: String?
    @State private var loading = true

    private var preview: [String] {
        form.effectivePatterns + AutoApprovalForm.lines(selection.text)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Spacer()
                Button(UIString.reload.text(language)) { Task { await load() } }
                    .disabled(loading)
            }
            if loading {
                ProgressView().controlSize(.small)
            } else if let loadError {
                Text(loadError).foregroundStyle(.red)
            } else if entries.isEmpty {
                Text(UIString.approvalHistoryEmpty.text(language))
            } else {
                history
                    .task(id: preview) { await check(preview) }
            }
        }
        .task { await load() }
        .onChange(of: form.project) { clearSelection() }
    }

    private func unmatchedSelection(_ matches: ApprovalMatches) -> ApprovalRuleSelection {
        var result = ApprovalRuleSelection()
        result.append(entries, excluding: matches.matchedIds, existing: form.effectivePatterns)
        return result
    }

    @ViewBuilder private var history: some View {
        let matches = self.matches
        if selection.ids.isEmpty {
            if let matches {
                let candidates = unmatchedSelection(matches)
                if !candidates.text.isEmpty {
                    Button(String(format: UIString.approvalSelectUnmatched.text(language), candidates.ids.count)) {
                        selection = candidates
                    }
                }
            }
        } else {
            organizer
            Text(UIString.approvalSuggestion.text(language))
            TextEditor(text: $selection.text)
                .font(.system(.body, design: .monospaced))
                .frame(height: 64).border(.separator)
                .accessibilityLabel(UIString.approvalSuggestion.text(language))
            HStack {
                Button(UIString.approvalAddPatterns.text(language)) {
                    form.addPatterns(selection.text)
                    clearSelection()
                }
                .disabled(matches == nil || AutoApprovalForm.lines(selection.text).isEmpty)
                Button(UIString.cancel.text(language)) { clearSelection() }
            }
        }
        Text(UIString.approvalPreviewInfo.text(language)).font(.caption).foregroundStyle(.secondary)
        if let matchError {
            Text(matchError).foregroundStyle(.red)
        } else if let matches {
            Text(String(format: UIString.approvalMatchCounts.text(language), matches.matchedIds.count, matches.deniedIds.count))
        } else {
            ProgressView().controlSize(.small)
        }
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 8) {
                ForEach(entries) { entry in
                    historyRow(entry, matches: matches)
                    Divider()
                }
            }
        }
        .frame(height: 240)
    }

    private func historyRow(_ entry: ApprovalHistoryEntry, matches: ApprovalMatches?) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack {
                Text(verbatim: language.approvalTitle(entry.title)).bold().lineLimit(2)
                Spacer()
                if ApprovalRuleSelection.canSelect(entry) {
                    Button(UIString.approvalSelect.text(language)) {
                        selection.append([entry])
                    }
                    .disabled(selection.ids.contains(entry.id))
                }
            }
            HStack {
                Text(language.approvalHistoryLabel(entry.source))
                Text(language.approvalHistoryLabel(entry.outcome))
                if !entry.ruleLines.isEmpty {
                    Text(String(format: UIString.approvalLines.text(language), entry.ruleLines.map(String.init).joined(separator: ", ")))
                }
                if matches?.deniedIds.contains(entry.id) == true {
                    Text(UIString.approvalDeniedMatch.text(language)).foregroundStyle(.red)
                } else if matches?.matchedIds.contains(entry.id) == true {
                    Text(UIString.approvalMatch.text(language)).foregroundStyle(.green)
                }
            }
            .font(.caption)
            if entry.model != nil || entry.latencyMs != nil || entry.execution != nil {
                HStack {
                    if let model = publicApprovalModel(entry.model) {
                        Text(verbatim: language.approvalMessage(model))
                    }
                    if let ms = entry.latencyMs, (0...86_400_000).contains(ms) {
                        Text(verbatim: "\(ms) ms")
                    }
                    if let execution = entry.execution {
                        Text(language.approvalHistoryLabel(execution))
                    }
                }
                .font(.caption).foregroundStyle(.secondary)
            }
            if let danger = entry.danger {
                Text(verbatim: language.approvalInsight(danger)).font(.caption)
            }
            if let summary = entry.summary, !summary.isEmpty {
                Text(verbatim: language.approvalMessage(summary)).font(.caption).textSelection(.enabled)
            }
            if !entry.operations.isEmpty {
                Text(verbatim: entry.operations.joined(separator: "\n"))
                    .font(.system(.caption, design: .monospaced)).textSelection(.enabled)
            }
            if !entry.reason.isEmpty {
                Text(verbatim: language.approvalMessage(entry.reason)).font(.caption).foregroundStyle(.secondary)
            }
        }
    }

    @ViewBuilder private var organizer: some View {
        let lines = AutoApprovalForm.lines(selection.text)
        if let original {
            DisclosureGroup(String(format: UIString.organizeDiff.text(language), original.count, lines.count)) {
                let removed = original.filter { !lines.contains($0) }.map { "− " + $0 }
                let added = lines.filter { !original.contains($0) }.map { "+ " + $0 }
                Text(verbatim: (removed + added).joined(separator: "\n"))
                    .font(.system(.caption, design: .monospaced)).textSelection(.enabled)
            }
            Button(UIString.organizeRestore.text(language)) {
                selection.text = original.joined(separator: "\n")
                self.original = nil
            }
        } else if lines.count > 1 {
            let saved = form.saved
            let provider = saved.string("provider")
            let model = saved.string("model", project: form.project)
            if saved.isEnabled(form.project), saved.hasProviderConsent,
               saved.string("preset", project: form.project) == "session", !model.isEmpty {
                HStack {
                    Button(UIString.organizeRules.text(language)) {
                        Task { await organize(lines, provider: provider, model: model) }
                    }
                    .disabled(organizing || matches == nil)
                    if organizing { ProgressView().controlSize(.small) }
                }
                Text(String(format: UIString.organizeInfo.text(language), provider + " / " + model))
                    .font(.caption).foregroundStyle(.secondary)
            } else {
                Text(UIString.organizeSetup.text(language)).font(.caption).foregroundStyle(.secondary)
            }
        }
        if let organizeMessage {
            Text(organizeMessage.text(language)).font(.caption)
        }
    }

    private func organize(_ lines: [String], provider: String, model: String) async {
        let project = form.project
        let existing = form.effectivePatterns
        let ids = selection.ids
        organizing = true
        organizeMessage = nil
        defer { organizing = false }
        do {
            let result = try await store.organizeApprovals(patterns: lines, existing: existing, projectID: project,
                                                         provider: provider, model: model)
            guard project == form.project, existing == form.effectivePatterns, ids == selection.ids,
                  lines == AutoApprovalForm.lines(selection.text) else { return }
            if result == lines {
                organizeMessage = .organizeSame
            } else {
                original = lines
                selection.text = result.joined(separator: "\n")
            }
        } catch {
            if ids == selection.ids, project == form.project { organizeMessage = .organizeFailure }
        }
    }

    private func clearSelection() {
        original = nil
        organizeMessage = nil
        selection = ApprovalRuleSelection()
    }

    private func load() async {
        loading = true
        loadError = nil
        checked = nil
        clearSelection()
        defer { loading = false }
        do {
            entries = try await store.approvalHistory()
        } catch { loadError = language.approvalMessage(error.localizedDescription) }
    }

    private func check(_ patterns: [String]) async {
        checked = nil
        matchError = nil
        do {
            try await Task.sleep(for: .milliseconds(300))
            let result = try await store.approvalMatches(entries: entries, patterns: patterns)
            if !Task.isCancelled { checked = (patterns, result) }
        } catch {
            if !Task.isCancelled { matchError = language.approvalMessage(error.localizedDescription) }
        }
    }
}
