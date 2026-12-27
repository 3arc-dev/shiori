import Foundation

public enum PeerScope: String, Decodable, CaseIterable, Sendable {
    case readOnly = "read-only"
    case execute
    case full

    public var canRun: Bool { self == .execute || self == .full }
}

public struct DeviceSharing: Decodable, Sendable {
    public let enabled: Bool
    public let machineName: String
    public let handoffWrites: Bool
}

public struct PendingPairing: Decodable, Identifiable, Sendable {
    public let id: String
    public let name: String
    public let expiresAt: String
}

public struct PeerTarget: Decodable, Identifiable, Hashable, Sendable {
    public let name: String
    public let machineId: String
    public let deviceId: String
    public let scope: PeerScope
    public var machineName: String?
    public var displayName: String {
        guard let machineName, !machineName.isEmpty else { return name }
        return machineName
    }
    public var id: String { deviceId }

    // A rename must not reset a pending operation or its receipt.
    public static func == (lhs: Self, rhs: Self) -> Bool {
        lhs.name == rhs.name && lhs.machineId == rhs.machineId && lhs.deviceId == rhs.deviceId && lhs.scope == rhs.scope
    }

    public func hash(into hasher: inout Hasher) {
        hasher.combine(name)
        hasher.combine(machineId)
        hasher.combine(deviceId)
        hasher.combine(scope)
    }
}

public struct PeerProject: Decodable, Identifiable, Sendable {
    public let id: String
    public let name: String
    public let cwd: String
}

public struct PeerSessionSummary: Decodable, Identifiable, Sendable {
    public let id: String
    public let title: String
    public let status: String
    public let provider: String
}

public struct PeerCheck: Decodable, Sendable {
    public let machineId: String
    public let scope: PeerScope
    public let projects: [PeerProject]
    public let sessions: [PeerSessionSummary]

    private enum CodingKeys: CodingKey { case machineId, scope, projects, sessions }

    public init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        machineId = try values.decode(String.self, forKey: .machineId)
        scope = try values.decode(PeerScope.self, forKey: .scope)
        projects = try values.decodeIfPresent([PeerProject].self, forKey: .projects) ?? []
        sessions = try values.decodeIfPresent([PeerSessionSummary].self, forKey: .sessions) ?? []
    }
}

public struct SavedHandoff: Decodable, Identifiable, Sendable {
    public let handoffId: String
    public let sourceId: String
    public let createdAt: String
    public var id: String { handoffId }
}

public enum PeerHandoffAction: String, Sendable {
    case check, accept, send
}

public struct PeerHandoff: Decodable, Sendable {
    public let handoffId: String
    public let digest: String
    public let sourceId: String
    public let sourceMachineId: String
    public let sourceSequence: UInt64
    public let lastTurnId: String
    public let snapshot: Bool
    public let projectId: String
    public let cwd: String
    public let additionalDirs: [String]?
    public let revision: String?
    public let worktree: String
    public let provider: String
    public let permissionMode: String
    public let prompt: String
    public let size: UInt64
    public let omitted: Bool
    public let state: String
    public let id: String?
    public let draftGeneration: UInt64?
    public let problem: String?

    public var nextAction: PeerHandoffAction? {
        guard problem?.isEmpty != false, !handoffId.isEmpty, !digest.isEmpty, !prompt.isEmpty else { return nil }
        switch state {
        case "preview", "missing", "pending": return .accept
        case "accepted" where id?.isEmpty == false && (draftGeneration ?? 0) > 0: return .send
        default: return nil
        }
    }
}

public struct PeerRun: Decodable, Sendable {
    public let id: String
    public let sent: Bool
    public let problem: String?

    private enum CodingKeys: CodingKey { case id, sent, problem }

    public init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        id = try values.decode(String.self, forKey: .id)
        sent = try values.decodeIfPresent(Bool.self, forKey: .sent) ?? false
        problem = try values.decodeIfPresent(String.self, forKey: .problem)
    }
}

public typealias PeerOption = PermissionOption

extension PermissionOption {
    public func remoteLabel(_ language: UILanguage) -> String {
        let label = approvalLabel(language)
        let scope: String
        switch kind {
        case "allow_once" where name == "Allow for this turn": return label
        case "allow_once": scope = UIString.contentApprove.text(language)
        case "reject_once": scope = UIString.contentDeny.text(language)
        case "allow_always": scope = UIString.allowAlways.text(language)
        case "reject_always": scope = language.resolved() == .japanese ? "常に拒否" : "Always deny"
        case .some(let value) where !value.isEmpty: scope = value
        default: return label
        }
        if kind == "allow_always" {
            return name == "Always allow" || name == scope ? scope : "\(name) · \(scope)"
        }
        return label == scope ? label : "\(label) · \(scope)"
    }
}

public struct PeerApproval: Decodable, Identifiable, Sendable, Equatable {
    public let requestId: String
    public let title: String
    public let command: String?
    public let approvalSummary, approvalReason: String?
    public let danger: ApprovalDanger?
    public let options: [PeerOption]
    public var id: String { requestId }

    private enum CodingKeys: CodingKey {
        case requestId, title, command, approvalSummary, approvalReason, approvalDanger, approvalDangerThreshold, options
    }

    public init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        requestId = try values.decode(String.self, forKey: .requestId)
        title = try values.decode(String.self, forKey: .title)
        command = try values.decodeIfPresent(String.self, forKey: .command)
        approvalSummary = try values.decodeIfPresent(String.self, forKey: .approvalSummary)
        approvalReason = try values.decodeIfPresent(String.self, forKey: .approvalReason)
        danger = ApprovalDanger(try? values.decode(Int.self, forKey: .approvalDanger),
                                threshold: try? values.decode(Int.self, forKey: .approvalDangerThreshold))
        options = try values.decodeIfPresent([PeerOption].self, forKey: .options) ?? []
    }
}

public struct PeerSession: Decodable, Identifiable, Sendable {
    public let id: String
    public let title: String
    public let status: String
    public let provider: String
    public let turnId: String?
    public let canAnswer: Bool
    public let truncated: Bool
    public let output: String?
    public let approvals: [PeerApproval]

    private enum CodingKeys: CodingKey { case id, title, status, provider, turnId, canAnswer, output, approvals, truncated }

    public init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        id = try values.decode(String.self, forKey: .id)
        title = try values.decodeIfPresent(String.self, forKey: .title) ?? ""
        status = try values.decode(String.self, forKey: .status)
        provider = try values.decode(String.self, forKey: .provider)
        turnId = try values.decodeIfPresent(String.self, forKey: .turnId)
        canAnswer = try values.decodeIfPresent(Bool.self, forKey: .canAnswer) ?? false
        truncated = try values.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
        output = try values.decodeIfPresent(String.self, forKey: .output)
        approvals = try values.decodeIfPresent([PeerApproval].self, forKey: .approvals) ?? []
    }
}

public struct PeerSyncStatus: Decodable, Sendable {
    public let name: String
    public let deviceId: String
    public let machineId: String
    public let enabled: Bool
    public let running: Bool
    public let lastError: String?
    public let lastSuccess: String?
    public let imported: UInt64

    private enum CodingKeys: CodingKey {
        case name, deviceId, machineId, enabled, running, lastError, lastSuccess, imported
    }

    public init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        name = try values.decode(String.self, forKey: .name)
        deviceId = try values.decode(String.self, forKey: .deviceId)
        machineId = try values.decode(String.self, forKey: .machineId)
        enabled = try values.decodeIfPresent(Bool.self, forKey: .enabled) ?? false
        running = try values.decodeIfPresent(Bool.self, forKey: .running) ?? false
        lastError = try values.decodeIfPresent(String.self, forKey: .lastError)
        lastSuccess = try values.decodeIfPresent(String.self, forKey: .lastSuccess)
        imported = try values.decodeIfPresent(UInt64.self, forKey: .imported) ?? 0
    }
}

// The local bridge unwraps repeated fields. An empty protobuf response can omit items.
struct PeerList<Element: Decodable>: Decodable {
    let items: [Element]
    private enum CodingKeys: CodingKey { case items }

    init(from decoder: Decoder) throws {
        if let object = try? decoder.container(keyedBy: CodingKeys.self) {
            items = try object.decodeIfPresent([Element].self, forKey: .items) ?? []
        } else {
            let value = try decoder.singleValueContainer()
            items = value.decodeNil() ? [] : try value.decode([Element].self)
        }
    }
}

public struct LiveSession: Decodable, Sendable {
    public struct Turn: Decodable, Sendable {
        public let id, status, error: String?
        public var prompt, output: String?
        public let truncated: Bool?
    }

    public let machineId, id: String
    public let name, deviceId, scope, status, provider, permissionMode, turnId, problem: String?
    public let online, canSend, canEnqueue, canStop, canAnswer: Bool?
    public let draftGeneration: UInt64?
    public let queuedCount: Int?
    public let turns: [Turn]?
    public let approvals: [PeerApproval]?

    public var ref: ThreadRef { ThreadRef(machineId: machineId, threadId: id) }

    public var registration: LiveRegistration? {
        guard let name, !name.isEmpty, let deviceId, !deviceId.isEmpty else { return nil }
        return LiveRegistration(name: name, deviceId: deviceId)
    }

    public var promptAction: LiveOperation.Action? {
        if canEnqueue == true { return .enqueue }
        return canSend == true ? .send : nil
    }
}

public struct LiveRegistration: Hashable, Sendable {
    public let name, deviceId: String
}

public struct LiveOperation: Codable, Equatable, Sendable {
    public enum Action: String, Codable, Sendable { case send, enqueue, stop, answer }

    public let machineId, id, name, deviceId: String
    public let action: Action
    public let turnId, provider, permissionMode: String
    public let draftGeneration: UInt64
    public var prompt: String?
    public let requestId, optionId: String?

    public var registration: LiveRegistration { LiveRegistration(name: name, deviceId: deviceId) }

    public init(answerOn target: PeerTarget, session: PeerSession, turn: String,
                requestId: String, optionId: String) {
        machineId = target.machineId
        id = session.id
        name = target.name
        deviceId = target.deviceId
        action = .answer
        turnId = turn
        provider = session.provider
        permissionMode = ""
        draftGeneration = 0
        prompt = nil
        self.requestId = requestId
        self.optionId = optionId
    }

    public init?(_ session: LiveSession, action: Action, prompt: String? = nil,
                 requestId: String? = nil, optionId: String? = nil) {
        guard session.online == true, let target = session.registration,
              let provider = session.provider, let mode = session.permissionMode else { return nil }
        guard let turn = session.turnId, !turn.isEmpty,
              session.scope == "execute" || session.scope == "full" else { return nil }
        switch action {
        case .send, .enqueue:
            guard session.promptAction == action,
                  let prompt, !prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return nil }
        case .stop:
            guard session.canStop == true, !turn.isEmpty else { return nil }
        case .answer:
            guard session.scope == "full", session.canAnswer == true, let requestId, let optionId,
                  !requestId.isEmpty, !optionId.isEmpty,
                  session.approvals?.contains(where: {
                      $0.requestId == requestId && $0.options.contains { $0.optionId == optionId }
                  }) == true else { return nil }
        }
        machineId = session.machineId
        id = session.id
        name = target.name
        deviceId = target.deviceId
        self.action = action
        turnId = turn
        self.provider = provider
        permissionMode = mode
        draftGeneration = session.draftGeneration ?? 0
        self.prompt = action == .send || action == .enqueue ? prompt : nil
        self.requestId = action == .answer ? requestId : nil
        self.optionId = action == .answer ? optionId : nil
    }
}

public struct LiveOutcome: Decodable, Sendable {
    public let outcome, problem: String?

    public init(outcome: String, problem: String? = nil) {
        self.outcome = outcome
        self.problem = problem
    }
}
