import Foundation
import XCTest
import ShioriCore

private actor DiagnosticsTransport: TestRPCTransport {
    private(set) var method: String?

    func call(method: String, params: Data) async throws -> Data {
        self.method = method
        let response: [String: Any] = [
            "source": "daemon", "providers": [
                ["provider": "codex", "path": "/tmp/bin/codex", "resolvedPath": "/tmp/lib/codex", "version": "codex 1.2.3", "available": true],
                ["provider": "claude", "available": false, "error": "executable not found"],
            ],
        ]
        return try JSONSerialization.data(withJSONObject: response)
    }

    func close() {}
}

final class ProviderDiagnosticsTests: XCTestCase {
    func testProviderPathSaveAndClear() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: root) }
        XCTAssertEqual(try ProviderPaths.load(root: root.path), [:])
        let paths = ["codex": "/bin/sh"]
        try ProviderPaths.save(paths, root: root.path)
        XCTAssertEqual(try ProviderPaths.load(root: root.path), paths)
        let file = root.appendingPathComponent("local/provider-paths.json")
        for invalid in [file.path, root.path, "sh"] {
            XCTAssertThrowsError(try ProviderPaths.save(["codex": invalid], root: root.path))
            XCTAssertEqual(try ProviderPaths.load(root: root.path), paths)
        }
        try ProviderPaths.save([:], root: root.path)
        XCTAssertEqual(try ProviderPaths.load(root: root.path), [:])
        let malformed = Data("{".utf8)
        try malformed.write(to: file)
        XCTAssertThrowsError(try ProviderPaths.save(paths, root: root.path))
        XCTAssertEqual(try Data(contentsOf: file), malformed)
    }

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
