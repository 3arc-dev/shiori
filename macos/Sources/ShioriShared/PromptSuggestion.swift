import Foundation
import Observation

@MainActor @Observable
public final class PromptSuggestion {
    public struct Target: Equatable, Sendable {
        let id: String
        let turnID: String

        private let settingsRevision: Int

        public init?(_ thread: ThreadItem, settingsRevision: Int = 0) {
            self.settingsRevision = settingsRevision
            guard thread.status == .idle, !thread.readOnly, !thread.isArchived,
                  thread.rewindTurnId == nil, !thread.isForkDraft,
                  thread.effectiveQueuedCount == 0, (thread.queuedCount ?? 0) == 0,
                  let last = thread.turns.last, last.status == "completed", !last.id.isEmpty else { return nil }
            id = thread.id
            turnID = last.id
        }
    }

    private var displayed: Target?
    private var text: String?
    private var dismissed = false

    public init() {}

    public func visible(for target: Target?) -> String? {
        target != nil && displayed == target ? text : nil
    }

    public func dismiss() {
        dismissed = true
        text = nil
    }

    // The composer's task is cancelled as soon as the draft or selection stops matching.
    public func load(for target: Target?, using client: APIClient?) async {
        guard !Task.isCancelled else { return }
        guard let target, let client else { dismiss(); return }
        guard displayed != target else { return }
        dismissed = false
        displayed = nil
        text = nil
        guard let result = try? await client.suggestNext(id: target.id, turnId: target.turnID),
              !Task.isCancelled, !dismissed else { return }
        let trimmed = result.trimmingCharacters(in: .whitespacesAndNewlines)
        // A failed or interrupted load is eligible again on the next task.
        guard !trimmed.isEmpty else { return }
        displayed = target
        text = trimmed
    }
}
