import AppKit
import ShioriCore
import SwiftUI
import XCTest
@testable import ShioriApp

final class SubagentTests: XCTestCase {
    private func thread(
        _ id: String, parent: String? = nil, status: ThreadStatus = .idle,
        cwd: String = "/repo", archived: Bool = false
    ) -> ThreadItem {
        ThreadItem(
            id: id, title: id, provider: .codex, cwd: cwd,
            createdAt: "2026-12-04T00:00:00Z", updatedAt: "2026-12-04T00:00:00Z",
            status: status, archivedAt: archived ? "2026-12-04T00:00:00Z" : nil,
            subagentFrom: parent
        )
    }

    func testSidebarDisclosureConsumesOnlyChangesToParentRows() throws {
        let families = sidebarThreadFamilies([thread("parent"), thread("child", parent: "parent"), thread("leaf")])
        let parent = try XCTUnwrap(families.first { $0.id == "parent" })
        let leaf = try XCTUnwrap(families.first { $0.id == "leaf" })
        XCTAssertFalse(leaf.shouldToggleDisclosure("right", expanded: false))
        XCTAssertFalse(leaf.shouldToggleDisclosure("left", expanded: true))
        XCTAssertTrue(parent.shouldToggleDisclosure("right", expanded: false))
        XCTAssertFalse(parent.shouldToggleDisclosure("right", expanded: true))
        XCTAssertTrue(parent.shouldToggleDisclosure("left", expanded: true))
        XCTAssertFalse(parent.shouldToggleDisclosure("left", expanded: false))
        XCTAssertFalse(parent.shouldToggleDisclosure("open", expanded: false))
    }

    @MainActor
    func testRecentSessionsPageAcrossProjectsWithoutSplittingFamilies() {
        let store = AppStore()
        store.threads = [
            thread("child", parent: "parent"), thread("newest", cwd: "/other"),
            thread("archived", archived: true), thread("parent"), thread("older", cwd: "/other"),
            thread("old"), thread("oldest")
        ]
        let families = store.activeSidebarFamilies
        let first = RecentSessions(families, pageSize: 2, additionalRows: 0)
        XCTAssertEqual(first.rows.map(\.id), ["newest", "parent"])
        XCTAssertEqual(first.rows.last?.children.map(\.id), ["child"])
        XCTAssertEqual(first.next.map(\.id), ["older", "old"])
        let second = RecentSessions(families, pageSize: 2, additionalRows: first.next.count)
        XCTAssertEqual(second.next.map(\.id), ["oldest"])
        let last = RecentSessions(families, pageSize: 2, additionalRows: 3)
        XCTAssertEqual(last.rows.map(\.id), ["newest", "parent", "older", "old", "oldest"])
        XCTAssertTrue(last.next.isEmpty)

        let child = RecentSessions(families, pageSize: 1, additionalRows: 0, selectedId: "child")
        XCTAssertEqual(child.rows.map(\.id), ["newest", "parent"])
        XCTAssertEqual(child.hidden.map(\.id), ["older", "old", "oldest"])
        XCTAssertEqual(child.next.first?.id, "older")
        let more = RecentSessions(families, pageSize: 1, additionalRows: child.nextAdditionalRows, selectedId: "child")
        XCTAssertEqual(more.rows.map(\.id), ["newest", "parent", "older"])

        store.sidebarExpansion.expandedIds = ["/other"]
        func step(_ expanding: Bool) -> String? {
            store.changeSidebarLevel(expanding: expanding, groups: [], visibleRows: first.rows, cursor: "child")
        }
        XCTAssertEqual(step(true), "child")
        XCTAssertEqual(step(false), "parent")
        XCTAssertEqual(step(false), "child")
        XCTAssertEqual(store.sidebarExpansion.expandedIds, ["/other"])
    }

    func testSidebarShowsAllRemainingFamiliesAndKeepsThemOnReopen() {
        let families = sidebarThreadFamilies((1...12).map { thread("s\($0)") })
        let preview = sidebarPreviewFamilies(families, selectedId: nil)
        XCTAssertEqual(families.count - preview.count, 10)
        var expansion = SidebarProjectExpansion(expandedIds: ["/repo"])
        func rows() -> [String] {
            expansion.rows(for: "/repo", families: families, preview: preview, isSearching: false).map(\.id)
        }
        XCTAssertEqual(rows(), preview.map(\.id))
        expansion.toggleFullList("/repo")
        XCTAssertEqual(rows(), families.map(\.id))
        expansion.toggle(groupId: "/repo", selectedGroupId: nil)
        expansion.toggle(groupId: "/repo", selectedGroupId: nil)
        XCTAssertEqual(rows(), families.map(\.id))
        expansion.toggleFullList("/repo")
        XCTAssertEqual(rows(), preview.map(\.id))
    }

    func testOptionalAPILinksDecodeAndRoundTripWithoutChangingLegacyThreads() throws {
        let legacy = Data(#"{"id":"parent","title":"parent","provider":"codex","updatedAt":"2026-12-04T00:00:00Z","status":"idle"}"#.utf8)
        let decoded = try JSONDecoder().decode(ThreadItem.self, from: legacy)
        XCTAssertNil(decoded.subagentFrom)
        XCTAssertNil(decoded.subagentTo)

        let linked = Data(#"{"id":"parent","title":"parent","provider":"codex","updatedAt":"2026-12-04T00:00:00Z","status":"idle","subagentFrom":null,"subagentTo":[{"sessionId":"child-2","parentTurnId":"turn-2"},{"sessionId":"child-1","parentTurnId":"turn-1"}]}"#.utf8)
        let parent = try JSONDecoder().decode(ThreadItem.self, from: linked)
        let legacyLink = try XCTUnwrap(parent.subagentTo?.first)
        XCTAssertNil(legacyLink.launchStatus)
        XCTAssertNil(legacyLink.error)
        XCTAssertNil(legacyLink.requestId)
        let initializedLink = SubagentLink(threadId: "child", parentTurnId: "turn")
        XCTAssertNil(initializedLink.launchStatus)
        XCTAssertNil(initializedLink.error)
        XCTAssertNil(initializedLink.requestId)
        XCTAssertEqual(parent.subagentTo, [
            SubagentLink(threadId: "child-2", parentTurnId: "turn-2"),
            SubagentLink(threadId: "child-1", parentTurnId: "turn-1"),
        ])
        XCTAssertEqual(try JSONDecoder().decode(ThreadItem.self, from: JSONEncoder().encode(parent)), parent)
        let child = thread("child", parent: "parent")
        XCTAssertEqual(try JSONDecoder().decode(ThreadItem.self, from: JSONEncoder().encode(child)).subagentFrom, "parent")
    }

    func testForkOfForkKeepsAncestorsInSidebarSearch() {
        var first = thread("first")
        first.forkFrom = "root"
        var second = thread("second")
        second.forkFrom = "first"
        let input = [second, first, thread("root"), thread("other", parent: "root")]
        let families = sidebarThreadFamilies(input, query: "second")
        XCTAssertEqual(families.map(\.id), ["root"])
        XCTAssertEqual(families.first?.children.map(\.id), ["first", "second"])
        XCTAssertEqual(families.first?.depths["second"], 2)
        XCTAssertEqual(sidebarThreadFamilies([second]).map(\.id), ["second"])
    }

    func testSpawnToolMatchesExplicitNamesAndStructuredRequestId() {
        let link = SubagentLink(threadId: "child", parentTurnId: "turn", requestId: "spawn-1")
        for name in ["spawn_subsession", "mcp__shiori__spawn_subsession", "shiori.spawn_subsession",
                     "shiori/spawn_subsession", "shiori:spawn_subsession", "shiori.spawn_subagent"] {
            let event = AgentEventItem(type: "tool", name: name, input: .object(["request_id": .string("spawn-1")]))
            XCTAssertEqual(subagentSpawnTools(links: [link], events: [event])[link.threadId]?.id, event.id, name)
        }
    }

    func testSpawnToolRejectsInsufficientOrMismatchedInformation() {
        let link = SubagentLink(threadId: "child", parentTurnId: "turn", requestId: "spawn-1")
        let input: JSONValue = .object(["request_id": .string("spawn-1")])
        let rejected = [
            AgentEventItem(type: "tool", name: "mcp_tool_call", input: input),
            AgentEventItem(type: "tool", name: "not_spawn_subsession", input: input),
            AgentEventItem(type: "tool", name: "spawn_subsession_extra", input: input),
            AgentEventItem(type: "permission", name: "spawn_subsession", input: input),
            AgentEventItem(type: "tool", input: input),
            AgentEventItem(type: "tool", name: "spawn_subsession", input: .object(["request_id": .string("other")])),
            AgentEventItem(type: "tool", name: "spawn_subsession", input: .object(["request_id": .number(1)])),
            AgentEventItem(type: "tool", name: "spawn_subsession", input: .string(#"{"request_id":"spawn-1"}"#)),
            AgentEventItem(type: "tool", name: "spawn_subsession", output: input, requestId: "spawn-1"),
        ]
        for event in rejected {
            XCTAssertTrue(subagentSpawnTools(links: [link], events: [event]).isEmpty, "\(event)")
        }
        let valid = AgentEventItem(type: "tool", name: "spawn_subsession", input: input)
        XCTAssertTrue(subagentSpawnTools(links: [SubagentLink(threadId: "legacy", parentTurnId: "turn")], events: [valid]).isEmpty)
        XCTAssertTrue(subagentSpawnTools(links: [SubagentLink(threadId: "empty", parentTurnId: "turn", requestId: "")], events: [valid]).isEmpty)
    }

    func testSpawnToolsMatchMultipleRequestsIndependentlyOfOrder() {
        let links = [
            SubagentLink(threadId: "child-1", parentTurnId: "turn", requestId: "spawn-1"),
            SubagentLink(threadId: "child-2", parentTurnId: "turn", requestId: "spawn-2"),
            SubagentLink(threadId: "unmatched", parentTurnId: "turn", requestId: "spawn-3"),
        ]
        let first = AgentEventItem(type: "tool", name: "shiori.spawn_subsession", input: .object(["request_id": .string("spawn-1")]))
        let second = AgentEventItem(type: "tool", name: "spawn_subsession", input: .object(["request_id": .string("spawn-2")]))
        let matched = subagentSpawnTools(links: links, events: [second, first])
        XCTAssertEqual(matched.count, 2)
        XCTAssertEqual(matched["child-1"]?.id, first.id)
        XCTAssertEqual(matched["child-2"]?.id, second.id)
        XCTAssertNil(matched["unmatched"])
    }

    func testFamiliesKeepRootOrderAndUseLinkCreationOrderForChildren() {
        var parent = thread("parent")
        parent.subagentTo = [
            SubagentLink(threadId: "first", parentTurnId: "turn-1"),
            SubagentLink(threadId: "second", parentTurnId: "turn-2"),
        ]
        let families = sidebarThreadFamilies([
            thread("second", parent: "parent"), thread("other"),
            parent, thread("first", parent: "parent"),
        ])
        XCTAssertEqual(families.map(\.id), ["other", "parent"])
        XCTAssertEqual(families.last?.children.map(\.id), ["first", "second"])
    }

    func testSearchKeepsMatchingChildrenWithParentAndPreservesCreationOrder() {
        let parent = thread("parent")
        let first = thread("needle-first", parent: "parent")
        let second = thread("needle-second", parent: "parent")
        let hidden = thread("unrelated", parent: "parent")
        let input = [parent, first, hidden, second, thread("other")]
        let matches = sidebarThreadFamilies(input, query: " NEEDLE ")
        XCTAssertEqual(matches.map(\.id), ["parent"])
        XCTAssertEqual(matches.first?.children.map(\.id), [first.id, second.id])
        XCTAssertEqual(sidebarThreadFamilies(input, query: "parent").first?.children.count, 3)
        XCTAssertTrue(sidebarThreadFamilies(input, query: "absent").isEmpty)
    }

    func testMissingParentAndArchivedParentLeaveActiveChildAtRoot() {
        let child = thread("child", parent: "parent")
        XCTAssertEqual(sidebarThreadFamilies([child]).map(\.id), ["child"])
        let parent = thread("parent", archived: true)
        let active = [parent, child].filter { !$0.isArchived }
        XCTAssertEqual(sidebarThreadFamilies(active).map(\.id), ["child"])
        XCTAssertTrue(sidebarThreadFamilies(active).first?.children.isEmpty == true)
    }

    func testCompactLimitCountsRootsAndKeepsSelectedOrApprovalChildrenReachable() {
        let parents = [thread("p1"), thread("p2"), thread("p3"), thread("p4")]
        let children = (1...4).map { thread("c\($0)", parent: "p1") }
        let families = sidebarThreadFamilies([children[0], parents[0]] + Array(children.dropFirst()) + Array(parents.dropFirst()))
        XCTAssertEqual(sidebarPreviewFamilies(families, selectedId: nil).map(\.id), ["p1", "p2"])
        XCTAssertEqual(sidebarPreviewFamilies(families, selectedId: nil).first?.children.count, 4)
        let withUnread = sidebarThreadFamilies(parents + [thread("unread", parent: "p4")])
        XCTAssertEqual(sidebarPreviewFamilies(withUnread, selectedId: nil, unreadIds: ["unread"]).map(\.id), ["p1", "p2", "p4"])
        let withAttention = sidebarThreadFamilies(parents + [
            thread("selected", parent: "p3"),
            thread("approval", parent: "p4", status: .waitingPermission),
        ])
        XCTAssertEqual(sidebarPreviewFamilies(withAttention, selectedId: "selected").map(\.id), ["p1", "p2", "p3", "p4"])
        XCTAssertEqual(sidebarWaitingPermissionCount(in: withAttention.last!.children), 1)
        let withEnded = sidebarThreadFamilies(parents + [thread("ended", parent: "p4", status: .needsPermission)])
        XCTAssertEqual(sidebarPreviewFamilies(withEnded, selectedId: nil).map(\.id), ["p1", "p2", "p4"])
        XCTAssertEqual(sidebarWaitingPermissionCount(in: withEnded.last!.children), 0)
        XCTAssertEqual(sidebarRunningCount(in: [thread("running", parent: "p1", status: .running)]), 1)
    }

    @MainActor
    func testPinnedThreadsStayVisibleAndPersistReorderingWithinTheirProject() throws {
        let suite = "shiori.tests.threadPinning.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(suite)
        let local = root.appendingPathComponent("local")
        try FileManager.default.createDirectory(at: local, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }
        try Data().write(to: local.appendingPathComponent("machine.json"))
        defaults.set(["oldest"], forKey: "shiori.pinnedThreadIds.v1")
        let store = AppStore(defaults: defaults)
        try store.loadThreadPins(root: root)
        let file = local.appendingPathComponent("pinned-threads.json")
        XCTAssertEqual(try JSONDecoder().decode([String].self, from: Data(contentsOf: file)), ["oldest"])
        let project = ProjectItem(id: "main", name: "Main", cwd: "/repo")
        store.projects = [project]
        store.threads = [
            thread("recent"), thread("parent"), thread("older"), thread("oldest"),
            thread("hidden"), thread("child", parent: "parent", cwd: "/other"),
            thread("other", cwd: "/other"), thread("archived", archived: true),
        ]

        for id in ["other", "parent", "older", "child", "archived"] {
            store.toggleThreadPin(id)
        }
        let group = try XCTUnwrap(store.groupedThreads.first(where: { $0.id == project.cwd }))
        XCTAssertEqual(group.families.map(\.id), ["oldest", "parent", "older", "recent", "hidden"])
        XCTAssertEqual(group.families[1].children.map(\.id), ["child"])
        let compact = sidebarPreviewFamilies(group.families, selectedId: nil, pinnedIds: Set(store.pinnedThreadIds))
        XCTAssertEqual(compact.map(\.id), ["oldest", "parent", "older", "recent", "hidden"])
        XCTAssertFalse(store.movePinnedThread("other", onto: "older", in: group.id))
        XCTAssertFalse(store.movePinnedThread("older", onto: "recent", in: group.id))
        XCTAssertTrue(store.movePinnedThread("older", onto: "oldest", in: group.id))
        XCTAssertTrue(store.movePinnedThread("oldest", onto: "parent", in: group.id))

        let restored = AppStore(defaults: defaults)
        try restored.loadThreadPins(root: root)
        restored.projects = [project]
        restored.threads = store.threads
        XCTAssertEqual(restored.pinnedThreadIds, ["older", "other", "parent", "oldest"])
        XCTAssertEqual(restored.groupedThreads.first?.families.map(\.id), ["older", "parent", "oldest", "recent", "hidden"])
        XCTAssertTrue(restored.canArchive(thread("parent")))
        restored.toggleThreadPin("parent")
        XCTAssertTrue(restored.canArchive(thread("parent")))
        XCTAssertEqual(try JSONDecoder().decode([String].self, from: Data(contentsOf: file)), ["older", "other", "oldest"])
        XCTAssertEqual(restored.groupedThreads.first?.families.map(\.id), ["older", "oldest", "recent", "parent", "hidden"])
    }

    @MainActor
    func testSidebarStepsThroughProjectsAndSubsessions() throws {
        let store = AppStore()
        store.threads = [thread("parent"), thread("child", parent: "parent"), thread("leaf")]
        let group = try XCTUnwrap(store.groupedThreads.first)
        store.expandedSubagentParentIds = ["parent", "archived"]
        func step(_ expanding: Bool, cursor: String) -> String? {
            let rows = store.sidebarExpansion.expandedIds.contains(group.id) ? group.families : []
            return store.changeSidebarLevel(expanding: expanding, groups: [group], visibleRows: rows, cursor: cursor)
        }

        XCTAssertEqual(step(true, cursor: "parent"), "parent")
        XCTAssertEqual(store.sidebarExpansion.expandedIds, [group.id])
        XCTAssertEqual(store.expandedSubagentParentIds, ["archived"])
        XCTAssertEqual(step(true, cursor: "parent"), "parent")
        XCTAssertEqual(store.expandedSubagentParentIds, ["parent", "archived"])
        XCTAssertEqual(step(false, cursor: "child"), "parent")
        XCTAssertEqual(store.expandedSubagentParentIds, ["archived"])
        XCTAssertEqual(store.sidebarExpansion.expandedIds, [group.id])
        XCTAssertEqual(step(false, cursor: "parent"), "project:" + group.id)
        XCTAssertTrue(store.sidebarExpansion.expandedIds.isEmpty)
    }

    @MainActor
    func testChildSelectionRevealsParentAndProjectWhileParentSelectionKeepsCollapsed() {
        let store = AppStore()
        store.threads = [thread("parent"), thread("child", parent: "parent")]
        XCTAssertTrue(store.expandedSubagentParentIds.isEmpty)
        XCTAssertTrue(store.sidebarExpansion.expandedIds.isEmpty)
        store.selectThread("parent", focusPrompt: false)
        XCTAssertEqual(store.selectedThreadId, "parent")
        XCTAssertTrue(store.expandedSubagentParentIds.isEmpty)
        XCTAssertTrue(store.sidebarExpansion.expandedIds.isEmpty)
        store.selectThread("child", focusPrompt: false)
        XCTAssertEqual(store.selectedThreadId, "child")
        XCTAssertEqual(store.expandedSubagentParentIds, ["parent"])
        XCTAssertEqual(store.sidebarExpansion.expandedIds, ["/repo"])

        // An approval link must reveal even the already selected child after manual collapse.
        store.expandedSubagentParentIds.remove("parent")
        store.sidebarExpansion.expandedIds.remove("/repo")
        store.searchQuery = "unrelated"
        store.selectThread("child", focusPrompt: false)
        XCTAssertEqual(store.searchQuery, "", "An approval or conversation link must reveal a child hidden by search")
        XCTAssertEqual(store.expandedSubagentParentIds, ["parent"])
        XCTAssertEqual(store.sidebarExpansion.expandedIds, ["/repo"])
        store.expandedSubagentParentIds.remove("parent")
        XCTAssertEqual(store.selectedThreadId, "child", "Expansion must not change selection")
    }

    @MainActor
    func testArchiveGroupIncludesHiddenSessionsButRejectsBusyOrChangedGroups() throws {
        let store = AppStore()
        var remote = thread("peer")
        remote.readOnly = true
        store.threads = [thread("parent"), thread("child", parent: "parent"), thread("hidden"),
                         thread("outside", cwd: "/repo/sub"), remote, thread("old", archived: true)]
        store.searchQuery = "child"
        let group = try XCTUnwrap(store.groupedThreads.first)
        store.requestArchiveGroup(group)
        XCTAssertEqual(store.pendingConfirmation, .archiveGroup(cwd: "/repo", project: nil, ids: ["child", "hidden", "parent"]))
        store.threads.append(thread("new"))
        store.confirmPendingAction()
        XCTAssertNotNil(store.alertMessage)
        store.alertMessage = nil
        store.threads.append(thread("busy", status: .waitingPermission))
        store.requestArchiveGroup(group)
        XCTAssertNil(store.pendingConfirmation)
        XCTAssertNotNil(store.alertMessage)
    }

    @MainActor
    func testStoreGroupsSearchedChildrenUnderParentsProjectEvenWithDifferentCwd() throws {
        let store = AppStore()
        let parent = thread("parent")
        let child = thread("needle", parent: "parent", cwd: "/another")
        store.threads = [child, parent, thread("other")]
        store.searchQuery = "needle"
        let group = try XCTUnwrap(store.groupedThreads.first)
        XCTAssertEqual(store.groupedThreads.count, 1)
        XCTAssertEqual(group.id, "/repo")
        XCTAssertEqual(group.families.map(\.id), ["parent"])
        XCTAssertEqual(group.families.first?.children.map(\.id), ["needle"])

        store.threads = [child, thread("parent", archived: true)]
        XCTAssertEqual(store.groupedThreads.first?.families.map(\.id), ["needle"])
        XCTAssertEqual(store.groupedThreads.first?.id, "/another")

        store.threads = [thread("parent", archived: true), thread("needle", parent: "parent", archived: true)]
        XCTAssertEqual(store.archivedThreads.map(\.id), ["parent", "needle"])
    }

    @MainActor
    func testFailedLaunchLinkRendersErrorAndReasonWithoutChild() throws {
        let data = Data(#"{"sessionId":"missing-child","parentTurnId":"origin-turn","launchStatus":"failed","error":"Could not launch worker: executable not found","requestId":"spawn-failed"}"#.utf8)
        let link = try JSONDecoder().decode(SubagentLink.self, from: data)
        XCTAssertEqual(link.launchStatus, "failed")
        XCTAssertEqual(link.error, "Could not launch worker: executable not found")
        XCTAssertEqual(link.requestId, "spawn-failed")
        XCTAssertEqual(try JSONDecoder().decode(SubagentLink.self, from: JSONEncoder().encode(link)), link)

        let failed = ImageRenderer(content: SubagentThreadRow(link: link, thread: nil, onOpen: { _ in }).frame(width: 640))
        let bitmap = NSBitmapImageRep(cgImage: try XCTUnwrap(failed.cgImage))
        let missing = ImageRenderer(content: SubagentThreadRow(
            link: SubagentLink(threadId: link.threadId, parentTurnId: link.parentTurnId),
            thread: nil, onOpen: { _ in }
        ).frame(width: 640))
        XCTAssertGreaterThan(bitmap.pixelsHigh, try XCTUnwrap(missing.cgImage).height, "Failure reason must occupy a separate line")
        var redPixels = 0
        for x in 0..<bitmap.pixelsWide {
            for y in 0..<bitmap.pixelsHigh {
                guard let color = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.deviceRGB) else { continue }
                if color.redComponent > color.greenComponent + 0.08 && color.redComponent > color.blueComponent + 0.08 {
                    redPixels += 1
                }
            }
        }
        XCTAssertGreaterThan(redPixels, 0, "Failed launches must render the error badge and reason in red")
    }

    @MainActor
    func testConversationChildRowRendersAllStatesAndMissingThread() throws {
        let link = SubagentLink(threadId: "child", parentTurnId: "origin-turn")
        for status: ThreadStatus in [.draft, .running, .waitingPermission, .needsPermission, .idle, .error, .stopped] {
            let row = SubagentThreadRow(link: link, thread: thread("child", parent: "parent", status: status), onOpen: { _ in })
            let renderer = ImageRenderer(content: row.frame(width: 640))
            let image = try XCTUnwrap(renderer.cgImage, "\(status)")
            XCTAssertGreaterThan(image.height, 20)
            XCTAssertLessThan(image.height, 100)
        }
        let missing = ImageRenderer(content: SubagentThreadRow(link: link, thread: nil, onOpen: { _ in }).frame(width: 640))
        XCTAssertNotNil(missing.cgImage)
    }
}
