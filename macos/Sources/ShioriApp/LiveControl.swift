import CryptoKit
import Darwin
import Foundation
import Observation
import ShioriCore

extension ThreadItem {
    // A copy can still contain an open turn or approval after the owner has
    // finished it. Only the live panel knows whether it is still active.
    var desktopStatus: SessionStatus? {
        readOnly && status.isActive ? nil : displayStatus
    }
}

struct LiveJournal {
    let ref: ThreadRef
    let file: URL

    init(root: URL, ref: ThreadRef) {
        self.ref = ref
        let key = SHA256.hash(data: Data("\(ref.machineId.utf8.count):\(ref.machineId)\(ref.threadId)".utf8))
            .map { String(format: "%02x", $0) }.joined()
        file = root.appendingPathComponent("local/live-control-\(key).json")
    }

    func load() throws -> LiveOperation? {
        do {
            let operation = try JSONDecoder().decode(LiveOperation.self, from: Data(contentsOf: file))
            guard operation.machineId == ref.machineId, operation.id == ref.threadId else {
                throw CocoaError(.fileReadCorruptFile)
            }
            return operation
        } catch CocoaError.fileReadNoSuchFile {
            return nil
        }
    }

    var draftFile: URL { file.appendingPathExtension("drafts") }

    func save(_ operation: LiveOperation) throws {
        try write(JSONEncoder().encode(operation), to: file, replacing: false)
    }

    func saveDrafts(_ drafts: [LiveOperation]) throws {
        try write(JSONEncoder().encode(drafts), to: draftFile, replacing: true)
    }

    private func write(_ data: Data, to destination: URL, replacing: Bool) throws {
        let directory = file.deletingLastPathComponent()
        let manager = FileManager.default
        try manager.createDirectory(at: directory, withIntermediateDirectories: true,
                                    attributes: [.posixPermissions: 0o700])
        let temporary = directory.appendingPathComponent(".live-\(UUID().uuidString)")
        let fd = open(temporary.path, O_WRONLY | O_CREAT | O_EXCL, 0o600)
        guard fd >= 0 else { throw CocoaError(.fileWriteUnknown) }
        defer { try? manager.removeItem(at: temporary) }
        let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        try handle.write(contentsOf: data)
        if replacing {
            try handle.close()
            guard rename(temporary.path, destination.path) == 0 else { throw CocoaError(.fileWriteUnknown) }
            return
        }
        try handle.synchronize()
        try handle.close()
        // Publish the complete file without replacing another pending operation.
        try manager.linkItem(at: temporary, to: destination)
        try syncDirectory()
    }

    private func syncDirectory() throws {
        let fd = open(file.deletingLastPathComponent().path, O_RDONLY | O_DIRECTORY)
        guard fd >= 0 else { throw CocoaError(.fileWriteUnknown) }
        defer { close(fd) }
        guard fsync(fd) == 0 else { throw CocoaError(.fileWriteUnknown) }
    }

    func clear(_ operation: LiveOperation) throws {
        guard try load() == operation else { throw CocoaError(.fileReadCorruptFile) }
        try FileManager.default.removeItem(at: file)
        try syncDirectory()
    }
}

@MainActor
@Observable
final class LiveControl {
    let journal: LiveJournal
    private(set) var session: LiveSession?
    private(set) var pending: LiveOperation?
    private(set) var busy = false
    private(set) var storageFailed = false
    private(set) var unavailable = false
    private(set) var revision = 0
    private(set) var result: LiveOutcome?
    private var resultTarget: LiveRegistration?
    // The first keystroke fixes what the user is responding to. Polling must
    // not silently retarget a queue item to a different turn or permission mode.
    private var drafts: [LiveRegistration: String] = [:]
    private var contexts: [LiveRegistration: LiveOperation] = [:]
    private var modelChoice: LastModelSettings?
    private(set) var catalog = ModelCatalog.empty
    private var catalogTarget: LiveRegistration?
    private(set) var loadingModels = false
    var knownTurnId: String?

    func display(_ replica: ThreadItem) -> ThreadItem {
        guard let session, session.online == true else { return replica }
        var thread = replica
        thread.rewindTurnId = session.rewindTurnId
        thread = liveConversation(thread, session: session)
        thread.currentTurnId = session.turnId
        thread.draftGeneration = session.draftGeneration
        thread.status = session.status.flatMap(ThreadStatus.init(rawValue:)) ?? thread.status
        thread.provider = session.provider.flatMap(ProviderKind.init(rawValue:)) ?? thread.provider
        thread.permissionMode = session.permissionMode.flatMap(PermissionMode.init(rawValue:)) ?? thread.permissionMode
        thread.crashRecovery = nil
        return thread
    }

    var canEditModel: Bool {
        !locked && session?.online == true && session?.canChangeModel == true && session?.promptAction == .send
    }

    func loadModels(_ api: APIClient) async throws {
        guard let target = session?.registration, !loadingModels, client === api else { return }
        loadingModels = true
        defer { loadingModels = false }
        let value = try await api.liveSession(journal.ref, includeModels: true)
        guard client === api, value.registration == target, session?.registration == target,
              let models = value.models else { return }
        catalogTarget = target
        catalog = models
    }

    var selectedModel: LastModelSettings? {
        guard let live = session, live.registration != nil, let provider = live.provider.flatMap(ProviderKind.init(rawValue:)) else { return nil }
        if let choice = modelChoice, choice.provider == provider, live.promptAction == .send { return choice }
        let variant = decomposeModelVariant(modelId: live.model, options: catalog.options(for: provider))
        return LastModelSettings(provider: provider, model: provider.embedsEffortInModel ? variant.baseId : live.model,
                                 effort: live.effort.flatMap(EffortLevel.init(rawValue:)) ?? variant.effort, fast: live.fast == true)
    }

    func chooseModel(_ choice: LastModelSettings, for target: LiveRegistration?) {
        guard canEditModel, let target, target == session?.registration, choice.provider.rawValue == session?.provider else { return }
        modelChoice = choice
    }

    func submission(_ live: LiveSession, text: String) -> LiveOperation? {
        guard let action = live.promptAction, let target = live.registration, !locked, !needsReview(live) else { return nil }
        if action == .send, target == session?.registration, let choice = modelChoice {
            guard choice.provider.rawValue == live.provider else { return nil }
            let wire = catalog.wireSettings(for: choice.provider, model: choice.model ?? "", effort: choice.effort)
            return LiveOperation(live, action: action, prompt: text, model: wire.model ?? "",
                                 effort: wire.effort?.rawValue ?? "", fast: choice.fast)
        }
        return LiveOperation(live, action: action, prompt: text)
    }

    private var draftsDirty = false
    private var accepted = false
    private var fetching = false
    private var client: APIClient?

    init(root: URL, ref: ThreadRef) {
        journal = LiveJournal(root: root, ref: ref)
        reloadJournal()
    }

    func reloadJournal() {
        guard !busy else { return }
        if draftsDirty {
            persistDrafts()
            guard !draftsDirty else { return }
        }
        do {
            if accepted, let pending {
                if try journal.load() == pending {
                    try journal.clear(pending)
                }
                accepted = false
            }
            do {
                let saved = try JSONDecoder().decode([LiveOperation].self, from: Data(contentsOf: journal.draftFile))
                for op in saved {
                    guard op.machineId == journal.ref.machineId, op.id == journal.ref.threadId else {
                        throw CocoaError(.fileReadCorruptFile)
                    }
                    if drafts[op.registration] == nil {
                        drafts[op.registration] = op.prompt
                        contexts[op.registration] = op
                    }
                }
            } catch CocoaError.fileReadNoSuchFile {}
            pending = try journal.load()
            storageFailed = false
            if let pending, let prompt = pending.prompt, drafts[pending.registration] == nil {
                drafts[pending.registration] = prompt
                contexts[pending.registration] = pending
            }
        } catch {
            storageFailed = true
        }
    }

    subscript(target: LiveRegistration) -> String {
        get {
            if let text = drafts[target] { return text }
            guard target.rewindTurnId != nil, target == session?.registration else { return "" }
            return session?.rewindPrompt ?? ""
        }
        set {
            drafts[target] = newValue
            if newValue.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                contexts[target] = nil
            } else if contexts[target] == nil, let session, target == session.registration {
                useCurrentContext(session)
                return
            }
            persistDrafts()
        }
    }

    func needsReview(_ live: LiveSession) -> Bool {
        guard let target = live.registration, let initial = contexts[target] else { return false }
        return LiveOperation(live, action: initial.action, prompt: initial.prompt) != initial
    }

    func useCurrentContext(_ live: LiveSession) {
        guard let target = live.registration, let action = live.promptAction,
              let initial = LiveOperation(live, action: action, prompt: drafts[target]),
              let session, LiveOperation(session, action: action, prompt: initial.prompt) == initial else { return }
        if contexts[target] != nil { modelChoice = nil }
        contexts[target] = initial
        persistDrafts()
    }

    private func persistDrafts() {
        do {
            try journal.saveDrafts(contexts.map { target, context in
                var draft = context
                draft.prompt = drafts[target]
                return draft
            })
            draftsDirty = false
        } catch {
            draftsDirty = true
            storageFailed = true
        }
    }

    var locked: Bool { busy || pending != nil || storageFailed }

    func detach() {
        client = nil
        session = nil
    }

    func observe(_ api: APIClient?) async {
        guard !Task.isCancelled else { return }
        session = nil
        client = api
        unavailable = api == nil
        guard let api else { return }
        while !Task.isCancelled, client === api {
            if !busy && !fetching {
                await refresh(api)
            }
            try? await Task.sleep(for: .seconds(fetching ? 0.2 : 2))
        }
    }

    func refresh(_ api: APIClient) async {
        guard !fetching, !busy, !Task.isCancelled else { return }
        client = api
        fetching = true
        defer { fetching = false }
        let version = revision
        let ref = journal.ref
        let knownTurnId = self.knownTurnId
        let value = try? await withThrowingTaskGroup(of: LiveSession.self) { group in
            group.addTask { try await api.liveSession(ref, knownTurnId: knownTurnId) }
            group.addTask {
                try await Task.sleep(for: .seconds(8))
                throw URLError(.timedOut)
            }
            defer { group.cancelAll() }
            return try await group.next()
        }
        guard !Task.isCancelled, !busy, version == revision, client === api else { return }
        if let registration = value?.registration, registration != resultTarget {
            result = nil
        }
        // A selection belongs only to the send context the picker displayed.
        if value?.online != true || value?.canChangeModel != true || value?.promptAction != .send ||
            value?.registration != session?.registration || value?.turnId != session?.turnId ||
            value?.draftGeneration != session?.draftGeneration || value?.permissionMode != session?.permissionMode ||
            value?.provider != session?.provider || value?.model != session?.model ||
            value?.effort != session?.effort || value?.fast != session?.fast {
            modelChoice = nil
        }
        if let target = value?.registration, target != catalogTarget, catalogTarget != nil {
            catalog = .empty
            catalogTarget = nil
        }
        session = value
        unavailable = value == nil
    }

    // Only an explicit acknowledgement for the same machine and session clears it.
    func confirmAfterReview(_ operation: LiveOperation, checked: ThreadRef) {
        guard !busy, pending == operation, journal.ref == checked else { return }
        clear(operation)
    }

    private func clear(_ operation: LiveOperation) {
        do {
            try journal.clear(operation)
            pending = nil
            accepted = false
            storageFailed = false
        } catch {
            storageFailed = true
        }
    }

    func perform(_ operation: LiveOperation, via api: APIClient, timeout: Duration = .seconds(90)) async {
        guard !locked, client === api, let session,
              LiveOperation(session, action: operation.action, prompt: operation.prompt,
                            requestId: operation.requestId, optionId: operation.optionId, targetTurnId: operation.targetTurnId,
                            model: operation.model, effort: operation.effort, fast: operation.fast) == operation,
              operation.prompt == nil || (!needsReview(session) && operation.prompt == self[operation.registration]) else { return }
        guard begin(operation) else { return }
        let response: LiveOutcome?
        do {
            response = try await withThrowingTaskGroup(of: LiveOutcome.self) { group in
                group.addTask { try await api.controlTargetSession(operation) }
                group.addTask {
                    try await Task.sleep(for: timeout)
                    throw URLError(.timedOut)
                }
                defer { group.cancelAll() }
                return try await group.next()
            }
        } catch {
            response = Self.localRejection(error)
        }
        finish(operation, response: response)
    }

    // Only explicit refusals clear the journal. A lost response is ambiguous.
    static func localRejection(_ error: Error) -> LiveOutcome? {
        guard let code = (error as? APIError)?.code else { return nil }
        let reason: String
        switch code {
        case "request_too_large", "capacity", "quota_exhausted", "unauthorized": reason = code
        case "forbidden", "read_only", "conflict", "not_found": reason = "changed"
        case "invalid_params": reason = "invalid"
        default: return nil
        }
        return LiveOutcome(outcome: "rejected", problem: reason)
    }

    func begin(_ operation: LiveOperation) -> Bool {
        guard !locked, operation.machineId == journal.ref.machineId, operation.id == journal.ref.threadId else { return false }
        result = nil
        do {
            try journal.save(operation)
        } catch {
            revision += 1
            session = nil
            storageFailed = true
            return false
        }
        pending = operation
        busy = true
        return true
    }

    func finish(_ operation: LiveOperation, response: LiveOutcome?) {
        guard busy, pending == operation else { return }
        resultTarget = operation.registration
        result = response
        if response?.outcome == "accepted" || response?.outcome == "rejected" {
            if response?.outcome == "accepted", let prompt = operation.prompt,
               self[operation.registration] == prompt {
                accepted = true
                drafts[operation.registration] = nil
                contexts[operation.registration] = nil
                persistDrafts()
            }
            if response?.outcome == "accepted", operation.action == .undoRewind {
                drafts[operation.registration] = nil
                contexts[operation.registration] = nil
                persistDrafts()
            }
            if !draftsDirty { clear(operation) }
        }
        self.session = nil
        busy = false
        revision += 1
    }
}
