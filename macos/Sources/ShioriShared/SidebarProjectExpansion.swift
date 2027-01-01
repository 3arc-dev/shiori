import Foundation

/// Controls which project groups in the sidebar are expanded.
/// Absence from `expandedIds` means collapsed, which is the default.
public struct SidebarProjectExpansion: Equatable, Sendable {
    public static let defaultsKey = "sidebarExpandedGroupIds"

    /// Groups the user has explicitly expanded. Persisted across launches.
    public var expandedIds: Set<String>
    /// Showing all sessions is independent of whether the project is open.
    private var fullListIds: Set<String> = []
    /// Groups the user collapsed while the selected thread was inside them.
    /// Cleared when the selection moves back into the group, so the thread becomes reachable again.
    public var suppressedAutoExpandIds: Set<String>

    public init(expandedIds: Set<String> = [], suppressedAutoExpandIds: Set<String> = []) {
        self.expandedIds = expandedIds
        self.suppressedAutoExpandIds = suppressedAutoExpandIds
    }

    public static func load(from defaults: UserDefaults = .standard) -> SidebarProjectExpansion {
        SidebarProjectExpansion(expandedIds: Set(defaults.stringArray(forKey: defaultsKey) ?? []))
    }

    public func save(to defaults: UserDefaults = .standard) {
        defaults.set(Array(expandedIds).sorted(), forKey: Self.defaultsKey)
    }

    public mutating func toggleFullList(_ groupId: String) {
        fullListIds.formSymmetricDifference([groupId])
    }

    public func showsAll(_ groupId: String, isSearching: Bool) -> Bool {
        isSearching || fullListIds.contains(groupId)
    }

    public func rows(
        for groupId: String, families: [SidebarThreadFamily], preview: [SidebarThreadFamily], isSearching: Bool
    ) -> [SidebarThreadFamily] {
        showsAll(groupId, isSearching: isSearching) ? families : preview
    }

    public func isExpanded(groupId: String, selectedGroupId: String?, isSearching: Bool) -> Bool {
        if isSearching { return true }
        return expandedIds.contains(groupId)
    }

    public mutating func toggle(groupId: String, selectedGroupId: String?) {
        if expandedIds.contains(groupId) {
            expandedIds.remove(groupId)
        } else {
            expandedIds.insert(groupId)
        }
    }

    /// Kept for compatibility; selection changes do not auto-expand collapsed projects.
    public mutating func revealGroupForSelection(_ groupId: String?) {
        _ = groupId
    }
}

/// Controls which project groups in the sidebar are pinned to the top.
/// Preserves the order in which groups were pinned and persists across launches.
public struct SidebarProjectPinning: Equatable, Sendable {
    public static let defaultsKey = "shiori.pinnedProjectIds.v1"

    /// Pinned group IDs (normalized directory paths), ordered from top to bottom.
    public var pinnedIds: [String]

    public init(pinnedIds: [String] = []) {
        var seen: Set<String> = []
        var unique: [String] = []
        for raw in pinnedIds {
            let norm = normalizeDirectoryPath(raw)
            guard !norm.isEmpty, seen.insert(norm).inserted else { continue }
            unique.append(norm)
        }
        self.pinnedIds = unique
    }

    public static func load(from defaults: UserDefaults = .standard) -> SidebarProjectPinning {
        SidebarProjectPinning(pinnedIds: defaults.stringArray(forKey: defaultsKey) ?? [])
    }

    public func save(to defaults: UserDefaults = .standard) {
        defaults.set(pinnedIds, forKey: Self.defaultsKey)
    }

    public func isPinned(groupId: String) -> Bool {
        let norm = normalizeDirectoryPath(groupId)
        guard !norm.isEmpty else { return false }
        return pinnedIds.contains(norm)
    }

    public mutating func toggle(groupId: String) {
        let norm = normalizeDirectoryPath(groupId)
        guard !norm.isEmpty else { return }
        if let index = pinnedIds.firstIndex(of: norm) {
            pinnedIds.remove(at: index)
        } else {
            pinnedIds.append(norm)
        }
    }

    @discardableResult
    public mutating func move(_ groupId: String, onto targetId: String) -> Bool {
        let sourceId = normalizeDirectoryPath(groupId)
        let destinationId = normalizeDirectoryPath(targetId)
        guard sourceId != destinationId,
              let source = pinnedIds.firstIndex(of: sourceId),
              let target = pinnedIds.firstIndex(of: destinationId) else { return false }
        pinnedIds.remove(at: source)
        pinnedIds.insert(sourceId, at: target)
        return true
    }

    /// Keep a project's pinned state and order when its working directory changes.
    public mutating func migrate(from oldGroupId: String, to newGroupId: String) {
        let oldNorm = normalizeDirectoryPath(oldGroupId)
        let newNorm = normalizeDirectoryPath(newGroupId)
        guard !oldNorm.isEmpty, !newNorm.isEmpty, oldNorm != newNorm else { return }
        guard let oldIndex = pinnedIds.firstIndex(of: oldNorm) else { return }
        if pinnedIds.contains(newNorm) {
            pinnedIds.remove(at: oldIndex)
        } else {
            pinnedIds[oldIndex] = newNorm
        }
    }

    /// List pinned projects in pin order, followed by unpinned projects in their original order.
    public func ordered<T>(_ groups: [T], id: (T) -> String) -> [T] {
        guard !pinnedIds.isEmpty else { return groups }
        var rank: [String: Int] = [:]
        for (index, pinnedId) in pinnedIds.enumerated() {
            rank[pinnedId] = index
        }
        var pinned: [(rank: Int, order: Int, item: T)] = []
        var unpinned: [T] = []
        for (order, group) in groups.enumerated() {
            let norm = normalizeDirectoryPath(id(group))
            if let r = rank[norm] {
                pinned.append((r, order, group))
            } else {
                unpinned.append(group)
            }
        }
        pinned.sort { lhs, rhs in
            if lhs.rank != rhs.rank { return lhs.rank < rhs.rank }
            return lhs.order < rhs.order
        }
        return pinned.map(\.item) + unpinned
    }
}

public func sidebarWaitingPermissionCount(in threads: [ThreadItem]) -> Int {
    threads.filter { $0.status == .waitingPermission }.count
}

public func sidebarRunningCount(in threads: [ThreadItem]) -> Int {
    threads.filter { $0.status == .running }.count
}

/// Keep the selection and items that need a decision visible in the compact list.
public func sidebarPreviewThreads(_ threads: [ThreadItem], selectedId: String?) -> [ThreadItem] {
    let recentIds = Set(threads.prefix(2).map(\.id))
    return threads.filter { recentIds.contains($0.id) || $0.id == selectedId || ($0.status == .waitingPermission || $0.status == .needsPermission) }
}

public struct SidebarThreadFamily: Identifiable, Equatable, Sendable {
    public let thread: ThreadItem
    public let children: [ThreadItem]
    public let depths: [String: Int]
    public var id: String { thread.id }
    public var allThreads: [ThreadItem] { [thread] + children }
}

public final class SessionQuery {
    private let ownerPrefix: String?
    public let idPrefix: String?
    private let terms: [String]
    private let projectNames: [String: String]
    private let projectNamesByID: [String: String]
    private var directories: [String: (name: String?, lastComponent: String)] = [:]

    public init(_ query: String, projects: [ProjectItem] = []) {
        let text = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let ref = qualifiedSessionRef(text, allowEmptyID: true)
        ownerPrefix = ref?.prefix
        idPrefix = ref?.id.lowercased() ?? (text.hasPrefix("#") ? text.dropFirst(text.hasPrefix("#:") ? 2 : 1).trimmingCharacters(in: .whitespaces).lowercased() : nil)
        terms = text.split(whereSeparator: \.isWhitespace).map(String.init)
        projectNamesByID = Dictionary(projects.map { ($0.id, $0.name) }, uniquingKeysWith: { first, _ in first })
        projectNames = Dictionary(
            projects.map { (normalizeDirectoryPath($0.cwd), $0.name) }, uniquingKeysWith: { first, _ in first }
        )
    }

    public func projectName(for thread: ThreadItem) -> String {
        if let id = thread.project?.id, let name = projectNamesByID[id] { return name }
        let cwd = thread.cwd
        if let directory = directories[cwd] {
            return directory.name ?? thread.project?.name ?? directory.lastComponent
        }
        let directory = (name: projectNames[thread.normalizedCwd], lastComponent: URL(fileURLWithPath: cwd).lastPathComponent)
        directories[cwd] = directory
        return directory.name ?? thread.project?.name ?? directory.lastComponent
    }

    public func matches(_ thread: ThreadItem) -> Bool {
        if let ownerPrefix, !ownerPrefix.isEmpty, ownerPrefix != thread.ownerPrefix { return false }
        if let idPrefix {
            return !idPrefix.isEmpty && (thread.id.lowercased().hasPrefix(idPrefix)
                || thread.displayShortId.lowercased().hasPrefix(idPrefix))
        }
        guard !terms.isEmpty else { return true }
        let fields = [thread.title, projectName(for: thread), thread.provider.rawValue, thread.provider.displayName, thread.cwd]
        return terms.allSatisfy { term in fields.contains { $0.localizedCaseInsensitiveContains(term) } }
    }
}

/// Build within one list (active or archived), so a child with an absent parent stays reachable.
public func sidebarThreadFamilies(_ threads: [ThreadItem], query: String = "", projects: [ProjectItem] = []) -> [SidebarThreadFamily] {
    let ids = Set(threads.map(\.id))
    let childrenByParent = Dictionary(grouping: threads.filter {
        $0.sidebarParentId != nil && $0.sidebarParentId != $0.id
    }, by: { $0.sidebarParentId! })
    let matches = SessionQuery(query, projects: query.isEmpty ? [] : projects).matches
    return threads.compactMap { thread in
        if let parentId = thread.sidebarParentId, parentId != thread.id, ids.contains(parentId) { return nil }
        var depths: [String: Int] = [:]
        func descendants(of parent: ThreadItem, depth: Int, showAll: Bool) -> [ThreadItem] {
            guard let children = childrenByParent[parent.id] else { return [] }
            let byId = Dictionary(uniqueKeysWithValues: children.map { ($0.id, $0) })
            let orderedIds = parent.subagentTo?.map(\.threadId) ?? []
            let ordered = orderedIds.compactMap { byId[$0] } + children.filter { !orderedIds.contains($0.id) }
            return ordered.flatMap { child -> [ThreadItem] in
                let include = showAll || matches(child)
                let nested = descendants(of: child, depth: depth + 1, showAll: include)
                guard include || !nested.isEmpty else { return [] }
                depths[child.id] = depth
                return [child] + nested
            }
        }
        let matched = matches(thread)
        let visibleChildren = descendants(of: thread, depth: 1, showAll: matched)
        guard matched || !visibleChildren.isEmpty else { return nil }
        return SidebarThreadFamily(thread: thread, children: visibleChildren, depths: depths)
    }
}

/// The compact limit counts roots; selection, unread replies, and approvals keep their family in view.
public func sidebarPreviewFamilies(
    _ families: [SidebarThreadFamily], selectedId: String?, pinnedIds: Set<String> = [], unreadIds: Set<String> = []
) -> [SidebarThreadFamily] {
    let recentIds = Set(families.lazy.filter { !pinnedIds.contains($0.id) }.prefix(2).map(\.id))
    return families.filter { family in
        pinnedIds.contains(family.id) || recentIds.contains(family.id)
            || family.allThreads.contains {
                $0.id == selectedId || unreadIds.contains($0.id)
                    || $0.status == .waitingPermission || $0.status == .needsPermission
            }
    }
}

public func sidebarGroupId(containingThreadId threadId: String?, in groups: [(id: String, threadIds: [String])]) -> String? {
    guard let threadId else { return nil }
    return groups.first { $0.threadIds.contains(threadId) }?.id
}

/// Leading inset that visually nests session rows under their project header.
public let sidebarSessionRowLeadingPadding: CGFloat = 16

/// Returns the SF Symbol name for the project row's pin/unpin button, or `nil` when hidden.
public func sidebarProjectPinButtonIcon(isPinned: Bool, isHovered: Bool) -> String? {
    if isPinned {
        return isHovered ? "pin.slash" : "pin.fill"
    }
    return isHovered ? "pin" : nil
}
