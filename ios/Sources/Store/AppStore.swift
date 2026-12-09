import Foundation
import SwiftUI
import ShioriShared

@MainActor
final class AppStore: ObservableObject {
    enum Connection: String {
        case unpaired = "未接続", connecting = "接続中", online = "接続済み", offline = "オフライン", unauthorized = "再認証が必要"

        var guidance: String {
            switch self {
            case .unpaired:
                "Mac の Shiori 設定から QR コードを表示してペアリングしてください。"
            case .connecting:
                "Mac の Shiori デーモンへ接続しています。"
            case .online:
                "Mac と接続中です。"
            case .offline:
                "Mac に接続できません。Tailscale の接続と Mac の Shiori デーモン起動を確認し、再読込してください。"
            case .unauthorized:
                "この端末の認証が失効しました。ペアリングを解除してから、Mac の設定で新しい QR コードを読み取って再ペアリングしてください。"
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
    @Published var device: PairedDevice?
    @Published var threads: [ThreadItem] = []
    @Published var projects: [ProjectItem] = []
    @Published var details: MobileThreadDetails?
    @Published var detailError: String?
    @Published var olderTurns: [MobileTurn] = []
    @Published var hasMoreOlderTurns = false
    @Published var loadingOlderTurns = false
    @Published var olderTurnsError: String?
    @Published var selectedID: String?
    @Published var status: CoreStatus?
    @Published var message: String?
    @Published var busy = false
    @Published var models = ModelCatalog.empty
    @Published var modelLoadError: String?
    private struct ModelSelections: Codable {
        var lastProvider: ProviderKind?
        var lastModels: [String: String] = [:]
        var recentModels: [String: [String]] = [:]
    }
    @Published private var modelSelections: ModelSelections
    private static let modelSelectionsKey = "shiori.ios.modelSelections.v1"
    private static let confirmedErrorsKey = "shiori.ios.confirmedErrorTurnCounts"
    @Published private var confirmedErrorTurnCounts: [String: Int]
    private let defaults: UserDefaults

    struct LocalDraft {
        var prompt: String
        var generation: UInt64?
        var revision: Int
        var dirty: Bool
        var tailTurnID: String? = nil
        var attachments = DraftAttachmentEditorState()
        var attachmentGeneration: UInt64? = nil
    }
    @Published var autosavingIDs: Set<String> = []
    @Published var autosaveError: String?
    @Published var autosaveGenerations: [String: UInt64] = [:]
    var localDrafts: [String: LocalDraft] = [:]
    private var client: APIClient?
    private var transport: HTTPTransport?
    private var observer: Task<Void, Never>?
    private var active = false
    private var observerEpoch = 0
    private var snapshotSequence = 0
    private var detailSequence = 0
    private var olderTurnsSequence = 0
    private var olderTurnsCursor: String?
    private var olderTurnsThreadID: String?
    private var generation: UInt64 = 0
    private var instanceID: String?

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

    init(client: APIClient? = nil, defaults: UserDefaults = .standard) {
        self.defaults = defaults
        confirmedErrorTurnCounts = defaults.dictionary(forKey: Self.confirmedErrorsKey) as? [String: Int] ?? [:]
        modelSelections = defaults.data(forKey: Self.modelSelectionsKey)
            .flatMap { try? JSONDecoder().decode(ModelSelections.self, from: $0) } ?? ModelSelections()
        if let client {
            self.client = client
            connection = .online
            return
        }
        do {
            if let device = try DeviceKeychain.load() { try configure(device) }
        } catch { message = error.localizedDescription }
    }

    private func configure(_ device: PairedDevice) throws {
        let transport = try HTTPTransport(device: device)
        self.device = device
        self.transport = transport
        client = APIClient(transport: transport)
        connection = .connecting
    }

    func pair(uri: String) async -> String? {
        guard !busy, device == nil else { return nil }
        busy = true; defer { busy = false }
        do {
            let offer = try PairingOffer(uri: uri.trimmingCharacters(in: .whitespacesAndNewlines))
            let device = try await HTTPTransport.pair(offer, name: UIDevice.current.name)
            try DeviceKeychain.save(device)
            try configure(device)
            start()
            return nil
        } catch { return "ペアリングできません: \(error.localizedDescription)" }
    }

    func unpair() async -> String? {
        guard !busy, let transport else { return nil }
        busy = true; defer { busy = false }
        do { try DeviceKeychain.clear() }
        catch { return "解除できません: \(error.localizedDescription)" }
        observerEpoch += 1
        observer?.cancel(); observer = nil
        client = nil; self.transport = nil; device = nil
        threads = []; projects = []; details = nil; selectedID = nil; status = nil
        detailError = nil; generation = 0; instanceID = nil
        autosaveError = nil; autosaveGenerations = [:]; localDrafts = [:]
        models = .empty; modelLoadError = nil
        resetOlderTurns()
        connection = .unpaired
        let warning: String?
        do {
            try await transport.unregister()
            warning = nil
        } catch HTTPTransportError.unauthorized {
            warning = nil
        } catch {
            warning = "この iPhone の登録を削除しました。Mac 側の失効は確認できなかったため、Mac でこの端末の登録を取り消してください。"
        }
        await transport.close()
        return warning
    }

    func setActive(_ value: Bool) {
        active = value
        if value { start() } else { observerEpoch += 1; observer?.cancel(); observer = nil }
    }

    private func start() {
        guard active, client != nil, observer == nil else { return }
        observerEpoch += 1
        let epoch = observerEpoch
        observer = Task { [weak self] in await self?.observe(epoch: epoch) }
    }

    private func observe(epoch: Int) async {
        var delay: UInt64 = 1
        while !Task.isCancelled && active {
            do {
                if try await snapshot() {
                    delay = 1
                } else if connection != .online {
                    try await Task.sleep(for: .seconds(delay))
                    continue
                }
                while !Task.isCancelled && active {
                    guard let client else { return }
                    let next: UInt64
                    do { next = try await client.waitForChanges(generation: generation) }
                    catch APIError.rpc("capacity", _) {
                        try await Task.sleep(for: .seconds(1))
                        break
                    }
                    if Task.isCancelled { return }
                    // Also refresh on timeout to catch changes outside the daemon.
                    generation = next
                    let applied = try await snapshot()
                    if !applied, connection != .online { break }
                }
            } catch {
                if Task.isCancelled { return }
                handleConnectionError(error)
                if connection == .unauthorized { if observerEpoch == epoch { observer = nil }; return }
                let jitter = UInt64.random(in: 0...500_000_000)
                try? await Task.sleep(nanoseconds: delay * 1_000_000_000 + jitter)
                delay = min(delay * 2, 30)
            }
        }
    }

    // A superseded request cannot confirm that the caller has fresh state.
    @discardableResult private func snapshot() async throws -> Bool {
        guard let client else { return false }
        snapshotSequence += 1
        let sequence = snapshotSequence
        do {
            let newStatus = try await client.fetchStatus()
            let newThreads = try await client.listThreads()
            let newProjects = try await client.listProjects()
            try Task.checkCancellation()
            guard self.client === client, snapshotSequence == sequence else { return false }
            if instanceID != newStatus.daemonInstanceId { generation = 0 }
            instanceID = newStatus.daemonInstanceId
            status = newStatus; threads = newThreads; projects = newProjects; connection = .online
        } catch {
            guard !Task.isCancelled, self.client === client, snapshotSequence == sequence else { return false }
            throw error
        }
        if let id = selectedID {
            let applied = try await loadDetail(id: id)
            return applied && snapshotSequence == sequence
        }
        return true
    }

    @discardableResult func refresh() async -> Bool {
        do { return try await snapshot() && detailError == nil }
        catch { handleConnectionError(error); message = "再読込できません: \(error.localizedDescription)"; return false }
    }

    func select(_ id: String?) async {
        detailSequence += 1
        if id != selectedID { message = nil; autosaveError = nil }
        selectedID = id; details = nil; detailError = nil
        resetOlderTurns()
        guard let id else { return }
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
              detail.thread.id == id,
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
            guard selectedID == id, self.client === client, olderTurnsSequence == sequence, page.threadId == id else { return }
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
            olderTurnsError = "以前のメッセージを取得できません。"
        }
    }

    @discardableResult private func loadDetail(id: String) async throws -> Bool {
        guard let client else {
            detailError = "設定から Mac とペアリングしてください。"
            return false
        }
        detailSequence += 1
        let sequence = detailSequence
        do {
            let value = try await client.getMobileThread(id: id)
            try Task.checkCancellation()
            guard selectedID == id, self.client === client, detailSequence == sequence else { return false }
            let previous = details?.turns ?? []
            let latestIDs = Set(value.turns.map(\.id))
            details = value
            confirmError(value.thread)
            detailError = nil
            if olderTurnsThreadID == id && (loadingOlderTurns || !olderTurns.isEmpty),
               previous.contains(where: { latestIDs.contains($0.id) }) {
                var seen = latestIDs
                olderTurns = (olderTurns + previous).filter { seen.insert($0.id).inserted }
            } else {
                if loadingOlderTurns { resetOlderTurns() }
                olderTurns = []
                olderTurnsThreadID = id
                hasMoreOlderTurns = value.hasMoreTurns ?? false
                olderTurnsCursor = value.nextCursor ?? value.turns.first?.id
                olderTurnsError = nil
            }
            return true
        } catch {
            guard !Task.isCancelled, selectedID == id, self.client === client, detailSequence == sequence else { return false }
            details = nil
            resetOlderTurns()
            if case APIError.rpc(let code, let message) = error {
                detailError = message.isEmpty ? code : message
                return false
            }
            detailError = "詳細を取得できません。"
            throw error
        }
    }

    private func handleConnectionError(_ error: Error) {
        if let error = error as? HTTPTransportError, case .unauthorized = error { connection = .unauthorized }
        else { connection = .offline }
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
    private func afterMutation(_ text: String) async {
        message = text
        do { try await snapshot() } catch { handleConnectionError(error); message = "\(text) 最新状態を取得できません。再読込してください。" }
    }

    // An internal error or an oversized reply can happen after the transaction commits.
    private func rejectionReason(_ error: Error) -> String? {
        switch error {
        case APIError.rpc(let code, let message) where code != "internal" && code != "response_too_large":
            return message.isEmpty ? code : message
        case HTTPTransportError.unauthorized:
            return "端末の再認証が必要です。"
        default:
            return nil
        }
    }

    private func mutationFailure(_ error: Error, action: String = "操作", prefix: String = "") async {
        if let reason = rejectionReason(error) {
            let conflict = (error as? APIError)?.isConflict == true ? "競合しました。" : ""
            message = "\(prefix)\(conflict)\(action)できません: \(reason)"
        } else {
            message = "\(prefix)\(action)結果を確認できません。最新状態を確認してください。"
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
                if selectedID == id { autosaveError = "保存世代を確認できません。再読込してください。" }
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
                autosaveError = "下書きが更新されています。入力を確認して再読込してください。"
                return .refreshRequired
            }
            if let reason = rejectionReason(error) {
                autosaveError = "下書きを保存できません。\(reason)"
                return .rejected
            }
            handleConnectionError(error)
            autosaveError = "下書きの保存結果を確認できません。"
            return .refreshRequired
        }
    }

    func save(id: String, draft: DraftPayload, generation: UInt64, send: Bool, preserveAttachments: Bool = false) async -> SaveOutcome {
        guard let client, !busy, connection == .online else { return .rejected }
        busy = true; defer { busy = false }
        let saved: MutationResult
        do { saved = try await client.saveMobileDraft(id: id, draft: draft, expectedDraftGeneration: generation, preserveAttachments: preserveAttachments) }
        catch {
            await mutationFailure(error, action: "下書きを保存")
            if (error as? APIError)?.isConflict == true || rejectionReason(error) == nil { return .refreshRequired }
            return .rejected
        }
        guard send else {
            await afterMutation("下書きを保存しました。")
            return .saved(saved.draftGeneration)
        }
        guard let savedGeneration = saved.draftGeneration else {
            await afterMutation("下書きは保存しました。保存世代がないため送信していません。")
            return .saved(nil)
        }
        do { _ = try await client.sendThread(id: id, draftGeneration: savedGeneration) }
        catch {
            await mutationFailure(error, action: "送信", prefix: "下書きは保存しました。")
            return rejectionReason(error) == nil ? .refreshRequired : .saved(savedGeneration)
        }
        await afterMutation("送信を受け付けました。")
        return .sent
    }

    func create(projectID: String, draft: DraftPayload, send: Bool) async -> Bool {
        guard let client, !busy, connection == .online else { return false }
        busy = true; defer { busy = false }
        let created: MutationResult
        do { created = try await client.createMobileDraft(projectId: projectID, draft: draft) }
        catch {
            await mutationFailure(error, action: "下書きを作成")
            // A lost create response may already have created a draft. Close the composer
            // so the refreshed Inbox can be inspected before another attempt.
            return rejectionReason(error) == nil
        }
        detailSequence += 1
        selectedID = created.id; details = nil; detailError = nil
        resetOlderTurns()
        guard send else { await afterMutation("下書きを作成しました。"); return true }
        guard let generation = created.draftGeneration else {
            await afterMutation("下書きは作成しました。保存世代がないため送信していません。")
            return true
        }
        do { _ = try await client.sendThread(id: created.id, draftGeneration: generation) }
        catch { await mutationFailure(error, action: "送信", prefix: "下書きは作成しました。"); return true }
        await afterMutation("送信を受け付けました。"); return true
    }

    func stop(id: String, turnID: String) async {
        guard let client, !busy, connection == .online else { return }
        busy = true; defer { busy = false }
        do { _ = try await client.stopThread(id: id, turnId: turnID); await afterMutation("停止を受け付けました。") }
        catch { await mutationFailure(error, action: "停止") }
    }

    func archive(id: String) async {
        guard let client, !busy, connection == .online, selectedID == id,
              let thread = details?.thread, thread.id == id,
              !thread.readOnly, !thread.isArchived, !thread.status.isActive,
              !autosavingIDs.contains(id), localDrafts[id]?.dirty != true else { return }
        busy = true; defer { busy = false }
        do {
            try await client.requestThreadArchive(id: id)
            if selectedID == id { await select(nil) }
            await afterMutation("アーカイブしました。")
        } catch {
            await mutationFailure(error, action: "アーカイブ")
        }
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
                modelLoadError = "モデル一覧を取得できません。既定のモデルで続行できます。"
            }
        }
    }

    func enqueue(id: String, turnID: String, prompt: String) async -> Bool {
        guard let client, !busy, connection == .online else { return false }
        busy = true; defer { busy = false }
        do {
            try await client.enqueueMobileMessage(id: id, turnId: turnID, prompt: prompt)
            await afterMutation("次の指示を予約しました。")
            return true
        } catch {
            await mutationFailure(error, action: "予約")
            return false
        }
    }

    func answer(id: String, turnID: String, requestID: String, optionID: String) async {
        guard let client, !busy, connection == .online else { return }
        busy = true; defer { busy = false }
        do { _ = try await client.answerPermission(id: id, turnId: turnID, requestId: requestID, optionId: optionID); await afterMutation("回答を受け付けました。") }
        catch { await mutationFailure(error, action: "回答") }
    }
}
