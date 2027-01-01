import XCTest
import ShioriShared
@testable import ShioriIOS

final class InboxFilterTests: XCTestCase {
    private func makeThread(
        id: String,
        shortId: String? = nil,
        updatedAt: String = "2026-01-01T00:00:00Z",
        title: String = "Fix bug",
        project: ProjectRef? = ProjectRef(id: "p1", name: "Shiori"),
        status: ThreadStatus = .idle,
        archivedAt: String? = nil,
        runningTools: [AgentEventItem]? = nil,
        thinkingSince: String? = nil,
        handoffFrom: String? = nil,
        handoffTo: [String]? = nil,
        subagentFrom: String? = nil,
        subagentTo: [SubagentLink]? = nil
    ) -> ThreadItem {
        var item = ThreadItem(
            id: id,
            shortId: shortId,
            title: title,
            provider: .codex,
            cwd: "/tmp",
            createdAt: "2026-01-01T00:00:00Z",
            updatedAt: updatedAt,
            status: status,
            archivedAt: archivedAt,
            project: project,
            handoffFrom: handoffFrom,
            handoffTo: handoffTo,
            subagentFrom: subagentFrom,
            subagentTo: subagentTo
        )
        item.runningTools = runningTools
        item.thinkingSince = thinkingSince
        return item
    }

    func testInboxOrdersFamiliesByMostRecentDescendant() {
        let parent = makeThread(id: "parent")
        let child = makeThread(id: "child", subagentFrom: parent.id)
        let nested = makeThread(id: "nested", updatedAt: "2026-01-03T00:00:00Z", subagentFrom: child.id)
        let other = makeThread(id: "other", updatedAt: "2026-01-02T00:00:00Z")
        XCTAssertEqual(inboxFamilies([other, parent, child, nested]).map(\.id), ["parent", "other"])
        XCTAssertEqual(inboxFamilies([parent, child, other]).map(\.id), ["other", "parent"])
    }

    func testSubsessionTreePrioritizesAttentionThenRunningAcrossGenerations() throws {
        let parent = makeThread(id: "parent")
        let child = makeThread(id: "child", status: .running, subagentFrom: parent.id)
        let nested = makeThread(id: "nested", status: .waitingPermission, subagentFrom: child.id)
        let family = try XCTUnwrap(sidebarThreadFamilies([nested, child, parent]).first)
        XCTAssertEqual(family.allThreads.map(\.id), ["parent", "child", "nested"])
        XCTAssertEqual(family.depths, ["child": 1, "nested": 2])
        XCTAssertEqual(InboxSection.section(for: family) { _ in false }, .attention)
        let running = try XCTUnwrap(sidebarThreadFamilies([child, parent]).first)
        XCTAssertEqual(InboxSection.section(for: running) { _ in false }, .running)
        XCTAssertEqual(sidebarThreadFamilies([nested]).first?.id, nested.id)
    }

    func testMatchesTitleProjectShortIDAndArchiveScope() {
        let active = makeThread(id: "thread-alpha", shortId: "a3", title: "Inbox \u{691c}\u{7d22}")
        let archived = makeThread(id: "thread-beta", shortId: "b7", title: "Earlier work", archivedAt: "2026-01-02T00:00:00Z")

        XCTAssertTrue(InboxFilter.matches(active, query: "\u{691c}\u{7d22}", projectID: "", scope: .active))
        XCTAssertTrue(InboxFilter.matches(active, query: "shiori", projectID: "", scope: .active))
        XCTAssertTrue(InboxFilter.matches(active, query: "shiori codex inbox", projectID: "", scope: .active))
        XCTAssertFalse(InboxFilter.matches(active, query: "#alpha", projectID: "", scope: .active))
        XCTAssertTrue(InboxFilter.matches(active, query: "#A3", projectID: "", scope: .active))
        XCTAssertFalse(InboxFilter.matches(active, query: "#b7", projectID: "", scope: .active))
        XCTAssertFalse(InboxFilter.matches(active, query: "", projectID: "", scope: .archived))

        XCTAssertFalse(InboxFilter.matches(archived, query: "", projectID: "", scope: .active))
        XCTAssertTrue(InboxFilter.matches(archived, query: "#b7", projectID: "", scope: .archived))
    }

    func testRunningSummaryPrefersRunningToolAndFallsBackToThinking() {
        let tool = AgentEventItem(
            type: "tool",
            name: "exec_command",
            input: .object(["command": .string("swift test")]),
            status: "running"
        )
        let runningToolThread = makeThread(id: "t1", status: .running, runningTools: [tool])
        XCTAssertEqual(InboxFilter.runningSummary(for: runningToolThread), "swift test")

        let thinkingThread = makeThread(id: "t2", status: .running, thinkingSince: "2026-01-01T00:00:00Z")
        XCTAssertEqual(InboxFilter.runningSummary(for: thinkingThread), "Thinking…")
    }

    func testConfirmedErrorMovesToRecentWithoutDismissingPermissions() {
        XCTAssertEqual(InboxSection(status: .error, errorConfirmed: false), .attention)
        XCTAssertEqual(InboxSection(status: .error, errorConfirmed: true), .recent)
        XCTAssertEqual(InboxSection(status: .waitingPermission, errorConfirmed: true), .attention)
        XCTAssertEqual(InboxSection(status: .needsPermission, errorConfirmed: true), .attention)
    }

    func testRelatedThreadLinksResolveParentAndChildren() {
        let parent = makeThread(id: "parent-1", shortId: "p1", title: "Parent task", status: .running)
        let child = makeThread(id: "child-1", shortId: "c1", title: "Child task", status: .idle)
        let handoff = makeThread(id: "handoff-1", shortId: "h1", title: "Handoff target", archivedAt: "2026-01-02T00:00:00Z")
        let current = makeThread(
            id: "cur-1",
            shortId: "x1",
            title: "Current",
            handoffTo: [handoff.id],
            subagentFrom: parent.id,
            subagentTo: [SubagentLink(threadId: child.id, parentTurnId: "turn-1")]
        )

        let links = RelatedThreadLink.links(for: current, in: [parent, child, handoff, current])
        XCTAssertEqual(links.map(\.kind), [.subagentParent, .subagentChild, .handoffChild])
        XCTAssertEqual(links.map(\.threadID), ["parent-1", "child-1", "handoff-1"])
        XCTAssertEqual(links[0].title, "Parent task")
        XCTAssertTrue(links[2].isArchived)
    }

    func testSharedParentRequiresBothIDsAndCanDisappear() throws {
        let parentRef = ThreadRef(machineId: "mac", threadId: "parent")
        let childRef = ThreadRef(machineId: "peer", threadId: "child")
        var child = makeThread(id: childRef.threadId)
        child.ref = childRef
        child.parentHandoff = HandoffLink(handoffId: "h", parent: parentRef, child: childRef)
        XCTAssertEqual(InboxFilter.relationSummary(for: child), "From a handoff")
        func source(_ threads: [ThreadItem]) throws -> RelatedThreadLink {
            try XCTUnwrap(RelatedThreadLink.links(for: child, in: threads).first)
        }

        let pending = try source([child])
        XCTAssertEqual(pending.ref, parentRef)
        XCTAssertEqual(pending.title, "Unresolved")
        XCTAssertFalse(pending.canOpen)
        var parent = makeThread(id: parentRef.threadId, title: "Source")
        XCTAssertEqual(try source([parent]), pending)
        parent.ref = ThreadRef(machineId: "other", threadId: parent.id)
        XCTAssertEqual(try source([parent]), pending)
        let collision = parent
        parent.ref = ThreadRef(machineId: "mac", threadId: "different")
        XCTAssertEqual(try source([parent]), pending)
        parent.ref = parentRef
        XCTAssertFalse(try source([collision, parent]).canOpen)
        XCTAssertTrue(try source([parent]).canOpen)
        XCTAssertEqual(try source([parent]).title, "Source")
        XCTAssertEqual(try source([child]), pending)
    }

    func testSharedChildrenCoexistWithLocalHandoffs() {
        var parent = makeThread(id: "p", handoffTo: ["local"])
        let ref = ThreadRef(machineId: "mac", threadId: parent.id)
        parent.ref = ref
        let children = ["one", "two"].map { ThreadRef(machineId: "peer", threadId: $0) }
        parent.childHandoffs = children.map { HandoffLink(handoffId: $0.threadId, parent: ref, child: $0) }
        var arrived = makeThread(id: "two")
        arrived.ref = children[1]
        let links = RelatedThreadLink.links(for: parent, in: [parent, arrived])
        XCTAssertEqual(links.map(\.threadID), ["local", "one", "two"])
        XCTAssertEqual(links.compactMap(\.ref), children)
        XCTAssertEqual(links.map(\.canOpen), [true, false, true])
        XCTAssertEqual(InboxFilter.relationSummary(for: parent), "Handoffs: 3")
    }
}
