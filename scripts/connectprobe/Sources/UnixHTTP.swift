import Connect
import Foundation
import NIOCore
import NIOHTTP1
import NIOHTTP2
import NIOPosix

// The probe uses only unary and server-streaming POSTs. Each sends one body.
struct UnixHTTP: HTTPClientInterface {
    let connection: Channel
    let multiplexer: NIOHTTP2Handler.StreamMultiplexer

    static func adopt(_ fd: Int32) async throws -> UnixHTTP {
        var cred = xucred()
        var size = socklen_t(MemoryLayout<xucred>.size)
        guard getsockopt(fd, SOL_LOCAL, LOCAL_PEERCRED, &cred, &size) == 0,
              cred.cr_uid == getuid(), fcntl(fd, F_SETFL, O_NONBLOCK) == 0 else {
            close(fd)
            throw ProbeError("Invalid Unix peer or descriptor")
        }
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
                try child.pipeline.syncOperations.addHandler(HTTP2FramePayloadToHTTP1ClientCodec(httpProtocol: .http))
                try child.pipeline.syncOperations.addHandler(Receiver(reply))
            }
        }
        stream.whenFailure { reply.fail($0) }
        return RequestCallbacks(cancel: {
            stream.whenSuccess { $0.close(promise: nil) }
        }, sendData: { data in
            stream.whenSuccess { child in
                var headers: HTTPHeaders = ["host": "localhost"]
                for (key, values) in request.headers {
                    for value in values { headers.add(name: key, value: value) }
                }
                let head = HTTPRequestHead(version: .http1_1, method: .POST, uri: request.url.path, headers: headers)
                child.write(HTTPClientRequestPart.head(head), promise: nil)
                child.write(HTTPClientRequestPart.body(.byteBuffer(ByteBuffer(bytes: data))), promise: nil)
                child.writeAndFlush(HTTPClientRequestPart.end(nil), promise: nil)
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
        switch self {
        case .unary(let callback):
            callback(.init(code: .unavailable, headers: [:], message: nil, trailers: [:],
                           error: error, tracingInfo: nil))
        case .stream(let callbacks):
            callbacks.receiveClose(.unavailable, [:], error)
        }
    }
}

private final class Receiver: ChannelInboundHandler {
    typealias InboundIn = HTTPClientResponsePart
    private var reply: Reply?
    private var headers: Headers = [:]
    private var status = 0
    private var body = Data()

    init(_ reply: Reply) { self.reply = reply }

    func channelRead(context: ChannelHandlerContext, data: NIOAny) {
        guard let reply else { return }
        switch unwrapInboundIn(data) {
        case .head(let head):
            status = Int(head.status.code)
            for (key, value) in head.headers { headers[key.lowercased(), default: []].append(value) }
            if case .stream(let callbacks) = reply { callbacks.receiveResponseHeaders(headers) }
        case .body(let buffer):
            switch reply {
            case .unary: body.append(contentsOf: buffer.readableBytesView)
            case .stream(let callbacks): callbacks.receiveResponseData(Data(buffer.readableBytesView))
            }
        case .end:
            self.reply = nil
            let code = Code.fromHTTPStatus(status)
            switch reply {
            case .unary(let callback):
                callback(.init(code: code, headers: headers, message: body, trailers: [:],
                               error: nil, tracingInfo: .init(httpStatus: status)))
            case .stream(let callbacks): callbacks.receiveClose(code, [:], nil)
            }
        }
    }

    func errorCaught(context: ChannelHandlerContext, error: Error) {
        reply?.fail(error)
        reply = nil
        context.close(promise: nil)
    }

    func channelInactive(context: ChannelHandlerContext) {
        reply?.fail(ChannelError.eof)
        reply = nil
    }
}
