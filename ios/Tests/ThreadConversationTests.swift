import XCTest
import ShioriShared
@testable import ShioriIOS

final class ThreadConversationTests: XCTestCase {
    func testMarkdownListContinuationPreservesIndentAndIncrementsNumbers() {
        for marker in ["-", "*", "+"] {
            let prompt = "Intro\n  \(marker) item"
            XCTAssertEqual(continuingMarkdownList(from: prompt, to: prompt + "\n"), prompt + "\n  \(marker) ")
        }
        XCTAssertEqual(continuingMarkdownList(from: "\t9. item", to: "\t9. item\n"), "\t9. item\n\t10. ")
        XCTAssertEqual(continuingMarkdownList(from: "1) ab", to: "1) a\nb"), "1) a\n2) b")
    }

    func testMarkdownReturnBeforeExistingNewline() {
        for (old, expected) in [("- a\n- b", "- a\n- \n- b"), ("1. a\nnext", "1. a\n2. \nnext"),
                                ("- a\n- \nnext", "- a\n\nnext")] {
            let caret = old.lastIndex(of: "\n")!
            var new = old
            new.insert("\n", at: caret)
            XCTAssertEqual(continuingMarkdownList(from: old, to: new, caret: caret), expected)
        }
    }

    func testMarkdownReturnAfterEndingListKeepsBlankLine() {
        let ended = "- item\n"
        XCTAssertEqual(continuingMarkdownList(from: ended, to: ended + "\n"), ended + "\n")
        let old = ended + "next"
        let new = ended + "\nnext"
        let lineEnd = old.firstIndex(of: "\n")!
        XCTAssertEqual(continuingMarkdownList(from: old, to: new, caret: lineEnd), ended + "- \nnext")
        XCTAssertEqual(continuingMarkdownList(from: old, to: new, caret: old.index(after: lineEnd)), new)
    }

    func testMarkdownCaretAfterEmptyItemPreservesMarker() {
        let old = "- 🍎\n- \nnext"
        let new = "- 🍎\n- \n\nnext"
        let offset = "- 🍎\n- \n".utf16.count
        let caret = markdownCaret(in: old, utf16Offset: offset)
        XCTAssertEqual(caret, old.range(of: "next")?.lowerBound)
        XCTAssertEqual(continuingMarkdownList(from: old, to: new, caret: caret), new)
        XCTAssertEqual(continuingMarkdownList(from: old, to: new), new)
        XCTAssertEqual(continuingMarkdownList(from: old, to: new, caret: markdownCaret(in: old, utf16Offset: offset - 1)), "- 🍎\n\nnext")
    }

    func testMarkdownListEndsOnEmptyItemAndIgnoresUnrelatedEdits() {
        XCTAssertEqual(continuingMarkdownList(from: "- item\n  - ", to: "- item\n  - \n"), "- item\n")
        XCTAssertEqual(continuingMarkdownList(from: "2. ", to: "2. \n"), "")
        XCTAssertEqual(continuingMarkdownList(from: "-word", to: "-word\n"), "-word\n")
        XCTAssertEqual(continuingMarkdownList(from: "- a", to: "- a\nb\n"), "- a\nb\n")
        XCTAssertEqual(continuingMarkdownList(from: "- a", to: "- ab"), "- ab")
    }

    private func decodeMobileDetails(_ object: [String: Any]) throws -> MobileThreadDetails {
        let data = try JSONSerialization.data(withJSONObject: object)
        return try JSONDecoder().decode(MobileThreadDetails.self, from: data)
    }

    func testPromptNavigationSkipsSubsessionResultsAndFindsLazyRowsBeforeTheTail() throws {
        let turns = try decodeMobileDetails([
            "id": "session", "title": "Test", "provider": "codex",
            "updatedAt": "2026-12-09T00:00:10Z", "status": "idle",
            "turns": ["first", "subagent-result-1", "second", "last"].map { id in
                ["id": id, "prompt": id, "sentAt": "2026-12-09T00:00:00Z", "status": "completed", "events": []] as [String: Any]
            }
        ]).turns
        XCTAssertEqual(mobilePromptTarget(in: turns, origins: [0: 120, 1: 900], forward: true), "first")
        XCTAssertEqual(mobilePromptTarget(in: Array(turns.prefix(1)), origins: [0: 900], forward: true), "first")
        XCTAssertEqual(mobilePromptTarget(in: turns, origins: [0: 0, 3: 1200], forward: true), "second")
        XCTAssertEqual(mobilePromptTarget(in: turns, origins: [2: 0], forward: false), "first")
        XCTAssertEqual(mobilePromptTarget(in: turns, origins: [2: 7], forward: true), "last")
        XCTAssertEqual(mobilePromptTarget(in: turns, origins: [2: -50], forward: false), "second")
        XCTAssertNil(mobilePromptTarget(in: turns, origins: [0: 22], forward: false))
        XCTAssertNil(mobilePromptTarget(in: turns, origins: [3: 0], forward: true))
    }

    func testRunningBannerModelThinkingWithThoughtSummaryAndStart() throws {
        let detail = try decodeMobileDetails([
            "id": "t-1",
            "title": "Test",
            "provider": "codex",
            "cwd": "/repo",
            "updatedAt": "2026-12-09T00:00:10Z",
            "status": "running",
            "thinkingSince": "2026-12-09T00:00:05Z",
            "turns": [[
                "id": "turn-1",
                "prompt": "Investigate",
                "sentAt": "2026-12-09T00:00:00Z",
                "status": "running",
                "events": [
                    ["type": "thought", "text": "**Narrow down the cause**\nCheck the logs"],
                    ["type": "text", "text": "Checking the logs now"]
                ]
            ]]
        ])

        let banner = try XCTUnwrap(makeRunningBannerModel(for: detail))
        XCTAssertEqual(banner.title, "Thinking")
        XCTAssertFalse(banner.isMonospacedTitle)
        XCTAssertFalse(banner.isWaitingReview)
        XCTAssertEqual(banner.thoughtSummary, "Narrow down the cause")
        XCTAssertEqual(banner.startedAt, parseISO8601Date("2026-12-09T00:00:05Z"))
        XCTAssertEqual(banner.historyEvents.map(\.type), ["thought", "text"])
    }

    func testRunningBannerModelRunningToolAndTruncatedFallback() throws {
        let activeToolDetail = try decodeMobileDetails([
            "id": "t-2",
            "title": "Test",
            "provider": "codex",
            "cwd": "/repo",
            "updatedAt": "2026-12-09T00:00:12Z",
            "status": "running",
            "turns": [[
                "id": "turn-1",
                "prompt": "Run tests",
                "sentAt": "2026-12-09T00:00:00Z",
                "status": "running",
                "events": [
                    ["type": "thought", "text": "Run the tests"],
                    [
                        "type": "tool",
                        "name": "shell",
                        "status": "running",
                        "startedAt": "2026-12-09T00:00:08Z",
                        "input": ["command": "go test ./internal/cli/..."]
                    ]
                ]
            ]]
        ])

        let activeBanner = try XCTUnwrap(makeRunningBannerModel(for: activeToolDetail))
        XCTAssertEqual(activeBanner.title, "go test ./internal/cli/...")
        XCTAssertTrue(activeBanner.isMonospacedTitle)
        XCTAssertNil(activeBanner.thoughtSummary)
        XCTAssertEqual(activeBanner.startedAt, parseISO8601Date("2026-12-09T00:00:08Z"))

        let truncatedDetail = try decodeMobileDetails([
            "id": "t-3",
            "title": "Truncated",
            "provider": "codex",
            "cwd": "/repo",
            "updatedAt": "2026-12-09T00:00:20Z",
            "status": "running",
            "runningTools": [[
                "type": "tool",
                "name": "shell",
                "status": "running",
                "startedAt": "2026-12-09T00:00:15Z",
                "input": ["command": "swift test"]
            ]],
            "turns": [[
                "id": "turn-1",
                "prompt": "Long output",
                "sentAt": "2026-12-09T00:00:00Z",
                "status": "running",
                "truncated": true,
                "events": [
                    ["type": "text", "text": "Partial output"]
                ]
            ]]
        ])

        let fallbackBanner = try XCTUnwrap(makeRunningBannerModel(for: truncatedDetail))
        XCTAssertEqual(fallbackBanner.title, "swift test")
        XCTAssertTrue(fallbackBanner.isMonospacedTitle)
        XCTAssertEqual(fallbackBanner.startedAt, parseISO8601Date("2026-12-09T00:00:15Z"))
    }

    func testExpansionStateSurvivesReDecodedDetailRefresh() throws {
        let payload: [String: Any] = [
            "id": "t-1",
            "title": "Refresh",
            "provider": "codex",
            "cwd": "/repo",
            "updatedAt": "2026-12-09T00:00:10Z",
            "status": "running",
            "turns": [[
                "id": "turn-1",
                "prompt": "Investigation",
                "sentAt": "2026-12-09T00:00:00Z",
                "status": "running",
                "events": [
                    ["type": "thought", "text": "Checking"],
                    ["type": "tool", "name": "read_file", "status": "completed", "input": ["path": "/repo/a.swift"]]
                ]
            ]]
        ]

        let first = try decodeMobileDetails(payload)
        let second = try decodeMobileDetails(payload)

        let firstTurn = try XCTUnwrap(first.turns.first)
        let secondTurn = try XCTUnwrap(second.turns.first)
        let firstTool = try XCTUnwrap(firstTurn.events.last)
        let secondTool = try XCTUnwrap(secondTurn.events.last)
        XCTAssertNotEqual(firstTool.id, secondTool.id)
        XCTAssertEqual(
            stableToolRowKey(turnID: firstTurn.id, index: 0, event: firstTool),
            stableToolRowKey(turnID: secondTurn.id, index: 0, event: secondTool)
        )

        var bannerState = RunningBannerState()
        bannerState.toggle(turnID: firstTurn.id)

        // Same turn refreshed with freshly decoded UUIDs: running banner expansion stays open.
        bannerState.syncLatestTurnID(secondTurn.id)
        XCTAssertTrue(bannerState.isExpanded(turnID: secondTurn.id))

        // Starting a new turn collapses the previous turn's running banner.
        bannerState.syncLatestTurnID("turn-2")
        XCTAssertFalse(bannerState.isExpanded(turnID: "turn-2"))
    }

    func testSmallScrollAwayFromBottomPreservesReadingPositionDuringStreaming() {
        var tracker = ConversationScrollTracker()
        func metrics(_ gap: Int, _ height: Int) -> ConversationScrollMetrics {
            ConversationScrollMetrics(
                distanceFromBottom: gap, scrollOffset: 300 + height - gap,
                tailHeight: height, latestTurnID: "turn-1"
            )
        }

        XCTAssertFalse(tracker.update(metrics(0, 200)))
        XCTAssertFalse(tracker.update(metrics(30, 200)))
        XCTAssertTrue(tracker.showsJumpToLatest)
        XCTAssertFalse(tracker.update(metrics(110, 280)))
        XCTAssertTrue(tracker.showsJumpToLatest)
    }

    func testScrollTrackerAutoFollowsOnlyNearBottomAndShowsJumpToLatestWhenScrolledUp() {
        var tracker = ConversationScrollTracker()

        // Initial layout at bottom
        XCTAssertFalse(tracker.update(ConversationScrollMetrics(
            distanceFromBottom: 0, scrollOffset: 500, tailHeight: 200, latestTurnID: "turn-1"
        )))
        XCTAssertTrue(tracker.isNearBottom)
        XCTAssertFalse(tracker.showsJumpToLatest)

        // Streaming text grows tail while user is near bottom -> auto-follow
        XCTAssertTrue(tracker.update(ConversationScrollMetrics(
            distanceFromBottom: 120, scrollOffset: 500, tailHeight: 320, latestTurnID: "turn-1"
        )))
        XCTAssertTrue(tracker.isNearBottom)
        XCTAssertFalse(tracker.showsJumpToLatest)

        // Rapid second growth before async scroll settles -> still auto-follows
        XCTAssertTrue(tracker.update(ConversationScrollMetrics(
            distanceFromBottom: 180, scrollOffset: 500, tailHeight: 380, latestTurnID: "turn-1"
        )))
        XCTAssertTrue(tracker.isNearBottom)

        // Scroll settles back to bottom
        XCTAssertFalse(tracker.update(ConversationScrollMetrics(
            distanceFromBottom: 4, scrollOffset: 680, tailHeight: 380, latestTurnID: "turn-1"
        )))

        // User scrolls upward to read earlier messages -> stop auto-follow, show "Jump to Latest"
        XCTAssertFalse(tracker.update(ConversationScrollMetrics(
            distanceFromBottom: 240, scrollOffset: 440, tailHeight: 380, latestTurnID: "turn-1"
        )))
        XCTAssertFalse(tracker.isNearBottom)
        XCTAssertTrue(tracker.showsJumpToLatest)

        // New output arrives while user is scrolled up -> MUST NOT yank back to bottom
        XCTAssertFalse(tracker.update(ConversationScrollMetrics(
            distanceFromBottom: 340, scrollOffset: 440, tailHeight: 480, latestTurnID: "turn-1"
        )))
        XCTAssertFalse(tracker.isNearBottom)
        XCTAssertTrue(tracker.showsJumpToLatest)

        // Tapping "Jump to Latest" re-arms auto-follow and hides button
        tracker.jumpToLatest()
        XCTAssertTrue(tracker.isNearBottom)
        XCTAssertFalse(tracker.showsJumpToLatest)
    }

    // MARK: - Model decision audit

    private func modelDecisionEvent(decision: String? = "allow_once", command: String? = "pwd", outcome: String = "completed", latency: Int = 137) throws -> AgentEventItem {
        var event: [String: Any] = [
            "id": "audit-1",
            "type": "permission",
            "requestId": "req-audit-1",
            "title": "Shell command",
            "autoApproved": true,
            "autoApprovedReason": "model",
            "reasonCode": "allowed",
            "model": "redacted",
            "latencyMs": latency,
            "timestamp": "2026-12-13T09:30:00Z",
            "outcome": outcome,
            "options": [] as [Any],
        ]
        if let command { event["command"] = command }
        if let decision { event["decision"] = decision }
        let data = try JSONSerialization.data(withJSONObject: event)
        return try JSONDecoder().decode(AgentEventItem.self, from: data)
    }

    func testModelDecisionAuditProjectsSafeFields() throws {
        let audit = try XCTUnwrap(MobileModelDecisionAudit(event: try modelDecisionEvent()))
        XCTAssertEqual(audit.command, "pwd")
        XCTAssertEqual(audit.model, "redacted")
        XCTAssertEqual(audit.reasonCode, "allowed")
        XCTAssertEqual(audit.outcome, "completed")
        XCTAssertEqual(ModelAuditText.outcome(.english, audit.outcome), "Completed")
        XCTAssertEqual(audit.statusIconName, "checkmark.circle")
        XCTAssertEqual(audit.latencyMS, 137)
        XCTAssertEqual(audit.timestamp, parseISO8601Date("2026-12-13T09:30:00Z"))
    }

    func testModelAuditLocalization() {
        let english = UILanguage.english
        let japanese = UILanguage.japanese
        XCTAssertEqual(ModelAuditText.sectionTitle(english), "Model Decisions")
        XCTAssertEqual(ModelAuditText.sectionTitle(japanese), "モデル判定")
        XCTAssertEqual(ModelAuditText.decision(japanese), "モデル判定")
        XCTAssertEqual(ModelAuditText.allowed(japanese), "許可")
        XCTAssertEqual(ModelAuditText.model(japanese), "モデル")
        XCTAssertEqual(ModelAuditText.latency(japanese, 137), "137ミリ秒")
        XCTAssertEqual(ModelAuditText.latency(english, 137), "137 ms")
        XCTAssertEqual(ModelAuditText.outcome(english, "decision_recorded"), "Decision recorded")
        XCTAssertEqual(ModelAuditText.outcome(japanese, "response_sent"), "応答を送信")
        XCTAssertEqual(ModelAuditText.outcome(japanese, "completed"), "完了")
        XCTAssertEqual(ModelAuditText.outcome(japanese, "outcome_unknown"), "結果は不明")
        // Manual fallback has not been answered by a human yet.
        XCTAssertEqual(ModelAuditText.outcome(english, "manual"), "Awaiting human answer")
        XCTAssertEqual(ModelAuditText.outcome(japanese, "manual"), "人の回答待ち")
        XCTAssertNotEqual(ModelAuditText.outcome(english, "manual"), "Answered manually")
    }

    func testModelDecisionLatencyCap() throws {
        XCTAssertEqual(ModelAuditText.decision(.english), "Model decision")
        // Latency above the core's cap cannot be projected.
        let overCap = try XCTUnwrap(MobileModelDecisionAudit(event: try modelDecisionEvent(latency: 86400001)))
        XCTAssertNil(overCap.latencyMS)
    }

    func testModelDecisionWithoutDecisionNeverRendersAsAudit() throws {
        XCTAssertNil(MobileModelDecisionAudit(event: try modelDecisionEvent(decision: nil)))
    }

    func testAuditOutcomesNeverUseSuccessStyling() throws {
        for outcome in ["decision_recorded", "response_sent", "outcome_unknown", "manual", "completed"] {
            let audit = try XCTUnwrap(MobileModelDecisionAudit(event: try modelDecisionEvent(outcome: outcome)))
            XCTAssertNotEqual(audit.statusIconName, "checkmark.circle.fill", outcome)
        }
        let unknown = try XCTUnwrap(MobileModelDecisionAudit(event: try modelDecisionEvent(outcome: "outcome_unknown")))
        XCTAssertEqual(unknown.statusIconName, "exclamationmark.circle")
        let manual = try XCTUnwrap(MobileModelDecisionAudit(event: try modelDecisionEvent(outcome: "manual")))
        XCTAssertEqual(manual.statusIconName, "hourglass")
        // A terminal completed outcome marks correlation only; the provider
        // result may be a failure, so it stays neutral like every other state.
        let completed = try XCTUnwrap(MobileModelDecisionAudit(event: try modelDecisionEvent()))
        XCTAssertEqual(completed.statusIconName, "checkmark.circle")
        // A decided record is never an answerable card regardless of outcome.
        XCTAssertTrue(isModelDecisionAudit(try modelDecisionEvent()))
    }

    func testNonAuditEventsAreExcluded() throws {
        XCTAssertNil(MobileModelDecisionAudit(event: AgentEventItem(type: "permission", title: "Manual", options: [])))
        var manual = AgentEventItem(type: "permission", title: "Manual", options: [])
        manual.autoApproved = true
        manual.autoApprovedReason = "read_only"
        XCTAssertNil(MobileModelDecisionAudit(event: manual))
        XCTAssertFalse(isModelDecisionAudit(manual))
    }
}
