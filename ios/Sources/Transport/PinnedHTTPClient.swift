import Connect
import Foundation
import ShioriShared
import os

struct PinnedHTTPClient: HTTPClientInterface {
    let session: URLSession
    let origin: URL
    static let responseLimit = 4 << 20

    private func post(_ request: HTTPRequest<Data?>, body: Data, delegate: RPCDelegate) -> URLSessionTask? {
        let url = request.url
        guard request.method == .post, url.scheme == "https", url.host == origin.host,
              url.port == origin.port, url.user == nil, url.password == nil,
              url.query == nil, url.fragment == nil else {
            delegate.fail(ConnectError(code: .invalidArgument, message: "Invalid RPC destination"))
            return nil
        }
        let pairing = url.lastPathComponent == "RequestPairing"
        guard body.count <= (pairing ? 4 << 10 : 1 << 20) else {
            delegate.fail(ConnectError(code: .resourceExhausted, message: "Request too large"))
            return nil
        }
        var post = URLRequest(url: url)
        post.httpMethod = "POST"
        post.timeoutInterval = url.lastPathComponent == "UnregisterSelf" ? 5 : session.configuration.timeoutIntervalForRequest
        for (name, values) in request.headers where !values.isEmpty {
            post.setValue(values.joined(separator: ","), forHTTPHeaderField: name)
        }
        post.setValue("identity", forHTTPHeaderField: "Accept-Encoding")
        // Keep the frame limit effective before Connect decompresses a message.
        post.setValue(nil, forHTTPHeaderField: "Connect-Accept-Encoding")
        post.setValue(String(body.count), forHTTPHeaderField: "Content-Length")
        delegate.body = body
        let task = session.uploadTask(withStreamedRequest: post)
        task.delegate = delegate
        task.resume()
        return task
    }

    func unary(request: HTTPRequest<Data?>, onMetrics: @escaping @Sendable (HTTPMetrics) -> Void,
               onResponse: @escaping @Sendable (HTTPResponse) -> Void) -> Cancelable {
        let delegate = RPCDelegate(metrics: onMetrics, result: .unary(onResponse))
        let task = post(request, body: request.message ?? Data(), delegate: delegate)
        return Cancelable { task?.cancel() }
    }

    private enum Watch {
        case pending(ResponseCallbacks)
        case running(URLSessionTask)
        case canceled
    }

    func stream(request: HTTPRequest<Data?>, responseCallbacks: ResponseCallbacks) -> RequestCallbacks<Data> {
        // A server-only stream sends exactly one frame. Release the callbacks from the
        // request side when the task takes ownership to avoid retaining the Connect stream.
        let watch = OSAllocatedUnfairLock(initialState: Watch.pending(responseCallbacks))
        return RequestCallbacks(cancel: {
            let previous = watch.withLock { state in
                defer { state = .canceled }
                return state
            }
            switch previous {
            case .pending(let callbacks): callbacks.receiveClose(.canceled, [:], ConnectError.canceled())
            case .running(let task): task.cancel()
            case .canceled: break
            }
        }, sendData: { frame in
            watch.withLock { state in
                guard case .pending(let callbacks) = state else { return }
                let delegate = RPCDelegate(metrics: callbacks.receiveResponseMetrics, result: .watch(callbacks))
                state = post(request, body: frame, delegate: delegate).map(Watch.running) ?? .canceled
            }
        }, sendClose: {})
    }
}

// URLSession retains this delegate until task completion. After resume, only the
// session's serial delegate queue accesses its mutable state.
final class RPCDelegate: NSObject, URLSessionDataDelegate, @unchecked Sendable {
    enum Result {
        case unary(@Sendable (HTTPResponse) -> Void)
        case watch(ResponseCallbacks)
    }

    private let metrics: @Sendable (HTTPMetrics) -> Void
    private let result: Result
    var body: Data?
    private var response: HTTPURLResponse?
    private var headers = Headers()
    private var buffer = Data()
    private var finished = false

    init(metrics: @escaping @Sendable (HTTPMetrics) -> Void, result: Result) {
        self.metrics = metrics
        self.result = result
    }

    func urlSession(_ session: URLSession, task: URLSessionTask,
                    needNewBodyStream completionHandler: @escaping @Sendable (InputStream?) -> Void) {
        // Supply the POST body once. Never replay a mutation after a failed upload.
        let stream = body.map { InputStream(data: $0) }
        body = nil
        completionHandler(stream)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didFinishCollecting metrics: URLSessionTaskMetrics) {
        self.metrics(HTTPMetrics(taskMetrics: metrics))
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive response: URLResponse,
                    completionHandler: @escaping @Sendable (URLSession.ResponseDisposition) -> Void) {
        guard let http = response as? HTTPURLResponse else {
            fail(ConnectError(code: .unknown, message: "Invalid HTTP response"))
            completionHandler(.cancel)
            return
        }
        self.response = http
        for (name, value) in http.allHeaderFields {
            if let key = name as? String, key.lowercased() != "content-encoding" {
                headers[key.lowercased()] = [String(describing: value)]
            }
        }
        if http.statusCode == 401 {
            fail(ConnectError(code: .unauthenticated, message: "Unauthorized"))
            completionHandler(.cancel)
            return
        }
        if case .watch(let callbacks) = result {
            guard http.statusCode == 200 else {
                let code: Code = http.statusCode == 429 ? .resourceExhausted : .fromHTTPStatus(http.statusCode)
                fail(ConnectError(code: code, message: "HTTP \(http.statusCode)", metadata: headers))
                completionHandler(.cancel)
                return
            }
            callbacks.receiveResponseHeaders(headers)
        }
        completionHandler(.allow)
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
        guard !finished else { return }
        switch result {
        case .unary:
            guard data.count <= PinnedHTTPClient.responseLimit - buffer.count else {
                fail(ConnectError(code: .resourceExhausted, message: "Response too large",
                                  exception: APIError.rpc(code: "response_too_large", message: "Response exceeds 4 MiB")))
                dataTask.cancel()
                return
            }
            buffer.append(data)
        case .watch(let callbacks):
            receiveFrames(data, callbacks: callbacks)
            if finished { dataTask.cancel() }
        }
    }

    private func receiveFrames(_ data: Data, callbacks: ResponseCallbacks) {
        // Validate each length before Connect can buffer a partial frame. Watch
        // messages contain only an instance ID and generation. Allow room for error details.
        var remaining = data[...]
        while !remaining.isEmpty {
            if buffer.count < 5 {
                let prefix = remaining.prefix(5 - buffer.count)
                buffer.append(prefix)
                remaining = remaining.dropFirst(prefix.count)
                guard buffer.count == 5 else { return }
            }
            guard buffer[0] == 0 || buffer[0] == 2 else {
                fail(ConnectError(code: .internalError, message: "Unsupported watch frame flags"))
                return
            }
            let length = buffer[1...4].reduce(0) { ($0 << 8) | Int($1) }
            guard length <= 64 << 10 else {
                fail(ConnectError(code: .resourceExhausted, message: "Watch frame too large",
                                  exception: APIError.rpc(code: "response_too_large", message: "Watch frame too large")))
                return
            }
            let payload = remaining.prefix(5 + length - buffer.count)
            buffer.append(payload)
            remaining = remaining.dropFirst(payload.count)
            guard buffer.count == 5 + length else { return }
            let terminal = buffer[0] == 2
            callbacks.receiveResponseData(buffer)
            buffer.removeAll(keepingCapacity: true)
            if terminal {
                // Connect decodes the end-stream error. Never replace it with cancellation.
                finished = true
                callbacks.receiveClose(.ok, [:], nil)
                return
            }
        }
    }

    func fail(_ error: ConnectError) {
        guard !finished else { return }
        finished = true
        switch result {
        case .unary(let callback):
            callback(HTTPResponse(code: error.code, headers: headers, message: nil, trailers: [:],
                                  error: error, tracingInfo: response.map { .init(httpStatus: $0.statusCode) }))
        case .watch(let callbacks):
            callbacks.receiveClose(error.code, [:], error)
        }
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        guard !finished else { return }
        if let error {
            let code: Code = (error as? URLError)?.code == .cancelled ? .canceled : .unavailable
            fail(ConnectError(code: code, message: error.localizedDescription, exception: error))
            return
        }
        guard let response, case .unary(let callback) = result else {
            fail(ConnectError(code: .unavailable, message: "Missing RPC response or end-stream frame"))
            return
        }
        finished = true
        let status = response.statusCode
        let code: Code = status == 429 ? .resourceExhausted : .fromHTTPStatus(status)
        callback(HTTPResponse(code: code, headers: headers, message: buffer, trailers: [:],
                              error: nil, tracingInfo: .init(httpStatus: status)))
    }
}
