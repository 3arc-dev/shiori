import Foundation
import ShioriShared

// Decode the owner's capabilities from the same snapshot as the visible turns.
struct OwnerSession: Decodable {
    struct Capabilities: Decodable {
        let supportsContinuationSettings: Bool?
        let supportsRewind: Bool?
        let latestTurnId: String?
    }

    let detail: MobileThreadDetails
    let capabilities: Capabilities

    init(from decoder: Decoder) throws {
        detail = try MobileThreadDetails(from: decoder)
        capabilities = try Capabilities(from: decoder)
    }
}

struct SessionSettings: Equatable {
    var model: String
    var effort: EffortLevel?
    var fast: Bool

    func draft(prompt: String, provider: ProviderKind, attachments: [PromptAttachment]? = nil) -> DraftPayload {
        DraftPayload(prompt: prompt, provider: provider, model: model.isEmpty ? nil : model,
                     effort: effort, fast: fast, attachments: attachments)
    }
}

extension RPCTransport {
    func ownerSession(id: String) async throws -> OwnerSession {
        let data = try await call(method: "threads.getMobile", params: JSONEncoder().encode(["id": id]))
        return try JSONDecoder().decode(OwnerSession.self, from: data)
    }

    func changeRewind(_ session: AppStore.OwnerPrompt, target: String?) async throws {
        var params = session.guards
        params["lastTurnId"] = session.turnID
        params["turnId"] = target
        let method = target == nil ? "threads.undoRewind" : "threads.rewind"
        let data = try await call(method: method, params: JSONSerialization.data(withJSONObject: params))
        let ack = try JSONDecoder().decode(MutationResult.self, from: data)
        guard ack.id == session.ref.threadId, ack.turnId == session.turnID else { throw HTTPTransportError.invalidResponse }
    }

    func sendPrompt(_ session: AppStore.OwnerPrompt, text: String, settings: SessionSettings?) async throws {
        var params = session.guards
        params["turnId"] = session.turnID
        params["prompt"] = text
        params["rewindTurnId"] = session.rewindID
        if let settings, settings != session.settings {
            params["model"] = settings.model
            params["effort"] = settings.effort?.rawValue ?? ""
            params["fast"] = settings.fast
        }
        let data = try await call(method: "threads.continue", params: JSONSerialization.data(withJSONObject: params))
        let ack = try JSONDecoder().decode(MutationResult.self, from: data)
        guard ack.id == session.ref.threadId, ack.turnId?.isEmpty == false else { throw HTTPTransportError.invalidResponse }
    }
}

private extension AppStore.OwnerPrompt {
    var guards: [String: Any] {
        ["id": ref.threadId, "provider": provider.rawValue, "permissionMode": mode?.rawValue ?? "",
         "expectedDraftGeneration": generation]
    }
}

extension MobileThreadDetails {
    var draftIsTruncated: Bool {
        truncated == true && (draft?.prompt.utf8.count ?? 0) >= 32765
    }
}
