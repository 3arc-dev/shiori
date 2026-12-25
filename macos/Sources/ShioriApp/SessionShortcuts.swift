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

    var id: Self { self }

    var title: String {
        switch self {
        case .sidebar: "Focus Session List"
        case .messages: "Focus Messages"
        case .search: "Search Sessions"
        case .newSession: "New Session"
        case .newProject: "Create Project"
        case .back: "Go to Previous Session"
        case .forward: "Go to Next Session"
        case .nextUnread: "Go to Next Unread Session"
        }
    }

    func localizedTitle(_ language: UILanguage) -> String {
        switch self {
        case .sidebar: UIString.focusSessionList.text(language)
        case .messages: UIString.focusMessages.text(language)
        case .search: UIString.searchSessions.text(language)
        case .newSession: UIString.newSession.text(language)
        case .newProject: UIString.createProject.text(language)
        case .back: UIString.previousSession.text(language)
        case .forward: UIString.nextSession.text(language)
        case .nextUnread: UIString.nextUnread.text(language)
        }
    }
}

extension SidebarThreadFamily {
    func handleDisclosure(_ action: String, expandedIds: inout Set<String>) -> Bool {
        guard !children.isEmpty else { return false }
        switch action {
        case "left": return expandedIds.remove(id) != nil
        case "right": return expandedIds.insert(id).inserted
        default: return false
        }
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

    private var deadline: TimeInterval?
    private var held: Set<UInt16> = []

    mutating func reset() {
        deadline = nil
        held.removeAll()
    }

    mutating func cancelPrefix() {
        deadline = nil
    }

    mutating func handle(_ event: NSEvent, map: Keymap, enabled: Bool) -> Result {
        if event.type == .keyUp {
            return held.remove(event.keyCode) == nil ? .pass : .consume
        }
        if event.isARepeat && held.contains(event.keyCode) { return .consume }
        if !event.isARepeat { held.remove(event.keyCode) }
        guard enabled else {
            cancelPrefix()
            return .pass
        }
        let waiting = deadline.map { event.timestamp < $0 } ?? false
        let stroke = KeyStroke(event)
        if waiting {
            cancelPrefix()
            held.insert(event.keyCode)
            guard !event.isARepeat, let name = map.action("session", stroke),
                  let action = SessionShortcut(rawValue: name)
            else { return .consume }
            return .run(action)
        }
        cancelPrefix()
        guard !event.isARepeat, map.action("app", stroke) == "prefix" else { return .pass }
        deadline = event.timestamp + 1.5
        held.insert(event.keyCode)
        return .consume
    }
}

struct SessionShortcutMonitor: NSViewRepresentable {
    let source: String
    let enabled: Bool
    let run: (SessionShortcut) -> Void

    func makeNSView(context: Context) -> MonitorView { MonitorView() }

    func updateNSView(_ view: MonitorView, context: Context) {
        if view.source != source || !enabled {
            view.keys.cancelPrefix()
        }
        view.source = source
        view.enabled = enabled
        view.run = run
    }

    static func dismantleNSView(_ view: MonitorView, coordinator: ()) { view.stopMonitoring() }

    final class MonitorView: NSView {
        var source = ""
        var enabled = false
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
                let enabled = self.enabled && event.window === window && window.isKeyWindow && !composing
                switch self.keys.handle(event, map: Keymap.current, enabled: enabled) {
                case .pass: return event
                case .consume: return nil
                case .run(let action):
                    self.run?(action)
                    return nil
                }
            }
        }

        @objc private func windowResigned() { keys.cancelPrefix() }

        func stopMonitoring() {
            if let monitor {
                NSEvent.removeMonitor(monitor)
                self.monitor = nil
            }
            NotificationCenter.default.removeObserver(self, name: NSWindow.didResignKeyNotification, object: nil)
            keys.reset()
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
