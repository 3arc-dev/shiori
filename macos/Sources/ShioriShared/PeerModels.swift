import Foundation

public enum PeerScope: String, Decodable, CaseIterable, Sendable {
    case readOnly = "read-only"
    case execute
    case full

    public var canRun: Bool { self == .execute || self == .full }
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
    public var id: String { deviceId }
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

public struct PeerOption: Decodable, Identifiable, Sendable {
    public let optionId: String
    public let name: String
    public var id: String { optionId }
}

public struct PeerApproval: Decodable, Identifiable, Sendable {
    public let requestId: String
    public let title: String
    public let command: String?
    public let options: [PeerOption]
    public var id: String { requestId }

    private enum CodingKeys: CodingKey { case requestId, title, command, options }

    public init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        requestId = try values.decode(String.self, forKey: .requestId)
        title = try values.decode(String.self, forKey: .title)
        command = try values.decodeIfPresent(String.self, forKey: .command)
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
