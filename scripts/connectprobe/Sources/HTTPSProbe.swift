import Connect
import SwiftProtobuf
import CryptoKit
import Foundation
import Security

private func caSPKIPin(_ certificate: SecCertificate) -> String? {
    guard let key = SecCertificateCopyKey(certificate),
          let attributes = SecKeyCopyAttributes(key) as? [String: Any],
          attributes[kSecAttrKeyType as String] as? String == kSecAttrKeyTypeECSECPrimeRandom as String,
          attributes[kSecAttrKeySizeInBits as String] as? Int == 256,
          let point = SecKeyCopyExternalRepresentation(key, nil) as Data?,
          point.count == 65, point.first == 0x04
    else { return nil }

    // DER SubjectPublicKeyInfo for id-ecPublicKey, prime256v1 and a 65-byte uncompressed point.
    var spki = Data([
        0x30, 0x59, 0x30, 0x13, 0x06, 0x07, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x02, 0x01,
        0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07, 0x03, 0x42, 0x00,
    ])
    spki.append(point)
    return Data(SHA256.hash(data: spki)).base64EncodedString()
        .replacingOccurrences(of: "+", with: "-")
        .replacingOccurrences(of: "/", with: "_")
        .replacingOccurrences(of: "=", with: "")
}

private enum ProbeFailure: Error {
    case invalidOriginOrPin, unverifiedTLS, pinMismatch, redirectRejected
    case unexpectedEcho, wrongPinAcceptedOrUnrelatedError, redirectCheckFailed
    case unexpectedWatch, watchDidNotCancel
}

private let service = "/probe.v1.ProbeService/"

// One ephemeral session per RPC so even the negative test must perform its own handshake.
private final class ProbeDelegate: NSObject, URLSessionDataDelegate, @unchecked Sendable {
    let host: String
    let port: Int
    let pin: String
    let stream: ResponseCallbacks?
    let metrics: @Sendable (HTTPMetrics) -> Void
    private let lock = NSLock()
    private var failure: ProbeFailure? = .unverifiedTLS
    var rejection: ProbeFailure? { lock.withLock { failure } }

    init(host: String, port: Int, pin: String, stream: ResponseCallbacks?,
         metrics: @escaping @Sendable (HTTPMetrics) -> Void) {
        self.host = host
        self.port = port
        self.pin = pin
        self.stream = stream
        self.metrics = metrics
    }

    func urlSession(_ session: URLSession, didReceive challenge: URLAuthenticationChallenge,
                    completionHandler: @escaping @Sendable (URLSession.AuthChallengeDisposition, URLCredential?) -> Void) {
        let space = challenge.protectionSpace
        guard space.authenticationMethod == NSURLAuthenticationMethodServerTrust,
              space.host.trimmingCharacters(in: CharacterSet(charactersIn: "[]")) == host,
              space.port == port, let trust = space.serverTrust,
              let chain = SecTrustCopyCertificateChain(trust) as? [SecCertificate],
              chain.count >= 2, let ca = chain.last, let actual = caSPKIPin(ca) else {
            completionHandler(.cancelAuthenticationChallenge, nil)
            return
        }
        guard actual == pin else {
            lock.withLock { failure = .pinMismatch }
            completionHandler(.cancelAuthenticationChallenge, nil)
            return
        }
        guard SecTrustSetPolicies(trust, SecPolicyCreateSSL(true, host as CFString)) == errSecSuccess,
              SecTrustSetAnchorCertificates(trust, [ca] as CFArray) == errSecSuccess,
              SecTrustSetAnchorCertificatesOnly(trust, true) == errSecSuccess,
              SecTrustEvaluateWithError(trust, nil) else {
            completionHandler(.cancelAuthenticationChallenge, nil)
            return
        }
        lock.withLock { failure = nil }
        completionHandler(.useCredential, URLCredential(trust: trust))
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didReceive challenge: URLAuthenticationChallenge,
                    completionHandler: @escaping @Sendable (URLSession.AuthChallengeDisposition, URLCredential?) -> Void) {
        urlSession(session, didReceive: challenge, completionHandler: completionHandler)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest, completionHandler: @escaping @Sendable (URLRequest?) -> Void) {
        if response.statusCode == 307, response.url?.path == service + "Redirect",
           request.url?.absoluteURL == response.url?.absoluteURL.deletingLastPathComponent().appendingPathComponent("Echo") {
            lock.withLock { if failure == nil { failure = .redirectRejected } }
        }
        completionHandler(nil)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didFinishCollecting metrics: URLSessionTaskMetrics) {
        self.metrics(HTTPMetrics(taskMetrics: metrics))
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive response: URLResponse,
                    completionHandler: @escaping @Sendable (URLSession.ResponseDisposition) -> Void) {
        guard let http = response as? HTTPURLResponse, http.statusCode == 200, rejection == nil else {
            completionHandler(.cancel)
            return
        }
        stream?.receiveResponseHeaders(http.probeHeaders)
        completionHandler(.allow)
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
        stream?.receiveResponseData(data)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        session.finishTasksAndInvalidate()
        let canceled = (error as? URLError)?.code == .cancelled
        stream?.receiveClose(canceled ? .canceled : (error == nil ? .ok : .unknown), [:], error)
    }
}

private extension HTTPURLResponse {
    var probeHeaders: Headers {
        allHeaderFields.reduce(into: Headers()) { headers, pair in
            if let key = pair.key as? String { headers[key.lowercased()] = [String(describing: pair.value)] }
        }
    }
}

private struct ProbeHTTP: HTTPClientInterface {
    let host: String
    let port: Int
    let pin: String

    private func session(delegate: ProbeDelegate) -> URLSession {
        let config = URLSessionConfiguration.ephemeral
        config.tlsMinimumSupportedProtocolVersion = .TLSv13
        config.tlsMaximumSupportedProtocolVersion = .TLSv13
        config.urlCredentialStorage = nil
        config.httpCookieStorage = nil
        config.urlCache = nil
        config.timeoutIntervalForRequest = 10
        config.timeoutIntervalForResource = 15
        return URLSession(configuration: config, delegate: delegate, delegateQueue: nil)
    }

    private func makeRequest(_ request: HTTPRequest<Data?>, body: Data?) -> URLRequest {
        var result = URLRequest(url: request.url)
        result.httpMethod = request.method.rawValue
        result.httpBody = body
        for (name, values) in request.headers {
            result.setValue(values.joined(separator: ","), forHTTPHeaderField: name)
        }
        return result
    }

    func unary(request: HTTPRequest<Data?>, onMetrics: @escaping @Sendable (HTTPMetrics) -> Void,
               onResponse: @escaping @Sendable (HTTPResponse) -> Void) -> Cancelable {
        let delegate = ProbeDelegate(host: host, port: port, pin: pin, stream: nil, metrics: onMetrics)
        let session = session(delegate: delegate)
        let task = session.dataTask(with: makeRequest(request, body: request.message)) { data, response, error in
            defer { session.finishTasksAndInvalidate() }
            let http = response as? HTTPURLResponse
            let cause: Error?
            switch delegate.rejection {
            case .pinMismatch where http != nil: cause = ProbeFailure.wrongPinAcceptedOrUnrelatedError
            case .redirectRejected where http?.statusCode != 307: cause = ProbeFailure.redirectCheckFailed
            default: cause = delegate.rejection ?? error
            }
            let code: Code = cause == nil ? .fromHTTPStatus(http?.statusCode ?? 0) : .unavailable
            onResponse(HTTPResponse(
                code: code, headers: http?.probeHeaders ?? [:], message: data, trailers: [:],
                error: cause.map { ConnectError(code: code, message: String(describing: $0), exception: $0) },
                tracingInfo: http.map { .init(httpStatus: $0.statusCode) }
            ))
        }
        task.resume()
        return Cancelable { task.cancel() }
    }

    func stream(request: HTTPRequest<Data?>, responseCallbacks: ResponseCallbacks) -> RequestCallbacks<Data> {
        let delegate = ProbeDelegate(host: host, port: port, pin: pin, stream: responseCallbacks,
                                     metrics: responseCallbacks.receiveResponseMetrics)
        let session = session(delegate: delegate)
        // Server-only RPCs send a single framed input. URLSession closes the body after that POST.
        return RequestCallbacks(cancel: { session.invalidateAndCancel() }, sendData: { frame in
            session.dataTask(with: makeRequest(request, body: frame)).resume()
        }, sendClose: {})
    }
}

public func verifyHTTPS(origin: URL, pin: String) async throws {
    guard origin.scheme == "https", origin.user == nil, origin.password == nil,
          origin.query == nil, origin.fragment == nil, origin.path.isEmpty || origin.path == "/",
          let host = origin.host?.trimmingCharacters(in: CharacterSet(charactersIn: "[]")),
          !host.isEmpty, pin.utf8.count == 43 else { throw ProbeFailure.invalidOriginOrPin }

    typealias Value = Google_Protobuf_StringValue
    let headers: Headers = ["authorization": ["Bearer probe-only"]]
    let input = Value.with { $0.value = UUID().uuidString }
    func client(_ expectedPin: String) -> ProtocolClient {
        ProtocolClient(httpClient: ProbeHTTP(host: host, port: origin.port ?? 443, pin: expectedPin),
                       config: .init(host: origin.absoluteString, networkProtocol: .connect, codec: ProtoCodec(),
                                     responseCompressionPools: []))
    }
    func unary(_ rpc: ProtocolClient, _ method: String) async -> ResponseMessage<Value> {
        await rpc.unary(path: service + method, idempotencyLevel: .unknown, request: input, headers: headers)
    }

    let rpc = client(pin)
    let echo = await unary(rpc, "Echo")
    guard try echo.result.get().value == input.value else { throw ProbeFailure.unexpectedEcho }

    let wrongPin = (pin.first == "A" ? "B" : "A") + pin.dropFirst()
    let mismatch = await unary(client(wrongPin), "Echo")
    guard mismatch.error?.exception as? ProbeFailure == .pinMismatch else {
        throw ProbeFailure.wrongPinAcceptedOrUnrelatedError
    }
    let redirect = await unary(rpc, "Redirect")
    guard redirect.error?.exception as? ProbeFailure == .redirectRejected else {
        throw ProbeFailure.redirectCheckFailed
    }

    let watch: any ServerOnlyAsyncStreamInterface<Value, Value> = rpc.serverOnlyStream(
        path: service + "Watch", headers: headers
    )
    try watch.send(input)
    var received = false
    for await result in watch.results() {
        switch result {
        case .headers: continue
        case .message(let output):
            watch.cancel()
            guard !received, output.value == input.value else { throw ProbeFailure.unexpectedWatch }
            received = true
        case .complete(let code, let error, _):
            guard received, code == .canceled, (error as? URLError)?.code == .cancelled else {
                throw error ?? ProbeFailure.watchDidNotCancel
            }
            let check = await unary(rpc, "Canceled")
            guard try check.result.get().value == input.value else { throw ProbeFailure.watchDidNotCancel }
            return
        }
    }
    watch.cancel()
    throw ProbeFailure.watchDidNotCancel
}
