import Foundation

public enum ApprovalPrompts {
    public static func template(session: Bool, japanese: Bool) -> String {
        let name = (session ? "session" : "http") + (japanese ? "-japanese" : "-english")
        let bundle = Bundle.main.url(forResource: "Shiori_ApprovalPrompts", withExtension: "bundle")
            .flatMap(Bundle.init(url:)) ?? Bundle.module
        guard let url = bundle.url(forResource: name, withExtension: "txt", subdirectory: "Templates"),
              let text = try? String(contentsOf: url, encoding: .utf8) else {
            return japanese ? "プロンプトを読み込めません。" : "Could not load the prompt."
        }
        return text.trimmingCharacters(in: .whitespacesAndNewlines)
    }
}
