import UniformTypeIdentifiers
import SwiftUI
import ShioriCore

struct EditorPalette: Equatable, Sendable {
    static let key = "editorPalette"
    static let gruvbox = "282828 3c3836 504945 665c54 bdae93 d5c4a1 ebdbb2 fbf1c7 fb4934 fe8019 fabd2f b8bb26 8ec07c 83a598 d3869b d65d0e"
    private let colors: [UInt32]

    init?(_ value: String) {
        let fields = value.split(separator: " ")
        guard fields.count == 16, fields.allSatisfy({ $0.count == 6 && $0.allSatisfy(\.isHexDigit) }) else { return nil }
        colors = fields.compactMap { UInt32($0, radix: 16) }
    }

    // Read only the sixteen Base16 scalar entries, including indented palette blocks.
    static func read(_ yaml: String) -> String? {
        var entries: [String: String] = [:]
        for line in yaml.split(whereSeparator: \.isNewline) {
            let pair = line.split(separator: ":", maxSplits: 1)
            guard pair.count == 2 else { continue }
            let key = pair[0].trimmingCharacters(in: .whitespaces).lowercased()
            guard key.hasPrefix("base"), key.count == 6 else { continue }
            let value = pair[1].split(whereSeparator: \.isWhitespace).first ?? ""
            entries[key] = value.trimmingCharacters(in: CharacterSet(charactersIn: "\"'#"))
        }
        let result = (0..<16).map { entries[String(format: "base%02x", $0)] ?? "" }.joined(separator: " ")
        return EditorPalette(result) == nil ? nil : result
    }

    subscript(index: Int) -> NSColor {
        let rgb = colors[index]
        return NSColor(srgbRed: CGFloat(rgb >> 16) / 255, green: CGFloat((rgb >> 8) & 255) / 255,
                       blue: CGFloat(rgb & 255) / 255, alpha: 1)
    }

    var appearance: ColorScheme {
        let bg = self[0]
        return bg.redComponent * 0.299 + bg.greenComponent * 0.587 + bg.blueComponent * 0.114 < 0.5 ? .dark : .light
    }

    func syntax(_ kind: SyntaxTokenKind) -> NSColor {
        switch kind {
        case .keyword: self[14]
        case .type: self[10]
        case .string: self[11]
        case .number: self[9]
        case .comment: self[4]
        case .function: self[13]
        case .property: self[8]
        }
    }
}

extension EnvironmentValues {
    @Entry var editorPalette: EditorPalette? = nil
}

struct PaletteSettings: View {
    let language: UILanguage
    @AppStorage(EditorPalette.key) private var saved = ""
    @State private var draft = ""
    @State private var invalid = false

    var body: some View {
        Section(UIString.editorColors.text(language)) {
            Picker(UIString.editorColors.text(language), selection: $draft) {
                Text(UIString.system.text(language)).tag("")
                Text("Gruvbox Dark").tag(EditorPalette.gruvbox)
                if !draft.isEmpty && draft != EditorPalette.gruvbox { Text("Base16").tag(draft) }
            }
            if let palette = EditorPalette(draft) {
                HStack(spacing: 0) {
                    ForEach(0..<16, id: \.self) { index in Color(nsColor: palette[index]) }
                }.frame(height: 18)
            }
            Button(UIString.loadPalette.text(language)) {
                let panel = NSOpenPanel()
                panel.allowedContentTypes = [.yaml]
                guard panel.runModal() == .OK, let url = panel.url else { return }
                guard let text = try? String(contentsOf: url, encoding: .utf8),
                      let value = EditorPalette.read(text) else { invalid = true; return }
                draft = value
                invalid = false
            }
            if invalid { Text(UIString.invalidPalette.text(language)).foregroundStyle(.red) }
            Button(UIString.save.text(language)) { saved = draft }.disabled(draft == saved)
        }
        .onAppear { draft = saved }
    }
}
