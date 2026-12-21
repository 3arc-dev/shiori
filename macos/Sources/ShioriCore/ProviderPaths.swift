import Foundation

public enum ProviderPaths {
    private static func file(_ root: String) -> URL {
        URL(fileURLWithPath: root).appendingPathComponent("local/provider-paths.json")
    }

    public static func load(root: String) throws -> [String: String] {
        do {
            return try JSONDecoder().decode([String: String].self, from: Data(contentsOf: file(root)))
        } catch CocoaError.fileReadNoSuchFile {
            return [:]
        }
    }

    public static func save(_ paths: [String: String], root: String) throws {
        let url = file(root)
        try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        try JSONEncoder().encode(paths).write(to: url, options: .atomic)
    }
}
