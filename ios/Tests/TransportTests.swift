import Foundation
import Security
import ShioriShared
import XCTest
@testable import ShioriIOS

final class TransportTests: XCTestCase {
    private let token = String(repeating: "A", count: 43)

    func testAppLimitsATSExceptionsToGatewayRanges() throws {
        let ats = try XCTUnwrap(Bundle.main.object(forInfoDictionaryKey: "NSAppTransportSecurity") as? NSDictionary)
        let exception = ["NSExceptionAllowsInsecureHTTPLoads": true]
        XCTAssertEqual(ats, ["NSExceptionDomains": [
            "10.0.0.0/8": exception,
            "172.16.0.0/12": exception,
            "192.168.0.0/16": exception,
            "100.64.0.0/10": exception,
            "fd7a:115c:a1e0::/48": exception,
        ]] as NSDictionary)
    }

    func testPairingDeviceNames() {
        XCTAssertTrue(validDeviceName("Phone 👨‍💻"))
        for name in ["", " trailing ", "bad\nname", "hidden\u{202E}", String(repeating: "あ", count: 43)] {
            XCTAssertFalse(validDeviceName(name))
        }
    }

    private func uri(_ origin: String) -> String {
        var query = URLComponents()
        query.queryItems = [URLQueryItem(name: "url", value: origin), URLQueryItem(name: "pin", value: token), URLQueryItem(name: "code", value: token)]
        return "shiori-pair://v1?" + query.percentEncodedQuery!
    }

    func testLANPairingOrigins() throws {
        for host in ["10.0.0.0", "172.16.0.0", "172.31.255.255", "192.168.0.0"] {
            _ = try PairingOffer(uri: uri("https://\(host):4318"))
        }
        for host in ["172.15.255.255", "172.32.0.0", "192.169.0.0", "169.254.0.0", "[fc00::]", "[fe80::]"] {
            XCTAssertThrowsError(try PairingOffer(uri: uri("https://\(host):4318")))
        }
        XCTAssertThrowsError(try PairingOffer(uri: uri("http://10.0.0.0:4318")))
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

    private let deviceID = String(repeating: "_", count: 42) + "8"
    private let machineID = "12345678-1234-4abc-8def-123456789abc"
    private let origin = URL(string: "https://100.64.0.0:4318")!

    func testSingleReceiptMigrationAndDirectOwnerSelection() throws {
        let viewer = try PairedDevice(origin: origin, pin: token, deviceID: deviceID, token: token,
                                      machineID: machineID, scope: "read-only")
        let owner = try PairedDevice(origin: URL(string: "https://100.64.0.1:4318")!, pin: token, deviceID: deviceID,
                                     token: token, machineID: UUID().uuidString, scope: "execute", machineName: "Laptop")
        let encoder = JSONEncoder()
        let original = try [PairedDevice].restorePairings(from: encoder.encode(viewer))
        let both = try [PairedDevice].restorePairings(from: encoder.encode(original + [owner]))
        XCTAssertEqual(both.map(\.machineID), [viewer.machineID, owner.machineID])
        XCTAssertThrowsError(try [PairedDevice].restorePairings(from: encoder.encode(both + [owner])))
        var thread = try JSONDecoder().decode(ThreadItem.self, from: Data(#"{"id":"t","title":"","provider":"codex","updatedAt":"","status":"idle","readOnly":true}"#.utf8))
        thread.ref = ThreadRef(machineId: owner.machineID, threadId: "t")
        thread.ownerMachineId = owner.machineID
        XCTAssertNil(original.owner(of: thread))
        XCTAssertEqual(both.owner(of: thread)?.origin, owner.origin)
        XCTAssertEqual(both.owner(of: thread)?.displayName, "Laptop")
        thread.ownerMachineId = viewer.machineID
        XCTAssertNil(both.owner(of: thread))
    }

    func testStoredDeviceRoundTripAndValidation() throws {
        for scope in ["read-only", "execute", "full"] {
            let device = try PairedDevice(origin: origin, pin: token, deviceID: deviceID, token: token,
                                          machineID: machineID.uppercased(), scope: scope)
            let data = try JSONEncoder().encode(device)
            let decoded = try XCTUnwrap(PairedDevice.restore(from: data))
            XCTAssertEqual(decoded.origin, origin)
            XCTAssertEqual(decoded.deviceID, deviceID)
            XCTAssertEqual(decoded.machineID, machineID.uppercased())
            XCTAssertEqual(decoded.token, token)
            XCTAssertEqual(decoded.scope, scope)
        }
        XCTAssertThrowsError(try PairedDevice(origin: URL(string: "https://127.0.0.1:4318")!, pin: token,
                                              deviceID: deviceID, token: token, machineID: machineID, scope: "full"))
    }

    func testPairingRejectsLegacyAndMalformedResponses() throws {
        func pair(_ id: String, _ secret: String, _ machine: String, _ scope: String) throws {
            _ = try PairedDevice(origin: origin, pin: token, deviceID: id, token: secret, machineID: machine, scope: scope)
        }
        for scope in ["", "read", "FULL", "full "] {
            XCTAssertThrowsError(try pair(deviceID, token, machineID, scope))
        }
        for value in ["", token + "=", String(token.dropLast()), String(token.dropLast()) + "B",
                      String(repeating: "/", count: 42) + "8"] {
            XCTAssertThrowsError(try pair(value, token, machineID, "full"))
            XCTAssertThrowsError(try pair(deviceID, value, machineID, "full"))
        }
        XCTAssertThrowsError(try pair(token, token, machineID, "full"))
        for machine in ["", machineID + "\n", machineID.replacingOccurrences(of: "-4abc", with: "-9abc"),
                        machineID.replacingOccurrences(of: "-8def", with: "-7def")] {
            XCTAssertThrowsError(try pair(deviceID, token, machine, "full"))
        }
    }

    func testStoredCredentialsRequireV2AndApprovedScope() throws {
        var record: [String: Any] = ["origin": origin.absoluteString, "pin": token, "token": token]
        func restore() throws -> PairedDevice? {
            try PairedDevice.restore(from: JSONSerialization.data(withJSONObject: record))
        }
        XCTAssertNil(try restore())
        record["deviceID"] = deviceID
        record["machineID"] = machineID
        record["scope"] = "full"
        XCTAssertNil(try restore())
        record["version"] = 1
        XCTAssertNil(try restore())
        record["version"] = 2
        XCTAssertEqual(try restore()?.scope, "full")
        record["version"] = 3
        XCTAssertThrowsError(try restore())
        record["version"] = 2
        record["scope"] = "unknown"
        XCTAssertThrowsError(try restore())
        record["scope"] = nil
        XCTAssertThrowsError(try restore())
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
