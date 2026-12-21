import Connect
import Darwin
import Foundation
import NIOCore
import NIOHTTP1
import NIOHTTP2
import NIOPosix
import ShioriShared

// Unary and server-streaming Connect RPCs each send one POST on their own HTTP/2 stream.
struct UnixHTTP: HTTPClientInterface {
    let connection: Channel
    private let multiplexer: NIOHTTP2Handler.StreamMultiplexer

    static func adopt(_ fd: Int32) async throws -> UnixHTTP {
        do {
            try verifyLocalPeerCredential(fd: fd)
            guard fcntl(fd, F_SETFL, O_NONBLOCK) == 0 else {
                throw NSError(domain: NSPOSIXErrorDomain, code: Int(errno))
            }
        } catch {
            Darwin.close(fd)
            throw error
        }
        // NIO owns the descriptor from here, including on pipeline setup failure.
        return try await ClientBootstrap(group: MultiThreadedEventLoopGroup.singleton)
            .withConnectedSocket(fd) { channel in
                channel.configureHTTP2Pipeline(
                    mode: .client, connectionConfiguration: .init(), streamConfiguration: .init(),
                    inboundStreamInitializer: { $0.close() }
                ).map { UnixHTTP(connection: channel, multiplexer: $0) }
            }
    }

    private func open(_ request: HTTPRequest<Data?>, reply: Reply) -> RequestCallbacks<Data> {
        let stream = multiplexer.createStreamChannel { child in
            child.eventLoop.makeCompletedFuture {
                // Creation runs on a later event loop tick, possibly after disconnection.
                guard connection.isActive else { throw ChannelError.eof }
                try child.pipeline.syncOperations.addHandler(HTTP2FramePayloadToHTTP1ClientCodec(httpProtocol: .http))
                try child.pipeline.syncOperations.addHandler(Receiver(reply))
            }
        }
        stream.whenFailure { reply.fail($0) }
        return RequestCallbacks(cancel: {
            stream.whenSuccess { $0.pipeline.fireErrorCaught(ConnectError.canceled()) }
        }, sendData: { data in
            stream.whenSuccess { child in
                guard child.isActive else { return }
                guard data.count <= 1 << 20 else {
                    child.pipeline.fireErrorCaught(ConnectError(code: .resourceExhausted, message: "Request exceeds 1 MiB"))
                    return
                }
                var headers: HTTPHeaders = ["host": "localhost"]
                for (key, values) in request.headers {
                    for value in values { headers.add(name: key, value: value) }
                }
                let head = HTTPRequestHead(version: .http1_1, method: .POST, uri: request.url.path, headers: headers)
                child.write(HTTPClientRequestPart.head(head), promise: nil)
                child.write(HTTPClientRequestPart.body(.byteBuffer(ByteBuffer(bytes: data))), promise: nil)
                let deadline = child.eventLoop.scheduleTask(in: .seconds(10)) {
                    child.pipeline.fireErrorCaught(ConnectError(code: .deadlineExceeded, message: "RPC write timed out"))
                }
                child.writeAndFlush(HTTPClientRequestPart.end(nil)).whenComplete { result in
                    deadline.cancel()
                    if case .failure(let error) = result { child.pipeline.fireErrorCaught(error) }
                }
            }
        }, sendClose: {})
    }

    func unary(request: HTTPRequest<Data?>, onMetrics: @escaping @Sendable (HTTPMetrics) -> Void,
               onResponse: @escaping @Sendable (HTTPResponse) -> Void) -> Cancelable {
        let call = open(request, reply: .unary(onResponse))
        call.sendData(request.message ?? Data())
        return Cancelable(cancel: call.cancel)
    }

    func stream(request: HTTPRequest<Data?>, responseCallbacks: ResponseCallbacks) -> RequestCallbacks<Data> {
        open(request, reply: .stream(responseCallbacks))
    }
}

private enum Reply: Sendable {
    case unary(@Sendable (HTTPResponse) -> Void)
    case stream(ResponseCallbacks)

    func fail(_ error: Error) {
        let failure = error as? ConnectError
            ?? ConnectError(code: .unavailable, message: error.localizedDescription, exception: error)
        switch self {
        case .unary(let callback):
            callback(.init(code: failure.code, headers: [:], message: nil, trailers: [:], error: failure, tracingInfo: nil))
        case .stream(let callbacks):
            callbacks.receiveClose(failure.code, [:], failure)
        }
    }
}

private final class Receiver: ChannelInboundHandler {
    typealias InboundIn = HTTPClientResponsePart
    private static let responseLimit = 64 << 20
    private static let tooLarge = ConnectError(code: .resourceExhausted, message: "Response exceeds 64 MiB",
                                               exception: APIError.rpc(code: "response_too_large", message: "Response exceeds 64 MiB"))
    private var reply: Reply?
    private var headers: Headers = [:]
    private var status = 0
    private var body = Data()
    private var receivedEndStream = false

    init(_ reply: Reply) { self.reply = reply }

    func channelRead(context: ChannelHandlerContext, data: NIOAny) {
        guard let reply else { return }
        switch unwrapInboundIn(data) {
        case .head(let head):
            status = Int(head.status.code)
            for (key, value) in head.headers { headers[key.lowercased(), default: []].append(value) }
            if status == 200, case .stream(let callbacks) = reply {
                callbacks.receiveResponseHeaders(headers)
            }
        case .body(let buffer):
            if status == 200, case .stream(let callbacks) = reply {
                do { try receiveFrames(buffer, callbacks: callbacks) }
                catch { errorCaught(context: context, error: error) }
            } else if buffer.readableBytes <= Self.responseLimit - body.count {
                body.append(contentsOf: buffer.readableBytesView)
            } else {
                errorCaught(context: context, error: Self.tooLarge)
            }
        case .end:
            self.reply = nil
            let code = Code.fromHTTPStatus(status)
            switch reply {
            case .unary(let callback):
                callback(.init(code: code, headers: headers, message: body, trailers: [:],
                               error: nil, tracingInfo: .init(httpStatus: status)))
            case .stream(let callbacks):
                if code != .ok {
                    // A failed HTTP request has an unframed error body.
                    let error = ConnectError.from(code: code, headers: headers, trailers: [:], source: body)
                    callbacks.receiveClose(error.code, [:], error)
                } else if receivedEndStream {
                    callbacks.receiveClose(.ok, [:], nil)
                } else {
                    reply.fail(ChannelError.eof)
                }
            }
        }
    }

    // HTTP/2 DATA boundaries need not coincide with Connect's five-byte prefix or payload.
    private func receiveFrames(_ buffer: ByteBuffer, callbacks: ResponseCallbacks) throws {
        guard !receivedEndStream else { return }
        body.append(contentsOf: buffer.readableBytesView)
        while body.count >= 5 {
            let length = body.withUnsafeBytes { Int($0.loadUnaligned(fromByteOffset: 1, as: UInt32.self).bigEndian) }
            guard length <= Self.responseLimit else { throw Self.tooLarge }
            guard body.count >= 5 + length else { return }
            receivedEndStream = body[body.startIndex] & 0x02 != 0
            callbacks.receiveResponseData(body.prefix(5 + length))
            body.removeFirst(5 + length)
            if receivedEndStream { return }
        }
    }

    func errorCaught(context: ChannelHandlerContext, error: Error) {
        let pending = reply
        reply = nil
        pending?.fail(error)
        context.close(promise: nil)
    }

    func channelInactive(context: ChannelHandlerContext) {
        let pending = reply
        reply = nil
        pending?.fail(ChannelError.eof)
    }
}
