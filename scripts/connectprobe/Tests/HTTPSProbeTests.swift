import XCTest
import ConnectProbe

final class HTTPSProbeTests: XCTestCase {
    func testHTTPS() async throws {
        let env = ProcessInfo.processInfo.environment
        let url = try XCTUnwrap(URL(string: env["PROBE_ORIGIN"] ?? ""))
        try await verifyHTTPS(origin: url, pin: XCTUnwrap(env["PROBE_PIN"]))
    }
}
