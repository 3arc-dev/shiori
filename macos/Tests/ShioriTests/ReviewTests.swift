import Foundation
@testable import ShioriApp
import ShioriCore
import XCTest

final class ReviewTests: XCTestCase {
    func testPatchTracksBothSidesAcrossHunksAndCRLF() {
        let lines = ReviewLine.patch("diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -2,2 +2,3 @@\n same\r\n--- x\r\n+++ x\r\n+more\r\n@@ -10 +11 @@\n-old\n+new\n\\ No newline at end of file\n")
        XCTAssertEqual(lines.map(\.old), [nil, 2, 3, nil, nil, nil, 10, nil, nil])
        XCTAssertEqual(lines.map(\.new), [nil, 2, nil, 3, 4, nil, nil, 11, nil])
        XCTAssertEqual(lines[2].text, "-- x")
        XCTAssertEqual(lines[3].text, "++ x")
    }

    func testFeedbackIncludesRangeFileAndOldSideAndSkipsBlankNotes() {
        var draft = ReviewDraft()
        draft.comments.append(ReviewComment(path: "skip", start: nil, end: nil, deleted: false, body: " \n"))
        XCTAssertTrue(draft.feedback.isEmpty)
        draft.comments += [
            ReviewComment(path: "one", start: 2, end: 5, deleted: false, body: "Range"),
            ReviewComment(path: "one", start: 2, end: 2, deleted: true, body: "Deletion"),
            ReviewComment(path: "two", start: nil, end: nil, deleted: false, body: "File"),
        ]
        XCTAssertEqual(draft.feedback, "Review feedback:\n\n- one:2-5: Range\n\n- one:2 (removed): Deletion\n\n- two: File")
    }

    func testCommentEditsFollowIDsAfterDeletion() {
        let first = ReviewComment(path: "one", start: 1, end: 1, deleted: false)
        let second = ReviewComment(path: "two", start: 2, end: 2, deleted: false)
        var draft = ReviewDraft(comments: [first, second])
        draft.comments.removeFirst()
        draft[commentID: second.id] = "Still editing"
        draft[commentID: first.id] = "Late write"
        XCTAssertEqual(draft[commentID: first.id], "")
        XCTAssertEqual(draft.comments.map(\.body), ["Still editing"])
    }

    @MainActor
    func testFeedbackAppendsOnlyToTheReviewedSessionAndDirectory() throws {
        let store = AppStore(defaults: UserDefaults(suiteName: UUID().uuidString)!)
        defer { store.shutdown() }
        let thread = ThreadItem(id: "current", title: "Example", provider: .codex, cwd: "/tmp",
                                createdAt: "", updatedAt: "", status: .draft)
        store.selectedThread = thread
        store.selectedThreadId = thread.id
        store.draftPrompt = "Existing draft"
        store.draftCwd = thread.cwd
        let initial = try XCTUnwrap(store.reviewTarget)
        store.draftCwd = "/tmp/other"
        let updated = try XCTUnwrap(store.reviewTarget)
        XCTAssertEqual(updated.cwd, "/tmp/other")
        XCTAssertFalse(store.appendReview("Wrong session", to: ReviewTarget(sessionID: "previous", cwd: updated.cwd)))
        XCTAssertFalse(store.appendReview("Wrong directory", to: initial))
        XCTAssertTrue(store.appendReview("Feedback", to: updated))
        XCTAssertEqual(store.draftPrompt, "Existing draft\n\nFeedback")
        XCTAssertFalse(store.isSending)
    }

    func testWorkingTreeAndBranchFromSubdirectory() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        let sub = root.appendingPathComponent("src")
        try FileManager.default.createDirectory(at: sub, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }
        func git(_ arguments: String...) throws {
            let process = Process()
            process.executableURL = URL(fileURLWithPath: "/usr/bin/git")
            process.arguments = ["-C", root.path, "-c", "user.name=Test", "-c", "user.email=test@example.org",
                                 "-c", "commit.gpgSign=false", "-c", "core.hooksPath=/dev/null"] + arguments
            process.standardOutput = FileHandle.nullDevice
            try process.run()
            process.waitUntilExit()
            XCTAssertEqual(process.terminationStatus, 0)
        }
        try git("init", "-b", "main")
        let source = sub.appendingPathComponent("item [1].txt")
        try "one\n".write(to: source, atomically: true, encoding: .utf8)
        try git("add", ".")
        try git("commit", "-m", "base")
        try git("switch", "-c", "topic")
        try "two\n".write(to: source, atomically: true, encoding: .utf8)
        try git("commit", "-am", "topic")
        try "new\n".write(to: root.appendingPathComponent("new file"), atomically: true, encoding: .utf8)
        let working = try ReviewChanges.load(cwd: sub.path)
        XCTAssertEqual(working.paths, ["new file"])
        XCTAssertEqual(try working.lines(for: "new file").filter(\.isAddition).map(\.text), ["new"])
        let branches = try ReviewChanges.branches(cwd: sub.path)
        XCTAssertEqual(branches.defaultBase, "refs/heads/main")
        XCTAssertTrue(branches.refs.contains("refs/heads/topic"))
        let branch = try ReviewChanges.load(cwd: sub.path, base: branches.defaultBase)
        XCTAssertEqual(branch.paths, ["new file", "src/item [1].txt"])
        XCTAssertEqual(try branch.lines(for: "src/item [1].txt").filter(\.isDeletion).map(\.text), ["one"])
        try git("switch", "main")
        let comparison = try ReviewChanges.load(cwd: sub.path, base: branches.defaultBase, target: "refs/heads/topic")
        XCTAssertEqual(comparison.paths, ["src/item [1].txt"])
        XCTAssertEqual(try comparison.lines(for: comparison.paths[0]).filter(\.isAddition).map(\.text), ["two"])
        let reverse = try ReviewChanges.load(cwd: sub.path, base: "refs/heads/topic", target: branches.defaultBase)
        XCTAssertTrue(reverse.paths.isEmpty)
    }
}
