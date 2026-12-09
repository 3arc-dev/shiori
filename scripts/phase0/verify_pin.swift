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

private final class PinnedSessionDelegate: NSObject, URLSessionDataDelegate, @unchecked Sendable {
    enum TrustFailure: String {
        case originMismatch = "origin mismatch"
        case missingCA = "certificate chain missing local CA"
        case pinMismatch = "CA SPKI pin mismatch"
        case invalidTrust = "certificate trust evaluation failed"
    }

    let expectedHost: String
    let expectedPort: Int
    let expectedPin: String
    private let lock = NSLock()
    private var failure: TrustFailure?
    private var redirected = false

    init(expectedHost: String, expectedPort: Int, expectedPin: String) {
        self.expectedHost = expectedHost
        self.expectedPort = expectedPort
        self.expectedPin = expectedPin
    }

    var trustFailure: TrustFailure? { lock.withLock { failure } }
    var redirectRejected: Bool { lock.withLock { redirected } }

    private func validate(_ space: URLProtectionSpace, trust: SecTrust) -> TrustFailure? {
        guard space.host.trimmingCharacters(in: CharacterSet(charactersIn: "[]")) == expectedHost,
              space.port == expectedPort
        else { return .originMismatch }

        guard let chain = SecTrustCopyCertificateChain(trust) as? [SecCertificate],
              chain.count >= 2, let rootCA = chain.last
        else { return .missingCA }

        guard caSPKIPin(rootCA) == expectedPin else { return .pinMismatch }

        guard SecTrustSetAnchorCertificates(trust, [rootCA] as CFArray) == errSecSuccess,
              SecTrustSetAnchorCertificatesOnly(trust, true) == errSecSuccess,
              SecTrustEvaluateWithError(trust, nil)
        else { return .invalidTrust }

        return nil
    }

    func urlSession(
        _ session: URLSession,
        didReceive challenge: URLAuthenticationChallenge,
        completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void
    ) {
        let space = challenge.protectionSpace
        guard space.authenticationMethod == NSURLAuthenticationMethodServerTrust,
              let trust = space.serverTrust
        else {
            completionHandler(.cancelAuthenticationChallenge, nil)
            return
        }

        if let failure = validate(space, trust: trust) {
            lock.withLock { self.failure = failure }
            completionHandler(.cancelAuthenticationChallenge, nil)
        } else {
            completionHandler(.useCredential, URLCredential(trust: trust))
        }
    }

    func urlSession(
        _ session: URLSession,
        task: URLSessionTask,
        willPerformHTTPRedirection response: HTTPURLResponse,
        newRequest request: URLRequest,
        completionHandler: @escaping (URLRequest?) -> Void
    ) {
        lock.withLock { redirected = true }
        completionHandler(nil)
    }
}

struct ProbeResult {
    let passed: Bool
    let detail: String
}

let probeUsage = "--url https://<ip>:<port>/health --pin <caSpkiPin> [--expect ok|reject-tls|reject-redirect]"

func runProbe(arguments: [String]) async -> ProbeResult {
    var options: [String: String] = [:]
    guard arguments.count.isMultiple(of: 2) else { return ProbeResult(passed: false, detail: probeUsage) }
    for index in stride(from: 0, to: arguments.count, by: 2) {
        let key = arguments[index]
        guard ["--url", "--pin", "--expect"].contains(key), options[key] == nil else {
            return ProbeResult(passed: false, detail: probeUsage)
        }
        options[key] = arguments[index + 1]
    }

    let expectation = options["--expect"] ?? "ok"
    guard ["ok", "reject-tls", "reject-redirect"].contains(expectation),
          let url = options["--url"].flatMap({ URL(string: $0) }), url.scheme == "https",
          let host = url.host()?.trimmingCharacters(in: CharacterSet(charactersIn: "[]")),
          url.user == nil, url.password == nil,
          let pin = options["--pin"], pin.utf8.count == 43
    else { return ProbeResult(passed: false, detail: probeUsage) }

    let delegate = PinnedSessionDelegate(expectedHost: host, expectedPort: url.port ?? 443, expectedPin: pin)
    let configuration = URLSessionConfiguration.ephemeral
    configuration.tlsMinimumSupportedProtocolVersion = .TLSv13
    configuration.urlCache = nil
    configuration.httpCookieStorage = nil
    configuration.timeoutIntervalForRequest = 10
    configuration.timeoutIntervalForResource = 15

    let session = URLSession(configuration: configuration, delegate: delegate, delegateQueue: nil)
    defer { session.invalidateAndCancel() }

    var request = URLRequest(url: url)
    request.setValue("Bearer phase0-dummy-token", forHTTPHeaderField: "Authorization")

    do {
        let (_, response) = try await session.data(for: request)
        let status = (response as? HTTPURLResponse)?.statusCode ?? -1
        let passed = (expectation == "ok" && status == 200)
            || (expectation == "reject-redirect" && delegate.redirectRejected && (300...399).contains(status))
        return ProbeResult(passed: passed, detail: "\(expectation): status=\(status)")
    } catch {
        let passed = expectation == "reject-tls" && delegate.trustFailure == .pinMismatch
        return ProbeResult(passed: passed, detail: "\(expectation): \(delegate.trustFailure?.rawValue ?? error.localizedDescription)")
    }
}
