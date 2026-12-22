import Foundation

public enum ApprovalPrompts {
    public static func template(session: Bool, japanese: Bool) -> String {
        let name = (session ? "session" : "http") + (japanese ? "-japanese" : "-english")
        guard let url = Bundle.module.url(forResource: name, withExtension: "txt", subdirectory: "Templates"),
              let text = try? String(contentsOf: url, encoding: .utf8) else {
            return japanese ? "プロンプトを読み込めません。" : "Could not load the prompt."
        }
        return text.trimmingCharacters(in: .whitespacesAndNewlines)
    }
}
