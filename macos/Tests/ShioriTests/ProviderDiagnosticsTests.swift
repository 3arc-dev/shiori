import Foundation
import XCTest
import ShioriCore

private actor DiagnosticsTransport: RPCTransport {
    private(set) var method: String?

    func send(requestBody: Data) async throws -> Data {
        let request = try JSONSerialization.jsonObject(with: requestBody) as! [String: Any]
        method = request["method"] as? String
        let response: [String: Any] = [
            "v": 1, "id": request["id"]!, "result": [
                "source": "daemon", "providers": [
                    ["provider": "codex", "path": "/tmp/bin/codex", "resolvedPath": "/tmp/lib/codex", "version": "codex 1.2.3", "available": true],
                    ["provider": "claude", "available": false, "error": "executable not found"],
                ],
            ],
        ]
        return try JSONSerialization.data(withJSONObject: response)
    }

    func close() {}
}

final class ProviderDiagnosticsTests: XCTestCase {
    func testDiagnosticsRPCDecodingAndDisplay() async throws {
        let transport = DiagnosticsTransport()
        let client = APIClient(transport: transport)
        let result = try await client.fetchProviderDiagnostics()
        let method = await transport.method
        XCTAssertEqual(method, "providers.diagnostics")
        XCTAssertEqual(result.source, "daemon")
        XCTAssertEqual(result.providers.count, 2)
        XCTAssertEqual(result.providers[0].path, "/tmp/bin/codex")
        XCTAssertEqual(result.providers[0].displayResolvedPath, "/tmp/lib/codex")
        XCTAssertEqual(result.providers[0].version, "codex 1.2.3")
        XCTAssertNil(result.providers[0].displayError)
        XCTAssertNil(result.providers[1].path)
        XCTAssertEqual(result.providers[1].displayError, "executable not found")
    }
}
