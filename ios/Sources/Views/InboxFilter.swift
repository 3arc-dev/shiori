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

    init(status: ThreadStatus, errorConfirmed: Bool) {
        switch status {
        case .waitingPermission, .needsPermission: self = .attention
        case .error: self = errorConfirmed ? .recent : .attention
        case .running: self = .running
        case .idle, .draft, .stopped: self = .recent
        }
    }
}

enum InboxFilter {
    static func matches(_ thread: ThreadItem, query: String, projectID: String, scope: InboxScope) -> Bool {
        switch scope {
        case .active:
            guard !thread.isArchived else { return false }
        case .archived:
            guard thread.isArchived else { return false }
        }
        if !projectID.isEmpty, thread.project?.id != projectID {
            return false
        }
        let term = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !term.isEmpty else { return true }
        if !term.hasPrefix("#") && (thread.displayShortId.localizedCaseInsensitiveContains(term)
            || thread.id.localizedCaseInsensitiveContains(term)) { return true }
        return SessionQuery(term).matches(thread)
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
        } else if let parent = thread.handoffFrom, !parent.isEmpty {
            parts.append("From a handoff")
        }
        let subCount = thread.subagentTo?.count ?? 0
        if subCount > 0 {
            parts.append("Children: \(subCount)")
        }
        let handoffCount = thread.handoffTo?.count ?? 0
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

    static func links(for thread: ThreadItem, in allThreads: [ThreadItem]) -> [RelatedThreadLink] {
        let byID = Dictionary(uniqueKeysWithValues: allThreads.map { ($0.id, $0) })
        var result: [RelatedThreadLink] = []

        func appendLink(kind: Kind, threadID: String, fallbackStatus: String? = nil) {
            guard !threadID.isEmpty else { return }
            let target = byID[threadID]
            let title: String
            if let target {
                title = target.title.isEmpty ? "Untitled" : target.title
            } else {
                title = threadID
            }
            let shortID = target?.displayShortId ?? String(threadID.prefix(2)).lowercased()
            let statusLabel = target?.displayStatus.label(.stored(), error: target?.resolvedErrorKind) ?? fallbackStatus
            result.append(RelatedThreadLink(
                id: "\(kind.rawValue):\(threadID)",
                threadID: threadID,
                kind: kind,
                shortID: shortID,
                title: title,
                statusLabel: statusLabel,
                isArchived: target?.isArchived ?? false
            ))
        }

        if let parentID = thread.subagentFrom, !parentID.isEmpty {
            appendLink(kind: .subagentParent, threadID: parentID)
        }
        if let handoffFrom = thread.handoffFrom, !handoffFrom.isEmpty {
            appendLink(kind: .handoffParent, threadID: handoffFrom)
        }
        for sub in thread.subagentTo ?? [] {
            appendLink(kind: .subagentChild, threadID: sub.threadId, fallbackStatus: sub.launchStatus)
        }
        for targetID in thread.handoffTo ?? [] {
            appendLink(kind: .handoffChild, threadID: targetID)
        }
        return result
    }
}
