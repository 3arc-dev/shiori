import AppKit
import UniformTypeIdentifiers
import SwiftUI
import ShioriCore

struct EditorPalette: Equatable, Sendable {
    private let colors: [UInt32]

    init?(_ value: String) {
        let fields = value.split(separator: " ")
        guard fields.count == 16, fields.allSatisfy({ $0.count == 6 && $0.allSatisfy { $0.isASCII && $0.isHexDigit } }) else { return nil }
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
    @Entry var systemAppearanceOverride: ColorScheme? = nil
}

@MainActor
@Observable
final class SystemAppearanceObserver {
    static let shared = SystemAppearanceObserver()

    var colorScheme: ColorScheme
    var increaseContrast: Bool
    @ObservationIgnored private var appearanceObservation: NSKeyValueObservation?
    @ObservationIgnored nonisolated(unsafe) private var contrastObserver: NSObjectProtocol?

    private init() {
        let app = NSApp ?? NSApplication.shared
        self.colorScheme = Self.resolve(app.effectiveAppearance)
        self.increaseContrast = NSWorkspace.shared.accessibilityDisplayShouldIncreaseContrast
        self.appearanceObservation = app.observe(\.effectiveAppearance, options: [.new]) { [weak self] app, _ in
            if Thread.isMainThread {
                MainActor.assumeIsolated {
                    let next = Self.resolve(app.effectiveAppearance)
                    if self?.colorScheme != next {
                        self?.colorScheme = next
                    }
                }
            } else {
                Task { @MainActor [weak self] in
                    let next = Self.resolve(app.effectiveAppearance)
                    if self?.colorScheme != next {
                        self?.colorScheme = next
                    }
                }
            }
        }
        self.contrastObserver = NSWorkspace.shared.notificationCenter.addObserver(
            forName: NSWorkspace.accessibilityDisplayOptionsDidChangeNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            MainActor.assumeIsolated {
                let next = NSWorkspace.shared.accessibilityDisplayShouldIncreaseContrast
                if self?.increaseContrast != next {
                    self?.increaseContrast = next
                }
            }
        }
    }

    deinit {
        if let contrastObserver {
            NSWorkspace.shared.notificationCenter.removeObserver(contrastObserver)
        }
    }

    static func resolve(_ appearance: NSAppearance?) -> ColorScheme {
        appearance?.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? .dark : .light
    }
}

struct WindowAppearanceSync: NSViewRepresentable {
    let appearance: ColorScheme?
    let highContrast: Bool

    func makeNSView(context: Context) -> AppearanceAnchorView {
        let view = AppearanceAnchorView()
        view.desiredAppearance = appearance
        view.highContrast = highContrast
        return view
    }

    func updateNSView(_ nsView: AppearanceAnchorView, context: Context) {
        nsView.desiredAppearance = appearance
        nsView.highContrast = highContrast
        nsView.applyToWindow()
    }

    final class AppearanceAnchorView: NSView {
        var desiredAppearance: ColorScheme?
        var highContrast = false

        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            applyToWindow()
        }

        func applyToWindow() {
            guard let window else { return }
            let target = Self.appearanceName(for: desiredAppearance, highContrast: highContrast)
                .flatMap(NSAppearance.init(named:))
            if window.appearance != target {
                window.appearance = target
            }
        }

        static func appearanceName(for scheme: ColorScheme?, highContrast: Bool) -> NSAppearance.Name? {
            guard let scheme else { return nil }
            return switch (scheme, highContrast) {
            case (.dark, true): .accessibilityHighContrastDarkAqua
            case (.dark, false): .darkAqua
            case (.light, true): .accessibilityHighContrastAqua
            case (.light, false): .aqua
            @unknown default: .aqua
            }
        }
    }
}

struct ColorTheme: Codable, Identifiable, Equatable, Sendable {
    let id: String
    let name: String
    let variant: String
    let value: String

    static let catalog: [ColorTheme] = {
        let bundle = Bundle.main.url(forResource: "Shiori_ShioriApp", withExtension: "bundle")
            .flatMap(Bundle.init(url:)) ?? Bundle.module
        guard let url = bundle.url(forResource: "catalog", withExtension: "json", subdirectory: "Base16"),
              let data = try? Data(contentsOf: url),
              let themes = try? JSONDecoder().decode([ColorTheme].self, from: data) else { return [] }
        return themes
    }()

    init?(name: String, yaml: String) {
        guard let value = EditorPalette.read(yaml), let palette = EditorPalette(value) else { return nil }
        id = "import-" + value.lowercased()
        self.name = name
        variant = palette.appearance == .dark ? "dark" : "light"
        self.value = value
    }
}

struct ThemePreferences: Codable, Equatable {
    static let key = "themePreferences"
    enum Mode: String, Codable { case automatic, fixed }
    var mode = Mode.automatic
    var dark = "nightfox"
    var light = "dayfox"
    var fixed = "nightfox"
    var imports: [ColorTheme] = []
    var favorites: Set<String> = []
    var recent: [String] = []

    static func load(from defaults: UserDefaults = .standard) -> Self {
        guard let data = defaults.data(forKey: key),
              let saved = try? JSONDecoder().decode(Self.self, from: data) else { return Self() }
        return saved
    }

    func theme(_ id: String) -> ColorTheme? {
        imports.first { $0.id == id } ?? ColorTheme.catalog.first { $0.id == id }
    }

    func selection(for appearance: ColorScheme) -> String {
        mode == .fixed ? fixed : (appearance == .dark ? dark : light)
    }

    func palette(for appearance: ColorScheme) -> EditorPalette? {
        theme(selection(for: appearance)).flatMap { EditorPalette($0.value) }
    }

    mutating func select(_ id: String, for appearance: ColorScheme) {
        if mode == .fixed { fixed = id }
        else if appearance == .dark { dark = id }
        else { light = id }
    }

    mutating func save(for appearance: ColorScheme, to defaults: UserDefaults = .standard) {
        let ids = mode == .fixed ? [fixed] : [selection(for: appearance), selection(for: appearance == .dark ? .light : .dark)]
        for id in ids.reversed() {
            recent.removeAll { $0 == id }
            recent.insert(id, at: 0)
        }
        recent = Array(recent.prefix(10))
        if let data = try? JSONEncoder().encode(self) { defaults.set(data, forKey: Self.key) }
    }
}

struct PaletteSettings: View {
    let language: UILanguage
    @Binding var draft: ThemePreferences
    @Binding var target: ColorScheme
    let finish: (Bool) -> Void
    @State private var search = ""
    @State private var variant = ""
    @State private var group = GroupFilter.all
    @State private var invalid = false
    @State private var onRight = false
    @FocusState private var listFocused: Bool
    private enum GroupFilter { case all, favorites, recent }

    private var selection: String { draft.selection(for: target) }
    private var themes: [ColorTheme] {
        let all = draft.imports + ColorTheme.catalog
        let source = switch group {
        case .all: all
        case .favorites: all.filter { draft.favorites.contains($0.id) }
        case .recent: draft.recent.compactMap(draft.theme)
        }
        return source.filter {
            (variant.isEmpty || $0.variant == variant) && (search.isEmpty || $0.name.localizedCaseInsensitiveContains(search))
        }
    }

    var body: some View {
        VStack(spacing: 10) {
            HStack {
                Text(UIString.editorColors.text(language)).font(.headline)
                Spacer()
                Button { onRight.toggle() } label: {
                    Label(UIString.themeMovePanel.text(language), systemImage: onRight ? "arrow.left" : "arrow.right")
                }.labelStyle(.iconOnly)
            }
            Picker(UIString.contentMode.text(language), selection: $draft.mode) {
                Text(UIString.themeAutomatic.text(language)).tag(ThemePreferences.Mode.automatic)
                Text(UIString.themeFixed.text(language)).tag(ThemePreferences.Mode.fixed)
            }.pickerStyle(.segmented).labelsHidden()
            if draft.mode == .automatic {
                Picker(UIString.themeEditing.text(language), selection: $target) {
                    Text(UIString.themeLight.text(language)).tag(ColorScheme.light)
                    Text(UIString.themeDark.text(language)).tag(ColorScheme.dark)
                }.pickerStyle(.segmented)
            }
            Text(draft.theme(selection)?.name ?? selection).lineLimit(1)
            if let theme = draft.theme(selection), let colors = EditorPalette(theme.value),
               EditorPalette.contrast(colors[5], colors[0]) < 4.5 {
                Label(language.resolved() == .japanese ? "コントラストが低いため本文の色を調整しました" :
                      "Low contrast. Body text adjusted for readability.", systemImage: "exclamationmark.triangle")
                    .shioriFont(.caption)
            }
            HStack {
                TextField(UIString.themeSearch.text(language), text: $search)
                Picker(UIString.themeAppearance.text(language), selection: $variant) {
                    Text(UIString.themeAll.text(language)).tag("")
                    Text(UIString.themeDark.text(language)).tag("dark")
                    Text(UIString.themeLight.text(language)).tag("light")
                }.labelsHidden().frame(width: 90)
            }
            Picker(UIString.themeShow.text(language), selection: $group) {
                Text(UIString.themeAll.text(language)).tag(GroupFilter.all)
                Text(UIString.themeFavorites.text(language)).tag(GroupFilter.favorites)
                Text(UIString.themeRecent.text(language)).tag(GroupFilter.recent)
            }.pickerStyle(.segmented).labelsHidden()
            themeList
            if invalid { Text(UIString.invalidPalette.text(language)).foregroundStyle(.red) }
            HStack {
                Button(UIString.loadPalette.text(language), action: load)
                Spacer()
                Button(UIString.cancelAction.text(language)) { finish(false) }.keyboardShortcut(Keymap.current.shortcut("dialog.cancel"))
                Button(UIString.save.text(language)) { finish(true) }.keyboardShortcut(Keymap.current.shortcut("dialog.confirm"))
            }
        }
        .padding(16)
        .frame(width: 390).frame(maxHeight: 640)
        .background(Color(nsColor: .windowBackgroundColor), in: RoundedRectangle(cornerRadius: 12))
        .shadow(radius: 10)
        .padding(12)
        .frame(maxWidth: .infinity, alignment: onRight ? .trailing : .leading)
    }

    private var themeList: some View {
        ScrollViewReader { proxy in
            List(themes, selection: Binding<String?>(
                get: { selection },
                set: { if let id = $0 { draft.select(id, for: target) } }
            )) { theme in
                HStack {
                    Text(theme.name).lineLimit(1)
                    Spacer()
                    if let palette = EditorPalette(theme.value) {
                        HStack(spacing: 0) {
                            ForEach(0..<16, id: \.self) { index in Color(nsColor: palette[index]) }
                        }.frame(width: 128, height: 16)
                    }
                    let favorite = draft.favorites.contains(theme.id)
                    Button {
                        if favorite { draft.favorites.remove(theme.id) }
                        else { draft.favorites.insert(theme.id) }
                    } label: {
                        Image(systemName: favorite ? "star.fill" : "star")
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel((favorite ? UIString.themeRemoveFavorite : .themeAddFavorite).text(language))
                }.tag(theme.id)
            }
            .focused($listFocused)
            .onAppear { listFocused = true; proxy.scrollTo(selection, anchor: .center) }
            .onChange(of: selection) { proxy.scrollTo(selection) }
        }
    }

    private func load() {
        let panel = NSOpenPanel()
        panel.allowedContentTypes = [.yaml]
        guard panel.runModal() == .OK, let url = panel.url else { return }
        guard let text = try? String(contentsOf: url, encoding: .utf8),
              let theme = ColorTheme(name: url.deletingPathExtension().lastPathComponent, yaml: text)
        else { invalid = true; return }
        invalid = false
        search = ""
        variant = ""
        group = .all
        draft.imports.removeAll { $0.id == theme.id }
        draft.imports.insert(theme, at: 0)
        draft.select(theme.id, for: target)
        listFocused = true
    }
}

struct KeyboardFocusRing: View {
    @Environment(\.controlActiveState) private var activeState
    @Environment(\.isEnabled) private var enabled
    @Environment(\.editorPalette) private var palette
    let focused: Bool
    let surface: NSColor

    var body: some View {
        if focused && enabled && activeState == .key {
            RoundedRectangle(cornerRadius: 8)
                .strokeBorder(Color(nsColor: Self.stroke(palette, against: surface)), lineWidth: 2)
                .allowsHitTesting(false)
                .accessibilityHidden(true)
        }
    }

    static func stroke(_ palette: EditorPalette?, against surface: NSColor) -> NSColor {
        EditorPalette.symbol(palette?[13] ?? .controlAccentColor, on: surface,
                             fallback: palette?[5] ?? .labelColor)
    }
}

extension EditorPalette {
    static func contrast(_ a: NSColor, _ b: NSColor) -> CGFloat {
        func luminance(_ color: NSColor) -> CGFloat {
            let rgb = color.usingColorSpace(.sRGB) ?? .black
            func linear(_ c: CGFloat) -> CGFloat {
                c <= 0.04045 ? c / 12.92 : pow((c + 0.055) / 1.055, 2.4)
            }
            return 0.2126 * linear(rgb.redComponent) + 0.7152 * linear(rgb.greenComponent)
                + 0.0722 * linear(rgb.blueComponent)
        }
        let x = luminance(a), y = luminance(b)
        return (max(x, y) + 0.05) / (min(x, y) + 0.05)
    }

    static func readable(_ proposed: NSColor, on surface: NSColor) -> NSColor {
        if contrast(proposed, surface) >= 4.5 { return proposed }
        return contrast(.black, surface) > contrast(.white, surface) ? .black : .white
    }

    static func symbol(_ proposed: NSColor, on surface: NSColor, fallback: NSColor) -> NSColor {
        contrast(proposed, surface) >= 3 ? proposed : readable(fallback, on: surface)
    }

    var selection: NSColor {
        let chrome = self[1], accent = self[13]
        return NSColor(srgbRed: chrome.redComponent * 0.82 + accent.redComponent * 0.18,
                       green: chrome.greenComponent * 0.82 + accent.greenComponent * 0.18,
                       blue: chrome.blueComponent * 0.82 + accent.blueComponent * 0.18, alpha: 1)
    }

    func text(on surface: NSColor, secondary: Bool = false) -> NSColor {
        if secondary, Self.contrast(self[4], surface) >= 4.5 { return self[4] }
        return Self.readable(self[5], on: surface)
    }

    var bodyText: NSColor { text(on: self[0]) }
    var chromeText: NSColor { text(on: self[1]) }
    var runningText: NSColor { Self.readable(self[0], on: self[13]) }

    func mark(_ index: Int, on surface: NSColor) -> Color {
        Color(nsColor: Self.symbol(self[index], on: surface, fallback: self[5]))
    }
}
