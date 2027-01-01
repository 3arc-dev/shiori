import Foundation
import ShioriShared

enum InboxScope: String, CaseIterable, Identifiable {
    case active = "Active"
    case archived = "Archive"
    var id: String { rawValue }
}

enum InboxSection: String, CaseIterable {
    case attention = "Needs Attention"
    case running = "Running"
    case recent = "Recent Updates"

    func label(_ language: UILanguage) -> String {
        guard language.resolved() == .japanese else { return rawValue }
        return switch self {
        case .attention: "要確認"
        case .running: UIString.statusRunning.text(language)
        case .recent: "最近の更新"
        }
    }

    static func section(for family: SidebarThreadFamily, errorConfirmed: (ThreadItem) -> Bool) -> Self {
        var result = Self.recent
        for thread in family.allThreads {
            switch Self(status: thread.status, errorConfirmed: errorConfirmed(thread)) {
            case .attention: return .attention
            case .running: result = .running
            case .recent: break
            }
        }
        return result
    }

    init(status: ThreadStatus, errorConfirmed: Bool) {
        switch status {
        case .waitingPermission, .needsPermission: self = .attention
        case .error: self = errorConfirmed ? .recent : .attention
        case .running: self = .running
        case .idle, .draft, .stopped: self = .recent
        }
    }
}

struct InboxFilter: Equatable {
    let query: String
    let projectID: String
    let scope: InboxScope

    struct Sections {
        var active: [InboxSection: [SidebarThreadFamily]] = [:]
        var archived: [SidebarThreadFamily] = []
        var isEmpty: Bool { active.isEmpty && archived.isEmpty }
    }

    func sections(in threads: [ThreadItem], isErrorConfirmed: (ThreadItem) -> Bool) -> Sections {
        let term = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let search = term.isEmpty ? nil : SessionQuery(term)
        func matches(_ thread: ThreadItem) -> Bool {
            guard thread.isArchived == (scope == .archived),
                  projectID.isEmpty || thread.project?.id == projectID else { return false }
            guard let search else { return true }
            if !term.hasPrefix("#") && (thread.displayShortId.localizedCaseInsensitiveContains(term)
                || thread.id.localizedCaseInsensitiveContains(term)) { return true }
            return search.matches(thread)
        }

        let families = sidebarThreadFamilies(threads.filter(matches)).map { family in
            let latest = family.children.reduce(family.thread.updatedAt) { max($0, $1.updatedAt) }
            return (family: family, latest: latest)
        }.sorted { $0.latest > $1.latest }.map(\.family)

        if scope == .archived { return Sections(archived: families) }
        return Sections(active: Dictionary(grouping: families) {
            InboxSection.section(for: $0, errorConfirmed: isErrorConfirmed)
        })
    }

    static func runningSummary(for thread: ThreadItem) -> String? {
        if let activity = runningActivity(for: thread) {
            return activity.displayText
        }
        switch thread.status {
        case .running:
            return thread.thinkingSince != nil ? "Thinking…" : nil
        case .error:
            if let error = thread.error?.trimmingCharacters(in: .whitespacesAndNewlines), !error.isEmpty {
                return error.replacingOccurrences(of: "\n", with: " ")
            }
            return nil
        default:
            return nil
        }
    }

    static func relationSummary(for thread: ThreadItem) -> String? {
        var parts: [String] = []
        if let parent = thread.subagentFrom, !parent.isEmpty {
            parts.append("Subsession")
        } else if thread.parentHandoff != nil || thread.handoffFrom?.isEmpty == false {
            parts.append("From a handoff")
        }
        let subCount = thread.subagentTo?.count ?? 0
        if subCount > 0 {
            parts.append("Children: \(subCount)")
        }
        let handoffCount = (thread.handoffTo?.count ?? 0) + (thread.childHandoffs?.count ?? 0)
        if handoffCount > 0 {
            parts.append("Handoffs: \(handoffCount)")
        }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }
}

struct RelatedThreadLink: Identifiable, Equatable {
    enum Kind: String, Equatable {
        case subagentParent = "Parent Session"
        case handoffParent = "Handoff Source"
        case subagentChild = "Subsession"
        case handoffChild = "Handoff Target"
    }

    let id: String
    let threadID: String
    let kind: Kind
    let shortID: String
    let title: String
    let statusLabel: String?
    let isArchived: Bool

    let ref: ThreadRef?
    let canOpen: Bool

    // The mobile detail endpoint accepts only a session ID, so ambiguous IDs cannot be opened.
    static func resolve(_ ref: ThreadRef, in threads: [ThreadItem]) -> ThreadItem? {
        guard !ref.machineId.isEmpty, !ref.threadId.isEmpty else { return nil }
        let matches = threads.filter { $0.id == ref.threadId }
        guard matches.count == 1, matches.first?.ref == ref else { return nil }
        return matches.first
    }

    static func links(for thread: ThreadItem, in allThreads: [ThreadItem]) -> [RelatedThreadLink] {
        var result: [RelatedThreadLink] = []

        func appendLink(kind: Kind, threadID: String, fallbackStatus: String? = nil,
                        ref: ThreadRef? = nil, handoffID: String? = nil) {
            guard !threadID.isEmpty else { return }
            let target: ThreadItem?
            if let ref {
                target = resolve(ref, in: allThreads)
            } else {
                target = allThreads.first { $0.id == threadID }
            }
            let title: String
            if let target {
                title = target.title.isEmpty ? "Untitled" : target.title
            } else {
                title = ref == nil ? threadID : "Unresolved"
            }
            let shortID = target?.sidebarSessionID ?? "#:" + String(threadID.prefix(2)).lowercased()
            let statusLabel = target?.displayStatus.label(.stored(), error: target?.resolvedErrorKind) ?? fallbackStatus
            result.append(RelatedThreadLink(
                id: "\(kind.rawValue):\(threadID)" + (handoffID.map { ":shared:\($0)" } ?? ""),
                threadID: threadID,
                kind: kind,
                shortID: shortID,
                title: title,
                statusLabel: statusLabel,
                isArchived: target?.isArchived ?? false,
                ref: ref,
                canOpen: ref == nil || target != nil
            ))
        }

        if let parentID = thread.subagentFrom, !parentID.isEmpty {
            appendLink(kind: .subagentParent, threadID: parentID)
        }
        if let handoffFrom = thread.handoffFrom, !handoffFrom.isEmpty {
            appendLink(kind: .handoffParent, threadID: handoffFrom)
        }
        if let link = thread.parentHandoff {
            appendLink(kind: .handoffParent, threadID: link.parent.threadId, ref: link.parent, handoffID: link.handoffId)
        }
        for sub in thread.subagentTo ?? [] {
            appendLink(kind: .subagentChild, threadID: sub.threadId, fallbackStatus: sub.launchStatus)
        }
        for targetID in thread.handoffTo ?? [] {
            appendLink(kind: .handoffChild, threadID: targetID)
        }
        for link in thread.childHandoffs ?? [] {
            appendLink(kind: .handoffChild, threadID: link.child.threadId, ref: link.child, handoffID: link.handoffId)
        }
        return result
    }
}
