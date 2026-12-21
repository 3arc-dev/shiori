import Foundation
import XCTest
import ShioriCore

private actor DiagnosticsTransport: TestRPCTransport {
    private(set) var method: String?

    func call(method: String, params: Data) async throws -> Data {
        self.method = method
        let response: [String: Any] = [
            "source": "daemon", "pathsError": "invalid override", "providers": [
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

    func testReloadPreservesEditsAndClearsWhileRefreshingOtherPaths() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: root) }
        let saved = ["pi": "/bin/sh", "agy": "/bin/sh"]
        let draft = ["pi": "unfinished", "codex": "/bin/sh"]
        let latest = ["pi": "/bin/sh", "agy": "/bin/sh", "claude": "/bin/sh"]
        try ProviderPaths.save(latest, root: root.path)
        let refreshed = try ProviderPaths.reload(root: root.path, saved: saved, draft: draft)
        XCTAssertEqual(refreshed.saved, latest)
        XCTAssertEqual(refreshed.draft, ["pi": "unfinished", "codex": "/bin/sh", "claude": "/bin/sh"])
        try Data("{".utf8).write(to: root.appendingPathComponent("local/provider-paths.json"))
        XCTAssertThrowsError(try ProviderPaths.reload(root: root.path, saved: latest, draft: refreshed.draft))
    }

    func testDiagnosticsRPCDecodingAndDisplay() async throws {
        let transport = DiagnosticsTransport()
        let client = APIClient(transport: transport)
        let result = try await client.fetchProviderDiagnostics()
        let method = await transport.method
        XCTAssertEqual(method, "providers.diagnostics")
        XCTAssertEqual(result.source, "daemon")
        XCTAssertEqual(result.pathsError, "invalid override")
        XCTAssertEqual(result.providers.count, 2)
        XCTAssertEqual(result.providers[0].path, "/tmp/bin/codex")
        XCTAssertEqual(result.providers[0].displayResolvedPath, "/tmp/lib/codex")
        XCTAssertEqual(result.providers[0].version, "codex 1.2.3")
        XCTAssertNil(result.providers[0].displayError)
        XCTAssertNil(result.providers[1].path)
        XCTAssertEqual(result.providers[1].displayError, "executable not found")
    }
}
