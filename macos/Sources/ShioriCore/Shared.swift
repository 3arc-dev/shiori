@_exported import ShioriShared

extension APIClient {
    public init(socketFD: Int32) {
        self.init(transport: SocketTransport(socketFD: socketFD))
    }
}
