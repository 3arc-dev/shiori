import AppKit
import CoreImage.CIFilterBuiltins
import ShioriCore
import SwiftUI

struct SettingsView: View {
    private enum Category: String, CaseIterable {
        case display = "Display"
        case keyboard = "Keyboard"
        case notifications = "Notifications"
        case iphone = "iPhone Connection"
        case approvals = "Permissions & Approvals"
        case quota = "AI Quotas"
        case providers = "Provider CLIs"

        var title: UIString {
            switch self {
            case .display: .display
            case .keyboard: .keyboard
            case .notifications: .notifications
            case .iphone: .iphoneConnection
            case .approvals: .permissionsApprovals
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
            case .quota: "chart.bar"
            case .providers: "terminal"
            }
        }
    }

    private struct RuleRow<Value>: Identifiable {
        let id = UUID()
        var value: Value
    }

    let store: AppStore
    let close: () -> Void
    @State private var selection: Category? = .display
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    @AppStorage("fontSize") private var fontSize: Double = 13
    @AppStorage(SessionShortcut.prefixSetting) private var shortcutPrefix = SessionShortcut.defaultPrefix
    @AppStorage("notifyPermission") private var notifyPermission = true
    @AppStorage("notifyCompletion") private var notifyCompletion = true
    @AppStorage("notifyDraft") private var notifyDraft = true
    @State private var opencodeGoKeyDraft = ""
    @State private var defaultPermissionModes: [ProviderKind: PermissionMode] = [:]
    @State private var defaultModesLoaded = false
    @State private var defaultModesError: String?
    @State private var isSavingDefaultModes = false
    @State private var savedApprovals: ApprovalSettings?
    @State private var mcpRules: [RuleRow<ApprovalSettings.MCPRule>] = []
    @State private var commandRules: [RuleRow<String>] = []
    @State private var exactCommandRules: [RuleRow<String>] = []
    @State private var approvalError: String?
    @State private var isSavingApprovals = false
    @State private var didSaveApprovals = false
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
                }
                .listStyle(.inset)
                .scrollContentBackground(.hidden)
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
                            Section {
                                Picker(UIString.language.text(language), selection: $languageRaw) {
                                    Text(UIString.system.text(language)).tag(UILanguage.system.rawValue)
                                    Text(UIString.english.text(language)).tag(UILanguage.english.rawValue)
                                    Text(UIString.japanese.text(language)).tag(UILanguage.japanese.rawValue)
                                }
                                LabeledContent(UIString.textSize.text(language)) {
                                    Stepper("\(Int(fontSize)) pt", value: $fontSize, in: 11...20, step: 1)
                                }
                            }
                        case .keyboard:
                            LabeledContent(UIString.shortcutPrefix.text(language)) {
                                HStack {
                                    Text("Ctrl +")
                                    Picker(UIString.prefixKey.text(language), selection: $shortcutPrefix) {
                                        ForEach(Array("ABCDEFGHIJKLMNOPQRSTUVWXYZ").map(String.init), id: \.self) { key in
                                            Text(key).tag(key)
                                        }
                                    }
                                    .labelsHidden()
                                    .fixedSize()
                                }
                            }
                        case .notifications:
                            Section {
                                Toggle(UIString.notifyApproval.text(language), isOn: $notifyPermission)
                                Toggle(UIString.notifyCompletion.text(language), isOn: $notifyCompletion)
                                Toggle(UIString.notifyDraft.text(language), isOn: $notifyDraft)
                            }
                        case .iphone:
                            iPhonePairingSettings()
                        case .approvals:
                            approvalSettings
                        case .quota:
                            quotaSettings
                        case .providers:
                            providerSettings
                        }
                    }
                    .formStyle(.grouped)
                    .frame(maxWidth: 760)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Color(nsColor: .windowBackgroundColor))
        .task(id: store.isBooting) {
            if !store.isBooting {
                await store.loadOpencodeGoKeyState()
            }
        }
        .task(id: category == .approvals && !store.isBooting) {
            if category == .approvals && !store.isBooting {
                if !defaultModesLoaded {
                    await loadDefaultPermissionModes()
                }
                if savedApprovals == nil {
                    await loadApprovals()
                }
            }
        }
        .task(id: category == .providers && !store.isBooting) {
            if category == .providers && !store.isBooting && providerDiagnostics == nil {
                await loadProviderDiagnostics()
            }
        }
    }

    private var providerSettings: some View {
        Section {
            if let providerDiagnostics {
                Text(providerDiagnostics.source == "daemon" ? UIString.resolvedDaemon.text(language) : UIString.resolvedCore.text(language))
                    .foregroundStyle(.secondary)
                ForEach(providerDiagnostics.providers) { diagnostic in
                    VStack(alignment: .leading, spacing: 4) {
                        Text(ProviderKind(rawValue: diagnostic.provider)?.displayName ?? diagnostic.provider).fontWeight(.semibold)
                        if let path = diagnostic.path, !path.isEmpty {
                            Text(path).textSelection(.enabled)
                            if let resolved = diagnostic.displayResolvedPath {
                                Text(String(format: UIString.resolvedPath.text(language), resolved)).textSelection(.enabled)
                            }
                        }
                        if let version = diagnostic.version, !version.isEmpty {
                            Text(version).textSelection(.enabled)
                        }
                        if let error = diagnostic.displayError {
                            Text(error).foregroundStyle(.red)
                        }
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
    private var approvalSettings: some View {
        defaultPermissionModesSection
        JudgeSettingsView(store: store, language: language)
        if let savedApprovals {
            let draft = ApprovalSettings(
                mcp: mcpRules.map(\.value),
                commands: commandRules.map(\.value),
                exactCommands: savedApprovals.exactCommands.map { _ in exactCommandRules.map(\.value) }
            )
            Group {
                Section {
                    ForEach($mcpRules) { $row in
                        let id = row.id
                        HStack {
                            TextField(UIString.serverName.text(language), text: $row.value.server)
                            TextField(UIString.toolName.text(language), text: $row.value.tool)
                            removeRuleButton(UIString.removeMCPRule.text(language)) { mcpRules.removeAll { $0.id == id } }
                        }
                        .textFieldStyle(.roundedBorder)
                    }
                    Button(UIString.addMCPRule.text(language), systemImage: "plus") {
                        mcpRules.append(RuleRow(value: .init(server: "", tool: "")))
                    }
                } header: {
                    Text(UIString.mcpCodex.text(language))
                } footer: {
                    Text(UIString.mcpRulesInfo.text(language))
                }

                if savedApprovals.exactCommands != nil {
                    Section {
                        ForEach($exactCommandRules) { $row in
                            let id = row.id
                            HStack {
                                TextField(UIString.command.text(language), text: $row.value, axis: .vertical)
                                    .textFieldStyle(.roundedBorder)
                                    .font(.system(.body, design: .monospaced))
                                removeRuleButton(UIString.removeExactRule.text(language)) { exactCommandRules.removeAll { $0.id == id } }
                            }
                        }
                        Button(UIString.addExactRule.text(language), systemImage: "plus") {
                            exactCommandRules.append(RuleRow(value: ""))
                        }
                    } header: {
                        Text(UIString.shellExact.text(language))
                    } footer: {
                        Text(UIString.exactRulesInfo.text(language))
                    }
                }

                Section {
                    ForEach($commandRules) { $row in
                        let id = row.id
                        HStack {
                            TextField(UIString.regularExpression.text(language), text: $row.value, axis: .vertical)
                                .textFieldStyle(.roundedBorder)
                                .font(.system(.body, design: .monospaced))
                            removeRuleButton(UIString.removeShellRule.text(language)) { commandRules.removeAll { $0.id == id } }
                        }
                    }
                    Button(UIString.addShellRule.text(language), systemImage: "plus") {
                        commandRules.append(RuleRow(value: ""))
                    }
                } header: {
                    Text(UIString.shellRegex.text(language))
                } footer: {
                    Text(UIString.shellRegexInfo.text(language))
                }

                Section {
                    HStack {
                        Button(UIString.save.text(language)) {
                            isSavingApprovals = true
                            Task { await saveApprovals(draft, previousExactCommands: savedApprovals.exactCommands ?? []) }
                        }
                        .disabled(draft == savedApprovals)
                        if didSaveApprovals && draft == savedApprovals {
                            Text(UIString.saved.text(language)).foregroundStyle(.secondary)
                        }
                    }
                    if let approvalError {
                        Text(approvalError).foregroundStyle(.red)
                    }
                } footer: {
                    Text(UIString.approvalsInfo.text(language))
                }
            }
            .disabled(isSavingApprovals || store.isBooting || store.fatalError != nil)
        } else if let error = store.fatalError ?? approvalError {
            Section {
                Text(error).foregroundStyle(.red)
                if store.fatalError == nil {
                    Button(UIString.reload.text(language)) {
                        approvalError = nil
                        Task { await loadApprovals() }
                    }
                }
            }
        } else {
            ProgressView(UIString.loadingRules.text(language))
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
                .disabled(isSavingDefaultModes || store.isBooting || store.fatalError != nil)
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
            if defaultModesLoaded, let defaultModesError {
                Text(defaultModesError).foregroundStyle(.red)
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
            defaultPermissionModes = modes
            defaultModesLoaded = true
            defaultModesError = nil
        } catch {
            if !Task.isCancelled { defaultModesError = error.localizedDescription }
        }
    }

    private func updateDefaultPermissionMode(for provider: ProviderKind, to next: PermissionMode) {
        let previous = defaultPermissionModes
        var updated = defaultPermissionModes
        if next == .inherit {
            updated.removeValue(forKey: provider)
        } else {
            updated[provider] = next
        }
        guard updated != previous else { return }
        defaultPermissionModes = updated
        defaultModesError = nil
        isSavingDefaultModes = true
        Task {
            defer { isSavingDefaultModes = false }
            do {
                defaultPermissionModes = try await store.saveDefaultPermissionModes(updated)
            } catch {
                defaultPermissionModes = previous
                defaultModesError = error.localizedDescription
            }
        }
    }

    private func removeRuleButton(_ label: String, action: @escaping () -> Void) -> some View {
        Button(role: .destructive, action: action) {
            Label(label, systemImage: "minus.circle")
                .labelStyle(.iconOnly)
        }
        .buttonStyle(.borderless)
        .help(label)
    }

    private func loadApprovals() async {
        do {
            let settings = try await store.loadApprovalSettings()
            guard !Task.isCancelled else { return }
            mcpRules = settings.mcp.map { RuleRow(value: $0) }
            commandRules = settings.commands.map { RuleRow(value: $0) }
            exactCommandRules = (settings.exactCommands ?? []).map { RuleRow(value: $0) }
            savedApprovals = settings
            approvalError = nil
        } catch {
            if !Task.isCancelled { approvalError = error.localizedDescription }
        }
    }

    private func saveApprovals(_ draft: ApprovalSettings, previousExactCommands: [String]) async {
        defer { isSavingApprovals = false }
        approvalError = nil
        do {
            try await store.saveApprovalSettings(draft, previousExactCommands: previousExactCommands)
            savedApprovals = draft
            didSaveApprovals = true
        } catch {
            approvalError = error.localizedDescription
        }
    }

    private var quotaSettings: some View {
        Section {
            HStack {
                SecureField(UIString.newAPIKey.text(language), text: $opencodeGoKeyDraft)
                    .textFieldStyle(.roundedBorder)
                Button(UIString.save.text(language)) {
                    let draft = opencodeGoKeyDraft
                    opencodeGoKeyDraft = ""
                    Task { await store.saveOpencodeGoKey(draft) }
                }
                .disabled(opencodeGoKeyDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                if store.opencodeGoKeyConfigured {
                    Button(UIString.delete.text(language)) {
                        Task { await store.saveOpencodeGoKey("") }
                    }
                }
            }
            .disabled(store.isBooting || store.fatalError != nil)
        } header: {
            Text(UIString.openCodeKey.text(language))
        } footer: {
            Text(store.opencodeGoKeyConfigured
                ? UIString.quotaConfigured.text(language)
                : UIString.quotaCredentials.text(language))
        }
    }
}

private struct iPhonePairingSettings: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    @State private var requestID: UUID?
    @State private var qrCode: CGImage?
    @State private var message: String?
    @State private var messageKey: UIString?
    @State private var isLoading = false
    @State private var projects: [ProjectItem] = []
    @State private var allowed: [String: Bool] = [:]
    @State private var settingsError: String?
    @State private var savingProject = false
    @State private var devices: [RemoteDevice] = []
    @State private var devicesLoaded = false
    @State private var remoteDisabled = false
    @State private var devicesError: String?
    @State private var loadingDevices = false
    @State private var revokingDeviceID: String?
    @State private var deviceToRevoke: RemoteDevice?
    @State private var savedNotify: MobileNotificationsConfig?
    @State private var notifyDraft = MobileNotificationsConfig()
    @State private var notifyError: String?
    @State private var savingNotify = false
    @State private var didSaveNotify = false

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
            Text(UIString.remoteInfo.text(language))
                .foregroundStyle(.secondary)
            ForEach(projects) { project in
                Toggle(project.name, isOn: Binding(
                    get: { allowed[project.id] == true },
                    set: { value in Task { await setAllowed(project.id, value) } }
                )).disabled(savingProject)
            }
            if let settingsError { Text(settingsError).foregroundStyle(.red) }
        } header: {
            Text(UIString.remotePermissions.text(language))
        }

        Section {
            Toggle(UIString.sendNtfy.text(language), isOn: $notifyDraft.enabled)
            TextField(UIString.ntfyEndpoint.text(language), text: $notifyDraft.endpoint, prompt: Text("https://ntfy.sh/your-topic"))
                .textFieldStyle(.roundedBorder)
            Toggle(UIString.includeProject.text(language), isOn: $notifyDraft.includeProject)
            HStack {
                Button(UIString.save.text(language)) {
                    Task { await saveNotify() }
                }
                .disabled(savingNotify || savedNotify == notifyDraft)
                if didSaveNotify && savedNotify == notifyDraft {
                    Text(UIString.saved.text(language)).foregroundStyle(.secondary)
                }
            }
            if let notifyError {
                Text(notifyError).foregroundStyle(.red)
            }
        } header: {
            Text(UIString.iphoneNotifications.text(language))
        } footer: {
            Text(UIString.notifySettingsInfo.text(language))
        }
        .disabled(savingNotify)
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
        return date.formatted(date: .abbreviated, time: .shortened)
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
        do {
            let info = try await Task.detached { try ServerProcess.connectDaemon() }.value
            let client = APIClient(socketFD: info.socketFD)
            do {
                let loaded = try await client.fetchMobileNotifications()
                savedNotify = loaded
                notifyDraft = loaded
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
        guard !savingNotify else { return }
        savingNotify = true
        didSaveNotify = false
        notifyError = nil
        defer { savingNotify = false }
        do {
            let info = try await Task.detached { try ServerProcess.connectDaemon() }.value
            let client = APIClient(socketFD: info.socketFD)
            do {
                let saved = try await client.saveMobileNotifications(notifyDraft)
                savedNotify = saved
                notifyDraft = saved
                didSaveNotify = true
                notifyError = nil
            } catch {
                notifyError = error.localizedDescription
            }
            await client.close()
        } catch {
            notifyError = error.localizedDescription
        }
    }

    private func loadProjects() async {
        guard !savingProject else { return }
        savingProject = true
        defer { savingProject = false }
        do {
            let info = try await Task.detached { try ServerProcess.connectDaemon() }.value
            let client = APIClient(socketFD: info.socketFD)
            do {
                let loadedProjects = try await client.listProjects()
                allowed = try await client.remoteProjectInherit()
                projects = loadedProjects
                settingsError = nil
            } catch { settingsError = error.localizedDescription }
            await client.close()
        } catch { settingsError = error.localizedDescription }
    }

    private func setAllowed(_ id: String, _ value: Bool) async {
        guard !savingProject else { return }
        savingProject = true
        defer { savingProject = false }
        do {
            let info = try await Task.detached { try ServerProcess.connectDaemon() }.value
            let client = APIClient(socketFD: info.socketFD)
            do {
                try await client.setRemoteProjectInherit(projectID: id, allow: value)
                allowed[id] = value
                settingsError = nil
            } catch { settingsError = error.localizedDescription }
            await client.close()
        } catch { settingsError = error.localizedDescription }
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
