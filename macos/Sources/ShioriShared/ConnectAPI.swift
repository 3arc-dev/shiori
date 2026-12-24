import Connect
import Foundation
import ShioriWire
import SwiftProtobuf

public final class ConnectAPI: Sendable {
    private let observation: Shiori_Observation_V1_ObservationServiceClient
    private let session: Shiori_Session_V1_SessionServiceClient
    private let local: Shiori_Local_V1_LocalManagementServiceClient
    private let file: Shiori_File_V1_FileServiceClient
    private let pairing: Shiori_Pairing_V1_PairingServiceClient
    private let headers: Connect.Headers

    public init(http: any Connect.HTTPClientInterface, origin: String, token: String? = nil) {
        let client = ProtocolClient(httpClient: http, config: .init(
            host: origin, networkProtocol: .connect, codec: ProtoCodec(),
            responseCompressionPools: [], interceptors: [.init { _ in HTTPStatusInterceptor() }]
        ))
        observation = .init(client: client)
        session = .init(client: client)
        local = .init(client: client)
        file = .init(client: client)
        pairing = .init(client: client)
        headers = token.map { ["authorization": ["Bearer \($0)"]] } ?? [:]
    }

    public func call(method: String, params: Data) async throws -> Data {
        func unary<Input: Message, Output: Message>(
            _ rpc: (Input, Connect.Headers) async -> ResponseMessage<Output>
        ) async throws -> Data {
            let request: Input = try WireModel.request(method: method, params: params, remote: !headers.isEmpty)
            let response = try await invoke(rpc, request: request)
            return try WireModel.result(method: method, response: response)
        }

        switch method {
        case "app.status": return try await unary(observation.getStatus)
        case "providers.diagnostics": return try await unary(observation.getProviderDiagnostics)
        case "skills.list": return try await unary(observation.listSkills)
        case "models.list": return try await unary(observation.listModels)
        case "quota.get": return try await unary(observation.getQuota)
        case "judgeStatus.get": return try await unary(observation.getJudgeStatus)
        case "threads.list": return try await unary(session.listThreads)
        case "threads.get": return try await unary(session.getThread)
        case "projects.list": return try await unary(session.listProjects)
        case "threads.createDraft": return try await unary(session.createDraft)
        case "threads.saveDraft": return try await unary(session.saveDraft)
        case "threads.continue": return try await unary(session.continueThread)
        case "threads.send": return try await unary(session.send)
        case "threads.enqueue": return try await unary(session.enqueue)
        case "threads.stop": return try await unary(session.stop)
        case "threads.archive": return try await unary(session.archive)
        case "threads.answerPermission": return try await unary(session.answerPermission)
        case "threads.fork": return try await unary(session.fork)
        case "threads.rewind": return try await unary(session.rewind)
        case "threads.undoRewind": return try await unary(session.undoRewind)
        case "threads.retryComputerUse": return try await unary(session.retryComputerUse)
        case "threads.resumeInterrupted": return try await unary(session.resumeInterrupted)
        case "threads.dismissCrashRecovery": return try await unary(session.dismissCrashRecovery)
        case "threads.dequeue": return try await unary(session.dequeue)
        case "threads.sendQueued": return try await unary(session.sendQueued)
        case "threads.steerQueued": return try await unary(session.steerQueued)
        case "threads.handoff": return try await unary(session.handoff)
        case "threads.setPermissionMode": return try await unary(session.setPermissionMode)
        case "threads.setTitle": return try await unary(session.setTitle)
        case "threads.unarchive": return try await unary(session.unarchive)
        case "threads.delete": return try await unary(session.delete)
        case "threads.getMobile": return try await unary(session.getMobileThread)
        case "threads.getMobileTurns": return try await unary(session.getMobileTurns)
        case "threads.approvalRecovery": return try await unary(local.getApprovalRecovery)
        case "threads.resolveApprovalOutcome": return try await unary(local.resolveApprovalOutcome)
        case "projects.add": return try await unary(local.addProject)
        case "projects.update": return try await unary(local.updateProject)
        case "projects.remove": return try await unary(local.removeProject)
        case "opencodeGo.key.get": return try await unary(local.getOpenCodeGoKey)
        case "opencodeGo.key.set": return try await unary(local.setOpenCodeGoKey)
        case "approvalSettings.get": return try await unary(local.getApprovalSettings)
        case "approvalSettings.set": return try await unary(local.setApprovalSettings)
        case "approvalSettings.addExactCommands": return try await unary(local.addExactCommands)
        case "autoApproval.history": return try await unary(local.getApprovalHistory)
        case "autoApproval.matches": return try await unary(local.matchApprovalRules)
        case "autoApproval.test": return try await unary(local.testAutoApproval)
        case "autoApproval.set": return try await unary(local.setAutoApproval)
        case "autoApproval.organize": return try await unary(local.organizeApprovalRules)
        case "judgeSettings.get": return try await unary(local.getJudgeSettings)
        case "judgeSettings.set": return try await unary(local.setJudgeSettings)
        case "judgeKey.set": return try await unary(local.setJudgeKey)
        case "judgeKey.clear": return try await unary(local.clearJudgeKey)
        case "defaultPermissionModes.get": return try await unary(local.getDefaultPermissionModes)
        case "defaultPermissionModes.set": return try await unary(local.setDefaultPermissionModes)
        case "remoteProjects.get": return try await unary(local.getRemoteProjects)
        case "remoteProjects.set": return try await unary(local.setRemoteProjects)
        case "mobileNotifications.get": return try await unary(local.getMobileNotifications)
        case "mobileNotifications.set": return try await unary(local.setMobileNotifications)
        case "remote.pair": return try await unary(local.pair)
        case "remote.enableAndPair": return try await unary(local.enableAndPair)
        case "remote.devices": return try await unary(local.listDevices)
        case "remote.revoke": return try await unary(local.revokeDevice)
        case "executionProjects.get": return try await unary(local.getExecutionProjects)
        case "executionProjects.set": return try await unary(local.setExecutionProjects)
        case "remote.pending": return try await unary(local.listPendingPairings)
        case "remote.decide": return try await unary(local.decidePairing)
        case "remote.scope": return try await unary(local.setDeviceScope)
        case "targets.prepareHandoff": return try await unary(local.prepareHandoff)
        case "targets.listHandoffs": return try await unary(local.listHandoffs)
        case "targets.handoff": return try await unary(local.targetHandoff)
        case "threads.inspectHandoffProject": return try await unary(session.inspectHandoffProject)
        case "remote.handoffWrites": return try await unary(local.handoffWrites)
        case "threads.acceptHandoff": return try await unary(session.acceptHandoff)
        case "threads.getHandoffAcceptance": return try await unary(session.getHandoffAcceptance)
        case "targets.list": return try await unary(local.listTargets)
        case "targets.pair": return try await unary(local.pairTarget)
        case "targets.remove": return try await unary(local.removeTarget)
        case "targets.check": return try await unary(local.checkTarget)
        case "targets.run": return try await unary(local.runOnTarget)
        case "targets.live": return try await unary(local.getLiveSession)
        case "targets.control": return try await unary(local.controlTargetSession)
        case "targets.session": return try await unary(local.getTargetSession)
        case "targets.answer": return try await unary(local.answerTargetPermission)
        case "sync.status": return try await unary(local.listSyncStatus)
        case "sync.set": return try await unary(local.setHistorySync)
        case "sync.pull": return try await unary(local.pullHistory)
        case "threads.previewFile": return try await unary(file.previewFile)
        case "devices.unregister": return try await unary(pairing.unregisterSelf)
        case "devices.pair": return try await unary(pairing.requestPairing)
        default: throw APIError.rpc(code: "method_not_found", message: "Unknown RPC method: \(method)")
        }
    }

    public func pair(code: String, name: String) async throws -> (
        deviceID: String, token: String, machineID: String, scope: String
    ) {
        let response = try await invoke(pairing.requestPairing, request: .with {
            $0.code = code
            $0.name = name
        })
        return (response.deviceID, response.token, response.machineID, response.scope)
    }

    private func invoke<Input: Message, Output: Message>(
        _ rpc: (Input, Connect.Headers) async -> ResponseMessage<Output>, request: Input
    ) async throws -> Output {
        let isPairing = request is Shiori_Pairing_V1_RequestPairingRequest
        let limit = isPairing ? 4096 : 1 << 20
        guard try request.serializedData().count <= limit else {
            throw APIError.rpc(code: "request_too_large", message: "Request exceeds \(limit) bytes")
        }
        try Task.checkCancellation()
        let response = await rpc(request, isPairing ? [:] : headers)
        switch response.result {
        case .success(let message): return message
        case .failure(let error): throw Self.failure(response.code, error)
        }
    }

    public func changes() async throws -> AsyncThrowingStream<ChangeNotice, Error> {
        try Task.checkCancellation()
        let watch = observation.watchChanges(headers: headers)
        do {
            try watch.send(.init())
        } catch {
            watch.cancel()
            throw Self.failure(.unknown, error)
        }
        return AsyncThrowingStream(bufferingPolicy: .bufferingNewest(1)) { continuation in
            let task = Task {
                for await result in watch.results() {
                    switch result {
                    case .headers: continue
                    case .message(let change):
                        guard change.hasDaemonInstanceID, change.hasGeneration else {
                            continuation.finish(throwing: APIError.invalidResponse("Incomplete change notice"))
                            return
                        }
                        continuation.yield(ChangeNotice(
                            daemonInstanceId: change.daemonInstanceID, generation: change.generation
                        ))
                    case .complete(let code, let error, _):
                        if code == .ok && error == nil {
                            continuation.finish()
                        } else {
                            continuation.finish(throwing: Self.failure(code, error))
                        }
                        return
                    }
                }
                continuation.finish(throwing: APIError.transport("Change stream disconnected"))
            }
            continuation.onTermination = { @Sendable _ in
                task.cancel()
                watch.cancel()
            }
        }
    }

    private static func failure(_ status: Connect.Code, _ error: Error?) -> APIError {
        if let error = error as? APIError { return error }
        let rpc = error as? ConnectError
        if let local = rpc?.exception as? APIError { return local }
        let code = rpc?.code ?? status
        let message = rpc?.message ?? error?.localizedDescription ?? code.name
        let details: [Shiori_Common_V1_ErrorDetail]? = rpc?.unpackedDetails()
        if let detail = details?.first, !detail.reason.isEmpty {
            return .rpc(code: detail.reason, message: message)
        }
        if status == .unauthenticated || code == .unauthenticated {
            return .rpc(code: "unauthorized", message: message)
        }
        if status == .resourceExhausted || code == .resourceExhausted {
            return .rpc(code: "capacity", message: message)
        }
        switch code {
        case .ok: return rpc == nil ? .transport(message) : .invalidResponse(message)
        case .unknown, .unavailable, .deadlineExceeded, .canceled: return .transport(message)
        default: return .rpc(code: code.name, message: message)
        }
    }
}

// Connect maps an HTTP 429 without an RPC body to unavailable, just like 503.
// Keep the distinction before ResponseMessage drops the HTTP status.
private final class HTTPStatusInterceptor: UnaryInterceptor {
    func handleUnaryRawResponse(_ response: HTTPResponse, proceed: @escaping @Sendable (HTTPResponse) -> Void) {
        guard response.tracingInfo?.httpStatus == 429 else {
            proceed(response)
            return
        }
        proceed(HTTPResponse(
            code: .resourceExhausted, headers: response.headers, message: response.message,
            trailers: response.trailers, error: response.error, tracingInfo: response.tracingInfo
        ))
    }
}
