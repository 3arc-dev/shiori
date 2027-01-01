import Foundation
import XCTest
import ShioriCore
@testable import ShioriShared
import ShioriWire
@testable import ShioriApp

final class LiveConversationTests: XCTestCase {
    private func session(_ fields: String) throws -> LiveSession {
        let json = #"{"machineId":"owner","id":"s","online":true,"# + fields + "}"
        return try JSONDecoder().decode(LiveSession.self, from: Data(json.utf8))
    }

    private func replica() -> ThreadItem {
        ThreadItem(id: "s", title: "Shared", provider: .codex, cwd: "/", createdAt: "", updatedAt: "",
                   status: .running, turns: [
                    TurnItem(id: "a", prompt: "first", sentAt: "2026-01-01T10:00:00Z",
                             events: [AgentEventItem(type: "text", text: "complete")], status: "completed"),
                    TurnItem(id: "b", prompt: "second", attachments: [.init(text: "file")],
                             sentAt: "2026-01-01T11:00:00Z", events: [AgentEventItem(type: "text", text: "part")],
                             status: "running")
                   ], ownerMachineId: "owner", readOnly: true)
    }

    func testLiveWireRestoresToolFieldsAndOwnerModelEfforts() throws {
        let json = #"""
        {"machineId":"owner","id":"s","turns":[{"id":"a","events":[
            {"type":"tool","input":{"fields":{"command":"ls"}},"output":{"text":"ok"}}
        ]}],"models":{"codex":[{"id":"demo","label":"Demo","efforts":{"items":["high"]}}]}}
        """#
        let response = try Shiori_Local_V1_GetLiveSessionResponse(jsonUTF8Data: Data(json.utf8))
        let data = try WireModel.result(method: "targets.live", response: response)
        let live = try JSONDecoder().decode(LiveSession.self, from: data)
        let tool = try XCTUnwrap(live.turns?.first?.events?.first)
        XCTAssertEqual(tool.input, .object(["command": .string("ls")]))
        XCTAssertEqual(tool.output, .string("ok"))
        XCTAssertEqual(live.models?.codex.first?.efforts?.map(\.rawValue), ["high"])
        XCTAssertEqual(live.models?.agy, [])
    }

    func testMobileEventsUseCommonRenderingAndKeepStableIdentityAcrossPolls() throws {
        let fields = #"""
        "turnId":"d","status":"idle","turns":[
            {"id":"older"},{"id":"a","output":"cut","truncated":true},
            {"id":"b","prompt":"cut","output":"partial","events":[
                {"type":"text","text":"part"},{"type":"tool","name":"shell","input":{"command":"ls"}},
                {"type":"thought","text":"thinking"},{"type":"text","text":"ial"}
            ],"status":"completed"},
            {"id":"c","sentAt":"2026-01-01T12:00:00Z","prompt":"third","output":"legacy"},
            {"id":"d","status":"error","error":"failed","events":[{"type":"permission","requestId":"r"}]}
        ]
        """#
        let thread = replica()
        let display = liveConversation(thread, session: try session(fields))
        XCTAssertEqual(display.turns.map(\.id), ["a", "b", "c", "d"])
        XCTAssertEqual(display.turns.first, thread.turns.first)
        XCTAssertEqual(thread.turns.count, 2)
        XCTAssertEqual(thread.turns.last?.status, "running")
        XCTAssertEqual(display.status, .idle)
        let updated = display.turns[1]
        XCTAssertEqual(updated.attachments, thread.turns.last?.attachments)
        XCTAssertEqual(updated.prompt, "second")
        XCTAssertEqual(updated.status, "completed")
        let organized = organizeTurnEvents(updated.events)
        XCTAssertEqual(organized.messages.compactMap(\.text).joined(), "partial")
        XCTAssertEqual(organized.activity.map(\.name), ["shell"])
        XCTAssertEqual(organized.thought, "thinking")
        XCTAssertEqual(display.turns[2].sentAt, "2026-01-01T12:00:00Z")
        XCTAssertEqual(display.turns[2].events.first?.text, "legacy")
        XCTAssertEqual(display.turns.last?.error, "failed")
        XCTAssertEqual(display.turns.last?.events.first?.requestId, "r")
        let next = liveConversation(thread, session: try session(fields))
        XCTAssertEqual(display.turns.flatMap(\.events).map(\.id), next.turns.flatMap(\.events).map(\.id))
    }

    func testStaleOrMismatchedOwnerDoesNotRollBackSync() throws {
        let thread = replica()
        for fields in [
            #""turns":[{"id":"a"}]"#,
            #""rewindTurnId":"b","turns":[{"id":"a"},{"id":"a"}]"#,
            #""turns":[{"id":"old","sentAt":"2026-01-01T09:30:00Z"}]"#,
            #""turns":[{"id":"b","output":"pa","status":"running"}]"#,
            #""turnId":"other","turns":[{"id":"b"},{"id":"c"}]"#,
            #""turns":[{"id":"b"},{"id":"c"},{"id":"c"}]"#
        ] {
            XCTAssertEqual(liveConversation(thread, session: try session(fields)), thread)
        }
        let live = try session(#""turns":[{"id":"b"},{"id":"c"}]"#)
        var other = thread
        other.ownerMachineId = "other"
        XCTAssertEqual(liveConversation(other, session: live), other)
        other = thread
        other.readOnly = false
        XCTAssertEqual(liveConversation(other, session: live), other)
        XCTAssertEqual(liveConversation(thread, session: nil), thread)
    }

    func testTruncationNeverShortensSyncedTextOrEntersCopiedResponse() throws {
        let live = try session(#""turns":[{"id":"b","output":"pa","status":"completed","truncated":true}]"#)
        let last = try XCTUnwrap(liveConversation(replica(), session: live).turns.last)
        XCTAssertNotNil(last.liveConversationNotice)
        XCTAssertEqual(last.status, "completed")
        XCTAssertEqual(organizeTurnEvents(last.events).messages.compactMap(\.text), ["part"])
    }

    func testStaleRunningMetadataAndPartialToolSnapshots() throws {
        var thread = replica()
        thread.turns[1].events.insert(AgentEventItem(type: "tool", name: "saved"), at: 0)
        let clipped = try session(#""turns":[{"id":"b","output":"partial","truncated":true,"events":[{"type":"tool","name":"other"}]}]"#)
        let events = liveConversation(thread, session: clipped).turns[1].events
        XCTAssertEqual(events.filter { $0.type == "tool" }.compactMap(\.name), ["saved"])
        thread.status = .idle
        thread.turns[1].status = "completed"
        let stale = try session(#""turnId":"b","status":"running","draftGeneration":7,"turns":[{"id":"b","status":"running"}]"#)
        XCTAssertEqual(liveConversation(thread, session: stale), thread)
    }

    func testGapIsMarkedUntilSyncOverlaps() throws {
        let live = try session(#""hasMoreTurns":true,"turns":[{"id":"d","sentAt":"2026-01-01T12:00:00Z","output":"new"}]"#)
        var thread = replica()
        let display = liveConversation(thread, session: live)
        XCTAssertEqual(display.turns.map(\.id), ["a", "b", "d"])
        XCTAssertNotNil(display.turns.last?.liveConversationNotice)
        thread.turns.append(TurnItem(id: "d", prompt: "new", sentAt: "", events: [], status: "completed"))
        XCTAssertEqual(liveConversation(thread, session: live).turns, thread.turns)
    }

    func testRewindBeforeLoadedWindowReplacesNewerReplicaTurns() throws {
        var thread = replica()
        thread.rewindTurnId = "old"
        let live = try session(#""turnId":"b","rewindTurnId":"old","hasMoreTurns":true,"turns":[{"id":"earlier","sentAt":"2025-12-01T00:00:00Z"}]"#)
        let display = liveConversation(thread, session: live)
        XCTAssertEqual(display.turns.map(\.id), ["earlier"])
        XCTAssertNotNil(display.turns.first?.liveConversationNotice)
    }

    func testPendingAndCommittedRewindsDoNotJoinSupersededTurns() throws {
        let thread = replica()
        let pending = try session(#""rewindTurnId":"b","turns":[{"id":"a"}]"#)
        XCTAssertEqual(liveConversation(thread, session: pending).turns.map(\.id), ["a"])
        XCTAssertTrue(liveConversation(thread, session: try session(#""rewindTurnId":"a","turns":[]"#)).turns.isEmpty)
        let replacement = try session(#""turns":[{"id":"a"},{"id":"x","sentAt":"2026-01-01T12:00:00Z"}]"#)
        let display = liveConversation(thread, session: replacement)
        XCTAssertEqual(display.turns.map(\.id), ["a", "x"])
        XCTAssertNotNil(display.turns.last?.liveConversationNotice)
        let fresh = try session(#""hasMoreTurns":false,"turns":[{"id":"x","sentAt":"2026-01-01T12:00:00Z"}]"#)
        XCTAssertEqual(liveConversation(thread, session: fresh).turns.map(\.id), ["x"])
    }
}
