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
        if token == "?" { self.init("/", .shift); return }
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

    sessions.up up k
    sessions.down down j
    sessions.prompt i
    sessions.open return
    sessions.left h left
    sessions.right l right
    sessions.collapseAll shift+h
    sessions.expandAll shift+l
    sessions.messages tab
    sessions.previousField shift+tab
    sessions.topTwice g
    sessions.bottom shift+g
    sessions.halfUp ctrl+u
    sessions.halfDown ctrl+d
    sessions.search /
    sessions.newSession n
    sessions.newProject shift+n
    sessions.back b
    sessions.forward f
    sessions.nextUnread u
    sessions.rename r
    sessions.archive x
    sessions.copy y
    sessions.pin p
    sessions.shortcuts ?

    session_messages.up k
    session_messages.down j
    session_messages.halfUp ctrl+u
    session_messages.halfDown ctrl+d
    session_messages.previousPrompt shift+k
    session_messages.nextPrompt shift+j
    session_messages.topTwice g
    session_messages.bottom shift+g
    session_messages.prompt i tab
    session_messages.settings none
    session_messages.sessionList esc h shift+tab
    session_messages.rewind shift+r
    session_messages.search /
    session_messages.newSession n
    session_messages.newProject shift+n
    session_messages.back b
    session_messages.forward f
    session_messages.nextUnread u
    session_messages.rename r
    session_messages.archive x
    session_messages.copy y
    session_messages.pin p
    session_messages.shortcuts ?

    prompt_field.send return
    prompt_field.newline shift+return
    prompt_field.messages esc
    prompt_field.previous up
    prompt_field.next down
    prompt_field.nextField tab
    prompt_field.previousField shift+tab

    search.clear esc
    activity.toggle space return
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

    // Preserve pane-specific overrides when splitting a saved session binding.
    package static func upgraded(_ source: String) -> String {
        let legacy = ["session.", "sidebar.", "messages.", "prompt.", "app.prefix"]
        guard source.split(separator: "\n").contains(where: { line in
            let binding = line.drop(while: \.isWhitespace)
            return legacy.contains { binding.hasPrefix($0) }
        }) else { return source }
        var lines = source.components(separatedBy: "\n").map { $0 == "# Second key after app.prefix" ? "" : $0 }
        let rows = lines.map { $0.split(whereSeparator: \.isWhitespace).map(String.init) }
        let prefix = rows.contains { $0.first == "app.prefix" }
        let slashTaken = rows.contains { $0.first?.hasPrefix("session.") == true && $0.contains("/") }
        let hasSearch = rows.contains { $0.first == "session.search" }
        let viewKeys = rows.filter { $0.first?.hasPrefix("messages.") == true && $0.first != "messages.rewind" }
            .flatMap { $0.dropFirst().map { $0.lowercased() } }
        let moveRewind = rows.contains { $0 == ["messages.rewind", "esc"] } && !viewKeys.contains("shift+r")
        var local: [String: [KeyStroke]] = [:]
        var shared: [(Int, String, [String])] = []
        for (index, words) in rows.enumerated() {
            guard let name = words.first, !name.hasPrefix("#") else { continue }
            var keys = words.dropFirst().map { $0.lowercased() }
            let action: String
            switch name {
            case "app.prefix", "session.sidebar", "session.messages":
                lines[index] = ""
                continue
            case "messages.sidebar":
                action = "session_messages.sessionList"
                if keys == ["h", "shift+tab"], !viewKeys.contains("esc"),
                   moveRewind || !rows.contains(where: { $0.first == "messages.rewind" && $0.contains("esc") }) {
                    keys.insert("esc", at: 0)
                }
            case "messages.rewind":
                action = "session_messages.rewind"
                if moveRewind { keys = ["shift+r"] }
            case "sidebar.search" where hasSearch && keys == ["/"]:
                lines[index] = ""
                continue
            default:
                if name.hasPrefix("session.") {
                    if name == "session.search", prefix, !slashTaken, keys == ["space"] { keys = ["/"] }
                    if name == "session.shortcuts", keys == ["shift+/"] { keys = ["?"] }
                    shared.append((index, String(name.dropFirst(8)), keys))
                    continue
                }
                if name.hasPrefix("sidebar.") { action = "sessions." + name.dropFirst(8) }
                else if name.hasPrefix("messages.") { action = "session_messages." + name.dropFirst(9) }
                else if name.hasPrefix("prompt.") { action = "prompt_field." + name.dropFirst(7) }
                else { action = name }
            }
            local[action] = keys.compactMap(KeyStroke.init)
            if name != action { lines[index] = ([action] + keys).joined(separator: " ") }
        }
        for (index, suffix, keys) in shared {
            lines[index] = ["sessions.", "session_messages."].compactMap { scope -> String? in
                guard local[scope + suffix] == nil else { return nil }
                let available = keys.filter { key in
                    guard let stroke = KeyStroke(key) else { return true }
                    return !local.contains { $0.key.hasPrefix(scope) && $0.value.contains(stroke) }
                }
                return ([scope + suffix] + (available.isEmpty && !keys.isEmpty ? ["none"] : available)).joined(separator: " ")
            }.joined(separator: "\n")
        }
        return lines.joined(separator: "\n")
    }

    package init(_ source: String) throws {
        for (index, line) in Self.upgraded(source).components(separatedBy: "\n").enumerated() {
            let words = line.split(whereSeparator: \.isWhitespace).map(String.init)
            guard let action = words.first, !action.hasPrefix("#") else { continue }
            func invalid(_ reason: String) -> Invalid { Invalid(message: "Line \(index + 1) — \(reason)") }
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
            labels[action] = words.dropFirst().map { $0 == "shift+/" ? "?" : String($0) }.joined(separator: " / ")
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
        action("sessions", KeyStroke(.tab, [])) == "messages"
            && action("sessions", KeyStroke(.tab, .shift)) == "previousField"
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
