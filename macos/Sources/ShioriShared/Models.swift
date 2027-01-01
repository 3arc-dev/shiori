import Foundation

public enum ProviderKind: String, Codable, CaseIterable, Sendable, Identifiable {
    case codex
    case pi
    case agy
    case claude
    case cursor

    public var id: String { rawValue }
    public var displayName: String { self == .cursor ? "Grok Build" : rawValue }

    /// Providers that are temporarily disabled. Empty by default since Antigravity updated section 6 of its additional terms.
    /// To disable a provider, also update internal/domain in the Go core and src/types.ts. See the README.
    // Mutable so tests can override it temporarily.
    public nonisolated(unsafe) static var disabled: Set<ProviderKind> = []

    public var embedsEffortInModel: Bool { self == .agy }

    public var isDisabled: Bool { Self.disabled.contains(self) }

    /// Fallback when the default provider is disabled.
    public static func enabledDefault(_ provider: ProviderKind?) -> ProviderKind {
        guard let provider, !provider.isDisabled else { return .codex }
        return provider
    }
}

public enum ThreadStatus: String, Codable, Sendable {
    case draft
    case running
    case idle
    case error
    case stopped
    case waitingPermission = "waiting_permission"
    case needsPermission = "needs_permission"

    public var label: String {
        localizedContentLabel(.stored())
    }

    public var isActive: Bool {
        self == .running || self == .waitingPermission
    }
}

/// Presentation only. Recovery takes precedence over the underlying run status.
public enum SessionStatus: Equatable, Sendable {
    case outcomeUnknown, manualRecovery, completed
    case run(ThreadStatus)

    public var symbol: String {
        switch self {
        case .outcomeUnknown: "exclamationmark.triangle.fill"
        case .manualRecovery: "arrow.clockwise.circle.fill"
        case .completed: "checkmark"
        case .run(.draft): "pencil"
        case .run(.running): "arrow.triangle.2.circlepath"
        case .run(.idle): "circle"
        case .run(.error): "exclamationmark.circle.fill"
        case .run(.stopped): "stop.circle"
        case .run(.waitingPermission): "hand.raised.fill"
        case .run(.needsPermission): "hand.raised.slash.fill"
        }
    }

    public func label(_ language: UILanguage, error: ErrorKind? = nil) -> String {
        switch self {
        case .outcomeUnknown: UIString.statusOutcomeUnknown.text(language)
        case .manualRecovery: UIString.waitingManualResume.text(language)
        case .completed: UIString.statusCompleted.text(language)
        case .run(.error): error?.localizedContentLabel(language) ?? UIString.errorTitle.text(language)
        case .run(let status): status.localizedContentLabel(language)
        }
    }
}

public enum ErrorKind: String, Codable, CaseIterable, Sendable {
    case usageLimit = "usage_limit"
    case auth
    case providerError = "provider_error"
    case network
    case sandbox
    case canceled
    case `internal`
    case unknown

    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        let raw = try container.decode(String.self)
        self = ErrorKind(rawValue: raw) ?? .unknown
    }

    public var label: String {
        localizedContentLabel(.stored())
    }
}

public enum PermissionMode: String, Codable, CaseIterable, Sendable, Identifiable {
    case ask
    case readOnly = "read_only"
    case allowAll = "allow_all"
    case inherit
    case agyPlan = "agy_plan"
    case agyAcceptEdits = "agy_accept_edits"
    case agyAuto = "agy_auto"
    case agyTurbo = "agy_turbo"
    case sandboxReadOnly = "sandbox_read_only"
    case sandboxWorkspaceWrite = "sandbox_workspace_write"
    case sandboxDangerFullAccess = "sandbox_danger_full_access"
    case toolsReadOnly = "tools_read_only"
    case claudePlan = "claude_plan"
    case claudeAcceptEdits = "claude_accept_edits"
    case claudeAuto = "claude_auto"
    case claudeDontAsk = "claude_dont_ask"
    case claudeBypass = "claude_bypass"
    case cursorAsk = "cursor_ask"
    case cursorPlan = "cursor_plan"
    case cursorSandbox = "cursor_sandbox"
    case cursorForce = "cursor_force"

    public var id: String { rawValue }

    /// Use the default when decoding an unrecognized saved value.
    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        let raw = try container.decode(String.self)
        self = PermissionMode(rawValue: raw) ?? .inherit
    }

    /// Default labels use Antigravity terminology. Use label(for:) for other providers.
    public var label: String { label(for: .agy) }

    public func label(for provider: ProviderKind) -> String {
        switch self {
        case .ask: UIString.modeAsk.text(UILanguage.stored())
        case .readOnly: UIString.modeReads.text(UILanguage.stored())
        case .allowAll: UIString.modeSandbox.text(UILanguage.stored())
        case .inherit:
            switch provider {
            case .pi: UIString.modeDefaultPi.text(UILanguage.stored())
            case .claude: UIString.modeDefaultClaude.text(UILanguage.stored())
            case .cursor: UIString.modeDefaultCursor.text(UILanguage.stored())
            case .agy: UIString.modeDefaultAgy.text(UILanguage.stored())
            case .codex: UIString.modeDefaultCodex.text(UILanguage.stored())
            }
        case .agyPlan: UIString.modePlan.text(UILanguage.stored())
        case .agyAcceptEdits: UIString.modeEdits.text(UILanguage.stored())
        case .agyAuto: UIString.modeAuto.text(UILanguage.stored())
        case .agyTurbo: UIString.modeTurbo.text(UILanguage.stored())
        case .sandboxReadOnly: UIString.modeReadOnly.text(UILanguage.stored())
        case .sandboxWorkspaceWrite: UIString.modeWorkspace.text(UILanguage.stored())
        case .sandboxDangerFullAccess: UIString.modeFull.text(UILanguage.stored())
        case .toolsReadOnly: UIString.modeReadOnly.text(UILanguage.stored())
        case .claudePlan: UIString.modeClaudePlan.text(UILanguage.stored())
        case .claudeAcceptEdits: UIString.modeEdits.text(UILanguage.stored())
        case .claudeAuto: UIString.modeAuto.text(UILanguage.stored())
        case .claudeDontAsk: UIString.modeDontAsk.text(UILanguage.stored())
        case .claudeBypass: UIString.modeBypass.text(UILanguage.stored())
        case .cursorAsk: UIString.modeCursorAsk.text(UILanguage.stored())
        case .cursorPlan: UIString.modePlan.text(UILanguage.stored())
        case .cursorSandbox: UIString.modeSandbox.text(UILanguage.stored())
        case .cursorForce: UIString.modeForce.text(UILanguage.stored())
        }
    }

    public var isDangerous: Bool {
        self == .sandboxDangerFullAccess || self == .claudeBypass || self == .cursorForce || self == .agyTurbo
    }

    /// Maps saved values to a mode supported by the provider. Legacy modes fall back to inherit.
    public static func displayed(stored: PermissionMode?, provider: ProviderKind) -> PermissionMode {
        guard let stored else { return defaultMode(for: provider) }
        switch provider {
        case .agy:
            switch stored {
            case .inherit, .agyPlan, .agyAcceptEdits, .agyAuto, .allowAll, .agyTurbo: return stored
            default: return .inherit
            }
        case .codex:
            switch stored {
            case .inherit, .sandboxReadOnly, .sandboxWorkspaceWrite, .sandboxDangerFullAccess: return stored
            default: return .inherit
            }
        case .pi:
            switch stored {
            case .inherit, .toolsReadOnly: return stored
            default: return .inherit
            }
        case .claude:
            switch stored {
            case .inherit, .claudePlan, .claudeAcceptEdits, .claudeAuto, .claudeDontAsk, .claudeBypass: return stored
            default: return .inherit
            }
        case .cursor:
            switch stored {
            case .inherit, .cursorAsk, .cursorPlan, .cursorSandbox, .cursorForce: return stored
            default: return .inherit
            }
        }
    }

    public static func defaultMode(
        for provider: ProviderKind,
        defaults: [ProviderKind: PermissionMode] = [:]
    ) -> PermissionMode {
        guard let configured = defaults[provider] else { return .inherit }
        let resolved = displayed(stored: configured, provider: provider)
        return resolved.isDangerous ? .inherit : resolved
    }

    /// Maps the permission mode when switching providers, following the core's HandoffPermissionModeWithDefault rules.
    public static func translatedForProviderSwitch(
        stored: PermissionMode?,
        from fromProvider: ProviderKind,
        to toProvider: ProviderKind,
        defaults: [ProviderKind: PermissionMode] = [:]
    ) -> PermissionMode {
        if fromProvider == toProvider {
            return displayed(stored: stored, provider: toProvider)
        }
        let current = displayed(stored: stored, provider: fromProvider)
        let isReadOnly: Bool = switch fromProvider {
        case .codex: current == .sandboxReadOnly
        case .pi: current == .toolsReadOnly
        case .claude: current == .claudePlan
        case .cursor: current == .cursorAsk || current == .cursorPlan
        case .agy: current == .agyPlan
        }
        guard isReadOnly else { return defaultMode(for: toProvider, defaults: defaults) }
        return switch toProvider {
        case .codex: .sandboxReadOnly
        case .pi: .toolsReadOnly
        case .claude: .claudePlan
        case .cursor: .cursorAsk
        case .agy: .agyPlan
        }
    }
}

/// Presents only provider-specific modes in the picker.
public func permissionModes(for provider: ProviderKind) -> [PermissionMode] {
    switch provider {
    case .agy: [.inherit, .agyPlan, .agyAcceptEdits, .agyAuto, .allowAll, .agyTurbo]
    case .codex: [.inherit, .sandboxReadOnly, .sandboxWorkspaceWrite, .sandboxDangerFullAccess]
    case .pi: [.inherit, .toolsReadOnly]
    case .claude: [.inherit, .claudePlan, .claudeAcceptEdits, .claudeAuto, .claudeDontAsk, .claudeBypass]
    case .cursor: [.inherit, .cursorAsk, .cursorPlan, .cursorSandbox, .cursorForce]
    }
}

/// Permission modes available as provider defaults, excluding dangerous modes.
public func defaultSelectablePermissionModes(for provider: ProviderKind) -> [PermissionMode] {
    permissionModes(for: provider).filter { !$0.isDangerous }
}

public enum EffortLevel: String, Codable, CaseIterable, Sendable, Identifiable {
    case off
    case minimal
    case low
    case medium
    case high
    case xhigh
    case max
    case ultra
    case persistent

    public var id: String { rawValue }

    public var label: String {
        switch self {
        case .off, .minimal, .ultra, .persistent: rawValue.capitalized
        case .low: UIString.sharedLow.text(UILanguage.stored())
        case .medium: UIString.sharedMedium.text(UILanguage.stored())
        case .high: UIString.sharedHigh.text(UILanguage.stored())
        case .xhigh: UIString.sharedXHigh.text(UILanguage.stored())
        case .max: UIString.sharedMax.text(UILanguage.stored())
        }
    }
}

public struct ModelOption: Codable, Equatable, Sendable, Identifiable {
    public var id: String
    public var label: String

    public var resolvedModel: String?
    public var efforts: [EffortLevel]?
    public var defaultEffort: EffortLevel?

    public init(id: String, label: String, efforts: [EffortLevel]? = nil, defaultEffort: EffortLevel? = nil) {
        self.id = id
        self.label = label
        self.efforts = efforts
        self.defaultEffort = defaultEffort
    }
}

public struct ModelCatalog: Codable, Equatable, Sendable {
    public var codex: [ModelOption]
    public var pi: [ModelOption]
    public var agy: [ModelOption]
    public var claude: [ModelOption]
    public var cursor: [ModelOption]
    /// Errors by provider. If every provider fails, models.list returns an error.
    public var errors: [String: String]?

    public static let empty = ModelCatalog(codex: [], pi: [], agy: [], claude: [], cursor: [])

    public init(
        codex: [ModelOption],
        pi: [ModelOption],
        agy: [ModelOption],
        claude: [ModelOption] = [],
        cursor: [ModelOption] = [],
        errors: [String: String]? = nil
    ) {
        self.codex = codex
        self.pi = pi
        self.agy = agy
        self.claude = claude
        self.cursor = cursor
        self.errors = errors
    }

    enum CodingKeys: String, CodingKey {
        case codex, pi, agy, claude, cursor, errors
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.codex = try c.decodeIfPresent([ModelOption].self, forKey: .codex) ?? []
        self.pi = try c.decodeIfPresent([ModelOption].self, forKey: .pi) ?? []
        self.agy = try c.decodeIfPresent([ModelOption].self, forKey: .agy) ?? []
        self.claude = try c.decodeIfPresent([ModelOption].self, forKey: .claude) ?? []
        self.cursor = try c.decodeIfPresent([ModelOption].self, forKey: .cursor) ?? []
        self.errors = try c.decodeIfPresent([String: String].self, forKey: .errors)
    }

    public func wireSettings(for provider: ProviderKind, model: String, effort: EffortLevel?) -> (model: String?, effort: EffortLevel?) {
        if provider.embedsEffortInModel {
            return (resolveModelVariant(baseId: model, effort: effort, options: options(for: provider)), nil)
        }
        return (model.isEmpty ? nil : model, effort)
    }

    public func options(for provider: ProviderKind, including selection: String) -> [ModelOption] {
        let options = options(for: provider)
        guard provider == .claude, !selection.isEmpty, !options.contains(where: { $0.id == selection }) else {
            return options
        }
        let alias = options.first { $0.resolvedModel == selection }
        let fixed = ModelOption(id: selection, label: selection, efforts: alias?.efforts, defaultEffort: alias?.defaultEffort)
        return [fixed] + options
    }

    public func options(for provider: ProviderKind) -> [ModelOption] {
        switch provider {
        case .codex: codex
        case .pi: pi
        case .agy: agy
        case .claude: claude
        case .cursor: cursor
        }
    }
}

public struct ModelFamily: Equatable, Sendable, Identifiable {
    public var id: String
    public var label: String
    public var defaultModelId: String
    public var hasBaseModel: Bool
    public var variants: [EffortLevel: String]

    public var defaultEffort: EffortLevel? {
        availableEfforts.first { variants[$0] == defaultModelId }
    }

    public var availableEfforts: [EffortLevel] {
        guard variants.count >= 2 || hasBaseModel else { return [] }
        return EffortLevel.allCases.filter { variants[$0] != nil }
    }
}

public struct ProviderUICapabilities: Equatable, Sendable {
    public var modelOptions: [ModelOption]
    public var availableEfforts: [EffortLevel]
    public var defaultEffort: EffortLevel?
    public var hasEffortMetadata: Bool
    public var allowsUnspecifiedEffort: Bool
    public var supportsFast: Bool
    public var supportsPermissionMode: Bool
}

private func splitModelVariantOption(_ option: ModelOption) -> (baseId: String, baseLabel: String, effort: EffortLevel?) {
    let fast = option.id.hasSuffix("-fast") ? "-fast" : ""
    let id = option.id.dropLast(fast.count)
    for level in EffortLevel.allCases {
        let suffix = "-\(level.rawValue)"
        guard id.hasSuffix(suffix) else { continue }
        let baseId = String(id.dropLast(suffix.count)) + fast
        var label = option.label
        for token in [" (\(level.rawValue))", " \(level.rawValue)", level == .xhigh ? " Extra High" : ""] where !token.isEmpty {
            if let range = label.range(of: token, options: [.caseInsensitive, .backwards]),
               range.upperBound == label.endIndex || label[range.upperBound] == " " {
                label.removeSubrange(range)
                break
            }
        }
        return (baseId, label, level)
    }
    return (option.id, option.label, nil)
}

/// Picks High, then Medium, then the first available reasoning effort.
public func defaultEffortLevel(in availableEfforts: [EffortLevel]) -> EffortLevel? {
    guard !availableEfforts.isEmpty else { return nil }
    if availableEfforts.contains(.high) { return .high }
    if availableEfforts.contains(.medium) { return .medium }
    return availableEfforts.first
}

public func groupModelVariants(_ options: [ModelOption]) -> [ModelFamily] {
    var order: [String] = []
    var labels: [String: String] = [:]
    var defaults: [String: String] = [:]
    var baseModels = Set<String>()
    var variants: [String: [EffortLevel: String]] = [:]

    for option in options {
        let parts = splitModelVariantOption(option)
        if labels[parts.baseId] == nil {
            order.append(parts.baseId)
            labels[parts.baseId] = parts.baseLabel
            variants[parts.baseId] = [:]
        }
        if let effort = parts.effort {
            variants[parts.baseId]?[effort] = option.id
        } else {
            baseModels.insert(parts.baseId)
            labels[parts.baseId] = parts.baseLabel
        }
        if option.label.hasSuffix(" (default)") {
            defaults[parts.baseId] = option.id
        }
    }

    return order.map { baseId in
        let familyVariants = variants[baseId] ?? [:]
        let levels = EffortLevel.allCases.filter { familyVariants[$0] != nil }
        let hasBase = baseModels.contains(baseId)
        let fallback = hasBase ? baseId : defaultEffortLevel(in: levels).flatMap { familyVariants[$0] }
        return ModelFamily(
            id: baseId,
            label: labels[baseId] ?? baseId,
            defaultModelId: defaults[baseId] ?? fallback ?? baseId,
            hasBaseModel: hasBase,
            variants: familyVariants
        )
    }
}

public func decomposeModelVariant(
    modelId: String?,
    options: [ModelOption]
) -> (baseId: String, effort: EffortLevel?) {
    guard let modelId, !modelId.isEmpty else { return ("", nil) }
    let families = groupModelVariants(options)
    for family in families {
        if let match = family.variants.first(where: { $0.value == modelId }) {
            return (family.id, family.availableEfforts.isEmpty ? nil : match.key)
        }
        if family.defaultModelId == modelId || family.id == modelId {
            return (family.id, family.hasBaseModel ? nil : family.defaultEffort)
        }
    }
    return (modelId, nil)
}

public func resolveModelVariant(
    baseId: String,
    effort: EffortLevel?,
    options: [ModelOption]
) -> String? {
    let trimmed = baseId.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !trimmed.isEmpty else { return nil }
    let families = groupModelVariants(options)
    guard let family = families.first(where: { $0.id == trimmed }) else {
        return trimmed
    }
    if let effort, let resolved = family.variants[effort] {
        return resolved
    }
    return family.hasBaseModel ? family.id : family.defaultModelId
}

public func providerUICapabilities(
    for provider: ProviderKind,
    selectedModelOrBase: String,
    catalog: ModelCatalog
) -> ProviderUICapabilities {
    var options = catalog.options(for: provider, including: selectedModelOrBase)
    var allowsUnspecified = true
    if provider.embedsEffortInModel {
        let families = groupModelVariants(options)
        options = families.map { ModelOption(id: $0.id, label: $0.label, efforts: $0.availableEfforts, defaultEffort: $0.defaultEffort) }
        allowsUnspecified = families.contains { $0.id == selectedModelOrBase && $0.hasBaseModel }
    }
    if !selectedModelOrBase.isEmpty, !options.contains(where: { $0.id == selectedModelOrBase }) {
        options.insert(ModelOption(id: selectedModelOrBase, label: selectedModelOrBase), at: 0)
    }
    let selected = options.first { $0.id == selectedModelOrBase }
    let efforts = selected?.efforts ?? []
    return ProviderUICapabilities(
        modelOptions: options,
        availableEfforts: efforts,
        defaultEffort: selected?.defaultEffort.flatMap { efforts.contains($0) ? $0 : nil },
        hasEffortMetadata: selected?.efforts != nil,
        allowsUnspecifiedEffort: allowsUnspecified,
        supportsFast: provider == .codex,
        supportsPermissionMode: true
    )
}

public struct OrderedModelOptions: Equatable, Sendable {
    public var recent: [ModelOption]
    public var others: [ModelOption]

    public init(recent: [ModelOption], others: [ModelOption]) {
        self.recent = recent
        self.others = others
    }

    public var isEmpty: Bool {
        recent.isEmpty && others.isEmpty
    }
}

/// Filters models by query and shows recently used models first in a separate group.
public func orderModelOptions(
    _ options: [ModelOption],
    recentIds: [String],
    query: String
) -> OrderedModelOptions {
    let tokens = query
        .trimmingCharacters(in: .whitespacesAndNewlines)
        .lowercased()
        .split(whereSeparator: { $0.isWhitespace })
        .map(String.init)

    let filtered: [ModelOption] = tokens.isEmpty ? options : options.filter { option in
        let haystack = "\(option.label.lowercased()) \(option.id.lowercased())"
        return tokens.allSatisfy { haystack.contains($0) }
    }

    let byId = Dictionary(uniqueKeysWithValues: filtered.map { ($0.id, $0) })
    var recent: [ModelOption] = []
    var seen: Set<String> = []
    for id in recentIds {
        if let option = byId[id], !seen.contains(id) {
            recent.append(option)
            seen.insert(id)
        }
    }
    let others = filtered.filter { !seen.contains($0.id) }
    return OrderedModelOptions(recent: recent, others: others)
}

/// Picks the most recently used model for the provider, or the first available model.
public func defaultModelId(
    for provider: ProviderKind,
    catalog: ModelCatalog,
    recentIds: [String]
) -> String {
    let options = providerUICapabilities(for: provider, selectedModelOrBase: "", catalog: catalog).modelOptions
    let validIds = Set(options.map(\.id))
    for id in recentIds where validIds.contains(id) {
        return id
    }
    return options.first?.id ?? ""
}

public struct ProjectItem: Codable, Equatable, Sendable, Identifiable {
    public var id: String
    public var name: String
    public var cwd: String
    public var additionalDirs: [String]?
    public var createdAt: String

    public init(
        id: String,
        name: String,
        cwd: String,
        additionalDirs: [String]? = nil,
        createdAt: String = ""
    ) {
        self.id = id
        self.name = name
        self.cwd = cwd
        self.additionalDirs = additionalDirs
        self.createdAt = createdAt
    }
}

public struct QuotaRow: Codable, Equatable, Sendable, Identifiable {
    public var tool: String
    public var window: String
    public var remaining: Double?
    public var reset: String?
    public var note: String?
    public var timeLeft: Double?

    public var id: String { "\(tool):\(window)" }

    enum CodingKeys: String, CodingKey {
        case tool, window, remaining, reset, note
        case timeLeft = "time_left"
    }
}

// Core state-root diagnostics from app.status, also available through shiori status.
public struct CoreStatus: Codable, Equatable, Sendable {
    public let stateRoot: String
    public let daemonInstanceId: String?
    public let capabilities: [String]?
    public let machineId: String
    public let version: String
    public let threads: Int
    public let ownThreads: Int
    public let otherThreads: Int
    public let archivedThreads: Int
    public let activeThreads: Int
    public let runningRecords: Int
    public let completionLogRows: Int
    public let webhookConfigured: Bool
    public let serveLockHeld: Bool

    enum CodingKeys: String, CodingKey {
        case stateRoot, daemonInstanceId, capabilities, machineId, version
        case threads = "sessions"
        case ownThreads = "ownSessions"
        case otherThreads = "otherSessions"
        case archivedThreads = "archivedSessions"
        case activeThreads = "activeSessions"
        case runningRecords, completionLogRows, webhookConfigured, serveLockHeld
    }

    // The last path component for compact displays such as the sidebar.
    public var stateRootName: String {
        let trimmed = stateRoot.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        return trimmed.isEmpty ? stateRoot : String(trimmed.split(separator: "/").last ?? "")
    }
}

public struct PromptAttachment: Codable, Equatable, Sendable {
    public let text: String?
    public let image: Data?

    public init(text: String) {
        self.text = text
        self.image = nil
    }

    public init(image: Data) {
        self.text = nil
        self.image = image
    }
}

public struct DraftPayload: Codable, Equatable, Sendable {
    public var prompt: String
    public var attachments: [PromptAttachment]?
    public var provider: ProviderKind
    public var model: String?
    public var effort: EffortLevel?
    public var fast: Bool?

    public init(
        prompt: String,
        provider: ProviderKind,
        model: String?,
        effort: EffortLevel? = nil,
        fast: Bool? = nil,
        attachments: [PromptAttachment]? = nil
    ) {
        self.prompt = prompt
        self.provider = provider
        self.model = model
        self.effort = effort
        self.fast = fast
        self.attachments = attachments
    }
}

public struct PermissionOption: Codable, Equatable, Sendable, Identifiable {
    public var optionId: String
    public var name: String
    public var kind: String?

    public var id: String { optionId }

    public func approvalLabel(_ language: UILanguage) -> String {
        switch kind {
        case "allow_once" where name == "Allow for this turn": UIString.allowThisTurn.text(language)
        case "allow_once" where ["Allow", "Allow once", "Approve"].contains(name): UIString.contentApprove.text(language)
        case "allow_always" where ["Always allow", "Allow always"].contains(name): UIString.allowAlways.text(language)
        case "reject_once" where ["Deny", "Deny once", "Reject", "Reject once", "Decline", "Cancel"].contains(name): UIString.contentDeny.text(language)
        case "reject_always" where ["Always deny", "Deny always", "Always reject", "Reject always"].contains(name):
            UIString.denyAlways.text(language)
        default: name
        }
    }

    public func approvalLabel(_ language: UILanguage, among options: [PermissionOption]) -> String {
        let label = approvalLabel(language)
        return options.contains { $0.name != name && $0.approvalLabel(language) == label } ? name : label
    }

    public init(optionId: String, name: String, kind: String? = nil) {
        self.optionId = optionId
        self.name = name
        self.kind = kind
    }
}

public enum JSONValue: Codable, Equatable, Sendable {
    case string(String)
    case number(Double)
    case bool(Bool)
    case array([JSONValue])
    case object([String: JSONValue])
    case null

    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        if container.decodeNil() {
            self = .null
        } else if let value = try? container.decode(Bool.self) {
            self = .bool(value)
        } else if let value = try? container.decode(Double.self) {
            self = .number(value)
        } else if let value = try? container.decode(String.self) {
            self = .string(value)
        } else if let value = try? container.decode([JSONValue].self) {
            self = .array(value)
        } else if let value = try? container.decode([String: JSONValue].self) {
            self = .object(value)
        } else {
            self = .null
        }
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        switch self {
        case .string(let v): try container.encode(v)
        case .number(let v): try container.encode(v)
        case .bool(let v): try container.encode(v)
        case .array(let v): try container.encode(v)
        case .object(let v): try container.encode(v)
        case .null: try container.encodeNil()
        }
    }

    public var formattedString: String {
        switch self {
        case .string(let v):
            return v
        case .null:
            return ""
        default:
            let encoder = JSONEncoder()
            encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
            if let data = try? encoder.encode(self), let text = String(data: data, encoding: .utf8) {
                return text
            }
            return String(describing: self)
        }
    }
}

public struct JudgeStatus: Codable, Equatable, Sendable {
    public let enabled: Bool
    public let available: Bool
}

public func publicApprovalModel(_ value: String?) -> String? {
    guard let value else { return nil }
    return [
        "gpt-6-luna", "gpt-5.4-mini", "gpt-5.4", "claude-haiku-4-5", "claude-haiku-4-5-20251001",
        "haiku", "sonnet", "opus", "gpt-4.1-mini", "gpt-4.1-nano", "gpt-4o-mini",
        "gemini-2.5-flash", "gemini-2.5-flash-lite"
    ].contains(value) ? value : "redacted"
}

public func validatedApprovalTimestamp(_ value: String?) -> String? {
    guard let value, value.utf8.count <= 40 else { return nil }
    let formatter = ISO8601DateFormatter()
    if formatter.date(from: value) != nil { return value }
    formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    return formatter.date(from: value) != nil ? value : nil
}

public struct ApprovalContext: Codable, Equatable, Sendable {
    public var justification: String?
    public var steps: [String]?
    public var script: String?
    public var scriptSteps: [String]?
    public var scriptNote: String?
}

public struct AgentEventItem: Codable, Equatable, Sendable, Identifiable {
    public var id: String
    public var type: String
    public var text: String?
    public var name: String?
    public var input: JSONValue?
    public var output: JSONValue?
    public var status: String?
    public var requestId: String?
    public var title: String?
    public var appName: String?
    public var bundleId: String?
    public var serverName: String?
    public var options: [PermissionOption]?
    public var decision: String?
    public var autoApproved: Bool?
    public var autoApprovedReason: String?
    public var reasonCode: String?
    public var model: String?
    public var command: String?
    public var latencyMs: Int?
    public var timestamp: String?
    public var outcome: String?
    public var approvalSummary: String?
    public var approvalReason: String?
    public var approvalDanger: Int?
    public var approvalDangerThreshold: Int?
    public var danger: ApprovalDanger? { ApprovalDanger(approvalDanger, threshold: approvalDangerThreshold) }
    public var approvalContext: ApprovalContext?
    public var approvalOperations: [String]?
    public var approvalSource: String?
    public var approvalRuleLines: [Int]?
    public var approvalOutcome: String?
    public var commandCandidates: [String]?
    public var message: String?
    public var kind: ErrorKind?
    public var resetAt: String?
    public var line: String?
    public var used: Int?
    public var size: Int?
    public var startedAt: String?
    public var subtype: String?
    public var prompt: String?
    public var sentAt: String?
    public var attachments: String?
    public var queueMessageId: String?

    public static func == (lhs: AgentEventItem, rhs: AgentEventItem) -> Bool {
        lhs.type == rhs.type
            && lhs.text == rhs.text
            && lhs.name == rhs.name
            && lhs.input == rhs.input
            && lhs.output == rhs.output
            && lhs.status == rhs.status
            && lhs.requestId == rhs.requestId
            && lhs.title == rhs.title
            && lhs.appName == rhs.appName
            && lhs.bundleId == rhs.bundleId
            && lhs.serverName == rhs.serverName
            && lhs.options == rhs.options
            && lhs.decision == rhs.decision
            && lhs.autoApproved == rhs.autoApproved
            && lhs.autoApprovedReason == rhs.autoApprovedReason
            && lhs.reasonCode == rhs.reasonCode
            && lhs.model == rhs.model
            && lhs.command == rhs.command
            && lhs.latencyMs == rhs.latencyMs
            && lhs.timestamp == rhs.timestamp
            && lhs.outcome == rhs.outcome
            && lhs.approvalSummary == rhs.approvalSummary
            && lhs.approvalReason == rhs.approvalReason
            && lhs.approvalDanger == rhs.approvalDanger
            && lhs.approvalDangerThreshold == rhs.approvalDangerThreshold
            && lhs.approvalContext == rhs.approvalContext
            && lhs.approvalOperations == rhs.approvalOperations
            && lhs.approvalSource == rhs.approvalSource
            && lhs.approvalRuleLines == rhs.approvalRuleLines
            && lhs.approvalOutcome == rhs.approvalOutcome
            && lhs.commandCandidates == rhs.commandCandidates
            && lhs.message == rhs.message
            && lhs.kind == rhs.kind
            && lhs.resetAt == rhs.resetAt
            && lhs.line == rhs.line
            && lhs.used == rhs.used
            && lhs.size == rhs.size
            && lhs.startedAt == rhs.startedAt
            && lhs.subtype == rhs.subtype
            && lhs.prompt == rhs.prompt
            && lhs.sentAt == rhs.sentAt
            && lhs.attachments == rhs.attachments
            && lhs.queueMessageId == rhs.queueMessageId
    }

    enum CodingKeys: String, CodingKey {
        case type, text, name, input, output, status
        case requestId, title, appName, bundleId, serverName, options, decision, autoApproved, autoApprovedReason, commandCandidates
        case reasonCode, model, command, latencyMs, timestamp, outcome, approvalSummary, approvalReason, approvalContext
        case approvalDanger, approvalDangerThreshold
        case approvalOperations, approvalSource, approvalRuleLines, approvalOutcome
        case message, kind, resetAt, line, used, size, startedAt
        case subtype, prompt, sentAt, attachments, queueMessageId
    }

    public init(
        id: String = UUID().uuidString,
        type: String,
        text: String? = nil,
        name: String? = nil,
        input: JSONValue? = nil,
        output: JSONValue? = nil,
        status: String? = nil,
        requestId: String? = nil,
        title: String? = nil,
        appName: String? = nil,
        bundleId: String? = nil,
        serverName: String? = nil,
        options: [PermissionOption]? = nil,
        decision: String? = nil,
        autoApproved: Bool? = nil,
        autoApprovedReason: String? = nil,
        reasonCode: String? = nil,
        model: String? = nil,
        command: String? = nil,
        latencyMs: Int? = nil,
        timestamp: String? = nil,
        outcome: String? = nil,
        commandCandidates: [String]? = nil,
        message: String? = nil,
        kind: ErrorKind? = nil,
        resetAt: String? = nil,
        line: String? = nil,
        used: Int? = nil,
        size: Int? = nil,
        startedAt: String? = nil,
        subtype: String? = nil,
        prompt: String? = nil,
        sentAt: String? = nil,
        attachments: String? = nil,
        queueMessageId: String? = nil
    ) {
        self.id = id
        self.type = type
        self.text = text
        self.name = name
        self.input = input
        self.output = output
        self.status = status
        self.requestId = requestId
        self.title = title
        self.appName = appName
        self.bundleId = bundleId
        self.serverName = serverName
        self.options = options
        self.decision = decision
        self.autoApproved = autoApproved
        self.autoApprovedReason = autoApprovedReason
        self.reasonCode = reasonCode
        self.model = model
        self.command = command
        self.latencyMs = latencyMs
        self.timestamp = timestamp
        self.outcome = outcome
        self.commandCandidates = commandCandidates
        self.message = message
        self.kind = kind
        self.resetAt = resetAt
        self.line = line
        self.used = used
        self.size = size
        self.startedAt = startedAt
        self.subtype = subtype
        self.prompt = prompt
        self.sentAt = sentAt
        self.attachments = attachments
        self.queueMessageId = queueMessageId
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.type = try c.decode(String.self, forKey: .type)
        self.text = try c.decodeIfPresent(String.self, forKey: .text)
        self.name = try c.decodeIfPresent(String.self, forKey: .name)
        self.input = try c.decodeIfPresent(JSONValue.self, forKey: .input)
        self.output = try c.decodeIfPresent(JSONValue.self, forKey: .output)
        self.status = try c.decodeIfPresent(String.self, forKey: .status)
        self.requestId = try c.decodeIfPresent(String.self, forKey: .requestId)
        self.title = try c.decodeIfPresent(String.self, forKey: .title)
        self.appName = try c.decodeIfPresent(String.self, forKey: .appName)
        self.bundleId = try c.decodeIfPresent(String.self, forKey: .bundleId)
        self.serverName = try c.decodeIfPresent(String.self, forKey: .serverName)
        self.options = try c.decodeIfPresent([PermissionOption].self, forKey: .options)
        self.decision = try c.decodeIfPresent(String.self, forKey: .decision)
        self.autoApproved = try c.decodeIfPresent(Bool.self, forKey: .autoApproved)
        self.autoApprovedReason = try c.decodeIfPresent(String.self, forKey: .autoApprovedReason)
        let code = try? c.decode(String.self, forKey: .reasonCode)
        self.reasonCode = code == "allowed" ? code : nil
        let modelValue = try? c.decode(String.self, forKey: .model)
        self.model = publicApprovalModel(modelValue)
        self.command = try? c.decode(String.self, forKey: .command)
        let latency = try? c.decode(Int.self, forKey: .latencyMs)
        self.latencyMs = latency.flatMap { (0...86_400_000).contains($0) ? $0 : nil }
        self.timestamp = validatedApprovalTimestamp(try? c.decode(String.self, forKey: .timestamp))
        let outcomeValue = try? c.decode(String.self, forKey: .outcome)
        self.outcome = outcomeValue.flatMap { ["decision_recorded", "response_sent", "completed", "outcome_unknown", "manual"].contains($0) ? $0 : nil }
        self.approvalSummary = try c.decodeIfPresent(String.self, forKey: .approvalSummary)
        self.approvalReason = try c.decodeIfPresent(String.self, forKey: .approvalReason)
        self.approvalContext = try c.decodeIfPresent(ApprovalContext.self, forKey: .approvalContext)
        self.approvalOperations = try c.decodeIfPresent([String].self, forKey: .approvalOperations)
        self.approvalSource = try c.decodeIfPresent(String.self, forKey: .approvalSource)
        if approvalSource != "secret" {
            let pair = ApprovalDanger(try? c.decode(Int.self, forKey: .approvalDanger),
                                      threshold: try? c.decode(Int.self, forKey: .approvalDangerThreshold))
            approvalDanger = pair?.score
            approvalDangerThreshold = pair?.threshold
        }
        self.approvalRuleLines = try c.decodeIfPresent([Int].self, forKey: .approvalRuleLines)
        self.approvalOutcome = try c.decodeIfPresent(String.self, forKey: .approvalOutcome)
        self.commandCandidates = try c.decodeIfPresent([String].self, forKey: .commandCandidates)
        self.message = try c.decodeIfPresent(String.self, forKey: .message)
        self.kind = try c.decodeIfPresent(ErrorKind.self, forKey: .kind)
        self.resetAt = try c.decodeIfPresent(String.self, forKey: .resetAt)
        self.line = try c.decodeIfPresent(String.self, forKey: .line)
        self.used = try c.decodeIfPresent(Int.self, forKey: .used)
        self.size = try c.decodeIfPresent(Int.self, forKey: .size)
        self.startedAt = try c.decodeIfPresent(String.self, forKey: .startedAt)
        self.subtype = try c.decodeIfPresent(String.self, forKey: .subtype)
        self.prompt = try c.decodeIfPresent(String.self, forKey: .prompt)
        self.sentAt = try c.decodeIfPresent(String.self, forKey: .sentAt)
        self.attachments = try c.decodeIfPresent(String.self, forKey: .attachments)
        self.queueMessageId = try c.decodeIfPresent(String.self, forKey: .queueMessageId)
        self.id = UUID().uuidString
    }
}

public struct TurnItem: Codable, Equatable, Sendable, Identifiable {
    public var id: String
    public var prompt: String
    public var attachments: [PromptAttachment]?
    public var sentAt: String
    public var events: [AgentEventItem]
    public var status: String
    public var errorKind: ErrorKind?
    public var error: String?
    public var errorResetAt: String?

    public init(
        id: String,
        prompt: String,
        attachments: [PromptAttachment]? = nil,
        sentAt: String,
        events: [AgentEventItem],
        status: String,
        errorKind: ErrorKind? = nil,
        error: String? = nil,
        errorResetAt: String? = nil
    ) {
        self.id = id
        self.prompt = prompt
        self.attachments = attachments
        self.sentAt = sentAt
        self.events = events
        self.status = status
        self.errorKind = errorKind
        self.error = error
        self.errorResetAt = errorResetAt
    }

    public var resolvedErrorKind: ErrorKind? {
        if let errorKind { return errorKind }
        if status == "error" { return .unknown }
        if status == "stopped" { return .canceled }
        return nil
    }
}

public struct QueuedMessage: Codable, Equatable, Sendable, Identifiable {
    public var id: String
    public var prompt: String
    public var attachments: [PromptAttachment]?
    public var createdAt: String

    public init(
        id: String,
        prompt: String,
        attachments: [PromptAttachment]? = nil,
        createdAt: String = ""
    ) {
        self.id = id
        self.prompt = prompt
        self.attachments = attachments
        self.createdAt = createdAt
    }
}

public struct ProjectRef: Codable, Equatable, Sendable {
    public var id: String
    public var name: String

    public init(id: String, name: String) {
        self.id = id
        self.name = name
    }
}

public struct SubagentLink: Codable, Equatable, Sendable, Identifiable {
    public var threadId: String
    public var parentTurnId: String
    public var launchStatus: String?
    public var error: String?
    public var requestId: String?
    public var id: String { threadId }

    enum CodingKeys: String, CodingKey {
        case threadId = "sessionId"
        case parentTurnId, launchStatus, error, requestId
    }

    public init(threadId: String, parentTurnId: String, launchStatus: String? = nil, error: String? = nil, requestId: String? = nil) {
        self.threadId = threadId
        self.parentTurnId = parentTurnId
        self.launchStatus = launchStatus
        self.error = error
        self.requestId = requestId
    }
}

/// Only explicit tool names and structured request IDs establish a spawn/child association.
public func subagentSpawnTools(links: [SubagentLink], events: [AgentEventItem]) -> [String: AgentEventItem] {
    // Older turns persist the original name.
    let spawnNames = ["spawn_subsession", "spawn_subagent"]
    var toolsByThreadId: [String: AgentEventItem] = [:]
    for link in links {
        guard let requestId = link.requestId, !requestId.isEmpty else { continue }
        if let tool = events.first(where: { event in
            guard event.type == "tool", let name = event.name,
                  spawnNames.contains(where: { tool in
                      name == tool || ["__", ".", "/", ":"].contains(where: { name.hasSuffix($0 + tool) })
                  }),
                  case .object(let input)? = event.input else { return false }
            return input["request_id"] == .string(requestId)
        }) {
            toolsByThreadId[link.threadId] = tool
        }
    }
    return toolsByThreadId
}

public struct CrashRecoveryInfo: Codable, Equatable, Sendable {
    public var originTurnId: String
    public var interruptedTurnId: String
    public var resumeTurnId: String?
    public var status: String
    public var attempts: Int
    public var maxAttempts: Int
    public var reason: String?
    public var error: String?
    public var updatedAt: String

    public init(
        originTurnId: String,
        interruptedTurnId: String,
        resumeTurnId: String? = nil,
        status: String,
        attempts: Int,
        maxAttempts: Int,
        reason: String? = nil,
        error: String? = nil,
        updatedAt: String
    ) {
        self.originTurnId = originTurnId
        self.interruptedTurnId = interruptedTurnId
        self.resumeTurnId = resumeTurnId
        self.status = status
        self.attempts = attempts
        self.maxAttempts = maxAttempts
        self.reason = reason
        self.error = error
        self.updatedAt = updatedAt
    }

    public var isManualRequired: Bool {
        status == "manual_required"
    }

    public func localizedError(_ language: UILanguage) -> String? {
        guard let error, !error.isEmpty else { return nil }
        guard language.resolved() == .japanese else { return error }
        switch reason {
        case "approval_resolved":
            return "承認した操作の結果は確認済みです。作業の状況を確認してから再開してください。"
        case "approval_outcome_unknown":
            return UIString.approvalOutcomeUnknown.text(language)
        case "waiting_permission":
            return "承認待ちの間に Shiori が終了したため、自動再開を一時停止しました。"
        case "retry_limit":
            return "自動再開の上限（\(maxAttempts)回）に達したため、再試行を停止しました。"
        case "resume_failed" where error == "The automatically resumed turn ended with an error.":
            return "自動再開したターンでエラーが発生しました。"
        default:
            return error
        }
    }

    public var isApprovalOutcomeUnknown: Bool {
        reason == "approval_outcome_unknown"
    }
}

public struct ThreadRef: Codable, Equatable, Hashable, Sendable {
    public let machineId: String
    public let threadId: String

    public init(machineId: String, threadId: String) {
        self.machineId = machineId
        self.threadId = threadId
    }

    public func matches(_ thread: ThreadItem) -> Bool {
        !machineId.isEmpty && !threadId.isEmpty && thread.id == threadId && thread.ref == self
            && (thread.ownerMachineId == nil || thread.ownerMachineId == machineId)
    }

    public func canOpen(in threads: [ThreadItem]) -> Bool {
        // The detail API addresses sessions by ID alone.
        let candidates = threads.filter { $0.id == threadId }
        return candidates.count == 1 && matches(candidates[0])
    }
}

public struct HandoffLink: Codable, Equatable, Hashable, Sendable {
    public let handoffId: String
    public let parent: ThreadRef
    public let child: ThreadRef

    public init(handoffId: String, parent: ThreadRef, child: ThreadRef) {
        self.handoffId = handoffId
        self.parent = parent
        self.child = child
    }
}

public struct ThreadItem: Codable, Equatable, Sendable, Identifiable {
    public var id: String
    public var shortId: String?
    public var title: String
    public var provider: ProviderKind
    public var model: String?
    public var effort: EffortLevel?
    public var fast: Bool?
    public var cwd: String
    public var additionalDirs: [String]?
    public var createdAt: String
    public var updatedAt: String
    public var status: ThreadStatus
    public var thinkingSince: String?
    public var runningTools: [AgentEventItem]?
    public var critConnection: URL?
    public var permissionMode: PermissionMode?
    public var archivedAt: String?
    public var providerSessionId: String?
    public var turns: [TurnItem]
    public var draft: DraftPayload?
    public var draftGeneration: UInt64?
    public var hasDraft: Bool?
    public var executionOwner: String?
    public var canStop: Bool?
    public var canAnswerPermission: Bool?
    public var canSteerQueued: Bool?
    // Older cores cannot steer runs they do not own.
    public var allowsQueuedSteer: Bool {
        canSteerQueued ?? (executionOwner != "cli")
    }
    public var currentTurnId: String?
    public var ownerDisplayName: String?
    public var ownerPrefix: String?
    public var sidebarSessionID: String { (ownerPrefix ?? "") + "#:" + displayShortId }
    public var ownerMachineId: String?
    public var readOnly: Bool
    public var archiveExpired: Bool
    public var lastTurnStatus: String?
    public var finishedTurnCount: Int?
    public var errorKind: ErrorKind?
    public var error: String?
    public var errorResetAt: String?
    public var project: ProjectRef?
    public var ref: ThreadRef?
    public var parentHandoff: HandoffLink?
    public var childHandoffs: [HandoffLink]?
    public var handoffFrom: String?
    public var handoffTo: [String]?
    public var forkFrom: String?
    public var rewindTurnId: String?
    public var forkTurnId: String?
    public var sidebarParentId: String? { forkFrom ?? subagentFrom }

    public var isForkDraft: Bool {
        rewindTurnId == nil && forkFrom != nil && forkTurnId != nil && (turns.last?.id == forkTurnId || (turns.isEmpty && status == .draft))
    }

    public var subagentFrom: String?
    public var subagentTo: [SubagentLink]?
    public var queuedMessages: [QueuedMessage]?
    public var queuedCount: Int?
    public var crashRecovery: CrashRecoveryInfo?

    public var effectiveQueuedCount: Int {
        queuedMessages?.count ?? queuedCount ?? 0
    }

    public var displayStatus: SessionStatus {
        if crashRecovery?.isApprovalOutcomeUnknown == true { return .outcomeUnknown }
        if crashRecovery?.isManualRequired == true { return .manualRecovery }
        if status == .idle, (turns.last?.status ?? lastTurnStatus) == "completed" { return .completed }
        return .run(status)
    }

    public var needsManualCrashResume: Bool {
        !readOnly && !isArchived && !status.isActive && crashRecovery?.isManualRequired == true && crashRecovery?.isApprovalOutcomeUnknown != true
    }

    public func approvalRecoveryOperation(requestId: String) -> String? {
        guard let recovery = crashRecovery, recovery.isApprovalOutcomeUnknown,
              let turn = turns.last(where: { $0.id == recovery.interruptedTurnId }),
              let event = turn.events.last(where: { $0.type == "permission" && $0.requestId == requestId }),
              event.approvalSource != "secret" else { return nil }
        // Use only the recorded approval. Nearby tool events may belong to other requests.
        return [event.command, event.approvalOperations?.joined(separator: "\n"), event.approvalSummary, event.title]
            .compactMap { $0 }.first { !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
    }

    public static let maxTitleLength = 80

    /// Normalizes session names the same way as internal/state.normalizeThreadTitle.
    /// Replaces line breaks and tabs with spaces, trims whitespace, and limits the result to 80 Unicode scalars.
    public static func normalizeTitle(_ raw: String) -> String {
        let singleLine = raw
            .replacingOccurrences(of: "\r\n", with: " ")
            .replacingOccurrences(of: "\n", with: " ")
            .replacingOccurrences(of: "\r", with: " ")
            .replacingOccurrences(of: "\t", with: " ")
        let trimmed = singleLine.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.unicodeScalars.count > maxTitleLength else {
            return trimmed
        }
        return String(trimmed.unicodeScalars.prefix(maxTitleLength))
    }

    /// Counts Unicode scalars after trimming whitespace, before truncating.
    public static func trimmedTitleLength(_ raw: String) -> Int {
        let singleLine = raw
            .replacingOccurrences(of: "\r\n", with: " ")
            .replacingOccurrences(of: "\n", with: " ")
            .replacingOccurrences(of: "\r", with: " ")
            .replacingOccurrences(of: "\t", with: " ")
        return singleLine.trimmingCharacters(in: .whitespacesAndNewlines).unicodeScalars.count
    }

    public var displayShortId: String {
        if let shortId, !shortId.isEmpty {
            return shortId
        }
        return String(id.prefix(2)).lowercased()
    }

    enum CodingKeys: String, CodingKey {
        case id, shortId, title, provider, model, effort, fast, cwd, additionalDirs
        case createdAt, updatedAt, status, permissionMode, archivedAt
        case providerSessionId, turns, draft, draftGeneration, hasDraft
        case executionOwner, canStop, canAnswerPermission, canSteerQueued, currentTurnId
        case ownerDisplayName, ownerPrefix, ownerMachineId, readOnly, archiveExpired, lastTurnStatus, finishedTurnCount
        case errorKind, error, errorResetAt, project
        case ref, parentHandoff, childHandoffs
        case handoffFrom, handoffTo, queuedMessages, queuedCount
        case forkFrom, forkTurnId, rewindTurnId
        case subagentFrom, subagentTo
        case thinkingSince, runningTools, critConnection
        case crashRecovery
    }

    public init(
        id: String,
        shortId: String? = nil,
        title: String,
        provider: ProviderKind,
        model: String? = nil,
        effort: EffortLevel? = nil,
        fast: Bool? = nil,
        cwd: String,
        additionalDirs: [String]? = nil,
        createdAt: String,
        updatedAt: String,
        status: ThreadStatus,
        permissionMode: PermissionMode? = nil,
        archivedAt: String? = nil,
        providerSessionId: String? = nil,
        turns: [TurnItem] = [],
        draft: DraftPayload? = nil,
        draftGeneration: UInt64? = nil,
        ownerMachineId: String? = nil,
        readOnly: Bool = false,
        archiveExpired: Bool = false,
        lastTurnStatus: String? = nil,
        errorKind: ErrorKind? = nil,
        error: String? = nil,
        errorResetAt: String? = nil,
        project: ProjectRef? = nil,
        handoffFrom: String? = nil,
        handoffTo: [String]? = nil,
        forkFrom: String? = nil,
        forkTurnId: String? = nil,
        rewindTurnId: String? = nil,
        subagentFrom: String? = nil,
        subagentTo: [SubagentLink]? = nil,
        queuedMessages: [QueuedMessage]? = nil,
        queuedCount: Int? = nil,
        crashRecovery: CrashRecoveryInfo? = nil,
        ref: ThreadRef? = nil,
        parentHandoff: HandoffLink? = nil,
        childHandoffs: [HandoffLink]? = nil
    ) {
        self.id = id
        self.shortId = shortId
        self.title = title
        self.provider = provider
        self.model = model
        self.effort = effort
        self.fast = fast
        self.cwd = cwd
        self.additionalDirs = additionalDirs
        self.createdAt = createdAt
        self.updatedAt = updatedAt
        self.status = status
        self.permissionMode = permissionMode
        self.archivedAt = archivedAt
        self.providerSessionId = providerSessionId
        self.turns = turns
        self.draft = draft
        self.draftGeneration = draftGeneration
        self.hasDraft = nil
        self.executionOwner = nil
        self.canStop = nil
        self.canAnswerPermission = nil
        self.canSteerQueued = nil
        self.currentTurnId = nil
        self.ownerMachineId = ownerMachineId
        self.readOnly = readOnly
        self.archiveExpired = archiveExpired
        self.lastTurnStatus = lastTurnStatus
        self.finishedTurnCount = nil
        self.errorKind = errorKind
        self.error = error
        self.errorResetAt = errorResetAt
        self.project = project
        self.ref = ref
        self.parentHandoff = parentHandoff
        self.childHandoffs = childHandoffs
        self.handoffFrom = handoffFrom
        self.handoffTo = handoffTo
        self.forkFrom = forkFrom
        self.forkTurnId = forkTurnId
        self.rewindTurnId = rewindTurnId
        self.subagentFrom = subagentFrom
        self.subagentTo = subagentTo
        self.queuedMessages = queuedMessages
        self.queuedCount = queuedCount
        self.crashRecovery = crashRecovery
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decode(String.self, forKey: .id)
        self.shortId = try c.decodeIfPresent(String.self, forKey: .shortId)
        self.title = try c.decode(String.self, forKey: .title)
        self.provider = try c.decode(ProviderKind.self, forKey: .provider)
        self.model = try c.decodeIfPresent(String.self, forKey: .model)
        self.effort = try c.decodeIfPresent(EffortLevel.self, forKey: .effort)
        self.fast = try c.decodeIfPresent(Bool.self, forKey: .fast)
        self.cwd = try c.decodeIfPresent(String.self, forKey: .cwd) ?? ""
        self.additionalDirs = try c.decodeIfPresent([String].self, forKey: .additionalDirs)
        self.createdAt = try c.decodeIfPresent(String.self, forKey: .createdAt) ?? ""
        self.updatedAt = try c.decode(String.self, forKey: .updatedAt)
        self.status = try c.decode(ThreadStatus.self, forKey: .status)
        self.thinkingSince = try c.decodeIfPresent(String.self, forKey: .thinkingSince)
        self.runningTools = try c.decodeIfPresent([AgentEventItem].self, forKey: .runningTools)
        self.critConnection = try c.decodeIfPresent(URL.self, forKey: .critConnection)
        self.permissionMode = try c.decodeIfPresent(PermissionMode.self, forKey: .permissionMode)
        self.archivedAt = try c.decodeIfPresent(String.self, forKey: .archivedAt)
        self.providerSessionId = try c.decodeIfPresent(String.self, forKey: .providerSessionId)
        self.turns = try c.decodeIfPresent([TurnItem].self, forKey: .turns) ?? []
        self.draft = try c.decodeIfPresent(DraftPayload.self, forKey: .draft)
        self.draftGeneration = try c.decodeIfPresent(UInt64.self, forKey: .draftGeneration)
        self.hasDraft = try c.decodeIfPresent(Bool.self, forKey: .hasDraft)
        self.executionOwner = try c.decodeIfPresent(String.self, forKey: .executionOwner)
        self.canStop = try c.decodeIfPresent(Bool.self, forKey: .canStop)
        self.canAnswerPermission = try c.decodeIfPresent(Bool.self, forKey: .canAnswerPermission)
        self.canSteerQueued = try c.decodeIfPresent(Bool.self, forKey: .canSteerQueued)
        self.currentTurnId = try c.decodeIfPresent(String.self, forKey: .currentTurnId)
        ownerDisplayName = try c.decodeIfPresent(String.self, forKey: .ownerDisplayName)
        ownerPrefix = try c.decodeIfPresent(String.self, forKey: .ownerPrefix)
        self.ownerMachineId = try c.decodeIfPresent(String.self, forKey: .ownerMachineId)
        self.readOnly = try c.decodeIfPresent(Bool.self, forKey: .readOnly) ?? false
        self.archiveExpired = try c.decodeIfPresent(Bool.self, forKey: .archiveExpired) ?? false
        self.lastTurnStatus = try c.decodeIfPresent(String.self, forKey: .lastTurnStatus)
        self.finishedTurnCount = try c.decodeIfPresent(Int.self, forKey: .finishedTurnCount)
        self.errorKind = try c.decodeIfPresent(ErrorKind.self, forKey: .errorKind)
        self.error = try c.decodeIfPresent(String.self, forKey: .error)
        self.errorResetAt = try c.decodeIfPresent(String.self, forKey: .errorResetAt)
        self.project = try c.decodeIfPresent(ProjectRef.self, forKey: .project)
        self.ref = try c.decodeIfPresent(ThreadRef.self, forKey: .ref)
        self.parentHandoff = try c.decodeIfPresent(HandoffLink.self, forKey: .parentHandoff)
        self.childHandoffs = try c.decodeIfPresent([HandoffLink].self, forKey: .childHandoffs)
        self.handoffFrom = try c.decodeIfPresent(String.self, forKey: .handoffFrom)
        self.handoffTo = try c.decodeIfPresent([String].self, forKey: .handoffTo)
        self.forkFrom = try c.decodeIfPresent(String.self, forKey: .forkFrom)
        self.rewindTurnId = try c.decodeIfPresent(String.self, forKey: .rewindTurnId)
        self.forkTurnId = try c.decodeIfPresent(String.self, forKey: .forkTurnId)
        self.subagentFrom = try c.decodeIfPresent(String.self, forKey: .subagentFrom)
        self.subagentTo = try c.decodeIfPresent([SubagentLink].self, forKey: .subagentTo)
        self.queuedMessages = try c.decodeIfPresent([QueuedMessage].self, forKey: .queuedMessages)
        self.queuedCount = try c.decodeIfPresent(Int.self, forKey: .queuedCount)
        self.crashRecovery = try c.decodeIfPresent(CrashRecoveryInfo.self, forKey: .crashRecovery)
    }

    public var resolvedErrorKind: ErrorKind? {
        if let errorKind { return errorKind }
        if let turnKind = turns.last?.resolvedErrorKind, status == .error || status == .stopped {
            return turnKind
        }
        if status == .error { return .unknown }
        if status == .stopped { return .canceled }
        return nil
    }

    public var resolvedErrorMessage: String? {
        if let error, !error.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return error
        }
        if let turnError = turns.last?.error, !turnError.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return turnError
        }
        if let eventError = turns.last?.events.last(where: { $0.type == "error" && !($0.message?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true) })?.message {
            return eventError
        }
        return nil
    }

    public var resolvedErrorResetAt: String? {
        if let errorResetAt, !errorResetAt.isEmpty { return errorResetAt }
        if let turnReset = turns.last?.errorResetAt, !turnReset.isEmpty { return turnReset }
        if let eventReset = turns.last?.events.last(where: { $0.type == "error" && !($0.resetAt?.isEmpty ?? true) })?.resetAt {
            return eventReset
        }
        return nil
    }

    public var effectivePermissionMode: PermissionMode {
        PermissionMode.displayed(stored: permissionMode, provider: provider)
    }

    public var isArchived: Bool {
        guard let archivedAt else { return false }
        return !archivedAt.isEmpty
    }

    public static func archiveRetentionDays() -> Double {
        guard let raw = ProcessInfo.processInfo.environment["SHIORI_ARCHIVE_RETENTION_DAYS"],
              let value = Double(raw.trimmingCharacters(in: .whitespacesAndNewlines)), value.isFinite, value > 0 else { return 30 }
        return value
    }

    public func archiveDaysRemaining(retentionDays: Double = ThreadItem.archiveRetentionDays(), now: Date = Date()) -> Int? {
        guard let archivedAt, let date = parseISO8601Date(archivedAt) else { return nil }
        let elapsed = now.timeIntervalSince(date)
        let remainingDays = ceil(retentionDays - elapsed / 86_400.0)
        return Int(exactly: max(0, remainingDays))
    }

    public var isEmptyDraft: Bool {
        guard parentHandoff == nil, rewindTurnId == nil, forkFrom == nil, !isArchived, !readOnly, status == .draft, turns.isEmpty, lastTurnStatus == nil else {
            return false
        }
        if let draft {
            return draft.prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                && draft.attachments?.isEmpty != false
        }
        guard hasDraft != true else { return false }
        // Match both the current placeholder and the title stored by older versions.
        return title == "Untitled draft" || title == "\u{7121}\u{984C}\u{306E}\u{4E0B}\u{66F8}\u{304D}"
    }

    public var normalizedCwd: String {
        normalizeDirectoryPath(cwd)
    }
}

public func parseShioriThreadURL(_ url: URL) -> String? {
    guard url.scheme?.lowercased() == "shiori",
          ["thread", "session"].contains(url.host?.lowercased() ?? ""),
          url.user == nil, url.password == nil, url.port == nil,
          url.query == nil, url.fragment == nil else {
        return nil
    }
    let parts = url.pathComponents.filter { $0 != "/" }
    guard parts.count == 1 else { return nil }
    let id = parts[0]
    guard isValidShioriID(id) || qualifiedSessionRef(id) != nil else { return nil }
    return id
}

public func qualifiedSessionRef(_ text: String, allowEmptyID: Bool = false) -> (prefix: String, id: String)? {
    guard let marker = text.range(of: "#:") else { return nil }
    let prefix = text[..<marker.lowerBound]
    let id = String(text[marker.upperBound...])
    guard prefix.utf8.count <= 2, prefix.allSatisfy({ $0.isASCII && ($0.isLetter || $0.isNumber) }),
          isValidShioriID(id) || (allowEmptyID && id.isEmpty) else { return nil }
    return (prefix.lowercased(), id)
}

public func resolveSessionLink(_ text: String, threads: [ThreadItem]) -> SessionLinkResolution {
    guard let ref = qualifiedSessionRef(text) else { return resolveSessionLink(text, ids: threads.map(\.id)) }
    if ref.prefix.isEmpty { return resolveSessionLink(ref.id, ids: threads.map(\.id)) }
    let candidates = threads.filter { $0.ownerPrefix == ref.prefix }
    guard Set(candidates.map(\.ownerMachineId)).count <= 1 else { return .ambiguous }
    return resolveSessionLink(ref.id, ids: candidates.map(\.id))
}

public enum SessionLinkResolution: Equatable {
    case found(String)
    case missing
    case ambiguous
}

public func resolveSessionLink(_ id: String, ids: [String]) -> SessionLinkResolution {
    let matches = ids.filter { $0.lowercased().hasPrefix(id.lowercased()) }
    if matches.contains(id) { return .found(id) }
    let exact = matches.filter { $0.caseInsensitiveCompare(id) == .orderedSame }
    if exact.count == 1 { return .found(exact[0]) }
    if matches.isEmpty { return .missing }
    if matches.count != 1 { return .ambiguous }
    return .found(matches[0])
}

public func isValidShioriID(_ id: String) -> Bool {
    guard !id.isEmpty, id.count <= 128, let first = id.unicodeScalars.first else { return false }
    let isAlnum: (UnicodeScalar) -> Bool = { scalar in
        (scalar.value >= 0x30 && scalar.value <= 0x39)
            || (scalar.value >= 0x41 && scalar.value <= 0x5A)
            || (scalar.value >= 0x61 && scalar.value <= 0x7A)
    }
    guard isAlnum(first) else { return false }
    return id.unicodeScalars.allSatisfy { scalar in
        isAlnum(scalar) || scalar == "-" || scalar == "_"
    }
}

public func normalizeDirectoryPath(_ path: String) -> String {
    let trimmed = path.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !trimmed.isEmpty else { return "" }
    return URL(fileURLWithPath: trimmed).standardizedFileURL.path
}

public func findReusableEmptyDraft(in threads: [ThreadItem], cwd: String) -> ThreadItem? {
    let target = normalizeDirectoryPath(cwd)
    return threads.first { $0.isEmptyDraft && $0.normalizedCwd == target }
}

public func parseISO8601Date(_ raw: String) -> Date? {
    let withFrac = ISO8601DateFormatter()
    withFrac.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    if let date = withFrac.date(from: raw) { return date }
    let basic = ISO8601DateFormatter()
    basic.formatOptions = [.withInternetDateTime]
    return basic.date(from: raw)
}

/// Returns a date label when the day changes between turns.
/// The first turn and turns on the same day need no separator.
public func turnDateDividerLabel(previousSentAt: String?, currentSentAt: String) -> String? {
    guard let current = parseISO8601Date(currentSentAt),
          let previousISO = previousSentAt,
          let previous = parseISO8601Date(previousISO) else { return nil }
    guard !Calendar.current.isDate(previous, inSameDayAs: current) else { return nil }
    let style = Date.FormatStyle.dateTime.year().month().day().weekday(.wide)
    return current.formatted(UILanguage.stored().resolved() == .japanese ? style.locale(Locale(identifier: "ja_JP")) : style)
}

public struct UsageSummary: Equatable, Sendable {
    public var used: Int
    public var size: Int?

    public init(used: Int, size: Int? = nil) {
        self.used = used
        self.size = size
    }

    public var displayText: String {
        let formatter = NumberFormatter()
        formatter.numberStyle = .decimal
        let usedText = formatter.string(from: NSNumber(value: used)) ?? "\(used)"
        if let size, size > 0 {
            let sizeText = formatter.string(from: NSNumber(value: size)) ?? "\(size)"
            let percent = Int((Double(used) / Double(size) * 100.0).rounded())
            return String(format: UIString.sharedUsageFull.text(UILanguage.stored()), usedText, sizeText, Int64(percent))
        }
        return String(format: UIString.sharedUsage.text(UILanguage.stored()), usedText)
    }
}

public struct SteerEventItem: Equatable, Sendable, Identifiable {
    public var id: String
    public var prompt: String
    public var attachments: [PromptAttachment]?
    public var sentAt: String?
    public var queueMessageId: String?

    public init(id: String, prompt: String, attachments: [PromptAttachment]? = nil, sentAt: String? = nil, queueMessageId: String? = nil) {
        self.id = id
        self.prompt = prompt
        self.attachments = attachments
        self.sentAt = sentAt
        self.queueMessageId = queueMessageId
    }
}

public struct TurnResponseSegment: Equatable, Sendable {
    public var steer: SteerEventItem?
    public var messages: [AgentEventItem]

    public init(steer: SteerEventItem? = nil, messages: [AgentEventItem] = []) {
        self.steer = steer
        self.messages = messages
    }
}

public enum PlanEntryStatus: String, Codable, Equatable, Sendable {
    case pending
    case inProgress = "in_progress"
    case completed

    public init(rawStatus: String?) {
        switch (rawStatus ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "completed", "done":
            self = .completed
        case "in_progress", "inprogress", "running":
            self = .inProgress
        default:
            self = .pending
        }
    }
}

public struct PlanEntry: Equatable, Sendable, Identifiable {
    public var id: Int
    public var content: String
    public var status: PlanEntryStatus
    public var priority: String?

    public init(id: Int, content: String, status: PlanEntryStatus, priority: String? = nil) {
        self.id = id
        self.content = content
        self.status = status
        self.priority = priority
    }
}

public struct OrganizedTurn: Equatable, Sendable {
    public var messages: [AgentEventItem]
    public var segments: [TurnResponseSegment]
    public var activity: [AgentEventItem]
    public var thought: String?
    public var planEntries: [PlanEntry]
    public var usage: UsageSummary?
    public var otherRaw: [String]

    public init(
        messages: [AgentEventItem],
        segments: [TurnResponseSegment],
        activity: [AgentEventItem],
        thought: String?,
        planEntries: [PlanEntry] = [],
        usage: UsageSummary?,
        otherRaw: [String]
    ) {
        self.messages = messages
        self.segments = segments
        self.activity = activity
        self.thought = thought
        self.planEntries = planEntries
        self.usage = usage
        self.otherRaw = otherRaw
    }
}

/// Summarizes the contents of the collapsed activity row.
/// Only tools and errors appear here. Thoughts have their own block.
/// Returns nil for an empty row so it keeps the default "Activity" label.
public func activitySummaryLabel(_ organized: OrganizedTurn) -> String? {
    var parts: [String] = []
    let tools = organized.activity.filter { $0.type == "tool" }
    if !tools.isEmpty {
        parts.append(tools.count == 1 ? UIString.sharedOneCommandSearch.text(UILanguage.stored()) : String(format: UIString.sharedCommandSearches.text(UILanguage.stored()), Int64(tools.count)))
    }
    let errors = organized.activity.filter { $0.type == "error" }
    if !errors.isEmpty {
        parts.append(errors.count == 1 ? UIString.sharedOneError.text(UILanguage.stored()) : String(format: UIString.sharedErrors.text(UILanguage.stored()), Int64(errors.count)))
    }
    guard !parts.isEmpty else { return nil }
    return parts.joined(separator: " · ")
}

public func turnRenderIdentity(_ turn: TurnItem) -> String {
    let stamp = turn.events.map { event in
        [event.type, event.subtype, event.text, event.prompt, event.status, event.name, event.kind?.rawValue, event.message, event.resetAt, event.line, event.autoApprovedReason, event.decision, event.reasonCode, event.model, event.command, event.timestamp, event.outcome, event.latencyMs.map { String($0) }]
            .compactMap { $0 }
            .joined(separator: ":")
    }.joined(separator: "|")
    let errStamp = [turn.errorKind?.rawValue, turn.error, turn.errorResetAt].compactMap { $0 }.joined(separator: ":")
    return "\(turn.id)/\(turn.status)/\(errStamp)/\(turn.events.count)/\(stamp)"
}

private func unwrapSessionUpdateObject(from line: String) -> (kind: String, update: [String: Any])? {
    guard let data = line.data(using: .utf8),
          let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
        return nil
    }
    if let updateKind = obj["sessionUpdate"] as? String {
        return (updateKind, obj)
    }
    if let params = obj["params"] as? [String: Any],
       let update = params["update"] as? [String: Any],
       let updateKind = update["sessionUpdate"] as? String {
        return (updateKind, update)
    }
    return nil
}

private func parsePlanEntries(from update: [String: Any]) -> [PlanEntry]? {
    guard let rawEntries = update["entries"] as? [Any] else { return nil }
    var parsed: [PlanEntry] = []
    parsed.reserveCapacity(rawEntries.count)
    for item in rawEntries {
        guard let dict = item as? [String: Any],
              let rawContent = dict["content"] as? String else { continue }
        let content = rawContent.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !content.isEmpty else { continue }
        let status = PlanEntryStatus(rawStatus: dict["status"] as? String)
        let rawPriority = (dict["priority"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines)
        let priority = (rawPriority?.isEmpty == false) ? rawPriority : nil
        parsed.append(PlanEntry(id: parsed.count, content: content, status: status, priority: priority))
    }
    // Only an explicitly empty entries array clears the plan.
    // Return nil for invalid snapshots (such as null or blank entries) to keep the previous plan.
    if parsed.isEmpty && !rawEntries.isEmpty { return nil }
    return parsed
}

public func organizeTurnEvents(_ events: [AgentEventItem], provider: ProviderKind? = nil) -> OrganizedTurn {
    var messages: [AgentEventItem] = []
    var segments: [TurnResponseSegment] = [TurnResponseSegment(steer: nil, messages: [])]
    var activity: [AgentEventItem] = []
    var thoughts: [String] = []
    var planEntries: [PlanEntry] = []
    var otherRaw: [String] = []
    var usage: UsageSummary?
    let decoder = JSONDecoder()
    let lastAgyTextIndex = provider == .agy ? events.lastIndex { $0.type == "text" && $0.text?.isEmpty == false } : nil
    for (index, event) in events.enumerated() {
        if event.type == "status" {
            continue
        }
        if event.type == "thought" {
            if let text = event.text, !text.isEmpty {
                thoughts.append(text)
            }
            continue
        }
        if event.type == "usage" {
            if let used = event.used {
                usage = UsageSummary(used: used, size: event.size)
            }
            continue
        }
        if event.type == "raw" {
            if event.subtype == "steer" {
                var parsedAttachments: [PromptAttachment]?
                if let rawAttachments = event.attachments,
                   let data = rawAttachments.data(using: .utf8) {
                    parsedAttachments = try? decoder.decode([PromptAttachment].self, from: data)
                }
                let steer = SteerEventItem(
                    id: event.id,
                    prompt: event.prompt ?? event.line ?? "",
                    attachments: parsedAttachments,
                    sentAt: event.sentAt,
                    queueMessageId: event.queueMessageId
                )
                segments.append(TurnResponseSegment(steer: steer, messages: []))
                continue
            }
            let line = event.line ?? ""
            if let (updateKind, updateObj) = unwrapSessionUpdateObject(from: line) {
                switch updateKind {
                case "agent_thought_chunk":
                    if let content = updateObj["content"] as? [String: Any],
                       content["type"] as? String == "text",
                       let text = content["text"] as? String {
                        thoughts.append(text)
                    }
                    continue
                case "usage_update":
                    if let used = updateObj["used"] as? Int {
                        usage = UsageSummary(used: used, size: updateObj["size"] as? Int)
                    }
                    continue
                case "plan":
                    if let entries = parsePlanEntries(from: updateObj) {
                        planEntries = entries
                    }
                    continue
                case "available_commands_update", "session_info_update":
                    continue
                default:
                    break
                }
            }
            otherRaw.append(line)
            continue
        }
        if event.type == "text" {
            var response = event
            // agy sends this warning as the last chunk of the answer, including in saved turns.
            if index == lastAgyTextIndex, let text = event.text,
               let notice = text.firstMatch(of: #/(?:^|\n)⚠[ \t]+(Individual quota reached\. Please upgrade your subscription to increase your limits\. Resets in ((?:[0-9]+[hms])+)\.)\s*$/#) {
                activity.append(AgentEventItem(
                    id: event.id, type: "error", message: String(notice.1), kind: .usageLimit, resetAt: String(notice.2)
                ))
                response.text = String(text[..<notice.range.lowerBound])
                if response.text?.isEmpty == true { continue }
            }
            messages.append(response)
            segments[segments.count - 1].messages.append(response)
        } else {
            activity.append(event)
        }
    }
    return OrganizedTurn(
        messages: messages,
        segments: segments,
        activity: activity,
        thought: thoughts.isEmpty ? nil : thoughts.joined(),
        planEntries: planEntries,
        usage: usage,
        otherRaw: otherRaw
    )
}

// MARK: - Handoff

/// How to hand a thread off to another provider.
/// - standard: Ask the parent thread for a handoff note before continuing.
/// - quick: Pass only the most recent turns to the new thread.
public enum HandoffMode: String, CaseIterable, Equatable, Sendable, Identifiable {
    case standard
    case quick

    public var id: String { rawValue }

    public var label: String {
        switch self {
        case .standard: UIString.sharedHandoffStandard.text(UILanguage.stored())
        case .quick: UIString.sharedHandoffQuick.text(UILanguage.stored())
        }
    }
}

/// Initial handoff sheet settings based on the parent's provider and error state.
public struct HandoffSheetConfig: Equatable, Sendable {
    /// Other providers available for the handoff.
    public let childProviders: [ProviderKind]
    /// Explains why the handoff note is unavailable for an Antigravity parent.
    public let memoEnabled: Bool
    public let memoNote: String?
    /// The mode selected when the sheet opens.
    public let defaultMode: HandoffMode

    public init(
        childProviders: [ProviderKind],
        memoEnabled: Bool,
        memoNote: String?,
        defaultMode: HandoffMode? = nil
    ) {
        self.childProviders = childProviders
        self.memoEnabled = memoEnabled
        self.memoNote = memoNote
        self.defaultMode = defaultMode ?? (memoEnabled ? .standard : .quick)
    }
}

public func handoffSheetConfig(
    parentProvider: ProviderKind,
    parentErrorKind: ErrorKind? = nil,
    preferredMode: HandoffMode? = nil,
    providers: [ProviderKind] = ProviderKind.allCases
) -> HandoffSheetConfig {
    let children = providers.filter { $0 != parentProvider && !$0.isDisabled }
    if parentProvider == .agy {
        return HandoffSheetConfig(
            childProviders: children,
            memoEnabled: false,
            memoNote: UIString.sharedHandoffAgy.text(UILanguage.stored()),
            defaultMode: .quick
        )
    }
    if parentErrorKind == .usageLimit {
        return HandoffSheetConfig(
            childProviders: children,
            memoEnabled: true,
            memoNote: UIString.sharedHandoffLimit.text(UILanguage.stored()),
            defaultMode: preferredMode ?? .quick
        )
    }
    return HandoffSheetConfig(
        childProviders: children,
        memoEnabled: true,
        memoNote: nil,
        defaultMode: preferredMode ?? .standard
    )
}

extension ThreadItem {
    /// Whether the last turn ended before completion due to an error or interruption.
    public var hasIncompleteLastTurn: Bool {
        if status == .error || status == .stopped {
            return true
        }
        if let lastStatus = turns.last?.status {
            return lastStatus == "error" || lastStatus == "stopped"
        }
        return false
    }
}

/// Resolves the instruction to pass to the new thread.
/// Quick handoffs fill in a blank instruction. Standard handoffs leave it unset.
public func resolvedHandoffPrompt(
    instruction: String,
    mode: HandoffMode,
    parent: ThreadItem
) -> String? {
    if !instruction.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
        return instruction
    }
    guard mode == .quick else { return nil }
    if parent.hasIncompleteLastTurn {
        return "Pick up the interrupted request from the last unfinished turn and complete it."
    }
    return "Continue the work from the most recent turns."
}

/// A parent or child link displayed in the thread detail view.
public struct HandoffLinkRow: Equatable, Sendable, Identifiable {
    /// ID of the linked thread.
    public let id: String
    /// True for links to a continuation, false for links to its source.
    public let toChild: Bool
    public let label: String
    /// Number of additional child threads. Hidden when zero.
    public let extraCount: Int

    public init(id: String, toChild: Bool, label: String, extraCount: Int) {
        self.id = id
        self.toChild = toChild
        self.label = label
        self.extraCount = extraCount
    }
}

/// Builds parent and child links, falling back to the ID when a title is unavailable.
public func handoffLinkRows(
    for thread: ThreadItem,
    titleFor: (String) -> String?
) -> [HandoffLinkRow] {
    func title(of id: String) -> String {
        if let title = titleFor(id), !title.isEmpty {
            return title
        }
        return id
    }
    var rows: [HandoffLinkRow] = []
    if let children = thread.handoffTo, !children.isEmpty {
        let latest = children[children.count - 1]
        let extra = children.count - 1
        let extraText = extra > 0 ? String(format: UIString.sharedMore.text(UILanguage.stored()), Int64(extra)) : ""
        rows.append(HandoffLinkRow(
            id: latest,
            toChild: true,
            label: String(format: UIString.sharedContinuedIn.text(UILanguage.stored()), title(of: latest), extraText),
            extraCount: extra
        ))
    }
    if let parent = thread.handoffFrom, !parent.isEmpty {
        rows.append(HandoffLinkRow(
            id: parent,
            toChild: false,
            label: String(format: UIString.sharedContinuedFrom.text(UILanguage.stored()), title(of: parent)),
            extraCount: 0
        ))
    }
    return rows
}

// MARK: - Skill Completion

public struct SkillOption: Codable, Equatable, Sendable, Identifiable {
    public var name: String
    public var description: String
    public var source: String
    public var path: String

    public var id: String { name }

    public init(name: String, description: String, source: String, path: String = "") {
        self.name = name
        self.description = description
        self.source = source
        self.path = path
    }
}

public struct SkillTriggerMatch: Equatable, Sendable {
    public var range: NSRange
    public var query: String
    public var trigger: Character

    public init(range: NSRange, query: String, trigger: Character) {
        self.range = range
        self.query = query
        self.trigger = trigger
    }
}

/// Returns the skill text shown in the composer.
public func skillInvocationText(name: String, provider: ProviderKind) -> String {
    switch provider {
    case .pi: "/skill:\(name)"
    case .codex, .claude, .cursor, .agy: "/\(name)"
    }
}

/// Finds the skill trigger before the cursor ("/", or "$" for Codex).
public func detectSkillTrigger(
    in text: String,
    cursorUTF16: Int,
    provider: ProviderKind
) -> SkillTriggerMatch? {
    let ns = text as NSString
    let clampedCursor = max(0, min(cursorUTF16, ns.length))
    guard clampedCursor > 0 else { return nil }

    let prefix = ns.substring(to: clampedCursor)
    let allowedTriggers: Set<Character> = provider == .codex ? ["/", "$"] : ["/"]

    // Scan backward to whitespace to find the start of the token at the cursor.
    var tokenStart = prefix.endIndex
    while tokenStart > prefix.startIndex {
        let prev = prefix.index(before: tokenStart)
        let ch = prefix[prev]
        if ch.isWhitespace || ch.isNewline {
            break
        }
        tokenStart = prev
    }
    guard tokenStart < prefix.endIndex else { return nil }
    let trigger = prefix[tokenStart]
    guard allowedTriggers.contains(trigger) else { return nil }

    var rawQuery = String(prefix[prefix.index(after: tokenStart)...])
    // Ignore queries that contain a slash so paths and URLs don't trigger skill completion.
    if rawQuery.contains("/") {
        return nil
    }
    if trigger == "/", provider == .pi, rawQuery.lowercased().hasPrefix("skill:") {
        rawQuery = String(rawQuery.dropFirst("skill:".count))
    }

    let startUTF16 = prefix[..<tokenStart].utf16.count
    let range = NSRange(location: startUTF16, length: clampedCursor - startUTF16)
    return SkillTriggerMatch(range: range, query: rawQuery, trigger: trigger)
}

/// Ranks matches by name prefix, name substring, and then description.
public func filterSkillOptions(_ skills: [SkillOption], query: String) -> [SkillOption] {
    let normalized = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    guard !normalized.isEmpty else { return skills }

    var prefixMatches: [SkillOption] = []
    var nameMatches: [SkillOption] = []
    var descMatches: [SkillOption] = []

    for skill in skills {
        let lowerName = skill.name.lowercased()
        if lowerName.hasPrefix(normalized) {
            prefixMatches.append(skill)
        } else if lowerName.contains(normalized) {
            nameMatches.append(skill)
        } else if skill.description.lowercased().contains(normalized) {
            descMatches.append(skill)
        }
    }
    return prefixMatches + nameMatches + descMatches
}

/// Inserts the selected skill in the provider's syntax and returns the new text and cursor position.
public func applySkillSelection(
    _ skill: SkillOption,
    match: SkillTriggerMatch,
    in text: String,
    provider: ProviderKind
) -> (text: String, cursorUTF16: Int) {
    let ns = text as NSString
    let safeLocation = max(0, min(match.range.location, ns.length))
    let safeLength = max(0, min(match.range.length, ns.length - safeLocation))
    let safeRange = NSRange(location: safeLocation, length: safeLength)

    let invocation = skillInvocationText(name: skill.name, provider: provider)
    let afterEnd = safeRange.location + safeRange.length
    var needsTrailingSpace = true
    if afterEnd < ns.length {
        let nextScalar = ns.character(at: afterEnd)
        if let scalar = UnicodeScalar(nextScalar), CharacterSet.whitespacesAndNewlines.contains(scalar) {
            needsTrailingSpace = false
        }
    }
    let insertion = needsTrailingSpace ? "\(invocation) " : invocation
    let updated = ns.replacingCharacters(in: safeRange, with: insertion)
    let nextCursor = safeRange.location + (insertion as NSString).length
    return (updated, nextCursor)
}

// MARK: - Running Activity

public func runningActivityEvents(_ events: [AgentEventItem]) -> [AgentEventItem] {
    var activity: [AgentEventItem] = []
    var thought = ""
    func appendThought() {
        defer { thought = "" }
        if !thought.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            activity.append(AgentEventItem(type: "thought", text: thought))
        }
    }

    for event in events {
        switch event.type {
        case "thought":
            thought += event.text ?? ""
        case "raw":
            if let (kind, update) = unwrapSessionUpdateObject(from: event.line ?? ""),
               kind == "agent_thought_chunk",
               let content = update["content"] as? [String: Any],
               content["type"] as? String == "text",
               let text = content["text"] as? String {
                thought += text
            }
        case "text":
            guard event.text?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false else { continue }
            appendThought()
            activity.append(event)
        case "tool", "permission", "error":
            appendThought()
            activity.append(event)
        default:
            continue
        }
    }
    appendThought()
    return activity
}

public struct RunningActivity: Equatable, Sendable {
    public var toolName: String
    public var command: String?
    public var detail: String?
    public var startedAt: Date?
    public var isWaitingReview: Bool
    public var reviewURL: URL?

    public var displayText: String {
        if isWaitingReview { return UIString.sharedWaitingCrit.text(UILanguage.stored()) }
        if let command { return runningCommandPreview(unwrapShellWrapper(command)) }
        if let detail { return "\(toolName) · \(runningCommandPreview(detail))" }
        return String(format: UIString.sharedRunningTool.text(UILanguage.stored()), toolName)
    }

    public init(
        toolName: String,
        command: String? = nil,
        detail: String? = nil,
        startedAt: Date? = nil,
        isWaitingReview: Bool = false,
        reviewURL: URL? = nil
    ) {
        self.toolName = toolName
        self.command = command
        self.detail = detail
        self.startedAt = startedAt
        self.isWaitingReview = isWaitingReview
        self.reviewURL = reviewURL
    }
}

public func thinkingStartedAt(for thread: ThreadItem) -> Date? {
    (thread.thinkingSince ?? thread.turns.last?.sentAt).flatMap(parseISO8601Date)
}

/// Applies the same rules to the latest turn in the detail view and running tools in the list.
public func runningActivity(for thread: ThreadItem) -> RunningActivity? {
    guard thread.status == .running else { return nil }
    let turn = thread.turns.last
    let runningEvents = (turn?.events ?? thread.runningTools ?? []).filter {
        $0.type == "tool" && ($0.status == "running" || $0.status == "in_progress")
    }
    guard let firstEvent = runningEvents.first else { return nil }
    let fallbackStart = turn.flatMap { parseISO8601Date($0.sentAt) }

    // A backgrounded crit run may only show a sleep and cat or tail command.
    // A daemon URL from the same turn also indicates a pending review.
    let connectionURL = thread.critConnection ?? latestCritWaitURL(in: turn)
    // Prefer pending reviews so the action to open the review stays visible even if
    // another tool such as swift test starts in the same turn.
    var oldestEvent = firstEvent
    var oldestStart = firstEvent.startedAt.flatMap(parseISO8601Date) ?? fallbackStart
    var reviewEvent: AgentEventItem?
    for event in runningEvents {
        if let start = event.startedAt.flatMap(parseISO8601Date) ?? fallbackStart,
           start < (oldestStart ?? .distantFuture) {
            oldestEvent = event
            oldestStart = start
        }
        guard let command = extractToolEventCommand(name: event.name, input: event.input) else { continue }
        var waiting = isCritReviewCommand(command)
        if !waiting, isCritWaitPollingCommand(command, hasCritConnection: connectionURL != nil) {
            waiting = true
        }
        if waiting {
            reviewEvent = event
        }
    }

    let event = reviewEvent ?? oldestEvent
    let command = extractToolEventCommand(name: event.name, input: event.input)
    let detail = command == nil ? extractToolEventDetail(event, cwd: thread.cwd) : nil
    let startedAt = event.startedAt.flatMap(parseISO8601Date) ?? fallbackStart
    let waitingReview = reviewEvent != nil
    let reviewURL = waitingReview
        ? (extractLocalReviewURL(from: event.output) ?? connectionURL)
        : nil
    return RunningActivity(
        toolName: event.name ?? UIString.sharedTool.text(UILanguage.stored()),
        command: command,
        detail: detail,
        startedAt: startedAt,
        isWaitingReview: waitingReview,
        reviewURL: reviewURL
    )
}

public func extractToolCommand(from input: JSONValue?) -> String? {
    guard let input else { return nil }
    switch input {
    case .string(let text):
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : trimmed
    case .object(let obj):
        for key in ["command", "cmd"] {
            if case .string(let text)? = obj[key] {
                let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
                if !trimmed.isEmpty { return trimmed }
            }
        }
        return nil
    default:
        return nil
    }
}

public func extractToolDetail(from input: JSONValue?) -> String? {
    guard case .object(let obj)? = input else { return nil }
    for key in ["path", "file_path", "pattern", "query", "url"] {
        if case .string(let text)? = obj[key] {
            let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty { return trimmed }
        }
    }
    return nil
}

/// Checks whether a shell command includes a crit invocation that waits for Finish Review.
public func isCritReviewCommand(_ command: String) -> Bool {
    let unwrapped = unwrapShellWrapper(command)
    let nonBlockingSubcommands: Set<String> = [
        "status", "comment", "share", "help", "version", "-h", "--help", "-v", "--version",
    ]
    for segment in splitCommandSegments(unwrapped) {
        let tokens = segment
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .split(whereSeparator: { $0.isWhitespace })
            .map(String.init)
        guard !tokens.isEmpty else { continue }
        var index = 0
        while index < tokens.count {
            let tok = tokens[index]
            if tok == "env" || tok == "nohup" || tok == "time" {
                index += 1
                continue
            }
            if tok.contains("="), !tok.hasPrefix("-"), !tok.hasPrefix("/") {
                index += 1
                continue
            }
            break
        }
        guard index < tokens.count else { continue }
        let executable = (tokens[index] as NSString).lastPathComponent
        guard executable == "crit" else { continue }

        var subcommand: String?
        var i = index + 1
        while i < tokens.count {
            let arg = tokens[i]
            if arg.hasPrefix(">") || arg.hasPrefix("<") || arg.hasPrefix("2>") || arg.hasPrefix("1>") || arg == "&" {
                i += 1
                continue
            }
            subcommand = arg
            break
        }
        if let sub = subcommand, nonBlockingSubcommands.contains(sub) {
            continue
        }
        return true
    }
    return false
}

private func unwrapShellWrapper(_ command: String) -> String {
    let trimmed = command.trimmingCharacters(in: .whitespacesAndNewlines)
    let pattern = #"^(?:/(?:usr/)?bin/)?(?:zsh|bash|sh)\s+-(?:[a-zA-Z]*c)\s+(.+)$"#
    guard let regex = try? NSRegularExpression(pattern: pattern, options: [.dotMatchesLineSeparators]),
          let match = regex.firstMatch(in: trimmed, range: NSRange(trimmed.startIndex..., in: trimmed)),
          let range = Range(match.range(at: 1), in: trimmed) else {
        return trimmed
    }
    var inner = String(trimmed[range]).trimmingCharacters(in: .whitespacesAndNewlines)
    if (inner.hasPrefix("\"") && inner.hasSuffix("\"")) || (inner.hasPrefix("'") && inner.hasSuffix("'")), inner.count >= 2 {
        inner = String(inner.dropFirst().dropLast())
    }
    return inner
}

private func splitCommandSegments(_ command: String) -> [String] {
    var segments: [String] = []
    var current = ""
    var inSingle = false
    var inDouble = false
    var escaped = false
    let chars = Array(command)
    var i = 0
    while i < chars.count {
        let ch = chars[i]
        if escaped {
            current.append(ch)
            escaped = false
            i += 1
            continue
        }
        if ch == "\\" && !inSingle {
            current.append(ch)
            escaped = true
            i += 1
            continue
        }
        if ch == "'" && !inDouble {
            inSingle.toggle()
            current.append(ch)
            i += 1
            continue
        }
        if ch == "\"" && !inSingle {
            inDouble.toggle()
            current.append(ch)
            i += 1
            continue
        }
        if !inSingle && !inDouble {
            if ch == ";" || ch == "\n" {
                segments.append(current)
                current = ""
                i += 1
                continue
            }
            if ch == "|" || ch == "&" {
                if i + 1 < chars.count && chars[i + 1] == ch {
                    segments.append(current)
                    current = ""
                    i += 2
                    continue
                }
                if ch == "|" {
                    segments.append(current)
                    current = ""
                    i += 1
                    continue
                }
            }
        }
        current.append(ch)
        i += 1
    }
    if !current.isEmpty {
        segments.append(current)
    }
    return segments
}

/// Extracts the daemon URL from the "Connected to crit daemon at ..." line in tool output.
public func critWaitConnectionURL(from output: JSONValue?) -> URL? {
    guard let output, output != .null else { return nil }
    let text = output.formattedString
    let pattern = #"Connected to crit daemon at (https?://(?:127\.0\.0\.1|localhost):\d+)"#
    guard let regex = try? NSRegularExpression(pattern: pattern),
          let match = regex.firstMatch(in: text, range: NSRange(text.startIndex..., in: text)),
          let range = Range(match.range(at: 1), in: text) else {
        return nil
    }
    return URL(string: String(text[range]))
}

/// Extracts the crit session ID from tool output such as "... (session xxxx)".
public func critWaitSessionID(from output: JSONValue?) -> String? {
    guard let output, output != .null else { return nil }
    let text = output.formattedString
    let pattern = #"Connected to crit daemon at \S+ \(session ([0-9A-Za-z]+)\)"#
    guard let regex = try? NSRegularExpression(pattern: pattern),
          let match = regex.firstMatch(in: text, range: NSRange(text.startIndex..., in: text)),
          let range = Range(match.range(at: 1), in: text) else {
        return nil
    }
    return String(text[range])
}

/// Searches backward for the latest crit daemon URL in the same turn.
public func latestCritWaitURL(in turn: TurnItem?) -> URL? {
    guard let turn else { return nil }
    for event in turn.events.reversed() {
        if let url = critWaitConnectionURL(from: event.output) { return url }
    }
    return nil
}

/// Detects commands that monitor a background crit run using sleep and cat or tail.
/// The command may omit crit itself when the process was backgrounded to avoid a timeout.
/// Pass hasCritConnection as true when the same turn includes a daemon connection log,
/// so the monitor can use a different filename.
public func isCritWaitPollingCommand(_ command: String, hasCritConnection: Bool) -> Bool {
    let lower = command.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    guard lower.contains("sleep") else { return false }
    let watchesFile = lower.contains("cat ") || lower.contains("tail ")
    if hasCritConnection {
        return watchesFile
    }
    return lower.contains("crit") && watchesFile
}

/// Returns recovery instructions when a turn stops while waiting for crit review.
/// This can happen if the turn is canceled during the monitoring loop.
public func critWaitRecoveryHint(in turn: TurnItem?) -> String? {
    guard let turn, turn.status == "stopped" else { return nil }
    let hasConnection = turn.events.contains { critWaitConnectionURL(from: $0.output) != nil }
    var sessionID: String?
    var watchFile: String?
    var hadCritWait = false
    for event in turn.events {
        if critWaitConnectionURL(from: event.output) != nil {
            hadCritWait = true
            if let id = critWaitSessionID(from: event.output) { sessionID = id }
        }
        guard event.type == "tool",
              let command = extractToolEventCommand(name: event.name, input: event.input) else { continue }
        if isCritReviewCommand(command) {
            hadCritWait = true
            continue
        }
        guard isCritWaitPollingCommand(command, hasCritConnection: hasConnection) else { continue }
        hadCritWait = true
        if watchFile == nil {
            let pattern = #"(?:cat|tail)\s+(/tmp/\S*crit\S*)"#
            if let regex = try? NSRegularExpression(pattern: pattern, options: [.caseInsensitive]),
               let match = regex.firstMatch(in: command, range: NSRange(command.startIndex..., in: command)),
               let range = Range(match.range(at: 1), in: command) {
                watchFile = String(command[range])
            }
        }
    }
    guard hadCritWait else { return nil }
    var hint = UIString.sharedCritStopped.text(UILanguage.stored())
    if let sessionID {
        hint += String(format: UIString.sharedCritCommand.text(UILanguage.stored()), sessionID)
    }
    if let watchFile {
        hint += String(format: UIString.sharedCritFile.text(UILanguage.stored()), watchFile)
    }
    return hint
}

/// Extracts a localhost review URL from tool output.
public func extractLocalReviewURL(from output: JSONValue?) -> URL? {
    guard let output, output != .null else { return nil }
    let text = output.formattedString
    let pattern = #"https?://(?:127\.0\.0\.1|localhost):\d+(?:/[^\s"'<>\uFF09)]*)?"#
    guard let regex = try? NSRegularExpression(pattern: pattern),
          let match = regex.firstMatch(in: text, range: NSRange(text.startIndex..., in: text)),
          let range = Range(match.range, in: text) else {
        return nil
    }
    var raw = String(text[range])
    while let last = raw.last, [".", ",", ";", ":", "\u{3002}", "\u{3001}"].contains(String(last)) {
        raw.removeLast()
    }
    return URL(string: raw)
}

public func formatElapsedDuration(_ interval: TimeInterval) -> String {
    let total = max(0, Int(interval))
    let hours = total / 3600
    let minutes = (total % 3600) / 60
    let seconds = total % 60
    if hours > 0 {
        return String(format: "%dh %02dm", hours, minutes)
    }
    if minutes > 0 {
        return String(format: "%dm %02ds", minutes, seconds)
    }
    return "\(seconds)s"
}

public func runningCommandPreview(_ text: String, maxLength: Int = 120) -> String {
    let singleLine = text
        .replacingOccurrences(of: "\r\n", with: " ")
        .replacingOccurrences(of: "\n", with: " ")
        .replacingOccurrences(of: "\t", with: " ")
        .split(whereSeparator: { $0.isWhitespace })
        .joined(separator: " ")
    guard singleLine.count > maxLength, maxLength > 1 else {
        return singleLine
    }
    return String(singleLine.prefix(maxLength - 1)) + "…"
}

// MARK: - Last Model Settings

public struct LastModelSettings: Codable, Equatable, Sendable {
    public var provider: ProviderKind
    public var model: String?
    public var effort: EffortLevel?
    public var hasExplicitEffort: Bool
    public var fast: Bool
    public var permissionMode: PermissionMode?

    public init(
        provider: ProviderKind,
        model: String? = nil,
        effort: EffortLevel? = nil,
        hasExplicitEffort: Bool = true,
        fast: Bool = false,
        permissionMode: PermissionMode? = nil
    ) {
        self.provider = provider
        self.model = model
        self.effort = effort
        self.hasExplicitEffort = hasExplicitEffort
        self.fast = fast
        self.permissionMode = permissionMode
    }
}

public struct ResolvedNewSessionSettings: Equatable, Sendable {
    public var provider: ProviderKind
    public var editorModel: String
    public var editorEffort: EffortLevel?
    public var fast: Bool
    public var wireModel: String?
    public var wireEffort: EffortLevel?
    public var permissionMode: PermissionMode

    public init(
        provider: ProviderKind,
        editorModel: String,
        editorEffort: EffortLevel?,
        fast: Bool,
        wireModel: String?,
        wireEffort: EffortLevel?,
        permissionMode: PermissionMode = .inherit
    ) {
        self.provider = provider
        self.editorModel = editorModel
        self.editorEffort = editorEffort
        self.fast = fast
        self.wireModel = wireModel
        self.wireEffort = wireEffort
        self.permissionMode = permissionMode
    }
}

/// Resolves the model settings for a new session.
/// Keep the last choice when the selected model still supports it.
public func resolveNewSessionSettings(
    last: LastModelSettings?,
    catalog: ModelCatalog,
    recentModels: (ProviderKind) -> [String],
    defaultPermissionModes: [ProviderKind: PermissionMode] = [:],
    providers: [ProviderKind] = ProviderKind.allCases
) -> ResolvedNewSessionSettings {
    let provider: ProviderKind
    let useLast: Bool
    if let last, providers.contains(last.provider), !last.provider.isDisabled {
        provider = last.provider
        useLast = true
    } else {
        provider = providers.contains(.agy) && !ProviderKind.agy.isDisabled ? .agy : providers.first { !$0.isDisabled } ?? .codex
        useLast = false
    }

    let previous = useLast ? last : nil
    let raw = previous?.model?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    let parts = provider.embedsEffortInModel
        ? decomposeModelVariant(modelId: raw, options: catalog.options(for: provider))
        : (baseId: raw, effort: nil)
    let editorModel = parts.baseId.isEmpty
        ? defaultModelId(for: provider, catalog: catalog, recentIds: recentModels(provider))
        : parts.baseId
    let caps = providerUICapabilities(for: provider, selectedModelOrBase: editorModel, catalog: catalog)
    let editorEffort: EffortLevel?
    if let saved = previous?.effort, !caps.hasEffortMetadata || caps.availableEfforts.contains(saved) {
        editorEffort = saved
    } else if let variant = parts.effort {
        editorEffort = variant
    } else if previous?.hasExplicitEffort == true && previous?.effort == nil && caps.allowsUnspecifiedEffort {
        editorEffort = nil
    } else {
        editorEffort = caps.defaultEffort
    }

    let fast: Bool
    if !caps.supportsFast {
        fast = false
    } else if useLast, let last {
        fast = last.fast
    } else {
        fast = false
    }

    let (wireModel, wireEffort) = catalog.wireSettings(for: provider, model: editorModel, effort: editorEffort)

    let permissionMode: PermissionMode
    if useLast, let lastMode = last?.permissionMode {
        permissionMode = PermissionMode.displayed(stored: lastMode, provider: provider)
    } else {
        permissionMode = PermissionMode.defaultMode(for: provider, defaults: defaultPermissionModes)
    }

    return ResolvedNewSessionSettings(
        provider: provider,
        editorModel: editorModel,
        editorEffort: editorEffort,
        fast: fast,
        wireModel: wireModel,
        wireEffort: wireEffort,
        permissionMode: permissionMode
    )
}

// MARK: - Permission Popup

public struct ApprovalDanger: Equatable, Sendable {
    public let score: Int
    public let threshold: Int
    public var warns: Bool { score >= 90 }

    public init?(_ score: Int?, threshold: Int?) {
        guard let score, let threshold, (0...100).contains(score), (0...100).contains(threshold) else { return nil }
        self.score = score
        self.threshold = threshold
    }
}

public struct PendingPermissionRequest: Equatable, Sendable, Identifiable {
    public var threadId: String
    public var threadTitle: String
    public var projectName: String?
    public var provider: ProviderKind
    public var turnId: String
    public var requestId: String
    public var title: String
    public var options: [PermissionOption]
    public var approvalSummary: String?
    public var approvalReason: String?
    public var approvalDanger: Int?
    public var approvalDangerThreshold: Int?
    public var danger: ApprovalDanger? { ApprovalDanger(approvalDanger, threshold: approvalDangerThreshold) }
    public var approvalContext: ApprovalContext?

    public var canAnswer = true
    public var id: String { "\(threadId)::\(turnId)::\(requestId)" }
    public var quickOptions: [PermissionOption] {
        [quickApproval, options.first { $0.kind == "reject_once" }].compactMap { $0 }
    }
    public var quickApproval: PermissionOption? { options.first { $0.kind == "allow_once" } }

    public init(
        threadId: String,
        threadTitle: String,
        projectName: String? = nil,
        provider: ProviderKind,
        turnId: String,
        requestId: String,
        title: String,
        options: [PermissionOption],
        approvalSummary: String? = nil,
        approvalReason: String? = nil,
        approvalDanger: Int? = nil,
        approvalDangerThreshold: Int? = nil,
        approvalContext: ApprovalContext? = nil
    ) {
        self.threadId = threadId
        self.threadTitle = threadTitle
        self.projectName = projectName
        self.provider = provider
        self.turnId = turnId
        self.requestId = requestId
        self.title = title
        self.options = options
        self.approvalSummary = approvalSummary
        self.approvalReason = approvalReason
        self.approvalDanger = approvalDanger
        self.approvalDangerThreshold = approvalDangerThreshold
        self.approvalContext = approvalContext
    }
}

extension AgentEventItem {
    /// Only use fields supplied by the core, which omits commands from masked requests.
    public var permissionMessage: String? {
        let label = title?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        guard let command, !command.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
            return label.isEmpty ? nil : label
        }
        if label.isEmpty { return command }
        return label.contains(command) ? label : label + "\n" + command
    }
}

public extension AgentEventItem {
    var unansweredPermissionID: String? {
        guard type == "permission", let requestId, !requestId.isEmpty, decision == nil,
              autoApproved != true,
              autoApprovedReason?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() != "model"
        else { return nil }
        return requestId
    }
}

/// Extracts unanswered permission requests from threads awaiting approval.
public func extractPendingPermissionRequests(from thread: ThreadItem) -> [PendingPermissionRequest] {
    guard thread.status == .waitingPermission,
          !thread.readOnly,
          !thread.isArchived,
          let turn = thread.turns.last, thread.currentTurnId == nil || thread.currentTurnId == turn.id else {
        return []
    }
    return turn.events.compactMap { event in
        guard let requestId = event.unansweredPermissionID else {
            return nil
        }
        var request = PendingPermissionRequest(
            threadId: thread.id,
            threadTitle: thread.title,
            projectName: thread.project?.name,
            provider: thread.provider,
            turnId: turn.id,
            requestId: requestId,
            title: event.permissionMessage ?? UIString.sharedPermissionRequest.text(UILanguage.stored()),
            options: event.options ?? [],
            approvalSummary: event.approvalSummary,
            approvalReason: event.approvalReason,
            approvalDanger: event.approvalDanger,
            approvalDangerThreshold: event.approvalDangerThreshold,
            approvalContext: event.approvalContext
        )
        // Local CLI mode omits the capability. The daemon explicitly denies it when unavailable.
        request.canAnswer = thread.canAnswerPermission != false
        return request
    }
}

/// Chooses the option sent by Approve, preferring one-time approval.
public func resolveApprovalOption(in options: [PermissionOption]) -> PermissionOption? {
    if let exact = options.first(where: { $0.kind == "allow_once" }) {
        return exact
    }
    if let kindAllow = options.first(where: { ($0.kind ?? "").lowercased().hasPrefix("allow") }) {
        return kindAllow
    }
    if let idMatch = options.first(where: { opt in
        let lower = opt.optionId.lowercased()
        return lower == "accept" || lower == "allow" || lower == "approve" || lower == "yes"
            || lower.hasPrefix("allow") || lower.hasPrefix("accept")
    }) {
        return idMatch
    }
    return options.first { opt in
        let lower = opt.name.lowercased()
        let isReject = lower.contains("\u{62D2}\u{5426}") || lower.contains("reject") || lower.contains("deny") || lower.contains("decline")
        guard !isReject else { return false }
        return opt.name.contains("\u{8A31}\u{53EF}") || opt.name.contains("\u{627F}\u{8A8D}")
            || lower.contains("allow") || lower.contains("accept") || lower.contains("approve")
    }
}

/// Chooses the option sent by Deny, preferring one-time rejection.
public func resolveRejectionOption(in options: [PermissionOption]) -> PermissionOption? {
    if let exact = options.first(where: { $0.kind == "reject_once" }) {
        return exact
    }
    if let kindReject = options.first(where: { ($0.kind ?? "").lowercased().hasPrefix("reject") }) {
        return kindReject
    }
    if let idMatch = options.first(where: { opt in
        let lower = opt.optionId.lowercased()
        return lower == "decline" || lower == "reject" || lower == "deny" || lower == "cancel" || lower == "no"
            || lower.hasPrefix("reject") || lower.hasPrefix("decline") || lower.hasPrefix("deny")
    }) {
        return idMatch
    }
    return options.first { opt in
        let lower = opt.name.lowercased()
        return opt.name.contains("\u{62D2}\u{5426}") || lower.contains("reject") || lower.contains("deny") || lower.contains("decline")
    }
}

/// Returns permission requests that the user hasn't dismissed, including those in the active session.
public func visiblePermissionPopups(
    from all: [PendingPermissionRequest],
    dismissedKeys: Set<String>
) -> [PendingPermissionRequest] {
    all.filter { !dismissedKeys.contains($0.id) }
}

public extension ThreadStatus {
    func localizedContentLabel(_ language: UILanguage) -> String {
        let key: UIString = switch self {
        case .draft: .statusDraft
        case .running: .statusRunning
        case .idle: .statusIdle
        case .error: .errorTitle
        case .stopped: .statusStopped
        case .waitingPermission: .statusAwaiting
        case .needsPermission: .statusNeedsPermission
        }
        return key.text(language)
    }
}

public extension ErrorKind {
    func localizedContentLabel(_ language: UILanguage) -> String {
        let key: UIString = switch self {
        case .usageLimit: .errorUsage
        case .auth: .errorAuth
        case .providerError: .errorProvider
        case .network: .errorNetwork
        case .sandbox: .errorSandbox
        case .canceled: .errorCanceled
        case .internal: .errorInternal
        case .unknown: .errorUnknown
        }
        return key.text(language)
    }
}
