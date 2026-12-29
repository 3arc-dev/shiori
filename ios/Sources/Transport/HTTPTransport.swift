import Connect
import CryptoKit
import Foundation
import Security
import ShioriShared

public enum HTTPTransportError: Error {
    case unauthorized
    case status(Int)
    case invalidResponse
    case responseTooLarge
}

final class PinnedSessionDelegate: NSObject, URLSessionDataDelegate, @unchecked Sendable {
    private let host: String
    private let port: Int
    private let pin: String

    init(origin: URL, pin: String) {
        host = origin.host!.trimmingCharacters(in: CharacterSet(charactersIn: "[]"))
        port = origin.port!
        self.pin = pin
    }

    static func caPin(_ certificate: SecCertificate) -> String? {
        guard let key = SecCertificateCopyKey(certificate),
              let attributes = SecKeyCopyAttributes(key) as? [String: Any],
              attributes[kSecAttrKeyType as String] as? String == kSecAttrKeyTypeECSECPrimeRandom as String,
              attributes[kSecAttrKeySizeInBits as String] as? Int == 256,
              let point = SecKeyCopyExternalRepresentation(key, nil) as Data?,
              point.count == 65, point.first == 4 else { return nil }
        var spki = Data([0x30, 0x59, 0x30, 0x13, 0x06, 0x07, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x02, 0x01,
                         0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07, 0x03, 0x42, 0x00])
        spki.append(point)
        return Data(SHA256.hash(data: spki)).base64EncodedString()
            .replacingOccurrences(of: "+", with: "-").replacingOccurrences(of: "/", with: "_").replacingOccurrences(of: "=", with: "")
    }

    func urlSession(_ session: URLSession, didReceive challenge: URLAuthenticationChallenge,
                    completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void) {
        let space = challenge.protectionSpace
        guard space.authenticationMethod == NSURLAuthenticationMethodServerTrust,
              space.host.trimmingCharacters(in: CharacterSet(charactersIn: "[]")) == host,
              space.port == port, let trust = space.serverTrust,
              let chain = SecTrustCopyCertificateChain(trust) as? [SecCertificate],
              chain.count >= 2, let ca = chain.last, Self.caPin(ca) == pin,
              SecTrustSetPolicies(trust, SecPolicyCreateSSL(true, host as CFString)) == errSecSuccess,
              SecTrustSetAnchorCertificates(trust, [ca] as CFArray) == errSecSuccess,
              SecTrustSetAnchorCertificatesOnly(trust, true) == errSecSuccess,
              SecTrustEvaluateWithError(trust, nil) else {
            completionHandler(.cancelAuthenticationChallenge, nil)
            return
        }
        completionHandler(.useCredential, URLCredential(trust: trust))
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didReceive challenge: URLAuthenticationChallenge,
                    completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void) {
        // URLSession may turn a 401 into a challenge before delivering response headers.
        if (challenge.failureResponse as? HTTPURLResponse)?.statusCode == 401,
           challenge.protectionSpace.authenticationMethod != NSURLAuthenticationMethodServerTrust {
            (task.delegate as? RPCDelegate)?.fail(ConnectError(code: .unauthenticated, message: "Unauthorized"))
        }
        urlSession(session, didReceive: challenge, completionHandler: completionHandler)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}

public final class HTTPTransport: RPCTransport {
    private let device: PairedDevice
    private let session: URLSession
    private let api: ConnectAPI

    public init(device: PairedDevice) throws {
        try device.validate()
        self.device = device
        let session = Self.makeSession(origin: device.origin, pin: device.pin, machineID: device.machineID)
        self.session = session
        api = ConnectAPI(http: PinnedHTTPClient(session: session, origin: device.origin),
                         origin: device.origin.absoluteString, token: device.token)
    }

    deinit { session.invalidateAndCancel() }

    private static func makeSession(origin: URL, pin: String, machineID: String? = nil, pairing: Bool = false) -> URLSession {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.tlsMinimumSupportedProtocolVersion = .TLSv13
        if let machineID { configuration.httpAdditionalHeaders = ["Shiori-Machine-Id": machineID] }
        configuration.urlCache = nil
        configuration.requestCachePolicy = .reloadIgnoringLocalCacheData
        configuration.httpCookieStorage = nil
        configuration.urlCredentialStorage = nil
        // Bound the entire approval wait without limiting long-lived watch streams.
        configuration.timeoutIntervalForRequest = pairing ? 300 : 40
        if pairing { configuration.timeoutIntervalForResource = 300 }
        return URLSession(configuration: configuration, delegate: PinnedSessionDelegate(origin: origin, pin: pin), delegateQueue: nil)
    }

    public static func pair(_ offer: PairingOffer, name: String) async throws -> PairedDevice {
        guard validDeviceName(name) else { throw PairingError.invalidName }
        let session = makeSession(origin: offer.origin, pin: offer.pin, pairing: true)
        defer { session.invalidateAndCancel() }
        let api = ConnectAPI(http: PinnedHTTPClient(session: session, origin: offer.origin),
                             origin: offer.origin.absoluteString)
        let response = try await translatingAuthorization { try await api.pair(code: offer.code, name: name) }
        return try PairedDevice(origin: offer.origin, pin: offer.pin, deviceID: response.deviceID,
                                token: response.token, machineID: response.machineID, scope: response.scope,
                                machineName: response.machineName)
    }

    private static func translatingAuthorization<T>(_ operation: () async throws -> T) async throws -> T {
        do { return try await operation() }
        catch APIError.rpc("unauthorized", _) { throw HTTPTransportError.unauthorized }
    }

    public func call(method: String, params: Data) async throws -> Data {
        try await Self.translatingAuthorization { try await api.call(method: method, params: params) }
    }

    public func changes() async throws -> AsyncThrowingStream<ChangeNotice, Error> {
        let notices = try await Self.translatingAuthorization { try await api.changes() }
        // Pull from the same stream storage without adding a producer task or another queue.
        return AsyncThrowingStream(unfolding: {
            try await Self.translatingAuthorization {
                var iterator = notices.makeAsyncIterator()
                return try await iterator.next()
            }
        })
    }

    public func unregister() async throws {
        _ = try await call(method: "devices.unregister", params: Data("{}".utf8))
    }

    public func health() async throws {
        _ = try await Self.request(session: session, origin: device.origin, path: "health", body: nil, token: device.token)
    }

    static func request(session: URLSession, origin: URL, path: String, body: Data?, token: String?) async throws -> Data {
        guard body == nil else { throw HTTPTransportError.invalidResponse }
        var request = URLRequest(url: origin.appendingPathComponent(path))
        request.httpMethod = "GET"
        if let token { request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization") }
        let (bytes, response) = try await session.bytes(for: request)
        defer { bytes.task.cancel() }
        guard let http = response as? HTTPURLResponse else { throw HTTPTransportError.invalidResponse }
        if http.statusCode == 401 { throw HTTPTransportError.unauthorized }
        guard (200...299).contains(http.statusCode) else { throw HTTPTransportError.status(http.statusCode) }
        var data = Data()
        for try await byte in bytes {
            try Task.checkCancellation()
            guard data.count < PinnedHTTPClient.responseLimit else { throw HTTPTransportError.responseTooLarge }
            data.append(byte)
        }
        return data
    }

    public func close() async { session.invalidateAndCancel() }
}
