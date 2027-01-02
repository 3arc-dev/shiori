import AppKit
import ShioriCore
import SwiftUI

enum SessionShortcut: String, CaseIterable, Identifiable {
    case sidebar
    case messages
    case search
    case newSession
    case newProject
    case back
    case forward
    case nextUnread
    case rename
    case archive
    case copy
    case pin
    case shortcuts

    var id: Self { self }

    func bindingName(in scope: SessionShortcutKeys.Scope) -> String {
        switch self {
        case .sidebar: "session_view.sessionList"
        case .messages: "session_list.right"
        default: "\(scope.rawValue).\(rawValue)"
        }
    }

    func localizedTitle(_ language: UILanguage, pinned: Bool = false) -> String {
        switch self {
        case .sidebar: UIString.focusSessionList.text(language)
        case .messages: UIString.focusMessages.text(language)
        case .search: UIString.searchSessions.text(language)
        case .newSession: UIString.newSession.text(language)
        case .newProject: UIString.createProject.text(language)
        case .back: UIString.previousSession.text(language)
        case .forward: UIString.nextSession.text(language)
        case .nextUnread: UIString.nextUnread.text(language)
        case .rename: UIString.renameSession.text(language)
        case .archive: UIString.archive.text(language)
        case .copy: UIString.copySessionNumber.text(language)
        case .pin: (pinned ? UIString.unpin : UIString.pin).text(language)
        case .shortcuts: UIString.showShortcuts.text(language)
        }
    }
}

extension SidebarThreadFamily {
    func shouldToggleDisclosure(_ action: String, expanded: Bool) -> Bool {
        !children.isEmpty && (expanded ? action == "left" : action == "right")
    }
}

struct SidebarCursor {
    var id: String?

    var waitingForG = false

    mutating func navigate(_ action: String?, in ids: [String], selected: String?, halfPage: Int, repeating: Bool) {
        let pending = waitingForG
        waitingForG = false
        switch action {
        case "topTwice":
            guard !repeating else { return }
            if pending { id = ids.first } else { waitingForG = true }
        case "bottom": id = ids.last
        case "up", "down", "halfUp", "halfDown":
            let steps = action == "up" || action == "down" ? 1 : halfPage
            move(in: ids, selected: selected, by: action == "up" || action == "halfUp" ? -steps : steps)
        default: break
        }
    }

    mutating func move(in ids: [String], selected: String?, by offset: Int = 0) {
        guard !ids.isEmpty else { id = nil; return }
        let index = id.flatMap { ids.firstIndex(of: $0) }
            ?? selected.flatMap { ids.firstIndex(of: $0) } ?? 0
        id = ids[min(max(index + offset, 0), ids.count - 1)]
    }
}

struct SessionShortcutKeys {
    enum Result: Equatable {
        case pass, consume, run(SessionShortcut)
    }

    enum Scope: String { case sidebar = "session_list", messages = "session_view" }

    private var held: Set<UInt16> = []

    mutating func handle(_ event: NSEvent, map: Keymap, scope: Scope?) -> Result {
        if event.type == .keyUp {
            return held.remove(event.keyCode) == nil ? .pass : .consume
        }
        if event.isARepeat { return held.contains(event.keyCode) ? .consume : .pass }
        held.remove(event.keyCode)
        guard let scope, let stroke = KeyStroke(event),
              map.action("app", stroke) == nil,
              let name = map.action(scope.rawValue, stroke), let action = SessionShortcut(rawValue: name),
              action != .messages, action != .sidebar
        else { return .pass }
        held.insert(event.keyCode)
        return .run(action)
    }
}

struct SessionShortcutMonitor: NSViewRepresentable {
    let scope: SessionShortcutKeys.Scope?
    let run: (SessionShortcut) -> Void

    func makeNSView(context: Context) -> MonitorView { MonitorView() }

    func updateNSView(_ view: MonitorView, context: Context) {
        view.scope = scope
        view.run = run
    }

    static func dismantleNSView(_ view: MonitorView, coordinator: ()) { view.stopMonitoring() }

    final class MonitorView: NSView {
        var scope: SessionShortcutKeys.Scope?
        var run: ((SessionShortcut) -> Void)?
        var keys = SessionShortcutKeys()
        private var monitor: Any?

        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            stopMonitoring()
            guard let window else { return }
            NotificationCenter.default.addObserver(
                self, selector: #selector(windowResigned), name: NSWindow.didResignKeyNotification, object: window
            )
            monitor = NSEvent.addLocalMonitorForEvents(matching: [.keyDown, .keyUp]) { [weak self] event in
                guard let self, let window = self.window else { return event }
                let composing = (window.firstResponder as? NSTextInputClient)?.hasMarkedText() == true
                let enabled = event.window === window && window.attachedSheet == nil && !composing
                    && !(window.firstResponder is NSTextView)
                switch self.keys.handle(event, map: Keymap.current, scope: enabled ? self.scope : nil) {
                case .pass: return event
                case .consume: return nil
                case .run(let action):
                    self.run?(action)
                    return nil
                }
            }
        }

        @objc private func windowResigned() { keys = SessionShortcutKeys() }

        func stopMonitoring() {
            if let monitor {
                NSEvent.removeMonitor(monitor)
                self.monitor = nil
            }
            NotificationCenter.default.removeObserver(self, name: NSWindow.didResignKeyNotification, object: nil)
            keys = SessionShortcutKeys()
        }
    }
}

struct SessionVisitHistory {
    private var visits: [(id: String, ref: ThreadRef?)] = []
    private var current: Int?

    mutating func record(_ id: String, ref: ThreadRef? = nil) {
        if let current {
            if visits[current].id == id {
                if let ref { visits[current].ref = ref }
                return
            }
            visits.removeSubrange(visits.index(after: current)..<visits.endIndex)
        }
        visits.append((id, ref))
        current = visits.indices.last
    }

    func expectedRef(for id: String) -> ThreadRef? {
        guard let current, visits[current].id == id else { return nil }
        return visits[current].ref
    }

    func target(older: Bool) -> (index: Int, id: String, ref: ThreadRef?)? {
        guard let current else { return nil }
        let index = current + (older ? -1 : 1)
        guard visits.indices.contains(index) else { return nil }
        return (index, visits[index].id, visits[index].ref)
    }

    mutating func visit(_ index: Int) { current = index }

    mutating func remove(_ id: String) {
        guard let current, visits[current].id != id else { return }
        self.current = current - visits.prefix(current).filter { $0.id == id }.count
        visits.removeAll { $0.id == id }
    }
}
