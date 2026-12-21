import Darwin
import Foundation
import ShioriShared

public actor SocketTransport: RPCTransport {
    private var fd: Int32
    private var pending: [Int64: CheckedContinuation<Data, Error>] = [:]
    private var readerStarted = false

    public init(socketFD: Int32) {
        fd = socketFD
        var timeout = timeval(tv_sec: 10, tv_usec: 0)
        _ = setsockopt(socketFD, SOL_SOCKET, SO_SNDTIMEO, &timeout, socklen_t(MemoryLayout<timeval>.size))
        var noSigPipe: Int32 = 1
        _ = setsockopt(socketFD, SOL_SOCKET, SO_NOSIGPIPE, &noSigPipe, socklen_t(MemoryLayout<Int32>.size))
    }

    deinit {
        if fd >= 0 { Darwin.shutdown(fd, SHUT_RDWR); Darwin.close(fd) }
    }

    public func close() {
        finish(APIError.transport(UIString.socketClosed.text(UILanguage.stored())))
    }

    private func finish(_ error: Error) {
        if fd >= 0 { Darwin.shutdown(fd, SHUT_RDWR); Darwin.close(fd); fd = -1 }
        let continuations = pending.values
        pending.removeAll()
        for continuation in continuations { continuation.resume(throwing: error) }
    }

    public func send(requestBody: Data) async throws -> Data {
        guard fd >= 0 else { throw APIError.transport(UIString.coreDisconnected.text(UILanguage.stored())) }
        guard requestBody.count <= 1 << 20,
              let object = try? JSONSerialization.jsonObject(with: requestBody) as? [String: Any],
              let id = object["id"] as? Int64 else { throw APIError.invalidResponse(UIString.invalidRequest.text(UILanguage.stored())) }
        guard pending[id] == nil else { throw APIError.invalidResponse(UIString.pendingRequest.text(UILanguage.stored())) }
        if !readerStarted {
            let readerFD = Darwin.dup(fd)
            guard readerFD >= 0 else { throw APIError.transport(UIString.duplicateSocket.text(UILanguage.stored())) }
            readerStarted = true
            Task.detached { [weak self] in
                defer { Darwin.close(readerFD) }
                while true {
                    do {
                        let header = try Self.readExact(fd: readerFD, count: 4)
                        let length = header.withUnsafeBytes { $0.loadUnaligned(as: UInt32.self).bigEndian }
                        guard length > 0, Int(length) <= 64 << 20 else {
                            throw APIError.invalidResponse(String(format: UIString.invalidFrame.text(UILanguage.stored()), Int64(length)))
                        }
                        let body = try Self.readExact(fd: readerFD, count: Int(length))
                        await self?.handleFrame(body)
                    } catch {
                        await self?.finish(error)
                        return
                    }
                }
            }
        }
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                if Task.isCancelled { continuation.resume(throwing: CancellationError()); return }
                pending[id] = continuation
                do { try Self.writeFrame(fd: fd, body: requestBody) }
                catch { finish(error) }
            }
        } onCancel: {
            Task { await self.cancel(id: id) }
        }
    }

    private func cancel(id: Int64) {
        pending.removeValue(forKey: id)?.resume(throwing: CancellationError())
    }

    private struct FrameHeader: Decodable { let id: Int64 }

    private func handleFrame(_ frame: Data) {
        guard let id = try? JSONDecoder().decode(FrameHeader.self, from: frame).id else {
            finish(APIError.invalidResponse(UIString.invalidResponse.text(UILanguage.stored()))); return
        }
        pending.removeValue(forKey: id)?.resume(returning: frame)
    }

    private static func writeFrame(fd: Int32, body: Data) throws {
        var length = UInt32(body.count).bigEndian
        var frame = Data(capacity: 4 + body.count)
        withUnsafeBytes(of: &length) { frame.append(contentsOf: $0) }
        frame.append(body)
        try writeAll(fd: fd, data: frame)
    }

    private static func writeAll(fd: Int32, data: Data) throws {
        try data.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else { return }
            var offset = 0
            while offset < data.count {
                let n = Darwin.write(fd, base.advanced(by: offset), data.count - offset)
                if n > 0 {
                    offset += n
                } else if n < 0 && errno == EINTR {
                    continue
                } else {
                    throw APIError.transport(String(format: UIString.socketWrite.text(UILanguage.stored()), Int64(errno)))
                }
            }
        }
    }

    private static func readExact(fd: Int32, count: Int) throws -> Data {
        var buffer = Data(count: count)
        try buffer.withUnsafeMutableBytes { raw in
            guard let base = raw.baseAddress else { return }
            var offset = 0
            while offset < count {
                let n = Darwin.read(fd, base.advanced(by: offset), count - offset)
                if n > 0 {
                    offset += n
                } else if n == 0 {
                    throw APIError.transport(UIString.connectionLost.text(UILanguage.stored()))
                } else if errno == EINTR {
                    continue
                } else {
                    throw APIError.transport(String(format: UIString.socketRead.text(UILanguage.stored()), Int64(errno)))
                }
            }
        }
        return buffer
    }

}
