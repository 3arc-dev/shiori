import AppKit
import ShioriCore
import SwiftUI

enum PeerTab: CaseIterable {
    case receive, targets, phone

    var title: UIString {
        switch self {
        case .receive: .peerReceive
        case .targets: .peerTargets
        case .phone: .peerPhone
        }
    }
}

struct PhoneSettingsDraft {
    var savedNotify: MobileNotificationsConfig?
    var notifyDraft = MobileNotificationsConfig()
    var notifySave = SettingsSaveState.idle
}

struct PeerSettings: View {
    @Binding var tab: PeerTab
    let language: UILanguage
    let daemonConnected: Bool
    @Binding var phone: PhoneSettingsDraft
    let connections: PeerConnections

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
            ReceiveSettings(language: language, connections: connections)
        case .targets:
            MachineSettings(language: language, connections: connections, work: connections.work)
        case .phone:
            PeerPreferences(language: language, phone: $phone, work: connections.notifications)
        }
    }
}

var systemMachineName: String {
    defaultMachineName(Host.current().localizedName ?? ProcessInfo.processInfo.hostName)
}

// Match the daemon's ValidDeviceName for names supplied by macOS.
func defaultMachineName(_ raw: String) -> String {
    var name = ""
    for scalar in raw.trimmingCharacters(in: .whitespacesAndNewlines).unicodeScalars {
        switch scalar.properties.generalCategory {
        case .control, .format, .privateUse, .surrogate, .unassigned, .lineSeparator, .paragraphSeparator:
            guard scalar.value == 0x200C || scalar.value == 0x200D else { continue }
        default: break
        }
        guard name.utf8.count + scalar.utf8.count <= 128 else { break }
        name.unicodeScalars.append(scalar)
    }
    name = name.trimmingCharacters(in: .whitespacesAndNewlines)
    return name.isEmpty ? "Mac" : name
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
func withPeerClient<Value: Sendable>(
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
    var pairingID: String? = nil
    let action: @MainActor () -> Void
}

@MainActor @Observable
final class PeerWork {
    var task: Task<Void, Never>?
    var busy: Bool { task != nil }
    var error: String?
    var confirmation: PeerConfirmation?
    var revision = 0

    func confirm(_ title: String, _ detail: String, destructive: Bool = false, pairingID: String? = nil,
                 action: @escaping @MainActor () -> Void) {
        guard !busy, confirmation == nil else { return }
        confirmation = PeerConfirmation(title: title, detail: detail, destructive: destructive, pairingID: pairingID, action: action)
    }

    func approvePairing(id: String, client: APIClient, enableWrites: Bool, language: UILanguage) async throws {
        do {
            try await client.approveSharing(id: id)
        } catch APIError.rpc("not_found", _), APIError.rpc("conflict", _) {
            throw APIError.transport(UIString.peerRequestEnded.text(language))
        }
        if enableWrites { try await client.enableHandoffWrites() }
    }

    func updatePairingConfirmation(pending: [PendingPairing], devices: [RemoteDevice], language: UILanguage) {
        guard let id = confirmation?.pairingID, !pending.contains(where: { $0.id == id }) else { return }
        confirmation = nil
        if !devices.contains(where: { $0.id == id }) {
            error = UIString.peerRequestEnded.text(language)
        }
    }

    // Until the daemon returns a receipt, navigating away must not drop a
    // pairing decision or a new session ID.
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
    @Binding var phone: PhoneSettingsDraft
    let work: PeerWork

    var body: some View {
        Form {
            PeerControls(work: work, language: language, reload: reload, onCancel: resetSavingState)
            notificationSection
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

    private func resetSavingState() {
        if phone.notifySave == .saving { phone.notifySave = .idle }
    }

    private func reload() {
        guard !work.busy else { return }
        resetSavingState()
        work.start {
            let current = try await withPeerClient { try await $0.fetchMobileNotifications() }
            if phone.savedNotify == nil || phone.savedNotify == phone.notifyDraft { phone.notifyDraft = current }
            phone.savedNotify = current
        }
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

}

func machinePrefix(_ input: String, name: String) -> String? {
    let valid: (Character) -> Bool = { $0.isASCII && ($0.isLetter || $0.isNumber) }
    if input.isEmpty { return name.first(where: valid).map { String($0).lowercased() } }
    return input.count <= 2 && input.allSatisfy(valid) ? input.lowercased() : nil
}

private struct ReceiveSettings: View {
    let language: UILanguage
    let connections: PeerConnections
    @State private var prefix = ""
    private var savedPrefix: String { sharing?.machinePrefix ?? "" }
    private var changed: Bool { name != savedName || prefix != savedPrefix }
    private var proposedPrefix: String? { machinePrefix(prefix, name: name) }
    private var prefixInUse: Bool {
        guard let proposedPrefix else { return false }
        return connections.targets.contains { $0.machinePrefix == proposedPrefix }
    }
    private var validIdentity: Bool {
        !name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && proposedPrefix != nil && !prefixInUse
    }
    @Environment(\.scenePhase) private var phase
    @State private var work = PeerWork()
    @State private var sharing: DeviceSharing?
    @State private var name = ""
    @State private var devices: [RemoteDevice] = []
    @State private var pending: [PendingPairing] = []
    @State private var pollError: String?
    @State private var offer: PairingOffer?

    private var savedName: String {
        guard let sharing, !sharing.machineName.isEmpty else { return systemMachineName }
        return sharing.machineName
    }

    var body: some View {
        Form {
            Toggle(UIString.peerReceive.text(language), isOn: Binding(
                get: { sharing?.enabled == true },
                set: { enabled in
                    change { client in
                        let result = try await client.deviceSharing(enabled ? "enable" : "disable",
                            machineName: enabled ? name.trimmingCharacters(in: .whitespacesAndNewlines) : nil,
                            machinePrefix: enabled ? prefix : nil)
                        applyIdentity(result)
                    }
                }
            ))
            .toggleStyle(.switch)
            .disabled(work.busy || sharing == nil || (sharing?.enabled != true && !validIdentity))
            TextField(UIString.peerDeviceName.text(language), text: $name)
                .onSubmit { saveName() }
            TextField(UIString.peerPrefix.text(language), text: $prefix, prompt: Text(machinePrefix("", name: name) ?? ""))
                .onSubmit { saveName() }
            if changed {
                Button(UIString.save.text(language)) { saveName() }.disabled(!validIdentity)
            }
            if prefix.isEmpty, proposedPrefix == nil, !name.isEmpty {
                Text(UIString.peerPrefixRequired.text(language)).foregroundStyle(.secondary)
            } else if prefixInUse {
                Text(UIString.peerPrefixInUse.text(language)).foregroundStyle(.red)
            } else if let proposedPrefix, !savedPrefix.isEmpty, proposedPrefix != savedPrefix {
                Text(UIString.peerPrefixChanged.text(language)).font(.caption).foregroundStyle(.orange)
            }
            if sharing?.enabled == true {
                ForEach(pending) { request in pendingRow(request) }
                ForEach(devices) { device in
                    HStack {
                        Text(verbatim: device.name.isEmpty ? UIString.unnamedDevice.text(language) : device.name)
                        Spacer()
                        Button(UIString.revoke.text(language), role: .destructive) {
                            work.confirm(UIString.revoke.text(language),
                                         "\(device.name)\n\(device.id)\n\n\(UIString.peerCopyLimit.text(language))",
                                         destructive: true) {
                                change { try await $0.revokeRemoteDevice(id: device.id) }
                            }
                        }
                    }
                }
                Button(UIString.peerIssue.text(language), systemImage: "plus") { issueCode() }.disabled(!validIdentity)
            }
            if let error = work.error ?? pollError {
                Text(verbatim: error).foregroundStyle(.red).textSelection(.enabled)
                Button(UIString.reload.text(language), action: reload)
            }
        }
        .disabled(work.busy)
        .modifier(PeerLifecycle(work: work, language: language, reload: reload))
        .sheet(item: $offer) { value in
            PairingSheet(offer: value, language: language)
                .onDisappear { cancelCode(value) }
        }
        .task(id: phase) {
            guard phase == .active else { return }
            var refreshImmediately = work.confirmation?.pairingID != nil
            while !Task.isCancelled {
                if !refreshImmediately {
                    do { try await Task.sleep(for: .seconds(3)) } catch { return }
                }
                refreshImmediately = false
                guard !work.busy else { continue }
                let revision = work.revision
                do { try await refresh() }
                catch {
                    if !Task.isCancelled && revision == work.revision { pollError = error.localizedDescription }
                }
            }
        }
    }

    private func pendingRow(_ request: PendingPairing) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(verbatim: request.name).font(.headline)
            Text(verbatim: "\(request.id) · \(UIString.peerExpires.text(language)) \(timestamp(request.expiresAt, language))")
                .font(.caption).foregroundStyle(.secondary)
            Text(UIString.peerScopeInfo.text(language)).fixedSize(horizontal: false, vertical: true)
            HStack {
                Button(UIString.peerDeny.text(language), role: .destructive) {
                    change { try await $0.denySharing(id: request.id) }
                }
                Button(UIString.peerApprove.text(language)) {
                    if sharing?.handoffWrites == true {
                        approve(request, enableWrites: false)
                    } else {
                        work.confirm(UIString.peerApprove.text(language),
                                     "\(request.name)\n\n\(UIString.peerWriterNote.text(language))", pairingID: request.id) {
                            approve(request, enableWrites: true)
                        }
                    }
                }
            }
        }
    }

    private func approve(_ request: PendingPairing, enableWrites: Bool) {
        guard pending.contains(where: { $0.id == request.id }) else {
            work.error = UIString.peerRequestEnded.text(language)
            return
        }
        change { client in
            try await work.approvePairing(id: request.id, client: client, enableWrites: enableWrites, language: language)
        }
    }

    private func applyIdentity(_ status: DeviceSharing) {
        sharing = status
        connections.localName = savedName
        name = savedName
        prefix = savedPrefix
    }

    private func saveName() {
        let draft = name.trimmingCharacters(in: .whitespacesAndNewlines)
        name = draft
        guard !work.busy, changed, validIdentity else { return }
        change { client in
            applyIdentity(try await client.deviceSharing("rename", machineName: draft, machinePrefix: prefix))
        }
    }

    private func issueCode(token: String = "check") {
        work.start(awaitReceipt: true) {
            let expires = Date().addingTimeInterval(300)
            do {
                let uri = try await withPeerClient { client in
                    let draft = name.trimmingCharacters(in: .whitespacesAndNewlines)
                    if changed {
                        applyIdentity(try await client.deviceSharing("rename", machineName: draft, machinePrefix: prefix))
                    }
                    return try await client.createRemotePairingURI(replacementToken: token)
                }
                offer = PairingOffer(uri: uri, expires: expires)
            } catch let replacement as APIClient.PairingReplacement {
                work.confirmation = PeerConfirmation(title: UIString.peerIssue.text(language),
                                                     detail: UIString.peerReplace.text(language), destructive: true) {
                    issueCode(token: replacement.token)
                }
            } catch APIError.rpc("invalid_params", let message) {
                throw APIError.transport(message)
            } catch {
                throw APIError.transport(UIString.qrCreateError.text(language))
            }
        }
    }

    private func cancelCode(_ value: PairingOffer) {
        guard let code = URLComponents(string: value.uri)?.queryItems?.first(where: { $0.name == "code" })?.value else { return }
        Task {
            do { _ = try await withPeerClient { try await $0.deviceSharing("cancel", code: code) } }
            catch { work.error = error.localizedDescription }
        }
    }

    private func refresh() async throws {
        let revision = work.revision
        try await withPeerClient { client in
            let status = try await client.deviceSharing()
            let requests = status.enabled ? try await client.listPendingPairings() : []
            let registered = status.enabled ? try await client.listRemoteDevices() : []
            guard !Task.isCancelled, revision == work.revision else { return }
            if sharing == nil || !changed { applyIdentity(status) }
            else { sharing = status }
            if !status.enabled || requests.contains(where: { item in !pending.contains(where: { $0.id == item.id }) }) {
                offer = nil
            }
            work.updatePairingConfirmation(pending: requests, devices: registered, language: language)
            pending = requests
            devices = registered
            pollError = nil
        }
    }

    private func reload() {
        work.start { try await refresh() }
    }

    private func change(_ operation: @escaping @MainActor (APIClient) async throws -> Void) {
        work.start(awaitReceipt: true) {
            do { try await withPeerClient(operation) }
            catch {
                if !Task.isCancelled { try? await refresh() }
                throw error
            }
            try await refresh()
        }
    }
}

private struct PairingOffer: Identifiable {
    let id = UUID()
    let uri: String
    let expires: Date
}

private struct PairingSheet: View {
    let offer: PairingOffer
    let language: UILanguage
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(spacing: 16) {
            Text(UIString.peerIssue.text(language)).font(.headline)
            if let image = makePairingQRCode(offer.uri) {
                Image(decorative: image, scale: 1)
                    .interpolation(.none).resizable()
                    .frame(width: 224, height: 224)
                    .padding(24).background(.white)
                    .privacySensitive()
                    .accessibilityLabel(UIString.pairQRLabel.text(language))
            } else {
                Text(UIString.qrDisplayError.text(language))
            }
            Text(UIString.peerIssueInfo.text(language)).fixedSize(horizontal: false, vertical: true)
            Text("\(UIString.peerExpires.text(language)) · \(language.timestamp(offer.expires, date: .omitted, time: .standard))")
            HStack {
                Button(UIString.cancel.text(language)) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(UIString.peerCopyURI.text(language)) {
                    if Date() < offer.expires { copyToPasteboard(offer.uri) }
                }
            }
        }
        .padding(24).frame(width: 420)
        .task {
            do { try await Task.sleep(for: .seconds(max(0, offer.expires.timeIntervalSinceNow))) }
            catch { return }
            dismiss()
        }
    }
}

private struct MachineSettings: View {
    let language: UILanguage
    let connections: PeerConnections
    let work: PeerWork
    @State private var adding = false
    @State private var uri = ""
    @State private var statuses: [PeerSyncStatus] = []
    @State private var pollError: String?

    var body: some View {
        Form {
            ForEach(connections.targets) { target in
                let status = statuses.first { $0.deviceId == target.deviceId && $0.machineId == target.machineId }
                HStack {
                    Text(verbatim: connections.label(target))
                    Spacer()
                    Button(UIString.peerPull.text(language), systemImage: "arrow.clockwise") {
                        work.start {
                            do {
                                _ = try await withPeerClient(timeout: .seconds(31 * 60)) {
                                    try await $0.pullHistory(target)
                                }
                            } catch {
                                try? await refresh()
                                throw error
                            }
                            try await refresh()
                        }
                    }
                    .disabled(status?.running == true)
                    Button(UIString.peerRemove.text(language), role: .destructive) {
                        work.confirm(UIString.peerRemove.text(language),
                                     "\(target.displayName) · \(target.machineId)\n\n\(UIString.peerRemoveInfo.text(language))",
                                     destructive: true) {
                            work.start(awaitReceipt: true) {
                                try await withPeerClient { try await $0.removeTarget(target) }
                                connections.targets.removeAll { $0 == target }
                                try await refresh()
                            }
                        }
                    }
                }
                .disabled(work.busy)
                if let status {
                    if status.running {
                        Text(UIString.peerBusy.text(language)).foregroundStyle(.secondary)
                    } else if let error = status.lastError, !error.isEmpty {
                        Text(verbatim: error).foregroundStyle(.red).textSelection(.enabled)
                    }
                }
            }
            Button(UIString.peerAdd.text(language), systemImage: "plus") { adding = true }.disabled(work.busy)
            if work.busy {
                HStack {
                    ProgressView().controlSize(.small)
                    if connections.pairing { Text(UIString.peerWaiting.text(language)) }
                    if !work.awaitingReceipt {
                        Button(UIString.cancel.text(language)) { work.cancel() }
                    }
                }
            }
            if let error = work.error ?? work.pairingFailure ?? pollError {
                Text(verbatim: error).foregroundStyle(.red).textSelection(.enabled)
            }
        }
        .modifier(PeerLifecycle(work: work, language: language, reload: reload))
        .sheet(isPresented: $adding, onDismiss: { uri = "" }) {
            VStack(alignment: .leading, spacing: 16) {
                Text(UIString.peerAdd.text(language)).font(.headline)
                SecureField(UIString.peerURI.text(language), text: $uri).privacySensitive()
                Text(UIString.peerPairHelp.text(language)).fixedSize(horizontal: false, vertical: true)
                HStack {
                    Spacer()
                    Button(UIString.cancel.text(language)) { adding = false }.keyboardShortcut(.cancelAction)
                    Button(UIString.peerAdd.text(language)) { pair() }
                        .keyboardShortcut(.defaultAction)
                        .disabled(uri.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || work.busy)
                }
            }
            .padding(24).frame(width: 410)
        }
        .task(id: statuses.contains { $0.running }) {
            while statuses.contains(where: { $0.running }) {
                do { try await Task.sleep(for: .seconds(2)) } catch { return }
                guard !work.busy else { continue }
                let revision = work.revision
                do { try await refresh() }
                catch {
                    if !Task.isCancelled && revision == work.revision { pollError = error.localizedDescription }
                }
            }
        }
    }

    private func pair() {
        guard !work.busy else { return }
        let secret = uri.trimmingCharacters(in: .whitespacesAndNewlines)
        adding = false
        uri = ""
        connections.pairing = true
        work.pairingFailure = nil
        work.start(awaitReceipt: true) {
            defer { connections.pairing = false }
            do {
                _ = try await withPeerClient(timeout: .seconds(360)) { client in
                    let name = try await client.deviceSharing().machineName
                    return try await client.pairTarget(name: "", uri: secret, deviceName: name.isEmpty ? systemMachineName : name)
                }
            } catch {
                var hint = UIString.peerPairFailed.text(language)
                if case APIError.rpc(_, let detail) = error, !detail.contains(secret) { hint += "\n" + detail }
                work.pairingFailure = hint
            }
            try await refresh()
        }
    }

    private func reload() {
        work.start { try await refresh() }
    }

    private func refresh() async throws {
        let revision = work.revision
        let (targets, latest) = try await withPeerClient { client in
            (try await client.listTargets(), try await client.syncStatus())
        }
        guard revision == work.revision else { return }
        connections.targets = targets
        statuses = latest
        pollError = nil
    }
}

// Replace the entire selection, including drafts and outstanding approvals, on a device change.
struct TargetSelection {
    var target: PeerTarget?
    var check: PeerCheck?
    var projectID = ""
    var provider = ProviderKind.codex
    let mode = PermissionMode.inherit
    var sessionID = ""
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
        }
    }

    mutating func recordHandoff(_ receipt: PeerHandoff) {
        review = receipt
        checkRequired = receipt.state == "unknown" ? receipt.handoffId : nil
    }
}

// Keep operation receipts across sheets. Pairing secrets live only in the adding view.
@MainActor @Observable
final class PeerConnections {
    var localName = systemMachineName
    @ObservationIgnored private var liveControls: [ThreadRef: LiveControl] = [:]

    func control(for ref: ThreadRef) -> LiveControl? {
        if let control = liveControls[ref] { return control }
        guard let root = try? ServerProcess.stateRoot() else { return nil }
        let control = LiveControl(root: URL(fileURLWithPath: root), ref: ref)
        liveControls[ref] = control
        return control
    }

    fileprivate let work = PeerWork()
    fileprivate let notifications = PeerWork()
    let operations = PeerWork()
    // PeerTarget equality ignores display names. Publish a new snapshot on rename too.
    private var snapshot = (items: [PeerTarget](), revision: 0)
    var targetRevision: Int { snapshot.revision }
    var targets: [PeerTarget] {
        get { snapshot.items }
        set { snapshot = (newValue, snapshot.revision + 1) }
    }
    var current = TargetSelection()
    fileprivate var pairing = false

    func select(_ target: PeerTarget, check: @escaping @MainActor () async throws -> Void) {
        guard !operations.awaitingReceipt else { return }
        operations.cancel()
        current.select(target)
        operations.start(check)
    }

    func label(_ target: PeerTarget) -> String {
        let name = target.displayName
        return targets.contains(where: { $0 != target && $0.displayName == name })
            ? "\(name) · \(target.machineId)" : name
    }

    func destinations(for source: ThreadItem?) -> [PeerTarget] {
        guard let source else { return targets }
        guard let ref = source.ref, source.rewindTurnId == nil, source.effectiveQueuedCount == 0,
              source.status == .idle || source.status == .stopped, !source.turns.isEmpty else { return [] }
        return targets.filter { $0.machineId != ref.machineId }
    }
}

struct SessionDestination<Local: View>: View {
    let store: AppStore
    let language: UILanguage
    let source: ThreadItem?
    let allowLocal: Bool
    @State var selected: PeerTarget?
    @ViewBuilder let local: () -> Local
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        let connections = store.peerConnections
        let targets = store.sessionDestinations(for: source)
        let work = connections.operations
        // Keep the receipt bound to its original form if the registration disappears.
        let destination = work.awaitingReceipt ? connections.current.target : targets.first { $0 == selected }
        VStack(spacing: 0) {
            Picker(UIString.peerTarget.text(language), selection: $selected) {
                if allowLocal {
                    Text(UIString.peerThisMac.text(language)).tag(PeerTarget?.none)
                } else {
                    Text(UIString.peerSelect.text(language)).tag(PeerTarget?.none)
                }
                ForEach(targets) { target in
                    Text(verbatim: connections.label(target)).tag(Optional(target))
                }
            }
            .disabled(work.busy || store.isHandoffRunning)
            .padding(18)
            Divider()
            if let target = destination {
                RemoteSessionForm(store: store, language: language,
                                  work: work, current: Bindable(connections).current, target: target, source: source)
            } else if selected == nil && allowLocal {
                local()
            } else {
                if selected != nil { Text(UIString.peerMismatch.text(language)).padding() }
                Button(UIString.cancel.text(language)) { dismiss() }.padding().keyboardShortcut(.cancelAction)
            }
        }
        .frame(width: 560)
        .task { await store.refreshPeerTargets() }
        .interactiveDismissDisabled(work.awaitingReceipt)
        .onChange(of: destination) { _, target in
            if target == nil { work.cancel() }
        }
        .onDisappear { work.cancel() }
    }
}

// The owner notification can start a pull even after the status check.
// Only wait for that pull. A replaced device also returns conflict.
@MainActor
func syncRemoteSession(_ target: PeerTarget, client: APIClient,
                       refresh: () async -> Bool) async throws {
    func waitForPull() async throws -> PeerSyncStatus? {
        while true {
            let status = try await client.syncStatus().first {
                $0.deviceId == target.deviceId && $0.machineId == target.machineId
            }
            guard status?.running == true else { return status }
            try await Task.sleep(for: .milliseconds(500))
        }
    }
    _ = try await waitForPull()
    if await refresh() { return }
    try Task.checkCancellation()
    do {
        _ = try await client.pullHistory(target)
    } catch APIError.rpc("conflict", let message) where message.hasSuffix(": History sync is running") {
        guard let status = try await waitForPull() else {
            throw APIError.rpc(code: "conflict", message: message)
        }
        if let error = status.lastError, !error.isEmpty { throw APIError.transport(error) }
    }
    _ = await refresh()
}

private struct RemoteSessionForm: View {
    let store: AppStore
    let language: UILanguage
    @Bindable var work: PeerWork
    @Binding var current: TargetSelection
    let target: PeerTarget
    let source: ThreadItem?
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack {
            Form {
                if let error = work.error {
                    Text(verbatim: error).foregroundStyle(.red).textSelection(.enabled)
                    Button(UIString.reload.text(language)) { reload() }
                }
                if current.target == target {
                    handoffSection(target)
                }
            }
            .formStyle(.grouped)
            .disabled(work.busy)
            .frame(height: 430)
            HStack {
                if work.busy { ProgressView().controlSize(.small) }
                Spacer()
                Button(UIString.cancel.text(language)) { dismiss() }
                    .keyboardShortcut(.cancelAction).disabled(work.awaitingReceipt)
            }.padding(16)
        }
        .onChange(of: target, initial: true) {
            store.peerConnections.select(target) { try await checkConnection(target) }
        }
        .peerConfirmation($work.confirmation, language: language)
    }

    private func reload() {
        work.start { try await checkConnection(target) }
    }

    private func openSession(_ id: String) async throws {
        let ref = ThreadRef(machineId: target.machineId, threadId: id)
        if !ref.canOpen(in: store.threads) {
            try await withPeerClient(timeout: .seconds(31 * 60)) { client in
                try await syncRemoteSession(target, client: client) {
                    await store.refreshList(waitForFollowUp: true)
                    return ref.canOpen(in: store.threads)
                }
            }
        }
        try Task.checkCancellation()
        guard ref.canOpen(in: store.threads) else { throw APIError.transport(UIString.peerSyncWait.text(language)) }
        store.openHandoff(ref)
        dismiss()
    }

    private func checkConnection(_ target: PeerTarget) async throws {
        do {
            let check = try await withPeerClient(timeout: .seconds(130)) { try await $0.checkTarget(target) }
            guard check.machineId == target.machineId else {
                throw APIError.invalidResponse(UIString.peerMismatch.text(language))
            }
            current.check = check
            if !check.projects.contains(where: { $0.id == current.projectID }) {
                current.projectID = check.projects.count == 1 ? check.projects[0].id : ""
            }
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
        Picker(UIString.provider.text(language), selection: $current.provider) {
            ForEach(ProviderKind.allCases) { provider in
                Text(verbatim: provider.displayName).tag(provider)
            }
        }
        Text(UIString.peerRunInherit.text(language)).foregroundStyle(.secondary)
    }


}

private extension RemoteSessionForm {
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
        Section {
            if let source {
                Text(verbatim: source.title).font(.headline)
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
        \(target.displayName) · \(target.machineId)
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
                if v.state == "sent" || v.state == "changed" {
                    Button(UIString.contentOpenSession.text(language)) {
                        work.start { try await openSession(child) }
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
                            if result.state == "sent", let id = result.id {
                                work.awaitingReceipt = false
                                try await openSession(id)
                            }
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

struct SessionLocation: View {
    @Bindable var store: AppStore
    let thread: ThreadItem
    let ownerName: String?
    let language: UILanguage
    let canHandoff: Bool
    @State private var showConnection = false
    @State private var branch = ""
    @State private var reload = 0

    private var editable: Bool {
        thread.canChooseDraftMachine
    }

    private var peer: PeerTarget? {
        if let draft = store.remoteDraft { return store.target(for: draft) }
        guard thread.readOnly else { return nil }
        return store.sessionDestinations(for: nil).first { $0.machineId == thread.ownerMachineId }
    }

    private var machine: String {
        if let peer { return store.peerConnections.label(peer) }
        if store.remoteDraft != nil { return UIString.peerMismatch.text(language) }
        if let name = ownerName ?? thread.ownerDisplayName, !name.isEmpty { return name }
        return thread.readOnly ? (thread.ownerMachineId ?? "") : store.peerConnections.localName
    }

    private var directory: String {
        if let draft = store.remoteDraft { return draft.cwd }
        if thread.readOnly, let peer, let check = store.peerCheck, check.machineId == peer.machineId,
           let path = check.sessions.first(where: { $0.id == thread.id })?.cwd { return path }
        return editable ? store.draftCwd : thread.cwd
    }

    var body: some View {
        let targets = store.sessionDestinations(for: editable ? nil : thread)
        let remote = store.remoteDraft != nil || thread.readOnly
        let path = directory
        HStack(spacing: 8) {
            if (editable && (!targets.isEmpty || remote)) || (canHandoff && !targets.isEmpty) {
                Menu {
                    if editable {
                        Button(store.peerConnections.localName) {
                            store.destinations[thread.id] = nil
                            store.focusPromptTrigger += 1
                        }
                    }
                    ForEach(targets) { target in
                        Button(store.peerConnections.label(target)) {
                            if editable {
                                store.peerCheck = nil
                                store.destinations[thread.id] = AppStore.PeerDraft(machine: target.machineId, device: target.deviceId, cwd: store.draftCwd)
                                store.focusPromptTrigger += 1
                                reload += 1
                            } else {
                                store.presentHandoff(thread, preferredMode: nil, destination: target)
                            }
                        }
                    }
                } label: { Label(machine, systemImage: "desktopcomputer") }
                .menuStyle(.borderlessButton)
                .lineLimit(1).frame(maxWidth: 180, alignment: .leading).help(machine)
                .disabled(store.isSending || store.isSelectingThread)
            } else if let control = store.liveControl(for: thread) {
                Button { showConnection.toggle() } label: {
                    Label(machine, systemImage: "desktopcomputer").lineLimit(1)
                }
                .buttonStyle(.plain)
                .popover(isPresented: $showConnection) {
                    LiveConnectionDetails(store: store, control: control, language: language).padding()
                }
            } else {
                Label(machine, systemImage: "desktopcomputer").lineLimit(1).help(machine)
            }
            if editable && !remote {
                TextField(UIString.workingDirectory.text(language), text: $store.draftCwd)
                    .textFieldStyle(.roundedBorder)
                    .help(path)
                    .disabled(store.isSending)
                    .onChange(of: store.draftCwd) {
                        guard !store.isSyncingEditor, !store.isSending else { return }
                        store.loadSkillsForCurrentEditor()
                        store.scheduleDraftSave()
                    }
                Button { store.chooseWorkingDirectory() } label: {
                    Label(UIString.chooseWorkingFolder.text(language), systemImage: "folder").labelStyle(.iconOnly)
                }.disabled(store.isSending)
            } else if let draft = store.remoteDraft {
                if let peer, let check = store.peerCheck, check.machineId == peer.machineId {
                    if !check.scope.canRun { Text(UIString.peerReadOnlyInfo.text(language)) }
                    else if check.projects.isEmpty { Text(UIString.peerNoProjects.text(language)) }
                    else {
                        Picker(UIString.peerProject.text(language), selection: Binding(
                            get: { draft.project },
                            set: { id in
                                store.destinations[thread.id]?.project = id
                                store.destinations[thread.id]?.cwd = check.projects.first { $0.id == id }?.cwd ?? ""
                            })) {
                            Text(UIString.peerSelect.text(language)).tag("")
                            ForEach(check.projects) { project in Text(project.cwd).tag(project.id) }
                        }.labelsHidden().disabled(store.isSending).help(path)
                    }
                } else if let error = store.peerCheckError {
                    Button(UIString.reload.text(language)) { reload += 1 }.help(error)
                } else if peer != nil { ProgressView().controlSize(.small) }
            } else if !path.isEmpty {
                Button { store.revealInFinder(path) } label: {
                    Label(path, systemImage: "folder").lineLimit(1).truncationMode(.middle)
                }.buttonStyle(.plain).disabled(remote).help(path)
                if let dirs = thread.additionalDirs, !dirs.isEmpty {
                    Text("+\(dirs.count)").help(dirs.joined(separator: "\n"))
                }
            }
            let currentBranch = remote ? store.peerCheck?.projects.first { $0.cwd == path }?.branch : branch
            if let currentBranch, !currentBranch.isEmpty {
                Label(currentBranch, systemImage: "arrow.triangle.branch")
                    .lineLimit(1).truncationMode(.middle).help(currentBranch)
            }
            if let peer, store.remoteDraft != nil, store.remoteReceipt.target == peer {
                if store.remoteReceipt.unknown {
                    Image(systemName: "exclamationmark.triangle").help(UIString.peerUnknown.text(language))
                } else if let problem = store.remoteReceipt.problem {
                    Button(UIString.contentOpenSession.text(language)) {
                        Task { await store.openRemoteReceipt(peer, id: store.remoteReceipt.sessionID, draftID: thread.id, explicitlyRequested: true) }
                    }.help(problem)
                }
            }
        }
        .task(id: "\(thread.id)/\(peer?.deviceId ?? "")/\(reload)") {
            if let peer {
                if editable { store.remoteReceipt.select(peer) }
                await store.checkDestination(peer, threadID: thread.id)
            } else { store.peerCheck = nil }
        }
        .task(id: remote ? "" : (editable ? path : path + thread.updatedAt)) {
            if remote || path.isEmpty || editable { branch = "" }
            guard !remote, !path.isEmpty else { return }
            do { try await Task.sleep(for: .milliseconds(180)) } catch { return }
            let name = await Task.detached {
                let process = Process()
                process.executableURL = URL(fileURLWithPath: "/usr/bin/git")
                process.arguments = ["-C", path, "symbolic-ref", "--short", "--quiet", "HEAD"]
                let pipe = Pipe()
                process.standardOutput = pipe
                process.standardError = FileHandle.nullDevice
                do { try process.run() } catch { return "" }
                let data = pipe.fileHandleForReading.readDataToEndOfFile()
                return String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
            }.value
            if !Task.isCancelled { branch = name }
        }
    }
}
