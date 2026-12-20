import Foundation
import Security
import ShioriShared
import XCTest
@testable import ShioriIOS

final class TransportTests: XCTestCase {
    private let token = String(repeating: "A", count: 43)

    private func uri(_ origin: String) -> String {
        var query = URLComponents()
        query.queryItems = [URLQueryItem(name: "url", value: origin), URLQueryItem(name: "pin", value: token), URLQueryItem(name: "code", value: token)]
        return "shiori-pair://v1?" + query.percentEncodedQuery!
    }

    func testPairingOriginAndStrictURI() throws {
        // Test the starts of the Tailscale ranges and the MagicDNS suffix without DNS lookups.
        for origin in ["https://100.64.0.0:4318", "https://[fd7a:115c:a1e0::]:4318", "https://example.ts.net:4318"] {
            XCTAssertEqual(try PairingOffer(uri: uri(origin)).origin.absoluteString, origin)
        }
        for origin in ["http://100.64.0.0:4318", "https://192.0.2.1:4318", "https://[::1]:4318", "https://example.ts.net.example:4318", "https://example.ts.net:4318/", "https://u@100.64.0.0:4318", "https://100.64.0.0", "https://100.64.0.0:4318?q=x"] {
            XCTAssertThrowsError(try PairingOffer(uri: uri(origin)), origin)
        }
        XCTAssertThrowsError(try PairingOffer(uri: uri("https://100.64.0.0:4318") + "&code=" + token))
        XCTAssertThrowsError(try PairingOffer(uri: uri("https://100.64.0.0:4318") + "#fragment"))
        XCTAssertThrowsError(try PairingOffer(uri: String(repeating: "x", count: 2049)))
    }

    func testStoredDeviceRoundTripAndValidation() throws {
        let device = PairedDevice(origin: URL(string: "https://100.64.0.0:4318")!, pin: token, token: token)
        let decoded = try JSONDecoder().decode(PairedDevice.self, from: JSONEncoder().encode(device))
        XCTAssertEqual(decoded.origin, device.origin)
        XCTAssertNoThrow(try decoded.validate())
        let invalid = PairedDevice(origin: URL(string: "https://127.0.0.1:4318")!, pin: token, token: token)
        XCTAssertThrowsError(try invalid.validate())
    }

    func testCAPinMatchesExpectedAndRejectsDifferentPin() throws {
        let der = Data(base64Encoded: "MIIBVTCB/KADAgECAhROWmWsnufwa64+OmeBDIfrWKv3FzAKBggqhkjOPQQDAjARMQ8wDQYDVQQDDAZUZXN0Q0EwHhcNMjYxMjA4MDEyNzIyWhcNMjYxMjA5MDEyNzIyWjARMQ8wDQYDVQQDDAZUZXN0Q0EwWTATBgcqhkjOPQIBBggqhkjOPQMBBwNCAASvp1ltmM9ZCTNR/PXJv6AElHJUY4sBKHLC04MuIBd38SD4Ki97kCMymKK/vgOtduSNRomuQ2jJRHCuaTxk//uHozIwMDAdBgNVHQ4EFgQUEww48353kTI23tCnyeBGMJ89qrkwDwYDVR0TAQH/BAUwAwEB/zAKBggqhkjOPQQDAgNIADBFAiEA3/TOEl+PivQm8NN4cArLnJXjGYVwjwsx0gKzdpHVyr0CIE4s2OQKbhNsGSNsFKoJgCi69uWhf7mYmnQ6IdAkb1x4")!
        let certificate = try XCTUnwrap(SecCertificateCreateWithData(nil, der as CFData))
        let actual = PinnedSessionDelegate.caPin(certificate)
        XCTAssertEqual(actual, "NbV2GKKiBQw90DwUJ9WDF_TfgQ8tmlytcKakYUcQseo")
        XCTAssertNotEqual(actual, token)
    }

    func testRedirectIsRejected() throws {
        let origin = try XCTUnwrap(URL(string: "https://example.invalid:4318"))
        let delegate = PinnedSessionDelegate(origin: origin, pin: token)
        let session = URLSession(configuration: .ephemeral)
        defer { session.invalidateAndCancel() }
        let task = session.dataTask(with: origin)
        let response = try XCTUnwrap(HTTPURLResponse(url: origin, statusCode: 302, httpVersion: nil, headerFields: nil))
        var called = false
        delegate.urlSession(session, task: task, willPerformHTTPRedirection: response, newRequest: URLRequest(url: origin)) { request in
            called = true
            XCTAssertNil(request)
        }
        XCTAssertTrue(called)
    }
}

private final class StubProtocol: URLProtocol, @unchecked Sendable {
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() {
        guard request.url?.path != "/wait" else { return }
        if request.url?.lastPathComponent == "CreateDraft" {
            let response = HTTPURLResponse(url: request.url!, statusCode: 200, httpVersion: nil,
                                           headerFields: ["Content-Type": "application/proto"])!
            client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: Data(count: PinnedHTTPClient.responseLimit + 1))
            client?.urlProtocolDidFinishLoading(self)
            return
        }
        let response = HTTPURLResponse(url: request.url!, statusCode: 401, httpVersion: nil, headerFields: nil)!
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client?.urlProtocolDidFinishLoading(self)
    }
    override func stopLoading() {}
}

extension TransportTests {
    func testOversizeReplyIsNotAConfirmedRejection() async throws {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [StubProtocol.self]
        let session = URLSession(configuration: configuration)
        defer { session.invalidateAndCancel() }
        let origin = try XCTUnwrap(URL(string: "https://example.invalid:4318"))
        let api = ConnectAPI(http: PinnedHTTPClient(session: session, origin: origin),
                             origin: origin.absoluteString, token: token)
        do {
            _ = try await api.call(method: "threads.createDraft", params: Data("{}".utf8))
            XCTFail("expected oversized reply")
        } catch APIError.rpc("response_too_large", _) {
        } catch {
            XCTFail("unexpected error: \(error)")
        }
    }

    func testUnauthorizedAndCancellation() async throws {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [StubProtocol.self]
        let session = URLSession(configuration: configuration)
        defer { session.invalidateAndCancel() }
        let origin = try XCTUnwrap(URL(string: "https://example.invalid:4318"))
        do {
            _ = try await HTTPTransport.request(session: session, origin: origin, path: "health", body: nil, token: token)
            XCTFail("expected unauthorized")
        } catch HTTPTransportError.unauthorized {
        } catch { XCTFail("unexpected error: \(error)") }

        let task = Task { try await HTTPTransport.request(session: session, origin: origin, path: "wait", body: nil, token: nil) }
        task.cancel()
        do {
            _ = try await task.value
            XCTFail("expected cancellation")
        } catch is CancellationError {
        } catch let error as URLError where error.code == .cancelled {
        }
    }
}
