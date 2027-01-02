import ShioriCore
import AppKit
import Foundation
import Observation
import SwiftUI
import UserNotifications

extension UILanguage {
    // The daemon and CLI workers cannot read the app's UserDefaults.
    func writeApprovalLanguage(root: URL) throws {
        let file = root.appendingPathComponent("local/approval-language")
        try Data(resolved().rawValue.utf8).write(to: file, options: .atomic)
    }
}

extension ThreadItem {
    var canChangeRewind: Bool {
        !status.isActive && !readOnly && !isArchived && effectiveQueuedCount == 0 && !isForkDraft
    }

    var canRewind: Bool {
        canChangeRewind && rewindTurnId == nil && !turns.isEmpty
    }
}

enum PendingConfirmation: Equatable {
    case archivePinnedThread(ThreadItem)
    case archiveGroup(cwd: String, project: ProjectItem?, ids: [String])
    case deleteThread(ThreadItem)
    case deleteProject(ProjectItem)
    case switchProvider(threadId: String, from: ProviderKind, to: ProviderKind, choice: LastModelSettings? = nil)
}

/// Determine whether changing providers would lose the existing session context.
func needsProviderSwitchWarning(
    thread: ThreadItem,
    from currentProvider: ProviderKind,
    to newProvider: ProviderKind
) -> Bool {
    guard thread.rewindTurnId == nil, currentProvider != newProvider else { return false }
    guard let sessionId = thread.providerSessionId, !sessionId.isEmpty else { return false }
    return true
}

/// Choose the thread list polling interval based on whether any threads are active.
/// Poll less often when no thread is running to reduce CPU wakeups, as with the 1s/2s detail polling intervals.
func listPollInterval(hasActiveThread: Bool) -> Duration {
    .seconds(hasActiveThread ? 2 : 5)
}

/// Count consecutive polling failures and display a warning once they reach the threshold.
struct PollFailureMonitor {
    private(set) var consecutiveFailures: Int = 0

    mutating func recordSuccess() {
        consecutiveFailures = 0
    }

    mutating func recordFailure() {
        consecutiveFailures += 1
    }

    var isDegraded: Bool {
        consecutiveFailures >= 5
    }

    var noticeText: String? {
        guard isDegraded else { return nil }
        return String(format: UIString.storePollFailure.text(UILanguage.stored()), Int64(consecutiveFailures))
    }
}

struct ThreadNotificationPayload: Equatable {
    let identifier: String
    let title: String
    let subtitle: String
    let body: String
}

/// Detect each transition to pending approval, completion, or error once.
/// Track state from both list and detail polls to avoid duplicate or missed notifications.
struct ThreadCompletionTracker {
    private var statusesById: [String: ThreadStatus] = [:]
    private var hasInitializedList: Bool = false

    private static func isTerminalCompletion(_ status: ThreadStatus) -> Bool {
        status == .idle || status == .error
    }

    private static func shouldNotify(previous: ThreadStatus?, current: ThreadStatus) -> Bool {
        ((current == .waitingPermission || current == .needsPermission) && previous != current)
            || (previous?.isActive == true && isTerminalCompletion(current))
    }

    mutating func ingestList(_ items: [ThreadItem]) -> [ThreadItem] {
        var nextStatuses: [String: ThreadStatus] = [:]
        var finished: [ThreadItem] = []
        for item in items where !item.isArchived && !item.readOnly {
            nextStatuses[item.id] = item.status
            if hasInitializedList,
               Self.shouldNotify(previous: statusesById[item.id], current: item.status) {
                finished.append(item)
            }
        }
        statusesById = nextStatuses
        hasInitializedList = true
        return finished
    }

    mutating func ingestThread(_ item: ThreadItem) -> ThreadItem? {
        guard !item.isArchived && !item.readOnly else {
            statusesById.removeValue(forKey: item.id)
            return nil
        }
        let previous = statusesById[item.id]
        statusesById[item.id] = item.status
        guard hasInitializedList else { return nil }
        if Self.shouldNotify(previous: previous, current: item.status) {
            return item
        }
        return nil
    }
}

func threadCompletionNotificationContent(for thread: ThreadItem) -> ThreadNotificationPayload {
    let title: String
    if thread.status == .error {
        if let kind = thread.errorKind {
            title = String(format: UIString.storeNotificationError.text(UILanguage.stored()), kind.label, thread.provider.displayName)
        } else {
            title = String(format: UIString.storeTaskFailed.text(UILanguage.stored()), thread.provider.displayName)
        }
    } else {
        title = String(format: UIString.storeTaskCompleted.text(UILanguage.stored()), thread.provider.displayName)
    }

    var preview = ""
    if thread.status == .error {
        preview = thread.resolvedErrorMessage?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    } else if let lastTurn = thread.turns.last {
        let organized = organizeTurnEvents(lastTurn.events)
        preview = organized.messages
            .last(where: { !($0.text?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true) })?
            .text?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    }
    if preview.isEmpty {
        if let projectName = thread.project?.name.trimmingCharacters(in: .whitespacesAndNewlines), !projectName.isEmpty {
            preview = projectName
        } else {
            let dirName = URL(fileURLWithPath: thread.cwd).lastPathComponent
            preview = dirName.isEmpty ? thread.cwd : dirName
        }
    }

    return ThreadNotificationPayload(
        identifier: "thread-finished-\(thread.id)-\(thread.updatedAt)",
        title: title,
        subtitle: thread.title,
        body: String(preview.prefix(120))
    )
}

enum QuotaReading: Equatable {
    case normal(Double), low(Double), exhausted, stale, disabled, unknown

    init(_ amount: Double) {
        guard (0...100).contains(amount) else { self = .unknown; return }
        self = amount == 0 ? .exhausted : amount <= 10 ? .low(amount) : .normal(amount)
    }

    init(row: QuotaRow, now: Date) {
        if row.note == "disabled" { self = .disabled; return }
        if row.note?.hasPrefix("stale,") == true { self = .stale; return }
        if let reset = row.reset {
            guard let date = parseISO8601Date(reset) else { self = .unknown; return }
            guard date > now else { self = .stale; return }
        }
        self = row.remaining.map(QuotaReading.init) ?? .unknown
    }

    var remaining: Double? {
        switch self {
        case .normal(let amount), .low(let amount): amount
        case .exhausted: 0
        default: nil
        }
    }
}

struct QuotaSnapshot: Codable {
    let rows: [QuotaRow]
    let fetchedAt: Date
}

struct ThreadReadPosition: Equatable {
    let id: String
    let turnCount: Int

    init(_ thread: ThreadItem) {
        id = thread.id
        turnCount = thread.finishedTurnCount ?? (thread.turns.count - (thread.turns.last?.status == "running" ? 1 : 0))
    }
}

extension ThreadItem {
    var canChooseDraftMachine: Bool {
        status == .draft && !readOnly && !isArchived && turns.isEmpty && forkFrom == nil && rewindTurnId == nil
    }

    var hasEarlierTurns: Bool {
        ThreadReadPosition(self).turnCount > turns.count - (turns.last?.status == "running" ? 1 : 0)
    }

    // Only the last turn can still be running. Require it to be in the
    // overlap and replace the entire overlap with the fresh response.
    mutating func restoreExpandedHistory(from previous: ThreadItem) -> Bool {
        guard id == previous.id, ref == previous.ref, ownerMachineId == previous.ownerMachineId,
              rewindTurnId == previous.rewindTurnId, let finishedTurnCount,
              finishedTurnCount >= ThreadReadPosition(previous).turnCount else { return false }
        let start = finishedTurnCount - turns.count + (turns.last?.status == "running" ? 1 : 0)
        guard start > 0, start < previous.turns.count,
              previous.turns[start...].count <= turns.count,
              zip(previous.turns[start...], turns).allSatisfy({ !$0.id.isEmpty && $0.id == $1.id })
        else { return false }
        turns.insert(contentsOf: previous.turns[..<start], at: 0)
        self.finishedTurnCount = nil
        return true
    }
}

@MainActor
@Observable
final class AppStore {
    let peerConnections = PeerConnections()
    struct PeerDraft: Codable, Equatable {
        let machine: String
        let device: String
        var project = ""
        var cwd = ""
        var sourceSession: String?
        var mode: PermissionMode = .inherit
    }
    private static let destinationsKey = "shiori.draftDestinations.v1"
    var destinations: [String: PeerDraft] = [:] {
        didSet { defaults.set(try? JSONEncoder().encode(destinations), forKey: Self.destinationsKey) }
    }
    var remoteDraft: PeerDraft? {
        guard let thread = selectedThread, thread.canChooseDraftMachine else { return nil }
        return destinations[thread.id]
    }
    var peerCheck: PeerCheck?
    var peerCheckError: String?
    var remoteConfirmation: PeerConfirmation?
    var remoteReceipt = TargetSelection()

    func target(for draft: PeerDraft) -> PeerTarget? {
        sessionDestinations(for: nil).first { $0.machineId == draft.machine && $0.deviceId == draft.device }
    }

    func checkDestination(_ target: PeerTarget, threadID: String) async {
        peerCheck = nil
        peerCheckError = nil
        do {
            let result = try await withPeerClient(timeout: .seconds(130)) { try await $0.checkTarget(target) }
            guard !Task.isCancelled, selectedThreadId == threadID, result.machineId == target.machineId else { return }
            peerCheck = result
            guard var draft = remoteDraft, draft.device == target.deviceId else { return }
            let cwd = result.sessions.first { $0.id == draft.sourceSession }?.cwd ?? draft.cwd
            let project = result.projects.first { $0.id == draft.project }
                ?? result.projects.first { $0.cwd == cwd }
                ?? (result.projects.count == 1 && draft.project.isEmpty ? result.projects.first : nil)
            draft.project = project?.id ?? ""
            draft.cwd = project?.cwd ?? cwd
            draft.sourceSession = nil
            destinations[threadID] = draft
        } catch {
            if !Task.isCancelled, selectedThreadId == threadID { peerCheckError = error.localizedDescription }
        }
    }

    var canSendToDestination: Bool {
        guard let draft = remoteDraft else { return true }
        guard target(for: draft) != nil, let peerCheck, peerCheck.machineId == draft.machine,
              peerCheck.scope.canRun else { return false }
        return peerCheck.projects.contains { $0.id == draft.project }
    }

    struct HandoffSheetTarget: Identifiable {
        let id = UUID()
        let parent: ThreadItem
        let preferredMode: HandoffMode?
        let chooseDestination: Bool
        var destination: PeerTarget?
    }
    var handoffSheet: HandoffSheetTarget?
    var canStartSession: Bool {
        !isCreatingDraft && remoteConfirmation == nil && handoffSheet == nil && !isHandoffRunning && !peerConnections.operations.awaitingReceipt
    }

    func sessionDestinations(for source: ThreadItem?) -> [PeerTarget] {
        daemonConnected ? peerConnections.destinations(for: source) : []
    }

    func presentHandoff(_ thread: ThreadItem, preferredMode: HandoffMode?, destination: PeerTarget? = nil) {
        guard canStartSession else { return }
        handoffSheet = HandoffSheetTarget(parent: thread, preferredMode: preferredMode,
                                          chooseDestination: !sessionDestinations(for: thread).isEmpty, destination: destination)
    }

    func refreshPeerTargets() async {
        guard let client = liveClient else { return }
        let revision = peerConnections.targetRevision
        guard let targets = try? await client.listTargets(), !Task.isCancelled,
              liveClient === client, revision == peerConnections.targetRevision else { return }
        peerConnections.targets = targets
        if let status = try? await client.deviceSharing(), !status.machineName.isEmpty, liveClient === client {
            peerConnections.localName = status.machineName
        }
    }

    var threads: [ThreadItem] = []
    var selectedThreadId: String?
    @ObservationIgnored private var detailRevision = 0
    var selectedThread: ThreadItem? {
        didSet {
            detailRevision += 1
            if oldValue?.id == selectedThread?.id, oldValue?.status.isActive == true {
                saveActiveDraftIfReady()
            }
        }
    }
    private(set) var isSelectingThread = false
    private static let recentTurnLimit = 6
    private var expandedHistory: Set<String> = []
    private(set) var loadingHistory = false
    private(set) var selectionGeneration = 0 {
        didSet {
            // A replacement load can take over the same ID before the old one finishes.
            for waiters in detailLoadWaiters.values {
                for waiter in waiters { waiter.resume() }
            }
            detailLoadWaiters.removeAll()
        }
    }
    private var selectionSave: Task<Bool, Never>?
    private var sessionVisits = SessionVisitHistory()
    var searchQuery: String = ""
    var searchFocusTrigger: Int = 0
    var renameThreadTrigger: Int = 0

    // Editor state, preserved across socket updates from the core.
    var draftPrompt: String = ""
    var draftAttachments: [PromptAttachment] = []
    var draftProvider: ProviderKind = .codex
    var draftModel: String = ""
    var draftEffort: EffortLevel?
    var draftFast: Bool = false
    var draftCwd: String = ""
    enum SaveState {
        case saved, unsaved
        case checkSaved(String)
    }
    private(set) var saveState: SaveState = .saved
    var saveStateText: String {
        let language = UILanguage.stored()
        return switch saveState {
        case .saved: UIString.saved.text(language)
        case .unsaved: UIString.storeUnsaved.text(language)
        case .checkSaved(let error): String(format: UIString.storeCheckDraftSaved.text(language), error)
        }
    }
    private(set) var outgoingDraft: (id: String, draft: DraftPayload)?
    var isSending: Bool = false {
        didSet {
            if !isSending { saveActiveDraftIfReady() }
        }
    }
    var isSyncingEditor: Bool = false
    var focusPromptTrigger: Int = 0
    var canFocusMessages: Bool {
        selectedThreadId != nil && selectedThread?.id == selectedThreadId && !isSelectingThread && detailError == nil
    }
    func sessionStatus(_ thread: ThreadItem) -> SessionStatus? {
        guard let control = liveControl(for: thread) else { return thread.desktopStatus }
        return control.session?.online == true ? thread.displayStatus : nil
    }

    var selectedLiveControl: LiveControl? {
        guard let thread = selectedThread, canFocusMessages else { return nil }
        return liveControl(for: thread)
    }

    var canStopSelection: Bool {
        guard canFocusMessages, let thread = selectedThread else { return false }
        if thread.readOnly {
            guard let control = selectedLiveControl, !control.locked, let live = control.session else { return false }
            return LiveOperation(live, action: .stop) != nil
        }
        return thread.status.isActive && thread.canStop != false
    }

    func performLive(_ operation: LiveOperation, control: LiveControl, approval: PeerApproval? = nil) {
        guard let api = liveClient else { return }
        Task {
            guard liveClient === api, selectedLiveControl === control else { return }
            if let approval, control.session?.approvals?.contains(approval) != true { return }
            await control.perform(operation, via: api)
        }
    }

    func canRewindSelection(_ thread: ThreadItem) -> Bool {
        guard thread.readOnly else { return thread.canRewind }
        guard let control = liveControl(for: thread), !control.locked, let live = control.session else { return false }
        return live.online == true && live.scope == "full" && live.canRewind == true
    }

    var canTypePrompt: Bool {
        if let control = selectedLiveControl {
            guard !control.locked, let live = control.session, live.online == true, live.registration != nil else { return false }
            return live.promptAction != nil
        }
        guard canFocusMessages, let thread = selectedThread, !thread.readOnly, !thread.isArchived else { return false }
        return !isSending || outgoingDraft?.id == thread.id
    }

    var hasDraftContent: Bool {
        !draftPrompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || !draftAttachments.isEmpty
    }

    // App-wide state.
    var suggestionSettingsRevision = 0
    var isBooting: Bool = true
    var fatalError: String?
    var showsSettings = false
    private enum DetailFailure {
        case unresolvedHandoff
        case message(String)
    }
    private var detailFailure: DetailFailure?
    var detailError: String? {
        switch detailFailure {
        case .unresolvedHandoff: UIString.unresolvedHandoff.text(UILanguage.stored())
        case .message(let text): text
        case nil: nil
        }
    }
    var alertMessage: String?
    var pendingConfirmation: PendingConfirmation?
    var answeringRequestIds: Set<String> = []
    var renameBlocked: Bool { !answeringRequestIds.isEmpty || alertMessage != nil }
    var steeringMessageIds: Set<String> = []
    var projects: [ProjectItem] = []
    var sidebarPinning: SidebarProjectPinning = SidebarProjectPinning()
    private(set) var pinnedThreadIds: [String] = []
    private var threadPinsURL: URL?
    var sidebarExpansion = SidebarProjectExpansion()
    var expandedSubagentParentIds: Set<String> = []
    var modelCatalog: ModelCatalog = .empty
    var isLoadingModels: Bool = false
    var modelsError: String?
    var availableSkills: [SkillOption] = []
    private(set) var sentModels: [LastModelSettings] = []
    private static let sentModelsKey = "shiori.sentModels.v1"

    func recordSentModel(_ choice: LastModelSettings) {
        guard let model = choice.model, !model.isEmpty else { return }
        sentModels.removeAll { $0.provider == choice.provider && $0.model == model }
        sentModels.insert(choice, at: 0)
        sentModels = Array(sentModels.prefix(10))
        defaults.set(try? JSONEncoder().encode(sentModels), forKey: Self.sentModelsKey)
    }

    func modelChoice(_ provider: ProviderKind, _ model: String) -> LastModelSettings {
        let caps = providerUICapabilities(for: provider, selectedModelOrBase: model, catalog: modelCatalog)
        let saved = sentModels.first { $0.provider == provider && $0.model == model }
        let current = draftProvider == provider && draftModel == model
        let effort = current ? draftEffort : saved?.effort
        let valid = effort.map { !caps.hasEffortMetadata || caps.availableEfforts.contains($0) } ?? (caps.allowsUnspecifiedEffort && (current || saved != nil))
        return LastModelSettings(provider: provider, model: model, effort: valid ? effort : caps.defaultEffort,
                                 fast: caps.supportsFast && (current ? draftFast : saved?.fast ?? false))
    }

    var recentModelsByProvider: [ProviderKind: [String]] = [:]
    var lastModelSettings: LastModelSettings? = nil
    var pendingPermissionPopups: [PendingPermissionRequest] = []
    var dismissedPermissionPopupIds: Set<String> = []
    private(set) var quotaSnapshots: [String: QuotaSnapshot] = [:]
    private(set) var quotaProviderErrors: [String: String] = [:]
    private(set) var quotaError: String?
    /// Whether local/config.json contains an API key for checking OpenCodeGo quota.
    private(set) var opencodeGoKeyConfigured = false
    /// Default permission modes by provider, stored as defaultPermissionModes in local/config.json.
    private(set) var defaultPermissionModes: [ProviderKind: PermissionMode] = [:]
    var incomingDraftBanner: ThreadItem?
    var handoffNotice: String?
    var isHandoffRunning: Bool = false
    var coreStatus: CoreStatus?
    var daemonConnected = false
    var coreNotice: String?
    var recentCoreWarnings: [String] = []
    var connectionNotice: String?
    private var pollFailures = PollFailureMonitor()
    private var completionTracker = ThreadCompletionTracker()
    private var readTurnCounts: [String: Int]?
    private var cachedPermissionRequestsByThreadId: [String: (updatedAt: String, requests: [PendingPermissionRequest])] = [:]
    private(set) var permissionFetches: [String: Task<Void, Never>] = [:]
    private let defaults: UserDefaults

    private let serverProcess = ServerProcess()
    private var api: APIClient?

    var liveClient: APIClient? { daemonConnected ? api : nil }

    func liveControl(for thread: ThreadItem) -> LiveControl? {
        guard thread.readOnly, thread.id == selectedThreadId,
              let owner = thread.ownerMachineId ?? thread.ref?.machineId,
              !owner.isEmpty, let local = coreStatus?.machineId, !local.isEmpty, owner != local else { return nil }
        let ref = ThreadRef(machineId: owner, threadId: thread.id)
        guard thread.ref == nil || thread.ref == ref else { return nil }
        return peerConnections.control(for: ref)
    }
    private var hasStartedBoot = false
    private var hasCompletedInitialRefresh = false
    private var isRefreshingList = false
    private(set) var listRefreshPending = false
    private var listRefreshWaiters: [CheckedContinuation<Void, Never>] = []
    private var changeTask: Task<Void, Never>?
    private var quotaLoadTasks: [String?: Task<Void, Never>] = [:]
    private var didLoadQuota = false
    private var detailLoads: [String: Int] = [:]
    private var detailLoadWaiters: [String: [CheckedContinuation<Void, Never>]] = [:]
    private var pendingOpenThreadId: String?
    private var knownDraftUpdatedAt: [String: String] = [:]
    private var knownDraftGenerations: [String: UInt64] = [:]
    private var locallySavedGenerations: [String: UInt64] = [:]
    private var loadedEditorDraftGeneration: UInt64?
    private var locallyCreatedThreadIds: Set<String> = []
    private var locallySavedUpdatedAt: [String: String] = [:]
    private var listPollingTask: Task<Void, Never>?
    private var detailPollingTask: Task<Void, Never>?
    private var saveTask: Task<Void, Never>?
    private var inFlightSave: (request: Task<ThreadItem, Error>, completion: Task<(thread: ThreadItem, revision: Int), Error>)?
    private var explicitDraftSave: Task<Bool, Never>?
    private var savedDraftIDs: Set<String>
    private var isCreatingDraft = false
    private var sendingTask: Task<Void, Never>?
    private var saveGeneration: Int = 0
    private var pendingSave: (id: String, draft: DraftPayload, cwd: String?, generation: UInt64, thread: ThreadItem)?
    private var activeDraftEdits: [String: (draft: DraftPayload, generation: UInt64)] = [:]
    private var conflictedDraftEdits: [String: (prompt: String, attachments: [PromptAttachment], generation: UInt64)] = [:]
    private var loadedEditorThreadId: String?
    private var loadedEditorTurnCount: Int = -1
    private var loadedSkillsKey: String?
    private var skillsLoadTask: Task<Void, Never>?

    private static let recentModelsDefaultsKey = "agentDesk.recentModels.v1"
    private static let lastModelSettingsDefaultsKey = "shiori.lastModelSettings.v1"
    private static let quotaSnapshotsDefaultsKey = "shiori.quotaSnapshots.v1"
    private static let savedDraftIDsDefaultsKey = "shiori.savedDraftIDs.v1"
    private static let pinnedThreadIdsDefaultsKey = "shiori.pinnedThreadIds.v1"
    private static let readTurnCountsDefaultsKey = "shiori.readTurnCounts.v1"

    var inlinePermissionRequests: [PendingPermissionRequest] {
        guard let current = selectedThread, current.id == selectedThreadId, detailError == nil,
              let listed = threads.first(where: { $0.id == current.id }),
              listed.status == .waitingPermission, !listed.readOnly, !listed.isArchived,
              listed.updatedAt == current.updatedAt,
              listed.currentTurnId == nil || listed.currentTurnId == current.turns.last?.id else { return [] }
        return extractPendingPermissionRequests(from: current)
    }

    var visiblePermissionPopups: [PendingPermissionRequest] {
        let displayed = inlinePermissionRequests.map(\.id)
        return ShioriCore.visiblePermissionPopups(
            from: pendingPermissionPopups,
            dismissedKeys: dismissedPermissionPopupIds.union(displayed)
        )
    }

    init(defaults: UserDefaults = .standard, api: APIClient? = nil) {
        self.defaults = defaults
        hiddenQuotaTools = Set(defaults.stringArray(forKey: "shiori.hiddenQuotaTools") ?? [])
        hiddenProviders = Set(defaults.stringArray(forKey: "shiori.hiddenProviders") ?? [])
        self.api = api
        if let data = defaults.data(forKey: Self.destinationsKey),
           let saved = try? JSONDecoder().decode([String: PeerDraft].self, from: data) {
            destinations = saved
        }
        self.savedDraftIDs = Set(defaults.stringArray(forKey: Self.savedDraftIDsDefaultsKey) ?? [])
        self.readTurnCounts = defaults.dictionary(forKey: Self.readTurnCountsDefaultsKey) as? [String: Int]
        self.recentModelsByProvider = Self.loadRecentModelsFromDefaults(defaults)
        if let data = defaults.data(forKey: Self.sentModelsKey),
           let choices = try? JSONDecoder().decode([LastModelSettings].self, from: data) {
            self.sentModels = choices
        }
        self.lastModelSettings = Self.loadLastModelSettingsFromDefaults(defaults)
        self.sidebarPinning = SidebarProjectPinning.load(from: defaults)
        if let data = defaults.data(forKey: Self.quotaSnapshotsDefaultsKey),
           let snapshots = try? JSONDecoder().decode([String: QuotaSnapshot].self, from: data) {
            self.quotaSnapshots = Dictionary(uniqueKeysWithValues: snapshots.map { tool, snapshot in
                (tool, QuotaSnapshot(rows: Self.orderedQuotaRows(tool: tool, rows: snapshot.rows), fetchedAt: snapshot.fetchedAt))
            })
        }
    }

    func isThreadUnread(_ thread: ThreadItem) -> Bool {
        guard let readTurnCounts else { return false }
        return ThreadReadPosition(thread).turnCount > (readTurnCounts[thread.id] ?? 0)
    }

    var nextUnreadId: String? {
        let ordered = groupedThreads.flatMap(\.threads)
        let start = ordered.firstIndex { $0.id == selectedThreadId }.map { $0 + 1 } ?? 0
        for offset in ordered.indices {
            let thread = ordered[(start + offset) % ordered.count]
            if thread.id != selectedThreadId && isThreadUnread(thread) { return thread.id }
        }
        return nil
    }

    func markThreadRead(_ position: ThreadReadPosition) {
        guard let readTurnCounts, position.turnCount > (readTurnCounts[position.id] ?? 0) else { return }
        self.readTurnCounts?[position.id] = position.turnCount
        defaults.set(self.readTurnCounts, forKey: Self.readTurnCountsDefaultsKey)
    }

    func isProjectPinned(_ groupId: String) -> Bool {
        sidebarPinning.isPinned(groupId: groupId)
    }

    func toggleProjectPin(groupId: String) {
        sidebarPinning.toggle(groupId: groupId)
        sidebarPinning.save(to: defaults)
    }

    func movePinnedProject(_ groupId: String, onto targetId: String) {
        guard sidebarPinning.move(groupId, onto: targetId) else { return }
        sidebarPinning.save(to: defaults)
    }

    // Import existing pins before the core runs its startup archive pass.
    func loadThreadPins(root: URL) throws {
        let local = root.appendingPathComponent("local")
        let file = local.appendingPathComponent("pinned-threads.json")
        threadPinsURL = file
        if FileManager.default.fileExists(atPath: file.path) {
            pinnedThreadIds = try JSONDecoder().decode([String].self, from: Data(contentsOf: file))
        } else if FileManager.default.fileExists(atPath: local.appendingPathComponent("machine.json").path),
                  let ids = defaults.stringArray(forKey: Self.pinnedThreadIdsDefaultsKey) {
            try JSONEncoder().encode(ids).write(to: file, options: .atomic)
            pinnedThreadIds = ids
            defaults.removeObject(forKey: Self.pinnedThreadIdsDefaultsKey)
        }
    }

    @discardableResult
    private func saveThreadPins(_ ids: [String]) -> Bool {
        guard let threadPinsURL else { return false }
        do {
            try JSONEncoder().encode(ids).write(to: threadPinsURL, options: .atomic)
            pinnedThreadIds = ids
            return true
        } catch {
            alertMessage = error.localizedDescription
            return false
        }
    }

    func toggleThreadPin(_ threadId: String) {
        if pinnedThreadIds.contains(threadId) {
            saveThreadPins(pinnedThreadIds.filter { $0 != threadId })
        } else if groupedThreads.contains(where: { $0.families.contains { $0.id == threadId } }) {
            saveThreadPins(pinnedThreadIds + [threadId])
        }
    }

    func movePinnedThread(_ threadId: String, onto targetId: String, in groupId: String) -> Bool {
        guard threadId != targetId,
              let source = pinnedThreadIds.firstIndex(of: threadId),
              let target = pinnedThreadIds.firstIndex(of: targetId),
              let group = groupedThreads.first(where: { $0.id == groupId }),
              group.families.contains(where: { $0.id == threadId }),
              group.families.contains(where: { $0.id == targetId }) else { return false }
        var ids = pinnedThreadIds
        ids.remove(at: source)
        ids.insert(threadId, at: target)
        return saveThreadPins(ids)
    }

    func recentModels(for provider: ProviderKind) -> [String] {
        recentModelsByProvider[provider] ?? []
    }

    func preferredModelId(for provider: ProviderKind) -> String {
        defaultModelId(for: provider, catalog: modelCatalog, recentIds: recentModels(for: provider))
    }

    func recordRecentModel(provider: ProviderKind, modelId: String) {
        let trimmed = modelId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        let normalized: String
        if provider.embedsEffortInModel {
            normalized = decomposeModelVariant(modelId: trimmed, options: modelCatalog.options(for: provider)).baseId
        } else {
            normalized = trimmed
        }
        guard !normalized.isEmpty else { return }
        var list = recentModelsByProvider[provider] ?? []
        list.removeAll { $0 == normalized }
        list.insert(normalized, at: 0)
        if list.count > 8 {
            list = Array(list.prefix(8))
        }
        recentModelsByProvider[provider] = list
        saveRecentModelsToDefaults()
    }

    func recordLastModelSettings(
        provider: ProviderKind,
        model: String?,
        effort: EffortLevel?,
        fast: Bool,
        permissionMode: PermissionMode? = nil
    ) {
        guard !provider.isDisabled else { return }
        let trimmed = model?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let normalizedModel: String?
        var normalizedEffort = effort
        if trimmed.isEmpty {
            normalizedModel = nil
        } else if provider.embedsEffortInModel {
            let parts = decomposeModelVariant(modelId: trimmed, options: modelCatalog.options(for: provider))
            normalizedModel = parts.baseId.isEmpty ? trimmed : parts.baseId
            normalizedEffort = effort ?? parts.effort
        } else {
            normalizedModel = trimmed
        }
        if let normalizedModel {
            recordRecentModel(provider: provider, modelId: normalizedModel)
        }
        let normalizedPermissionMode = permissionMode.map {
            PermissionMode.displayed(stored: $0, provider: provider)
        }
        let settings = LastModelSettings(
            provider: provider,
            model: normalizedModel,
            effort: normalizedEffort,
            hasExplicitEffort: true,
            fast: provider == .codex ? fast : false,
            permissionMode: normalizedPermissionMode
        )
        lastModelSettings = settings
        saveLastModelSettingsToDefaults()
    }

    func recordCurrentEditorModelSettings(permissionMode: PermissionMode? = nil) {
        guard !isSyncingEditor else { return }
        let effectivePermissionMode: PermissionMode?
        if let permissionMode {
            effectivePermissionMode = permissionMode
        } else if let thread = selectedThread {
            effectivePermissionMode = PermissionMode.translatedForProviderSwitch(
                stored: thread.permissionMode,
                from: thread.provider,
                to: draftProvider,
                defaults: defaultPermissionModes
            )
        } else if lastModelSettings?.provider == draftProvider {
            effectivePermissionMode = lastModelSettings?.permissionMode
        } else {
            effectivePermissionMode = nil
        }
        recordLastModelSettings(
            provider: draftProvider,
            model: draftModel,
            effort: draftEffort,
            fast: draftFast,
            permissionMode: effectivePermissionMode
        )
    }

    private static func loadRecentModelsFromDefaults(_ defaults: UserDefaults) -> [ProviderKind: [String]] {
        guard let data = defaults.data(forKey: recentModelsDefaultsKey),
              let raw = try? JSONDecoder().decode([String: [String]].self, from: data) else {
            return [:]
        }
        var result: [ProviderKind: [String]] = [:]
        for (key, value) in raw {
            if let provider = ProviderKind(rawValue: key) {
                result[provider] = value
            }
        }
        return result
    }

    private func saveRecentModelsToDefaults() {
        var raw: [String: [String]] = [:]
        for (provider, ids) in recentModelsByProvider {
            raw[provider.rawValue] = ids
        }
        if let data = try? JSONEncoder().encode(raw) {
            defaults.set(data, forKey: Self.recentModelsDefaultsKey)
        }
    }

    private static func loadLastModelSettingsFromDefaults(_ defaults: UserDefaults) -> LastModelSettings? {
        guard let data = defaults.data(forKey: lastModelSettingsDefaultsKey) else {
            return nil
        }
        return try? JSONDecoder().decode(LastModelSettings.self, from: data)
    }

    private func saveLastModelSettingsToDefaults() {
        guard let lastModelSettings, let data = try? JSONEncoder().encode(lastModelSettings) else {
            return
        }
        defaults.set(data, forKey: Self.lastModelSettingsDefaultsKey)
    }

    var activeEditorProvider: ProviderKind {
        guard let thread = selectedThread else { return draftProvider }
        return (thread.readOnly || thread.isArchived || thread.status.isActive) ? thread.provider : draftProvider
    }

    struct ProjectGroup: Identifiable {
        let project: ProjectItem?
        let title: String
        let cwd: String
        let normalizedCwd: String
        let families: [SidebarThreadFamily]
        var threads: [ThreadItem] { families.flatMap(\.allThreads) }
        let isPinned: Bool
        var id: String { normalizedCwd }
    }

    var groupedThreads: [ProjectGroup] {
        groupedThreads(query: searchQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased())
    }

    private func groupedThreads(query: String) -> [ProjectGroup] {
        let activeThreads = threads.filter { !$0.isArchived }
        let families = sidebarThreadFamilies(activeThreads, query: query, projects: projects)

        var map: [String: [SidebarThreadFamily]] = [:]
        var rawCwdByNorm: [String: String] = [:]
        var ungroupedOrder: [String] = []
        let projectPaths = projects.map { normalizeDirectoryPath($0.cwd) }
        let pathByID = Dictionary(zip(projects.map(\.id), projectPaths), uniquingKeysWith: { first, _ in first })
        let projectNormCwds = Set(projectPaths)

        for family in families {
            let thread = family.thread
            let norm = thread.project.flatMap { pathByID[$0.id] } ?? thread.normalizedCwd
            if map[norm] == nil {
                map[norm] = []
                rawCwdByNorm[norm] = thread.cwd
                if !projectNormCwds.contains(norm) {
                    ungroupedOrder.append(norm)
                }
            }
            map[norm]?.append(family)
        }

        let pinOrder = Dictionary(pinnedThreadIds.enumerated().map { ($0.element, $0.offset) }, uniquingKeysWith: min)
        func orderedFamilies(in groupId: String) -> [SidebarThreadFamily] {
            (map[groupId] ?? []).sorted { (pinOrder[$0.id] ?? Int.max) < (pinOrder[$1.id] ?? Int.max) }
        }

        var result: [ProjectGroup] = []
        for (project, norm) in zip(projects, projectPaths) {
            let items = orderedFamilies(in: norm)
            if !query.isEmpty && items.isEmpty && !project.name.lowercased().contains(query) && !project.cwd.lowercased().contains(query) {
                continue
            }
            result.append(
                ProjectGroup(
                    project: project,
                    title: project.name,
                    cwd: project.cwd,
                    normalizedCwd: norm,
                    families: items,
                    isPinned: sidebarPinning.isPinned(groupId: norm)
                )
            )
        }
        for norm in ungroupedOrder {
            let cwd = rawCwdByNorm[norm] ?? norm
            let last = URL(fileURLWithPath: cwd).lastPathComponent
            result.append(
                ProjectGroup(
                    project: nil,
                    title: last.isEmpty ? cwd : last,
                    cwd: cwd,
                    normalizedCwd: norm,
                    families: orderedFamilies(in: norm),
                    isPinned: sidebarPinning.isPinned(groupId: norm)
                )
            )
        }
        return sidebarPinning.ordered(result, id: \.normalizedCwd)
    }

    var archivedThreads: [ThreadItem] {
        let query = searchQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let archived = threads.filter(\.isArchived)
        return sidebarThreadFamilies(archived, query: query, projects: projects).flatMap(\.allThreads)
    }

    func handleOpenURL(_ url: URL) {
        guard let threadId = parseShioriThreadURL(url) else { return }
        NSApp.activate(ignoringOtherApps: true)
        if api != nil {
            openLinkedThread(threadId)
        } else {
            pendingOpenThreadId = threadId
        }
    }

    private func openLinkedThread(_ id: String) {
        switch resolveSessionLink(id, threads: threads) {
        case .found(let resolved): selectThread(resolved, focusPrompt: false)
        case .missing:
            alertMessage = UILanguage.stored().resolved() == .japanese ? "セッションが見つかりません: \(id)" : "Session not found: \(id)"
        case .ambiguous:
            alertMessage = UILanguage.stored().resolved() == .japanese ? "複数のセッションが一致します: \(id)" : "Multiple sessions match: \(id)"
        }
    }

    func syncApprovalLanguage(_ language: UILanguage) throws {
        guard api != nil else { return }
        try language.writeApprovalLanguage(root: URL(fileURLWithPath: ServerProcess.stateRoot()))
    }

    func boot() {
        guard !hasStartedBoot else { return }
        hasStartedBoot = true
        isBooting = true
        fatalError = nil
        serverProcess.onUnexpectedExit = { [weak self] message in
            Task { @MainActor in
                self?.fatalError = message
            }
        }
        serverProcess.onStderrLine = { [weak self] line in
            Task { @MainActor in
                self?.handleCoreWarning(line)
            }
        }
        Task {
            do {
                try loadThreadPins(root: URL(fileURLWithPath: ServerProcess.stateRoot()))
                let info = try await Task.detached(priority: .userInitiated) { [serverProcess] in
                    try serverProcess.start()
                }.value
                let client = APIClient(socketFD: info.socketFD)
                if let root = info.daemonStateRoot {
                    let status = try await client.fetchStatus()
                    guard status.stateRoot == root, status.daemonInstanceId != nil,
                          status.capabilities?.contains("daemon") == true,
                          status.capabilities?.contains("draft-generation") == true,
                          status.capabilities?.contains("stop-turn") == true else {
                        await client.close()
                        throw APIError.invalidResponse(UIString.storeDaemonMismatch.text(UILanguage.stored()))
                    }
                    self.coreStatus = status
                    if let local = info.localVersion, local != status.version {
                        self.coreNotice = String(format: UIString.storeDaemonVersionMismatch.text(UILanguage.stored()), status.version, local)
                    }
                }
                let initialThreads = try await client.listThreads()
                self.daemonConnected = info.daemonStateRoot != nil
                self.api = client
                await self.refreshPeerTargets()
                do {
                    try self.syncApprovalLanguage(.stored(in: self.defaults))
                } catch {
                    self.alertMessage = error.localizedDescription
                }
                self.isBooting = false
                await self.refreshList(preloaded: initialThreads)
                await self.loadProjects()
                await self.loadDefaultPermissionModes()
                Task { await self.loadCoreStatus() }
                Task { await self.loadModels(refresh: false) }
                if let pendingId = self.pendingOpenThreadId {
                    self.pendingOpenThreadId = nil
                    self.openLinkedThread(pendingId)
                } else if self.selectedThreadId == nil, let first = self.threads.first(where: { !$0.isArchived }) {
                    self.selectThread(first.id, focusPrompt: false)
                }
                self.startListPolling()
                self.startChangeListener(client)
            } catch {
                let stderr = serverProcess.latestStderr()
                serverProcess.stop()
                self.isBooting = false
                self.fatalError = stderr.isEmpty ? error.localizedDescription : "\(error.localizedDescription)\n\(stderr)"
            }
        }
    }

    func retryBoot() {
        shutdown()
        hasStartedBoot = false
        boot()
    }

    var canQuitForUpdate: Bool { pendingSave == nil && inFlightSave == nil && explicitDraftSave == nil }

    func shutdown() {
        listPollingTask?.cancel()
        changeTask?.cancel()
        detailPollingTask?.cancel()
        saveTask?.cancel()
        let currentAPI = api
        let wasDaemon = daemonConnected
        api = nil
        daemonConnected = false
        peerConnections.targets = []
        coreStatus = nil
        guard let currentAPI else {
            serverProcess.stop()
            return
        }
        let pending = pendingSave
        pendingSave = nil
        let request = inFlightSave?.request
        if pending != nil || request != nil {
            // Allow a single one-second synchronous wait to save the unsent draft and close the connection.
            let sema = DispatchSemaphore(value: 0)
            Task.detached {
                let saved = try? await request?.value
                if let pending {
                    let generation = saved?.id == pending.id ? saved?.draftGeneration ?? pending.generation : pending.generation
                    _ = try? await currentAPI.saveDraft(id: pending.id, draft: pending.draft, cwd: pending.cwd, expectedDraftGeneration: wasDaemon ? generation : nil, fallback: pending.thread, refresh: false)
                }
                await currentAPI.close()
                sema.signal()
            }
            _ = sema.wait(timeout: .now() + .seconds(1))
        } else {
            // With nothing to save, skip waiting for close and let stop() shut down the core via EOF.
            Task.detached {
                await currentAPI.close()
            }
        }
        serverProcess.stop()
    }

    func refreshList(preloaded: [ThreadItem]? = nil, waitForFollowUp: Bool = false) async {
        if isRefreshingList {
            listRefreshPending = true
            if waitForFollowUp {
                await withCheckedContinuation { listRefreshWaiters.append($0) }
            }
            return
        }
        isRefreshingList = true
        // Only release callers queued before this refresh began.
        let waiters = listRefreshWaiters
        listRefreshWaiters.removeAll()
        defer {
            for waiter in waiters { waiter.resume() }
            isRefreshingList = false
            if listRefreshPending {
                listRefreshPending = false
                Task { await refreshList() }
            }
        }
        guard let api else { return }
        do {
            let latest: [ThreadItem]
            if let preloaded { latest = preloaded }
            else { latest = try await api.listThreads() }
            if readTurnCounts == nil, latest.isEmpty || latest.contains(where: { $0.finishedTurnCount != nil }) {
                // The first list is the baseline, so existing conversations start read.
                readTurnCounts = latest.reduce(into: [:]) { counts, item in
                    if let count = item.finishedTurnCount, count > 0 { counts[item.id] = count }
                }
                defaults.set(readTurnCounts, forKey: Self.readTurnCountsDefaultsKey)
            }
            let previousKnown = knownDraftUpdatedAt
            let wasInitialized = hasCompletedInitialRefresh

            var nextKnown: [String: String] = [:]
            var nextGenerations: [String: UInt64] = [:]
            var incomingDrafts: [ThreadItem] = []
            var selectedDraftChanged = false
            for item in latest where !item.isArchived && !item.readOnly {
                if daemonConnected, let generation = item.draftGeneration, let hasDraft = item.hasDraft {
                    nextGenerations[item.id] = generation
                    if wasInitialized, generation != knownDraftGenerations[item.id],
                       generation != locallySavedGenerations[item.id] {
                        if knownDraftGenerations[item.id] != nil {
                            if selectedThreadId == item.id { selectedDraftChanged = true }
                        } else if hasDraft && !locallyCreatedThreadIds.contains(item.id) {
                            incomingDrafts.append(item)
                        }
                    }
                } else if let draft = item.draft, !draft.prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || draft.attachments?.isEmpty == false {
                    nextKnown[item.id] = item.updatedAt
                    if wasInitialized {
                        let prevUpdated = previousKnown[item.id]
                        let isNewExternal = (prevUpdated == nil && !locallyCreatedThreadIds.contains(item.id))
                        let isUpdatedExternal = (prevUpdated != nil && prevUpdated != item.updatedAt && locallySavedUpdatedAt[item.id] != item.updatedAt)
                        if isNewExternal || isUpdatedExternal { incomingDrafts.append(item) }
                    }
                }
            }
            knownDraftUpdatedAt = nextKnown
            knownDraftGenerations = nextGenerations
            hasCompletedInitialRefresh = true
            if daemonConnected, wasInitialized,
               !latest.lazy.filter(\.readOnly).elementsEqual(threads.lazy.filter(\.readOnly), by: {
                   $0.ref == $1.ref && $0.updatedAt == $1.updatedAt
                       && $0.ownerDisplayName == $1.ownerDisplayName && $0.ownerPrefix == $1.ownerPrefix
               }) {
                Task { await refreshPeerTargets() }
            }
            self.threads = latest
            let selectedDetailChanged: Bool = {
                guard let current = selectedThread, current.id == selectedThreadId,
                      sharedSelectionMatches(current.id),
                      let listed = latest.first(where: { $0.id == current.id }) else { return false }
                if case .unresolvedHandoff = detailFailure { return true }
                return listed.ref != current.ref || listed.parentHandoff != current.parentHandoff
                    || (listed.childHandoffs ?? []) != (current.childHandoffs ?? [])
                    || listed.status != current.status || listed.updatedAt != current.updatedAt
                    || listed.effectiveQueuedCount != current.effectiveQueuedCount
                    || listed.archivedAt != current.archivedAt || listed.title != current.title
                    || listed.handoffTo != current.handoffTo || listed.subagentTo != current.subagentTo
                    || (listed.finishedTurnCount != nil && ThreadReadPosition(listed) != ThreadReadPosition(current))
            }()
            // The core also removes pins when another client archives a session.
            if !pinnedThreadIds.isEmpty {
                let archived = Set(latest.lazy.filter(\.isArchived).map(\.id))
                pinnedThreadIds.removeAll { archived.contains($0) }
            }
            // The selected detail will present manual requests inline. A second read
            // can finish first and briefly show the same request in the overlay.
            syncPendingPermissionPopups(from: latest, deferring: selectedDetailChanged ? selectedThreadId : nil)

            if selectedDetailChanged || selectedDraftChanged, let id = selectedThreadId {
                await refreshSelectedDetail(id: id)
            }

            // A run can finish while its editor is no longer selected.
            if !activeDraftEdits.isEmpty {
                for item in latest where item.id != selectedThreadId && !item.status.isActive && !item.readOnly && !item.isArchived {
                    guard !isSelectingThread, !isSending, pendingSave == nil, inFlightSave == nil else { break }
                    guard let edit = activeDraftEdits[item.id], conflictedDraftEdits[item.id] == nil else { continue }
                    pendingSave = (item.id, edit.draft, nil, edit.generation, item)
                    await flushPendingSave()
                }
            }

            let finishedThreads = completionTracker.ingestList(latest)
            for finished in finishedThreads {
                notifyThreadStatus(finished)
            }

            // A shared session can return after a later pull. Keep its owner and the last verified detail.
            if let currentId = selectedThreadId, sessionVisits.expectedRef(for: currentId) == nil,
               !threads.contains(where: { $0.id == currentId }) {
                selectedThreadId = nil
                selectedThread = nil
                detailFailure = nil
                loadedEditorThreadId = nil
                loadedEditorTurnCount = -1
                detailPollingTask?.cancel()
            }

            if let newest = incomingDrafts.first {
                handleIncomingExternalDraft(newest)
            }
            pollFailures.recordSuccess()
            connectionNotice = nil
        } catch {
            pollFailures.recordFailure()
            connectionNotice = pollFailures.noticeText
        }
    }

    func requestListRefresh() {
        Task { await refreshList() }
    }

    func openIncomingDraft(threadId: String) {
        if selectedThreadId == threadId {
            guard !isSending, inFlightSave == nil, sharedSelectionMatches(threadId) else { return }
            if let pending = pendingSave, pending.id == threadId {
                saveTask?.cancel()
                saveTask = nil
                pendingSave = nil
                conflictedDraftEdits[threadId] = (draftPrompt, draftAttachments, pending.generation)
            }
        }
        NSApp?.activate(ignoringOtherApps: true)
        if selectedThreadId == threadId {
            let revision = saveGeneration
            let selection = selectionGeneration
            Task {
                guard let api, self.selectionGeneration == selection, self.selectedThreadId == threadId,
                      self.sharedSelectionMatches(threadId) else { return }
                let recent = self.selectedThread?.hasEarlierTurns == true
                let latest: ThreadItem
                do {
                    latest = try await api.getThread(id: threadId, turnLimit: recent ? Self.recentTurnLimit : nil)
                } catch {
                    if self.selectionGeneration == selection, self.selectedThreadId == threadId,
                       self.sharedSelectionMatches(threadId) { self.alertMessage = error.localizedDescription }
                    return
                }
                guard self.selectionGeneration == selection, self.selectedThreadId == threadId, !self.isSelectingThread,
                      self.sharedSelectionMatches(threadId, detail: latest),
                      !recent || self.selectedThread?.hasEarlierTurns == true,
                      self.saveGeneration == revision, self.inFlightSave == nil, !self.isSending else { return }
                self.incomingDraftBanner = nil
                self.conflictedDraftEdits[threadId] = nil
                self.activeDraftEdits[threadId] = nil
                self.selectedThread = latest
                self.syncEditor(from: latest)
                self.focusPromptTrigger += 1
            }
        } else {
            selectThread(threadId, historyTarget: nil, adoptingIncomingDraft: true)
        }
    }

    func dismissIncomingDraftBanner() {
        incomingDraftBanner = nil
    }

    func dismissHandoffNotice() {
        handoffNotice = nil
    }

    func threadTitle(for id: String) -> String? {
        threads.first(where: { $0.id == id })?.title
    }

    /// Hand off an existing thread to a child thread with another provider, as requested from the sheet.
    /// Create the child as a draft, send it with threads.send, and select it.
    /// If sending fails, open the child as a draft so the user can retry.
    func performHandoff(
        parentID: String,
        provider: ProviderKind,
        model: String,
        effort: EffortLevel?,
        noMemo: Bool,
        turns: Int,
        newChild: Bool = false,
        prompt: String
    ) async -> String? {
        guard let api else { return UIString.storeNotConnected.text(UILanguage.stored()) }
        isHandoffRunning = true
        defer { isHandoffRunning = false }
        let (resolvedModel, resolvedEffort) = modelCatalog.wireSettings(for: provider, model: model, effort: effort)
        if !didLoadQuota { await loadQuota() }
        if lowQuota(for: provider, model: resolvedModel) == 0 {
            return UIString.storeHandoffDestinationQuota.text(UILanguage.stored())
        }
        if !noMemo, let parent = selectedThread, parent.id == parentID,
           lowQuota(for: parent.provider, model: parent.model) == 0 {
            return UIString.storeHandoffParentQuota.text(UILanguage.stored())
        }
        let result: HandoffMutation
        do {
            result = try await api.handoff(
                id: parentID,
                provider: provider,
                model: resolvedModel,
                effort: resolvedEffort,
                noMemo: noMemo,
                turns: turns,
                newChild: newChild,
                prompt: prompt
            )
        } catch {
            return error.localizedDescription
        }
        if result.memoFailed == true {
            handoffNotice = UIString.storeHandoffNoteFailed.text(UILanguage.stored())
        }
        await refreshList()
        guard let generation = result.draftGeneration, generation > 0 else {
            selectThread(result.id, focusPrompt: false)
            return nil
        }
        // Send the child automatically using the standard threads.send method.
        do {
            _ = try await api.sendThread(id: result.id, draftGeneration: generation)
            if let started = try? await api.getThread(id: result.id) {
                _ = completionTracker.ingestThread(started)
                await selectThread(started.id, focusPrompt: false, historyTarget: nil, preloaded: started)?.value
            } else {
                selectThread(result.id, focusPrompt: false)
            }
            await refreshList()
            return nil
        } catch {
            selectThread(result.id, focusPrompt: false)
            return String(format: UIString.storeHandoffDraftFailed.text(UILanguage.stored()), error.localizedDescription)
        }
    }

    /// Discard an in-progress handoff from the sheet.
    func cancelHandoff(id: String) async -> String? {
        guard let api else { return UIString.storeNotConnected.text(UILanguage.stored()) }
        do {
            try await api.cancelHandoff(id: id)
            await refreshList()
            return nil
        } catch {
            return error.localizedDescription
        }
    }

    private func handleIncomingExternalDraft(_ thread: ThreadItem) {
        if daemonConnected, selectedThreadId == thread.id, inFlightSave != nil {
            return
        }
        if selectedThreadId == thread.id, !sharedSelectionMatches(thread.id, detail: thread) { return }
        notifyIncomingDraft(thread)
        guard selectedThreadId == thread.id else {
            incomingDraftBanner = thread
            return
        }
        if daemonConnected {
            Task { await refreshSelectedDetail(id: thread.id) }
            return
        }
        guard !isSending, !hasDraftContent, pendingSave == nil else { return }
        if let current = selectedThread, !current.turns.isEmpty, thread.turns.isEmpty {
            Task { await refreshSelectedDetail(id: thread.id) }
        } else {
            selectedThread = thread
            syncEditor(from: thread)
            focusPromptTrigger += 1
        }
    }

    private func notifyIncomingDraft(_ thread: ThreadItem) {
        guard Bundle.main.bundleURL.pathExtension == "app",
              UserDefaults.standard.object(forKey: "notifyDraft") as? Bool ?? true else { return }
        let content = UNMutableNotificationContent()
        content.title = String(format: UIString.storeNewDraft.text(UILanguage.stored()), thread.provider.displayName)
        content.subtitle = thread.title
        let preview = thread.draft?.prompt.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        content.body = String(preview.prefix(120))
        content.sound = .default
        content.userInfo = ["threadId": thread.id]
        let request = UNNotificationRequest(
            identifier: "incoming-draft-\(thread.id)-\(thread.updatedAt)",
            content: content,
            trigger: nil
        )
        UNUserNotificationCenter.current().add(request)
    }

    private func notifyThreadStatus(_ thread: ThreadItem) {
        let isPermission = thread.status == .waitingPermission || thread.status == .needsPermission
        let key = isPermission ? "notifyPermission" : "notifyCompletion"
        guard Bundle.main.bundleURL.pathExtension == "app",
              UserDefaults.standard.object(forKey: key) as? Bool ?? true else { return }
        let payload = isPermission
            ? ThreadNotificationPayload(identifier: "thread-permission-\(thread.id)-\(thread.updatedAt)", title: String(format: UIString.storeNotificationTitle.text(UILanguage.stored()), thread.status == .needsPermission ? thread.status.label : UIString.storeApprovalRequired.text(UILanguage.stored()), thread.provider.displayName), subtitle: thread.title, body: UIString.storeReviewThread.text(UILanguage.stored()))
            : threadCompletionNotificationContent(for: thread)
        let content = UNMutableNotificationContent()
        content.title = payload.title
        content.subtitle = payload.subtitle
        content.body = payload.body
        content.sound = .default
        content.userInfo = ["threadId": thread.id]
        let request = UNNotificationRequest(
            identifier: payload.identifier,
            content: content,
            trigger: nil
        )
        UNUserNotificationCenter.current().add(request)
    }

    func canVisitSession(older: Bool) -> Bool {
        !isSelectingThread && !isSending && sessionVisits.target(older: older) != nil
    }

    func visitSession(older: Bool) {
        guard canVisitSession(older: older), let target = sessionVisits.target(older: older) else { return }
        selectThread(target.id, historyTarget: (target.index, older), expectedRef: target.ref)
    }

    func openHandoff(_ ref: ThreadRef) {
        guard api != nil, ref.canOpen(in: threads) else { return }
        selectThread(ref.threadId, focusPrompt: false, historyTarget: nil, expectedRef: ref)
    }

    @discardableResult
    func selectThread(_ id: String?, focusPrompt: Bool = true) -> Task<Void, Never>? {
        // Retry from the detail error view must retain a shared link's owner.
        let expected = id.flatMap { sessionVisits.expectedRef(for: $0) }
        return selectThread(id, focusPrompt: focusPrompt, historyTarget: nil, expectedRef: expected)
    }

    @discardableResult
    private func selectThread(
        _ id: String?, focusPrompt: Bool = true, historyTarget: (index: Int, older: Bool)?, preloaded: ThreadItem? = nil,
        adoptingIncomingDraft: Bool = false, expectedRef: ThreadRef? = nil
    ) -> Task<Void, Never>? {
        guard let api else {
            selectedThreadId = id
            revealSubagent(id: id)
            selectedThread = nil
            detailFailure = nil
            loadedEditorThreadId = nil
            loadedEditorTurnCount = -1
            return nil
        }
        if expectedRef == nil, historyTarget == nil, preloaded == nil, !isSelectingThread, detailError == nil,
           let current = selectedThread, current.id == id, current.id == selectedThreadId {
            revealSubagent(id: id)
            if focusPrompt && !current.readOnly && !current.isArchived { focusPromptTrigger += 1 }
            return nil
        }
        selectionGeneration += 1
        let generation = selectionGeneration
        isSelectingThread = true
        let send = sendingTask
        let save = selectionSave ?? Task {
            await send?.value
            return await flushPendingSave()
        }
        selectionSave = save
        return Task {
            let saved = await save.value
            guard self.selectionGeneration == generation else { return }
            self.selectionSave = nil
            defer {
                if self.selectionGeneration == generation { self.isSelectingThread = false }
            }
            guard saved else {
                self.alertMessage = UIString.storeSaveDraftSessionOpen.text(UILanguage.stored())
                return
            }
            if historyTarget == nil, expectedRef == nil {
                // The old detail can survive a failed or superseded load, but its editor unmounts.
                if self.selectedThreadId != id { self.focusPromptTrigger = 0 }
                self.selectedThreadId = id
                self.revealSubagent(id: id)
                self.detailFailure = nil
                self.detailPollingTask?.cancel()
            }
            guard let id else {
                self.selectedThread = nil
                self.loadedEditorThreadId = nil
                self.loadedEditorTurnCount = -1
                return
            }
            if let expectedRef, !expectedRef.canOpen(in: self.threads) {
                if historyTarget != nil { self.sessionVisits.remove(id) }
                self.alertMessage = UIString.unresolvedHandoff.text(UILanguage.stored())
                return
            }
            self.detailLoads[id] = generation
            defer { self.finishDetailLoad(id: id, generation: generation) }
            do {
                let thread: ThreadItem
                if let preloaded {
                    thread = preloaded
                } else {
                    let count = self.threads.first { $0.id == id }?.finishedTurnCount ?? 0
                    let recent = count > Self.recentTurnLimit && !self.expandedHistory.contains(id)
                    thread = try await self.loadSelectedDetail(api, id: id, recent: recent, generation: generation)
                }
                guard self.selectionGeneration == generation else { return }
                if let expectedRef {
                    guard expectedRef.matches(thread), expectedRef.canOpen(in: self.threads) else {
                        if historyTarget != nil { self.sessionVisits.remove(id) }
                        self.alertMessage = UIString.unresolvedHandoff.text(UILanguage.stored())
                        return
                    }
                    self.detailPollingTask?.cancel()
                }
                self.selectedThreadId = thread.id
                self.detailFailure = nil
                // A newly mounted editor would otherwise replay the previous session's focus request.
                if !focusPrompt && self.selectedThread?.id != thread.id { self.focusPromptTrigger = 0 }
                self.selectedThread = thread
                if let historyTarget {
                    self.sessionVisits.visit(historyTarget.index)
                } else {
                    self.sessionVisits.record(thread.id, ref: expectedRef)
                }
                self.revealSubagent(id: thread.id)
                self.updateCachedPermissions(for: thread)
                if self.incomingDraftBanner?.id == thread.id {
                    self.incomingDraftBanner = nil
                }
                if adoptingIncomingDraft {
                    self.conflictedDraftEdits[thread.id] = nil
                    self.activeDraftEdits[thread.id] = nil
                }
                self.syncEditor(from: thread)
                self.applyLastModelSettingsIfEmptyDraft(thread)
                self.saveActiveDraftIfReady()
                if focusPrompt && !thread.readOnly && !thread.isArchived {
                    self.focusPromptTrigger += 1
                }
                self.startDetailPolling(for: thread.id)
            } catch {
                guard self.selectionGeneration == generation else { return }
                if let historyTarget {
                    if (error as? APIError)?.code == "not_found" {
                        self.sessionVisits.remove(id)
                        self.isSelectingThread = false
                        self.visitSession(older: historyTarget.older)
                    } else {
                        self.alertMessage = error.localizedDescription
                    }
                } else if expectedRef != nil {
                    self.alertMessage = error.localizedDescription
                } else if case APIError.responseTooLarge(let threadId, let message) = error {
                    self.selectedThread = nil
                    self.detailFailure = .message(String(format: UIString.storeInspectThread.text(UILanguage.stored()), message, threadId ?? id))
                } else {
                    self.detailFailure = .message(error.localizedDescription)
                }
            }
        }
    }

    /// Shared by sidebar, approval popups, notifications, and conversation links.
    private func revealSubagent(id: String?) {
        guard let id,
              let child = threads.first(where: { $0.id == id }) ?? (selectedThread?.id == id ? selectedThread : nil),
              child.sidebarParentId != nil else { return }
        let siblings = threads.filter { $0.isArchived == child.isArchived }
        guard let parent = sidebarThreadFamilies(siblings).first(where: { $0.depths[id] != nil })?.thread else { return }
        if !searchQuery.isEmpty && !sidebarThreadFamilies(siblings, query: searchQuery).contains(where: { $0.depths[id] != nil }) {
            searchQuery = ""
        }
        expandedSubagentParentIds.insert(parent.id)
        sidebarExpansion.expandedIds.insert(parent.normalizedCwd)
    }

    var currentSessionDirectory: String? {
        guard let thread = selectedThread, thread.id == selectedThreadId,
              !thread.cwd.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return nil }
        return thread.cwd
    }

    func changeRewind(in thread: ThreadItem, to turnId: String?) async {
        if thread.readOnly {
            guard let control = liveControl(for: thread), selectedLiveControl === control,
                  let live = control.session, live.turnId == thread.currentTurnId,
                  live.draftGeneration == thread.draftGeneration,
                  let operation = LiveOperation(live, action: turnId == nil ? .undoRewind : .rewind, targetTurnId: turnId) else { return }
            performLive(operation, control: control)
            return
        }
        guard let api, selectedThreadId == thread.id, let current = selectedThread,
              current.id == thread.id, current.canChangeRewind, current.rewindTurnId == thread.rewindTurnId,
              current.turns.last?.id == thread.turns.last?.id,
              !isSending, !isSelectingThread, !isCreatingDraft,
              (turnId == nil) == (thread.rewindTurnId != nil) else { return }
        if activeDraftEdits[thread.id] != nil || conflictedDraftEdits[thread.id] != nil {
            scheduleDraftSave()
        }
        isSending = true
        defer { isSending = false }
        do {
            let saved = try await savePendingDraft()
            guard selectedThreadId == thread.id, !isSelectingThread else { return }
            let savedGeneration = saved?.thread.id == thread.id ? saved?.thread.draftGeneration : nil
            let generation = savedGeneration ?? loadedEditorDraftGeneration ?? thread.draftGeneration ?? 0
            let result: MutationResult
            if let turnId {
                guard let last = thread.turns.last, thread.turns.contains(where: { $0.id == turnId }) else { return }
                result = try await api.rewindThread(id: thread.id, turnId: turnId,
                    expectedDraftGeneration: generation, lastTurnId: last.id)
            } else {
                result = try await api.undoRewind(id: thread.id, expectedDraftGeneration: generation)
            }
            let updated = try await api.getThread(id: result.id)
            guard selectedThreadId == thread.id, !isSelectingThread else { return }
            // Discard any detail poll started before the mutation completed.
            selectionGeneration += 1
            locallySavedGenerations[thread.id] = result.draftGeneration
            locallySavedUpdatedAt[thread.id] = updated.updatedAt
            activeDraftEdits[thread.id] = nil
            conflictedDraftEdits[thread.id] = nil
            selectedThread = updated
            if let index = threads.firstIndex(where: { $0.id == thread.id }) { threads[index] = updated }
            syncEditor(from: updated)
            focusPromptTrigger += 1
        } catch {
            alertMessage = error.localizedDescription
        }
    }

    func forkThread(id: String, turnId: String? = nil) async {
        guard let api, !isCreatingDraft, !isSelectingThread, !isSending else { return }
        let originalSelection = selectedThreadId
        isCreatingDraft = true
        defer { isCreatingDraft = false }
        guard await flushPendingSave() else {
            alertMessage = UIString.storeSaveCurrentDraft.text(UILanguage.stored())
            return
        }
        do {
            let boundary: String
            if let turnId {
                boundary = turnId
            } else {
                // Sidebar rows contain summaries, including when another thread is selected.
                let source = try await api.getThread(id: id)
                guard let reply = source.turns.last(where: { turn in
                    turn.status == "completed" && turn.events.contains {
                        $0.type == "text" && $0.text?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false
                    }
                }) else {
                    alertMessage = UIString.noReplyToFork.text(UILanguage.stored())
                    return
                }
                boundary = reply.id
            }
            let child = try await api.forkThread(id: id, turnId: boundary)
            locallyCreatedThreadIds.insert(child.id)
            await refreshList()
            if selectedThreadId == originalSelection {
                await selectThread(child.id, historyTarget: nil)?.value
            }
        } catch {
            alertMessage = error.localizedDescription
        }
    }

    func createNewDraft(project: ProjectItem? = nil, inCwd: String? = nil) {
        guard canStartSession, !isSending, !isSelectingThread else { return }
        var destination: PeerDraft?
        if project == nil && inCwd == nil {
            destination = remoteDraft
            if let thread = selectedThread, thread.readOnly,
               let target = sessionDestinations(for: nil).first(where: { $0.machineId == thread.ownerMachineId }) {
                destination = PeerDraft(machine: target.machineId, device: target.deviceId, sourceSession: thread.id)
            }
        }
        let cwd = inCwd ?? project?.cwd ?? (selectedThread?.readOnly == true ? nil : draftCwd)
        if let thread = selectedThread, !thread.readOnly, thread.id == loadedEditorThreadId {
            recordCurrentEditorModelSettings()
        } else if let thread = selectedThread, thread.readOnly {
            recordLastModelSettings(provider: thread.provider, model: thread.model, effort: thread.effort, fast: thread.fast == true)
        }
        isCreatingDraft = true
        Task {
            defer { isCreatingDraft = false }
            if let explicitDraftSave, !(await explicitDraftSave.value) { return }
            await createOrReuseDraft(project: project, inCwd: cwd?.isEmpty == false ? cwd : nil, destination: destination)
        }
    }

    private func createOrReuseDraft(project: ProjectItem?, inCwd: String?, destination: PeerDraft?) async {
        guard let api else { return }
        let previousCwd = selectedThread.flatMap { $0.cwd.isEmpty ? nil : $0.cwd }
        let targetNorm = normalizeDirectoryPath(inCwd ?? project?.cwd ?? previousCwd ?? "")
        let effectiveProject = project ?? projects.first(where: { normalizeDirectoryPath($0.cwd) == targetNorm })
        let defaultCwd = effectiveProject?.cwd ?? inCwd ?? previousCwd ?? projects.first?.cwd ?? FileManager.default.homeDirectoryForCurrentUser.path
        let resolved = resolveNewSessionSettings(
            last: lastModelSettings,
            catalog: modelCatalog,
            recentModels: { self.recentModels(for: $0) },
            defaultPermissionModes: defaultPermissionModes,
            providers: sessionProviders
        )

        let candidates = threads.filter {
            !isSavedDraft($0.id) && destinations[$0.id] == destination && ($0.id != selectedThreadId || !hasDraftContent)
                && activeDraftEdits[$0.id] == nil && conflictedDraftEdits[$0.id] == nil
        }
        if let reusable = findReusableEmptyDraft(in: candidates, cwd: defaultCwd) {
            if lastModelSettings != nil || !sessionProviders.contains(reusable.provider) {
                let desiredDraft = DraftPayload(
                    prompt: "",
                    provider: resolved.provider,
                    model: resolved.wireModel,
                    effort: resolved.wireEffort,
                    fast: resolved.fast
                )
                let needsDraftUpdate = reusable.provider != desiredDraft.provider
                    || reusable.model != desiredDraft.model
                    || reusable.effort != desiredDraft.effort
                    || (reusable.fast ?? false) != (desiredDraft.fast ?? false)
                let expectedAfterSwitch = PermissionMode.translatedForProviderSwitch(
                    stored: reusable.permissionMode,
                    from: reusable.provider,
                    to: desiredDraft.provider,
                    defaults: defaultPermissionModes
                )
                let needsPermissionUpdate = expectedAfterSwitch != resolved.permissionMode
                if needsDraftUpdate || needsPermissionUpdate {
                    guard await flushPendingSave() else {
                        alertMessage = UIString.storeSaveCurrentDraft.text(UILanguage.stored())
                        return
                    }
                    do {
                        var updated = try await api.getThread(id: reusable.id)
                        if updated.isEmptyDraft && !isSavedDraft(updated.id) {
                            if needsDraftUpdate {
                                updated = try await api.saveDraft(id: reusable.id, draft: desiredDraft, cwd: nil, expectedDraftGeneration: daemonConnected ? (updated.draftGeneration ?? 0) : nil, fallback: updated)
                                locallySavedUpdatedAt[updated.id] = updated.updatedAt
                            }
                            if PermissionMode.displayed(stored: updated.permissionMode, provider: resolved.provider) != resolved.permissionMode {
                                updated = try await api.setPermissionMode(id: reusable.id, mode: resolved.permissionMode)
                            }
                            await refreshList()
                        }
                        await selectThread(updated.id, historyTarget: nil, preloaded: updated)?.value
                    } catch {
                        await selectThread(reusable.id, historyTarget: nil)?.value
                    }
                    return
                }
            }
            if selectedThreadId == reusable.id {
                focusPromptTrigger += 1
            } else {
                await selectThread(reusable.id, historyTarget: nil)?.value
            }
            return
        }

        guard await flushPendingSave() else {
            alertMessage = UIString.storeSaveCurrentDraft.text(UILanguage.stored())
            return
        }
        do {
            var created = try await api.createDraft(
                provider: resolved.provider,
                cwd: defaultCwd,
                prompt: "",
                projectId: effectiveProject?.id,
                model: resolved.wireModel,
                effort: resolved.wireEffort,
                fast: resolved.fast
            )
            if PermissionMode.displayed(stored: created.permissionMode, provider: resolved.provider) != resolved.permissionMode {
                created = try await api.setPermissionMode(id: created.id, mode: resolved.permissionMode)
            }
            if let destination { destinations[created.id] = destination }
            locallyCreatedThreadIds.insert(created.id)
            await refreshList()
            await selectThread(created.id, historyTarget: nil)?.value
        } catch {
            alertMessage = error.localizedDescription
        }
    }

    func loadProjects() async {
        guard let api else { return }
        if let list = try? await api.listProjects() {
            self.projects = list
        }
    }

    func saveProject(
        id: String?,
        name: String,
        cwd: String,
        additionalDirs: [String]
    ) async -> String? {
        guard let api else { return UIString.storeNotConnected.text(UILanguage.stored()) }
        let previousCwd = id.flatMap { targetId in
            projects.first(where: { $0.id == targetId })?.cwd
        }
        do {
            if let id {
                let updated = try await api.updateProject(
                    id: id,
                    name: name,
                    cwd: cwd,
                    additionalDirs: additionalDirs
                )
                if let previousCwd {
                    let before = sidebarPinning
                    sidebarPinning.migrate(from: previousCwd, to: updated.cwd)
                    if sidebarPinning != before {
                        sidebarPinning.save(to: defaults)
                    }
                }
            } else {
                _ = try await api.addProject(
                    name: name,
                    cwd: cwd,
                    additionalDirs: additionalDirs
                )
            }
            await loadProjects()
            return nil
        } catch {
            return error.localizedDescription
        }
    }

    func deleteProject(id: String) async -> String? {
        guard let api else { return UIString.storeNotConnected.text(UILanguage.stored()) }
        do {
            try await api.deleteProject(id: id)
            await loadProjects()
            return nil
        } catch {
            return error.localizedDescription
        }
    }

    func requestDeleteThread(_ thread: ThreadItem) {
        guard !thread.status.isActive else { return }
        pendingConfirmation = .deleteThread(thread)
    }

    func requestDeleteProject(_ project: ProjectItem) {
        pendingConfirmation = .deleteProject(project)
    }

    func requestProviderChange(to newProvider: ProviderKind, choice: LastModelSettings? = nil) {
        guard !isSyncingEditor,
              let thread = selectedThread,
              !thread.readOnly,
              !thread.isArchived,
              !thread.status.isActive,
              !isSending,
              !newProvider.isDisabled,
              newProvider != draftProvider || choice != nil else { return }

        if needsProviderSwitchWarning(thread: thread, from: draftProvider, to: newProvider) {
            pendingConfirmation = .switchProvider(threadId: thread.id, from: draftProvider, to: newProvider, choice: choice)
            return
        }
        applyProviderChange(to: newProvider, choice: choice)
    }

    func applyProviderChange(to newProvider: ProviderKind, choice: LastModelSettings? = nil) {
        guard let thread = selectedThread,
              !thread.readOnly,
              !thread.isArchived,
              !thread.status.isActive,
              !isSending,
              !newProvider.isDisabled else { return }

        let baseCaps = providerUICapabilities(
            for: newProvider,
            selectedModelOrBase: "",
            catalog: modelCatalog
        )
        let nextModel: String
        if let selected = choice?.model { nextModel = selected }
        else if draftModel.isEmpty || !baseCaps.modelOptions.contains(where: { $0.id == draftModel }) {
            nextModel = preferredModelId(for: newProvider)
        } else {
            nextModel = draftModel
        }
        let nextCaps = providerUICapabilities(
            for: newProvider,
            selectedModelOrBase: nextModel,
            catalog: modelCatalog
        )
        let nextFast = nextCaps.supportsFast && (choice?.fast ?? draftFast)
        isSyncingEditor = true
        draftProvider = newProvider
        draftModel = nextModel
        draftFast = nextFast
        draftEffort = choice == nil ? nextCaps.defaultEffort : choice?.effort
        isSyncingEditor = false

        recordCurrentEditorModelSettings()
        loadSkillsForCurrentEditor()
        scheduleDraftSave(immediate: true)
    }

    func confirmPendingAction() {
        guard let action = pendingConfirmation else { return }
        pendingConfirmation = nil
        switch action {
        case .archivePinnedThread(let thread):
            archiveThread(thread, confirmed: true)
        case .archiveGroup(let cwd, let project, let ids):
            guard groupArchiveAction(cwd: cwd) == action else {
                alertMessage = UIString.archiveGroupBusy.text(UILanguage.stored())
                return
            }
            archiveSessions(ids, groupCwd: cwd, project: project)
        case .deleteThread(let thread):
            deleteThread(thread)
        case .deleteProject(let project):
            Task {
                if let err = await deleteProject(id: project.id) {
                    alertMessage = err
                }
            }
        case .switchProvider(let threadId, _, let to, let choice):
            guard selectedThread?.id == threadId else { return }
            applyProviderChange(to: to, choice: choice)
        }
    }

    func loadModels(refresh: Bool = false) async {
        guard let api else { return }
        isLoadingModels = true
        modelsError = nil
        defer { isLoadingModels = false }
        do {
            let catalog = try await api.fetchModels(refresh: refresh)
            let previousCatalog = modelCatalog
            self.modelCatalog = catalog
            if let providerErrors = catalog.errors, !providerErrors.isEmpty {
                let detail = providerErrors
                    .sorted { $0.key < $1.key }
                    .map { "\($0.key): \($0.value)" }
                    .joined(separator: ", ")
                modelsError = String(format: UIString.storeModelsFailed.text(UILanguage.stored()), detail)
            }
            if let current = selectedThread, !current.status.isActive {
                let activeProvider = activeEditorProvider
                let options = catalog.options(for: activeProvider)
                guard !options.isEmpty else { return }
                isSyncingEditor = true
                defer { isSyncingEditor = false }
                let firstLoad = previousCatalog.options(for: activeProvider).isEmpty
                let hasVariantID = activeProvider.embedsEffortInModel && !draftModel.isEmpty
                if draftModel.isEmpty {
                    draftModel = preferredModelId(for: activeProvider)
                } else if activeProvider.embedsEffortInModel {
                    let parts = decomposeModelVariant(modelId: draftModel, options: options)
                    if parts.baseId != draftModel {
                        draftModel = parts.baseId
                        draftEffort = parts.effort
                    }
                }
                let caps = providerUICapabilities(for: activeProvider, selectedModelOrBase: draftModel, catalog: catalog)
                draftEffort = restoredEffort(draftEffort, caps: caps, useDefault: firstLoad && current.turns.isEmpty && !hasVariantID)
            }
        } catch {
            self.modelsError = error.localizedDescription
        }
    }

    func loadOpencodeGoKeyState() async {
        guard let api else { return }
        opencodeGoKeyConfigured = (try? await api.fetchOpencodeGoKeyConfigured()) ?? opencodeGoKeyConfigured
    }

    func loadApprovalSettings() async throws -> ApprovalSettings {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        return try await api.fetchApprovalSettings()
    }

    func approvalHistory() async throws -> [ApprovalHistoryEntry] {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        return try await api.approvalHistory()
    }

    func organizeApprovals(patterns: [String], existing: [String], projectID: String,
                           provider: String, model: String) async throws -> [String] {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        return try await api.organizeApprovals(patterns: patterns, existing: existing, projectID: projectID,
                                               provider: provider, model: model)
    }

    func approvalMatches(entries: [ApprovalHistoryEntry], patterns: [String]) async throws -> ApprovalMatches {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        return try await api.approvalMatches(entries: entries, patterns: patterns)
    }

    func loadSuggestion(_ suggestion: PromptSuggestion, for target: PromptSuggestion.Target?) async {
        await suggestion.load(for: target, using: api)
    }

    func loadJudgeSettings() async throws -> JudgeSettingsResponse {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        return try await api.fetchJudgeSettings()
    }

    func saveJudgeSettings(_ settings: [String: JudgeJSON], expectedRevision: String? = nil) async throws -> JudgeSettingsResponse {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        return try await api.saveJudgeSettings(settings, expectedRevision: expectedRevision)
    }

    func saveAutoApproval(_ settings: ApprovalSettings, previousExactCommands: [String],
                          judge: [String: JudgeJSON], expectedRevision: String? = nil) async throws -> JudgeSettingsResponse {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        return try await api.saveAutoApproval(settings, previousExactCommands: previousExactCommands, judge: judge, expectedRevision: expectedRevision)
    }

    func testAutoApproval(_ settings: ApprovalSettings, judge: [String: JudgeJSON],
                          projectID: String, command: String) async throws -> AutoApprovalTestResult {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        return try await api.testAutoApproval(settings, judge: judge, projectID: projectID, command: command)
    }

    func setJudgeKey(_ key: String, baseURL: String, preset: String) async throws -> JudgeSettingsResponse {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        return try await api.setJudgeKey(key, baseURL: baseURL, preset: preset)
    }

    func clearJudgeKey() async throws -> JudgeSettingsResponse {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        return try await api.clearJudgeKey()
    }

    func loadProviderDiagnostics() async throws -> ProviderDiagnostics {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        return try await api.fetchProviderDiagnostics()
    }

    func saveApprovalSettings(_ settings: ApprovalSettings, previousExactCommands: [String]) async throws {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        try await api.saveApprovalSettings(settings, previousExactCommands: previousExactCommands)
    }

    func loadDefaultPermissionModes() async {
        guard let api else { return }
        if let modes = try? await api.fetchDefaultPermissionModes() {
            defaultPermissionModes = modes
        }
    }

    func fetchDefaultPermissionModes() async throws -> [ProviderKind: PermissionMode] {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        let modes = try await api.fetchDefaultPermissionModes()
        defaultPermissionModes = modes
        return modes
    }

    @discardableResult
    func saveDefaultPermissionModes(_ modes: [ProviderKind: PermissionMode]) async throws -> [ProviderKind: PermissionMode] {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        let saved = try await api.saveDefaultPermissionModes(modes)
        defaultPermissionModes = saved
        return saved
    }

    /// Save the OpenCodeGo quota API key. An empty value clears the setting and restores the default OpenCode credentials.
    func saveOpencodeGoKey(_ rawKey: String) async throws {
        guard let api else { throw APIError.transport(UIString.storeConnectCore.text(UILanguage.stored())) }
        let key = rawKey.trimmingCharacters(in: .whitespacesAndNewlines)
        opencodeGoKeyConfigured = try await api.setOpencodeGoKey(key)
        Task { await loadQuota() }
    }

    func isLoadingQuota(tool: String? = nil) -> Bool {
        quotaLoadTasks[tool] != nil
    }

    func loadQuota(tool: String? = nil) async {
        if let quotaLoadTask = quotaLoadTasks[tool] {
            await quotaLoadTask.value
            return
        }
        guard let api else { return }
        if tool == nil { quotaError = nil }
        // Wait for an active refresh because all-provider and per-provider refreshes update the same quota data.
        let pending = tool == nil ? Array(quotaLoadTasks.values) : [quotaLoadTasks[nil]].compactMap { $0 }
        let task = Task {
            defer {
                self.quotaLoadTasks[tool] = nil
                if tool == nil { self.didLoadQuota = true }
            }
            for request in pending { await request.value }
            do {
                self.recordQuota(try await api.fetchQuota(tool: tool), tool: tool)
            } catch {
                if let tool {
                    self.quotaProviderErrors[tool] = error.localizedDescription
                } else {
                    self.quotaError = error.localizedDescription
                }
            }
        }
        quotaLoadTasks[tool] = task
        await task.value
    }

    private var editorQuotaModel: String? {
        selectedThread?.status.isActive == true ? selectedThread?.model : draftModel
    }

    static func toolName(_ tool: String) -> String {
        switch tool {
        case "codex": "Codex"
        case "opencode": "OpenCode Go"
        case "agy": "Antigravity"
        case "grokbot": "Grok Build"
        default: tool
        }
    }

    static let quotaTools = ["codex", "opencode", "agy", "grokbot"]
    var hiddenQuotaTools: Set<String> {
        didSet { defaults.set(Array(hiddenQuotaTools), forKey: "shiori.hiddenQuotaTools") }
    }
    var hiddenProviders: Set<String> {
        didSet { defaults.set(Array(hiddenProviders), forKey: "shiori.hiddenProviders") }
    }
    var sessionProviders: [ProviderKind] {
        let enabled = ProviderKind.allCases.filter { !$0.isDisabled }
        let selected = enabled.filter { !hiddenProviders.contains($0.rawValue) }
        return selected.isEmpty ? enabled : selected
    }

    var editorQuotaTool: String? {
        guard remoteDraft == nil, let tool = quotaTool(for: activeEditorProvider, model: editorQuotaModel),
              !hiddenQuotaTools.contains(tool) else { return nil }
        return tool
    }

    var editorLowQuota: Double? {
        remoteDraft == nil ? lowQuota(for: activeEditorProvider, model: editorQuotaModel) : nil
    }

    func quotaTool(for provider: ProviderKind, model: String?) -> String? {
        switch provider {
        case .codex: "codex"
        case .cursor: "grokbot"
        case .pi: model?.lowercased().hasPrefix("opencode-go/") == true ? "opencode" : nil
        case .agy: "agy"
        case .claude: nil
        }
    }

    func lowQuota(for provider: ProviderKind, model: String?, now: Date = .now) -> Double? {
        switch quotaReading(for: provider, model: model, now: now) {
        case .low(let amount): amount
        case .exhausted: 0
        default: nil
        }
    }

    var editorQuotaReading: QuotaReading {
        quotaReading(for: activeEditorProvider, model: editorQuotaModel, now: .now)
    }

    func remainingQuota(for provider: ProviderKind, model: String?, now: Date = .now) -> Double? {
        quotaReading(for: provider, model: model, now: now).remaining
    }

    private func quotaReading(for provider: ProviderKind, model: String?, now: Date) -> QuotaReading {
        guard let tool = quotaTool(for: provider, model: model),
              let snapshot = quotaSnapshots[tool] else { return .unknown }
        let readings = quotaRows(for: provider, model: model, snapshot: snapshot).map { QuotaReading(row: $0, now: now) }
        if let minimum = readings.compactMap(\.remaining).min() { return QuotaReading(minimum) }
        if readings.contains(.stale) { return .stale }
        return readings.first ?? .unknown
    }

    func quotaRows(for provider: ProviderKind, model: String?, snapshot: QuotaSnapshot) -> [QuotaRow] {
        let modelID = model?.lowercased() ?? ""
        var windowPrefix = ""
        if provider == .agy {
            if modelID.hasPrefix("gemini-") {
                windowPrefix = "gemini-"
            } else if modelID.hasPrefix("claude-") || modelID.hasPrefix("gpt-") {
                windowPrefix = "3p-"
            } else {
                return []
            }
        }
        return snapshot.rows.filter { windowPrefix.isEmpty || $0.window.hasPrefix(windowPrefix) }
    }

    static func orderedQuotaRows(tool: String, rows: [QuotaRow]) -> [QuotaRow] {
        guard tool == "agy" else { return rows }
        let order = ["3p-5h", "3p-weekly", "gemini-5h", "gemini-weekly"]
        return rows.enumerated()
            .sorted { lhs, rhs in
                let leftRank = order.firstIndex(of: lhs.element.window) ?? order.count
                let rightRank = order.firstIndex(of: rhs.element.window) ?? order.count
                if leftRank != rightRank { return leftRank < rightRank }
                return lhs.offset < rhs.offset
            }
            .map(\.element)
    }

    func recordQuota(_ rows: [QuotaRow], tool: String? = nil, fetchedAt: Date = .now) {
        let scopedRows: [QuotaRow]
        if let tool {
            quotaProviderErrors[tool] = nil
            scopedRows = rows.filter { $0.tool == tool }
        } else {
            quotaProviderErrors = [:]
            scopedRows = rows
        }
        guard !scopedRows.isEmpty else {
            if let tool {
                quotaProviderErrors[tool] = UIString.storeEmptyResponse.text(UILanguage.stored())
            } else {
                quotaError = UIString.storeEmptyResponse.text(UILanguage.stored())
            }
            return
        }
        for (tool, toolRows) in Dictionary(grouping: scopedRows, by: \.tool) {
            if toolRows.contains(where: { $0.remaining != nil || $0.note == "disabled" }) {
                quotaSnapshots[tool] = QuotaSnapshot(rows: Self.orderedQuotaRows(tool: tool, rows: toolRows), fetchedAt: fetchedAt)
            } else {
                quotaProviderErrors[tool] = toolRows.first?.note ?? UIString.storeQuotaFailed.text(UILanguage.stored())
            }
        }
        if let data = try? JSONEncoder().encode(quotaSnapshots) {
            defaults.set(data, forKey: Self.quotaSnapshotsDefaultsKey)
        }
    }

    func loadSkillsForCurrentEditor(force: Bool = false) {
        let provider = activeEditorProvider
        let cwd: String
        let additionalDirs: [String]
        if let thread = selectedThread {
            cwd = thread.turns.isEmpty ? draftCwd : thread.cwd
            additionalDirs = thread.additionalDirs ?? []
        } else {
            cwd = draftCwd
            additionalDirs = []
        }
        loadSkills(provider: provider, cwd: cwd, additionalDirs: additionalDirs, force: force)
    }

    func loadSkills(
        provider: ProviderKind,
        cwd: String,
        additionalDirs: [String] = [],
        force: Bool = false
    ) {
        guard let api else { return }
        let key = "\(provider.rawValue)\u{0}\(cwd)\u{0}\(additionalDirs.joined(separator: "\u{0}"))"
        if !force && loadedSkillsKey == key {
            return
        }
        skillsLoadTask?.cancel()
        skillsLoadTask = Task { [weak self] in
            do {
                let skills = try await api.fetchSkills(provider: provider, cwd: cwd, additionalDirs: additionalDirs)
                guard !Task.isCancelled, let self else { return }
                self.availableSkills = skills
                self.loadedSkillsKey = key
            } catch {
                // Keep the editor usable if loading skills fails.
            }
        }
    }

    func loadCoreStatus() async {
        guard let api else { return }
        if let status = try? await api.fetchStatus(), self.api === api {
            self.coreStatus = status
        }
    }

    /// Capture a line from the core's stderr, such as a new state directory warning, webhook failure, or history diagnostic.
    func handleCoreWarning(_ line: String) {
        let text = line.trimmingCharacters(in: .whitespaces)
        guard !text.isEmpty else { return }
        if recentCoreWarnings.last != text {
            recentCoreWarnings.append(text)
            if recentCoreWarnings.count > 20 {
                recentCoreWarnings.removeFirst(recentCoreWarnings.count - 20)
            }
        }
        if coreNotice != text {
            coreNotice = text
        }
    }

    func dismissCoreNotice() {
        coreNotice = nil
    }

    func isSavedDraft(_ id: String) -> Bool {
        savedDraftIDs.contains(id)
    }

    var canSaveCurrentDraft: Bool {
        guard api != nil, let thread = selectedThread, thread.id == selectedThreadId else { return false }
        return thread.status == .draft && !thread.readOnly && !thread.isArchived
            && !isSending && !isSelectingThread && !isSyncingEditor && !isCreatingDraft && explicitDraftSave == nil
            && !isSavedDraft(thread.id) && hasDraftContent && !draftProvider.isDisabled
    }

    func saveCurrentDraft() {
        guard canSaveCurrentDraft, let thread = selectedThread else { return }
        scheduleDraftSave()
        explicitDraftSave = Task {
            defer { explicitDraftSave = nil }
            do {
                guard let saved = try await savePendingDraft(), saved.thread.id == thread.id else {
                    alertMessage = UIString.storeConfirmDraft.text(UILanguage.stored())
                    return false
                }
                savedDraftIDs.insert(thread.id)
                defaults.set(savedDraftIDs.sorted(), forKey: Self.savedDraftIDsDefaultsKey)
                return true
            } catch {
                alertMessage = String(format: UIString.storeSaveDraftError.text(UILanguage.stored()), error.localizedDescription)
                return false
            }
        }
    }

    @discardableResult
    func flushPendingSave() async -> Bool {
        do {
            _ = try await savePendingDraft()
            return true
        } catch {
            return false
        }
    }

    private func savePendingDraft(forSend: Bool = false) async throws -> (thread: ThreadItem, revision: Int)? {
        saveTask?.cancel()
        saveTask = nil
        var saved: (thread: ThreadItem, revision: Int)?
        // A request already sent can commit even if its Swift task is cancelled.
        while let inFlightSave {
            saved = try await inFlightSave.completion.value
        }
        guard let pending = pendingSave, let api else { return saved }
        let generation = saveGeneration
        let usesDraftGeneration = daemonConnected
        let turnLimit = pending.thread.hasEarlierTurns ? Self.recentTurnLimit : nil
        pendingSave = nil
        // Shutdown blocks the main actor, so the RPC must be able to finish independently.
        let request = Task.detached {
            try await api.saveDraft(
                id: pending.id, draft: pending.draft, cwd: pending.cwd,
                expectedDraftGeneration: usesDraftGeneration ? pending.generation : nil,
                fallback: pending.thread, refresh: !forSend, turnLimit: turnLimit
            )
        }
        let task = Task {
            defer { self.inFlightSave = nil }
            do {
                var updated = try await request.value
                // The reader may have loaded earlier turns while the draft was saving.
                if !forSend, updated.hasEarlierTurns, let current = selectedThread,
                   current.id == updated.id, !current.hasEarlierTurns {
                    _ = updated.restoreExpandedHistory(from: current)
                }
                if pendingSave?.id == pending.id, pendingSave?.generation == pending.generation,
                   let savedGeneration = updated.draftGeneration {
                    pendingSave?.generation = savedGeneration
                }
                conflictedDraftEdits[updated.id] = nil
                if let savedGeneration = updated.draftGeneration {
                    locallySavedGenerations[updated.id] = savedGeneration
                    if loadedEditorThreadId == updated.id { loadedEditorDraftGeneration = savedGeneration }
                    if incomingDraftBanner?.id == updated.id, incomingDraftBanner?.draftGeneration == savedGeneration {
                        incomingDraftBanner = nil
                    }
                }
                // Send fetches the full detail after starting the turn. Still commit the editor state now.
                if !forSend {
                    locallySavedUpdatedAt[updated.id] = updated.updatedAt
                    if let index = threads.firstIndex(where: { $0.id == updated.id }) {
                        threads[index] = updated
                    }
                    if selectedThreadId == pending.id { selectedThread = updated }
                }
                if selectedThreadId != pending.id || generation == saveGeneration {
                    activeDraftEdits[pending.id] = nil
                    if selectedThreadId == pending.id { saveState = .saved }
                }
                return (thread: updated, revision: generation)
            } catch {
                if selectedThreadId != pending.id {
                    conflictedDraftEdits[pending.id] = (pending.draft.prompt, pending.draft.attachments ?? [], pending.generation)
                } else if generation == saveGeneration, pendingSave == nil {
                    if !usesDraftGeneration { pendingSave = pending }
                    else { conflictedDraftEdits[pending.id] = (draftPrompt, draftAttachments, pending.generation) }
                    saveState = .checkSaved(error.localizedDescription)
                }
                throw error
            }
        }
        inFlightSave = (request, task)
        return try await task.value
    }

    private func saveActiveDraftIfReady() {
        guard let thread = selectedThread, !thread.status.isActive, activeDraftEdits[thread.id] != nil,
              conflictedDraftEdits[thread.id] == nil, pendingSave == nil else { return }
        scheduleDraftSave()
    }

    func scheduleDraftSave(immediate: Bool = false) {
        guard !isSyncingEditor, !isSending, let thread = selectedThread, thread.id == selectedThreadId,
              !thread.readOnly, !thread.isArchived else { return }
        saveState = .unsaved
        let payload = currentDraftPayload(for: thread)
        let generation = (daemonConnected ? loadedEditorDraftGeneration : thread.draftGeneration) ?? 0
        if thread.status.isActive {
            conflictedDraftEdits[thread.id] = nil
            activeDraftEdits[thread.id] = (payload, generation)
            return
        }
        saveTask?.cancel()
        saveGeneration += 1
        let threadId = thread.id
        let editable = thread.turns.isEmpty && thread.rewindTurnId == nil
        let cwdTrimmed = editable ? draftCwd.trimmingCharacters(in: .whitespacesAndNewlines) : nil
        let cwdToSend = (cwdTrimmed?.isEmpty == false) ? cwdTrimmed : nil
        pendingSave = (id: threadId, draft: payload, cwd: cwdToSend, generation: generation, thread: thread)

        saveTask = Task {
            if !immediate {
                try? await Task.sleep(for: .milliseconds(400))
            }
            guard !Task.isCancelled else { return }
            self.saveTask = nil
            await self.flushPendingSave()
        }
    }

    @discardableResult
    func sendCurrentDraft(recalledPrompt: String? = nil) -> Bool {
        let prompt = recalledPrompt ?? draftPrompt
        guard let api, let thread = selectedThread, selectedThreadId == thread.id,
              !thread.readOnly, !thread.isArchived, !isSending, !isSelectingThread,
              !activeEditorProvider.isDisabled, editorLowQuota != 0,
              !prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || !draftAttachments.isEmpty
        else { return false }

        if let destination = remoteDraft {
            guard canSendToDestination, let target = target(for: destination) else {
                alertMessage = UIString.peerMismatch.text(.stored())
                return false
            }
            var payload = currentDraftPayload(for: thread)
            payload.prompt = prompt
            let mode = PermissionMode.displayed(stored: destination.mode, provider: draftProvider)
            let detail = [peerConnections.label(target), destination.cwd, payload.provider.displayName,
                          payload.model, mode.rawValue, prompt].compactMap { $0 }.joined(separator: "\n")
            remoteConfirmation = PeerConfirmation(title: UIString.peerRun.text(.stored()), detail: detail, destructive: false) {
                guard self.remoteDraft == destination, self.selectedThreadId == thread.id,
                      self.canSendToDestination, !self.isSending else { return }
                self.sendRemoteDraft(thread: thread, target: target, project: destination.project, payload: payload, mode: mode)
            }
            return true
        }
        draftPrompt = prompt
        let payload = currentDraftPayload(for: thread)
        let threadId = thread.id
        let queue = thread.status.isActive
        let submitted = LastModelSettings(provider: draftProvider, model: draftModel, effort: draftEffort, fast: draftFast)
        saveTask?.cancel()
        if !queue {
            saveGeneration += 1
            prepareDraftForSend(payload, in: thread)
        }
        let revision = saveGeneration
        // Keep the submitted payload separate from any edits made while the core responds.
        isSending = true
        outgoingDraft = (threadId, payload)
        draftPrompt = ""
        draftAttachments = []
        focusPromptTrigger += 1
        selectionGeneration += 1 // Discard detail polls started before submission.
        sendingTask = Task {
            defer {
                outgoingDraft = nil
                sendingTask = nil
                isSending = false
                requestListRefresh()
            }
            do {
                if queue {
                    if !didLoadQuota { await loadQuota() }
                    let result = try await api.enqueueMessage(id: threadId, prompt: payload.prompt, attachments: payload.attachments)
                    if let error = result.startError { alertMessage = error }
                } else {
                    guard let saved = try await savePendingDraft(forSend: true), saved.revision == revision,
                          saved.thread.id == threadId, let generation = saved.thread.draftGeneration, generation > 0 else {
                        throw APIError.invalidResponse(UIString.storeDraftRevisionFailed.text(UILanguage.stored()))
                    }
                    if !didLoadQuota { await loadQuota() }
                    _ = try await api.sendThread(id: threadId, draftGeneration: generation)
                    recordSentModel(submitted)
                }
            } catch {
                if !queue && daemonConnected { pendingSave = nil }
                let latest = try? await api.getThread(id: threadId)
                if selectedThreadId == threadId {
                    if let latest { selectedThread = latest }
                    let edited = !draftPrompt.isEmpty || !draftAttachments.isEmpty
                    draftPrompt = [payload.prompt, draftPrompt].filter { !$0.isEmpty }.joined(separator: "\n\n")
                    draftAttachments = (payload.attachments ?? []) + draftAttachments
                    if edited || queue { saveState = .unsaved }
                    if queue {
                        activeDraftEdits[threadId] = (currentDraftPayload(for: thread), loadedEditorDraftGeneration ?? 0)
                    } else if pendingSave?.id == threadId {
                        pendingSave?.draft = currentDraftPayload(for: thread)
                    } else if daemonConnected || edited {
                        conflictedDraftEdits[threadId] = (draftPrompt, draftAttachments, loadedEditorDraftGeneration ?? 0)
                    }
                }
                if (error as? APIError)?.isConflict == true, (latest ?? thread).crashRecovery?.isApprovalOutcomeUnknown == true {
                    alertMessage = UIString.approvalSendBlocked.text(UILanguage.stored())
                } else {
                    alertMessage = error.localizedDescription
                }
                return
            }

            // A failed read after a successful mutation must never restore the sent message.
            activeDraftEdits[threadId] = nil
            conflictedDraftEdits[threadId] = nil
            let updated = try? await api.getThread(id: threadId)
            guard selectedThreadId == threadId else { return }
            if !queue { loadedEditorDraftGeneration = nil }
            if !draftPrompt.isEmpty || !draftAttachments.isEmpty {
                activeDraftEdits[threadId] = (currentDraftPayload(for: thread), loadedEditorDraftGeneration ?? 0)
                saveState = .unsaved
            }
            guard let updated else {
                if !queue, let edits = activeDraftEdits.removeValue(forKey: threadId) {
                    conflictedDraftEdits[threadId] = (edits.draft.prompt, edits.draft.attachments ?? [], edits.generation)
                }
                if alertMessage == nil { alertMessage = UIString.storeSentFetchFailed.text(UILanguage.stored()) }
                return
            }
            _ = completionTracker.ingestThread(updated)
            if let index = threads.firstIndex(where: { $0.id == threadId }) { threads[index] = updated }
            selectedThread = updated
            if queue {
                loadedEditorTurnCount = updated.turns.count
            } else {
                syncEditor(from: updated)
            }
            startDetailPolling(for: threadId)
        }
        return true
    }

    private func sendRemoteDraft(thread: ThreadItem, target: PeerTarget, project: String, payload: DraftPayload, mode: PermissionMode) {
        let submitted = LastModelSettings(provider: draftProvider, model: draftModel, effort: draftEffort, fast: draftFast)
        isSending = true
        sendingTask = Task {
            defer { isSending = false; sendingTask = nil }
            do {
                _ = try await savePendingDraft()
                // An earlier autosave may already have failed while the confirmation was open.
                if case .checkSaved(let reason) = saveState { throw APIError.transport(reason) }
            } catch {
                alertMessage = UIString.peerDraftNotSent.text(.stored()) + "\n" + error.localizedDescription
                return
            }
            remoteReceipt.select(target)
            remoteReceipt.problem = nil
            remoteReceipt.unknown = false
            let receipt: PeerRun
            do {
                receipt = try await withPeerClient(timeout: .seconds(90)) {
                    try await $0.runTarget(target, projectID: project, draft: payload, permissionMode: mode)
                }
            } catch {
                remoteReceipt.unknown = true
                alertMessage = UIString.peerUnknown.text(.stored()) + "\n" + error.localizedDescription
                return
            }
            remoteReceipt.sessionID = receipt.id
            guard receipt.sent else {
                remoteReceipt.problem = receipt.problem ?? UIString.peerProblem.text(.stored())
                alertMessage = [receipt.id, UIString.peerProblem.text(.stored()), receipt.problem].compactMap { $0 }.joined(separator: "\n")
                return
            }
            recordSentModel(submitted)
            if selectedThreadId == thread.id {
                draftPrompt = ""
                draftAttachments = []
                saveGeneration += 1
                prepareDraftForSend(currentDraftPayload(for: thread), in: thread)
                _ = await flushPendingSave()
            }
            Task { await self.openRemoteReceipt(target, id: receipt.id, draftID: thread.id) }
        }
    }

    func openRemoteReceipt(_ target: PeerTarget, id: String, draftID: String, explicitlyRequested: Bool = false) async {
        let ref = ThreadRef(machineId: target.machineId, threadId: id)
        do {
            try await withPeerClient(timeout: .seconds(31 * 60)) { client in
                try await syncRemoteSession(target, client: client) {
                    await self.refreshList(waitForFollowUp: true)
                    return ref.canOpen(in: self.threads)
                }
            }
            guard ref.canOpen(in: threads) else { throw APIError.transport(UIString.peerSyncWait.text(.stored())) }
            if selectedThreadId == draftID, remoteDraft?.device == target.deviceId, explicitlyRequested || !hasDraftContent {
                openHandoff(ref)
            }
        } catch { alertMessage = id + "\n" + error.localizedDescription }
    }

    private func prepareDraftForSend(_ payload: DraftPayload, in thread: ThreadItem) {
        let editable = thread.turns.isEmpty && thread.rewindTurnId == nil
        recordLastModelSettings(
            provider: draftProvider,
            model: draftModel,
            effort: draftEffort,
            fast: draftFast,
            permissionMode: PermissionMode.translatedForProviderSwitch(
                stored: thread.permissionMode,
                from: thread.provider,
                to: draftProvider,
                defaults: defaultPermissionModes
            )
        )
        let cwdToSend = editable ? draftCwd.trimmingCharacters(in: .whitespacesAndNewlines) : nil
        let cwdForSave = (cwdToSend?.isEmpty == false) ? cwdToSend : nil
        // Keep the draft in pendingSave until the save starts, so quitting immediately can still save it.
        pendingSave = (id: thread.id, draft: payload, cwd: cwdForSave, generation: (daemonConnected ? loadedEditorDraftGeneration : thread.draftGeneration) ?? 0, thread: thread)
    }

    func removeQueuedMessage(id messageId: String) {
        guard let api, let thread = selectedThread, selectedThreadId == thread.id,
              !thread.readOnly, !thread.isArchived else { return }
        let threadId = thread.id
        Task {
            do {
                let updated = try await api.dequeueMessage(id: threadId, messageId: messageId)
                if self.selectedThreadId == threadId {
                    self.selectedThread = updated
                }
                await self.refreshList()
            } catch {
                self.alertMessage = error.localizedDescription
            }
        }
    }

    func editQueuedMessage(_ message: QueuedMessage) {
        guard let api, let thread = selectedThread, selectedThreadId == thread.id,
              !thread.readOnly, !thread.isArchived else { return }
        let threadId = thread.id
        let original = currentDraftPayload(for: thread)
        let generation = loadedEditorDraftGeneration ?? 0
        Task {
            let updated: ThreadItem?
            do {
                updated = try await api.dequeueMessage(id: threadId, messageId: message.id)
            } catch {
                // Dequeue may have committed before the follow-up detail request failed.
                self.alertMessage = error.localizedDescription
                updated = try? await api.getThread(id: threadId)
                if updated?.queuedMessages?.contains(where: { $0.id == message.id }) == true { return }
            }
            let selected = self.selectedThreadId == threadId && self.selectedThread?.id == threadId
            let edit = self.activeDraftEdits[threadId]
            let conflict = self.conflictedDraftEdits[threadId]
            var draft = selected ? self.currentDraftPayload(for: thread) : edit?.draft ?? updated?.draft ?? original
            if !selected, let conflict {
                draft.prompt = conflict.prompt
                draft.attachments = conflict.attachments
            }
            if draft.prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                draft.prompt = message.prompt
            } else if !message.prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                draft.prompt = message.prompt + "\n\n" + draft.prompt
            }
            let attachments = (message.attachments ?? []) + (draft.attachments ?? [])
            draft.attachments = attachments.isEmpty ? nil : attachments
            if updated == nil || conflict != nil {
                // Keep unconfirmed input local until the user edits or sends it.
                self.conflictedDraftEdits[threadId] = (draft.prompt, attachments, conflict?.generation ?? generation)
            } else if !selected {
                self.activeDraftEdits[threadId] = (draft, edit?.generation ?? generation)
            }
            if selected {
                self.draftPrompt = draft.prompt
                self.draftAttachments = attachments
                self.saveState = .unsaved
                if let updated {
                    self.selectedThread = updated
                    if conflict == nil { self.scheduleDraftSave() }
                }
                self.focusPromptTrigger += 1
            }
            await self.refreshList()
        }
    }

    func sendNextQueued() {
        guard let api, let thread = selectedThread, selectedThreadId == thread.id,
              !thread.readOnly, !thread.isArchived, !isSending, !thread.status.isActive,
              !(thread.queuedMessages?.isEmpty ?? true), !activeEditorProvider.isDisabled,
              editorLowQuota != 0 else { return }
        isSending = true
        let threadId = thread.id
        Task {
            defer { self.isSending = false }
            if !self.didLoadQuota { await self.loadQuota() }
            if self.pendingSave?.id == threadId || self.inFlightSave != nil {
                guard await self.flushPendingSave() else {
                    self.alertMessage = UIString.storeSettingsSaveFailed.text(UILanguage.stored())
                    return
                }
            }
            do {
                let started = try await api.sendQueued(id: threadId)
                _ = self.completionTracker.ingestThread(started)
                guard self.selectedThreadId == threadId else {
                    await self.refreshList()
                    return
                }
                self.selectedThread = started
                self.loadedEditorTurnCount = started.turns.count
                self.startDetailPolling(for: threadId)
                self.requestListRefresh()
            } catch {
                self.alertMessage = error.localizedDescription
                if let latest = try? await api.getThread(id: threadId), self.selectedThreadId == threadId {
                    self.selectedThread = latest
                }
                await self.refreshList()
            }
        }
    }

    func retryComputerUse(turnId: String) {
        guard let api, let thread = selectedThread, selectedThreadId == thread.id,
              !thread.readOnly, !thread.isArchived, !isSending, thread.status == .error,
              thread.turns.last?.id == turnId, lowQuota(for: thread.provider, model: thread.model) != 0 else { return }
        isSending = true
        let threadId = thread.id
        Task {
            defer { self.isSending = false }
            if !self.didLoadQuota { await self.loadQuota() }
            do {
                let updated = try await api.retryComputerUse(id: threadId, turnId: turnId)
                _ = self.completionTracker.ingestThread(updated)
                if self.selectedThreadId == threadId {
                    self.selectedThread = updated
                    self.loadedEditorTurnCount = updated.turns.count
                    self.startDetailPolling(for: threadId)
                }
                self.requestListRefresh()
            } catch {
                self.alertMessage = error.localizedDescription
                if let latest = try? await api.getThread(id: threadId), self.selectedThreadId == threadId {
                    self.selectedThread = latest
                }
                await self.refreshList()
            }
        }
    }

    var manualResumeThreads: [ThreadItem] {
        threads.compactMap { item in
            let effective = (selectedThread?.id == item.id ? selectedThread : nil) ?? item
            return effective.needsManualCrashResume ? effective : nil
        }
    }

    func resumeInterruptedThread(threadId: String, turnId: String) {
        guard let api, !isSending,
              ((selectedThread?.id == threadId ? selectedThread : nil) ?? threads.first { $0.id == threadId })?.crashRecovery?.isApprovalOutcomeUnknown != true else { return }
        isSending = true
        Task {
            defer { self.isSending = false }
            if !self.didLoadQuota { await self.loadQuota() }
            do {
                let updated = try await api.resumeInterrupted(id: threadId, turnId: turnId)
                _ = self.completionTracker.ingestThread(updated)
                if self.selectedThreadId == threadId {
                    self.selectedThread = updated
                    self.loadedEditorTurnCount = updated.turns.count
                    self.startDetailPolling(for: threadId)
                }
                self.requestListRefresh()
            } catch {
                self.alertMessage = error.localizedDescription
                if let latest = try? await api.getThread(id: threadId), self.selectedThreadId == threadId {
                    self.selectedThread = latest
                }
                await self.refreshList()
            }
        }
    }

    func resumeAllInterruptedThreads() {
        guard let api, !isSending else { return }
        let targets = manualResumeThreads.compactMap { thread -> (String, String)? in
            guard !thread.provider.isDisabled,
                  thread.crashRecovery?.isApprovalOutcomeUnknown != true,
                  lowQuota(for: thread.provider, model: thread.model) != 0,
                  let turnId = thread.crashRecovery?.interruptedTurnId else { return nil }
            return (thread.id, turnId)
        }
        guard !targets.isEmpty else { return }
        isSending = true
        Task {
            defer { self.isSending = false }
            if !self.didLoadQuota { await self.loadQuota() }
            var firstError: String?
            for (threadId, turnId) in targets {
                do {
                    let updated = try await api.resumeInterrupted(id: threadId, turnId: turnId)
                    _ = self.completionTracker.ingestThread(updated)
                    if self.selectedThreadId == threadId {
                        self.selectedThread = updated
                        self.loadedEditorTurnCount = updated.turns.count
                        self.startDetailPolling(for: threadId)
                    }
                } catch {
                    if firstError == nil {
                        firstError = error.localizedDescription
                    }
                }
            }
            if let firstError {
                self.alertMessage = firstError
            }
            await self.refreshList()
        }
    }

    func dismissCrashRecovery(threadId: String) {
        guard let api,
              ((selectedThread?.id == threadId ? selectedThread : nil) ?? threads.first { $0.id == threadId })?.crashRecovery?.isApprovalOutcomeUnknown != true else { return }
        Task {
            do {
                let updated = try await api.dismissCrashRecovery(id: threadId)
                if self.selectedThreadId == threadId {
                    self.selectedThread = updated
                }
                await self.refreshList()
            } catch {
                self.alertMessage = error.localizedDescription
                await self.refreshList()
            }
        }
    }

    func reviewApprovalRecovery(threadId: String) {
        guard let api, !isSending, let thread = selectedThread, thread.id == threadId,
              thread.crashRecovery?.isApprovalOutcomeUnknown == true else { return }
        isSending = true
        Task {
            defer { self.isSending = false }
            do {
                let recovery = try await api.fetchApprovalRecovery(id: threadId)
                for request in recovery.requests {
                    let alert = NSAlert()
                    alert.window.appearance = NSApp.keyWindow?.appearance ?? NSApp.mainWindow?.appearance
                    let language = UILanguage.stored()
                    alert.messageText = UIString.approvalConfirmTitle.text(language)
                    let stateKey: UIString = switch request.state {
                    case "judging": .approvalOutcomeJudging
                    case "resolving": .approvalOutcomeResolving
                    case "response_sent": .approvalOutcomeSent
                    default: .approvalOutcomeUnknown
                    }
                    let state = stateKey.text(language)
                    alert.informativeText = UIString.approvalConfirmMessage.text(language) + "\n\n" + request.requestId + "\n" + state
                    let operation = thread.approvalRecoveryOperation(requestId: request.requestId)
                        ?? UIString.approvalOperationUnavailable.text(language)
                    let details = NSHostingView(rootView:
                        PermissionMessageView(text: operation, pointSize: 13)
                            .frame(width: 380, height: 80)
                            .padding(8)
                            .background(.quaternary, in: RoundedRectangle(cornerRadius: 6))
                    )
                    details.setFrameSize(details.fittingSize)
                    alert.accessoryView = details
                    alert.addButton(withTitle: UIString.cancel.text(language))
                    alert.addButton(withTitle: UIString.approvalConfirmAction.text(language))
                    guard alert.runModal() == .alertSecondButtonReturn else { break }
                    try await api.resolveApprovalOutcome(id: threadId, runId: recovery.runId, requestId: request.requestId, generation: request.generation)
                }
                if selectedThreadId == threadId { selectedThread = try await api.getThread(id: threadId) }
                await refreshList()
            } catch {
                alertMessage = error.localizedDescription
                await refreshList()
            }
        }
    }

    func steerQueuedMessage(_ message: QueuedMessage) {
        guard let api, let thread = selectedThread, selectedThreadId == thread.id,
              !thread.readOnly, !thread.isArchived, thread.allowsQueuedSteer,
              !thread.provider.isDisabled, editorLowQuota != 0 else { return }
        let isSteeringThread = (thread.queuedMessages ?? []).contains { steeringMessageIds.contains($0.id) }
        guard !isSteeringThread else { return }
        let threadId = thread.id
        steeringMessageIds.insert(message.id)
        Task {
            defer { self.steeringMessageIds.remove(message.id) }
            do {
                let updated = try await api.steerQueued(id: threadId, messageId: message.id)
                _ = self.completionTracker.ingestThread(updated)
                guard self.selectedThreadId == threadId else {
                    await self.refreshList()
                    return
                }
                self.selectedThread = updated
                self.loadedEditorTurnCount = updated.turns.count
                self.startDetailPolling(for: threadId)
                self.requestListRefresh()
            } catch {
                self.alertMessage = error.localizedDescription
                if let latest = try? await api.getThread(id: threadId), self.selectedThreadId == threadId {
                    self.selectedThread = latest
                }
                await self.refreshList()
            }
        }
    }

    func stopCurrentThread() {
        if let control = selectedLiveControl, let live = control.session {
            if let op = LiveOperation(live, action: .stop) { performLive(op, control: control) }
            return
        }
        guard let thread = selectedThread, selectedThreadId == thread.id, !thread.readOnly, thread.canStop != false else { return }
        Task { await stopThread(id: thread.id) }
    }

    /// Stop the specified thread even when it isn't selected.
    /// Use this for background work such as writing a handoff note.
    func stopThread(id: String) async {
        guard let api else { return }
        do {
            let thread = selectedThread?.id == id ? selectedThread : threads.first(where: { $0.id == id })
            guard thread?.canStop != false else { return }
            let turnId = thread?.turns.last?.id ?? thread?.currentTurnId
            _ = try await api.stopThread(id: id, turnId: daemonConnected ? turnId : nil)
            if let updated = try? await api.getThread(id: id), selectedThread?.id == id {
                selectedThread = updated
            }
            await refreshList()
        } catch {
            alertMessage = error.localizedDescription
        }
    }

    func renameThread(id: String, title: String) async -> String? {
        let normalized = ThreadItem.normalizeTitle(title)
        guard !normalized.isEmpty else {
            return UIString.storeEnterSessionName.text(UILanguage.stored())
        }
        guard let api else {
            if selectedThread?.id == id {
                selectedThread?.title = normalized
            }
            if let index = threads.firstIndex(where: { $0.id == id }) {
                threads[index].title = normalized
            }
            return nil
        }
        if pendingSave?.id == id || inFlightSave != nil {
            guard await flushPendingSave() else {
                return UIString.storeSaveDraftFailed.text(UILanguage.stored())
            }
        }
        do {
            let updated = try await api.setTitle(id: id, title: normalized)
            if selectedThread?.id == id {
                selectedThread = updated
            }
            if let index = threads.firstIndex(where: { $0.id == id }) {
                threads[index] = updated
            }
            await refreshList()
            return nil
        } catch {
            return error.localizedDescription
        }
    }

    func setPermissionMode(_ mode: PermissionMode) {
        guard let thread = selectedThread, !thread.readOnly, !thread.status.isActive else { return }
        let normalizedMode = PermissionMode.displayed(stored: mode, provider: draftProvider)
        recordLastModelSettings(
            provider: draftProvider,
            model: draftModel,
            effort: draftEffort,
            fast: draftFast,
            permissionMode: normalizedMode
        )
        guard let api else {
            selectedThread?.permissionMode = normalizedMode
            return
        }
        let id = thread.id
        Task {
            if self.pendingSave?.id == id || self.inFlightSave != nil {
                guard await self.flushPendingSave() else { return }
            }
            do {
                let updated = try await api.setPermissionMode(id: id, mode: normalizedMode)
                if self.selectedThread?.id == id {
                    self.selectedThread = updated
                }
                await self.refreshList()
            } catch {
                self.alertMessage = error.localizedDescription
            }
        }
    }

    func canAnswer(_ request: PendingPermissionRequest) -> Bool {
        guard request.canAnswer, !answeringRequestIds.contains(request.id),
              let listed = threads.first(where: { $0.id == request.threadId }),
              listed.status == .waitingPermission, !listed.readOnly, !listed.isArchived,
              listed.canAnswerPermission != false,
              listed.currentTurnId == nil || listed.currentTurnId == request.turnId else { return false }
        if selectedThreadId == request.threadId, selectedThread?.id == request.threadId,
           detailError == nil, selectedThread?.updatedAt == listed.updatedAt {
            return inlinePermissionRequests.contains(request)
        }
        return visiblePermissionPopups.contains(request)
    }

    func answerPermission(_ request: PendingPermissionRequest, optionId: String) {
        guard let api, canAnswer(request), request.options.contains(where: { $0.optionId == optionId }) else { return }
        answeringRequestIds.insert(request.id)
        Task {
            defer { self.answeringRequestIds.remove(request.id) }
            var unresolvedConflict = false
            do {
                _ = try await api.answerPermission(
                    id: request.threadId, turnId: request.turnId, requestId: request.requestId, optionId: optionId
                )
            } catch let error as APIError where error.isConflict {
                // Another client may have answered. Never replay an approval.
                unresolvedConflict = true
            } catch {
                self.alertMessage = error.localizedDescription
            }
            let id = request.threadId
            let revision = self.threads.first(where: { $0.id == id })?.updatedAt
            let detail = try? await api.getThread(id: id)
            if let updated = detail, self.threads.first(where: { $0.id == id })?.updatedAt == revision {
                if self.selectedThreadId == id {
                    self.selectedThread = updated
                }
                if let index = self.threads.firstIndex(where: { $0.id == id }) {
                    self.threads[index] = updated
                }
                self.updateCachedPermissions(for: updated)
            }
            // A resolved detail is evidence even if polling prevented installing it.
            if unresolvedConflict, let detail {
                unresolvedConflict = extractPendingPermissionRequests(from: detail).contains { $0.id == request.id }
            }
            await self.refreshList(waitForFollowUp: unresolvedConflict)
            guard unresolvedConflict else { return }
            // Polling can transfer the refresh between detail and popup loads in either direction.
            var attemptedPopupFallback = false
            while self.alertMessage == nil {
                if let listed = self.threads.first(where: { $0.id == id }) {
                    guard listed.status == .waitingPermission,
                          listed.currentTurnId == nil || listed.currentTurnId == request.turnId else { return }
                    if let cached = self.cachedPermissionRequestsByThreadId[id],
                       cached.updatedAt == listed.updatedAt,
                       !cached.requests.contains(where: { $0.id == request.id }) { return }
                }
                let generation = self.selectionGeneration
                if let stale = self.detailLoads[id], stale != generation,
                   self.permissionFetches[id] == nil, !attemptedPopupFallback {
                    attemptedPopupFallback = true
                    self.fetchMissingPermissionPopup(for: id)
                }
                if self.detailLoads[id] == generation {
                    await withCheckedContinuation { self.detailLoadWaiters[id, default: []].append($0) }
                } else if let fetch = self.permissionFetches[id] {
                    await fetch.value
                } else {
                    break
                }
            }
            guard self.alertMessage == nil else { return }
            self.alertMessage = UIString.permissionAnswerConflict.text(.stored())
        }
    }

    func dismissPermissionPopup(id: String) {
        dismissedPermissionPopupIds.insert(id)
    }

    private func updateCachedPermissions(for detail: ThreadItem) {
        permissionFetches.removeValue(forKey: detail.id)?.cancel()
        let requests = extractPendingPermissionRequests(from: detail)
        if requests.isEmpty {
            cachedPermissionRequestsByThreadId.removeValue(forKey: detail.id)
        } else {
            cachedPermissionRequestsByThreadId[detail.id] = (updatedAt: detail.updatedAt, requests: requests)
        }
        rebuildPendingPermissionPopups()
    }

    private func syncPendingPermissionPopups(from list: [ThreadItem], deferring selectedId: String?) {
        let waitingThreads = list.filter { $0.status == .waitingPermission && !$0.readOnly && !$0.isArchived }
        let waitingIds = Set(waitingThreads.map(\.id))
        for id in permissionFetches.keys where !waitingIds.contains(id) {
            permissionFetches.removeValue(forKey: id)?.cancel()
        }
        cachedPermissionRequestsByThreadId = cachedPermissionRequestsByThreadId.filter { waitingIds.contains($0.key) }

        for item in waitingThreads {
            if let current = selectedThread, current.id == item.id, current.updatedAt == item.updatedAt,
               current.status == .waitingPermission, detailError == nil {
                permissionFetches.removeValue(forKey: item.id)?.cancel()
                cachedPermissionRequestsByThreadId[item.id] = (current.updatedAt, extractPendingPermissionRequests(from: current))
            } else if cachedPermissionRequestsByThreadId[item.id]?.updatedAt != item.updatedAt {
                cachedPermissionRequestsByThreadId[item.id] = nil
                if item.id == selectedId || detailLoads[item.id] == selectionGeneration {
                    permissionFetches.removeValue(forKey: item.id)?.cancel()
                } else {
                    fetchPendingPermissionsIfNeeded(for: item.id)
                }
            }
        }
        rebuildPendingPermissionPopups()
    }

    // Detail loading may fail, be skipped, or lose its selection while suspended.
    private func fetchMissingPermissionPopup(for id: String) {
        guard let listed = threads.first(where: { $0.id == id }),
              listed.status == .waitingPermission, !listed.readOnly, !listed.isArchived,
              cachedPermissionRequestsByThreadId[id]?.updatedAt != listed.updatedAt else { return }
        fetchPendingPermissionsIfNeeded(for: id)
    }

    private func fetchPendingPermissionsIfNeeded(for threadId: String) {
        guard let api, permissionFetches[threadId] == nil else { return }
        permissionFetches[threadId] = Task { [weak self] in
            let detail = try? await api.getThread(id: threadId)
            // A newer detail or a transition out of waiting invalidates this fetch, even across turns.
            guard let self, !Task.isCancelled else { return }
            self.permissionFetches[threadId] = nil
            guard let detail, detail.id == threadId,
                  let listed = self.threads.first(where: { $0.id == threadId }),
                  listed.updatedAt == detail.updatedAt, listed.status == .waitingPermission,
                  !listed.readOnly, !listed.isArchived else { return }
            self.updateCachedPermissions(for: detail)
        }
    }

    private func rebuildPendingPermissionPopups() {
        var collected: [PendingPermissionRequest] = []
        for thread in threads where thread.status == .waitingPermission && !thread.readOnly && !thread.isArchived {
            if let cached = cachedPermissionRequestsByThreadId[thread.id], cached.updatedAt == thread.updatedAt {
                collected.append(contentsOf: cached.requests)
            }
        }
        pendingPermissionPopups = collected
        let activeKeys = Set(collected.map(\.id))
        dismissedPermissionPopupIds = dismissedPermissionPopupIds.filter { key in
            activeKeys.contains(key) || permissionFetches.keys.contains { key.hasPrefix($0 + "::") }
        }
    }

    func canArchive(_ target: ThreadItem) -> Bool {
        !target.readOnly && !target.status.isActive && !target.isArchived
            && !(isSending && selectedThreadId == target.id)
    }

    private func groupArchiveAction(cwd: String) -> PendingConfirmation? {
        guard let group = groupedThreads(query: "").first(where: { $0.id == cwd }) else { return nil }
        let local = group.threads.filter { !$0.readOnly }
        guard !local.isEmpty, local.allSatisfy({ canArchive($0) }) else { return nil }
        return .archiveGroup(cwd: cwd, project: group.project, ids: local.map(\.id).sorted())
    }

    func requestArchiveGroup(_ group: ProjectGroup) {
        guard let action = groupArchiveAction(cwd: group.id) else {
            alertMessage = UIString.archiveGroupBusy.text(UILanguage.stored())
            return
        }
        pendingConfirmation = action
    }

    func archiveThread(_ target: ThreadItem, confirmed: Bool = false) {
        guard canArchive(target) else { return }
        if !confirmed && pinnedThreadIds.contains(target.id) {
            pendingConfirmation = .archivePinnedThread(target)
            return
        }
        archiveSessions([target.id])
    }

    private func archiveSessions(_ ids: [String], groupCwd: String? = nil, project: ProjectItem? = nil) {
        guard let api else { return }
        let targets = Set(ids)
        let flatIds = groupedThreads.flatMap { $0.threads.map(\.id) }
        let nextId = selectedThreadId.flatMap { id -> String? in
            guard targets.contains(id), let index = flatIds.firstIndex(of: id) else { return nil }
            return flatIds[index...].first { !targets.contains($0) }
                ?? flatIds[..<index].last { !targets.contains($0) }
        }
        Task {
            var deselected = false
            do {
                for id in ids {
                    if pendingSave?.id == id || inFlightSave != nil {
                        guard await flushPendingSave() else {
                            throw APIError.invalidResponse(UIString.storeArchiveCanceled.text(UILanguage.stored()))
                        }
                    }
                    try await api.requestThreadArchive(id: id)
                    if selectedThreadId == id {
                        detailPollingTask?.cancel()
                        selectedThreadId = nil
                        selectedThread = nil
                        detailFailure = nil
                        loadedEditorThreadId = nil
                        loadedEditorTurnCount = -1
                        deselected = true
                    }
                }
                if let project {
                    try await api.deleteProject(id: project.id)
                    await loadProjects()
                }
                if let groupCwd, isProjectPinned(groupCwd) { toggleProjectPin(groupId: groupCwd) }
            } catch {
                alertMessage = error.localizedDescription
            }
            await refreshList()
            if deselected, selectedThreadId == nil, let nextId, threads.contains(where: { $0.id == nextId && !$0.isArchived }) {
                selectThread(nextId, focusPrompt: false)
            }
        }
    }

    func unarchiveThread(_ target: ThreadItem) {
        guard let api, !target.readOnly else { return }
        Task {
            do {
                let restored = try await api.unarchiveThread(id: target.id)
                await self.refreshList()
                if self.selectedThreadId == target.id {
                    self.selectedThread = restored
                    self.syncEditor(from: restored)
                } else {
                    self.selectThread(restored.id, focusPrompt: false)
                }
            } catch {
                self.alertMessage = error.localizedDescription
            }
        }
    }

    func deleteThread(_ target: ThreadItem) {
        guard let api, !target.readOnly else { return }
        let flatIds = groupedThreads.flatMap { $0.threads.map(\.id) }
        var nextId: String?
        if selectedThreadId == target.id, let idx = flatIds.firstIndex(of: target.id) {
            if idx + 1 < flatIds.count {
                nextId = flatIds[idx + 1]
            } else if idx > 0 {
                nextId = flatIds[idx - 1]
            }
        }
        if pendingSave?.id == target.id {
            saveTask?.cancel()
            pendingSave = nil
        }

        Task {
            do {
                try await api.deleteThread(id: target.id)
                if self.savedDraftIDs.remove(target.id) != nil {
                    self.defaults.set(self.savedDraftIDs.sorted(), forKey: Self.savedDraftIDsDefaultsKey)
                }
                if self.readTurnCounts?.removeValue(forKey: target.id) != nil {
                    self.defaults.set(self.readTurnCounts, forKey: Self.readTurnCountsDefaultsKey)
                }
                if self.pinnedThreadIds.contains(target.id) {
                    self.saveThreadPins(self.pinnedThreadIds.filter { $0 != target.id })
                }
                self.activeDraftEdits[target.id] = nil
                self.conflictedDraftEdits[target.id] = nil
                let wasSelected = (self.selectedThreadId == target.id)
                if wasSelected {
                    self.detailPollingTask?.cancel()
                    self.selectedThreadId = nil
                    self.selectedThread = nil
                    self.detailFailure = nil
                    self.loadedEditorThreadId = nil
                    self.loadedEditorTurnCount = -1
                }
                await self.refreshList()
                if wasSelected, let nextId, self.threads.contains(where: { $0.id == nextId }) {
                    self.selectThread(nextId, focusPrompt: false)
                }
            } catch {
                self.alertMessage = error.localizedDescription
            }
        }
    }

    func chooseWorkingDirectory() {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.allowsMultipleSelection = false
        panel.prompt = UIString.storeSelect.text(UILanguage.stored())
        let trimmed = draftCwd.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty, FileManager.default.fileExists(atPath: trimmed) {
            panel.directoryURL = URL(fileURLWithPath: trimmed)
        }
        if panel.runModal() == .OK, let url = panel.url {
            draftCwd = url.path
            scheduleDraftSave()
        }
    }

    func revealInFinder(_ path: String) {
        let url = URL(fileURLWithPath: path)
        NSWorkspace.shared.activateFileViewerSelecting([url])
    }

    private func currentDraftPayload(for thread: ThreadItem) -> DraftPayload {
        let provider = draftProvider
        let rawModel = draftModel.trimmingCharacters(in: .whitespacesAndNewlines)
        let attachments = draftAttachments.isEmpty ? nil : draftAttachments
        let (model, effort) = modelCatalog.wireSettings(for: provider, model: rawModel, effort: draftEffort)
        return DraftPayload(
            prompt: draftPrompt,
            provider: provider,
            model: model,
            effort: effort,
            fast: provider == .codex && draftFast,
            attachments: attachments
        )
    }

    func restoredEffort(_ saved: EffortLevel?, caps: ProviderUICapabilities, useDefault: Bool) -> EffortLevel? {
        guard caps.hasEffortMetadata else { return saved }
        if let saved {
            return caps.availableEfforts.contains(saved) ? saved : caps.defaultEffort
        }
        if !caps.allowsUnspecifiedEffort { return caps.defaultEffort }
        if let last = lastModelSettings, last.provider == draftProvider, last.model == draftModel,
           last.hasExplicitEffort && last.effort == nil {
            return nil
        }
        return useDefault ? caps.defaultEffort : nil
    }

    private func syncEditor(from thread: ThreadItem) {
        isSyncingEditor = true
        defer { isSyncingEditor = false }
        let draft = thread.draft ?? DraftPayload(
            prompt: "",
            provider: thread.provider,
            model: thread.model,
            effort: thread.effort,
            fast: thread.fast
        )
        let conflict = conflictedDraftEdits[thread.id]
        let activeEdits = activeDraftEdits[thread.id]
        let content = activeEdits?.draft ?? draft
        draftPrompt = conflict?.prompt ?? content.prompt
        draftAttachments = conflict?.attachments ?? content.attachments ?? []
        draftProvider = draft.provider
        let options = modelCatalog.options(for: draft.provider)
        let parts = draft.provider.embedsEffortInModel
            ? decomposeModelVariant(modelId: draft.model, options: options)
            : (baseId: draft.model ?? "", effort: draft.effort)
        draftModel = parts.baseId.isEmpty ? preferredModelId(for: draft.provider) : parts.baseId
        let caps = providerUICapabilities(for: draft.provider, selectedModelOrBase: draftModel, catalog: modelCatalog)
        let hasVariantID = draft.provider.embedsEffortInModel && !parts.baseId.isEmpty
        draftEffort = restoredEffort(parts.effort, caps: caps, useDefault: thread.turns.isEmpty && !hasVariantID)
        draftFast = draft.provider == .codex ? (draft.fast ?? thread.fast ?? false) : false
        draftCwd = thread.cwd
        saveState = conflict == nil && activeEdits == nil ? .saved : .unsaved
        loadedEditorThreadId = thread.id
        loadedEditorTurnCount = thread.turns.count
        loadedEditorDraftGeneration = conflict?.generation ?? activeEdits?.generation ?? thread.draftGeneration
        let skillProvider = activeEditorProvider
        loadSkills(provider: skillProvider, cwd: thread.cwd, additionalDirs: thread.additionalDirs ?? [])
    }

    func applyLastModelSettingsIfEmptyDraft(_ thread: ThreadItem) {
        guard thread.isEmptyDraft, !isSavedDraft(thread.id), let last = lastModelSettings else { return }
        var resolved = resolveNewSessionSettings(
            last: last,
            catalog: modelCatalog,
            recentModels: { self.recentModels(for: $0) },
            defaultPermissionModes: defaultPermissionModes,
            providers: sessionProviders
        )
        if draftProvider == resolved.provider && draftModel == resolved.editorModel {
            resolved.editorEffort = draftEffort
        }
        let draftChanged = draftProvider != resolved.provider
            || draftModel != resolved.editorModel
            || draftEffort != resolved.editorEffort
            || draftFast != resolved.fast
        let expectedAfterSwitch = PermissionMode.translatedForProviderSwitch(
            stored: thread.permissionMode,
            from: thread.provider,
            to: resolved.provider,
            defaults: defaultPermissionModes
        )
        let permissionChanged = expectedAfterSwitch != resolved.permissionMode
        guard draftChanged || permissionChanged else { return }
        if draftChanged {
            isSyncingEditor = true
            draftProvider = resolved.provider
            draftModel = resolved.editorModel
            draftEffort = resolved.editorEffort
            draftFast = resolved.fast
            isSyncingEditor = false
            loadSkillsForCurrentEditor()
            scheduleDraftSave(immediate: true)
        }
        if permissionChanged {
            if selectedThread?.id == thread.id {
                selectedThread?.permissionMode = resolved.permissionMode
            }
            if let api {
                let threadId = thread.id
                let targetMode = resolved.permissionMode
                Task {
                    if self.pendingSave?.id == threadId || self.inFlightSave != nil {
                        guard await self.flushPendingSave() else { return }
                    }
                    guard self.selectedThreadId == threadId,
                          self.selectedThread?.isEmptyDraft == true else {
                        return
                    }
                    if let updated = try? await api.setPermissionMode(id: threadId, mode: targetMode) {
                        if self.selectedThread?.id == threadId {
                            self.selectedThread = updated
                        }
                        await self.refreshList()
                    }
                }
            }
        }
    }

    private func startChangeListener(_ client: APIClient) {
        changeTask?.cancel()
        changeTask = Task {
            do {
                for try await _ in try await client.changes() {
                    guard !Task.isCancelled, self.api === client else { return }
                    // The first notice and periodic heartbeats are full invalidations.
                    await refreshList()
                }
            } catch {
                // A terminal error and a clean EOF both end this subscription.
            }
            if !Task.isCancelled && self.daemonConnected && self.api === client {
                // A lost response is never replayed. Reconnect starts with a fresh snapshot.
                self.pendingSave = nil
                await client.close()
                guard self.api === client else { return }
                self.api = nil
                self.daemonConnected = false
                self.fatalError = UIString.storeDaemonLost.text(UILanguage.stored())
            }
        }
    }

    private func startListPolling() {
        listPollingTask?.cancel()
        listPollingTask = Task {
            while !Task.isCancelled {
                let hasActive = self.threads.contains { $0.status.isActive && !$0.readOnly }
                try? await Task.sleep(for: listPollInterval(hasActiveThread: hasActive))
                if Task.isCancelled { break }
                await refreshList()
            }
        }
    }

    // A detail read is addressed by ID only. The list may change while that read is in flight.
    private func sharedSelectionMatches(_ id: String, detail: ThreadItem? = nil) -> Bool {
        guard let ref = sessionVisits.expectedRef(for: id) else { return true }
        guard ref.canOpen(in: threads), detail.map(ref.matches) != false else {
            detailFailure = .unresolvedHandoff
            return false
        }
        return true
    }

    func loadEarlierTurns() async {
        guard let api, let current = selectedThread, current.hasEarlierTurns,
              current.id == selectedThreadId, !loadingHistory, sharedSelectionMatches(current.id, detail: current) else { return }
        let generation = selectionGeneration
        loadingHistory = true
        defer { loadingHistory = false }
        do {
            let full = try await api.getThread(id: current.id)
            guard generation == selectionGeneration, selectedThreadId == current.id,
                  var latest = selectedThread, latest.id == current.id, latest.hasEarlierTurns,
                  sharedSelectionMatches(current.id, detail: full),
                  latest.ref == current.ref, full.ref == current.ref, full.id == current.id,
                  let first = latest.turns.first,
                  let boundary = full.turns.firstIndex(where: { $0.id == first.id }) else { return }
            // Keep live output and draft changes received during the read.
            latest.turns.insert(contentsOf: full.turns[..<boundary], at: 0)
            latest.finishedTurnCount = nil
            expandedHistory.insert(current.id)
            loadedEditorTurnCount = latest.turns.count
            selectedThread = latest
        } catch {
            if generation == selectionGeneration, selectedThreadId == current.id, sharedSelectionMatches(current.id) {
                alertMessage = error.localizedDescription
            }
        }
    }

    private func startDetailPolling(for id: String) {
        detailPollingTask?.cancel()
        guard api != nil else { return }
        detailPollingTask = Task {
            // Each caller has just loaded the selected session.
            while !Task.isCancelled && self.selectedThreadId == id {
                let isActive = self.selectedThread?.status.isActive == true
                try? await Task.sleep(for: .seconds(isActive ? 1 : 2))
                if Task.isCancelled || self.selectedThreadId != id { break }
                guard self.selectedThread?.status.isActive == true || self.connectionNotice != nil else { continue }
                await self.refreshSelectedDetail(id: id)
            }
        }
    }

    private func finishDetailLoad(id: String, generation: Int) {
        guard detailLoads[id] == generation else { return }
        detailLoads[id] = nil
        fetchMissingPermissionPopup(for: id)
        for waiter in detailLoadWaiters.removeValue(forKey: id) ?? [] { waiter.resume() }
    }

    private func loadSelectedDetail(_ api: APIClient, id: String, recent: Bool, generation: Int) async throws -> ThreadItem {
        // A list refresh can overtake this read. Accept a matching response,
        // otherwise read again against the new revision before presenting it.
        while true {
            let before = threads.first { $0.id == id }
            let detail = try await api.getThread(id: id, turnLimit: recent ? Self.recentTurnLimit : nil)
            guard !Task.isCancelled, generation == selectionGeneration,
                  let listed = threads.first(where: { $0.id == id }),
                  listed.updatedAt != before?.updatedAt || listed.status != before?.status,
                  listed.updatedAt != detail.updatedAt || listed.status != detail.status else { return detail }
        }
    }

    func refreshSelectedDetail(id: String) async {
        let generation = selectionGeneration
        guard detailLoads[id] != generation else { return }
        detailLoads[id] = generation
        defer { finishDetailLoad(id: id, generation: generation) }
        guard let api, selectedThreadId == id, outgoingDraft?.id != id,
              sharedSelectionMatches(id) else { return }
        let revision = detailRevision
        do {
            let recent = selectedThread?.hasEarlierTurns == true
            let expanded = !recent && (selectedThread?.turns.count ?? 0) >= Self.recentTurnLimit
            var updated = try await loadSelectedDetail(api, id: id, recent: recent || expanded, generation: generation)
            guard !Task.isCancelled, selectedThreadId == id, selectionGeneration == generation,
                  detailRevision == revision, updated.id == id, sharedSelectionMatches(id, detail: updated) else { return }
            if expanded, updated.hasEarlierTurns, let previous = selectedThread,
               !updated.restoreExpandedHistory(from: previous) {
                updated = try await loadSelectedDetail(api, id: id, recent: false, generation: generation)
                guard !Task.isCancelled, selectedThreadId == id, selectionGeneration == generation,
                      detailRevision == revision, updated.id == id, sharedSelectionMatches(id, detail: updated) else { return }
            }
            detailFailure = nil
            selectedThread = updated
            pollFailures.recordSuccess()
            connectionNotice = nil
            if !updated.readOnly, let index = threads.firstIndex(where: { $0.id == updated.id }) {
                threads[index] = updated
            }
            updateCachedPermissions(for: updated)
            if let finished = completionTracker.ingestThread(updated) {
                notifyThreadStatus(finished)
            }
            if loadedEditorThreadId == updated.id {
                let draftChanged = daemonConnected && updated.draftGeneration != loadedEditorDraftGeneration
                    && (updated.draftGeneration == nil || updated.draftGeneration != locallySavedGenerations[updated.id])
                let editing = isSending || pendingSave?.id == id || inFlightSave != nil || activeDraftEdits[id] != nil || conflictedDraftEdits[id] != nil
                if draftChanged {
                    if !editing {
                        syncEditor(from: updated)
                    }
                } else if loadedEditorTurnCount != updated.turns.count {
                    if !isSending && !hasDraftContent && pendingSave == nil && inFlightSave == nil {
                        syncEditor(from: updated)
                    } else {
                        loadedEditorTurnCount = updated.turns.count
                    }
                }
            }
        } catch let APIError.responseTooLarge(threadId, message) {
            guard !Task.isCancelled, selectedThreadId == id, selectionGeneration == generation,
                  detailRevision == revision, sharedSelectionMatches(id) else { return }
            selectedThread = nil
            detailFailure = .message(String(format: UIString.storeInspectThread.text(UILanguage.stored()), message, threadId ?? id))
            detailPollingTask?.cancel()
        } catch {
            guard !Task.isCancelled, selectedThreadId == id, selectionGeneration == generation,
                  detailRevision == revision, sharedSelectionMatches(id) else { return }
            pollFailures.recordFailure()
            connectionNotice = pollFailures.noticeText
        }
    }
}
