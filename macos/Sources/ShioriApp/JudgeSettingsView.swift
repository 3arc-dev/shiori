import Foundation
import ShioriShared
import SwiftUI

private let judgeDefaults: [String: JudgeJSON] = [
    "enabled": .bool(false), "preset": .string("custom"), "baseURL": .string(""),
    "model": .string(""), "timeoutSeconds": .number(5), "minConfidence": .number(0.95),
    "exclusions": .array([]),
]

private let judgePresetURLs = [
    "opencodeGo": "https://opencode.ai/inference/go/v1",
    "openRouter": "https://openrouter.ai/api/v1",
]

struct JudgeDraft {
    var settings: [String: JudgeJSON]

    var isWellFormed: Bool {
        func validFields(_ fields: [String: JudgeJSON]) -> Bool {
            for (key, value) in fields {
                switch key {
                case "enabled": if case .bool = value {} else { return false }
                case "preset", "baseURL", "model": if case .string = value {} else { return false }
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
        if !project.isEmpty, let value = overrides(project)[key] { return value }
        return settings[key] ?? judgeDefaults[key] ?? .null
    }

    mutating func selectPreset(_ preset: String, project: String, consent: inout Bool) {
        consent = false
        let currentURL = effective("baseURL", project: project)
        set("preset", value: .string(preset), project: project)
        if project.isEmpty {
            set("baseURL", value: judgePresetURLs[preset].map(JudgeJSON.string) ?? currentURL, project: project)
        } else if preset == "custom" {
            set("baseURL", value: currentURL, project: project)
        } else {
            // The preset alone resolves to its pinned URL.
            set("baseURL", value: nil, project: project)
        }
    }

    mutating func editURL(_ url: String, project: String, consent: inout Bool) {
        consent = false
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
}

struct JudgeSettingsView: View {
    let store: AppStore
    let language: UILanguage
    @State private var draft: JudgeDraft?
    @State private var saved: [String: JudgeJSON] = [:]
    @State private var project = ""
    @State private var keyConfigured = false
    @State private var key = ""
    @State private var consent = false
    @State private var candidates = "[]"
    @State private var evidence = "[]"
    @State private var error: String?
    @State private var busy = false

    private var destinationUnchanged: Bool {
        guard let draft else { return false }
        return draft.effective("preset", project: "") == JudgeDraft(settings: saved).effective("preset", project: "") &&
            draft.effective("baseURL", project: "") == JudgeDraft(settings: saved).effective("baseURL", project: "")
    }
    private var requiresConsent: Bool {
        guard let settings = draft?.settings else { return false }
        if settings["enabled"] == .bool(true) { return true }
        if case .object(let projects) = settings["projects"] {
            return projects.values.contains { if case .object(let value) = $0 { return value["enabled"] == .bool(true) }; return false }
        }
        return false
    }
    private var canManageKey: Bool {
        destinationUnchanged && draft?.settings == saved && candidates == formatted(saved["candidates"]) && evidence == formatted(saved["evidence"])
    }

    var body: some View {
        Section {
            if draft != nil {
                Picker(UIString.judgeProject.text(language), selection: Binding(get: { project }, set: { project = $0; consent = false })) {
                    Text(UIString.judgeGlobalSettings.text(language)).tag("")
                    ForEach(store.projects) { item in Text("\(item.name) — \(item.cwd)").tag(item.id) }
                }
                Text(project.isEmpty ? UIString.judgeGlobalSettings.text(language) :
                    UIString.judgeEffectiveProject.text(language))
                    .font(.caption).foregroundStyle(.secondary)
                overrideRow("enabled", UIString.judgeEnable.text(language)) {
                    Toggle(UIString.judgeEnabled.text(language), isOn: boolBinding("enabled")).labelsHidden()
                }
                overrideRow("preset", UIString.judgePreset.text(language)) {
                    Picker(UIString.judgePreset.text(language), selection: stringBinding("preset")) {
                        Text(UIString.judgeCustom.text(language)).tag("custom")
                        Text("OpenCode Go").tag("opencodeGo")
                        Text("OpenRouter").tag("openRouter")
                    }.labelsHidden()
                }
                overrideRow("baseURL", UIString.judgeBaseURL.text(language)) {
                    TextField("https://example.com/v1", text: stringBinding("baseURL", customOnChange: true))
                }
                overrideRow("model", UIString.judgeModel.text(language)) {
                    TextField(UIString.judgeModelID.text(language), text: stringBinding("model"))
                }
                overrideRow("timeoutSeconds", UIString.judgeTimeout.text(language)) {
                    TextField("5", value: numberBinding("timeoutSeconds"), format: .number.precision(.fractionLength(0)))
                }
                overrideRow("minConfidence", UIString.judgeConfidence.text(language)) {
                    TextField("0.95", value: numberBinding("minConfidence"), format: .number)
                }
                overrideRow("exclusions", UIString.judgeExclusions.text(language)) {
                    TextEditor(text: exclusionsBinding).font(.system(.body, design: .monospaced)).frame(minHeight: 55)
                }
                LabeledContent(UIString.judgeEffectiveDestination.text(language), value: destinationDescription)
                if !project.isEmpty && draft?.destinationMatchesGlobal(project: project) == false {
                    Text(UIString.judgeNoInheritedKey.text(language))
                        .font(.caption).foregroundStyle(.secondary)
                }
                Toggle(UIString.judgeConsent.text(language), isOn: $consent)
                Text(UIString.judgeExternalRace.text(language))
                    .font(.caption).foregroundStyle(.secondary)
                Button(UIString.judgeSave.text(language)) { Task { await save() } }
                    .disabled(busy || (requiresConsent && !consent))
            } else {
                Button(UIString.judgeLoad.text(language)) { Task { await load() } }.disabled(busy)
            }
            if let error { Text(error).foregroundStyle(.red) }
        } header: { Text(UIString.judgeTitle.text(language)) }
        .task { if draft == nil { await load() } }
        if draft != nil {
            Section {
                Text(keyConfigured ? UIString.judgeKeyConfigured.text(language) : UIString.judgeKeyMissing.text(language))
                SecureField(UIString.judgeNewKey.text(language), text: $key)
                HStack {
                    Button(UIString.judgeReplaceKey.text(language)) { Task { await replaceKey() } }
                        .disabled(busy || key.isEmpty || !canManageKey)
                    Button(UIString.judgeClearKey.text(language)) { Task { await clearKey() } }.disabled(busy || !canManageKey)
                }
                Text(UIString.judgeKeyInfo.text(language))
                    .font(.caption).foregroundStyle(.secondary)
            } header: { Text(UIString.judgeCredential.text(language)) }
            Section {
                Text(UIString.judgeRecordInfo.text(language))
                    .font(.caption).foregroundStyle(.secondary)
                Text(UIString.judgeCandidates.text(language))
                TextEditor(text: $candidates).font(.system(.body, design: .monospaced)).frame(minHeight: 70)
                Text(UIString.judgeEvidence.text(language))
                TextEditor(text: $evidence).font(.system(.body, design: .monospaced)).frame(minHeight: 70)
            } header: { Text(UIString.judgeRegistration.text(language)) }
        }
    }

    private var destinationDescription: String {
        guard let draft else { return "" }
        let preset = string(draft.effective("preset", project: project))
        let url = string(draft.effective("baseURL", project: project))
        let name = switch preset {
        case "custom": UIString.judgeCustom.text(language)
        case "opencodeGo": "OpenCode Go"
        case "openRouter": "OpenRouter"
        default: preset
        }
        return "\(name) — \(url.isEmpty ? UIString.judgeNotSet.text(language) : url)"
    }
    private func string(_ value: JudgeJSON) -> String { if case .string(let v) = value { return v }; return "" }
    private func stringBinding(_ name: String, customOnChange: Bool = false) -> Binding<String> {
        Binding(get: { string(draft?.effective(name, project: project) ?? .null) }, set: { value in
            if name == "preset" { draft?.selectPreset(value, project: project, consent: &consent) }
            else if customOnChange { draft?.editURL(value, project: project, consent: &consent) }
            else { draft?.set(name, value: .string(value), project: project) }
        })
    }
    private func boolBinding(_ name: String) -> Binding<Bool> {
        Binding(get: { if case .bool(let v) = draft?.effective(name, project: project) { return v }; return false },
                set: { draft?.set(name, value: .bool($0), project: project) })
    }
    private func numberBinding(_ name: String) -> Binding<Double> {
        Binding(get: { if case .number(let v) = draft?.effective(name, project: project) { return v }; return 0 },
                set: { draft?.set(name, value: .number($0), project: project) })
    }
    private var exclusionsBinding: Binding<String> {
        Binding(get: {
            guard case .array(let values) = draft?.effective("exclusions", project: project) else { return "" }
            return values.map(string).joined(separator: "\n")
        }, set: { text in
            draft?.set("exclusions", value: .array(text.split(separator: "\n").map { .string(String($0)) }), project: project)
        })
    }
    @ViewBuilder private func overrideRow<Content: View>(_ name: String, _ label: String, @ViewBuilder content: () -> Content) -> some View {
        let overridden = draft?.overrides(project)[name] != nil
        VStack(alignment: .leading) {
            HStack {
                Text(label)
                Spacer()
                if !project.isEmpty {
                    Toggle(UIString.judgeOverride.text(language), isOn: Binding(get: { overridden }, set: { active in
                        let inherited = draft?.effective(name, project: project) ?? .null
                        draft?.set(name, value: active ? inherited : nil, project: project)
                        if name == "preset" || name == "baseURL" { consent = false }
                    })).fixedSize()
                }
            }
            content().disabled(!project.isEmpty && !overridden)
        }
    }
    private func records(_ text: String) throws -> JudgeJSON {
        let value = try JSONDecoder().decode(JudgeJSON.self, from: Data(text.utf8))
        guard case .array(let items) = value, items.allSatisfy({ if case .object = $0 { return true }; return false }) else {
            throw APIError.invalidResponse(UIString.judgeRecordError.text(language))
        }
        return value
    }
    private func formatted(_ value: JudgeJSON?) -> String {
        let encoder = JSONEncoder(); encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        return (try? String(decoding: encoder.encode(value ?? .array([])), as: UTF8.self)) ?? "[]"
    }
    private func apply(_ response: JudgeSettingsResponse) {
        saved = response.settings; draft = JudgeDraft(settings: response.settings); keyConfigured = response.keyConfigured
        candidates = formatted(response.settings["candidates"]); evidence = formatted(response.settings["evidence"])
        consent = false
    }
    @MainActor private func load() async {
        busy = true; defer { busy = false }
        do {
            let response = try await store.loadJudgeSettings()
            guard JudgeDraft(settings: response.settings).isWellFormed else {
                throw APIError.invalidResponse(UIString.judgeSettingsError.text(language))
            }
            apply(response); error = nil
        } catch { self.error = error.localizedDescription }
    }
    @MainActor private func save() async {
        guard (!requiresConsent || consent), var settings = draft?.settings else { return }
        do {
            settings["candidates"] = try records(candidates); settings["evidence"] = try records(evidence)
            busy = true; defer { busy = false }
            apply(try await store.saveJudgeSettings(settings)); error = nil
        } catch { self.error = error.localizedDescription }
    }
    @MainActor private func replaceKey() async {
        guard canManageKey else { return }
        let value = key; key = ""; busy = true; defer { busy = false }
        let global = JudgeDraft(settings: saved)
        do {
            apply(try await store.setJudgeKey(value, baseURL: string(global.effective("baseURL", project: "")), preset: string(global.effective("preset", project: ""))))
            error = nil
        } catch { self.error = error.localizedDescription }
    }
    @MainActor private func clearKey() async {
        guard canManageKey else { return }
        key = ""; busy = true; defer { busy = false }
        do { apply(try await store.clearJudgeKey()); error = nil } catch { self.error = error.localizedDescription }
    }
}
