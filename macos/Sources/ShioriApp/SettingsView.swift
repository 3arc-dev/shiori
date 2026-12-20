import AppKit
import CoreImage.CIFilterBuiltins
import ShioriCore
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
        case keyboard = "Keyboard"
        case notifications = "Notifications"
        case iphone = "iPhone Connection"
        case approvals = "Permissions & Approvals"
        case autoApproval = "Auto-approval"
        case quota = "AI Quotas"
        case providers = "Provider CLIs"

        var title: UIString {
            switch self {
            case .display: .display
            case .keyboard: .keyboard
            case .notifications: .notifications
            case .iphone: .iphoneConnection
            case .approvals: .permissionsApprovals
            case .autoApproval: .autoApproval
            case .quota: .aiQuotas
            case .providers: .providerCLIs
            }
        }

        var icon: String {
            switch self {
            case .display: "textformat.size"
            case .keyboard: "keyboard"
            case .notifications: "bell"
            case .iphone: "iphone"
            case .approvals: "checkmark.shield"
            case .autoApproval: "checkmark.circle"
            case .quota: "chart.bar"
            case .providers: "terminal"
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
    @AppStorage(SessionShortcut.prefixSetting) private var shortcutPrefix = SessionShortcut.defaultPrefix
    @State private var shortcutPrefixDraft = SessionShortcut.defaultPrefix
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
    @State private var keyboardSave = SettingsSaveState.idle
    @State private var notificationsSave = SettingsSaveState.idle
    @State private var providersSave = SettingsSaveState.idle
    @State private var quotaSave = SettingsSaveState.idle
    @State private var keySave = SettingsSaveState.idle
    @State private var modesSave = SettingsSaveState.idle
    @State private var phone = PhoneSettingsDraft()
    @State private var autoApproval = AutoApprovalForm()
    @State private var hiddenQuotaTools = Set<String>()
    @State private var hiddenProviders = Set<String>()
    @State private var providerDiagnostics: ProviderDiagnostics?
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
                    .keyboardShortcut(.cancelAction)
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
                        case .keyboard:
                            Section {
                                LabeledContent(UIString.shortcutPrefix.text(language)) {
                                    HStack {
                                        Text("Ctrl +")
                                        Picker(UIString.prefixKey.text(language), selection: $shortcutPrefixDraft) {
                                            ForEach(Array("ABCDEFGHIJKLMNOPQRSTUVWXYZ").map(String.init), id: \.self) { key in
                                                Text(key).tag(key)
                                            }
                                        }
                                        .labelsHidden()
                                        .fixedSize()
                                    }
                                }
                                SettingsSaveRow(language: language, state: $keyboardSave,
                                                changed: shortcutPrefix != shortcutPrefixDraft) {
                                    shortcutPrefix = shortcutPrefixDraft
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
                        case .iphone:
                            iPhonePairingSettings(phone: $phone)
                        case .approvals:
                            defaultPermissionModesSection
                        case .autoApproval:
                            JudgeSettingsView(store: store, language: language, form: autoApproval)
                        case .quota:
                            quotaSettings
                        case .providers:
                            providerSettings
                        }
                    }
                    .formStyle(.grouped)
                    .environment(\.defaultMinListRowHeight, 44)
                }
                .frame(maxWidth: 760)
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Color(nsColor: .windowBackgroundColor))
        .onAppear {
            languageRawDraft = languageRaw
            fontFamilyDraft = NSFontManager.shared.availableFontFamilies.contains(fontFamily) ? fontFamily : ""
            fontSizeDraft = fontSize
            shortcutPrefixDraft = shortcutPrefix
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
                    if let error = diagnostic.displayError {
                        Text(error).foregroundStyle(.red)
                    }
                }
            }
            if loadingProviderDiagnostics {
                ProgressView(UIString.checkingCLIs.text(language))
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

    private func loadProviderDiagnostics() async {
        guard !loadingProviderDiagnostics else { return }
        loadingProviderDiagnostics = true
        defer { loadingProviderDiagnostics = false }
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

private struct PhoneSettingsDraft {
    var projects: [ProjectItem] = []
    var savedAllowed: [String: Bool] = [:]
    var allowed: [String: Bool] = [:]
    var savedNotify: MobileNotificationsConfig?
    var notifyDraft = MobileNotificationsConfig()
    var projectSave = SettingsSaveState.idle
    var notifySave = SettingsSaveState.idle
}

private struct iPhonePairingSettings: View {
    @Binding var phone: PhoneSettingsDraft
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    @State private var requestID: UUID?
    @State private var qrCode: CGImage?
    @State private var message: String?
    @State private var messageKey: UIString?
    @State private var isLoading = false
    @State private var settingsError: String?
    @State private var devices: [RemoteDevice] = []
    @State private var devicesLoaded = false
    @State private var remoteDisabled = false
    @State private var devicesError: String?
    @State private var loadingDevices = false
    @State private var revokingDeviceID: String?
    @State private var deviceToRevoke: RemoteDevice?
    @State private var notifyError: String?

    var body: some View {
        Section {
            Text(UIString.pairInstructions.text(language))
            Button(qrCode == nil ? UIString.showPairQR.text(language) : UIString.showNewQR.text(language), systemImage: "qrcode") {
                isLoading = true
                qrCode = nil
                message = nil
                messageKey = nil
                requestID = UUID()
            }
            .disabled(isLoading)
            if isLoading {
                ProgressView(UIString.creatingQR.text(language))
            }
            if let qrCode {
                Image(decorative: qrCode, scale: 1)
                    .interpolation(.none)
                    .resizable()
                    .frame(width: 256, height: 256)
                    .padding(24)
                    .background(.white)
                    .privacySensitive()
                    .accessibilityLabel(UIString.pairQRLabel.text(language))
                Text(UIString.scanInstructions.text(language))
                    .foregroundStyle(.secondary)
            }
            if let messageKey {
                Text(messageKey.text(language)).foregroundStyle(.secondary)
            } else if let message {
                Text(message).foregroundStyle(.secondary)
            }
        } header: {
            Text(UIString.pairing.text(language))
        } footer: {
            Text(UIString.pairingEnableInfo.text(language))
        }

        Section {
            if loadingDevices && !devicesLoaded {
                ProgressView(UIString.loadingDevices.text(language))
            } else if remoteDisabled {
                Text(UIString.enablePhone.text(language))
                    .foregroundStyle(.secondary)
            } else if devices.isEmpty {
                Text(UIString.noPairedDevices.text(language))
                    .foregroundStyle(.secondary)
            } else {
                ForEach(devices) { device in
                    HStack {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(device.name.isEmpty ? UIString.unnamedDevice.text(language) : device.name)
                            Text(deviceTimestampText(device))
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                        Spacer()
                        Button(UIString.revoke.text(language), role: .destructive) {
                            deviceToRevoke = device
                        }
                        .disabled(revokingDeviceID != nil)
                    }
                }
            }
            Button(UIString.reloadDevices.text(language), systemImage: "arrow.clockwise") {
                Task { await loadDevices() }
            }
            .disabled(loadingDevices || revokingDeviceID != nil)
            if let devicesError {
                Text(devicesError).foregroundStyle(.red)
            }
        } header: {
            Text(UIString.pairedDevices.text(language))
        } footer: {
            Text(UIString.revokeInfo.text(language))
        }

        Section {
            ForEach(phone.projects) { project in
                Toggle(project.name, isOn: Binding(
                    get: { phone.allowed[project.id] == true },
                    set: { phone.allowed[project.id] = $0 }
                )).disabled(phone.projectSave == .saving)
            }
            SettingsSaveRow(language: language, state: $phone.projectSave, changed: !changedProjects.isEmpty) {
                Task { await saveAllowed() }
            }
            if let settingsError { Text(settingsError).foregroundStyle(.red) }
        } header: {
            Text(UIString.remotePermissions.text(language))
        } footer: {
            Text(UIString.remoteInfo.text(language))
        }

        Section {
            Toggle(UIString.sendNtfy.text(language), isOn: $phone.notifyDraft.enabled)
            TextField(UIString.ntfyEndpoint.text(language), text: $phone.notifyDraft.endpoint, prompt: Text("https://ntfy.sh/your-topic"))
                .textFieldStyle(.roundedBorder)
            Toggle(UIString.includeProject.text(language), isOn: $phone.notifyDraft.includeProject)
            SettingsSaveRow(language: language, state: $phone.notifySave,
                            changed: phone.savedNotify != nil && phone.savedNotify != phone.notifyDraft) {
                Task { await saveNotify() }
            }
            if let notifyError {
                Text(notifyError).foregroundStyle(.red)
            }
        } header: {
            Text(UIString.iphoneNotifications.text(language))
        } footer: {
            Text(UIString.notifySettingsInfo.text(language))
        }
        .disabled(phone.savedNotify == nil || phone.notifySave == .saving)
        .task {
            await loadProjects()
            await loadDevices()
            await loadNotify()
        }
        .task(id: requestID) {
            guard let requestID else { return }
            await showCode(requestID)
        }
        .onDisappear {
            requestID = nil
            qrCode = nil
            message = nil
            messageKey = nil
            isLoading = false
        }
        .confirmationDialog(
            UIString.revokeQuestion.text(language),
            isPresented: Binding(get: { deviceToRevoke != nil }, set: { if !$0 { deviceToRevoke = nil } }),
            presenting: deviceToRevoke
        ) { device in
            Button(UIString.revoke.text(language), role: .destructive) {
                deviceToRevoke = nil
                Task { await revokeDevice(device) }
            }
            Button(UIString.cancel.text(language), role: .cancel) {
                deviceToRevoke = nil
            }
        } message: { device in
            Text(String(format: UIString.revokeDeviceInfo.text(language), device.name.isEmpty ? UIString.unnamedDevice.text(language) : device.name))
        }
    }

    private func deviceTimestampText(_ device: RemoteDevice) -> String {
        if let lastSeen = device.lastSeenAt, !lastSeen.isEmpty {
            return String(format: UIString.lastConnectedPaired.text(language), formatISO8601(lastSeen), formatISO8601(device.createdAt))
        }
        return String(format: UIString.pairedAt.text(language), formatISO8601(device.createdAt))
    }

    private func formatISO8601(_ raw: String) -> String {
        let withFrac = ISO8601DateFormatter()
        withFrac.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        let plain = ISO8601DateFormatter()
        plain.formatOptions = [.withInternetDateTime]
        guard let date = withFrac.date(from: raw) ?? plain.date(from: raw) else { return raw }
        return language.timestamp(date, date: .abbreviated, time: .shortened)
    }

    private func loadDevices() async {
        guard !loadingDevices else { return }
        loadingDevices = true
        defer { loadingDevices = false }
        do {
            let info = try await Task.detached { try ServerProcess.connectDaemon() }.value
            let client = APIClient(socketFD: info.socketFD)
            do {
                devices = try await client.listRemoteDevices()
                devicesLoaded = true
                remoteDisabled = false
                devicesError = nil
            } catch APIError.rpc("remote_disabled", _) {
                devices = []
                devicesLoaded = true
                remoteDisabled = true
                devicesError = nil
            } catch {
                devicesError = error.localizedDescription
            }
            await client.close()
        } catch {
            devicesError = error.localizedDescription
        }
    }

    private func revokeDevice(_ device: RemoteDevice) async {
        guard revokingDeviceID == nil else { return }
        revokingDeviceID = device.id
        defer { revokingDeviceID = nil }
        do {
            let info = try await Task.detached { try ServerProcess.connectDaemon() }.value
            let client = APIClient(socketFD: info.socketFD)
            do {
                try await client.revokeRemoteDevice(id: device.id)
                devices.removeAll { $0.id == device.id }
                devicesError = nil
            } catch {
                devicesError = error.localizedDescription
            }
            await client.close()
        } catch {
            devicesError = error.localizedDescription
        }
    }

    private func loadNotify() async {
        guard phone.savedNotify == nil else { return }
        do {
            let info = try await Task.detached { try ServerProcess.connectDaemon() }.value
            let client = APIClient(socketFD: info.socketFD)
            do {
                let loaded = try await client.fetchMobileNotifications()
                phone.savedNotify = loaded
                phone.notifyDraft = loaded
                notifyError = nil
            } catch {
                notifyError = error.localizedDescription
            }
            await client.close()
        } catch {
            notifyError = error.localizedDescription
        }
    }

    private func saveNotify() async {
        guard phone.notifySave != .saving else { return }
        phone.notifySave = .saving
        do {
            let info = try await Task.detached { try ServerProcess.connectDaemon() }.value
            let client = APIClient(socketFD: info.socketFD)
            do {
                let saved = try await client.saveMobileNotifications(phone.notifyDraft)
                phone.savedNotify = saved
                phone.notifyDraft = saved
                phone.notifySave = .saved
            } catch {
                phone.notifySave = .failed
            }
            await client.close()
        } catch {
            phone.notifySave = .failed
        }
    }

    private func loadProjects() async {
        guard phone.projects.isEmpty else { return }
        do {
            let info = try await Task.detached { try ServerProcess.connectDaemon() }.value
            let client = APIClient(socketFD: info.socketFD)
            do {
                let loadedProjects = try await client.listProjects()
                phone.allowed = try await client.remoteProjectInherit()
                phone.savedAllowed = phone.allowed
                phone.projects = loadedProjects
                settingsError = nil
            } catch { settingsError = error.localizedDescription }
            await client.close()
        } catch { settingsError = error.localizedDescription }
    }

    private var changedProjects: [ProjectItem] {
        phone.projects.filter { (phone.allowed[$0.id] ?? false) != (phone.savedAllowed[$0.id] ?? false) }
    }

    private func saveAllowed() async {
        guard phone.projectSave != .saving else { return }
        phone.projectSave = .saving
        do {
            let info = try await Task.detached { try ServerProcess.connectDaemon() }.value
            let client = APIClient(socketFD: info.socketFD)
            do {
                for project in changedProjects {
                    let value = phone.allowed[project.id] ?? false
                    try await client.setRemoteProjectInherit(projectID: project.id, allow: value)
                    phone.savedAllowed[project.id] = value
                }
                phone.projectSave = .saved
            } catch { phone.projectSave = .failed }
            await client.close()
        } catch { phone.projectSave = .failed }
    }

    private func showCode(_ id: UUID) async {
        let clock = ContinuousClock()
        let expiry = clock.now.advanced(by: .seconds(180))
        do {
            let info = try await Task.detached { try ServerProcess.connectDaemon() }.value
            let client = APIClient(socketFD: info.socketFD)
            let uri: String
            do {
                try Task.checkCancellation()
                uri = try await client.createRemotePairingURI()
            } catch {
                await client.close()
                throw error
            }
            await client.close()
            guard !Task.isCancelled, requestID == id else { return }
            isLoading = false
            guard let image = makePairingQRCode(uri) else {
                messageKey = .qrDisplayError
                return
            }
            if clock.now < expiry {
                qrCode = image
                try await clock.sleep(until: expiry)
            }
            guard !Task.isCancelled, requestID == id else { return }
            qrCode = nil
            messageKey = .qrExpired
        } catch {
            guard !Task.isCancelled, requestID == id else { return }
            isLoading = false
            if case APIError.rpc("forbidden", _) = error {
                messageKey = .pairingUnsupported
            } else if error is ServerProcessError {
                messageKey = .daemonConnectError
            } else if let error = error as? APIError, error.code != nil {
                message = error.localizedDescription
            } else {
                messageKey = .qrCreateError
            }
        }
    }
}

func makePairingQRCode(_ uri: String) -> CGImage? {
    let filter = CIFilter.qrCodeGenerator()
    filter.message = Data(uri.utf8)
    filter.correctionLevel = "M"
    guard let image = filter.outputImage else { return nil }
    return CIContext().createCGImage(image, from: image.extent)
}

private extension PermissionMode {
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
