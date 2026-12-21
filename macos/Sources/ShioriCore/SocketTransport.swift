import Darwin
import Foundation
import NIOCore
import ShioriShared

public actor SocketTransport: RPCTransport {
    private typealias Client = (http: UnixHTTP, api: ConnectAPI)

    private enum State: Sendable {
        case idle(Int32)
        case started(Task<Client, Error>)
        case closed

        @discardableResult
        func release() -> Task<Void, Never>? {
            switch self {
            case .idle(let fd):
                Darwin.close(fd)
            case .started(let task):
                return Task { try? await task.value.http.connection.close() }
            case .closed:
                break
            }
            return nil
        }
    }

    private var state: State

    public init(socketFD: Int32) {
        state = .idle(socketFD)
    }

    deinit {
        state.release()
    }

    public func close() async {
        let previous = state
        state = .closed
        await previous.release()?.value
    }

    private func client() async throws -> ConnectAPI {
        try Task.checkCancellation()
        if case .idle(let fd) = state {
            // Transfer ownership before suspending. All callers share even a failed adoption.
            state = .started(Task {
                let http = try await UnixHTTP.adopt(fd)
                return (http, ConnectAPI(http: http, origin: "http://localhost"))
            })
        }
        guard case .started(let task) = state else {
            throw APIError.transport(UIString.coreDisconnected.text(UILanguage.stored()))
        }
        let client = try await task.value
        try Task.checkCancellation()
        guard case .started = state, client.http.connection.isActive else {
            throw APIError.transport(UIString.connectionLost.text(UILanguage.stored()))
        }
        return client.api
    }

    public func call(method: String, params: Data) async throws -> Data {
        try await client().call(method: method, params: params)
    }

    public func changes() async throws -> AsyncThrowingStream<ChangeNotice, Error> {
        try await client().changes()
    }
}
