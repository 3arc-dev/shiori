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
        urlSession(session, didReceive: challenge, completionHandler: completionHandler)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}

public final class HTTPTransport: RPCTransport, @unchecked Sendable {
    private let device: PairedDevice
    private let session: URLSession
    private static let responseLimit = 4 << 20

    public init(device: PairedDevice) throws {
        try device.validate()
        self.device = device
        self.session = Self.makeSession(origin: device.origin, pin: device.pin)
    }

    private static func makeSession(origin: URL, pin: String) -> URLSession {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.tlsMinimumSupportedProtocolVersion = .TLSv13
        configuration.urlCache = nil
        configuration.requestCachePolicy = .reloadIgnoringLocalCacheData
        configuration.httpCookieStorage = nil
        configuration.urlCredentialStorage = nil
        configuration.timeoutIntervalForRequest = 40
        configuration.timeoutIntervalForResource = 45
        return URLSession(configuration: configuration, delegate: PinnedSessionDelegate(origin: origin, pin: pin), delegateQueue: nil)
    }

    static func request(session: URLSession, origin: URL, path: String, body: Data?, token: String?, timeout: TimeInterval = 40) async throws -> Data {
        var request = URLRequest(url: origin.appendingPathComponent(path))
        request.timeoutInterval = timeout
        request.httpMethod = body == nil ? "GET" : "POST"
        request.httpBody = body
        if body != nil { request.setValue("application/json", forHTTPHeaderField: "Content-Type") }
        if let token { request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization") }
        // URLSession negotiates and transparently decompresses gzip.
        let (bytes, response) = try await session.bytes(for: request)
        defer { bytes.task.cancel() }
        guard let http = response as? HTTPURLResponse else { throw HTTPTransportError.invalidResponse }
        if http.statusCode == 401 { throw HTTPTransportError.unauthorized }
        guard (200...299).contains(http.statusCode) else { throw HTTPTransportError.status(http.statusCode) }
        var data = Data()
        for try await byte in bytes {
            try Task.checkCancellation()
            guard data.count < responseLimit else { throw HTTPTransportError.responseTooLarge }
            data.append(byte)
        }
        return data
    }

    public static func pair(_ offer: PairingOffer, name: String) async throws -> PairedDevice {
        let session = makeSession(origin: offer.origin, pin: offer.pin)
        defer { session.invalidateAndCancel() }
        let body = try JSONEncoder().encode(PairRequest(code: offer.code, name: name))
        let data = try await request(session: session, origin: offer.origin, path: "pair", body: body, token: nil)
        let response = try JSONDecoder().decode(PairResponse.self, from: data)
        let device = PairedDevice(origin: offer.origin, pin: offer.pin, token: response.token)
        try device.validate()
        return device
    }

    public func send(requestBody: Data) async throws -> Data {
        try await Self.request(session: session, origin: device.origin, path: "rpc", body: requestBody, token: device.token)
    }

    public func health() async throws {
        _ = try await Self.request(session: session, origin: device.origin, path: "health", body: nil, token: device.token)
    }

    public func unregister() async throws {
        let request = Data(#"{"v":1,"id":1,"method":"devices.unregister","params":{}}"#.utf8)
        let data = try await Self.request(session: session, origin: device.origin, path: "rpc", body: request, token: device.token, timeout: 5)
        let response = try JSONDecoder().decode(UnregisterResponse.self, from: data)
        guard response.v == 1, response.id == 1 else { throw HTTPTransportError.invalidResponse }
        if let error = response.error { throw APIError.rpc(code: error.code, message: error.message) }
        guard response.result != nil else { throw HTTPTransportError.invalidResponse }
    }

    public func close() async { session.invalidateAndCancel() }
}

private struct PairRequest: Encodable { let code: String; let name: String }
private struct PairResponse: Decodable { let token: String }
private struct UnregisterResponse: Decodable {
    struct RPCError: Decodable { let code: String; let message: String }
    struct Result: Decodable {}
    let v: Int
    let id: Int
    let result: Result?
    let error: RPCError?
}
