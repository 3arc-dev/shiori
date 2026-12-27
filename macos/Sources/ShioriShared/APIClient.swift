import Foundation

public struct ProviderDiagnostics: Decodable, Equatable, Sendable {
    public let source: String
    public let providers: [ProviderDiagnostic]
    public let pathsError: String?
}

public struct ProviderDiagnostic: Decodable, Equatable, Identifiable, Sendable {
    public let provider: String
    public let path: String?
    public let resolvedPath: String?
    public let version: String?
    public let available: Bool
    public let error: String?

    public var id: String { provider }
    public var displayError: String? { available ? nil : (error?.isEmpty == false ? error : UIString.sharedUnavailable.text(UILanguage.stored())) }
    public var displayResolvedPath: String? {
        guard let resolvedPath, !resolvedPath.isEmpty, resolvedPath != path else { return nil }
        return resolvedPath
    }
}

public struct HistoryDelivery: Decodable, Equatable, Sendable {
    public let lastAccess: String
    public let active: UInt32
    public let batches, sentBytes, interrupted, failed: UInt64
}

public struct RemoteDevice: Decodable, Identifiable, Equatable, Sendable {
    public let id: String
    public let name: String
    public let scope: PeerScope
    public let createdAt: String
    public let lastSeenAt: String?
    public let delivery: HistoryDelivery?

    public func matchesAccessConfirmation(_ original: RemoteDevice) -> Bool {
        id == original.id && name == original.name && createdAt == original.createdAt && scope == original.scope
    }

    public init(id: String, name: String, createdAt: String, lastSeenAt: String? = nil, scope: PeerScope = .readOnly) {
        self.scope = scope
        self.id = id
        self.name = name
        self.createdAt = createdAt
        self.lastSeenAt = lastSeenAt
        self.delivery = nil
    }
}

public struct MobileNotificationsConfig: Codable, Equatable, Sendable {
    public var enabled: Bool
    public var endpoint: String
    public var includeProject: Bool

    public init(enabled: Bool = false, endpoint: String = "", includeProject: Bool = false) {
        self.enabled = enabled
        self.endpoint = endpoint
        self.includeProject = includeProject
    }
}

public struct ApprovalSettings: Codable, Equatable, Sendable {
    public struct MCPRule: Codable, Equatable, Sendable {
        public var server: String
        public var tool: String

        public init(server: String, tool: String) {
            self.server = server
            self.tool = tool
        }
    }

    public var mcp: [MCPRule]
    public var commands: [String]
    public var exactCommands: [String]?
    public var patterns: [String]?
    public var previousPatterns: [String]?

    public init(mcp: [MCPRule], commands: [String], exactCommands: [String]? = nil,
                patterns: [String]? = nil, previousPatterns: [String]? = nil) {
        self.mcp = mcp
        self.commands = commands
        self.exactCommands = exactCommands
        self.patterns = patterns
        self.previousPatterns = previousPatterns
    }
}

public struct ApprovalHistoryEntry: Decodable, Identifiable, Sendable {
    public let id: String
    public let title: String
    public let operations: [String]
    public let source: String
    public let outcome: String
    public let ruleLines: [Int]
    public let reason: String
    public let suggestions: [String]
    public let summary: String?
    public let model: String?
    public let latencyMs: Int?
    public let execution: String?
    public let approvalDanger: Int?
    public let approvalDangerThreshold: Int?
    public var danger: ApprovalDanger? {
        source == "secret" ? nil : ApprovalDanger(approvalDanger, threshold: approvalDangerThreshold)
    }
}

public struct ApprovalMatches: Decodable, Sendable {
    public let matchedIds: [String]
    public let deniedIds: [String]
}

// The backend owns the candidate and evidence record schemas. Preserve their
// fields when editing settings rather than constructing verification records.
public indirect enum JudgeJSON: Codable, Equatable, Sendable {
    case object([String: JudgeJSON]), array([JudgeJSON]), string(String), number(Double), bool(Bool), null

    public init(from decoder: Decoder) throws {
        let value = try decoder.singleValueContainer()
        if value.decodeNil() { self = .null }
        else if let v = try? value.decode(Bool.self) { self = .bool(v) }
        else if let v = try? value.decode(Double.self) { self = .number(v) }
        else if let v = try? value.decode(String.self) { self = .string(v) }
        else if let v = try? value.decode([JudgeJSON].self) { self = .array(v) }
        else { self = .object(try value.decode([String: JudgeJSON].self)) }
    }

    public func encode(to encoder: Encoder) throws {
        var value = encoder.singleValueContainer()
        switch self {
        case .object(let v): try value.encode(v)
        case .array(let v): try value.encode(v)
        case .string(let v): try value.encode(v)
        case .number(let v): try value.encode(v)
        case .bool(let v): try value.encode(v)
        case .null: try value.encodeNil()
        }
    }
}

public struct AutoApprovalTestResult: Decodable, Equatable, Sendable {
    public let allow: Bool
    public let summary: String
    public let reason: String
    public let durationMs: Int
    public let route: String?
    public let danger: Int?
    public let dangerThreshold: Int?
    public var score: ApprovalDanger? {
        route == "model" ? ApprovalDanger(danger, threshold: dangerThreshold) : nil
    }
}

public struct JudgeSettingsResponse: Decodable, Equatable, Sendable {
    public let settings: [String: JudgeJSON]
    public let keyConfigured: Bool
    public let revision: String?
}

public enum APIError: LocalizedError, Sendable {
    case rpc(code: String, message: String)
    case responseTooLarge(threadId: String?, message: String)
    case transport(String)
    case invalidResponse(String)

    public var errorDescription: String? {
        switch self {
        case .rpc(_, let message): message
        case .responseTooLarge(_, let message): message
        case .transport(let message): message
        case .invalidResponse(let message): message
        }
    }

    public var isConflict: Bool {
        if case .rpc(let code, _) = self { return code == "conflict" }
        return false
    }

    public var code: String? {
        switch self {
        case .rpc(let code, _): code
        case .responseTooLarge: "response_too_large"
        default: nil
        }
    }
}

public struct MutationResult: Codable, Equatable, Sendable {
    public var id: String
    public var draftGeneration: UInt64?
    public var turnId: String?
    public var startError: String?
    public var status: String?
}

/// Response from threads.handoff. The child is returned as a draft with a draftGeneration.
public struct HandoffMutation: Codable, Equatable, Sendable {
    public var id: String
    public var memoTurnId: String?
    public var memoFailed: Bool?
    public var draftGeneration: UInt64?

    public init(id: String, memoTurnId: String? = nil, memoFailed: Bool? = nil, draftGeneration: UInt64? = nil) {
        self.id = id
        self.memoTurnId = memoTurnId
        self.memoFailed = memoFailed
        self.draftGeneration = draftGeneration
    }
}

public struct ChangeNotice: Sendable {
    public let daemonInstanceId: String
    public let generation: UInt64

    public init(daemonInstanceId: String, generation: UInt64) {
        self.daemonInstanceId = daemonInstanceId
        self.generation = generation
    }
}

/// Parameters and results are local view-model data. The transport maps
/// each operation to a generated Connect method and Protobuf message.
public protocol RPCTransport: Sendable {
    func call(method: String, params: Data) async throws -> Data
    func changes() async throws -> AsyncThrowingStream<ChangeNotice, Error>
    func close() async
}

public actor APIClient {
    private let transport: any RPCTransport
    private let decoder = JSONDecoder()

    public init(transport: any RPCTransport) {
        self.transport = transport
    }

    public func close() async { await transport.close() }

    public func verifyConnection() async throws {
        _ = try await listThreads()
    }

    public func fetchProviderDiagnostics() async throws -> ProviderDiagnostics {
        try await callDecode(method: "providers.diagnostics", params: nil)
    }

    public struct PairingReplacement: Error {
        public let token: String
    }

    public func createRemotePairingURI(replacementToken: String = "check") async throws -> String {
        try await issuePairingURI(method: "remote.pair", token: replacementToken)
    }

    public func enableRemoteAndPair() async throws -> String {
        try await issuePairingURI(method: "remote.enableAndPair", token: "check")
    }

    private func issuePairingURI(method: String, token: String) async throws -> String {
        struct Pairing: Decodable { let uri: String?; let replacementToken: String? }
        let pairing: Pairing = try await callDecode(method: method, params: ["replacementToken": token])
        if let token = pairing.replacementToken { throw PairingReplacement(token: token) }
        guard let uri = pairing.uri else { throw APIError.transport("Missing pairing URI") }
        return uri
    }

    public func listThreads() async throws -> [ThreadItem] {
        try await callDecode(method: "threads.list", params: nil)
    }

    public func changes() async throws -> AsyncThrowingStream<ChangeNotice, Error> {
        try await transport.changes()
    }

    public func rewindThread(id: String, turnId: String, expectedDraftGeneration: UInt64 = 0, lastTurnId: String) async throws -> MutationResult {
        try await callDecode(method: "threads.rewind", params: [
            "id": id, "turnId": turnId, "expectedDraftGeneration": expectedDraftGeneration, "lastTurnId": lastTurnId
        ])
    }

    public func undoRewind(id: String, expectedDraftGeneration: UInt64 = 0) async throws -> MutationResult {
        try await callDecode(method: "threads.undoRewind", params: ["id": id, "expectedDraftGeneration": expectedDraftGeneration])
    }

    public func forkThread(id: String, turnId: String) async throws -> MutationResult {
        try await callDecode(method: "threads.fork", params: ["id": id, "turnId": turnId])
    }

    public func getThread(id: String, turnLimit: Int? = nil) async throws -> ThreadItem {
        var params: [String: Any] = ["id": id]
        params["turnLimit"] = turnLimit
        do {
            return try await callDecode(method: "threads.get", params: params)
        } catch APIError.rpc(code: "invalid_params", message: _) where turnLimit != nil {
            // A running daemon may predate the app update.
            return try await getThread(id: id)
        } catch let APIError.rpc(code, message) where code == "response_too_large" {
            throw APIError.responseTooLarge(threadId: id, message: message)
        }
    }

    public func previewFile(threadID: String, path: String) async throws -> MobileFilePreview {
        try await callDecode(method: "threads.previewFile", params: ["id": threadID, "path": path])
    }

    public func getMobileThread(id: String) async throws -> MobileThreadDetails {
        try await callDecode(method: "threads.getMobile", params: ["id": id])
    }

    public func getMobileThreadTurns(id: String, beforeTurnID: String, limit: Int? = nil) async throws -> MobileTurnPage {
        var params: [String: Any] = ["id": id, "beforeTurnId": beforeTurnID]
        if let limit { params["limit"] = limit }
        return try await callDecode(method: "threads.getMobileTurns", params: params)
    }

    public func createMobileDraft(projectId: String, draft: DraftPayload) async throws -> MutationResult {
        var params: [String: Any] = ["projectId": projectId, "draft": Self.draftParameters(draft)]
        if projectId.isEmpty { params.removeValue(forKey: "projectId") }
        return try await callDecode(method: "threads.createDraft", params: params)
    }

    public func saveMobileDraft(
        id: String,
        draft: DraftPayload,
        expectedDraftGeneration: UInt64,
        preserveAttachments: Bool = false
    ) async throws -> MutationResult {
        var params: [String: Any] = [
            "id": id,
            "draft": Self.draftParameters(draft),
            "expectedDraftGeneration": expectedDraftGeneration,
        ]
        if preserveAttachments {
            params["preserveAttachments"] = true
        }
        return try await callDecode(method: "threads.saveDraft", params: params)
    }

    private static func draftParameters(_ draft: DraftPayload) -> [String: Any] {
        var result: [String: Any] = ["prompt": draft.prompt, "provider": draft.provider.rawValue, "fast": draft.fast ?? false]
        result["model"] = draft.model ?? NSNull()
        result["effort"] = draft.effort?.rawValue ?? NSNull()
        if let attachments = draft.attachments, !attachments.isEmpty {
            result["attachments"] = attachments.map { attachment in
                if let image = attachment.image { return ["image": image.base64EncodedString()] }
                return ["text": attachment.text ?? ""]
            }
        }
        return result
    }

    public func createDraft(
        provider: ProviderKind = .codex,
        cwd: String = "",
        prompt: String = "",
        projectId: String? = nil,
        model: String? = nil,
        effort: EffortLevel? = nil,
        fast: Bool? = nil
    ) async throws -> ThreadItem {
        var draftDict: [String: Any] = [
            "provider": provider.rawValue,
            "prompt": prompt,
        ]
        if let model {
            draftDict["model"] = model
        }
        if let effort {
            draftDict["effort"] = effort.rawValue
        }
        if let fast {
            draftDict["fast"] = fast
        }
        var params: [String: Any] = [
            "cwd": cwd,
            "draft": draftDict,
        ]
        if let projectId, !projectId.isEmpty {
            params["projectId"] = projectId
        }
        let res: MutationResult = try await callDecode(method: "threads.createDraft", params: params)
        return try await getThread(id: res.id)
    }

    public func saveDraft(
        id: String, draft: DraftPayload, cwd: String?, expectedDraftGeneration: UInt64? = nil,
        fallback: ThreadItem? = nil, refresh: Bool = true
    ) async throws -> ThreadItem {
        var params: [String: Any] = ["id": id, "draft": Self.draftParameters(draft)]
        if let cwd {
            params["cwd"] = cwd
        }
        if let expectedDraftGeneration { params["expectedDraftGeneration"] = expectedDraftGeneration }
        let res: MutationResult = try await callDecode(method: "threads.saveDraft", params: params)
        if var saved = fallback, let generation = res.draftGeneration {
            if refresh, let latest = try? await getThread(id: res.id) {
                saved = latest
            } else {
                saved.draft = draft
            }
            saved.draftGeneration = generation
            return saved
        }
        var thread = try await getThread(id: res.id)
        if let generation = res.draftGeneration { thread.draftGeneration = generation }
        return thread
    }

    public func setPermissionMode(id: String, mode: PermissionMode) async throws -> ThreadItem {
        _ = try await call(method: "threads.setPermissionMode", params: ["id": id, "permissionMode": mode.rawValue])
        return try await getThread(id: id)
    }

    public func setTitle(id: String, title: String) async throws -> ThreadItem {
        _ = try await call(method: "threads.setTitle", params: ["id": id, "title": title])
        return try await getThread(id: id)
    }

    public func sendThread(id: String, draftGeneration: UInt64) async throws -> MutationResult {
        try await callDecode(method: "threads.send", params: ["id": id, "draftGeneration": draftGeneration])
    }

    public func retryComputerUse(id: String, turnId: String) async throws -> ThreadItem {
        _ = try await call(method: "threads.retryComputerUse", params: ["id": id, "turnId": turnId])
        return try await getThread(id: id)
    }

    public func resumeInterrupted(id: String, turnId: String) async throws -> ThreadItem {
        _ = try await call(method: "threads.resumeInterrupted", params: ["id": id, "turnId": turnId])
        return try await getThread(id: id)
    }

    public struct ApprovalRecoveryRequest: Codable, Equatable, Sendable {
        public let requestId: String
        public let generation: UInt64
        public let state: String
    }
    public struct ApprovalRecovery: Codable, Equatable, Sendable {
        public let runId: String
        public let requests: [ApprovalRecoveryRequest]
    }
    public func fetchApprovalRecovery(id: String) async throws -> ApprovalRecovery {
        try await callDecode(method: "threads.approvalRecovery", params: ["id": id])
    }
    public func resolveApprovalOutcome(id: String, runId: String, requestId: String, generation: UInt64) async throws {
        struct Result: Decodable { let ok: Bool }
        let result: Result = try await callDecode(method: "threads.resolveApprovalOutcome", params: ["id": id, "runId": runId, "requestId": requestId, "generation": generation])
        guard result.ok else { throw APIError.invalidResponse("Could not resolve approval outcome") }
    }

    public func dismissCrashRecovery(id: String) async throws -> ThreadItem {
        _ = try await call(method: "threads.dismissCrashRecovery", params: ["id": id])
        return try await getThread(id: id)
    }

    public func enqueueMessage(
        id: String,
        prompt: String,
        attachments: [PromptAttachment]? = nil
    ) async throws -> MutationResult {
        var params: [String: Any] = ["id": id, "prompt": prompt]
        if let attachments, !attachments.isEmpty {
            params["attachments"] = attachments.map { attachment -> [String: String] in
                if let image = attachment.image {
                    return ["image": image.base64EncodedString()]
                }
                return ["text": attachment.text ?? ""]
            }
        }
        return try await callDecode(method: "threads.enqueue", params: params)
    }

    public func enqueueMobileMessage(id: String, turnId: String, prompt: String) async throws {
        _ = try await call(method: "threads.enqueue", params: ["id": id, "turnId": turnId, "prompt": prompt])
    }

    public func dequeueMessage(id: String, messageId: String) async throws -> ThreadItem {
        _ = try await call(method: "threads.dequeue", params: ["id": id, "messageId": messageId])
        return try await getThread(id: id)
    }

    public func sendQueued(id: String) async throws -> ThreadItem {
        _ = try await call(method: "threads.sendQueued", params: ["id": id])
        return try await getThread(id: id)
    }

    public func steerQueued(id: String, messageId: String? = nil) async throws -> ThreadItem {
        var params: [String: Any] = ["id": id]
        if let messageId, !messageId.isEmpty {
            params["messageId"] = messageId
        }
        _ = try await call(method: "threads.steerQueued", params: params)
        return try await getThread(id: id)
    }

    public func stopThread(id: String, turnId: String? = nil) async throws -> MutationResult {
        var params: [String: Any] = ["id": id]
        if let turnId { params["turnId"] = turnId }
        return try await callDecode(method: "threads.stop", params: params)
    }

    public func answerPermission(
        id: String,
        turnId: String,
        requestId: String,
        optionId: String
    ) async throws -> MutationResult {
        return try await callDecode(
            method: "threads.answerPermission",
            params: [
                "id": id,
                "turnId": turnId,
                "requestId": requestId,
                "optionId": optionId,
            ]
        )
    }

    /// Builds the request parameters for threads.handoff without sending a request.
    public static func handoffParams(
        id: String,
        provider: ProviderKind,
        model: String?,
        effort: EffortLevel?,
        fast: Bool,
        noMemo: Bool,
        turns: Int,
        newChild: Bool,
        prompt: String
    ) -> [String: Any] {
        var params: [String: Any] = [
            "id": id,
            "provider": provider.rawValue,
            "model": model ?? "",
            "effort": effort?.rawValue ?? NSNull(),
            "fast": fast,
            "noMemo": noMemo,
            "turns": turns,
            "newChild": newChild,
            "prompt": prompt,
        ]
        if provider.embedsEffortInModel {
            params["effort"] = NSNull()
        }
        return params
    }

    /// Hands an existing thread off to a child thread with a different provider. This call can take a while.
    /// The child remains a draft until the user sends it through threads.send.
    public func handoff(
        id: String,
        provider: ProviderKind,
        model: String?,
        effort: EffortLevel?,
        fast: Bool = false,
        noMemo: Bool,
        turns: Int,
        newChild: Bool = false,
        prompt: String
    ) async throws -> HandoffMutation {
        let params = Self.handoffParams(
            id: id, provider: provider, model: model, effort: effort, fast: fast,
            noMemo: noMemo, turns: turns, newChild: newChild, prompt: prompt
        )
        return try await callDecode(method: "threads.handoff", params: params)
    }

    /// Discards an in-progress handoff from the handoff sheet.
    public func cancelHandoff(id: String) async throws {
        _ = try await call(method: "threads.handoff", params: ["id": id, "cancel": true])
    }

    public func fetchQuota(tool: String? = nil) async throws -> [QuotaRow] {
        struct Response: Decodable { let rows: [QuotaRow] }
        let res: Response = try await callDecode(method: "quota.get", params: tool.map { ["tool": $0] })
        return res.rows
    }

    public func fetchJudgeStatus() async throws -> JudgeStatus {
        try await callDecode(method: "judgeStatus.get", params: [:])
    }

    public func fetchStatus() async throws -> CoreStatus {
        try await callDecode(method: "app.status", params: nil)
    }

    public func fetchModels(refresh: Bool = false) async throws -> ModelCatalog {
        try await callDecode(method: "models.list", params: ["refresh": refresh])
    }

    /// Checks whether an OpenCode Go quota API key is configured. The core never returns the key itself.
    public func fetchOpencodeGoKeyConfigured() async throws -> Bool {
        struct Response: Decodable { let configured: Bool }
        let res: Response = try await callDecode(method: "opencodeGo.key.get", params: [:])
        return res.configured
    }

    /// Saves the OpenCode Go quota API key. An empty string clears the key.
    @discardableResult
    public func setOpencodeGoKey(_ apiKey: String) async throws -> Bool {
        struct Response: Decodable { let configured: Bool }
        let res: Response = try await callDecode(method: "opencodeGo.key.set", params: ["apiKey": apiKey])
        return res.configured
    }

    public func fetchApprovalSettings() async throws -> ApprovalSettings {
        try await callDecode(method: "approvalSettings.get", params: nil)
    }

    public func approvalHistory() async throws -> [ApprovalHistoryEntry] {
        struct Response: Decodable { let entries: [ApprovalHistoryEntry] }
        let response: Response = try await callDecode(method: "autoApproval.history", params: [:])
        return response.entries
    }

    public func organizeApprovals(patterns: [String], existing: [String], projectID: String,
                                  provider: String, model: String) async throws -> [String] {
        struct Response: Decodable { let patterns: [String] }
        let response: Response = try await callDecode(method: "autoApproval.organize", params: [
            "patterns": patterns, "existing": existing, "projectID": projectID, "provider": provider, "model": model
        ])
        return response.patterns
    }

    public func approvalMatches(entries: [ApprovalHistoryEntry], patterns: [String]) async throws -> ApprovalMatches {
        let snapshot: [[String: Any]] = entries.map {
            ["id": $0.id, "operations": $0.operations, "outcome": $0.outcome]
        }
        return try await callDecode(method: "autoApproval.matches", params: ["entries": snapshot, "patterns": patterns])
    }

    public func fetchJudgeSettings() async throws -> JudgeSettingsResponse {
        try await callDecode(method: "judgeSettings.get", params: [:])
    }

    public func saveJudgeSettings(_ settings: [String: JudgeJSON], expectedRevision: String? = nil) async throws -> JudgeSettingsResponse {
        let data = try JSONEncoder().encode(settings)
        let object = try JSONSerialization.jsonObject(with: data)
        var params = ["settings": object]
        params["expectedRevision"] = expectedRevision
        return try await callDecode(method: "judgeSettings.set", params: params)
    }

    private func autoApprovalParams(_ settings: ApprovalSettings, judge: [String: JudgeJSON]) throws -> [String: Any] {
        let encoder = JSONEncoder()
        return [
            "settings": try JSONSerialization.jsonObject(with: encoder.encode(settings)),
            "judge": try JSONSerialization.jsonObject(with: encoder.encode(judge)),
        ]
    }

    public func saveAutoApproval(_ settings: ApprovalSettings, previousExactCommands: [String],
                                 judge: [String: JudgeJSON], expectedRevision: String? = nil) async throws -> JudgeSettingsResponse {
        var params = try autoApprovalParams(settings, judge: judge)
        params["previousExactCommands"] = previousExactCommands
        params["expectedRevision"] = expectedRevision
        return try await callDecode(method: "autoApproval.set", params: params)
    }

    public func testAutoApproval(_ settings: ApprovalSettings, judge: [String: JudgeJSON],
                                 projectID: String, command: String) async throws -> AutoApprovalTestResult {
        var params = try autoApprovalParams(settings, judge: judge)
        params["projectID"] = projectID
        params["command"] = command
        return try await callDecode(method: "autoApproval.test", params: params)
    }

    public func setJudgeKey(_ key: String, baseURL: String, preset: String) async throws -> JudgeSettingsResponse {
        try await callDecode(method: "judgeKey.set", params: ["key": key, "baseURL": baseURL, "preset": preset])
    }

    public func clearJudgeKey() async throws -> JudgeSettingsResponse {
        try await callDecode(method: "judgeKey.clear", params: [:])
    }

    public func saveApprovalSettings(_ settings: ApprovalSettings, previousExactCommands: [String]) async throws {
        let rules = try JSONSerialization.jsonObject(with: JSONEncoder().encode(settings))
        var params: [String: Any] = ["settings": rules]
        if settings.exactCommands != nil { params["previousExactCommands"] = previousExactCommands }
        _ = try await call(method: "approvalSettings.set", params: params)
    }

    public func addExactApprovalCommands(_ commands: [String]) async throws {
        _ = try await call(method: "approvalSettings.addExactCommands", params: ["commands": commands])
    }

    public func fetchDefaultPermissionModes() async throws -> [ProviderKind: PermissionMode] {
        struct Response: Decodable { let modes: [String: String] }
        let res: Response = try await callDecode(method: "defaultPermissionModes.get", params: nil)
        return Self.decodeDefaultPermissionModes(res.modes)
    }

    @discardableResult
    public func saveDefaultPermissionModes(
        _ modes: [ProviderKind: PermissionMode]
    ) async throws -> [ProviderKind: PermissionMode] {
        struct Response: Decodable { let modes: [String: String] }
        var wire: [String: String] = [:]
        for (provider, mode) in modes {
            wire[provider.rawValue] = mode.rawValue
        }
        let res: Response = try await callDecode(method: "defaultPermissionModes.set", params: ["modes": wire])
        return Self.decodeDefaultPermissionModes(res.modes)
    }

    private static func decodeDefaultPermissionModes(_ raw: [String: String]) -> [ProviderKind: PermissionMode] {
        var result: [ProviderKind: PermissionMode] = [:]
        for (key, value) in raw {
            guard let provider = ProviderKind(rawValue: key),
                  let mode = PermissionMode(rawValue: value) else { continue }
            let resolved = PermissionMode.defaultMode(for: provider, defaults: [provider: mode])
            if resolved != .inherit {
                result[provider] = resolved
            }
        }
        return result
    }

    public func fetchSkills(
        provider: ProviderKind,
        cwd: String,
        additionalDirs: [String] = []
    ) async throws -> [SkillOption] {
        var params: [String: Any] = [
            "provider": provider.rawValue,
            "cwd": cwd,
        ]
        if !additionalDirs.isEmpty {
            params["additionalDirs"] = additionalDirs
        }
        return try await callDecode(method: "skills.list", params: params)
    }

    public func executionProjects() async throws -> [String: Bool] {
        try await callDecode(method: "executionProjects.get", params: nil)
    }

    public func setExecutionProject(projectID: String, allow: Bool) async throws {
        _ = try await call(method: "executionProjects.set", params: ["projectId": projectID, "allow": allow])
    }

    public func deviceSharing(_ action: String = "status", machineName: String? = nil, code: String? = nil) async throws -> DeviceSharing {
        var params = ["action": action]
        params["machineName"] = machineName
        params["code"] = code
        return try await callDecode(method: "remote.sharing", params: params)
    }

    public func approveSharing(id: String) async throws {
        _ = try await call(method: "remote.decide", params: [
            "id": id, "approve": true, "scope": PeerScope.full.rawValue, "allProjects": true,
        ])
    }

    public func listPendingPairings() async throws -> [PendingPairing] {
        let result: PeerList<PendingPairing> = try await callDecode(method: "remote.pending", params: nil)
        return result.items
    }

    public func decidePairing(id: String, approve: Bool, scope: PeerScope? = nil) async throws {
        var params: [String: Any] = ["id": id, "approve": approve]
        if approve { params["scope"] = (scope ?? .readOnly).rawValue }
        _ = try await call(method: "remote.decide", params: params)
    }

    public func listRemoteDevices() async throws -> [RemoteDevice] {
        let result: PeerList<RemoteDevice> = try await callDecode(method: "remote.devices", params: nil)
        return result.items
    }

    public func setRemoteDeviceScope(id: String, scope: PeerScope) async throws {
        _ = try await call(method: "remote.scope", params: ["id": id, "scope": scope.rawValue])
    }

    public func listTargets() async throws -> [PeerTarget] {
        let result: PeerList<PeerTarget> = try await callDecode(method: "targets.list", params: nil)
        return result.items
    }

    public func pairTarget(name: String, uri: String, deviceName: String) async throws -> PeerTarget {
        try await callDecode(method: "targets.pair", params: ["name": name, "uri": uri, "deviceName": deviceName])
    }

    public func removeTarget(_ target: PeerTarget) async throws {
        _ = try await call(method: "targets.remove", params: ["name": target.name, "deviceId": target.deviceId])
    }

    public func checkTarget(_ target: PeerTarget) async throws -> PeerCheck {
        try await callDecode(method: "targets.check", params: ["name": target.name, "deviceId": target.deviceId])
    }

    public func handoffWrites(enable: Bool? = nil) async throws -> Bool {
        struct Response: Decodable { let enabled: Bool }
        var args: [String: Any] = ["action": "status"]
        if let enable {
            args["action"] = enable ? "enable" : "disable"
            if enable { args["allReadersUpdated"] = true }
        }
        let result: Response = try await callDecode(method: "remote.handoffWrites", params: args)
        return result.enabled
    }

    public func savedHandoffs(_ target: PeerTarget) async throws -> [SavedHandoff] {
        let result: PeerList<SavedHandoff> = try await callDecode(method: "targets.listHandoffs", params: [
            "name": target.name, "deviceId": target.deviceId,
        ])
        return result.items
    }

    public func prepareHandoff(_ target: PeerTarget, source: ThreadRef, snapshot: Bool, turns: Int, projectID: String,
                               provider: ProviderKind, permissionMode: PermissionMode, instruction: String) async throws -> PeerHandoff {
        try await callDecode(method: "targets.prepareHandoff", params: [
            "name": target.name, "deviceId": target.deviceId, "sourceMachineId": source.machineId,
            "sourceId": source.threadId, "snapshot": snapshot, "turns": turns, "projectId": projectID,
            "provider": provider.rawValue, "permissionMode": permissionMode.rawValue, "nextInstruction": instruction,
        ])
    }

    public func targetHandoff(_ target: PeerTarget, id: String, action: PeerHandoffAction,
                              reviewed: PeerHandoff? = nil) async throws -> PeerHandoff {
        var params: [String: Any] = [
            "name": target.name, "deviceId": target.deviceId, "handoffId": id, "action": action.rawValue,
        ]
        if action != .check {
            guard let reviewed, reviewed.handoffId == id, reviewed.nextAction == action else {
                throw APIError.invalidResponse(UIString.peerMismatch.text(.stored()))
            }
            params["digest"] = reviewed.digest
            if action == .send, let child = reviewed.id, let generation = reviewed.draftGeneration {
                params["id"] = child
                params["draftGeneration"] = generation
            }
        }
        let result: PeerHandoff = try await callDecode(method: "targets.handoff", params: params)
        guard result.handoffId == id, reviewed == nil || reviewed?.digest == result.digest else {
            throw APIError.invalidResponse(UIString.peerMismatch.text(.stored()))
        }
        return result
    }

    public func runTarget(_ target: PeerTarget, projectID: String, provider: ProviderKind,
                          prompt: String, permissionMode: PermissionMode) async throws -> PeerRun {
        try await callDecode(method: "targets.run", params: [
            "name": target.name, "deviceId": target.deviceId, "projectId": projectID,
            "provider": provider.rawValue, "prompt": prompt, "permissionMode": permissionMode.rawValue,
        ])
    }

    public func targetSession(_ target: PeerTarget, id: String) async throws -> PeerSession {
        try await callDecode(method: "targets.session", params: [
            "name": target.name, "deviceId": target.deviceId, "id": id,
        ])
    }

    public func answerTarget(_ target: PeerTarget, id: String, turnID: String,
                             requestID: String, optionID: String) async throws {
        _ = try await call(method: "targets.answer", params: [
            "name": target.name, "deviceId": target.deviceId, "id": id,
            "turnId": turnID, "requestId": requestID, "optionId": optionID,
        ])
    }

    public func syncStatus() async throws -> [PeerSyncStatus] {
        let result: PeerList<PeerSyncStatus> = try await callDecode(method: "sync.status", params: nil)
        return result.items
    }

    public func setHistorySync(_ target: PeerTarget, enabled: Bool) async throws -> PeerSyncStatus {
        struct Response: Decodable { let status: PeerSyncStatus }
        let result: Response = try await callDecode(method: "sync.set", params: [
            "name": target.name, "deviceId": target.deviceId, "enabled": enabled,
        ])
        return result.status
    }

    public func pullHistory(_ target: PeerTarget) async throws -> PeerSyncStatus {
        struct Response: Decodable { let status: PeerSyncStatus }
        let result: Response = try await callDecode(method: "sync.pull", params: [
            "name": target.name, "deviceId": target.deviceId,
        ])
        return result.status
    }

    public func revokeRemoteDevice(id: String) async throws {
        _ = try await call(method: "remote.revoke", params: ["id": id])
    }

    public func fetchMobileNotifications() async throws -> MobileNotificationsConfig {
        try await callDecode(method: "mobileNotifications.get", params: nil)
    }

    public func saveMobileNotifications(_ config: MobileNotificationsConfig) async throws -> MobileNotificationsConfig {
        try await callDecode(
            method: "mobileNotifications.set",
            params: [
                "enabled": config.enabled,
                "endpoint": config.endpoint,
                "includeProject": config.includeProject,
            ]
        )
    }

    public func listProjects() async throws -> [ProjectItem] {
        let result: PeerList<ProjectItem> = try await callDecode(method: "projects.list", params: nil)
        return result.items
    }

    public func addProject(
        name: String? = nil,
        cwd: String,
        additionalDirs: [String] = []
    ) async throws -> ProjectItem {
        var params: [String: Any] = ["cwd": cwd, "additionalDirs": additionalDirs]
        if let name, !name.isEmpty { params["name"] = name }
        let res: MutationResult = try await callDecode(method: "projects.add", params: params)
        let list = try await listProjects()
        guard let item = list.first(where: { $0.id == res.id }) else {
            throw APIError.invalidResponse(UIString.sharedNewProjectError.text(UILanguage.stored()))
        }
        return item
    }

    public func updateProject(
        id: String,
        name: String,
        cwd: String,
        additionalDirs: [String]
    ) async throws -> ProjectItem {
        let params: [String: Any] = [
            "id": id,
            "name": name,
            "cwd": cwd,
            "additionalDirs": additionalDirs,
        ]
        let res: MutationResult = try await callDecode(method: "projects.update", params: params)
        let list = try await listProjects()
        guard let item = list.first(where: { $0.id == res.id }) else {
            throw APIError.invalidResponse(UIString.sharedUpdatedProjectError.text(UILanguage.stored()))
        }
        return item
    }

    public func deleteProject(id: String) async throws {
        _ = try await call(method: "projects.remove", params: ["id": id])
    }

    public func archiveThread(id: String) async throws -> ThreadItem {
        try await requestThreadArchive(id: id)
        return try await getThread(id: id)
    }

    public func requestThreadArchive(id: String) async throws {
        _ = try await call(method: "threads.archive", params: ["id": id])
    }

    public func unarchiveThread(id: String) async throws -> ThreadItem {
        _ = try await call(method: "threads.unarchive", params: ["id": id])
        return try await getThread(id: id)
    }

    public func deleteThread(id: String) async throws {
        _ = try await call(method: "threads.delete", params: ["id": id])
    }

    private func call(method: String, params: [String: Any]?) async throws -> Data {
        let data = try JSONSerialization.data(withJSONObject: params ?? [:], options: .withoutEscapingSlashes)
        return try await transport.call(method: method, params: data)
    }

    private func callDecode<T: Decodable>(method: String, params: [String: Any]?) async throws -> T {
        let data = try await call(method: method, params: params)
        return try decoder.decode(T.self, from: data)
    }
}

extension APIClient {
    public func liveSession(_ ref: ThreadRef) async throws -> LiveSession {
        let session: LiveSession = try await callDecode(method: "targets.live", params: [
            "machineId": ref.machineId, "id": ref.threadId
        ])
        guard session.ref == ref else { throw APIError.invalidResponse("Live session mismatch") }
        return session
    }

    public func controlTargetSession(_ operation: LiveOperation) async throws -> LiveOutcome {
        let data = try await transport.call(method: "targets.control", params: JSONEncoder().encode(operation))
        return try decoder.decode(LiveOutcome.self, from: data)
    }
}
