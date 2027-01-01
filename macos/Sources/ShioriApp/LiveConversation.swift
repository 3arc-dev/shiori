import Foundation
import ShioriCore

/// Display only. Apply owner metadata only to an accepted page.
/// Keep using the original replica for sync, read positions and knownTurnId.
func liveConversation(_ thread: ThreadItem, session: LiveSession?) -> ThreadItem {
    guard thread.readOnly, let session, session.online == true,
          session.id == thread.id, session.machineId == (thread.ownerMachineId ?? thread.ref?.machineId),
          thread.ref == nil || thread.ref == session.ref else { return thread }

    var display = thread
    display.rewindTurnId = session.rewindTurnId
    if let target = session.rewindTurnId, !target.isEmpty {
        // The owner omits the target and everything after it, including when
        // rewinding to the first prompt leaves an empty conversation.
        if let index = display.turns.firstIndex(where: { $0.id == target }) {
            display.turns.removeSubrange(index...)
        } else if let last = session.turns?.last?.id,
                  let index = display.turns.firstIndex(where: { $0.id == last }) {
            display.turns.removeSubrange((index + 1)...)
        } else if session.turns?.isEmpty != false {
            display.turns = []
        }
    }

    let page = session.turns ?? []
    guard !page.isEmpty || session.rewindTurnId != nil else { return thread }
    let ids = page.compactMap(\.id)
    let ownerIDs = Set(ids)
    guard ids.count == page.count, !ownerIDs.contains(""), ownerIDs.count == ids.count,
          session.rewindTurnId != nil || session.turnId == nil || session.turnId == ids.last else { return display }

    // Anchor at the last common turn. The owner page may start before the
    // loaded replica window. Never prepend that history or replace a final turn.
    let anchor = display.turns.lastIndex { ownerIDs.contains($0.id) }
    // A pending rewind can precede the entire loaded replica window.
    if anchor == nil, session.rewindTurnId != nil {
        display.turns = []
    }
    let synced = display.turns
    var start = 0
    if let anchor, let overlap = ids.firstIndex(of: synced[anchor].id) {
        start = overlap + 1
        let newIDs = Set(ids[start...])
        guard newIDs.isDisjoint(with: synced[..<anchor].lazy.map(\.id)) else { return display }
    }
    let ja = UILanguage.stored().resolved() == .japanese
    var notice: String?
    if let last = synced.last, anchor != synced.indices.last {
        // A poll can finish after sync has advanced past it. Only a newer
        // branch can supersede the synced suffix.
        guard start < page.count,
              let previous = parseISO8601Date(last.sentAt),
              let latest = page.last?.sentAt.flatMap(parseISO8601Date),
              latest > previous else { return display }
        if let anchor {
            display.turns.removeSubrange((anchor + 1)...)
            notice = ja ? "所有マシンで巻き戻した後の会話を表示しています。" :
                "The owner rewound this session. Showing the replacement turns."
        } else if session.hasMoreTurns == false {
            display.turns = []
            notice = ja ? "所有マシンで履歴が変更されたため、最新の会話を表示しています。" :
                "The owner history changed. Showing the current conversation."
        } else {
            // Disjoint pages with overlapping dates cannot be concatenated
            // chronologically (e.g. a rewind outside the loaded window).
            if let first = page[0].sentAt.flatMap(parseISO8601Date), first <= previous {
                display.turns = []
            }
            notice = ja ? "同期履歴とライブ履歴の間に表示できていないターンがあります。" :
                "Live history does not overlap the synced copy. Some turns may be missing."
        }
    } else if synced.isEmpty && session.hasMoreTurns == true {
        notice = ja ? "これより前のターンはライブ表示では取得できません。" :
            "Earlier turns are not available in this live preview."
    }

    if let anchor, synced[anchor].status == "running" {
        display.turns[anchor] = page[start - 1].projected(id: synced[anchor].id, prior: synced[anchor])
    }
    for index in start..<page.count {
        var turn = page[index].projected(id: ids[index], prior: nil)
        if index == start, let notice { turn.addLiveNotice(notice) }
        display.turns.append(turn)
    }
    if let status = session.status.flatMap(ThreadStatus.init(rawValue:)) {
        guard !status.isActive || display.turns.last?.status == "running" else { return thread }
        display.status = status
    }
    display.currentTurnId = session.turnId
    display.draftGeneration = session.draftGeneration
    display.provider = session.provider.flatMap(ProviderKind.init(rawValue:)) ?? thread.provider
    display.permissionMode = session.permissionMode.flatMap(PermissionMode.init(rawValue:)) ?? thread.permissionMode
    display.crashRecovery = nil
    return display
}

private extension LiveSession.Turn {
    func projected(id: String, prior: TurnItem?) -> TurnItem {
        var turn = prior ?? TurnItem(id: id, prompt: prompt ?? "", sentAt: sentAt ?? "",
                                     events: [], status: "completed")
        var incoming = events ?? []
        if !incoming.contains(where: { $0.type == "text" }), let output, !output.isEmpty {
            incoming.append(AgentEventItem(type: "text", text: output))
        }
        // Mobile events have no IDs. Keep SwiftUI identity stable across polls.
        for index in incoming.indices { incoming[index].id = "live:\(id):\(index)" }
        if let prior {
            let shown = prior.events.filter { $0.type == "text" }.compactMap(\.text).joined()
            let updated = incoming.filter { $0.type == "text" }.compactMap(\.text).joined()
            if !updated.hasPrefix(shown) || incoming.isEmpty {
                incoming = prior.events
            } else if truncated == true || incoming.allSatisfy({ $0.type == "text" }) {
                // Truncated or text-only snapshots can omit tools and steer boundaries.
                incoming = prior.events
                if updated != shown {
                    incoming.append(AgentEventItem(id: "live:\(id):delta", type: "text",
                                                   text: String(updated.dropFirst(shown.count))))
                }
            }
        }
        turn.events = incoming
        turn.status = status ?? turn.status
        turn.error = error ?? turn.error
        if truncated == true {
            turn.addLiveNotice(UILanguage.stored().resolved() == .japanese
                ? "所有マシンから受信したこのターンの内容は一部省略されています。"
                : "The owner sent a truncated preview of this turn.")
        }
        return turn
    }
}

extension TurnItem {
    // Status events stay out of Markdown, copied responses and tool activity.
    // Show this notice immediately above the corresponding TurnCardView.
    var liveConversationNotice: String? {
        guard let first = events.first, first.id == "live-notice:\(id)" else { return nil }
        return first.message
    }

    fileprivate mutating func addLiveNotice(_ message: String) {
        if let existing = liveConversationNotice {
            events[0].message = message + " " + existing
        } else {
            events.insert(AgentEventItem(id: "live-notice:\(id)", type: "status", message: message), at: 0)
        }
    }
}
