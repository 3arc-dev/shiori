import XCTest
import ShioriShared
@testable import ShioriIOS

final class ThreadConversationTests: XCTestCase {
    private func decodeMobileDetails(_ object: [String: Any]) throws -> MobileThreadDetails {
        let data = try JSONSerialization.data(withJSONObject: object)
        return try JSONDecoder().decode(MobileThreadDetails.self, from: data)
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
}
