import Foundation
import SwiftUI
import ShioriShared

@MainActor
final class AppStore: ObservableObject, Identifiable {
    enum Connection: String {
        case unpaired = "Not connected", connecting = "Connecting", online = "Connected", offline = "Offline", unauthorized = "Reauthentication required"

        func label(_ language: UILanguage) -> String {
            guard language.resolved() == .japanese else { return rawValue }
            return switch self {
            case .unpaired: "未接続"
            case .connecting: "接続中"
            case .online: "接続済み"
            case .offline: "オフライン"
            case .unauthorized: "再認証が必要"
            }
        }

        func guidance(_ language: UILanguage) -> String {
            let japanese = language.resolved() == .japanese
            return switch self {
            case .unpaired:
                japanese ? "Mac または Linux の Shiori で QR コードを表示し、この端末をペアリングしてください。"
                    : "Show the QR code in Shiori settings on your Mac or Linux computer to pair this device."
            case .connecting:
                japanese ? "Shiori に接続しています。"
                    : "Connecting to Shiori on your computer."
            case .online:
                japanese ? "コンピュータに接続しました。"
                    : "Connected to your computer."
            case .offline:
                japanese ? "コンピュータに接続できません。Tailscale の接続と、接続先で Shiori デーモンが起動していることを確認し、更新してください。"
                    : "Cannot reach your computer. Check Tailscale, make sure the Shiori daemon is running, and refresh."
            case .unauthorized:
                japanese ? "この端末の認証期限が切れました。ペアリングを解除し、接続先の Shiori の設定から新しい QR コードを読み取ってください。"
                    : "This device's authorization has expired. Unpair it, then scan a new QR code from Shiori settings on your computer."
            }
        }
    }
    enum SaveOutcome: Equatable {
        case sent
        case saved(UInt64?)
        case rejected
        case refreshRequired
    }
    @Published var connection: Connection = .unpaired
    @Published private(set) var devices: [PairedDevice] = []
    @Published private(set) var device: PairedDevice?
    private(set) var ownerRef: ThreadRef?
    private(set) var ownerDevice: PairedDevice?
    private var onOwnerRevoked: (() -> Void)?
    @Published var ownerText = ""
    private struct Inputs {
        let drafts: [String: LocalDraft]
        let replacements: [String: ReplacementEdit]
        let queues: [String: String]
        let creation: UnconfirmedCreation?
        let generations: [String: UInt64]
    }
    private var inactiveInputs: [String: Inputs] = [:]
    @Published var threads: [ThreadItem] = [] {
        didSet {
            if cachedInbox != nil && threads != oldValue { cachedInbox = nil }
        }
    }
    private var cachedInbox: (filter: InboxFilter, sections: InboxFilter.Sections)?
    @Published var projects: [ProjectItem] = []
    @Published var details: MobileThreadDetails?
    @Published var detailError: String?
    @Published var olderTurns: [MobileTurn] = []
    @Published var hasMoreOlderTurns = false
    @Published var loadingOlderTurns = false
    @Published var olderTurnsError: String?
    @Published var selectedID: String?
    private var selectedRef: ThreadRef?

    struct SessionRoute: Hashable {
        let id: String
        let depth: Int
    }
    struct PreviousSession {
        let detail: MobileThreadDetails
        let expectedRef: ThreadRef?
        let olderTurns: [MobileTurn]
        let hasMore: Bool
        let cursor: String?
    }
    @Published private(set) var history: [PreviousSession] = []
    var sessionPath: [SessionRoute] {
        var path = history.enumerated().map { SessionRoute(id: $1.detail.thread.id, depth: $0) }
        if let selectedID { path.append(SessionRoute(id: selectedID, depth: history.count)) }
        return path
    }

    @Published var status: CoreStatus?
    @Published var message: String? {
        didSet { permissionConflict = nil }
    }
    private var permissionConflict: (id: String, turnID: String, requestID: String)?
    @Published var busy = false
    @Published private(set) var waitingForApproval = false
    @Published var models = ModelCatalog.empty
    @Published var modelLoadError: String?
    // Read-only minimum sanitized judge status. Never carries credentials,
    // endpoints, or server error text.
    @Published private(set) var judgeStatus: JudgeStatus?
    @Published private(set) var judgeStatusUnavailable = false
    private struct ModelSelections: Codable {
        var lastProvider: ProviderKind?
        var lastModels: [String: String] = [:]
        var recentModels: [String: [String]] = [:]
    }
    @Published private var modelSelections: ModelSelections
    private static let modelSelectionsKey = "shiori.ios.modelSelections.v1"
    private static let confirmedErrorsKey = "shiori.ios.confirmedErrorTurnCounts"
    @Published private var confirmedErrorTurnCounts: [String: Int] {
        didSet { cachedInbox = nil }
    }
    private let defaults: UserDefaults
    var language: UILanguage { UILanguage.stored(in: defaults).resolved() }
    private var japanese: Bool { language == .japanese }

    struct LocalDraft: Equatable {
        var prompt: String
        var generation: UInt64?
        var revision: Int
        var dirty: Bool
        var tailTurnID: String? = nil
        var attachments = DraftAttachmentEditorState()
        var attachmentGeneration: UInt64? = nil
        var settings: SessionSettings? = nil
    }
    @Published var autosavingIDs: Set<String> = []
    @Published var autosaveError: String?
    @Published var autosaveGenerations: [String: UInt64] = [:]

    struct UnconfirmedCreation {
        let projectID: String
        let draft: DraftPayload
    }
    @Published var unconfirmedCreation: UnconfirmedCreation?
    @Published var queueDrafts: [String: String] = [:]
    @Published var localDrafts: [String: LocalDraft] = [:]
    private var client: APIClient?
    private var transport: (any RPCTransport)?
    private var capabilities: OwnerSession.Capabilities?
    private var observer: Task<Void, Never>?
    private var active = false
    private var observerEpoch = 0
    private var snapshotSequence = 0
    private var detailSequence = 0
    private var olderTurnsSequence = 0
    private var olderTurnsCursor: String?
    private var olderTurnsThreadID: String?

    var displayedTurns: [MobileTurn] {
        let latest = details?.turns ?? []
        guard !olderTurns.isEmpty else { return latest }
        let latestIDs = Set(latest.map(\.id))
        var seen = Set<String>()
        var result: [MobileTurn] = []
        result.reserveCapacity(olderTurns.count + latest.count)
        for turn in olderTurns where !latestIDs.contains(turn.id) && seen.insert(turn.id).inserted {
            result.append(turn)
        }
        result.append(contentsOf: latest)
        return result
    }

    init(transport: (any RPCTransport)? = nil, defaults: UserDefaults = .standard, ownerRef: ThreadRef? = nil) {
        self.defaults = defaults
        confirmedErrorTurnCounts = defaults.dictionary(forKey: Self.confirmedErrorsKey) as? [String: Int] ?? [:]
        modelSelections = defaults.data(forKey: Self.modelSelectionsKey)
            .flatMap { try? JSONDecoder().decode(ModelSelections.self, from: $0) } ?? ModelSelections()
        if let transport {
            self.transport = transport
            client = APIClient(transport: transport)
            if let ownerRef {
                self.ownerRef = ownerRef
                selectedRef = ownerRef
                selectedID = ownerRef.threadId
                connection = .connecting
            } else {
                connection = .online
            }
            return
        }
        do {
            devices = try DeviceKeychain.load()
            if let device = devices.first { configure(device, transport: try HTTPTransport(device: device)) }
        } catch { message = error.localizedDescription }
    }

    private func configure(_ device: PairedDevice, transport: HTTPTransport) {
        self.device = device
        self.transport = transport
        client = APIClient(transport: transport)
        resetJudgeStatus()
        connection = .connecting
    }

    private func activate(_ ordered: [PairedDevice]) throws {
        let nextTransport = try ordered.first.map { try HTTPTransport(device: $0) }
        try DeviceKeychain.save(ordered)
        if let device {
            inactiveInputs[device.machineID] = Inputs(drafts: localDrafts, replacements: replacements, queues: queueDrafts,
                creation: unconfirmedCreation, generations: autosaveGenerations)
        }
        clearPairing()
        message = nil
        devices = ordered
        if let next = ordered.first, let nextTransport {
            configure(next, transport: nextTransport)
            if let saved = inactiveInputs.removeValue(forKey: next.machineID) {
                localDrafts = saved.drafts
                replacements = saved.replacements
                queueDrafts = saved.queues
                unconfirmedCreation = saved.creation
                autosaveGenerations = saved.generations
            }
            start()
        } else {
            connection = .unpaired
        }
    }

    func openOwner(_ target: PairedDevice, ref: ThreadRef) throws -> AppStore {
        let transport = try HTTPTransport(device: target)
        let owner = AppStore(transport: transport, defaults: defaults, ownerRef: ref)
        owner.ownerDevice = target
        owner.onOwnerRevoked = { [weak self] in
            guard let self, self.devices.contains(where: { $0.machineID == target.machineID && $0.deviceID == target.deviceID }) else { return }
            self.devices.removeAll { $0.machineID == target.machineID }
            self.inactiveInputs[target.machineID] = nil
            do { try DeviceKeychain.save(self.devices) }
            catch { self.message = error.localizedDescription }
        }
        return owner
    }

    func closeOwner() {
        setActive(false)
        let old = transport
        transport = nil
        client = nil
        Task { await old?.close() }
    }

    func connect(to target: PairedDevice) throws {
        guard !busy, autosavingIDs.isEmpty, target.machineID != device?.machineID,
              let index = devices.firstIndex(where: { $0.machineID == target.machineID && $0.deviceID == target.deviceID }) else { return }
        var ordered = devices
        let chosen = ordered.remove(at: index)
        try activate([chosen] + ordered)
    }

    func whileWaitingForApproval<T>(_ operation: @MainActor () async throws -> T) async rethrows -> T {
        waitingForApproval = true
        let idleTimerWasDisabled = UIApplication.shared.isIdleTimerDisabled
        UIApplication.shared.isIdleTimerDisabled = true
        defer {
            UIApplication.shared.isIdleTimerDisabled = idleTimerWasDisabled
            waitingForApproval = false
        }
        return try await operation()
    }

    func pair(uri: String) async -> String? {
        guard !busy, autosavingIDs.isEmpty else { return japanese ? "処理の完了を待ってください。" : "Wait for the current operation to finish." }
        busy = true; defer { busy = false }
        do {
            let offer = try PairingOffer(uri: uri.trimmingCharacters(in: .whitespacesAndNewlines))
            if devices.contains(where: { $0.origin == offer.origin && $0.pin == offer.pin }) {
                return japanese ? "登録済みの接続先です。再登録するには先に解除してください。" : "Already paired. Unpair this computer before pairing again."
            }
            let device = try await whileWaitingForApproval {
                try await HTTPTransport.pair(offer, name: UIDevice.current.name)
            }
            do {
                guard !devices.contains(where: { $0.machineID.lowercased() == device.machineID.lowercased() }) else {
                    throw PairingError.invalidResponse
                }
                try activate([device] + devices)
            } catch {
                return japanese
                    ? "接続情報を保存できませんでした。接続先で端末 \(device.deviceID) を失効してから再登録してください。"
                    : "Could not save the pairing. Revoke device \(device.deviceID) on the receiving computer before pairing again."
            }
            return nil
        } catch PairingError.invalidName {
            return japanese ? "端末名を制御文字や前後の空白を含まない128バイト以内の名前に変更してください。" : "Use a device name of up to 128 bytes without control characters or surrounding spaces."
        } catch PairingError.invalidOffer {
            return language == .japanese ? "ペアリング用 URI が無効です。接続先で QR コードを再発行してください。" : "Invalid pairing URI. Scan the QR code or paste the full URI from the receiving computer."
        } catch PairingError.invalidResponse {
            return language == .japanese ? "ペアリング応答が無効です。接続先の Shiori を更新して再登録してください。" : "Invalid pairing response. Update Shiori on the receiving computer and pair again."
        } catch HTTPTransportError.unauthorized {
            return language == .japanese ? "承認が拒否されたか、コードが失効しました。接続先で再発行してください。" : "Pairing was denied or the code expired. Request a new code on the receiving computer."
        } catch APIError.rpc("denied", _), APIError.rpc("permission_denied", _), APIError.rpc("forbidden", _) {
            return language == .japanese ? "接続先がペアリングを拒否しました。新しいコードでやり直してください。" : "The receiving computer declined pairing. Request a new code to try again."
        } catch {
            return language == .japanese ? "接続を確認できませんでした。パソコンの共有設定にこのiPhoneがあれば登録を解除し、新しいQRコードでやり直してください。" : "Could not confirm the connection. If this iPhone appears in sharing settings on your computer, remove it. Then try again with a new QR code."
        }
    }

    func unpair() async -> String? {
        guard !busy, autosavingIDs.isEmpty, let device, let transport = transport as? HTTPTransport else { return nil }
        busy = true; defer { busy = false }
        do { try activate(devices.filter { $0.machineID != device.machineID }) }
        catch { return japanese ? "ペアリングを解除できませんでした。\(error.localizedDescription)" : "Could not unpair: \(error.localizedDescription)" }
        inactiveInputs[device.machineID] = nil
        let warning: String?
        do {
            try await transport.unregister()
            warning = nil
        } catch HTTPTransportError.unauthorized {
            warning = nil
        } catch {
            warning = japanese
                ? "この iPhone のペアリングを解除しました。アクセス権の取り消しを確認できなかったため、接続先の Shiori でこの端末を削除してください。"
                : "This iPhone is unpaired. Shiori could not confirm revocation, so remove the device in Shiori on your computer."
        }
        await transport.close()
        return warning
    }

    private func clearPairing() {
        observerEpoch += 1
        observer?.cancel(); observer = nil
        client = nil; self.transport = nil; device = nil
        threads = []; projects = []; details = nil; selectedID = nil; selectedRef = nil; status = nil
        detailError = nil
        autosaveError = nil; autosaveGenerations = [:]; localDrafts = [:]; replacements = [:]; queueDrafts = [:]
        unconfirmedCreation = nil
        history = []
        models = .empty; modelLoadError = nil
        resetJudgeStatus()
        resetOlderTurns()
    }

    func setActive(_ value: Bool) {
        active = value
        if value { start() } else { observerEpoch += 1; observer?.cancel(); observer = nil }
    }

    private func start() {
        guard active, client != nil, connection != .unauthorized, observer == nil else { return }
        observerEpoch += 1
        let epoch = observerEpoch
        observer = Task { [weak self] in await self?.observe(epoch: epoch) }
    }

    private func observe(epoch: Int) async {
        defer { if epoch == observerEpoch { observer = nil } }
        var delay: UInt64 = 1
        while !Task.isCancelled, active, epoch == observerEpoch, let client {
            do {
                var hasSnapshot = false
                for try await _ in try await client.changes() {
                    guard !Task.isCancelled, active, self.client === client, epoch == observerEpoch else { return }
                    // A new subscription must read the detail at least once, including after reconnect.
                    hasSnapshot = try await snapshot(reuseIdleDetail: hasSnapshot)
                    if hasSnapshot { delay = 1 }
                }
                guard !Task.isCancelled, self.client === client, epoch == observerEpoch else { return }
                connection = .offline
                resetJudgeStatus()
            } catch {
                guard !Task.isCancelled, self.client === client, epoch == observerEpoch else { return }
                if case APIError.rpc("capacity", _) = error {
                    // A previous watch may still be closing on the server.
                    try? await Task.sleep(for: .seconds(1))
                    continue
                }
                handleConnectionError(error)
                if connection == .unauthorized { return }
            }
            let jitter = UInt64.random(in: 0...500_000_000)
            try? await Task.sleep(nanoseconds: delay * 1_000_000_000 + jitter)
            delay = min(delay * 2, 30)
        }
    }

    // A superseded request cannot confirm that the caller has fresh state.
    @discardableResult private func snapshot(reuseIdleDetail: Bool = false) async throws -> Bool {
        guard let client else { return false }
        snapshotSequence += 1
        let sequence = snapshotSequence
        let previousInstance = status?.daemonInstanceId
        let previousSummary = reuseIdleDetail ? threads.first { $0.id == selectedID } : nil
        do {
            let newStatus = try await client.fetchStatus()
            guard self.client === client else { return false }
            if let ownerRef, newStatus.machineId != ownerRef.machineId {
                throw APIError.invalidResponse("Unexpected session owner")
            }
            if let device, newStatus.machineId != device.machineID { throw HTTPTransportError.unauthorized }
            let newThreads = try await client.listThreads()
            let newProjects = ownerRef == nil ? try await client.listProjects() : []
            try Task.checkCancellation()
            guard self.client === client, snapshotSequence == sequence else { return false }
            status = newStatus; threads = newThreads; projects = newProjects; connection = .online
        } catch {
            guard !Task.isCancelled, self.client === client, snapshotSequence == sequence else { return false }
            throw error
        }
        if let id = selectedID {
            guard matchesSharedSelection() else { return false }
            if ownerRef == nil, let previousInstance, !previousInstance.isEmpty, previousInstance == status?.daemonInstanceId,
               let summary = previousSummary, summary.id == id, !summary.status.isActive,
               summary == threads.first(where: { $0.id == id }),
               let current = details?.thread, current.id == id, detailError == nil,
               current.ref == summary.ref, current.parentHandoff == summary.parentHandoff,
               (current.childHandoffs ?? []) == (summary.childHandoffs ?? []),
               current.status == summary.status, current.updatedAt == summary.updatedAt,
               current.draftGeneration == summary.draftGeneration,
               current.effectiveQueuedCount == summary.effectiveQueuedCount,
               current.finishedTurnCount == summary.finishedTurnCount {
                if permissionConflict?.id == id { message = nil }
                return true
            }
            let applied = try await loadDetail(id: id)
            return applied && snapshotSequence == sequence
        }
        return true
    }

    @discardableResult func refresh() async -> Bool {
        do { return try await snapshot() && detailError == nil }
        catch { handleConnectionError(error); message = japanese ? "更新できませんでした。\(error.localizedDescription)" : "Could not refresh: \(error.localizedDescription)"; return false }
    }

    func select(_ id: String?, expectedRef: ThreadRef? = nil) async {
        if let expectedRef {
            guard id == expectedRef.threadId, RelatedThreadLink.resolve(expectedRef, in: threads) != nil else { return }
        }
        beginSelection(id)
        selectedRef = expectedRef
        if let id { await refreshSelection(id) }
    }

    private func beginSelection(_ id: String?) {
        if id == nil {
            history = []
        } else if let details, details.thread.id != id {
            history.append(PreviousSession(detail: details, expectedRef: selectedRef, olderTurns: olderTurns,
                                           hasMore: hasMoreOlderTurns, cursor: olderTurnsCursor))
        }
        setSelection(id)
    }

    func openSessionLink(_ id: String) async {
        guard let client, let transport else {
            message = japanese ? "設定でコンピュータとペアリングしてください。" : "Pair with your computer in Settings to open this session."
            return
        }
        do {
            let session = try await transport.ownerSession(id: id)
            guard self.client === client, !Task.isCancelled else { return }
            beginSelection(session.detail.thread.id)
            applyDetail(session)
        } catch {
            guard self.client === client else { return }
            if case APIError.rpc(let code, let reason) = error {
                message = reason.isEmpty ? code : reason
            } else {
                handleConnectionError(error)
                message = japanese ? "セッションを開けませんでした。" : "Could not open the session."
            }
        }
    }

    // Restore the visible page synchronously so a pop keeps its scroll view and loaded history.
    func popSessions(to count: Int) {
        guard count < sessionPath.count else { return }
        history.removeLast(history.count - count)
        let previous = history.popLast()
        setSelection(previous?.detail.thread.id, restoring: previous)
        if let selectedID { Task { await refreshSelection(selectedID) } }
    }

    private func setSelection(_ id: String?, restoring previous: PreviousSession? = nil) {
        detailSequence += 1
        if id != selectedID { message = nil; autosaveError = nil }
        capabilities = nil
        selectedRef = previous?.expectedRef
        selectedID = id; details = previous?.detail; detailError = nil
        resetOlderTurns()
        if let previous, matchesSharedSelection(previous.detail.thread) {
            olderTurns = previous.olderTurns
            hasMoreOlderTurns = previous.hasMore
            olderTurnsCursor = previous.cursor
            olderTurnsThreadID = id
        }
    }

    private func refreshSelection(_ id: String) async {
        guard selectedID == id else { return }
        do { try await loadDetail(id: id) }
        catch {
            guard !Task.isCancelled, selectedID == id else { return }
            handleConnectionError(error)
        }
    }

    private func resetOlderTurns() {
        olderTurnsSequence += 1
        olderTurns = []
        hasMoreOlderTurns = false
        loadingOlderTurns = false
        olderTurnsError = nil
        olderTurnsCursor = nil
        olderTurnsThreadID = nil
    }

    func loadOlderTurns(limit: Int? = nil) async {
        guard let client,
              let id = selectedID,
              let detail = details,
              detail.thread.id == id, matchesSharedSelection(detail.thread),
              !loadingOlderTurns,
              hasMoreOlderTurns,
              let cursor = olderTurnsCursor ?? olderTurns.first?.id ?? detail.turns.first?.id,
              !cursor.isEmpty else { return }
        loadingOlderTurns = true
        olderTurnsError = nil
        olderTurnsSequence += 1
        let sequence = olderTurnsSequence
        defer {
            if olderTurnsSequence == sequence { loadingOlderTurns = false }
        }
        do {
            let page = try await client.getMobileThreadTurns(id: id, beforeTurnID: cursor, limit: limit)
            try Task.checkCancellation()
            guard selectedID == id, self.client === client, olderTurnsSequence == sequence, page.threadId == id,
                  matchesSharedSelection(detail.thread) else { return }
            let existingIDs = Set(olderTurns.map(\.id)).union((details?.turns ?? []).map(\.id))
            var seen = Set<String>()
            let fresh = page.turns.filter { !existingIDs.contains($0.id) && seen.insert($0.id).inserted }
            olderTurns = fresh + olderTurns
            olderTurnsThreadID = id
            hasMoreOlderTurns = page.hasMoreTurns
            olderTurnsCursor = page.nextCursor ?? olderTurns.first?.id
        } catch {
            guard !Task.isCancelled, selectedID == id, self.client === client, olderTurnsSequence == sequence else { return }
            if case APIError.rpc(let code, let message) = error {
                olderTurnsError = message.isEmpty ? code : message
                return
            }
            handleConnectionError(error)
            olderTurnsError = japanese ? "以前のメッセージを読み込めませんでした。" : "Could not load earlier messages."
        }
    }

    // A shared link identifies both the owner and the session, but detail requests use only the ID.
    private func matchesSharedSelection(_ thread: ThreadItem? = nil) -> Bool {
        guard let selectedRef else { return true }
        guard selectedRef.canOpen(in: threads), thread.map(selectedRef.matches) != false,
              ownerRef == nil || thread == nil || (thread?.ownerMachineId == ownerRef?.machineId && thread?.readOnly == false) else {
            details = nil
            resetOlderTurns()
            detailError = "\(UIString.unresolvedHandoff.text(language)): \(selectedRef.machineId) / \(selectedRef.threadId)"
            return false
        }
        return true
    }

    @discardableResult private func loadDetail(id: String) async throws -> Bool {
        guard matchesSharedSelection() else { return false }
        guard let client, let transport else {
            detailError = japanese ? "設定でコンピュータとペアリングしてください。" : "Pair with your computer in Settings."
            return false
        }
        detailSequence += 1
        let sequence = detailSequence
        do {
            let value = try await transport.ownerSession(id: id)
            try Task.checkCancellation()
            guard selectedID == id, self.client === client, detailSequence == sequence else { return false }
            guard matchesSharedSelection(value.detail.thread) else { return false }
            applyDetail(value)
            return true
        } catch {
            guard !Task.isCancelled, selectedID == id, self.client === client, detailSequence == sequence,
                  matchesSharedSelection() else { return false }
            details = nil
            resetOlderTurns()
            if case APIError.rpc(let code, let message) = error {
                detailError = message.isEmpty ? code : message
                return false
            }
            detailError = japanese ? "セッションの詳細を読み込めませんでした。" : "Could not load session details."
            throw error
        }
    }

    private func applyDetail(_ session: OwnerSession) {
        let value = session.detail
        capabilities = session.capabilities
        if details?.thread.rewindTurnId != value.thread.rewindTurnId { resetOlderTurns() }
        let previous = olderTurns + (details?.turns ?? [])
        details = value
        if let conflict = permissionConflict, value.thread.id == conflict.id,
           value.thread.status != .waitingPermission || value.turns.last.map({ turn in
               turn.id != conflict.turnID || !turn.events.contains { $0.unansweredPermissionID == conflict.requestID }
           }) == true {
            message = nil
        }
        confirmError(value.thread)
        detailError = nil
        if olderTurnsThreadID == value.thread.id && (loadingOlderTurns || !olderTurns.isEmpty),
           let first = value.turns.first, let index = previous.firstIndex(where: { $0.id == first.id }) {
            // A rewind and replacement can both finish between refreshes.
            olderTurns = Array(previous[..<index])
        } else {
            if loadingOlderTurns { resetOlderTurns() }
            olderTurns = []
            olderTurnsThreadID = value.thread.id
            hasMoreOlderTurns = value.hasMoreTurns ?? false
            olderTurnsCursor = value.nextCursor ?? value.turns.first?.id
            olderTurnsError = nil
        }
    }

    private func handleConnectionError(_ error: Error) {
        guard connection != .unauthorized else { return }
        switch error {
        case HTTPTransportError.unauthorized, APIError.rpc("unauthorized", _):
            let old = transport
            onOwnerRevoked?()
            if let device {
                devices.removeAll { $0.machineID == device.machineID }
                do { try DeviceKeychain.save(devices) }
                catch { message = error.localizedDescription }
            }
            clearPairing()
            connection = .unauthorized
            if ownerRef != nil { detailError = connection.guidance(language) }
            Task { await old?.close() }
        default:
            connection = .offline
            if ownerRef != nil && details == nil { detailError = connection.guidance(language) }
            resetJudgeStatus()
        }
    }

    /// Cached judge status belongs to one owner; clear it on disconnect or
    /// unpair so a reconnecting device never displays a stale value.
    func resetJudgeStatus() {
        judgeStatus = nil
        judgeStatusUnavailable = false
    }

    func inboxSections(for filter: InboxFilter) -> InboxFilter.Sections {
        if let cachedInbox, cachedInbox.filter == filter { return cachedInbox.sections }
        let sections = filter.sections(in: threads, isErrorConfirmed: isErrorConfirmed)
        cachedInbox = (filter, sections)
        return sections
    }

    func isErrorConfirmed(_ thread: ThreadItem) -> Bool {
        guard thread.status == .error, let count = thread.finishedTurnCount else { return false }
        return count <= (confirmedErrorTurnCounts[thread.id] ?? -1)
    }

    private func confirmError(_ thread: ThreadItem) {
        guard thread.status == .error else { return }
        // Older cores provide the count only in the list. Use it when both responses describe the same revision.
        let count = thread.finishedTurnCount ?? threads.first {
            $0.id == thread.id && $0.status == .error && $0.updatedAt == thread.updatedAt
        }?.finishedTurnCount
        guard let count, count > (confirmedErrorTurnCounts[thread.id] ?? -1) else { return }
        confirmedErrorTurnCounts[thread.id] = count
        defaults.set(confirmedErrorTurnCounts, forKey: Self.confirmedErrorsKey)
    }

    // Mutation responses are authoritative; a later refresh failure does not undo them.
    private func afterMutation(_ client: APIClient, _ text: String) async {
        guard self.client === client else { return }
        message = text
        do { try await snapshot() } catch {
            handleConnectionError(error)
            guard self.client === client else { return }
            message = japanese ? "\(text)最新の状態を読み込めませんでした。更新して再試行してください。"
                : "\(text) Could not load the latest state. Refresh to try again."
        }
    }

    // An internal error or an oversized reply can happen after the transaction commits.
    private func rejectionReason(_ error: Error) -> String? {
        switch error {
        case APIError.rpc(let code, let message) where code != "internal" && code != "response_too_large":
            return message.isEmpty ? code : message
        case HTTPTransportError.unauthorized:
            return japanese ? "この端末を再度ペアリングしてください。" : "This device needs to be paired again."
        default:
            return nil
        }
    }

    private func mutationFailure(_ client: APIClient, _ error: Error, action: String, prefix: String = "") async {
        guard self.client === client else { return }
        if let reason = rejectionReason(error) {
            let conflict = (error as? APIError)?.isConflict == true
            let warning = conflict ? (japanese ? "変更が競合しています。" : "The changes conflict. ") : ""
            message = japanese ? "\(prefix)\(warning)\(action)できませんでした。\(reason)"
                : "\(prefix)\(warning)Could not \(action): \(reason)"
        } else {
            message = japanese ? "\(prefix)結果を確認できませんでした。更新して最新の状態を確認してください。"
                : "\(prefix)Could not confirm the result. Refresh to check the latest state."
        }
        do { try await snapshot() } catch { handleConnectionError(error) }
    }

    func autosave(id: String, draft: DraftPayload, generation: UInt64, revision: Int, preserveAttachments: Bool = false) async -> SaveOutcome {
        guard let client, connection == .online, !busy, !autosavingIDs.contains(id) else { return .rejected }
        autosavingIDs.insert(id)
        defer { autosavingIDs.remove(id) }
        do {
            let saved = try await client.saveMobileDraft(id: id, draft: draft, expectedDraftGeneration: generation, preserveAttachments: preserveAttachments)
            guard self.client === client else { return .rejected }
            guard let savedGeneration = saved.draftGeneration else {
                if selectedID == id { autosaveError = japanese ? "保存した下書きのバージョンを確認できませんでした。更新して再試行してください。" : "Could not confirm the saved draft version. Refresh to try again." }
                return .refreshRequired
            }
            if var local = localDrafts[id], local.generation == generation {
                local.generation = savedGeneration
                if local.revision == revision { local.dirty = false }
                localDrafts[id] = local
            }
            autosaveGenerations[id] = savedGeneration
            if selectedID == id { autosaveError = nil }
            return .saved(savedGeneration)
        } catch {
            guard self.client === client, selectedID == id else { return .refreshRequired }
            if (error as? APIError)?.isConflict == true {
                autosaveError = japanese ? "下書きが変更されました。入力内容を確認して更新してください。" : "The draft has changed. Review your input and refresh."
                return .refreshRequired
            }
            if let reason = rejectionReason(error) {
                autosaveError = japanese ? "下書きを保存できませんでした。\(reason)" : "Could not save the draft. \(reason)"
                return .rejected
            }
            handleConnectionError(error)
            autosaveError = japanese ? "下書きが保存されたか確認できませんでした。" : "Could not confirm that the draft was saved."
            return .refreshRequired
        }
    }

    func save(id: String, draft: DraftPayload, generation: UInt64, send: Bool, preserveAttachments: Bool = false) async -> SaveOutcome {
        guard let client, !busy, connection == .online else { return .rejected }
        busy = true; defer { busy = false }
        let submitted = localDrafts[id]
        let saved: MutationResult
        do { saved = try await client.saveMobileDraft(id: id, draft: draft, expectedDraftGeneration: generation, preserveAttachments: preserveAttachments) }
        catch {
            await mutationFailure(client, error, action: japanese ? "下書きを保存" : "save the draft")
            if (error as? APIError)?.isConflict == true || rejectionReason(error) == nil { return .refreshRequired }
            return .rejected
        }
        guard self.client === client else { return .rejected }
        guard send else {
            await afterMutation(client, japanese ? "下書きを保存しました。" : "Draft saved.")
            return .saved(saved.draftGeneration)
        }
        guard let savedGeneration = saved.draftGeneration else {
            await afterMutation(client, japanese ? "下書きを保存しましたが、バージョンを取得できませんでした。送信前に更新してください。" : "Draft saved, but the saved version is missing. Refresh before sending.")
            return .saved(nil)
        }
        do { _ = try await client.sendThread(id: id, draftGeneration: savedGeneration) }
        catch {
            await mutationFailure(client, error, action: japanese ? "メッセージを送信" : "send the message", prefix: japanese ? "下書きを保存しました。" : "Draft saved. ")
            return rejectionReason(error) == nil ? .refreshRequired : .saved(savedGeneration)
        }
        guard self.client === client else { return .rejected }
        if localDrafts[id] == submitted {
            localDrafts[id] = nil
            autosaveGenerations[id] = nil
        }
        await afterMutation(client, japanese ? "メッセージを受け付けました。" : "Message accepted.")
        return .sent
    }

    func create(projectID: String, draft: DraftPayload, send: Bool) async -> Bool {
        guard let client, !busy, connection == .online else { return false }
        busy = true; defer { busy = false }
        let created: MutationResult
        do { created = try await client.createMobileDraft(projectId: projectID, draft: draft) }
        catch {
            guard self.client === client else { return false }
            await mutationFailure(client, error, action: japanese ? "下書きを作成" : "create the draft")
            guard self.client === client, rejectionReason(error) == nil else { return false }
            // The computer may have committed the draft. Keep a local copy without retrying.
            unconfirmedCreation = .init(projectID: projectID, draft: draft)
            message = japanese
                ? "作成結果を確認できません。Inbox を更新し、セッションがなければ入力を復元してください。"
                : "Could not confirm creation. Refresh the Inbox and restore your input only if the session is missing."
            return true
        }
        guard self.client === client else { return false }
        unconfirmedCreation = nil
        setSelection(created.id)
        guard send else { await afterMutation(client, japanese ? "下書きを作成しました。" : "Draft created."); return true }
        guard let generation = created.draftGeneration else {
            await afterMutation(client, japanese ? "下書きを作成しましたが、バージョンを取得できませんでした。送信前に更新してください。" : "Draft created, but the saved version is missing. Refresh before sending.")
            return true
        }
        do { _ = try await client.sendThread(id: created.id, draftGeneration: generation) }
        catch { await mutationFailure(client, error, action: japanese ? "メッセージを送信" : "send the message", prefix: japanese ? "下書きを作成しました。" : "Draft created. "); return true }
        await afterMutation(client, japanese ? "メッセージを受け付けました。" : "Message accepted."); return true
    }

    func stop(id: String, turnID: String) async {
        guard let client, !busy, connection == .online else { return }
        busy = true; defer { busy = false }
        do { _ = try await client.stopThread(id: id, turnId: turnID); await afterMutation(client, japanese ? "停止要求を受け付けました。" : "Stop request accepted.") }
        catch { await mutationFailure(client, error, action: japanese ? "実行を停止" : "stop the run") }
    }

    struct ArchiveGroup {
        let source: ThreadItem
        let ids: [String]
        var name: String { source.project?.name ?? source.cwd }
    }

    func archiveGroup(for source: ThreadItem) -> ArchiveGroup? {
        let matches = threads.filter { thread in
            guard !thread.readOnly, !thread.isArchived else { return false }
            if let project = source.project { return thread.project?.id == project.id }
            return !source.cwd.isEmpty && thread.normalizedCwd == source.normalizedCwd
        }
        guard matches.contains(where: { $0.id == source.id }),
              matches.allSatisfy({ !$0.status.isActive && $0.rewindTurnId == nil
                  && !autosavingIDs.contains($0.id) && localDrafts[$0.id]?.dirty != true }) else { return nil }
        return ArchiveGroup(source: source, ids: matches.map(\.id).sorted())
    }

    func archive(_ group: ArchiveGroup) async {
        guard let client, !busy, connection == .online, selectedID == nil else { return }
        guard archiveGroup(for: group.source)?.ids == group.ids else {
            message = UIString.archiveGroupBusy.text(language)
            return
        }
        busy = true
        defer { busy = false }
        do {
            for id in group.ids {
                guard self.client === client else { return }
                try await client.requestThreadArchive(id: id)
            }
            await afterMutation(client, japanese ? "セッションをアーカイブしました。" : "Sessions archived.")
        } catch {
            await mutationFailure(client, error, action: japanese ? "セッションをアーカイブ" : "archive sessions")
        }
    }

    func archive(id: String) async {
        guard let client, !busy, connection == .online, selectedID == id,
              let thread = details?.thread, thread.id == id, details?.executionBlock != "scope",
              !thread.readOnly, !thread.isArchived, !thread.status.isActive, thread.rewindTurnId == nil,
              !autosavingIDs.contains(id), localDrafts[id]?.dirty != true else { return }
        busy = true; defer { busy = false }
        do {
            try await client.requestThreadArchive(id: id)
            guard self.client === client else { return }
            if selectedID == id { await select(nil) }
            await afterMutation(client, japanese ? "セッションをアーカイブしました。" : "Session archived.")
        } catch {
            await mutationFailure(client, error, action: japanese ? "セッションをアーカイブ" : "archive the session")
        }
    }

    func loadSuggestion(_ suggestion: PromptSuggestion, for target: PromptSuggestion.Target?) async {
        await suggestion.load(for: target, using: client)
    }

    func previewFile(threadID: String, path: String) async throws -> MobileFilePreview {
        guard let client else { throw URLError(.notConnectedToInternet) }
        return try await client.previewFile(threadID: threadID, path: path)
    }

    var lastModelProvider: ProviderKind {
        ProviderKind.enabledDefault(modelSelections.lastProvider)
    }

    func lastModel(for provider: ProviderKind) -> String {
        modelSelections.lastModels[provider.rawValue] ?? ""
    }

    func recentModels(for provider: ProviderKind) -> [String] {
        modelSelections.recentModels[provider.rawValue] ?? []
    }

    func recordModelSelection(provider: ProviderKind, model: String) {
        var selections = modelSelections
        selections.lastProvider = provider
        selections.lastModels[provider.rawValue] = model
        if !model.isEmpty {
            let previous = recentModels(for: provider).filter { $0 != model }
            selections.recentModels[provider.rawValue] = [model] + previous.prefix(7)
        }
        modelSelections = selections
        if let data = try? JSONEncoder().encode(selections) {
            defaults.set(data, forKey: Self.modelSelectionsKey)
        }
    }

    func loadModels() async {
        guard let client else { return }
        modelLoadError = nil
        do {
            let catalog = try await client.fetchModels()
            if self.client === client { models = catalog }
        } catch {
            if self.client === client, !Task.isCancelled {
                modelLoadError = japanese ? "モデルを読み込めませんでした。デフォルトのモデルで続行できます。" : "Could not load models. You can continue with the default model."
            }
        }
    }

    func takeQueueDraft(id: String, appendingTo prompt: String) -> String {
        guard let queued = queueDrafts.removeValue(forKey: id) else { return prompt }
        return prompt.isEmpty ? queued : prompt + "\n" + queued
    }

    func enqueue(id: String, turnID: String, prompt: String) async -> Bool {
        guard let client, !busy, connection == .online else { return false }
        busy = true; defer { busy = false }
        do {
            try await client.enqueueMobileMessage(id: id, turnId: turnID, prompt: prompt)
            guard self.client === client else { return false }
            if queueDrafts[id] == prompt { queueDrafts[id] = nil }
            await afterMutation(client, japanese ? "次のメッセージをキューに追加しました。" : "Next message queued.")
            return true
        } catch {
            await mutationFailure(client, error, action: japanese ? "メッセージをキューに追加" : "queue the message")
            return false
        }
    }

    struct ReplacementEdit {
        let session: OwnerPrompt
        var text: String
        var settings: SessionSettings
    }
    @Published var replacements: [String: ReplacementEdit] = [:]

    var canEditDraftSettings: Bool {
        ownerRef == nil && details?.thread.rewindTurnId == nil && currentSession?.canChangeModel == true
            && (details?.executionBlock ?? "").isEmpty
    }

    struct OwnerPrompt: Equatable {
        let ref: ThreadRef
        let turnID: String
        let provider: ProviderKind
        let mode: PermissionMode?
        let generation: UInt64
        let queue: Bool
        let rewindID: String?
        let settings: SessionSettings
        let canChangeModel: Bool
    }

    var rewindAction: OwnerPrompt? {
        guard let session = currentSession, !session.queue, details?.deviceScope == "full",
              capabilities?.supportsRewind == true, details?.executionBlock != "project",
              details?.executionBlock != "scope" else { return nil }
        if session.rewindID == nil {
            guard (details?.executionBlock ?? "").isEmpty, details?.thread.effectiveQueuedCount == 0,
                  !autosavingIDs.contains(session.ref.threadId), localDrafts[session.ref.threadId]?.dirty != true else { return nil }
        }
        return session
    }

    func changeRewind(_ expected: OwnerPrompt, target: String?) async {
        guard let client, let transport, !busy, connection == .online, expected == rewindAction,
              (target == nil) == (expected.rewindID != nil) else { return }
        if let target, !displayedTurns.contains(where: { $0.id == target }) { return }
        busy = true
        defer { busy = false }
        do {
            try await transport.changeRewind(expected, target: target)
            guard self.client === client else { return }
            if target == nil { replacements[expected.ref.threadId] = nil }
            await afterMutation(client, target == nil ? "Rewind undone." : "Session rewound.")
        } catch {
            await mutationFailure(client, error, action: target == nil ? "undo rewind" : "rewind")
        }
    }

    var ownerPrompt: OwnerPrompt? {
        guard let session = currentSession, (details?.executionBlock ?? "").isEmpty,
              ownerRef != nil || session.rewindID != nil else { return nil }
        if session.rewindID != nil, details?.draftIsTruncated == true { return nil }
        return session
    }

    private var currentSession: OwnerPrompt? {
        guard let details, let ref = ownerRef ?? details.thread.ref, ref.matches(details.thread),
              selectedID == ref.threadId, ref.canOpen(in: threads), ref.machineId == status?.machineId,
              details.deviceScope == "full" || details.deviceScope == "execute",
              let generation = details.thread.draftGeneration else { return nil }
        let thread = details.thread
        let pending = thread.rewindTurnId != nil
        if pending {
            guard thread.rewindTurnId?.isEmpty == false, details.deviceScope == "full", capabilities?.supportsRewind == true,
                  generation > 0, details.draft != nil, !thread.status.isActive else { return nil }
        }
        guard let turnID = pending ? capabilities?.latestTurnId : details.turns.last?.id, !turnID.isEmpty,
              !thread.readOnly, !thread.isArchived, thread.status != .draft, thread.crashRecovery == nil,
              !thread.status.isActive || (thread.canStop == true && thread.status == .running &&
                  (thread.currentTurnId == nil || thread.currentTurnId == turnID)) else { return nil }
        return OwnerPrompt(ref: ref, turnID: turnID, provider: thread.provider,
                           mode: thread.permissionMode, generation: generation, queue: thread.status.isActive,
                           rewindID: thread.rewindTurnId,
                           settings: .init(model: thread.model ?? "", effort: thread.effort, fast: thread.fast ?? false),
                           canChangeModel: !thread.status.isActive && capabilities?.supportsContinuationSettings == true)
    }

    func submitOwnerPrompt(_ expected: OwnerPrompt, text: String, settings: SessionSettings? = nil) async -> Bool {
        guard let client, let transport, !busy, connection == .online, expected == ownerPrompt,
              settings == nil || expected.canChangeModel,
              !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return false }
        let id = expected.ref.threadId
        if expected.queue { return await enqueue(id: id, turnID: expected.turnID, prompt: text) }
        busy = true
        defer { busy = false }
        do {
            try await transport.sendPrompt(expected, text: text, settings: settings)
            guard self.client === client else { return false }
            if expected.rewindID != nil { replacements[id] = nil }
            await afterMutation(client, japanese ? "メッセージを受け付けました。" : "Message accepted.")
            return true
        } catch {
            await mutationFailure(client, error, action: japanese ? "メッセージを送信" : "send the message")
            return false
        }
    }

    var hasCurrentPermissionDetail: Bool {
        guard let id = selectedID, let details, details.thread.id == id,
              let listed = threads.first(where: { $0.id == id }),
              ownerRef == nil || (details.deviceScope == "full" && details.executionBlock != "project"
                  && details.thread.rewindTurnId == nil && details.thread.crashRecovery == nil),
              listed.status == .waitingPermission, !listed.readOnly, !listed.isArchived,
              listed.canAnswerPermission == true, listed.updatedAt == details.thread.updatedAt else { return false }
        return listed.currentTurnId == nil || listed.currentTurnId == details.turns.last?.id
    }

    func answer(id: String, turnID: String, requestID: String, optionID: String) async {
        guard let client, !busy, selectedID == id, hasCurrentPermissionDetail, let details,
              case .pending(let items, nil) = PermissionApprovalState.resolve(detail: details, connection: connection),
              items.contains(where: { $0.turnID == turnID && $0.requestID == requestID &&
                  $0.options.contains(where: { $0.optionId == optionID }) }) else { return }
        busy = true; defer { busy = false }
        do { _ = try await client.answerPermission(id: id, turnId: turnID, requestId: requestID, optionId: optionID); await afterMutation(client, japanese ? "回答を受け付けました。" : "Response accepted.") }
        catch let error as APIError where error.isConflict {
            guard self.client === client, selectedID == id else { return }
            // Either this refresh or a newer watch snapshot can confirm resolution.
            permissionConflict = (id, turnID, requestID)
            await refresh()
            guard self.client === client, selectedID == id, let conflict = permissionConflict else { return }
            message = japanese ? "回答が競合しました。セッションの最新の状態を確認してください。"
                : "The response conflicted with another change. Check the latest session state."
            permissionConflict = conflict
        } catch {
            await mutationFailure(client, error, action: japanese ? "リクエストに回答" : "answer the request")
        }
    }

    /// Fetches the sanitized read-only judge status. Failures clear the value
    /// and set a flag; server error text is never stored or shown.
    func loadJudgeStatus() async {
        guard let client, connection == .online else { return }
        do {
            let status = try await client.fetchJudgeStatus()
            guard self.client === client, !Task.isCancelled else { return }
            judgeStatus = status
            judgeStatusUnavailable = false
        } catch {
            guard self.client === client, !Task.isCancelled else { return }
            judgeStatus = nil
            judgeStatusUnavailable = true
        }
    }
}

extension AppStore {
    func hostUpdate(_ action: String, version: String, id: String, whenIdle: Bool, open: Bool,
                    channel: String, checks: String, machine: String) async throws -> HostUpdateStatus {
        guard let client, device?.machineID == machine else { throw CancellationError() }
        let result = try await client.hostUpdate(action, version: version, id: id, whenIdle: whenIdle,
                                                 open: open, channel: channel, checks: checks)
        guard self.client === client, !Task.isCancelled else { throw CancellationError() }
        return result
    }
}
