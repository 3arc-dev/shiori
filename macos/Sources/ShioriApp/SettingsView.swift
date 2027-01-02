import AppKit
import CoreImage.CIFilterBuiltins
import ShioriCore
import Darwin
import SwiftUI

enum SettingsSaveState: Equatable {
    case idle, saving, saved, failed

    func label(changed: Bool) -> UIString? {
        switch self {
        case .saving: .saving
        case .failed: .settingsSaveFailed
        case .idle, .saved: changed ? .unsaved : (self == .saved ? .saved : nil)
        }
    }

    mutating func draftChanged(_ changed: Bool) {
        if (changed && self == .saved) || (!changed && self == .failed) { self = .idle }
    }
}

struct SettingsSaveRow: View {
    let language: UILanguage
    @Binding var state: SettingsSaveState
    let changed: Bool
    let save: () -> Void

    var body: some View {
        HStack {
            if let label = state.label(changed: changed) {
                Text(label.text(language))
                    .foregroundStyle(state == .failed ? Color.red : Color.secondary)
            }
            Spacer()
            Button((state == .failed && changed ? UIString.retry : .save).text(language), action: save)
                .disabled(!changed || state == .saving)
                .buttonStyle(.borderedProminent)
        }
        .onChange(of: changed) { state.draftChanged(changed) }
    }
}

struct SettingsView: View {
    private enum Category: String, CaseIterable {
        case display = "Display"
        case archive = "Auto-archive"
        case keyboard = "Keyboard"
        case notifications = "Notifications"
        case computers = "Device Sharing"
        case approvals = "Permissions & Approvals"
        case assistantModel = "Assistant Model"
        case autoApproval = "Auto-approval"
        case quota = "AI Quotas"
        case providers = "Provider CLIs"
        case updates = "Updates"

        var title: UIString {
            switch self {
            case .display: .display
            case .archive: .autoArchive
            case .keyboard: .keyboard
            case .notifications: .notifications
            case .computers: .computers
            case .approvals: .permissionsApprovals
            case .assistantModel: .assistantModel
            case .autoApproval: .autoApproval
            case .quota: .aiQuotas
            case .providers: .providerCLIs
            case .updates: .desktopUpdates
            }
        }

        var icon: String {
            switch self {
            case .display: "textformat.size"
            case .archive: "archivebox"
            case .keyboard: "keyboard"
            case .notifications: "bell"
            case .computers: "desktopcomputer"
            case .approvals: "checkmark.shield"
            case .assistantModel: "sparkles"
            case .autoApproval: "checkmark.circle"
            case .quota: "chart.bar"
            case .providers: "terminal"
            case .updates: "arrow.down.circle"
            }
        }
    }

    let store: AppStore
    let chooseTheme: () -> Void
    let close: () -> Void
    @State private var selection: Category? = .display
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    @State private var languageRawDraft = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    @AppStorage("fontFamily") private var fontFamily = ""
    @State private var fontFamilyDraft = ""
    @AppStorage("fontSize") private var fontSize: Double = 13
    @State private var fontSizeDraft: Double = 13
    @AppStorage(Keymap.setting) private var bindings = Keymap.defaults
    @State private var bindingsDraft = ""
    @AppStorage("notifyPermission") private var notifyPermission = true
    @State private var notifyPermissionDraft = true
    @AppStorage("notifyCompletion") private var notifyCompletion = true
    @State private var notifyCompletionDraft = true
    @AppStorage("notifyDraft") private var notifyDraft = true
    @State private var draftNotificationPreference = true
    @State private var opencodeGoKeyDraft = ""
    @State private var defaultPermissionModes: [ProviderKind: PermissionMode] = [:]
    @State private var savedModes: [ProviderKind: PermissionMode] = [:]
    @State private var defaultModesLoaded = false
    @State private var defaultModesError: String?
    @State private var displaySave = SettingsSaveState.idle
    @State private var archiveSaved: AutoArchiveSettings?
    @State private var archiveKeep = ""
    @State private var archiveHours = ""
    @State private var archiveSave = SettingsSaveState.idle
    @State private var keyboardSave = SettingsSaveState.idle
    @State private var notificationsSave = SettingsSaveState.idle
    @State private var providersSave = SettingsSaveState.idle
    @State private var quotaSave = SettingsSaveState.idle
    @State private var keySave = SettingsSaveState.idle
    @State private var modesSave = SettingsSaveState.idle
    @State private var phone = PhoneSettingsDraft()
    @State private var peerTab = PeerTab.receive
    @State private var autoApproval = AutoApprovalForm()
    @State private var hiddenQuotaTools = Set<String>()
    @State private var hiddenProviders = Set<String>()
    @State private var paths: [String: String] = [:]
    @State private var savedPaths: [String: String] = [:]
    @State private var pathSave = SettingsSaveState.idle
    @State private var providerDiagnostics: ProviderDiagnostics?
    @State private var providerPathsError: String?
    @State private var providerPathSaveError: String?
    @State private var providerDiagnosticsError: String?
    @State private var loadingProviderDiagnostics = false

    var body: some View {
        let category = selection ?? .display
        VStack(spacing: 0) {
            HStack {
                Label(UIString.settings.text(language), systemImage: "gearshape")
                    .shioriFont(.title2, weight: .semibold)
                    .accessibilityAddTraits(.isHeader)
                Spacer()
                Button(UIString.close.text(language), action: close)
                    .keyboardShortcut(Keymap.current.shortcut("dialog.cancel"))
            }
            .padding(.horizontal, 24)
            .padding(.vertical, 16)

            Divider()

            HStack(spacing: 0) {
                List(Category.allCases, id: \.self, selection: $selection) { item in
                    Label(item.title.text(language), systemImage: item.icon)
                        .tag(item)
                        .listRowSeparator(.hidden)
                }
                .listStyle(.inset)
                .environment(\.defaultMinListRowHeight, 36)
                .frame(width: 200)
                .accessibilityLabel(Text(UIString.settingsCategories.text(language)))

                Divider()

                VStack(alignment: .leading, spacing: 0) {
                    Text(category.title.text(language))
                        .shioriFont(.title2, weight: .semibold)
                        .accessibilityAddTraits(.isHeader)
                        .padding(.horizontal, 24)
                        .padding(.top, 20)
                    if category == .computers {
                        Picker(UIString.computers.text(language), selection: $peerTab) {
                            ForEach(PeerTab.allCases, id: \.self) { tab in
                                Text(tab.title.text(language)).tag(tab)
                            }
                        }
                        .labelsHidden()
                        .pickerStyle(.segmented)
                        .padding(.horizontal, 24)
                        .padding(.top, 12)
                        PeerSettings(tab: $peerTab, language: language, daemonConnected: store.daemonConnected,
                                     phone: $phone, connections: store.peerConnections)
                            .formStyle(.grouped)
                    } else {
                        Form {
                            switch category {
                            case .display:
                                Button(action: chooseTheme) {
                                    Label(UIString.editorColors.text(language), systemImage: "paintpalette")
                                }
                                Section {
                                    Picker(UIString.language.text(language), selection: $languageRawDraft) {
                                        Text(UIString.system.text(language)).tag(UILanguage.system.rawValue)
                                        Text(UIString.english.text(language)).tag(UILanguage.english.rawValue)
                                        Text(UIString.japanese.text(language)).tag(UILanguage.japanese.rawValue)
                                    }
                                    Picker(UIString.fontFamily.text(language), selection: $fontFamilyDraft) {
                                        Text(UIString.system.text(language)).tag("")
                                        Divider()
                                        ForEach(NSFontManager.shared.availableFontFamilies, id: \.self) { family in
                                            Text(verbatim: family).tag(family)
                                        }
                                    }
                                    LabeledContent(UIString.textSize.text(language)) {
                                        Stepper("\(Int(fontSizeDraft)) pt", value: $fontSizeDraft, in: 11...20, step: 1)
                                    }
                                    SettingsSaveRow(language: language, state: $displaySave,
                                                    changed: languageRaw != languageRawDraft || fontFamily != fontFamilyDraft
                                                        || fontSize != fontSizeDraft) {
                                        do {
                                            if languageRaw != languageRawDraft {
                                                try store.syncApprovalLanguage(UILanguage(rawValue: languageRawDraft) ?? .system)
                                            }
                                            languageRaw = languageRawDraft
                                            fontFamily = fontFamilyDraft
                                            fontSize = fontSizeDraft
                                            displaySave = .saved
                                        } catch {
                                            displaySave = .failed
                                        }
                                    }
                                }
                            case .archive:
                                archiveSettings
                            case .keyboard:
                                Section {
                                    Text("Use app for global keys. Configure sessions, session_messages and prompt_field independently. Use cmd, ctrl, opt and shift with +. Separate alternatives with spaces. Omitted actions are disabled.")
                                        .font(.caption)
                                    TextEditor(text: $bindingsDraft)
                                        .font(.system(.body, design: .monospaced))
                                        .autocorrectionDisabled()
                                        .frame(minHeight: 320)
                                        .onChange(of: bindingsDraft) { keyboardSave = .idle }
                                    Button("Restore Defaults") { bindingsDraft = Keymap.defaults }
                                    if case .failure(let error) = Result(catching: { try Keymap(bindingsDraft) }) {
                                        Text(error.localizedDescription).foregroundStyle(.red)
                                    }
                                    SettingsSaveRow(language: language, state: $keyboardSave,
                                                    changed: bindings != bindingsDraft && (try? Keymap(bindingsDraft)) != nil) {
                                        bindings = bindingsDraft
                                        keyboardSave = .saved
                                    }
                                }
                            case .notifications:
                                Section {
                                    Toggle(UIString.notifyApproval.text(language), isOn: $notifyPermissionDraft)
                                    Toggle(UIString.notifyCompletion.text(language), isOn: $notifyCompletionDraft)
                                    Toggle(UIString.notifyDraft.text(language), isOn: $draftNotificationPreference)
                                    SettingsSaveRow(language: language, state: $notificationsSave,
                                                    changed: notifyPermission != notifyPermissionDraft || notifyCompletion != notifyCompletionDraft || notifyDraft != draftNotificationPreference) {
                                        notifyPermission = notifyPermissionDraft
                                        notifyCompletion = notifyCompletionDraft
                                        notifyDraft = draftNotificationPreference
                                        notificationsSave = .saved
                                    }
                                }
                            case .computers:
                                EmptyView()
                            case .approvals:
                                defaultPermissionModesSection
                            case .autoApproval, .assistantModel:
                                JudgeSettingsView(store: store, language: language, form: autoApproval,
                                                  assistantOnly: category == .assistantModel,
                                                  openAssistant: { selection = .assistantModel })
                            case .quota:
                                quotaSettings
                            case .updates:
                                DesktopUpdates(language: language, coreVersion: store.coreStatus?.version)
                            case .providers:
                                providerSettings
                            }
                        }
                        .formStyle(.grouped)
                        .environment(\.defaultMinListRowHeight, 44)
                    }
                }
                .frame(maxWidth: 760)
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Color(nsColor: .windowBackgroundColor))
        .onAppear {
            archiveSaved = try? AutoArchiveSettings.load(from: AutoArchiveSettings.fileURL())
            if let archiveSaved {
                archiveKeep = String(archiveSaved.keep)
                archiveHours = String(archiveSaved.hours)
            }
            languageRawDraft = languageRaw
            fontFamilyDraft = NSFontManager.shared.availableFontFamilies.contains(fontFamily) ? fontFamily : ""
            fontSizeDraft = fontSize
            bindingsDraft = Keymap.upgraded(bindings)
            notifyPermissionDraft = notifyPermission
            notifyCompletionDraft = notifyCompletion
            draftNotificationPreference = notifyDraft
        }
        .task(id: store.isBooting) {
            if !store.isBooting {
                await store.loadOpencodeGoKeyState()
            }
        }
        .onAppear {
            hiddenQuotaTools = store.hiddenQuotaTools
            hiddenProviders = store.hiddenProviders
        }
        .task(id: category == .approvals && !store.isBooting) {
            if category == .approvals && !store.isBooting {
                if !defaultModesLoaded {
                    await loadDefaultPermissionModes()
                }
            }
        }
        .task(id: category == .providers && !store.isBooting) {
            if category == .providers && !store.isBooting && providerDiagnostics == nil {
                await loadProviderDiagnostics()
            }
        }
    }

    @ViewBuilder
    private var archiveSettings: some View {
        if let archiveSaved {
            let draft = AutoArchiveSettings(
                keep: Int(archiveKeep.trimmingCharacters(in: .whitespacesAndNewlines)) ?? 0,
                hours: Int(archiveHours.trimmingCharacters(in: .whitespacesAndNewlines)) ?? 0
            )
            Section {
                TextField(UIString.archiveKeep.text(language) + " (1–1000)", text: $archiveKeep)
                TextField(UIString.archiveHours.text(language) + " (1–8760)", text: $archiveHours)
                Text(UIString.archiveInfo.text(language))
                    .fixedSize(horizontal: false, vertical: true)
                Text(String(format: UIString.archiveRetention.text(language), ThreadItem.archiveRetentionDays().formatted()))
                    .foregroundStyle(.secondary)
                SettingsSaveRow(language: language, state: $archiveSave, changed: draft != archiveSaved) {
                    archiveSave = .saving
                    Task {
                        do {
                            let url = try AutoArchiveSettings.fileURL()
                            // flock can block while the core writes its configuration.
                            try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
                                DispatchQueue.global(qos: .userInitiated).async {
                                    continuation.resume(with: Result { try draft.save(to: url) })
                                }
                            }
                            self.archiveSaved = draft
                            archiveSave = .saved
                        } catch {
                            archiveSave = .failed
                        }
                    }
                }
                .disabled(!draft.isValid)
            }
            .disabled(archiveSave == .saving)
        } else {
            Text(UIString.archiveLoadError.text(language)).foregroundStyle(.red)
        }
    }

    private func visibilityToggle(_ label: String, id: String, hidden: Binding<Set<String>>) -> some View {
        Toggle(label, isOn: Binding(
            get: { !hidden.wrappedValue.contains(id) },
            set: { visible in
                if visible { hidden.wrappedValue.remove(id) }
                else { hidden.wrappedValue.insert(id) }
            }
        ))
    }

    @ViewBuilder
    private var providerSettings: some View {
        let providers = ProviderKind.allCases.filter { !$0.isDisabled }
        Section(UIString.sessionProviders.text(language)) {
            ForEach(providers) { provider in
                visibilityToggle(provider.displayName, id: provider.rawValue, hidden: $hiddenProviders)
            }
            SettingsSaveRow(language: language, state: $providersSave, changed: hiddenProviders != store.hiddenProviders) {
                store.hiddenProviders = hiddenProviders
                providersSave = .saved
            }
            .disabled(providers.allSatisfy { hiddenProviders.contains($0.rawValue) })
        }
        Section {
            if let providerDiagnostics {
                Text(providerDiagnostics.source == "daemon" ? UIString.resolvedDaemon.text(language) : UIString.resolvedCore.text(language))
                    .foregroundStyle(.secondary)
                ForEach(providerDiagnostics.providers) { diagnostic in
                    let name = ProviderKind(rawValue: diagnostic.provider)?.displayName ?? diagnostic.provider
                    if let path = diagnostic.path, !path.isEmpty {
                        DisclosureGroup {
                            Text(path).textSelection(.enabled)
                            if let resolved = diagnostic.displayResolvedPath {
                                Text(String(format: UIString.resolvedPath.text(language), resolved)).textSelection(.enabled)
                            }
                        } label: {
                            LabeledContent(name, value: diagnostic.version ?? "").textSelection(.enabled)
                        }
                    } else {
                        LabeledContent(name, value: diagnostic.version ?? "").textSelection(.enabled)
                    }
                    TextField(name, text: Binding(
                        get: { paths[diagnostic.provider] ?? "" },
                        set: {
                            paths[diagnostic.provider] = $0.isEmpty ? nil : $0
                            providerPathSaveError = nil
                            pathSave = .idle
                        }
                    ), prompt: Text(diagnostic.path ?? UIString.defaultValue.text(language)))
                    .labelsHidden()
                    .textFieldStyle(.roundedBorder)
                    .disabled(providerPathsError != nil)
                    if let error = diagnostic.displayError {
                        Text(error).foregroundStyle(.red)
                    }
                }
                SettingsSaveRow(language: language, state: $pathSave, changed: paths != savedPaths) {
                    saveProviderPaths()
                }
                .disabled(loadingProviderDiagnostics || providerPathsError != nil)
            }
            if loadingProviderDiagnostics {
                ProgressView(UIString.checkingCLIs.text(language))
            }
            if let providerPathSaveError {
                Text(providerPathSaveError).foregroundStyle(.red)
            }
            if let providerPathsError = providerPathsError ?? providerDiagnostics?.pathsError {
                Text(providerPathsError).foregroundStyle(.red)
            }
            if let providerDiagnosticsError {
                Text(providerDiagnosticsError).foregroundStyle(.red)
            }
            Button(UIString.reload.text(language), systemImage: "arrow.clockwise") {
                Task { await loadProviderDiagnostics() }
            }
            .disabled(loadingProviderDiagnostics || store.isBooting || store.fatalError != nil)
        } header: {
            Text(UIString.providerExecutables.text(language))
        } footer: {
            Text(UIString.providerPathsInfo.text(language))
        }
    }

    private func saveProviderPaths() {
        do {
            try ProviderPaths.save(paths, root: ServerProcess.stateRoot())
            savedPaths = paths
            providerPathSaveError = nil
            pathSave = .saved
            Task { await loadProviderDiagnostics() }
        } catch {
            pathSave = .failed
            providerPathSaveError = error.localizedDescription
        }
    }

    private func loadProviderDiagnostics() async {
        guard !loadingProviderDiagnostics else { return }
        loadingProviderDiagnostics = true
        defer { loadingProviderDiagnostics = false }
        do {
            let refreshed = try ProviderPaths.reload(root: ServerProcess.stateRoot(), saved: savedPaths, draft: paths)
            savedPaths = refreshed.saved
            paths = refreshed.draft
            providerPathsError = nil
        } catch {
            providerPathsError = "provider-paths.json: \(error.localizedDescription)"
        }
        do {
            let diagnostics = try await store.loadProviderDiagnostics()
            guard !Task.isCancelled else { return }
            providerDiagnostics = diagnostics
            providerDiagnosticsError = nil
        } catch {
            if !Task.isCancelled { providerDiagnosticsError = error.localizedDescription }
        }
    }

    @ViewBuilder
    private var defaultPermissionModesSection: some View {
        Section {
            if defaultModesLoaded {
                ForEach(ProviderKind.allCases.filter { !$0.isDisabled }) { provider in
                    Picker(provider.displayName, selection: Binding(
                        get: {
                            PermissionMode.defaultMode(for: provider, defaults: defaultPermissionModes)
                        },
                        set: { next in
                            updateDefaultPermissionMode(for: provider, to: next)
                        }
                    )) {
                        ForEach(defaultSelectablePermissionModes(for: provider)) { mode in
                            Text(mode.localizedSettingsLabel(for: provider, language: language)).tag(mode)
                        }
                    }
                }
                .disabled(modesSave == .saving || store.isBooting || store.fatalError != nil)
                SettingsSaveRow(language: language, state: $modesSave,
                                changed: defaultPermissionModes != savedModes, save: saveModes)
                    .disabled(store.isBooting || store.fatalError != nil)
            } else if let error = store.fatalError ?? defaultModesError {
                Text(error).foregroundStyle(.red)
                if store.fatalError == nil {
                    Button(UIString.reload.text(language)) {
                        defaultModesError = nil
                        Task { await loadDefaultPermissionModes() }
                    }
                }
            } else {
                ProgressView(UIString.loadingModes.text(language))
            }
        } header: {
            Text(UIString.defaultModes.text(language))
        } footer: {
            Text(UIString.defaultModesInfo.text(language))
        }
    }

    private func loadDefaultPermissionModes() async {
        do {
            let modes = try await store.fetchDefaultPermissionModes()
            guard !Task.isCancelled else { return }
            savedModes = modes
            defaultPermissionModes = modes
            defaultModesLoaded = true
            defaultModesError = nil
        } catch {
            if !Task.isCancelled { defaultModesError = error.localizedDescription }
        }
    }

    private func updateDefaultPermissionMode(for provider: ProviderKind, to next: PermissionMode) {
        defaultPermissionModes[provider] = next == .inherit ? nil : next
    }

    private func saveModes() {
        modesSave = .saving
        Task {
            do {
                defaultPermissionModes = try await store.saveDefaultPermissionModes(defaultPermissionModes)
                savedModes = defaultPermissionModes
                modesSave = .saved
            } catch {
                modesSave = .failed
            }
        }
    }

    private func saveKey(_ value: String) {
        keySave = .saving
        Task {
            do {
                try await store.saveOpencodeGoKey(value)
                opencodeGoKeyDraft = ""
                keySave = .saved
            } catch {
                keySave = .failed
            }
        }
    }

    @ViewBuilder
    private var quotaSettings: some View {
        Section(UIString.visibleQuotas.text(language)) {
            ForEach(AppStore.quotaTools, id: \.self) { tool in
                visibilityToggle(AppStore.toolName(tool), id: tool, hidden: $hiddenQuotaTools)
            }
            SettingsSaveRow(language: language, state: $quotaSave, changed: hiddenQuotaTools != store.hiddenQuotaTools) {
                store.hiddenQuotaTools = hiddenQuotaTools
                quotaSave = .saved
            }
        }
        Section {
            SecureField(UIString.newAPIKey.text(language), text: $opencodeGoKeyDraft)
                .textFieldStyle(.roundedBorder)
            HStack {
                SettingsSaveRow(language: language, state: $keySave,
                                changed: !opencodeGoKeyDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty) {
                    saveKey(opencodeGoKeyDraft)
                }
                if store.opencodeGoKeyConfigured {
                    Button(UIString.delete.text(language)) { saveKey("") }
                        .disabled(!opencodeGoKeyDraft.isEmpty)
                }
            }
        } header: {
            Text(UIString.openCodeKey.text(language))
        } footer: {
            Text(store.opencodeGoKeyConfigured
                ? UIString.quotaConfigured.text(language)
                : UIString.quotaCredentials.text(language))
        }
        .disabled(keySave == .saving || store.isBooting || store.fatalError != nil)
    }
}

func makePairingQRCode(_ uri: String) -> CGImage? {
    let filter = CIFilter.qrCodeGenerator()
    filter.message = Data(uri.utf8)
    filter.correctionLevel = "M"
    guard let image = filter.outputImage else { return nil }
    return CIContext().createCGImage(image, from: image.extent)
}

extension PermissionMode {
    func localizedSettingsLabel(for provider: ProviderKind, language: UILanguage) -> String {
        let key: UIString
        switch self {
        case .ask: key = .modeAsk
        case .readOnly: key = .modeReads
        case .allowAll, .cursorSandbox: key = .modeSandbox
        case .inherit:
            switch provider {
            case .pi: key = .modeDefaultPi
            case .claude: key = .modeDefaultClaude
            case .cursor: key = .modeDefaultCursor
            case .agy: key = .modeDefaultAgy
            case .codex: key = .modeDefaultCodex
            }
        case .agyPlan, .cursorPlan: key = .modePlan
        case .agyAcceptEdits, .claudeAcceptEdits: key = .modeEdits
        case .agyAuto, .claudeAuto: key = .modeAuto
        case .agyTurbo: key = .modeTurbo
        case .sandboxReadOnly, .toolsReadOnly: key = .modeReadOnly
        case .sandboxWorkspaceWrite: key = .modeWorkspace
        case .sandboxDangerFullAccess: key = .modeFull
        case .claudePlan: key = .modeClaudePlan
        case .claudeDontAsk: key = .modeDontAsk
        case .claudeBypass: key = .modeBypass
        case .cursorAsk: key = .modeCursorAsk
        case .cursorForce: key = .modeForce
        }
        return key.text(language)
    }
}

struct AutoArchiveSettings: Encodable, Equatable {
    var keep = 5
    var hours = 24

    var isValid: Bool { (1...1000).contains(keep) && (1...8760).contains(hours) }

    static func fileURL() throws -> URL {
        URL(fileURLWithPath: try ServerProcess.stateRoot()).appendingPathComponent("local/auto-archive.json")
    }

    static func load(from url: URL) throws -> Self {
        do {
            let values = try JSONDecoder().decode([String: Int].self, from: Data(contentsOf: url))
            guard values.count == 2, let keep = values["keep"], let hours = values["hours"] else {
                throw CocoaError(.fileReadCorruptFile)
            }
            let settings = Self(keep: keep, hours: hours)
            guard settings.isValid else { throw CocoaError(.fileReadCorruptFile) }
            return settings
        } catch CocoaError.fileReadNoSuchFile {
            return Self()
        }
    }

    func save(to url: URL) throws {
        guard isValid else { throw EncodingError.invalidValue(self, .init(codingPath: [], debugDescription: "Invalid auto-archive settings")) }
        // Coordinate with the core's archive mirror and manual import.
        let locks = url.deletingLastPathComponent().appendingPathComponent("locks")
        try FileManager.default.createDirectory(at: locks, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        let fd = Darwin.open(locks.appendingPathComponent("config.lock").path, O_CREAT | O_RDWR | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC, 0o600)
        guard fd >= 0 else { throw CocoaError(.fileWriteUnknown) }
        defer { Darwin.close(fd) }
        let deadline = ContinuousClock.now + .seconds(2)
        while flock(fd, LOCK_EX | LOCK_NB) != 0 {
            guard (errno == EWOULDBLOCK || errno == EINTR), ContinuousClock.now < deadline else {
                throw CocoaError(.fileWriteUnknown)
            }
            Thread.sleep(forTimeInterval: 0.02)
        }
        try JSONEncoder().encode(self).write(to: url, options: .atomic)
    }
}
