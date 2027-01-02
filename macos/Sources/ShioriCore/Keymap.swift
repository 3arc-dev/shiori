import AppKit
import SwiftUI

package struct KeyStroke: Equatable {
    let key: Character
    let modifiers: EventModifiers

    package init(_ key: KeyEquivalent, _ flags: EventModifiers) {
        let character: Character = key.character == "?" && flags.contains(.shift) ? "/" : key.character
        self.key = character == "\u{19}" ? "\t" : character.lowercased().first ?? character
        modifiers = flags.intersection([.command, .control, .option, .shift])
    }

    package init?(_ event: NSEvent) {
        let special: [UInt16: KeyEquivalent] = [
            36: .return, 76: .return, 48: .tab, 53: .escape, 51: .delete,
            126: .upArrow, 125: .downArrow, 123: .leftArrow, 124: .rightArrow
        ]
        guard let key = special[event.keyCode] ?? event.charactersIgnoringModifiers?.first.map({ KeyEquivalent($0) })
        else { return nil }
        var flags: EventModifiers = []
        if event.modifierFlags.contains(.command) { flags.insert(.command) }
        if event.modifierFlags.contains(.control) { flags.insert(.control) }
        if event.modifierFlags.contains(.option) { flags.insert(.option) }
        if event.modifierFlags.contains(.shift) { flags.insert(.shift) }
        self.init(key, flags)
    }

    init?(_ token: String) {
        var parts = token.lowercased().components(separatedBy: "+")
        let name = parts.removeLast()
        let names: [String: KeyEquivalent] = [
            "return": .return, "tab": .tab, "esc": .escape, "space": .space, "delete": .delete,
            "up": .upArrow, "down": .downArrow, "left": .leftArrow, "right": .rightArrow,
            "home": .home, "end": .end, "pageup": .pageUp, "pagedown": .pageDown
        ]
        guard let key = names[name] ?? (name.count == 1 ? KeyEquivalent(name.first!) : nil) else { return nil }
        var flags: EventModifiers = []
        for part in parts {
            let options: [String: EventModifiers] = ["cmd": .command, "ctrl": .control, "opt": .option, "shift": .shift]
            guard let flag = options[part], flags.insert(flag).inserted else { return nil }
        }
        self.init(key, flags)
    }
}

package struct Keymap {
    package static let setting = "keyboardBindings"
    package static let defaults = """
    # One action per line. Use none to disable.
    app.settings cmd+,
    app.newSession cmd+n
    app.search cmd+f
    app.rename cmd+shift+r
    app.stop cmd+.
    app.archive cmd+delete

    # Direct keys in the session list and conversation
    session.sidebar s
    session.messages m
    session.search /
    session.newSession n
    session.newProject shift+n
    session.back b
    session.forward f
    session.nextUnread u
    session.rename r
    session.archive x
    session.copy y
    session.pin p
    session.shortcuts shift+/

    sidebar.up up k
    sidebar.down down j
    sidebar.prompt i
    sidebar.open return
    sidebar.left h left
    sidebar.right l right
    sidebar.collapseAll shift+h
    sidebar.expandAll shift+l
    sidebar.messages tab
    sidebar.previousField shift+tab
    sidebar.topTwice g
    sidebar.bottom shift+g
    sidebar.halfUp ctrl+u
    sidebar.halfDown ctrl+d
    sidebar.search /
    search.clear esc

    messages.up k
    messages.down j
    messages.halfUp ctrl+u
    messages.halfDown ctrl+d
    messages.previousPrompt shift+k
    messages.nextPrompt shift+j
    messages.topTwice g
    messages.bottom shift+g
    messages.prompt i tab
    messages.settings none
    messages.sidebar h shift+tab
    messages.rewind esc
    activity.toggle space return

    prompt.send return
    prompt.newline shift+return
    prompt.messages esc
    prompt.previous up
    prompt.next down
    prompt.nextField tab
    prompt.previousField shift+tab

    completion.moveUp up
    completion.moveDown down
    completion.confirm return tab
    completion.cancel esc
    rewind.moveUp up
    rewind.moveDown down
    rewind.confirm return
    rewind.cancel esc

    options.nextField tab
    options.previousField shift+tab
    options.previous up
    options.next down
    options.open return space
    picker.previous up
    picker.next down
    picker.select return
    picker.cancel esc
    picker.previousSession shift+tab
    picker.nextSession tab

    dialog.cancel esc
    dialog.confirm return
    dialog.refresh cmd+r
    """

    private static let known = Set(defaults.split(separator: "\n").compactMap { line in
        line.first == "#" ? nil : line.split(separator: " ").first.map(String.init)
    })
    private var bindings: [String: [KeyStroke]] = [:]
    private var labels: [String: String] = [:]

    package struct Invalid: LocalizedError {
        let message: String
        package var errorDescription: String? { message }
    }

    // The old search chord ended in Space, which also activates focused controls.
    package static func upgraded(_ source: String) -> String {
        guard source.contains("app.prefix") else { return source }
        var lines = source.components(separatedBy: "\n")
        var prefix: Int?
        var slashTaken = false
        var search: Int?
        for (index, line) in lines.enumerated() {
            let words = line.split(whereSeparator: \.isWhitespace)
            guard let name = words.first else { continue }
            if name == "app.prefix" { prefix = index }
            if name.hasPrefix("session."), words.dropFirst().contains("/") { slashTaken = true }
            if name == "session.search", words.count == 2, words[1].lowercased() == "space" { search = index }
        }
        guard let prefix else { return source }
        if let search, !slashTaken { lines[search] = "session.search /" }
        lines[prefix] = ""
        return lines.joined(separator: "\n")
    }

    package init(_ source: String) throws {
        for (index, line) in Self.upgraded(source).components(separatedBy: "\n").enumerated() {
            let words = line.split(whereSeparator: \.isWhitespace).map(String.init)
            guard let action = words.first, !action.hasPrefix("#") else { continue }
            func invalid(_ reason: String) -> Invalid { Invalid(message: "Line \(index + 1) — \(reason)") }
            // Older saved maps include a prefix before their session bindings.
            if action == "app.prefix" { continue }
            guard Self.known.contains(action) else { throw invalid("Unknown action \(action)") }
            guard bindings[action] == nil else { throw invalid("Repeated action \(action)") }
            let scope = String(action.prefix { $0 != "." }) + "."
            guard words.count >= 2 else { throw invalid("Missing key") }
            if ["app.", "dialog."].contains(scope), words.count > 2 { throw invalid("Use one key for \(action)") }
            bindings[action] = []
            if words.count == 2 && words[1] == "none" { continue }
            for word in words.dropFirst() {
                guard let stroke = KeyStroke(word) else { throw invalid("Invalid key \(word)") }
                if let other = bindings.first(where: { $0.key.hasPrefix(scope) && $0.value.contains(stroke) }) {
                    throw invalid("\(word) already assigned to \(other.key)")
                }
                bindings[action]?.append(stroke)
            }
            labels[action] = words.dropFirst().joined(separator: " / ")
        }
    }

    @MainActor private static var cache: (String, Keymap)?
    @MainActor package static var current: Keymap {
        let source = UserDefaults.standard.string(forKey: setting) ?? defaults
        if let cache, cache.0 == source { return cache.1 }
        let map = (try? Keymap(source)) ?? (try! Keymap(defaults))
        cache = (source, map)
        return map
    }

    // Saved keymaps may predate list traversal or explicitly disable it.
    package var traversesSidebar: Bool {
        action("sidebar", KeyStroke(.tab, [])) == "messages"
            && action("sidebar", KeyStroke(.tab, .shift)) == "previousField"
    }

    package func label(_ action: String) -> String { labels[action] ?? "—" }

    package func shortcut(_ action: String) -> KeyboardShortcut? {
        guard let stroke = bindings[action]?.first else { return nil }
        return KeyboardShortcut(KeyEquivalent(stroke.key), modifiers: stroke.modifiers)
    }

    package func action(_ scope: String, _ stroke: KeyStroke?) -> String? {
        guard let stroke else { return nil }
        return bindings.first { $0.key.hasPrefix(scope + ".") && $0.value.contains(stroke) }
            .map { String($0.key.dropFirst(scope.count + 1)) }
    }
}

extension KeyPress {
    @MainActor package func binding(_ scope: String) -> String? {
        Keymap.current.action(scope, KeyStroke(key, modifiers))
    }
}
