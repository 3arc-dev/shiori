import AppKit
import ShioriCore
import SwiftUI

enum PeerTab: CaseIterable {
    case receive, targets, access, phone

    var title: UIString {
        switch self {
        case .receive: .peerReceive
        case .targets: .peerTargets
        case .access: .peerAccess
        case .phone: .peerPhone
        }
    }
}

struct PhoneSettingsDraft {
    var projects: [ProjectItem] = []
    var savedAllowed: [String: Bool] = [:]
    var allowed: [String: Bool] = [:]
    var savedExecution: [String: Bool] = [:]
    var execution: [String: Bool] = [:]
    var savedNotify: MobileNotificationsConfig?
    var notifyDraft = MobileNotificationsConfig()
    var projectSave = SettingsSaveState.idle
    var notifySave = SettingsSaveState.idle

    func applyAccess(to projects: [ProjectItem], using client: APIClient) async throws {
        // Apply both confirmed values, even if a previous response was lost
        // and our saved snapshot is stale. Revoke before granting.
        for allow in [false, true] {
            for project in projects {
                let id = project.id
                if (execution[id] == true) == allow {
                    try await client.setExecutionProject(projectID: id, allow: allow)
                }
                if (allowed[id] == true) == allow {
                    try await client.setRemoteProjectInherit(projectID: id, allow: allow)
                }
            }
        }
    }
}

struct PeerSettings: View {
    @Binding var tab: PeerTab
    let language: UILanguage
    let daemonConnected: Bool
    @Binding var phone: PhoneSettingsDraft
    @Bindable var connections: PeerConnections
    let sources: [ThreadItem]
    let selectedSource: ThreadRef?

    var body: some View {
        if !daemonConnected {
            Text(UIString.peerLocal.text(language))
                .foregroundStyle(.secondary)
                .font(.callout)
                .textSelection(.enabled)
                .padding(.horizontal, 24)
                .padding(.top, 8)
        }
        switch tab {
        case .receive:
            ReceiveSettings(language: language, connections: connections) {
                guard !connections.work.busy else { return }
                if connections.current.target != nil { connections.current.select(nil) }
                tab = .targets
            }
        case .targets:
            TargetSettings(language: language, connections: connections, work: connections.work, targets: $connections.targets,
                           current: $connections.current, pairing: $connections.pairing,
                           sources: sources, selectedSource: selectedSource)
        case .access, .phone:
            PeerPreferences(language: language, notifications: tab == .phone, phone: $phone,
                            work: tab == .phone ? connections.notifications : connections.projects)
                .id(tab)
        }
    }
}

extension PeerScope {
    func label(_ language: UILanguage) -> String {
        switch self {
        case .readOnly: UIString.modeReadOnly.text(language)
        case .execute: UIString.peerExecute.text(language)
        case .full: UIString.peerFull.text(language)
        }
    }
}

private func timestamp(_ raw: String, _ language: UILanguage) -> String {
    let fractional = ISO8601DateFormatter()
    fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    guard let date = fractional.date(from: raw) ?? ISO8601DateFormatter().date(from: raw) else { return raw }
    return language.timestamp(date, date: .abbreviated, time: .shortened)
}

// Each operation owns a daemon socket. Canceling a long pull or pairing must not
// disconnect the main session or leave a suspended RPC retaining the view.
@MainActor
private func withPeerClient<Value: Sendable>(
    timeout: Duration = .seconds(60),
    _ operation: @MainActor (APIClient) async throws -> Value
) async throws -> Value {
    try Task.checkCancellation()
    let info = try await Task.detached { try ServerProcess.connectDaemon() }.value
    let client = APIClient(socketFD: info.socketFD)
    let deadline = ContinuousClock().now.advanced(by: timeout)
    let timer = Task {
        try await Task.sleep(until: deadline, clock: .continuous)
        await client.close()
    }
    defer { timer.cancel() }
    do {
        let result = try await withTaskCancellationHandler {
            try Task.checkCancellation()
            return try await operation(client)
        } onCancel: {
            Task { await client.close() }
        }
        await client.close()
        try Task.checkCancellation()
        return result
    } catch {
        await client.close()
        try Task.checkCancellation()
        if ContinuousClock().now >= deadline { throw APIError.transport(UIString.peerTimeout.text(.stored())) }
        throw error
    }
}

struct PeerConfirmation: Identifiable {
    let id = UUID()
    let title: String
    let detail: String
    let destructive: Bool
    let action: @MainActor () -> Void
}

@MainActor @Observable
private final class PeerWork {
    var task: Task<Void, Never>?
    var busy: Bool { task != nil }
    var error: String?
    var confirmation: PeerConfirmation?
    var revision = 0

    func confirm(_ title: String, _ detail: String, destructive: Bool = false,
                 action: @escaping @MainActor () -> Void) {
        guard !busy, confirmation == nil else { return }
        confirmation = PeerConfirmation(title: title, detail: detail, destructive: destructive, action: action)
    }

    func openPairingForm(from selection: TargetSelection, language: UILanguage, action: @escaping @MainActor () -> Void) {
        if selection.prompt.isEmpty && selection.instruction.isEmpty {
            action()
        } else {
            confirm(UIString.peerAddFromURI.text(language), UIString.peerDiscardDraft.text(language),
                    destructive: true, action: action)
        }
    }

    // Until the daemon returns a receipt, navigating away must not drop a
    // pairing decision, a new session ID or the result of a permission answer.
    var awaitingReceipt = false
    var pairingFailure: String?

    func start(awaitReceipt: Bool = false, _ operation: @escaping @MainActor () async throws -> Void) {
        guard !busy else { return }
        awaitingReceipt = awaitReceipt
        error = nil
        revision += 1
        task = Task {
            guard !Task.isCancelled else { return }
            do {
                try await operation()
            } catch {
                if !Task.isCancelled { self.error = error.localizedDescription }
            }
            if !Task.isCancelled { self.awaitingReceipt = false; self.task = nil }
        }
    }

    func cancel() {
        guard !awaitingReceipt else { return }
        revision += 1
        task?.cancel()
        task = nil
        confirmation = nil
    }
}

private struct PeerControls: View {
    let work: PeerWork
    let language: UILanguage
    let reload: () -> Void
    var onCancel: () -> Void = {}

    var body: some View {
        Section {
            HStack {
                Button(UIString.reload.text(language), systemImage: "arrow.clockwise", action: reload)
                    .disabled(work.busy)
                if work.busy {
                    ProgressView().controlSize(.small)
                    if !work.awaitingReceipt {
                        Button(UIString.cancel.text(language)) {
                            work.cancel()
                            work.error = UIString.peerCancelInfo.text(language)
                            onCancel()
                        }
                    }
                }
            }
            if let error = work.error {
                Text(verbatim: error).foregroundStyle(.red).textSelection(.enabled)
            }
        }
    }
}

private struct PeerLifecycle: ViewModifier {
    @Environment(\.scenePhase) private var phase
    @Bindable var work: PeerWork
    let language: UILanguage
    let reload: () -> Void

    func body(content: Content) -> some View {
        content
            .onAppear(perform: reload)
            .onChange(of: phase) {
                if phase == .active && !work.busy && work.confirmation == nil { reload() }
            }
            .onDisappear { work.cancel() }
            .peerConfirmation($work.confirmation, language: language)
    }
}

extension View {
    func peerConfirmation(_ confirmation: Binding<PeerConfirmation?>, language: UILanguage) -> some View {
        sheet(item: confirmation) { item in
            VStack(alignment: .leading, spacing: 16) {
                Text(verbatim: item.title).font(.headline)
                ScrollView {
                    Text(verbatim: item.detail)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                HStack {
                    Spacer()
                    Button(UIString.cancel.text(language)) { confirmation.wrappedValue = nil }
                        .keyboardShortcut(Keymap.current.shortcut("dialog.cancel"))
                    Button(item.title, role: item.destructive ? .destructive : nil) {
                        confirmation.wrappedValue = nil
                        item.action()
                    }
                }
            }
            .padding(24)
            .frame(width: 460, height: 340)
        }
    }
}

private struct PeerPreferences: View {
    let language: UILanguage
    let notifications: Bool
    @Binding var phone: PhoneSettingsDraft
    let work: PeerWork

    private var changes: [ProjectItem] {
        phone.projects.filter {
            (phone.allowed[$0.id] == true) != (phone.savedAllowed[$0.id] == true) ||
            (phone.execution[$0.id] == true) != (phone.savedExecution[$0.id] == true)
        }
    }

    var body: some View {
        Form {
            PeerControls(work: work, language: language, reload: reload, onCancel: resetSavingState)
            if notifications {
                notificationSection
            } else {
                projectSection(.peerExecution, .peerExecutionInfo, $phone.execution)
                projectSection(.peerInherit, .peerInheritInfo, $phone.allowed)
                SettingsSaveRow(language: language, state: $phone.projectSave, changed: !changes.isEmpty) {
                    confirmProjects()
                }
                .disabled(work.busy)
            }
        }
        .modifier(PeerLifecycle(work: work, language: language, reload: reload))
    }

    private var notificationSection: some View {
        Section {
            Toggle(UIString.sendNtfy.text(language), isOn: $phone.notifyDraft.enabled)
            TextField(UIString.ntfyEndpoint.text(language), text: $phone.notifyDraft.endpoint,
                      prompt: Text("https://ntfy.sh/your-topic"))
                .textFieldStyle(.roundedBorder)
            Toggle(UIString.includeProject.text(language), isOn: $phone.notifyDraft.includeProject)
            SettingsSaveRow(language: language, state: $phone.notifySave, changed: phone.savedNotify != phone.notifyDraft) {
                saveNotifications()
            }
            .disabled(work.busy)
        } header: {
            Text(UIString.iphoneNotifications.text(language))
        } footer: {
            Text(UIString.notifySettingsInfo.text(language))
        }
        .disabled(phone.savedNotify == nil)
    }

    private func projectSection(_ title: UIString, _ help: UIString,
                                _ values: Binding<[String: Bool]>) -> some View {
        Section {
            if phone.projects.isEmpty { Text(UIString.peerNoProjects.text(language)) }
            ForEach(phone.projects) { project in
                Toggle(isOn: Binding(
                    get: { values.wrappedValue[project.id] == true },
                    set: { values.wrappedValue[project.id] = $0 }
                )) {
                    VStack(alignment: .leading) {
                        Text(verbatim: project.name)
                        Text(verbatim: project.cwd).font(.caption).foregroundStyle(.secondary)
                    }
                }
            }
        } header: {
            Text(title.text(language))
        } footer: {
            Text(help.text(language))
        }
        .disabled(phone.projectSave == .saving)
    }

    private func resetSavingState() {
        if notifications {
            if phone.notifySave == .saving { phone.notifySave = .idle }
        } else if phone.projectSave == .saving {
            phone.projectSave = .idle
        }
    }

    private func reload() {
        guard !work.busy else { return }
        resetSavingState()
        work.start {
            if notifications {
                let current = try await withPeerClient { try await $0.fetchMobileNotifications() }
                if phone.savedNotify == nil || phone.savedNotify == phone.notifyDraft { phone.notifyDraft = current }
                phone.savedNotify = current
            } else {
                try await refreshProjects()
            }
        }
    }

    private func refreshProjects() async throws {
        let (projects, execution, allowed) = try await withPeerClient { client in
            let projects = try await client.listProjects()
            let execution = try await client.executionProjects()
            return (projects, execution, try await client.remoteProjectInherit())
        }
        // Only replace fields that still match their previous saved values.
        for project in projects {
            let id = project.id
            if (phone.allowed[id] == true) == (phone.savedAllowed[id] == true) {
                phone.allowed[id] = allowed[id]
            }
            if (phone.execution[id] == true) == (phone.savedExecution[id] == true) {
                phone.execution[id] = execution[id]
            }
        }
        phone.projects = projects
        phone.savedAllowed = allowed
        phone.savedExecution = execution
    }

    private func saveNotifications() {
        let draft = phone.notifyDraft
        work.start {
            phone.notifySave = .saving
            do {
                let saved = try await withPeerClient { try await $0.saveMobileNotifications(draft) }
                phone.savedNotify = saved
                if phone.notifyDraft == draft { phone.notifyDraft = saved }
                phone.notifySave = .saved
            } catch {
                if !Task.isCancelled { phone.notifySave = .failed }
                throw error
            }
        }
    }

    private func confirmProjects() {
        let draft = phone
        let projects = changes
        let detail = projects.map { project in
            let execution = draft.execution[project.id] == true ? "✓" : "✗"
            let inherit = draft.allowed[project.id] == true ? "✓" : "✗"
            return "\(project.name) · \(project.cwd)\n\(execution) \(UIString.peerExecution.text(language))\n\(inherit) \(UIString.peerInherit.text(language))"
        }.joined(separator: "\n\n")
        work.confirm(UIString.save.text(language), detail + "\n\n" + UIString.peerExecutionInfo.text(language)
                     + "\n" + UIString.peerInheritInfo.text(language)) {
            work.start(awaitReceipt: true) {
                phone.projectSave = .saving
                do {
                    try await withPeerClient { client in
                        try await draft.applyAccess(to: projects, using: client)
                    }
                    try await refreshProjects()
                    phone.projectSave = .saved
                } catch {
                    if !Task.isCancelled {
                        phone.projectSave = .failed
                        try? await refreshProjects()
                    }
                    throw error
                }
            }
        }
    }
}

private struct ReceiveSettings: View {
    let language: UILanguage
    let connections: PeerConnections
    let addFromURI: @MainActor () -> Void
    @Environment(\.scenePhase) private var phase
    @State private var work = PeerWork()
    @State private var devices: [RemoteDevice] = []
    @State private var pending: [PendingPairing] = []
    @State private var scopes: [String: PeerScope] = [:]
    @State private var pollError: String?
    @State private var needsEnable = false
    @State private var uri: String?
    @State private var qrCode: CGImage?
    @State private var deadline: ContinuousClock.Instant?
    @State private var expired = false

    var body: some View {
        Form {
            PeerControls(work: work, language: language, reload: reload)
            Button(UIString.peerAddFromURI.text(language)) {
                work.openPairingForm(from: connections.current, language: language, action: addFromURI)
            }
            .disabled(work.busy || connections.work.busy)
            Section {
                if let pollError {
                    Text(verbatim: pollError).foregroundStyle(.red)
                } else if pending.isEmpty {
                    Text(UIString.peerNoPending.text(language)).foregroundStyle(.secondary)
                }
                ForEach(pending) { request in
                    pendingRow(request)
                }
            } header: {
                Text(UIString.peerPending.text(language))
            } footer: {
                Text(UIString.peerScopeInfo.text(language))
            }
            .disabled(work.busy)
            pairingSection
            Section {
                if let enabled = connections.writes {
                    LabeledContent(UIString.peerWrites.text(language),
                                   value: (enabled ? UIString.peerReady : .peerOff).text(language))
                    let title = (enabled ? UIString.peerDisableWrites : .peerEnableWrites).text(language)
                    Button(title) {
                        work.confirm(title, UIString.peerWriterNote.text(language)) {
                            connections.refreshWrites(enable: !enabled)
                        }
                    }
                } else if let error = connections.writerError {
                    Text(verbatim: error).foregroundStyle(.red)
                    Button(UIString.reload.text(language)) { connections.refreshWrites() }
                } else {
                    ProgressView().controlSize(.small)
                }
            } footer: {
                Text(UIString.peerWriterNote.text(language))
            }
            .disabled(work.busy || connections.writing)
            .onAppear { connections.refreshWrites() }
            Section {
                if devices.isEmpty { Text(UIString.noPairedDevices.text(language)).foregroundStyle(.secondary) }
                ForEach(devices) { device in
                    deviceRow(device)
                }
            } header: {
                Text(UIString.pairedDevices.text(language))
            } footer: {
                Text(UIString.deliveryInfo.text(language))
                Text(UIString.peerCopyLimit.text(language))
            }
            .disabled(work.busy)
        }
        .modifier(PeerLifecycle(work: work, language: language, reload: reload))
        .task(id: phase) {
            guard phase == .active else { return }
            while !Task.isCancelled {
                do { try await Task.sleep(for: .seconds(3)) } catch { return }
                guard !work.busy else { continue }
                let revision = work.revision
                do {
                    try await refresh()
                } catch {
                    if !Task.isCancelled && revision == work.revision { pollError = error.localizedDescription }
                }
            }
        }
        .task(id: deadline) {
            guard let deadline else { return }
            do { try await Task.sleep(until: deadline, clock: .continuous) } catch { return }
            guard self.deadline == deadline else { return }
            hideCode()
            expired = true
        }
        .onDisappear { hideCode() }
    }

    private var pairingSection: some View {
        Section {
            Text(UIString.peerIssueInfo.text(language))
            if needsEnable { Text(UIString.peerEnableInfo.text(language)) }
            Button((needsEnable ? UIString.peerEnable : .peerIssue).text(language), systemImage: "qrcode") {
                if needsEnable {
                    work.confirm(UIString.peerEnable.text(language), UIString.peerEnableInfo.text(language)) {
                        issueCode(enable: true)
                    }
                } else {
                    issueCode(enable: false)
                }
            }
            .disabled(work.busy)
            if let uri {
                LabeledContent(UIString.peerURI.text(language)) {
                    Text(verbatim: uri).textSelection(.enabled).privacySensitive()
                        .font(.system(.callout, design: .monospaced))
                }
                HStack {
                    Button(UIString.peerCopyURI.text(language)) {
                        guard let deadline, ContinuousClock().now < deadline else {
                            hideCode()
                            expired = true
                            return
                        }
                        copyToPasteboard(uri)
                    }
                    Button(UIString.peerHide.text(language)) { hideCode() }
                }
                Text(UIString.peerCodeInfo.text(language))
                Text(UIString.pairInstructions.text(language))
                if let qrCode {
                    Image(decorative: qrCode, scale: 1)
                        .interpolation(.none).resizable()
                        .frame(width: 224, height: 224)
                        .padding(24).background(.white)
                        .privacySensitive()
                        .accessibilityLabel(UIString.pairQRLabel.text(language))
                    Text(UIString.scanInstructions.text(language))
                } else {
                    Text(UIString.qrDisplayError.text(language))
                }
            } else if expired {
                Text(UIString.qrExpired.text(language)).foregroundStyle(.secondary)
            }
        } header: {
            Text(UIString.pairing.text(language))
        }
    }

    private func pendingRow(_ request: PendingPairing) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(verbatim: request.name).font(.headline)
            Text(verbatim: "\(request.id) · \(UIString.peerExpires.text(language)) \(timestamp(request.expiresAt, language))")
                .font(.caption).foregroundStyle(.secondary)
            Picker(UIString.peerScope.text(language), selection: Binding(
                get: { scopes[request.id] ?? .readOnly },
                set: { scopes[request.id] = $0 }
            )) {
                ForEach(PeerScope.allCases, id: \.self) { scope in
                    Text(scope.label(language)).tag(scope)
                }
            }
            HStack {
                Button(UIString.peerDeny.text(language), role: .destructive) {
                    change { try await $0.decidePairing(id: request.id, approve: false) }
                }
                Button(UIString.peerApprove.text(language)) {
                    let scope = scopes[request.id] ?? .readOnly
                    work.confirm(UIString.peerApprove.text(language),
                                 "\(request.name)\n\(request.id)\n\(scope.label(language))\n\n\(UIString.peerScopeInfo.text(language))") {
                        guard pending.contains(where: { $0.id == request.id }) else { reload(); return }
                        change { try await $0.decidePairing(id: request.id, approve: true, scope: scope) }
                    }
                }
            }
        }
    }

    private func deviceRow(_ device: RemoteDevice) -> some View {
        let name = device.name.isEmpty ? UIString.unnamedDevice.text(language) : device.name
        return VStack(alignment: .leading, spacing: 6) {
            Text(verbatim: name).font(.headline)
            Text(verbatim: device.id).font(.caption).textSelection(.enabled)
            Text(verbatim: deviceTimestampText(device)).font(.caption).foregroundStyle(.secondary)
            if pollError == nil {
                if let stats = device.delivery {
                    Text(verbatim: String(format: UIString.deliveryStats.text(language),
                        (stats.active > 0 ? UIString.deliveryActive : .deliveryIdle).text(language),
                        timestamp(stats.lastAccess, language), stats.batches, stats.sentBytes,
                        stats.interrupted, stats.failed)).font(.caption)
                } else {
                    Text(UIString.deliveryNone.text(language)).font(.caption)
                }
            }
            HStack {
                Menu {
                    ForEach(PeerScope.allCases, id: \.self) { scope in
                        Button(scope.label(language)) {
                            work.confirm(UIString.peerChangeScope.text(language),
                                         "\(name)\n\(device.id)\n\(device.scope.label(language)) → \(scope.label(language))\n\n\(UIString.peerScopeInfo.text(language))") {
                                change { client in
                                    let current = try await client.listRemoteDevices()
                                    guard current.contains(where: { $0.matchesAccessConfirmation(device) }) else { return }
                                    try await client.setRemoteDeviceScope(id: device.id, scope: scope)
                                }
                            }
                        }
                        .disabled(scope == device.scope)
                    }
                } label: {
                    Text(verbatim: "\(UIString.peerScope.text(language)) · \(device.scope.label(language))")
                }
                .fixedSize()
                Spacer()
                Button(UIString.revoke.text(language), role: .destructive) {
                    let detail = name + "\n\n" + UIString.peerCopyLimit.text(language)
                    work.confirm(UIString.revoke.text(language), "\(device.id)\n\n\(detail)", destructive: true) {
                        change { try await $0.revokeRemoteDevice(id: device.id) }
                    }
                }
            }
        }
    }

    private func deviceTimestampText(_ device: RemoteDevice) -> String {
        let created = timestamp(device.createdAt, language)
        if let lastSeen = device.lastSeenAt, !lastSeen.isEmpty {
            return String(format: UIString.lastConnectedPaired.text(language), timestamp(lastSeen, language), created)
        }
        return String(format: UIString.pairedAt.text(language), created)
    }

    private func hideCode() {
        uri = nil
        qrCode = nil
        deadline = nil
    }

    private func issueCode(enable: Bool, token: String = "check") {
        work.start {
            let expiry = ContinuousClock().now.advanced(by: .seconds(300))
            do {
                let value = try await withPeerClient { client in
                    if enable { return try await client.enableRemoteAndPair() }
                    return try await client.createRemotePairingURI(replacementToken: token)
                }
                needsEnable = false
                expired = false
                uri = value
                qrCode = makePairingQRCode(value)
                deadline = expiry
            } catch let replacement as APIClient.PairingReplacement {
                guard !Task.isCancelled else { return }
                needsEnable = false
                work.confirmation = PeerConfirmation(title: UIString.peerIssue.text(language),
                                                     detail: UIString.peerReplace.text(language), destructive: true) {
                    // The daemon can invalidate the code even if its reply is lost.
                    hideCode()
                    issueCode(enable: false, token: replacement.token)
                }
            } catch APIError.rpc("remote_disabled", _) {
                hideCode()
                needsEnable = true
            } catch {
                throw APIError.transport(UIString.qrCreateError.text(language))
            }
        }
    }

    private func updatePending(_ requests: [PendingPairing]) {
        let ids = Set(requests.map(\.id))
        if requests.contains(where: { item in !pending.contains(where: { $0.id == item.id }) }) {
            hideCode()
        }
        scopes = scopes.filter { ids.contains($0.key) }
        pending = requests
    }

    private func refresh() async throws {
        let revision = work.revision
        try await withPeerClient { client in
            let requests = try await client.listPendingPairings()
            guard !Task.isCancelled, revision == work.revision else { return }
            updatePending(requests)
            let registered = try await client.listRemoteDevices()
            guard !Task.isCancelled, revision == work.revision else { return }
            devices = registered
            pollError = nil
        }
    }

    private func reload() {
        work.start { try await refresh() }
    }

    private func change(_ operation: @escaping @MainActor (APIClient) async throws -> Void) {
        work.start {
            do {
                try await withPeerClient(operation)
            } catch {
                if !Task.isCancelled { try? await refresh() }
                throw error
            }
            try await refresh()
        }
    }
}

private extension ProviderKind {
    var peerModes: [PermissionMode] {
        switch self {
        case .codex: [.sandboxReadOnly, .sandboxWorkspaceWrite, .inherit]
        case .pi: [.toolsReadOnly, .inherit]
        case .agy: [.agyPlan, .agyAcceptEdits, .agyAuto, .inherit]
        case .claude: [.claudePlan, .claudeAcceptEdits, .claudeAuto, .inherit]
        case .cursor: [.cursorAsk, .cursorPlan, .cursorSandbox, .inherit]
        }
    }
}

enum TargetPage { case run, sessions, handoff, sync }

// Replace the entire selection, including drafts and outstanding approvals, on a device change.
struct TargetSelection {
    var target: PeerTarget?
    var page = TargetPage.run
    var check: PeerCheck?
    var sync: PeerSyncStatus?
    var projectID = ""
    var provider = ProviderKind.codex
    var mode = PermissionMode.sandboxReadOnly
    var prompt = ""
    var sessionID = ""
    var session: PeerSession?
    var sessionRevision: Int?
    var problem: String?
    private var failedRuns: [PeerTarget: (id: String, warning: String)] = [:]
    private var unknownTargets: Set<PeerTarget> = []
    var unknown: Bool {
        get { target.map(unknownTargets.contains) ?? false }
        set {
            guard let target else { return }
            if newValue { unknownTargets.insert(target) } else { unknownTargets.remove(target) }
        }
    }
    var source: ThreadRef?
    var snapshot = false
    var turns = 3
    var instruction = ""
    var saved: [SavedHandoff]?
    var review: PeerHandoff?
    // Keep only the receipt ID across target switches, never the draft text.
    private var unresolved: [PeerTarget: String] = [:]
    var checkRequired: String? {
        get { target.flatMap { unresolved[$0] } }
        set { if let target { unresolved[target] = newValue } }
    }

    mutating func select(_ next: PeerTarget?) {
        if let target {
            failedRuns[target] = problem.map { (sessionID, $0) }
        }
        let runs = failedRuns
        let pending = unresolved
        let unknown = unknownTargets
        self = TargetSelection()
        target = next
        unresolved = pending
        unknownTargets = unknown
        failedRuns = runs
        if let next, let run = runs[next] {
            sessionID = run.id
            problem = run.warning
            page = .sessions
        }
    }

    mutating func recordHandoff(_ receipt: PeerHandoff) {
        review = receipt
        checkRequired = receipt.state == "unknown" ? receipt.handoffId : nil
    }

    mutating func openChild(_ child: String) {
        if sessionID != child { problem = nil }
        sessionID = child
        session = nil
        page = .sessions
    }
}

// The app owns the selection and acknowledgement, even when Settings closes.
// Pairing codes stay in the view and are never stored with the selection.
@MainActor @Observable
final class PeerConnections {
    @ObservationIgnored private var liveControls: [ThreadRef: LiveControl] = [:]

    func control(for ref: ThreadRef) -> LiveControl? {
        if let control = liveControls[ref] { return control }
        guard let root = try? ServerProcess.stateRoot() else { return nil }
        let control = LiveControl(root: URL(fileURLWithPath: root), ref: ref)
        liveControls[ref] = control
        return control
    }

    fileprivate let work = PeerWork()
    fileprivate let projects = PeerWork()
    fileprivate let notifications = PeerWork()
    fileprivate var targets: [PeerTarget] = []
    fileprivate var current = TargetSelection()
    fileprivate var pairing = false
    fileprivate var writes: Bool?
    fileprivate var writerError: String?
    fileprivate var writing = false

    // A second visit must not read stale status while a change is pending.
    fileprivate func refreshWrites(enable: Bool? = nil) {
        guard !writing else { return }
        writes = nil
        writerError = nil
        writing = true
        Task {
            defer { writing = false }
            do {
                writes = try await withPeerClient { try await $0.handoffWrites(enable: enable) }
            } catch {
                writerError = error.localizedDescription
            }
        }
    }
}

private struct TargetSettings: View {
    let language: UILanguage
    let connections: PeerConnections
    let work: PeerWork
    @Binding var targets: [PeerTarget]
    @Binding var current: TargetSelection
    @Binding var pairing: Bool
    let sources: [ThreadItem]
    let selectedSource: ThreadRef?
    @State private var alias = ""
    @State private var uri = ""
    @State private var deviceName = ProcessInfo.processInfo.hostName
    @State private var pulling = false

    var body: some View {
        Form {
            PeerControls(work: work, language: language, reload: reload, onCancel: {
                pairing = false
                pulling = false
            })
            if let failure = work.pairingFailure {
                Text(verbatim: failure).foregroundStyle(.red).textSelection(.enabled)
            }
            if work.busy && (pairing || pulling) {
                Text((pairing ? UIString.peerWaiting : .peerBusy).text(language))
                if !work.awaitingReceipt {
                    Text(UIString.peerCancelInfo.text(language)).foregroundStyle(.secondary)
                }
            }
            Button(UIString.peerAddFromURI.text(language)) {
                work.openPairingForm(from: current, language: language) { select(nil) }
            }
            .disabled(work.busy || current.target == nil)
            if !targets.isEmpty {
                Picker(UIString.peerTarget.text(language), selection: Binding(
                    get: { current.target?.name ?? "" },
                    set: { name in select(targets.first { $0.name == name }) }
                )) {
                    Text(UIString.peerAdd.text(language)).tag("")
                    ForEach(targets, id: \.name) { target in
                        Text(verbatim: target.name).tag(target.name)
                    }
                }
                .pickerStyle(.radioGroup)
                .disabled(work.busy)
            }
            if let target = current.target {
                connectionSection(target)
                Picker(UIString.computers.text(language), selection: $current.page) {
                    Text(UIString.peerRuns.text(language)).tag(TargetPage.run)
                    Text(UIString.peerSessionList.text(language)).tag(TargetPage.sessions)
                    Text(UIString.peerHandoff.text(language)).tag(TargetPage.handoff)
                    Text(UIString.peerSyncTab.text(language)).tag(TargetPage.sync)
                }
                .pickerStyle(.segmented)
                .labelsHidden()
                .disabled(work.busy)
                if current.unknown {
                    Text(UIString.peerUnknown.text(language)).foregroundStyle(.orange)
                }
                switch current.page {
                case .run:
                    runSection(target)
                case .sessions:
                    sessionSection(target)
                case .handoff:
                    handoffSection(target)
                case .sync:
                    syncSection(target)
                }
            } else {
                if !targets.isEmpty { Text(UIString.peerPickTarget.text(language)) }
                pairSection
            }
        }
        .modifier(PeerLifecycle(work: work, language: language, reload: reload))
        .onDisappear { uri = "" }
    }

    private var validPair: Bool {
        alias.wholeMatch(of: /[A-Za-z0-9][A-Za-z0-9_.-]{0,63}/) != nil &&
        !targets.contains(where: { $0.name == alias }) &&
        (1...128).contains(deviceName.utf8.count) &&
        deviceName == deviceName.trimmingCharacters(in: .whitespacesAndNewlines) &&
        !deviceName.unicodeScalars.contains {
            ($0.properties.generalCategory == .control || $0.properties.generalCategory == .format)
                && $0.value != 0x200c && $0.value != 0x200d
        } &&
        !uri.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private var pairSection: some View {
        Section {
            TextField(UIString.peerAlias.text(language), text: $alias)
            TextField(UIString.peerDeviceName.text(language), text: $deviceName)
            SecureField(UIString.peerURI.text(language), text: $uri).privacySensitive()
            Button(UIString.peerAdd.text(language)) { pair() }
                .disabled(!validPair || work.busy)
        } header: {
            Text(UIString.pairing.text(language))
        } footer: {
            Text(UIString.peerPairHelp.text(language))
        }
        .disabled(pairing && work.busy)
    }

    private func pair() {
        guard validPair, !work.busy else { return }
        let name = alias
        let secret = uri.trimmingCharacters(in: .whitespacesAndNewlines)
        let displayName = deviceName
        uri = ""
        pairing = true
        work.pairingFailure = nil
        work.start(awaitReceipt: true) {
            let target: PeerTarget
            do {
                target = try await withPeerClient(timeout: .seconds(360)) {
                    try await $0.pairTarget(name: name, uri: secret, deviceName: displayName)
                }
            } catch {
                guard !Task.isCancelled else { return }
                pairing = false
                var hint = UIString.peerPairFailed.text(language)
                if case APIError.rpc(_, let detail) = error, !detail.contains(secret) {
                    hint += "\n" + detail
                }
                work.pairingFailure = hint
                work.awaitingReceipt = false
                try? await refresh()
                return
            }
            work.awaitingReceipt = false
            pairing = false
            alias = ""
            current.select(target)
            try await refresh()
        }
    }

    private func connectionSection(_ target: PeerTarget) -> some View {
        Section {
            Text(verbatim: "\(target.name) · \(target.machineId)").textSelection(.enabled)
            LabeledContent(UIString.peerAtPair.text(language), value: target.scope.label(language))
            if let check = current.check {
                LabeledContent(UIString.peerCurrent.text(language), value: check.scope.label(language))
            }
            HStack {
                Button(UIString.peerCheck.text(language), action: reload)
                Spacer()
                Button(UIString.peerRemove.text(language), role: .destructive) {
                    work.confirm(UIString.peerRemove.text(language),
                                 "\(target.name) · \(target.machineId)\n\(target.deviceId)\n\n\(UIString.peerRemoveInfo.text(language))",
                                 destructive: true) {
                        work.start {
                            try await withPeerClient { try await $0.removeTarget(target) }
                            current.select(nil)
                            targets.removeAll { $0 == target }
                            try await refresh()
                        }
                    }
                }
            }
            .disabled(work.busy)
        } header: {
            Text(UIString.peerTarget.text(language))
        } footer: {
            Text(UIString.peerCheckInfo.text(language))
        }
    }

    private func select(_ target: PeerTarget?) {
        guard !work.busy, current.target != target else { return }
        uri = ""
        alias = ""
        current.select(target)
        reload()
    }

    private func reload() {
        guard !work.busy else { return }
        pairing = false
        pulling = false
        work.start { try await refresh() }
    }

    private func refresh() async throws {
        current.session = nil
        current.sync = nil
        do {
            targets = try await withPeerClient { try await $0.listTargets() }
        } catch {
            if !Task.isCancelled { current.check = nil }
            throw error
        }
        guard let target = current.target else { return }
        guard targets.contains(target) else {
            current.select(nil)
            throw APIError.invalidResponse(UIString.peerMismatch.text(language))
        }
        do {
            let statuses = try await withPeerClient { try await $0.syncStatus() }
            current.sync = statuses.first {
                $0.name == target.name && $0.deviceId == target.deviceId && $0.machineId == target.machineId
            }
        } catch {
            try Task.checkCancellation()
            work.error = error.localizedDescription
        }
        try await checkConnection(target)
        if !current.sessionID.isEmpty { try await fetchSession(target, id: current.sessionID) }
    }

    private func checkConnection(_ target: PeerTarget) async throws {
        do {
            let check = try await withPeerClient(timeout: .seconds(130)) { try await $0.checkTarget(target) }
            guard check.machineId == target.machineId else {
                throw APIError.invalidResponse(UIString.peerMismatch.text(language))
            }
            current.check = check
            if !check.projects.contains(where: { $0.id == current.projectID }) { current.projectID = "" }
        } catch {
            if !Task.isCancelled { current.check = nil }
            throw error
        }
    }

    @ViewBuilder
    private func projectControls(_ check: PeerCheck) -> some View {
        Picker(UIString.peerProject.text(language), selection: $current.projectID) {
            Text(UIString.peerSelect.text(language)).tag("")
            ForEach(check.projects) { project in
                Text(verbatim: "\(project.name) · \(project.cwd)").tag(project.id)
            }
        }
        Picker(UIString.provider.text(language), selection: Binding(
            get: { current.provider },
            set: { provider in
                current.provider = provider
                current.mode = provider.peerModes[0]
            }
        )) {
            ForEach(ProviderKind.allCases) { provider in
                Text(verbatim: provider.displayName).tag(provider)
            }
        }
        Picker(UIString.permissionMode.text(language), selection: $current.mode) {
            ForEach(current.provider.peerModes) { mode in
                Text(mode.localizedSettingsLabel(for: current.provider, language: language)).tag(mode)
            }
        }
        if current.mode == .inherit {
            Text(UIString.peerRunInherit.text(language)).foregroundStyle(.secondary)
        }
    }

    @ViewBuilder
    private func runSection(_ target: PeerTarget) -> some View {
        if let check = current.check {
            if !check.scope.canRun {
                Text(UIString.peerReadOnlyInfo.text(language))
            } else if check.projects.isEmpty {
                Text(UIString.peerNoProjects.text(language))
            } else {
                Section {
                    projectControls(check)
                    TextField(UIString.message.text(language), text: $current.prompt, axis: .vertical)
                        .lineLimit(3...10)
                        .textFieldStyle(.roundedBorder)
                    Button(UIString.peerRun.text(language)) {
                        if let project = check.projects.first(where: { $0.id == current.projectID }) {
                            confirmRun(target, project: project)
                        }
                    }
                    .buttonStyle(.borderedProminent)
                    .disabled(work.busy || current.projectID.isEmpty ||
                              current.prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                } header: {
                    Text(UIString.newSession.text(language))
                }
            }
        }
    }

    private func confirmRun(_ target: PeerTarget, project: PeerProject) {
        let provider = current.provider
        let mode = current.mode
        let prompt = current.prompt
        guard current.check?.scope.canRun == true, provider.peerModes.contains(mode) else { return }
        let detail = """
        \(UIString.peerTarget.text(language)) · \(target.name) (\(target.machineId))
        \(UIString.peerProject.text(language)) · \(project.name)
        \(project.cwd)
        \(provider.displayName) · \(mode.localizedSettingsLabel(for: provider, language: language))

        \(prompt)
        """
        work.confirm(UIString.peerRun.text(language), detail) {
            work.start(awaitReceipt: true) {
                current.sessionID = ""
                current.session = nil
                current.problem = nil
                current.unknown = false
                let result: PeerRun
                do {
                    result = try await withPeerClient(timeout: .seconds(90)) {
                        try await $0.runTarget(target, projectID: project.id, provider: provider,
                                               prompt: prompt, permissionMode: mode)
                    }
                } catch {
                    guard !Task.isCancelled else { return }
                    current.unknown = true
                    work.awaitingReceipt = false
                    current.page = .sessions
                    try? await refresh()
                    throw error
                }
                work.awaitingReceipt = false
                current.sessionID = result.id
                current.session = nil
                current.page = .sessions
                current.problem = result.sent ? nil : [UIString.peerProblem.text(language), result.problem]
                    .compactMap { $0 }.joined(separator: "\n")
                if result.sent && current.prompt == prompt && current.provider == provider &&
                    current.projectID == project.id && current.mode == mode {
                    current.prompt = ""
                }
                try await fetchSession(target, id: result.id)
                try await checkConnection(target)
            }
        }
    }

    @ViewBuilder
    private func sessionSection(_ target: PeerTarget) -> some View {
        let sessions = current.check?.sessions ?? []
        Section {
            if sessions.isEmpty && current.sessionID.isEmpty {
                Text(UIString.peerEmptySessions.text(language)).foregroundStyle(.secondary)
            } else {
                Picker(UIString.thread.text(language), selection: Binding(
                    get: { current.sessionID },
                    set: { id in
                        guard !work.busy else { return }
                        current.sessionID = id
                        current.session = nil
                        current.problem = nil
                        if !id.isEmpty { work.start { try await fetchSession(target, id: id) } }
                    }
                )) {
                    Text(UIString.peerSelect.text(language)).tag("")
                    if !current.sessionID.isEmpty && !sessions.contains(where: { $0.id == current.sessionID }) {
                        Text(verbatim: current.sessionID).tag(current.sessionID)
                    }
                    ForEach(sessions) { session in
                        Text(verbatim: "\(session.title) · \(session.provider) · \(statusLabel(session.status)) · \(session.id)")
                            .tag(session.id)
                    }
                }
                .disabled(work.busy)
            }
            if !current.sessionID.isEmpty {
                Text(verbatim: current.sessionID).textSelection(.enabled)
                if let problem = current.problem {
                    Text(verbatim: problem).foregroundStyle(.orange).textSelection(.enabled)
                }
                Button(UIString.peerRecheck.text(language)) { reload() }
                    .disabled(work.busy)
            }
        } header: {
            Text(UIString.peerSessions.text(language))
        }

        let ref = ThreadRef(machineId: target.machineId, threadId: current.sessionID)
        let control = current.sessionID.isEmpty ? nil : connections.control(for: ref)
        if let control {
            LiveStorageNotice(control: control, language: language)
            if !control.storageFailed, let operation = control.pending {
                let fresh = current.session?.id == ref.threadId && current.sessionRevision == control.revision
                LiveReceipt(control: control, operation: operation, language: language,
                            checked: fresh ? ref : nil, deviceId: target.deviceId)
            }
        }
        if let session = current.session {
            Section {
                Text(verbatim: "\(session.title) · \(session.provider) · \(statusLabel(session.status))")
                if session.truncated { Text(UIString.peerShortened.text(language)).foregroundStyle(.secondary) }
                Text(verbatim: session.output ?? UIString.peerNoResult.text(language))
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
            } header: {
                Text(UIString.peerResult.text(language))
            }

            ForEach(session.approvals) { approval in
                Section {
                    Text(verbatim: language.approvalTitle(approval.title)).textSelection(.enabled)
                    if let danger = approval.danger { PeerDangerLabel(danger: danger, language: language) }
                    if let summary = approval.approvalSummary { Text(verbatim: language.approvalMessage(summary)) }
                    if let reason = approval.approvalReason { Text(verbatim: language.approvalMessage(reason)) }
                    if let command = approval.command {
                        Text(verbatim: command).font(.system(.body, design: .monospaced))
                            .textSelection(.enabled)
                    }
                    if current.check?.scope == .full, session.canAnswer, let turn = session.turnId, !turn.isEmpty {
                        ForEach(approval.options) { option in
                            Button {
                                confirmAnswer(target, session: session, turn: turn, approval: approval, option: option)
                            } label: {
                                Text(verbatim: option.remoteLabel(language))
                            }
                            .disabled(work.busy || control?.locked != false)
                        }
                    } else {
                        Text(UIString.peerAnswerInfo.text(language)).foregroundStyle(.secondary)
                    }
                } header: {
                    Text(UIString.peerAnswer.text(language))
                }
            }
        }
    }

    private func statusLabel(_ status: String) -> String {
        ThreadStatus(rawValue: status)?.localizedContentLabel(language) ?? status
    }

    private func fetchSession(_ target: PeerTarget, id: String) async throws {
        let ref = ThreadRef(machineId: target.machineId, threadId: id)
        let revision = connections.control(for: ref)?.revision
        let session = try await withPeerClient { try await $0.targetSession(target, id: id) }
        guard session.id == id else { throw APIError.invalidResponse(UIString.peerMismatch.text(language)) }
        current.session = session
        current.sessionRevision = revision
    }

    private func confirmAnswer(_ target: PeerTarget, session: PeerSession, turn: String,
                               approval: PeerApproval, option: PeerOption) {
        let detail = """
        \(target.name) · \(target.machineId)
        \(session.title) · \(session.id)
        \(language.approvalTitle(approval.title))
        \(approval.danger.map(language.approvalInsight) ?? "")
        \(language.approvalMessage(approval.approvalSummary ?? ""))
        \(language.approvalMessage(approval.approvalReason ?? ""))
        \(approval.command ?? "")

        \(UIString.peerOption.text(language)) · \(option.remoteLabel(language))
        """
        work.confirm(UIString.peerAnswer.text(language), detail) {
            guard current.target == target, current.check?.scope == .full, session.canAnswer,
                  current.session?.id == session.id, current.session?.turnId == turn else { return }
            let op = LiveOperation(answerOn: target, session: session, turn: turn,
                                   requestId: approval.requestId, optionId: option.optionId)
            let ref = ThreadRef(machineId: target.machineId, threadId: session.id)
            work.start(awaitReceipt: true) {
                guard let control = connections.control(for: ref), !control.locked else {
                    throw APIError.invalidResponse(language.liveProblem("unknown"))
                }
                current.session = nil
                do {
                    try await withPeerClient { client in
                        guard control.begin(op) else { throw APIError.invalidResponse(language.liveProblem("unknown")) }
                        do {
                            try await client.answerTarget(target, id: session.id, turnID: turn,
                                                          requestID: approval.requestId, optionID: option.optionId)
                            control.finish(op, response: LiveOutcome(outcome: "accepted"))
                        } catch {
                            control.finish(op, response: LiveControl.localRejection(error))
                            throw error
                        }
                    }
                } catch {
                    guard !Task.isCancelled else { return }
                    work.awaitingReceipt = false
                    try? await fetchSession(target, id: session.id)
                    throw error
                }
                work.awaitingReceipt = false
                try await fetchSession(target, id: session.id)
                try await checkConnection(target)
            }
        }
    }

    private func syncSection(_ target: PeerTarget) -> some View {
        Section {
            Text(UIString.peerSyncInfo.text(language))
            if let status = current.sync {
                Toggle(UIString.peerAuto.text(language), isOn: Binding(
                    get: { status.enabled },
                    set: { enabled in
                        if enabled {
                            confirmSync(target, automatic: true)
                        } else {
                            sync(target, enabled: false)
                        }
                    }
                ))
                .disabled(work.busy)
                LabeledContent(UIString.peerLast.text(language),
                               value: status.lastSuccess.flatMap { $0.isEmpty ? nil : timestamp($0, language) } ?? UIString.peerNever.text(language))
                LabeledContent(UIString.peerImported.text(language), value: String(status.imported))
                if let problem = status.lastError, !problem.isEmpty {
                    Text(verbatim: "\(UIString.peerSyncFailed.text(language)) · \(problem)")
                        .foregroundStyle(.red).textSelection(.enabled)
                }
                if status.running { Text(UIString.peerBusy.text(language)) }
                Button(UIString.peerPull.text(language)) { confirmSync(target, automatic: false) }
                    .disabled(work.busy || status.running)
                Text(UIString.peerSyncWait.text(language)).foregroundStyle(.secondary)
            } else {
                Text(UIString.peerNoSync.text(language)).foregroundStyle(.secondary)
            }
        } header: {
            Text(UIString.peerSync.text(language))
        } footer: {
            Text(UIString.peerRepair.text(language))
        }
    }

    private func confirmSync(_ target: PeerTarget, automatic: Bool) {
        let title = (automatic ? UIString.peerEnableSync : .peerPull).text(language)
        work.confirm(title, "\(target.name) · \(target.machineId)\n\n\(UIString.peerSyncInfo.text(language))") {
            sync(target, enabled: automatic ? true : nil)
        }
    }

    private func sync(_ target: PeerTarget, enabled: Bool?) {
        guard !work.busy else { return }
        pulling = enabled == nil
        work.start {
            do {
                let status: PeerSyncStatus
                if let enabled {
                    status = try await withPeerClient { try await $0.setHistorySync(target, enabled: enabled) }
                } else {
                    status = try await withPeerClient(timeout: .seconds(31 * 60)) { try await $0.pullHistory(target) }
                }
                guard status.name == target.name, status.machineId == target.machineId,
                      status.deviceId == target.deviceId else {
                    throw APIError.invalidResponse(UIString.peerMismatch.text(language))
                }
                current.sync = status
                pulling = false
            } catch {
                guard !Task.isCancelled else { return }
                pulling = false
                try? await refresh()
                throw error
            }
        }
    }
}

private extension TargetSettings {
    @ViewBuilder
    func handoffSection(_ target: PeerTarget) -> some View {
        if let value = current.review {
            reviewHandoff(target, value)
        } else if let id = current.checkRequired {
            Section {
                Text(verbatim: id).textSelection(.enabled)
                Text(UIString.peerHandoffRecovery.text(language)).foregroundStyle(.orange)
                Button(UIString.peerCheckHandoff.text(language)) { checkHandoff(target, id: id) }
            }
            .disabled(work.busy)
        } else {
            if let check = current.check {
                if !check.scope.canRun {
                    Text(UIString.peerReadOnlyInfo.text(language))
                } else if check.projects.isEmpty {
                    Text(UIString.peerNoProjects.text(language))
                } else {
                    handoffForm(target, check: check)
                }
            }
            Section {
                Button(UIString.peerLoadHandoffs.text(language)) {
                    work.start {
                        current.saved = try await withPeerClient(timeout: .seconds(120)) {
                            try await $0.savedHandoffs(target)
                        }
                    }
                }
                if let saved = current.saved {
                    if saved.isEmpty { Text(UIString.peerEmptyHandoffs.text(language)) }
                    ForEach(saved) { item in
                        HStack {
                            VStack(alignment: .leading) {
                                Text(timestamp(item.createdAt, language))
                                Text(verbatim: item.sourceId + "\n" + item.handoffId)
                                    .font(.caption).textSelection(.enabled)
                            }
                            Spacer()
                            Button(UIString.peerCheckHandoff.text(language)) { checkHandoff(target, id: item.handoffId) }
                        }
                    }
                }
            } header: {
                Text(UIString.peerSavedHandoffs.text(language))
            }
            .disabled(work.busy)
        }
    }

    func handoffForm(_ target: PeerTarget, check: PeerCheck) -> some View {
        let eligible = sources.filter {
            $0.ref != nil && $0.ref?.machineId != target.machineId &&
            $0.rewindTurnId == nil && $0.effectiveQueuedCount == 0 &&
            ($0.status == .idle || $0.status == .stopped) && ($0.finishedTurnCount ?? 0) > 0
        }
        let source = eligible.first { $0.ref == current.source }
        return Section {
            Picker(UIString.peerSource.text(language), selection: Binding(
                get: { source?.ref },
                set: { current.source = $0; current.snapshot = false }
            )) {
                Text(UIString.peerSelect.text(language)).tag(ThreadRef?.none)
                ForEach(eligible, id: \.ref) { item in
                    Text(verbatim: "\(item.title) · #:\(item.shortId ?? item.id)").tag(item.ref)
                }
            }
            if let source, let ref = source.ref {
                Text(verbatim: "\(ref.machineId)\n\(ref.threadId)").font(.caption).textSelection(.enabled)
                if source.readOnly {
                    Toggle(UIString.peerSnapshot.text(language), isOn: $current.snapshot)
                }
            }
            Stepper("\(UIString.peerRecent.text(language)) · \(current.turns)", value: $current.turns, in: 1...3)
            projectControls(check)
            TextField(UIString.peerNext.text(language), text: $current.instruction, axis: .vertical)
                .lineLimit(3...10).textFieldStyle(.roundedBorder)
            Button(UIString.peerReviewHandoff.text(language)) {
                guard let source, let ref = source.ref, !source.readOnly || current.snapshot else { return }
                let draft = current
                work.start(awaitReceipt: true) {
                    let result = try await withPeerClient(timeout: .seconds(120)) {
                        try await $0.prepareHandoff(target, source: ref, snapshot: source.readOnly, turns: draft.turns,
                                                    projectID: draft.projectID, provider: draft.provider,
                                                    permissionMode: draft.mode, instruction: draft.instruction)
                    }
                    guard result.sourceId == ref.threadId, result.sourceMachineId == ref.machineId,
                          result.projectId == draft.projectID, result.provider == draft.provider.rawValue,
                          result.permissionMode == draft.mode.rawValue, result.state == "preview" else {
                        throw APIError.invalidResponse(UIString.peerMismatch.text(language))
                    }
                    current.recordHandoff(result)
                    current.saved = nil
                }
            }
            .buttonStyle(.borderedProminent)
            .disabled(source == nil || (source?.readOnly == true && !current.snapshot) || current.projectID.isEmpty ||
                      current.instruction.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
        } header: {
            Text(UIString.peerHandoff.text(language))
        } footer: {
            Text(UIString.peerHandoffHint.text(language))
        }
        .disabled(work.busy)
        .onAppear {
            if current.source == nil, eligible.contains(where: { $0.ref == selectedSource }) {
                current.source = selectedSource
            }
        }
    }

    func checkHandoff(_ target: PeerTarget, id: String) {
        work.start(awaitReceipt: true) {
            current.review = nil
            current.checkRequired = id
            let result = try await withPeerClient(timeout: .seconds(120)) {
                try await $0.targetHandoff(target, id: id, action: .check)
            }
            current.recordHandoff(result)
        }
    }

    func reviewHandoff(_ target: PeerTarget, _ v: PeerHandoff) -> some View {
        let destination = """
        \(target.name) · \(target.machineId)
        \(v.projectId) · \(v.provider) · \(v.permissionMode)
        \(([v.cwd] + (v.additionalDirs ?? [])).joined(separator: "\n"))
        Git · \(v.revision ?? "—") · \(v.worktree)
        """
        let state: UIString = switch v.state {
        case "preview": .peerPreviewStatus
        case "missing": .peerMissingStatus
        case "pending": .peerPendingStatus
        case "accepted": .peerAcceptedStatus
        case "changed": .peerChangedStatus
        case "sent": .peerSentStatus
        case "deleted": .peerDeletedStatus
        default: .peerHandoffRecovery
        }
        return Section {
            Text(state.text(language)).font(.headline)
            if let problem = v.problem {
                Text(verbatim: problem).foregroundStyle(.red).textSelection(.enabled)
            }
            Text(verbatim: "\(UIString.peerSource.text(language)) · \(v.sourceMachineId)\n\(v.sourceId) · #\(v.sourceSequence)\n\(v.lastTurnId)")
                .textSelection(.enabled).font(.caption)
            if v.snapshot { Text(UIString.peerSnapshot.text(language)).foregroundStyle(.orange) }
            Text(verbatim: destination).textSelection(.enabled)
            Text(verbatim: "\(v.handoffId) · \(v.size) B\nSHA-256 · \(v.digest)")
                .textSelection(.enabled).font(.caption)
            if v.omitted { Text(UIString.peerOmitted.text(language)).foregroundStyle(.secondary) }
            ScrollView {
                Text(verbatim: v.prompt).textSelection(.enabled).frame(maxWidth: .infinity, alignment: .leading)
            }
            .frame(height: 220)
            .privacySensitive()
            Text(UIString.peerHandoffWarning.text(language)).foregroundStyle(.secondary)
            if let child = v.id {
                Text(verbatim: "\(UIString.peerChild.text(language)) · \(child)").textSelection(.enabled)
                if v.state != "deleted" {
                    Button(UIString.contentOpenSession.text(language)) {
                        current.openChild(child)
                        work.start { try await fetchSession(target, id: child) }
                    }
                }
            }
            if let action = v.nextAction {
                let title = (action == .send ? UIString.peerSendHandoff : .peerAcceptHandoff).text(language)
                Button(title) {
                    let detail = "\(destination)\n\(v.id ?? v.handoffId)\n\n\(UIString.peerHandoffWarning.text(language))\n\n\(v.prompt)"
                    work.confirm(title, detail) {
                        guard current.target == target, current.review?.handoffId == v.handoffId else { return }
                        work.start(awaitReceipt: true) {
                            current.review = nil
                            current.checkRequired = v.handoffId
                            let result = try await withPeerClient(timeout: .seconds(120)) {
                                try await $0.targetHandoff(target, id: v.handoffId, action: action, reviewed: v)
                            }
                            current.recordHandoff(result)
                        }
                    }
                }
                .buttonStyle(.borderedProminent)
            }
            Button(UIString.peerCheckHandoff.text(language)) { checkHandoff(target, id: v.handoffId) }
            if current.checkRequired == nil {
                Button(UIString.peerNewPreview.text(language)) { current.review = nil }
            }
        } header: {
            Text(UIString.peerReviewHandoff.text(language))
        }
        .disabled(work.busy)
    }
}
