import Foundation
import ShioriCore

struct ReviewLine: Identifiable, Equatable, Sendable {
    let id: Int
    let old: Int?
    let new: Int?
    let text: String

    var isAddition: Bool { old == nil && new != nil }
    var isDeletion: Bool { old != nil && new == nil }

    static func patch(_ patch: String) -> [ReviewLine] {
        var old = 0, new = 0
        var inHunk = false
        var rows: [ReviewLine] = []
        for bytes in patch.utf8.split(separator: 10) {
            let line = String(decoding: bytes.last == 13 ? bytes.dropLast() : bytes, as: UTF8.self)
            if line.hasPrefix("diff --git ") {
                inHunk = false
                continue
            }
            if let match = line.firstMatch(of: /^@@ -([0-9]+)(?:,[0-9]+)? \+([0-9]+)(?:,[0-9]+)? @@/),
               let left = Int(match.1), let right = Int(match.2) {
                old = left
                new = right
                inHunk = true
            } else if inHunk, let prefix = line.first, " +-".contains(prefix) {
                rows.append(Self(id: rows.count, old: prefix == "+" ? nil : old,
                                 new: prefix == "-" ? nil : new, text: String(line.dropFirst())))
                if prefix != "+" { old += 1 }
                if prefix != "-" { new += 1 }
                continue
            } else if !inHunk && ["index ", "--- ", "+++ "].contains(where: { line.hasPrefix($0) }) {
                continue
            }
            rows.append(Self(id: rows.count, old: nil, new: nil, text: String(line)))
        }
        return rows
    }
}

struct ReviewComment: Identifiable, Equatable {
    let id = UUID()
    let path: String
    var start: Int?
    var end: Int?
    let deleted: Bool
    var body = ""

    var location: String {
        guard let start else { return path }
        let range = end.map { $0 == start ? "" : "-\($0)" } ?? ""
        return "\(path):\(start)\(range)" + (deleted ? " (removed)" : "")
    }
}

struct ReviewDraft {
    var comments: [ReviewComment] = []

    subscript(commentID id: UUID) -> String {
        get { comments.first { $0.id == id }?.body ?? "" }
        set {
            guard let index = comments.firstIndex(where: { $0.id == id }) else { return }
            comments[index].body = newValue
        }
    }

    var feedback: String {
        let notes = comments.compactMap { comment -> String? in
            let body = comment.body.trimmingCharacters(in: .whitespacesAndNewlines)
            return body.isEmpty ? nil : "- \(comment.location): \(body)"
        }
        let text = notes.joined(separator: "\n\n")
        return text.isEmpty ? "" : "Review feedback:\n\n" + text
    }
}

struct ReviewChanges: Sendable {
    let root: String
    let revisions: [String]
    let paths: [String]
    let untracked: Set<String>

    enum Failure: Error { case unavailable, tooLarge }

    struct Branches: Sendable {
        let refs: [String]
        let defaultBase: String

        static func label(_ ref: String) -> String {
            for prefix in ["refs/heads/", "refs/remotes/"] where ref.hasPrefix(prefix) {
                return String(ref.dropFirst(prefix.count))
            }
            return ref
        }
    }

    static func branches(cwd: String) throws -> Branches {
        guard !cwd.isEmpty else { throw Failure.unavailable }
        let output = try git(cwd, ["for-each-ref", "--format=%(refname)", "refs/heads", "refs/remotes"])
        let refs = output.split(separator: "\n").map(String.init)
        let upstream = try? git(cwd, ["symbolic-ref", "refs/remotes/origin/HEAD"])
        let candidates = [upstream.map { String($0.dropLast()) } ?? "", "refs/remotes/origin/main", "refs/heads/main",
                          "refs/remotes/origin/master", "refs/heads/master"]
        return Branches(refs: refs, defaultBase: candidates.first(where: refs.contains) ?? refs.first ?? "HEAD")
    }

    static func load(cwd: String, base: String? = nil, target: String? = nil) throws -> Self {
        guard !cwd.isEmpty else { throw Failure.unavailable }
        let root = try git(cwd, ["rev-parse", "--show-toplevel"]).dropLast()
        guard !root.isEmpty else { throw Failure.unavailable }
        let directory = String(root)
        var revisions = ["HEAD"]
        if let base {
            let tip = try git(directory, ["rev-parse", "--verify", (target ?? "HEAD") + "^{commit}"]).dropLast()
            let ancestor = try git(directory, ["merge-base", base, String(tip)]).dropLast()
            revisions = [String(ancestor)]
            if target != nil { revisions.append(String(tip)) }
        }
        let tracked = try git(directory, diff + ["--name-only", "-z"] + revisions + ["--"])
        let others = target == nil ? try git(directory, ["ls-files", "--others", "--exclude-standard", "-z"]) : ""
        let extra = Set(others.split(separator: "\0").map(String.init))
        let paths = Set(tracked.split(separator: "\0").map(String.init)).union(extra).sorted()
        return Self(root: directory, revisions: revisions, paths: paths, untracked: extra)
    }

    func lines(for path: String) throws -> [ReviewLine] {
        let isNew = untracked.contains(path)
        let arguments = isNew ? ["--no-index", "--", "/dev/null", path] : revisions + ["--", path]
        return ReviewLine.patch(try Self.git(root, Self.diff + arguments, noIndex: isNew))
    }

    private static let diff = ["diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--unified=3"]

    private static func git(_ cwd: String, _ args: [String], noIndex: Bool = false) throws -> String {
        let task = Process()
        task.executableURL = URL(fileURLWithPath: "/usr/bin/git")
        task.arguments = ["--literal-pathspecs", "-C", cwd] + args
        let pipe = Pipe()
        task.standardOutput = pipe
        task.standardError = FileHandle.nullDevice
        task.standardInput = FileHandle.nullDevice
        try task.run()
        let reader = pipe.fileHandleForReading
        defer { try? reader.close() }
        var data = Data()
        while let chunk = try reader.read(upToCount: 65536), !chunk.isEmpty {
            data.append(chunk)
            guard data.count <= defaultPreviewMaxTextBytes else { throw Failure.tooLarge }
        }
        task.waitUntilExit()
        guard task.terminationStatus == 0 || (noIndex && task.terminationStatus == 1) else {
            throw Failure.unavailable
        }
        return String(decoding: data, as: UTF8.self)
    }
}

extension ReviewLine {
    static func source(_ target: FilePreviewTarget) throws -> [Self] {
        guard case .text = classifyFileForPreview(target.url) else { throw ReviewChanges.Failure.unavailable }
        let loaded = try loadPreviewText(from: target.url).get()
        guard !loaded.isTruncated else { throw ReviewChanges.Failure.tooLarge }
        return loaded.text.split(omittingEmptySubsequences: false, whereSeparator: { $0.isNewline })
            .enumerated().map { index, line in
                Self(id: index, old: index + 1, new: index + 1, text: String(line))
            }
    }
}

struct ReviewTarget: Hashable {
    let sessionID: String
    let cwd: String
}

extension AppStore {
    var reviewTarget: ReviewTarget? {
        guard let thread = selectedThread, thread.id == selectedThreadId, !thread.readOnly, remoteDraft == nil else { return nil }
        let cwd = thread.canChooseDraftMachine ? draftCwd.trimmingCharacters(in: .whitespacesAndNewlines) : thread.cwd
        return ReviewTarget(sessionID: thread.id, cwd: cwd)
    }

    func appendReview(_ feedback: String, to target: ReviewTarget) -> Bool {
        guard reviewTarget == target, canTypePrompt, !feedback.isEmpty else { return false }
        draftPrompt += (draftPrompt.isEmpty ? "" : "\n\n") + feedback
        scheduleDraftSave()
        focusPromptTrigger += 1
        return true
    }
}
