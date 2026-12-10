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
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return true }

        if trimmed.hasPrefix("#") {
            let needle = String(trimmed.dropFirst()).trimmingCharacters(in: .whitespacesAndNewlines)
            guard !needle.isEmpty else { return true }
            return matchesID(thread, needle: needle)
        }

        if thread.title.localizedCaseInsensitiveContains(trimmed) { return true }
        if let projectName = thread.project?.name, projectName.localizedCaseInsensitiveContains(trimmed) { return true }
        return matchesID(thread, needle: trimmed)
    }

    private static func matchesID(_ thread: ThreadItem, needle: String) -> Bool {
        if thread.displayShortId.localizedCaseInsensitiveContains(needle) { return true }
        if let shortId = thread.shortId, shortId.localizedCaseInsensitiveContains(needle) { return true }
        return thread.id.localizedCaseInsensitiveContains(needle)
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
            let statusLabel = target?.status.label ?? fallbackStatus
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
