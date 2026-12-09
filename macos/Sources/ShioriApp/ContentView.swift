import ShioriCore
import AppKit
import SwiftUI
import UniformTypeIdentifiers

@MainActor
final class DisclosureTestDriver {
    var handlers: [String: (toggle: () -> Void, isExpanded: () -> Bool)] = [:]

    func register(key: String, toggle: @escaping () -> Void, isExpanded: @escaping () -> Bool) {
        handlers[key] = (toggle, isExpanded)
    }

    func toggle(_ key: String) -> Bool {
        guard let handler = handlers[key] else { return false }
        handler.toggle()
        return true
    }

    func isExpanded(_ key: String) -> Bool? {
        handlers[key]?.isExpanded()
    }
}

private struct DisclosureTestDriverKey: EnvironmentKey {
    static let defaultValue: DisclosureTestDriver? = nil
}

extension EnvironmentValues {
    var disclosureTestDriver: DisclosureTestDriver? {
        get { self[DisclosureTestDriverKey.self] }
        set { self[DisclosureTestDriverKey.self] = newValue }
    }
}

private struct ConversationScrollMetrics: Equatable {
    let distanceFromBottom: Int
    let scrollOffset: Int
    let tailHeight: Int
    let latestTurnID: String?

    var isAtBottom: Bool { distanceFromBottom <= 8 }
}

@MainActor
private final class ScrollToBottomCoalescer {
    private var pendingScroll: DispatchWorkItem?
    private var lastMetrics: ConversationScrollMetrics?

    func reset() {
        pendingScroll?.cancel()
        pendingScroll = nil
        lastMetrics = nil
    }

    func updateMetrics(_ metrics: ConversationScrollMetrics) -> Bool {
        let previous = lastMetrics
        lastMetrics = metrics
        guard let previous else { return false }
        return previous.isAtBottom
            && !metrics.isAtBottom
            && metrics.scrollOffset >= previous.scrollOffset
            && (metrics.tailHeight > previous.tailHeight || metrics.latestTurnID != previous.latestTurnID)
    }

    func schedule(proxy: ScrollViewProxy, targetID: String, following: Bool = false) {
        guard pendingScroll == nil else { return }
        let offset = following ? lastMetrics?.scrollOffset : nil
        let work = DispatchWorkItem { [weak self] in
            guard let self else { return }
            self.pendingScroll = nil
            if let offset, let metrics = self.lastMetrics,
               metrics.scrollOffset < offset || metrics.isAtBottom {
                return
            }
            proxy.scrollTo(targetID, anchor: .bottom)
        }
        pendingScroll = work
        DispatchQueue.main.async(execute: work)
    }
}

private struct ProjectSheetTarget: Identifiable {
    let id = UUID()
    let existing: ProjectItem?
    let initialCwd: String
}

private struct HandoffSheetTarget: Identifiable {
    let id = UUID()
    let parent: ThreadItem
    let preferredMode: HandoffMode?
}

private struct RenameThreadSheetTarget: Identifiable {
    let id = UUID()
    let thread: ThreadItem
}

private struct PinnedThreadRowBounds: Equatable {
    let groupId: String
    let frame: CGRect
}

private struct PinnedThreadRowBoundsKey: PreferenceKey {
    static let defaultValue: [String: PinnedThreadRowBounds] = [:]

    static func reduce(value: inout [String: PinnedThreadRowBounds], nextValue: () -> [String: PinnedThreadRowBounds]) {
        value.merge(nextValue(), uniquingKeysWith: { _, new in new })
    }
}

struct ContentView: View {
    private enum KeyboardPanel { case shortcuts, search }

    @Bindable var store: AppStore
    @Environment(\.appearsActive) private var appearsActive
    @AppStorage(SessionShortcut.prefixSetting) private var shortcutPrefix = SessionShortcut.defaultPrefix
    @State private var keyboardPanel: KeyboardPanel?
    @State private var keyboardPanelFocus: NSResponder?
    @State private var showQuota = false
    @State private var showCoreStatus = false
    @State private var showManualResumePopover = false
    @State private var projectSheet: ProjectSheetTarget?
    @State private var hoveredProjectGroupId: String?
    @Namespace private var sidebarThreadDragSpace
    @State private var pinnedThreadRowBounds: [String: PinnedThreadRowBounds] = [:]
    @GestureState private var pinnedThreadDropTargetId: String?
    @State private var isRenameButtonHovered = false
    @State private var copiedHeaderShortId: String?
    @State private var sidebarVisibility: NavigationSplitViewVisibility = .automatic
    @FocusState private var isSearchFocused: Bool
    @FocusState private var isSidebarSessionListFocused: Bool
    @State private var lastSearchFocusTrigger = 0
    @State private var expandedThreadGroupIds: Set<String> = []
    @State private var handoffSheet: HandoffSheetTarget?
    @State private var renameSheet: RenameThreadSheetTarget?
    @State private var showArchivedSection = false
    @State private var previewedFile: FilePreviewTarget?
    @State private var previewPaneWidth: CGFloat?
    @State private var isCompactForFilePreview = false
    @State private var isAtConversationBottom = true
    @State private var scrollCoalescer = ScrollToBottomCoalescer()
    @State private var promptCursorUTF16: Int = 0
    @State private var pendingPromptCursorUTF16: Int? = nil
    @State private var promptHistory: (threadID: String, index: Int, text: String, draftCursor: Int)?
    @State private var skillCompletionIndex: Int = 0
    @State private var dismissedSkillRange: NSRange? = nil

    var body: some View {
        Group {
            if let fatal = store.fatalError {
                VStack(spacing: 16) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .font(.system(size: 40))
                        .foregroundStyle(.red)
                    Text("shiori でエラーが発生しました")
                        .shioriFont(.title2, weight: .bold)
                    ScrollView {
                        Text(fatal)
                            .shioriFont(.body, design: .monospaced)
                            .textSelection(.enabled)
                            .frame(maxWidth: 640, alignment: .leading)
                    }
                    .frame(maxHeight: 240)
                    Button("再起動を試す") {
                        store.retryBoot()
                    }
                    .buttonStyle(.borderedProminent)
                }
                .padding(32)
            } else if store.isBooting {
                VStack(spacing: 12) {
                    ProgressView()
                    Text("shiori を起動しています…")
                        .foregroundStyle(.secondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                NavigationSplitView(columnVisibility: Binding(
                    get: { previewedFile != nil && isCompactForFilePreview ? .detailOnly : sidebarVisibility },
                    set: { if previewedFile == nil || !isCompactForFilePreview { sidebarVisibility = $0 } }
                )) {
                    sidebarView
                } detail: {
                    detailWithFilePreview
                }
                .onGeometryChange(for: Bool.self) { $0.size.width < 1100 } action: { isCompactForFilePreview = $0 }
                .toolbarBackground(.hidden, for: .windowToolbar)
            }
        }
        .frame(minWidth: 820, minHeight: 560)
        .background {
            SessionShortcutMonitor(
                prefix: shortcutPrefix,
                enabled: keyboardPanel == nil && canRunSessionShortcuts,
                run: runSessionShortcut
            )
        }
        .disabled(showQuota || store.showsSettings || keyboardPanel == .search)
        .accessibilityHidden(showQuota || store.showsSettings || keyboardPanel == .search)
        .overlay {
            if store.showsSettings {
                SettingsView(store: store) { store.showsSettings = false }
            } else if showQuota {
                QuotaOverviewView(store: store) { showQuota = false }
            } else if keyboardPanel == .search {
                sessionSearchOverlay
            }
        }
        .task(id: store.isBooting) {
            guard !store.isBooting else { return }
            while !Task.isCancelled {
                await store.loadQuota()
                do {
                    try await Task.sleep(for: .seconds(300))
                } catch {
                    return
                }
            }
        }
        .alert(
            "エラー",
            isPresented: Binding(
                get: { store.alertMessage != nil },
                set: { if !$0 { store.alertMessage = nil } }
            )
        ) {
            Button("OK", role: .cancel) { store.alertMessage = nil }
        } message: {
            Text(store.alertMessage ?? "")
        }
        .confirmationDialog(
            confirmationTitle,
            isPresented: Binding(
                get: { store.pendingConfirmation != nil },
                set: { if !$0 { store.pendingConfirmation = nil } }
            ),
            titleVisibility: .visible
        ) {
            Button(confirmationButtonLabel, role: .destructive) {
                store.confirmPendingAction()
            }
            Button("キャンセル", role: .cancel) {
                store.pendingConfirmation = nil
            }
        } message: {
            Text(confirmationMessage)
        }
        .sheet(item: $projectSheet) { target in
            ProjectEditorSheet(store: store, existing: target.existing, initialCwd: target.initialCwd)
        }
        .sheet(item: $handoffSheet) { target in
            HandoffSheet(store: store, parent: target.parent, preferredMode: target.preferredMode)
        }
        .sheet(item: $renameSheet) { target in
            RenameThreadSheet(store: store, thread: target.thread)
        }
        .onChange(of: store.selectedThreadId) { _, newId in
            previewedFile = nil
            promptHistory = nil
            dismissedSkillRange = nil
            skillCompletionIndex = 0
            pendingPromptCursorUTF16 = nil
            if store.archivedThreads.contains(where: { $0.id == newId }) {
                showArchivedSection = true
            }
        }
        .onChange(of: store.searchFocusTrigger) {
            if keyboardPanel == .search { dismissKeyboardPanel(restoreFocus: false) }
            sidebarVisibility = .all
        }
        .onChange(of: store.showsSettings) {
            if store.showsSettings && keyboardPanel == .search { dismissKeyboardPanel(restoreFocus: false) }
        }
        .onChange(of: store.renameThreadTrigger) {
            if let current = store.selectedThread,
               current.id == store.selectedThreadId,
               !current.readOnly {
                renameSheet = RenameThreadSheetTarget(thread: current)
            }
        }
    }

    private var canRunSessionShortcuts: Bool {
        !store.isBooting && store.fatalError == nil && !store.showsSettings && !showQuota && !showCoreStatus
            && projectSheet == nil && handoffSheet == nil && renameSheet == nil
            && store.pendingConfirmation == nil && store.alertMessage == nil
    }

    private func canRun(_ shortcut: SessionShortcut) -> Bool {
        guard canRunSessionShortcuts else { return false }
        switch shortcut {
        case .search, .newProject: return true
        case .newSession: return !store.isSelectingThread && !store.isSending && store.currentSessionDirectory != nil
        case .back: return store.canVisitSession(older: true)
        case .forward: return store.canVisitSession(older: false)
        }
    }

    private func showKeyboardPanel(_ panel: KeyboardPanel) {
        if keyboardPanel == nil { keyboardPanelFocus = NSApp.keyWindow?.firstResponder }
        keyboardPanel = panel
    }

    private func dismissKeyboardPanel(restoreFocus: Bool) {
        let responder = keyboardPanelFocus
        keyboardPanel = nil
        keyboardPanelFocus = nil
        if restoreFocus, let view = responder as? NSView {
            DispatchQueue.main.async { [weak view] in
                guard let view, let window = view.window, window.isKeyWindow else { return }
                window.makeFirstResponder(view)
            }
        }
    }

    private var sessionSearchOverlay: some View {
        ZStack {
            Color.black.opacity(0.18)
                .ignoresSafeArea()
                .onTapGesture { dismissKeyboardPanel(restoreFocus: true) }
                .accessibilityHidden(true)

            SessionSearchView(threads: store.threads, projects: store.projects, onSelect: { id in
                guard store.threads.contains(where: { $0.id == id }) else { return }
                dismissKeyboardPanel(restoreFocus: false)
                store.selectThread(id)
            }, onCancel: {
                dismissKeyboardPanel(restoreFocus: true)
            })
            .padding(.horizontal, 24)
            .padding(.bottom, 56)
        }
    }

    private func runSessionShortcut(_ shortcut: SessionShortcut) {
        guard canRun(shortcut) else { return }
        if shortcut != .search { dismissKeyboardPanel(restoreFocus: false) }
        switch shortcut {
        case .search: showKeyboardPanel(.search)
        case .newSession:
            if let cwd = store.currentSessionDirectory {
                store.createNewDraft(inCwd: cwd, reuseExisting: false)
            }
        case .newProject: openProjectCreation()
        case .back: store.visitSession(older: true)
        case .forward: store.visitSession(older: false)
        }
    }

    private func openProjectCreation() {
        projectSheet = ProjectSheetTarget(
            existing: nil,
            initialCwd: store.currentSessionDirectory ?? FileManager.default.homeDirectoryForCurrentUser.path
        )
    }

    private var isSidebarSearching: Bool {
        !store.searchQuery.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private func selectedSidebarGroupId(for threadId: String? = nil) -> String? {
        let id = threadId ?? store.selectedThreadId
        return sidebarGroupId(
            containingThreadId: id,
            in: store.groupedThreads.map { ($0.id, $0.threads.map(\.id)) }
        )
    }

    private var confirmationTitle: String {
        switch store.pendingConfirmation {
        case .deleteThread(let thread):
            return "スレッド「\(thread.title)」を完全に削除しますか？"
        case .deleteProject(let project):
            return "プロジェクト「\(project.name)」の登録を解除しますか？"
        case .switchProvider(_, let from, let to):
            return "プロバイダを「\(from.rawValue)」から「\(to.rawValue)」に変更しますか？"
        case nil:
            return ""
        }
    }

    private var confirmationButtonLabel: String {
        switch store.pendingConfirmation {
        case .deleteThread: return "完全に削除"
        case .deleteProject: return "登録を解除"
        case .switchProvider: return "変更する"
        case nil: return "OK"
        }
    }

    private var confirmationMessage: String {
        switch store.pendingConfirmation {
        case .deleteThread:
            return "このスレッドの会話履歴と下書きが完全に削除され、復元できなくなります。"
        case .deleteProject:
            return "スレッドやローカルファイルは削除されません。"
        case .switchProvider:
            return "次の送信から、新しいセッションに直近の会話を最大3ターン分引き継ぎます。画面上の会話履歴は残ります。"
        case nil:
            return ""
        }
    }

    // MARK: - Sidebar

    private var sidebarView: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Image(systemName: "magnifyingglass")
                    .foregroundStyle(.secondary)
                    .shioriFont(.caption)
                    .help("スレッドを検索")
                TextField("スレッドを検索…", text: $store.searchQuery)
                    .textFieldStyle(.plain)
                    .shioriFont(.callout)
                    .accessibilityLabel("スレッドを検索")
                    .focused($isSearchFocused)
                    .task(id: store.searchFocusTrigger) {
                        guard lastSearchFocusTrigger != store.searchFocusTrigger else { return }
                        lastSearchFocusTrigger = store.searchFocusTrigger
                        isSearchFocused = true
                    }
                    .onExitCommand {
                        store.searchQuery = ""
                    }
                if !store.searchQuery.isEmpty {
                    Button {
                        store.searchQuery = ""
                    } label: {
                        Image(systemName: "xmark.circle.fill")
                            .foregroundStyle(.secondary)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("検索をクリア")
                    .help("検索をクリア")
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .background(.quaternary.opacity(0.5), in: RoundedRectangle(cornerRadius: 8))
            .padding(.horizontal, 12)
            .padding(.top, 6)
            .padding(.bottom, 8)

            ScrollViewReader { proxy in
                ScrollView {
                    VStack(alignment: .leading, spacing: 8) {
                        let groups = store.groupedThreads
                        if groups.isEmpty && store.archivedThreads.isEmpty {
                            Text(isSidebarSearching ? "一致するスレッドがありません" : "スレッドはまだありません")
                                .shioriFont(.callout)
                                .foregroundStyle(.secondary)
                                .padding(16)
                        } else {
                            ForEach(groups) { group in
                                sidebarProjectSection(group)
                            }
                            if !store.archivedThreads.isEmpty {
                                Divider()
                                    .padding(.vertical, 4)
                                sidebarArchiveSection
                            }
                        }
                    }
                    .padding(.horizontal, 8)
                    .padding(.vertical, 6)
                }
                .coordinateSpace(name: sidebarThreadDragSpace)
                .onPreferenceChange(PinnedThreadRowBoundsKey.self) { pinnedThreadRowBounds = $0 }
                .focusable()
                .focusEffectDisabled()
                .focused($isSidebarSessionListFocused)
                .onKeyPress(keys: [.upArrow, .downArrow]) { press in
                    guard isSidebarSessionListFocused,
                          press.modifiers.isDisjoint(with: [.command, .control, .option, .shift]) else {
                        return .ignored
                    }
                    let threads = visibleSidebarThreads
                    guard let index = threads.firstIndex(where: { $0.id == store.selectedThreadId }) else {
                        return .ignored
                    }
                    let targetIndex = index + (press.key == .upArrow ? -1 : 1)
                    if threads.indices.contains(targetIndex) {
                        let id = threads[targetIndex].id
                        store.selectThread(id, focusPrompt: false)
                        proxy.scrollTo(id)
                    }
                    return .handled
                }
            }
        }
        .navigationSplitViewColumnWidth(min: 250, ideal: 290, max: 420)
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button {
                    openProjectCreation()
                } label: {
                    Label("プロジェクト追加", systemImage: "folder.badge.plus")
                }
                .help("プロジェクトを追加")
            }
            ToolbarItem(placement: .primaryAction) {
                Button {
                    store.createNewDraft()
                } label: {
                    Label("新規下書き", systemImage: "square.and.pencil")
                }
                .help("新規下書き (⌘N)")
            }
        }
    }

    private var isSidebarArchiveExpanded: Bool {
        showArchivedSection || isSidebarSearching
    }

    private func isSidebarProjectExpanded(_ group: AppStore.ProjectGroup, selectedGroupId: String?) -> Bool {
        store.sidebarExpansion.isExpanded(
            groupId: group.id,
            selectedGroupId: selectedGroupId,
            isSearching: isSidebarSearching
        )
    }

    private func showsAllSidebarThreads(in group: AppStore.ProjectGroup) -> Bool {
        expandedThreadGroupIds.contains(group.id) || isSidebarSearching
    }

    private func sidebarThreadList(for group: AppStore.ProjectGroup) -> (rows: [SidebarThreadFamily], hiddenCount: Int) {
        let families = group.families
        let unreadIds = Set(group.threads.lazy.filter(store.isThreadUnread).map(\.id))
        let preview = sidebarPreviewFamilies(
            families, selectedId: store.selectedThreadId, pinnedIds: Set(store.pinnedThreadIds), unreadIds: unreadIds
        )
        let rows = showsAllSidebarThreads(in: group) ? families : preview
        return (rows, families.count - preview.count)
    }

    private func isSubagentExpanded(_ family: SidebarThreadFamily) -> Bool {
        isSidebarSearching || store.expandedSubagentParentIds.contains(family.id)
    }

    private func visibleThreads(in families: [SidebarThreadFamily]) -> [ThreadItem] {
        families.flatMap { isSubagentExpanded($0) ? $0.allThreads : [$0.thread] }
    }

    private var visibleSidebarThreads: [ThreadItem] {
        let selectedGroupId = selectedSidebarGroupId()
        let threads = store.groupedThreads.filter {
            isSidebarProjectExpanded($0, selectedGroupId: selectedGroupId)
        }.flatMap { visibleThreads(in: sidebarThreadList(for: $0).rows) }
        return isSidebarArchiveExpanded ? threads + visibleThreads(in: sidebarThreadFamilies(store.archivedThreads)) : threads
    }

    private func sidebarProjectSection(_ group: AppStore.ProjectGroup) -> some View {
        let selectedGroupId = selectedSidebarGroupId()
        let isCollapsed = !isSidebarProjectExpanded(group, selectedGroupId: selectedGroupId)
        let attentionCount = sidebarWaitingPermissionCount(in: group.threads)
        let runningCount = sidebarRunningCount(in: group.threads)
        let hasCollapsedRunning = isCollapsed && runningCount > 0
        let hasCollapsedSelection = isCollapsed && selectedGroupId == group.id
        let isPinned = group.isPinned
        let isHovered = hoveredProjectGroupId == group.id
        let pinButtonIcon = sidebarProjectPinButtonIcon(isPinned: isPinned, isHovered: isHovered)
        return VStack(alignment: .leading, spacing: 2) {
            HStack(spacing: 4) {
                Button {
                    store.sidebarExpansion.toggle(groupId: group.id, selectedGroupId: selectedGroupId)
                    if !isCollapsed {
                        expandedThreadGroupIds.remove(group.id)
                    }
                } label: {
                    HStack(spacing: 5) {
                        Image(systemName: isCollapsed ? "chevron.right" : "chevron.down")
                            .shioriFont(.caption2, weight: .semibold)
                            .foregroundStyle(.secondary)
                            .frame(width: 12)
                        Image(systemName: group.project != nil ? "folder.fill" : "folder")
                            .shioriFont(.caption)
                            .foregroundStyle(group.project != nil ? Color.accentColor : Color.secondary)
                        Text(group.title)
                            .shioriFont(.callout, weight: .semibold)
                            .foregroundStyle(.primary)
                            .lineLimit(1)
                            .truncationMode(.middle)
                        if hasCollapsedRunning {
                            ProjectRunningBadge(count: runningCount)
                        }
                        if isCollapsed && attentionCount > 0 {
                            ProjectAttentionBadge(count: attentionCount)
                        }
                        if isCollapsed && group.threads.contains(where: store.isThreadUnread) {
                            sidebarUnreadIndicator("未読のスレッドあり")
                        }
                        Spacer(minLength: 4)
                    }
                    .padding(.vertical, 7)
                    .padding(.horizontal, 4)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(isSidebarSearching)
                .help("\(isCollapsed ? "展開" : "折りたたむ") · \(group.cwd)")

                if let pinButtonIcon {
                    Button {
                        if hoveredProjectGroupId == group.id {
                            hoveredProjectGroupId = nil
                        }
                        withAnimation(.easeInOut(duration: 0.15)) {
                            store.toggleProjectPin(groupId: group.id)
                        }
                    } label: {
                        Image(systemName: pinButtonIcon)
                            .shioriFont(.caption)
                            .frame(width: 22, height: 22)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .foregroundStyle(isPinned && !isHovered ? Color.accentColor : Color.secondary)
                    .accessibilityLabel(isPinned ? "\(group.title) のピン留めを外す" : "\(group.title) をピン留め")
                    .help(isPinned ? "ピン留めを外す" : "ピン留め")
                }

                Button {
                    store.createNewDraft(project: group.project, inCwd: group.cwd)
                } label: {
                    Image(systemName: "plus")
                        .shioriFont(.caption, weight: .semibold)
                        .frame(width: 22, height: 22)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .foregroundStyle(.secondary)
                .accessibilityLabel("\(group.title) で新規下書き")
                .help("\(group.title) で新規下書き")

                if let project = group.project {
                    Button {
                        projectSheet = ProjectSheetTarget(existing: project, initialCwd: project.cwd)
                    } label: {
                        Image(systemName: "gearshape")
                            .shioriFont(.caption)
                            .frame(width: 22, height: 22)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .foregroundStyle(.secondary)
                    .accessibilityLabel("プロジェクト設定")
                    .help("プロジェクト設定")
                } else {
                    Button {
                        projectSheet = ProjectSheetTarget(existing: nil, initialCwd: group.cwd)
                    } label: {
                        Image(systemName: "folder.badge.plus")
                            .shioriFont(.caption)
                            .frame(width: 22, height: 22)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .foregroundStyle(.secondary)
                    .accessibilityLabel("プロジェクトとして登録")
                    .help("プロジェクトとして登録")
                }
            }
            .padding(.trailing, 2)
            .contentShape(Rectangle())
            .onHover { hovering in
                if hovering {
                    hoveredProjectGroupId = group.id
                } else if hoveredProjectGroupId == group.id {
                    hoveredProjectGroupId = nil
                }
            }
            .background(
                hasCollapsedRunning
                    ? Color.blue.opacity(0.09)
                    : (hasCollapsedSelection ? Color.accentColor.opacity(0.08) : Color.clear),
                in: RoundedRectangle(cornerRadius: 7)
            )
            .overlay {
                if hasCollapsedRunning {
                    RoundedRectangle(cornerRadius: 7)
                        .strokeBorder(Color.blue.opacity(0.28), lineWidth: 1)
                        .allowsHitTesting(false)
                }
            }
            .contextMenu {
                Button {
                    withAnimation(.easeInOut(duration: 0.15)) {
                        store.toggleProjectPin(groupId: group.id)
                    }
                } label: {
                    Label(isPinned ? "ピン留めを外す" : "ピン留め", systemImage: isPinned ? "pin.slash" : "pin")
                }
                Button("新規下書きを作成") {
                    store.createNewDraft(project: group.project, inCwd: group.cwd)
                }
                Button("Finder で開く") {
                    store.revealInFinder(group.cwd)
                }
                Divider()
                if let project = group.project {
                    Button("プロジェクト設定…") {
                        projectSheet = ProjectSheetTarget(existing: project, initialCwd: project.cwd)
                    }
                    Button("プロジェクト登録を解除…", role: .destructive) {
                        store.requestDeleteProject(project)
                    }
                } else {
                    Button("プロジェクトとして登録…") {
                        projectSheet = ProjectSheetTarget(existing: nil, initialCwd: group.cwd)
                    }
                }
            }

            if !isCollapsed {
                if group.threads.isEmpty {
                    Text("スレッドなし")
                        .shioriFont(.caption)
                        .foregroundStyle(.tertiary)
                        .padding(.leading, sidebarSessionRowLeadingPadding)
                        .padding(.vertical, 3)
                } else {
                    let (rows, hiddenCount) = sidebarThreadList(for: group)
                    ForEach(rows) { family in
                        sidebarThreadFamily(family, groupId: group.id)
                            .padding(.leading, sidebarSessionRowLeadingPadding)
                    }
                    if hiddenCount > 0 && !isSidebarSearching {
                        let showAll = showsAllSidebarThreads(in: group)
                        Button(showAll ? "一部を表示" : "ほか\(hiddenCount)件を表示") {
                            if showAll {
                                expandedThreadGroupIds.remove(group.id)
                            } else {
                                expandedThreadGroupIds.insert(group.id)
                            }
                        }
                        .buttonStyle(.plain)
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                        .padding(.leading, 24)
                        .padding(.vertical, 3)
                    }
                }
            }
        }
    }

    private var sidebarArchiveSection: some View {
        let expanded = isSidebarArchiveExpanded
        return VStack(alignment: .leading, spacing: 3) {
            Button {
                showArchivedSection.toggle()
            } label: {
                HStack(spacing: 5) {
                    Image(systemName: expanded ? "chevron.down" : "chevron.right")
                        .shioriFont(.caption2, weight: .semibold)
                        .foregroundStyle(.secondary)
                        .frame(width: 12)
                    Image(systemName: "archivebox")
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                    Text("アーカイブ（\(store.archivedThreads.count)）")
                        .shioriFont(.caption, weight: .semibold)
                        .foregroundStyle(.secondary)
                    if !expanded && store.archivedThreads.contains(where: store.isThreadUnread) {
                        sidebarUnreadIndicator("未読のスレッドあり")
                    }
                    Spacer()
                }
                .padding(.vertical, 4)
                .padding(.horizontal, 4)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(isSidebarSearching)
            .help(expanded ? "アーカイブを折りたたむ" : "アーカイブを展開")

            if expanded {
                Text("アーカイブから\(ThreadItem.archiveRetentionDays().formatted())日後に完全に削除されます")
                    .shioriFont(.caption)
                    .foregroundStyle(.secondary)
                    .padding(.horizontal, 20)
                ForEach(sidebarThreadFamilies(store.archivedThreads)) { family in
                    sidebarThreadFamily(family).padding(.leading, sidebarSessionRowLeadingPadding)
                }
            }
        }
    }

    private func sidebarThreadFamily(_ family: SidebarThreadFamily, groupId: String? = nil) -> some View {
        let expanded = isSubagentExpanded(family)
        let isPinned = groupId != nil && store.pinnedThreadIds.contains(family.id)
        return VStack(alignment: .leading, spacing: 2) {
            sidebarThreadFamilyHeader(family, groupId: groupId, isPinned: isPinned, isExpanded: expanded)
            if expanded {
                ForEach(family.children) { child in
                    sidebarThreadRow(child, isChild: true)
                        .padding(.leading, 24)
                }
            }
        }
    }

    @ViewBuilder
    private func sidebarThreadFamilyHeader(
        _ family: SidebarThreadFamily, groupId: String?, isPinned: Bool, isExpanded: Bool
    ) -> some View {
        let reorderGroupId = isPinned && !isSidebarSearching ? groupId : nil
        let header =
            HStack(spacing: 0) {
                if !family.children.isEmpty {
                    Button {
                        if isExpanded {
                            store.expandedSubagentParentIds.remove(family.id)
                        } else {
                            store.expandedSubagentParentIds.insert(family.id)
                        }
                    } label: {
                        Image(systemName: isExpanded ? "chevron.down" : "chevron.right")
                            .shioriFont(.caption2, weight: .semibold)
                            .frame(width: 18, height: 28)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .disabled(isSidebarSearching)
                    .accessibilityLabel("\(family.thread.title) のサブセッションを\(isExpanded ? "折りたたむ" : "展開")")
                }
                sidebarThreadRow(
                    family.thread, children: family.children, childrenCollapsed: !isExpanded,
                    canPin: groupId != nil, isPinned: isPinned
                )
                if isPinned {
                    let pin = Image(systemName: "pin.fill")
                        .shioriFont(.caption)
                        .foregroundStyle(Color.accentColor)
                        .frame(width: 24, height: 26)
                        .contentShape(Rectangle())
                        .accessibilityLabel("ピン留め済み")
                    if let reorderGroupId {
                        pin.gesture(pinnedThreadDrag(threadId: family.id, groupId: reorderGroupId))
                            .help("ドラッグしてピン留め順を変更")
                    } else {
                        pin
                    }
                }
            }
        if let reorderGroupId {
            header
                .background {
                    GeometryReader { proxy in
                        let space = CoordinateSpace.named(sidebarThreadDragSpace)
                        let viewport = proxy.bounds(of: .named(sidebarThreadDragSpace))?.size ?? .zero
                        let frame = proxy.frame(in: space).intersection(CGRect(origin: .zero, size: viewport))
                        Color.clear.preference(
                            key: PinnedThreadRowBoundsKey.self,
                            value: [family.id: PinnedThreadRowBounds(groupId: reorderGroupId, frame: frame)]
                        )
                    }
                }
                .overlay {
                    if pinnedThreadDropTargetId == family.id {
                        RoundedRectangle(cornerRadius: 7)
                            .strokeBorder(Color.accentColor, lineWidth: 1)
                            .allowsHitTesting(false)
                    }
                }
        } else {
            header
        }
    }

    private func pinnedThreadDrag(threadId: String, groupId: String) -> some Gesture {
        func targetId(at location: CGPoint) -> String? {
            pinnedThreadRowBounds.first { id, bounds in
                id != threadId && bounds.groupId == groupId && bounds.frame.contains(location)
            }?.key
        }

        return DragGesture(minimumDistance: 5, coordinateSpace: .named(sidebarThreadDragSpace))
            .updating($pinnedThreadDropTargetId) { value, target, _ in
                target = targetId(at: value.location)
            }
            .onEnded { value in
                guard let target = targetId(at: value.location) else { return }
                withAnimation(.easeInOut(duration: 0.15)) {
                    _ = store.movePinnedThread(threadId, onto: target, in: groupId)
                }
            }
    }

    private func sidebarThreadRow(
        _ thread: ThreadItem, children: [ThreadItem] = [], childrenCollapsed: Bool = false,
        isChild: Bool = false, canPin: Bool = false, isPinned: Bool = false
    ) -> some View {
        let isSelected = (store.selectedThreadId == thread.id)
        let isRunning = (thread.status == .running)
        let isUnread = store.isThreadUnread(thread)
        let hasHiddenUnreadChild = childrenCollapsed && children.contains(where: store.isThreadUnread)
        let sessionNumber = "#\(thread.displayShortId)"
        return Button {
            isSidebarSessionListFocused = true
            store.selectThread(thread.id, focusPrompt: false)
        } label: {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    if isUnread {
                        sidebarUnreadIndicator("未読")
                    }
                    if isRunning {
                        RunningSpinner(size: 12, lineWidth: 2, color: .blue)
                            .accessibilityHidden(true)
                    } else if thread.needsManualCrashResume {
                        Image(systemName: "arrow.clockwise.circle.fill")
                            .shioriFont(.caption)
                            .foregroundStyle(.orange)
                            .accessibilityLabel("手動再開待ち")
                            .help(thread.crashRecovery?.error ?? "異常終了により中断されました")
                    } else if thread.status == .error {
                        Image(systemName: "exclamationmark.circle.fill")
                            .shioriFont(.caption)
                            .foregroundStyle(.red)
                            .accessibilityLabel(thread.resolvedErrorKind?.label ?? "エラー")
                    }
                    Text(thread.title)
                        .shioriFont(.callout, weight: (isSelected || isRunning || isUnread) ? .semibold : .regular)
                        .lineLimit(1)
                    if !children.isEmpty {
                        Text("\(children.count)")
                            .shioriFont(.caption2)
                            .foregroundStyle(.secondary)
                            .help("サブセッション \(children.count)件")
                        if hasHiddenUnreadChild {
                            sidebarUnreadIndicator("未読のサブセッションあり")
                        }
                        if sidebarRunningCount(in: children) > 0 {
                            ProjectRunningBadge(count: sidebarRunningCount(in: children))
                        }
                        if sidebarWaitingPermissionCount(in: children) > 0 {
                            ProjectAttentionBadge(count: sidebarWaitingPermissionCount(in: children))
                        }
                    }
                    if isChild {
                        Text(thread.provider.rawValue)
                            .shioriFont(.caption2)
                            .foregroundStyle(.secondary)
                    }
                    if let children = thread.handoffTo, !children.isEmpty {
                        Image(systemName: "arrow.turn.up.right")
                            .shioriFont(.caption2, weight: .semibold)
                            .foregroundStyle(.secondary)
                            .help("別のプロバイダへ引き継ぎ済み")
                    }
                    if let parent = thread.handoffFrom, !parent.isEmpty {
                        Image(systemName: "arrow.turn.down.left")
                            .shioriFont(.caption2, weight: .semibold)
                            .foregroundStyle(.secondary)
                            .help("別のプロバイダから引き継いだスレッド")
                    }
                    Spacer(minLength: 0)
                    Text(sessionNumber)
                        .shioriFont(.caption2, weight: .medium, design: .monospaced)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                        .fixedSize()
                    if thread.status == .waitingPermission || thread.status == .needsPermission {
                        WaitingPermissionBadge(needsPermission: thread.status == .needsPermission)
                            .fixedSize()
                    } else if isChild && !isRunning {
                        StatusBadge(status: thread.status)
                            .fixedSize()
                    } else if !isRunning {
                        Text(relativeTimeString(thread.updatedAt))
                            .shioriFont(.caption2)
                            .foregroundStyle(.secondary)
                            .monospacedDigit()
                            .lineLimit(1)
                            .fixedSize()
                    }
                }
                if isRunning {
                    RunningThreadBadge(
                        activity: runningActivity(for: thread),
                        thinkingStart: thinkingStartedAt(for: thread)
                    )
                    .padding(.leading, 18)
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 7)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                isSelected
                    ? Color.accentColor.opacity(0.18)
                    : (isRunning ? Color.blue.opacity(0.10) : Color.clear),
                in: RoundedRectangle(cornerRadius: 7)
            )
            .overlay {
                if isRunning {
                    RoundedRectangle(cornerRadius: 7)
                        .strokeBorder(Color.blue.opacity(isSelected ? 0.5 : 0.3), lineWidth: 1)
                        .allowsHitTesting(false)
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .id(thread.id)
        .accessibilityAddTraits(isSelected ? .isSelected : [])
        .help(sidebarThreadHelpText(thread))
        .contextMenu {
            if canPin {
                Button {
                    withAnimation(.easeInOut(duration: 0.15)) {
                        store.toggleThreadPin(thread.id)
                    }
                } label: {
                    Label(isPinned ? "ピン留めを外す" : "ピン留め", systemImage: isPinned ? "pin.slash" : "pin")
                }
            }
            if !thread.readOnly {
                Button("名前を変更…") {
                    renameSheet = RenameThreadSheetTarget(thread: thread)
                }
                Divider()
            }
            Button("セッション番号をコピー（\(sessionNumber)）") {
                copyToPasteboard(sessionNumber)
            }
            Button("Finder で作業ディレクトリを開く") {
                store.revealInFinder(thread.cwd)
            }
            if !thread.readOnly && thread.isArchived {
                Divider()
                Button("アーカイブから復元") {
                    store.unarchiveThread(thread)
                }
                Button("完全に削除…", role: .destructive) {
                    store.requestDeleteThread(thread)
                }
            } else if !thread.readOnly {
                Divider()
                Button("アーカイブ（\(ThreadItem.archiveRetentionDays().formatted())日後に完全削除）") {
                    store.archiveThread(thread)
                }
                .disabled(thread.status.isActive)
            }
        }
    }

    private func sidebarUnreadIndicator(_ label: String) -> some View {
        Circle()
            .fill(Color.accentColor)
            .frame(width: 7, height: 7)
            .accessibilityLabel(label)
            .help(label)
    }

    private func sidebarThreadHelpText(_ thread: ThreadItem) -> String {
        let base = "#\(thread.displayShortId) \(thread.title)"
        guard thread.status == .error, let kind = thread.resolvedErrorKind else {
            return base
        }
        if let message = thread.resolvedErrorMessage {
            return "\(base)\n[\(kind.label)] \(message)"
        }
        return "\(base)\n[\(kind.label)]"
    }

    // MARK: - Detail

    private var detailWithFilePreview: some View {
        GeometryReader { geometry in
            let availableWidth = geometry.size.width
            let dividerWidth: CGFloat = 7
            let defaultPreviewWidth = availableWidth * 0.46
            let minPreviewWidth = min(240, defaultPreviewWidth)
            let maxPreviewWidth = max(defaultPreviewWidth, availableWidth - 420 - dividerWidth)
            let previewWidth = min(max(previewPaneWidth ?? defaultPreviewWidth, minPreviewWidth), maxPreviewWidth)

            HStack(spacing: 0) {
                detailView
                    .frame(width: previewedFile == nil ? availableWidth : availableWidth - previewWidth - dividerWidth)
                    .clipped()
                    .overlay(alignment: .topTrailing) {
                        PermissionPopupOverlay(store: store)
                    }

                if let previewedFile {
                    Rectangle()
                        .fill(Color(nsColor: .separatorColor))
                        .frame(width: 1)
                        .frame(width: dividerWidth)
                        .contentShape(Rectangle())
                        .gesture(DragGesture(minimumDistance: 0, coordinateSpace: .named("file-preview-split"))
                            .onChanged { previewPaneWidth = availableWidth - $0.location.x - dividerWidth / 2 })
                        .help("ドラッグしてプレビューの幅を調整")
                        .accessibilityLabel("プレビューの幅")
                        .accessibilityAdjustableAction { direction in
                            switch direction {
                            case .increment: previewPaneWidth = previewWidth + 24
                            case .decrement: previewPaneWidth = previewWidth - 24
                            @unknown default: break
                            }
                        }

                    FileLinkPreviewPane(target: previewedFile) { self.previewedFile = nil }
                        .frame(width: previewWidth)
                }
            }
            .environment(\.openFileLinkPreview, { previewedFile = $0 })
            .coordinateSpace(name: "file-preview-split")
        }
    }

    @ViewBuilder
    private var detailView: some View {
        VStack(spacing: 0) {
            if let incoming = store.incomingDraftBanner {
                HStack(spacing: 10) {
                    Image(systemName: "tray.and.arrow.down.fill")
                        .foregroundStyle(Color.accentColor)
                    Text("新しい下書きが届きました: \(incoming.title)（\(incoming.provider.rawValue)）")
                        .shioriFont(.callout, weight: .medium)
                        .lineLimit(1)
                        .truncationMode(.tail)
                    Spacer()
                    Button("開く") {
                        store.openIncomingDraft(threadId: incoming.id)
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)
                    Button {
                        store.dismissIncomingDraftBanner()
                    } label: {
                        Image(systemName: "xmark")
                            .shioriFont(.caption)
                    }
                    .buttonStyle(.borderless)
                    .help("バナーを閉じる")
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
                .background(Color.accentColor.opacity(0.12))
                Divider()
            }
            if let notice = store.handoffNotice {
                HStack(spacing: 10) {
                    Image(systemName: "arrow.triangle.2.circlepath")
                        .foregroundStyle(.orange)
                    Text(notice)
                        .font(.callout)
                        .lineLimit(2)
                        .truncationMode(.tail)
                    Spacer()
                    Button {
                        store.dismissHandoffNotice()
                    } label: {
                        Image(systemName: "xmark")
                            .font(.caption)
                    }
                    .buttonStyle(.borderless)
                    .help("通知を閉じる")
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
                .background(Color.orange.opacity(0.12))
                Divider()
            }
            if let notice = store.coreNotice {
                HStack(spacing: 10) {
                    Image(systemName: "exclamationmark.bubble.fill")
                        .foregroundStyle(.orange)
                    Text("コア: \(notice)")
                        .font(.callout)
                        .lineLimit(2)
                        .truncationMode(.tail)
                    Spacer()
                    Button("状態を確認") {
                        showCoreStatus = true
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    Button {
                        store.dismissCoreNotice()
                    } label: {
                        Image(systemName: "xmark")
                            .font(.caption)
                    }
                    .buttonStyle(.borderless)
                    .help("コア警告を閉じる")
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
                .background(Color.orange.opacity(0.12))
                .popover(isPresented: $showCoreStatus) {
                    CoreStatusPopoverView(store: store)
                }
                Divider()
            }
            if let notice = store.connectionNotice {
                HStack(spacing: 10) {
                    Image(systemName: "wifi.exclamationmark")
                        .foregroundStyle(.red)
                    Text(notice)
                        .font(.callout)
                        .lineLimit(2)
                    Spacer()
                    Button("再試行") {
                        store.retryConnection()
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
                .background(Color.red.opacity(0.1))
                Divider()
            }
            if !store.manualResumeThreads.isEmpty,
               store.manualResumeThreads.count > 1 || store.manualResumeThreads.first?.id != store.selectedThreadId {
                globalManualResumeBanner(store.manualResumeThreads)
                Divider()
            }
            if let detailError = store.detailError {
                ContentUnavailableView {
                    Label("スレッドを開けませんでした", systemImage: "exclamationmark.triangle")
                } description: {
                    Text(detailError).textSelection(.enabled)
                } actions: {
                    Button("再試行") {
                        store.selectThread(store.selectedThreadId, focusPrompt: false)
                    }
                }
            } else if let id = store.selectedThreadId {
                if let thread = store.selectedThread, thread.id == id {
                    VStack(spacing: 0) {
                        threadHeader(thread)
                        if thread.needsManualCrashResume, let recovery = thread.crashRecovery {
                            Divider()
                            crashRecoveryBanner(thread, recovery: recovery)
                        }
                        if thread.status == .error {
                            Divider()
                            threadErrorBanner(thread)
                        } else if thread.status == .needsPermission {
                            Divider()
                            permissionEndedBanner(thread)
                        }
                        Divider()
                        conversationView(thread)
                        if thread.readOnly || thread.isArchived {
                            Divider()
                            threadAccessBar(thread)
                        } else {
                            editorView(thread)
                        }
                    }
                    .onChange(of: visibleReadPosition(for: thread), initial: true) { _, position in
                        if let position { store.markThreadRead(position) }
                    }
                } else {
                    ProgressView("スレッドを読み込み中…")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            } else {
                ContentUnavailableView {
                    Label(store.threads.isEmpty ? "shiori で会話を始める" : "スレッドを選択", systemImage: "bubble.left.and.bubble.right")
                } description: {
                    Text(store.threads.isEmpty
                         ? "作業フォルダを選び、エージェントに指示を送信できます。"
                         : "サイドバーから会話を開くか、新しい会話を始めます。")
                } actions: {
                    Button("新規下書き") { store.createNewDraft() }
                        .buttonStyle(.borderedProminent)
                        .help("新規下書き (⌘N)")
                }
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background {
            Color(nsColor: .textBackgroundColor)
                .ignoresSafeArea(edges: .top)
        }
        .toolbar {
            ToolbarItem(placement: .automatic) {
                Button {
                    showCoreStatus.toggle()
                    if showCoreStatus {
                        Task { await store.loadCoreStatus() }
                    }
                } label: {
                    Label("状態", systemImage: "externaldrive")
                }
                .popover(isPresented: $showCoreStatus) {
                    CoreStatusPopoverView(store: store)
                }
                .help("状態ディレクトリ・マシン ID・コアの警告を表示")
            }
            ToolbarItem(placement: .automatic) {
                Button {
                    showQuota = true
                    Task { await store.loadQuota() }
                } label: {
                    Label("AI 利用枠", systemImage: "chart.bar")
                }
                .help("AI サービスの残り利用枠を表示")
            }
            ToolbarItem(placement: .automatic) {
                Button {
                    store.showsSettings = true
                } label: {
                    Label("設定", systemImage: "gearshape")
                }
                .help("設定を開く (⌘,)")
            }
            ToolbarItem(placement: .automatic) {
                Button {
                    if keyboardPanel == nil {
                        showKeyboardPanel(.shortcuts)
                    } else {
                        dismissKeyboardPanel(restoreFocus: true)
                    }
                } label: {
                    Label("ショートカット", systemImage: "keyboard")
                }
                .help("キーボードショートカットを表示")
                .popover(isPresented: Binding(
                    get: { keyboardPanel == .shortcuts },
                    set: { if !$0 && keyboardPanel == .shortcuts { dismissKeyboardPanel(restoreFocus: true) } }
                )) {
                    VStack(spacing: 4) {
                        ForEach(SessionShortcut.allCases) { shortcut in
                            Button {
                                runSessionShortcut(shortcut)
                            } label: {
                                HStack {
                                    Text(shortcut.title)
                                    Spacer(minLength: 20)
                                    Text("Ctrl+\(shortcutPrefix) → \(shortcut.keyLabel)")
                                        .shioriFont(.caption, design: .monospaced)
                                        .foregroundStyle(.secondary)
                                }
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(.borderless)
                            .disabled(!canRun(shortcut))
                        }
                    }
                    .padding(12)
                    .frame(width: 320)
                }
            }
        }
    }

    private func visibleReadPosition(for thread: ThreadItem) -> ThreadReadPosition? {
        guard !thread.turns.isEmpty, appearsActive,
              !store.showsSettings, !showQuota, keyboardPanel != .search else { return nil }
        return ThreadReadPosition(thread)
    }

    @ViewBuilder
    private func conversationView(_ thread: ThreadItem) -> some View {
        let linkRows = handoffLinkRows(for: thread) { store.threadTitle(for: $0) }
        let bottomID = "conversation-bottom"
        let contentSpace = "conversation-content"
        let latestTurnID = thread.turns.last?.id
        if thread.turns.isEmpty && linkRows.isEmpty && !thread.readOnly && !thread.isArchived {
            ContentUnavailableView(
                "会話を始める",
                systemImage: "bubble.left",
                description: Text("下の入力欄から最初のメッセージを送信します。")
            )
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            ScrollViewReader { proxy in
                ScrollView {
                    VStack(alignment: .leading, spacing: 22) {
                        LazyVStack(alignment: .leading, spacing: 22) {
                            if !linkRows.isEmpty {
                                VStack(alignment: .leading, spacing: 6) {
                                    ForEach(linkRows) { row in
                                        Button {
                                            store.selectThread(row.id, focusPrompt: false)
                                        } label: {
                                            HStack(spacing: 6) {
                                                Image(systemName: row.toChild ? "arrow.turn.up.right" : "arrow.turn.down.left")
                                                    .shioriFont(.caption, weight: .semibold)
                                                    .foregroundStyle(Color.accentColor)
                                                Text(row.label)
                                                    .shioriFont(.callout)
                                                    .foregroundStyle(.primary)
                                                    .lineLimit(1)
                                                    .truncationMode(.middle)
                                                Spacer(minLength: 0)
                                            }
                                            .padding(.horizontal, 10)
                                            .padding(.vertical, 6)
                                            .frame(maxWidth: .infinity, alignment: .leading)
                                            .background(Color.accentColor.opacity(0.08), in: RoundedRectangle(cornerRadius: 7))
                                            .contentShape(Rectangle())
                                        }
                                        .buttonStyle(.plain)
                                        .help(row.toChild ? "引き継ぎ先のスレッドを開く" : "引き継ぎ元のスレッドを開く")
                                    }
                                }
                            }

                            ForEach(Array(thread.turns.dropLast().enumerated()), id: \.element.id) { index, turn in
                                conversationTurn(thread, index: index, turn: turn)
                            }
                        }

                        // Measure the latest turn independently of the lazy history's estimated height.
                        VStack(alignment: .leading, spacing: 22) {
                            if let last = thread.turns.last {
                                conversationTurn(thread, index: thread.turns.count - 1, turn: last)
                                    .id(last.id)
                            }
                            if thread.status == .running {
                                RunningStatusBanner(thread: thread)
                            }

                            Color.clear
                                .frame(height: 1)
                                .id(bottomID)
                        }
                        .onGeometryChange(for: ConversationScrollMetrics?.self) { geometry in
                            guard let bounds = geometry.bounds(of: .scrollView) else { return nil }
                            let frame = geometry.frame(in: .scrollView)
                            let contentY = geometry.frame(in: .named(contentSpace)).minY
                            return ConversationScrollMetrics(
                                distanceFromBottom: Int((frame.maxY - bounds.height).rounded()),
                                scrollOffset: Int((contentY - frame.minY).rounded()),
                                tailHeight: Int(geometry.size.height.rounded()),
                                latestTurnID: latestTurnID
                            )
                        } action: { metrics in
                            guard let metrics else { return }
                            if isAtConversationBottom != metrics.isAtBottom {
                                isAtConversationBottom = metrics.isAtBottom
                            }
                            if scrollCoalescer.updateMetrics(metrics) {
                                scrollCoalescer.schedule(proxy: proxy, targetID: bottomID, following: true)
                            }
                        }
                    }
                    .padding(.horizontal, 24)
                    .padding(.top, 22)
                    .frame(maxWidth: 840)
                    .frame(maxWidth: .infinity)
                    .coordinateSpace(name: contentSpace)
                }
                .onAppear {
                    scrollCoalescer.reset()
                    isAtConversationBottom = true
                    scrollCoalescer.schedule(proxy: proxy, targetID: bottomID)
                }
                .overlay(alignment: .bottomTrailing) {
                    if !isAtConversationBottom {
                        Button {
                            withAnimation(.easeOut(duration: 0.2)) {
                                proxy.scrollTo(bottomID, anchor: .bottom)
                            }
                        } label: {
                            Label("最新のメッセージへ", systemImage: "arrow.down")
                                .labelStyle(.iconOnly)
                        }
                        .buttonStyle(.bordered)
                        .buttonBorderShape(.circle)
                        .padding(12)
                        .help("最新のメッセージへ")
                    }
                }
            }
            .id(thread.id)
        }
    }

    @ViewBuilder
    private func conversationTurn(_ thread: ThreadItem, index: Int, turn: TurnItem) -> some View {
        if let dateLabel = turnDateDividerLabel(
            previousSentAt: index > 0 ? thread.turns[index - 1].sentAt : nil,
            currentSentAt: turn.sentAt
        ) {
            HStack(spacing: 10) {
                Divider()
                Text(dateLabel)
                    .shioriFont(.caption2)
                    .foregroundStyle(.tertiary)
                Divider()
            }
            .padding(.vertical, 2)
        }
        TurnCardView(
            turn: turn, cwd: thread.cwd, provider: thread.provider,
            subagentLinks: (thread.subagentTo ?? []).filter { $0.parentTurnId == turn.id },
            subagentThreads: store.threads,
            onOpenSubagent: { store.selectThread($0, focusPrompt: false) }
        )
    }

    private func threadAccessBar(_ thread: ThreadItem) -> some View {
        let remaining = thread.archiveDaysRemaining()
        let expiration = switch remaining {
        case _ where thread.archiveExpired, 0?: " · 保存期限切れ"
        case let days?: " · あと\(days)日で自動削除"
        case nil: ""
        }
        return HStack(spacing: 12) {
            if thread.isArchived {
                Label("アーカイブ済み\(expiration)", systemImage: "archivebox")
            } else {
                Label("他のマシンのスレッド · 閲覧専用", systemImage: "lock")
                    .help(thread.ownerMachineId ?? "")
            }
            Spacer()
            if !thread.readOnly {
                Button("復元") { store.unarchiveThread(thread) }
                    .buttonStyle(.borderedProminent)
            }
        }
        .shioriFont(.callout)
        .foregroundStyle(.secondary)
        .padding(.horizontal, 24)
        .padding(.vertical, 12)
        .background(.bar)
    }

    private func threadHeader(_ thread: ThreadItem) -> some View {
        let isInitialDraft = thread.turns.isEmpty && !thread.isArchived && !thread.readOnly
        let provider = (!thread.isArchived && !thread.readOnly) ? store.activeEditorProvider : thread.provider
        let metadata = [
            provider.rawValue,
            isInitialDraft ? nil : thread.model,
            isInitialDraft || provider == .agy || provider == .cursor ? nil : thread.effort?.label,
            !isInitialDraft && thread.fast == true ? "Fast" : nil,
        ].compactMap { $0 }.joined(separator: " · ")

        let sessionNumber = "#\(thread.displayShortId)"
        let copiedShortId = (copiedHeaderShortId == thread.id)

        return HStack(alignment: .top, spacing: 14) {
            VStack(alignment: .leading, spacing: 7) {
                HStack(spacing: 8) {
                    Text(thread.title)
                        .shioriFont(.title2, weight: .semibold)
                        .lineLimit(2)
                        .textSelection(.enabled)
                        .accessibilityAddTraits(.isHeader)
                        .help(thread.title)
                    if !thread.readOnly {
                        Button {
                            renameSheet = RenameThreadSheetTarget(thread: thread)
                        } label: {
                            Image(systemName: "pencil")
                                .shioriFont(.body, weight: .medium)
                                .foregroundStyle(isRenameButtonHovered ? .primary : .secondary)
                                .frame(minWidth: 28, minHeight: 26)
                                .background(
                                    Color.secondary.opacity(isRenameButtonHovered ? 0.24 : 0.12),
                                    in: RoundedRectangle(cornerRadius: 6)
                                )
                                .contentShape(RoundedRectangle(cornerRadius: 6))
                        }
                        .buttonStyle(.plain)
                        .fixedSize()
                        .onHover { hovering in
                            isRenameButtonHovered = hovering
                        }
                        .help("セッション名を変更（⇧⌘R）")
                        .accessibilityLabel("セッション名を変更")
                    }
                    Button {
                        copyToPasteboard(sessionNumber)
                        copiedHeaderShortId = thread.id
                    } label: {
                        HStack(spacing: 3) {
                            Text(sessionNumber)
                                .shioriFont(.caption, weight: .medium, design: .monospaced)
                            if copiedShortId {
                                Image(systemName: "checkmark")
                                    .shioriFont(.caption2, weight: .semibold)
                            }
                        }
                        .foregroundStyle(copiedShortId ? Color.accentColor : .secondary)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Color.secondary.opacity(0.12), in: Capsule())
                    }
                    .buttonStyle(.plain)
                    .fixedSize()
                    .help("セッション番号をコピー（\(sessionNumber)）\nフル ID: \(thread.id)")
                    .accessibilityLabel("セッション番号 \(sessionNumber) をコピー")
                    .task(id: copiedHeaderShortId) {
                        if copiedHeaderShortId == thread.id {
                            try? await Task.sleep(for: .seconds(1.5))
                            if !Task.isCancelled && copiedHeaderShortId == thread.id {
                                copiedHeaderShortId = nil
                            }
                        }
                    }
                    if thread.readOnly {
                        Image(systemName: "lock")
                            .foregroundStyle(.secondary)
                            .accessibilityLabel("閲覧専用")
                    }
                    if !thread.isArchived {
                        StatusBadge(status: thread.status)
                            .fixedSize()
                        if thread.status == .error, let kind = thread.resolvedErrorKind {
                            Text(kind.label)
                                .shioriFont(.caption2, weight: .semibold)
                                .foregroundStyle(.red)
                                .padding(.horizontal, 7)
                                .padding(.vertical, 2)
                                .background(.red.opacity(0.12), in: Capsule())
                                .fixedSize()
                                .help(kind.rawValue)
                        }
                    }
                }

                HStack(spacing: 10) {
                    Text(metadata)
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .help(metadata)
                    if !isInitialDraft {
                        Button {
                            store.revealInFinder(thread.cwd)
                        } label: {
                            Label(URL(fileURLWithPath: thread.cwd).lastPathComponent, systemImage: "folder")
                                .lineLimit(1)
                        }
                        .buttonStyle(.plain)
                        .help("Finder で開く\n\(thread.cwd)")
                        if let directories = thread.additionalDirs, !directories.isEmpty {
                            Text("ほか\(directories.count)件")
                                .lineLimit(1)
                                .help(directories.joined(separator: "\n"))
                        }
                    }
                }
                .shioriFont(.caption)
                .foregroundStyle(.secondary)
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            if canHandoff(thread) {
                Button {
                    handoffSheet = HandoffSheetTarget(parent: thread, preferredMode: nil)
                } label: {
                    Label("引き継ぐ", systemImage: "arrow.triangle.branch")
                }
                .help("この会話を別のプロバイダで続ける")
                .disabled(store.isSending)
            }

            if !thread.readOnly {
                Menu {
                    Button("名前を変更…") {
                        renameSheet = RenameThreadSheetTarget(thread: thread)
                    }
                    Divider()
                    if thread.isArchived {
                        Button("完全に削除…", role: .destructive) {
                            store.requestDeleteThread(thread)
                        }
                    } else {
                        Button("アーカイブ") {
                            store.archiveThread(thread)
                        }
                        .disabled(thread.status.isActive || store.isSending)
                    }
                } label: {
                    Label("スレッドの操作", systemImage: "ellipsis.circle")
                        .labelStyle(.iconOnly)
                }
                .menuStyle(.borderlessButton)
                .menuIndicator(.hidden)
                .fixedSize()
                .help("スレッドの操作")
            }
        }
        .padding(.horizontal, 24)
        .padding(.vertical, 15)
        .background(.bar)
    }

    private func canHandoff(_ thread: ThreadItem) -> Bool {
        !thread.readOnly && !thread.isArchived && !thread.status.isActive && !thread.turns.isEmpty
    }

    private func globalManualResumeBanner(_ threads: [ThreadItem]) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "arrow.clockwise.circle.fill")
                .foregroundStyle(.orange)
            if threads.count == 1, let only = threads.first {
                Text("異常終了で自動再開できなかったセッション: \(only.title)")
                    .font(.callout)
                    .lineLimit(1)
                    .truncationMode(.tail)
                Spacer()
                Button("開く") {
                    store.selectThread(only.id, focusPrompt: false)
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                if let recovery = only.crashRecovery {
                    Button("再開") {
                        store.resumeInterruptedThread(threadId: only.id, turnId: recovery.interruptedTurnId)
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)
                    .disabled(store.isSending || only.provider.isDisabled || store.lowQuota(for: only.provider, model: only.model) == 0)
                }
            } else {
                Text("異常終了で自動再開できなかったセッションが \(threads.count) 件あります")
                    .font(.callout)
                    .lineLimit(1)
                Spacer()
                Button("一覧") {
                    showManualResumePopover = true
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .popover(isPresented: $showManualResumePopover) {
                    VStack(alignment: .leading, spacing: 8) {
                        Text("手動再開が必要なセッション")
                            .shioriFont(.headline)
                        Divider()
                        ScrollView {
                            VStack(alignment: .leading, spacing: 8) {
                                ForEach(threads) { item in
                                    HStack(spacing: 8) {
                                        VStack(alignment: .leading, spacing: 2) {
                                            Text(item.title)
                                                .shioriFont(.callout, weight: .medium)
                                                .lineLimit(1)
                                            if let detail = item.crashRecovery?.error, !detail.isEmpty {
                                                Text(detail)
                                                    .shioriFont(.caption)
                                                    .foregroundStyle(.secondary)
                                                    .lineLimit(2)
                                            }
                                        }
                                        Spacer(minLength: 8)
                                        Button("開く") {
                                            showManualResumePopover = false
                                            store.selectThread(item.id, focusPrompt: false)
                                        }
                                        .buttonStyle(.bordered)
                                        .controlSize(.small)
                                        if let recovery = item.crashRecovery {
                                            Button("再開") {
                                                store.resumeInterruptedThread(threadId: item.id, turnId: recovery.interruptedTurnId)
                                            }
                                            .buttonStyle(.borderedProminent)
                                            .controlSize(.small)
                                            .disabled(store.isSending || item.provider.isDisabled || store.lowQuota(for: item.provider, model: item.model) == 0)
                                        }
                                        Button {
                                            store.dismissCrashRecovery(threadId: item.id)
                                        } label: {
                                            Image(systemName: "xmark")
                                                .font(.caption)
                                        }
                                        .buttonStyle(.borderless)
                                        .help("この通知を閉じる")
                                    }
                                    Divider()
                                }
                            }
                        }
                        .frame(maxHeight: 280)
                    }
                    .padding(14)
                    .frame(width: 440)
                }
                Button("すべて再開") {
                    store.resumeAllInterruptedThreads()
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.small)
                .disabled(store.isSending)
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 8)
        .background(Color.orange.opacity(0.12))
    }

    private func crashRecoveryBanner(_ thread: ThreadItem, recovery: CrashRecoveryInfo) -> some View {
        HStack(alignment: .top, spacing: 10) {
            Image(systemName: "arrow.clockwise.circle.fill")
                .foregroundStyle(.orange)
                .padding(.top, 2)
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text("異常終了により中断されました")
                        .shioriFont(.callout, weight: .semibold)
                        .foregroundStyle(.orange)
                    if recovery.attempts > 0 {
                        Text("自動再開 \(recovery.attempts)/\(recovery.maxAttempts)回")
                            .shioriFont(.caption)
                            .foregroundStyle(.secondary)
                    }
                }
                Text(recovery.error?.isEmpty == false ? recovery.error! : "自動再開できなかったため、手動で続きを再開できます。")
                    .shioriFont(.callout)
                    .foregroundStyle(.primary)
                    .lineLimit(3)
                    .truncationMode(.tail)
                    .textSelection(.enabled)
            }
            Spacer(minLength: 0)
            Button("再開") {
                store.resumeInterruptedThread(threadId: thread.id, turnId: recovery.interruptedTurnId)
            }
            .buttonStyle(.borderedProminent)
            .controlSize(.small)
            .disabled(store.isSending || thread.provider.isDisabled || store.lowQuota(for: thread.provider, model: thread.model) == 0)
            Button {
                store.dismissCrashRecovery(threadId: thread.id)
            } label: {
                Image(systemName: "xmark")
                    .font(.caption)
            }
            .buttonStyle(.borderless)
            .help("再開バナーを閉じる")
        }
        .padding(.horizontal, 24)
        .padding(.vertical, 10)
        .background(.orange.opacity(0.10))
    }

    private func permissionEndedBanner(_ thread: ThreadItem) -> some View {
        HStack(alignment: .top, spacing: 10) {
            Image(systemName: "hand.raised.fill")
                .foregroundStyle(.orange)
                .padding(.top, 2)
            VStack(alignment: .leading, spacing: 4) {
                Text(thread.resolvedErrorMessage ?? "操作の許可が得られなかったため、実行が終了しました。")
                    .shioriFont(.callout)
                    .textSelection(.enabled)
                if !thread.isArchived && !thread.readOnly {
                    Text("続けるには、このスレッドで指示を送信し、次の承認リクエストに回答してください。")
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                }
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 24)
        .padding(.vertical, 10)
        .background(.orange.opacity(0.08))
    }

    private func threadErrorBanner(_ thread: ThreadItem) -> some View {
        let kind = thread.resolvedErrorKind ?? .unknown
        let message = thread.resolvedErrorMessage
        let resetAt = thread.resolvedErrorResetAt
        return HStack(alignment: .top, spacing: 10) {
            Image(systemName: "exclamationmark.triangle.fill")
                .foregroundStyle(.red)
                .padding(.top, 2)
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(kind.label)
                        .shioriFont(.callout, weight: .semibold)
                        .foregroundStyle(.red)
                    Text(kind.rawValue)
                        .shioriFont(.caption2, design: .monospaced)
                        .foregroundStyle(.secondary)
                    if let resetAt {
                        Text("リセット時刻: \(resetAt)")
                            .shioriFont(.caption)
                            .foregroundStyle(.secondary)
                    }
                }
                if let message {
                    Text(message)
                        .shioriFont(.callout)
                        .foregroundStyle(.primary)
                        .lineLimit(3)
                        .truncationMode(.tail)
                        .textSelection(.enabled)
                        .help(message)
                }
            }
            Spacer(minLength: 0)
            if !thread.readOnly, !thread.isArchived, let turn = thread.turns.last,
               turn.events.contains(where: { $0.type == "error" && $0.subtype == "computer_use_approval_timeout" }) {
                Button("再試行") { store.retryComputerUse(turnId: turn.id) }
                    .buttonStyle(.bordered)
                    .disabled(store.isSending || store.lowQuota(for: thread.provider, model: thread.model) == 0)
            } else if kind == .usageLimit && canHandoff(thread) {
                Button {
                    handoffSheet = HandoffSheetTarget(parent: thread, preferredMode: .quick)
                } label: {
                    Label("簡易引き継ぎ", systemImage: "arrow.triangle.branch")
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .help("親スレッドに引き継ぎメモを質問せず、直近のやり取りを別のプロバイダへ渡します")
                .disabled(store.isSending)
            }
        }
        .padding(.horizontal, 24)
        .padding(.vertical, 10)
        .background(.red.opacity(0.08))
    }

    // MARK: - Editor

    @ViewBuilder
    private func permissionWarning(_ mode: PermissionMode) -> some View {
        if mode.isDangerous {
            let message: String = switch mode {
            case .sandboxDangerFullAccess:
                "サンドボックスなしでコマンドを実行します。"
            case .agyTurbo:
                "サンドボックス・確認なしでコマンドやファイル操作を実行します。"
            default:
                "確認なしでコマンドやファイル操作を実行します。"
            }
            Label {
                Text(message)
                    .lineLimit(2)
            } icon: {
                Image(systemName: "exclamationmark.shield.fill")
                    .foregroundStyle(.red)
            }
            .shioriFont(.callout)
            .padding(10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(.red.opacity(0.10), in: RoundedRectangle(cornerRadius: 8))
        }
    }

    private func editorView(_ thread: ThreadItem) -> some View {
        let isInitialDraft = thread.turns.isEmpty
        let canEditCwd = isInitialDraft && !thread.status.isActive && !store.isSending
        let canEditOptions = !thread.status.isActive && !store.isSending
        let activeProvider = store.activeEditorProvider
        let lowQuota = store.editorLowQuota
        let permissionMode = PermissionMode.displayed(stored: thread.permissionMode, provider: activeProvider)
        let caps = providerUICapabilities(
            for: activeProvider,
            selectedModelOrBase: store.draftModel,
            catalog: store.modelCatalog
        )

        let recalledPrompt = promptHistory?.threadID == thread.id ? promptHistory?.text : nil
        let displayedPrompt = recalledPrompt ?? store.draftPrompt
        let rawSkillMatch: SkillTriggerMatch? = (recalledPrompt != nil || store.isSending || store.selectedThreadId != thread.id)
            ? nil
            : detectSkillTrigger(in: store.draftPrompt, cursorUTF16: promptCursorUTF16, provider: activeProvider)
        let activeSkillMatch: SkillTriggerMatch? = (rawSkillMatch?.range == dismissedSkillRange) ? nil : rawSkillMatch
        let matchedSkills: [SkillOption] = activeSkillMatch.map { filterSkillOptions(store.availableSkills, query: $0.query) } ?? []
        let selectedSkillIndex = matchedSkills.isEmpty ? 0 : max(0, min(skillCompletionIndex, matchedSkills.count - 1))

        return VStack(alignment: .leading, spacing: 10) {
            PermissionRequestsView(thread: thread, store: store)
            permissionWarning(permissionMode)
            if let queued = thread.queuedMessages, !queued.isEmpty {
                QueuedMessagesView(thread: thread, messages: queued, store: store)
            }

            if isInitialDraft {
                HStack(spacing: 10) {
                    TextField("作業ディレクトリ", text: $store.draftCwd)
                        .accessibilityLabel("作業ディレクトリ")
                        .textFieldStyle(.roundedBorder)
                        .disabled(!canEditCwd)
                        .onChange(of: store.draftCwd) { _, _ in
                            guard !store.isSyncingEditor, canEditCwd else { return }
                            store.loadSkillsForCurrentEditor()
                            store.scheduleDraftSave()
                        }

                    Button {
                        store.chooseWorkingDirectory()
                    } label: {
                        Label("作業フォルダを選択", systemImage: "folder")
                            .labelStyle(.iconOnly)
                    }
                    .help("作業フォルダを選択")
                    .disabled(!canEditCwd)
                }
            }

            let modelControls = HStack(spacing: 10) {
                Picker("プロバイダ", selection: Binding(
                    get: { store.draftProvider },
                    set: { store.requestProviderChange(to: $0) }
                )) {
                    ForEach(ProviderKind.allCases) { provider in
                        Text(provider.isDisabled ? "\(provider.rawValue)（無効）" : provider.rawValue)
                            .tag(provider)
                            .disabled(provider.isDisabled)
                    }
                }
                .id(store.providerPickerRevision)
                .labelsHidden()
                .frame(width: 108)
                .disabled(!canEditOptions)
                .help(
                    isInitialDraft
                        ? "プロバイダを選択"
                        : "プロバイダを切り替え（セッションのコンテキストはクリアされ、新しいセッションで続行します）"
                )

                ModelPickerButton(
                    selection: $store.draftModel,
                    options: caps.modelOptions,
                    recentIds: store.recentModels(for: activeProvider),
                    isLoading: store.isLoadingModels,
                    disabled: !canEditOptions,
                    onClose: { didSelect in
                        if didSelect {
                            DispatchQueue.main.async {
                                store.focusPromptTrigger += 1
                            }
                        }
                    }
                ) { newModel in
                    guard !store.isSyncingEditor, canEditOptions else { return }
                    store.recordRecentModel(provider: activeProvider, modelId: newModel)
                    let nextCaps = providerUICapabilities(
                        for: activeProvider,
                        selectedModelOrBase: newModel,
                        catalog: store.modelCatalog
                    )
                    if nextCaps.availableEfforts.isEmpty {
                        store.draftEffort = nil
                    } else if activeProvider == .agy {
                        if let current = store.draftEffort, nextCaps.availableEfforts.contains(current) {
                            // 維持
                        } else {
                            store.draftEffort = defaultEffortLevel(in: nextCaps.availableEfforts)
                        }
                    }
                    store.recordCurrentEditorModelSettings()
                    store.scheduleDraftSave()
                }
                .frame(minWidth: 132, idealWidth: 220, maxWidth: 270)

                Button {
                    Task { await store.loadModels(refresh: true) }
                } label: {
                    Label("モデル一覧を再取得", systemImage: "arrow.clockwise")
                        .labelStyle(.iconOnly)
                }
                .buttonStyle(.borderless)
                .disabled(store.isLoadingModels)
                .help("モデル一覧を再取得")
            }

            let tuningControls = HStack(spacing: 10) {
                if !caps.availableEfforts.isEmpty {
                    Picker("推論量", selection: $store.draftEffort) {
                        if activeProvider != .agy {
                            Text("既定").tag(EffortLevel?.none)
                        }
                        ForEach(caps.availableEfforts) { level in
                            Text(level.label).tag(Optional(level))
                        }
                    }
                    .labelsHidden()
                    .help("推論量")
                    .frame(maxWidth: 135)
                    .disabled(!canEditOptions)
                    .onChange(of: store.draftEffort) { _, _ in
                        guard !store.isSyncingEditor, canEditOptions else { return }
                        store.recordCurrentEditorModelSettings()
                        store.scheduleDraftSave()
                    }
                }

                if caps.supportsFast {
                    Toggle("Fast", isOn: $store.draftFast)
                        .toggleStyle(.checkbox)
                        .fixedSize()
                        .disabled(!canEditOptions)
                        .help("codex の Fast モード（service_tier=fast）を有効化")
                        .onChange(of: store.draftFast) { _, _ in
                            guard !store.isSyncingEditor, canEditOptions else { return }
                            store.recordCurrentEditorModelSettings()
                            store.scheduleDraftSave()
                        }
                }
            }

            HStack(alignment: .top, spacing: 10) {
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 10) {
                        modelControls
                        tuningControls
                    }
                    VStack(alignment: .leading, spacing: 8) {
                        modelControls
                        if !caps.availableEfforts.isEmpty || caps.supportsFast {
                            tuningControls
                        }
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                if let tool = store.editorQuotaTool {
                    QuotaSummaryButton(store: store, tool: tool)
                        .id(tool)
                        .padding(.top, 4)
                }
            }

            if let error = store.modelsError {
                Label(error, systemImage: "exclamationmark.circle")
                    .shioriFont(.caption)
                    .foregroundStyle(.orange)
                    .help(error)
            }

            if let lowQuota {
                QuotaWarningLabel(remaining: lowQuota)
            }

            VStack(alignment: .leading, spacing: 0) {
                if !store.draftAttachments.isEmpty {
                    PromptAttachmentsView(attachments: store.draftAttachments) { index in
                        store.draftAttachments.remove(at: index)
                        store.scheduleDraftSave()
                    }
                    .padding([.horizontal, .top], 8)
                    .disabled(store.isSending)
                }
                ZStack(alignment: .topLeading) {
                    if displayedPrompt.isEmpty {
                        Text(
                            isInitialDraft
                                ? "メッセージを入力…"
                                : (thread.status.isActive
                                    ? (thread.allowsQueuedSteer ? "続けて指示を追加（キューに積む／今すぐ反映可）…" : "続けて指示を追加（キューに積む）…")
                                    : "続けて指示する…")
                        )
                            .shioriFont(.body)
                            .foregroundStyle(.secondary)
                            .padding(.horizontal, 11)
                            .padding(.vertical, 7)
                            .allowsHitTesting(false)
                    }
                    PromptEditor(
                        text: Binding(
                            get: { displayedPrompt },
                            set: {
                                promptHistory = nil
                                store.draftPrompt = $0
                                dismissedSkillRange = nil
                                skillCompletionIndex = 0
                                store.scheduleDraftSave()
                            }
                        ),
                        focusTrigger: store.focusPromptTrigger,
                        isEditable: !store.isSending && !store.isSelectingThread && store.selectedThreadId == thread.id,
                        pendingCursorUTF16: pendingPromptCursorUTF16,
                        onConsumePendingCursor: { pendingPromptCursorUTF16 = nil },
                        onCursorChange: { promptCursorUTF16 = $0 },
                        onCompletionKey: { key in
                            guard let match = activeSkillMatch, !matchedSkills.isEmpty else { return false }
                            switch key {
                            case .moveUp:
                                skillCompletionIndex = (selectedSkillIndex - 1 + matchedSkills.count) % matchedSkills.count
                                return true
                            case .moveDown:
                                skillCompletionIndex = (selectedSkillIndex + 1) % matchedSkills.count
                                return true
                            case .confirm:
                                applySkillCompletion(matchedSkills[selectedSkillIndex], match: match, provider: activeProvider)
                                return true
                            case .cancel:
                                dismissedSkillRange = match.range
                                return true
                            }
                        },
                        onHistoryKey: { older, cursor in
                            recallPrompt(in: thread, older: older, cursor: cursor)
                        },
                        onAttachments: addPromptAttachments,
                        onError: { store.alertMessage = $0 },
                        onSubmit: { sendPrompt(in: thread) }
                    )
                    .id(thread.id)
                    .frame(minHeight: 64, idealHeight: 76, maxHeight: 88)
                }

                HStack(spacing: 8) {
                    Button {
                        choosePromptImages()
                    } label: {
                        Label("画像を添付", systemImage: "paperclip")
                            .labelStyle(.iconOnly)
                    }
                    .buttonStyle(.borderless)
                    .help("画像を添付（貼り付けにも対応）")
                    .disabled(store.isSending)

                    Button {
                        insertSkillTrigger(for: activeProvider, in: displayedPrompt)
                    } label: {
                        Label("スキルを挿入", systemImage: "sparkles")
                            .labelStyle(.iconOnly)
                    }
                    .buttonStyle(.borderless)
                    .help("スキルを挿入（\(activeProvider == .codex ? "$ または /" : "/") で補完）")
                    .disabled(store.isSending)

                    Picker("許可モード", selection: Binding(
                        get: { permissionMode },
                        set: { store.setPermissionMode($0) }
                    )) {
                        ForEach(permissionModes(for: activeProvider)) { mode in
                            Text(mode.label(for: activeProvider)).tag(mode)
                        }
                    }
                    .labelsHidden()
                    .pickerStyle(.menu)
                    .frame(maxWidth: 265)
                    .help(canEditOptions ? "許可モード（次の送信から適用・会話のコンテキストは維持されます）" : "実行中は許可モードを変更できません")
                    .disabled(!canEditOptions)

                    Spacer(minLength: 0)

                    if thread.status.isActive {
                        Button(role: .destructive) {
                            store.stopCurrentThread()
                        } label: {
                            Label("停止", systemImage: "stop.fill")
                        }
                        .buttonStyle(.bordered)
                        .disabled(thread.canStop == false)
                        .help(thread.canStop == false ? "CLI で実行中のため停止できません" : "実行を停止 (⌘.)")
                    }
                    if thread.status == .draft {
                        let saved = store.isSavedDraft(thread.id)
                        Button(saved ? "下書き保存済み" : "下書き保存") {
                            store.saveCurrentDraft()
                        }
                        .buttonStyle(.bordered)
                        .fixedSize()
                        .disabled(!store.canSaveCurrentDraft || recalledPrompt != nil)
                        .help("この下書きを一覧に残す。新規下書き (⌘N) で別のセッションを開始できます")
                    }
                    Button {
                        sendPrompt(in: thread)
                    } label: {
                        if store.isSending {
                            Label("送信中…", systemImage: "arrow.up")
                        } else if thread.status.isActive {
                            Label("予約", systemImage: "arrow.up")
                        } else {
                            Label("送信", systemImage: "arrow.up")
                        }
                    }
                    .buttonStyle(.borderedProminent)
                    .help(
                        thread.status.isActive
                            ? (thread.allowsQueuedSteer
                                ? "Enter で送信待ちキューに追加（完了後に自動送信、キューから「今すぐ反映」も可能）、Shift+Enter で改行"
                                : "Enter で送信待ちキューに追加（完了後に自動送信）、Shift+Enter で改行")
                            : "Enter で送信、Shift+Enter で改行"
                    )
                    .disabled(store.isSending || (recalledPrompt == nil && !store.hasDraftContent) || activeProvider.isDisabled || lowQuota == 0)
                }
                .padding(8)
            }
            .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 11))
            .overlay {
                RoundedRectangle(cornerRadius: 11)
                    .strokeBorder(.quaternary)
                    .allowsHitTesting(false)
            }
            .overlay(alignment: .topLeading) {
                if let match = activeSkillMatch, !matchedSkills.isEmpty {
                    SkillCompletionPopover(
                        skills: matchedSkills,
                        provider: activeProvider,
                        selectedIndex: selectedSkillIndex,
                        onSelect: { skill in
                            applySkillCompletion(skill, match: match, provider: activeProvider)
                        }
                    )
                    .alignmentGuide(.top) { $0[.bottom] + 6 }
                    .zIndex(20)
                }
            }

            if !isInitialDraft || (!thread.status.isActive && store.hasDraftContent) {
                HStack(spacing: 10) {
                    if !isInitialDraft {
                        Text("↑↓ 履歴")
                            .fixedSize()
                            .help("最上行で ↑ を押すと過去の発言を表示。最下行で ↓ を押すと新しい発言や元の下書きに戻る")
                    }
                    Spacer(minLength: 0)
                    if !thread.status.isActive && store.hasDraftContent {
                        Text(store.saveStateText)
                            .lineLimit(1)
                            .help(store.saveStateText)
                    }
                }
                .shioriFont(.caption)
                .foregroundStyle(.secondary)
            }
        }
        .padding(.horizontal, 24)
        .padding(.vertical, 12)
        .frame(maxWidth: 840)
        .frame(maxWidth: .infinity)
        .background(Color(nsColor: .windowBackgroundColor))
    }

    private func recallPrompt(in thread: ThreadItem, older: Bool, cursor: Int) -> Bool {
        let history = promptHistory?.threadID == thread.id ? promptHistory : nil
        guard older || history != nil else { return false }
        let prompts = thread.turns.map(\.prompt).filter {
            !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        }
        guard !prompts.isEmpty else { return false }
        let next = (history?.index ?? prompts.count) + (older ? -1 : 1)
        if next < 0 { return true }
        let draftCursor = history?.draftCursor ?? cursor
        if next < prompts.count {
            let text = prompts[next]
            promptHistory = (thread.id, next, text, draftCursor)
            pendingPromptCursorUTF16 = older ? 0 : text.utf16.count
        } else {
            promptHistory = nil
            pendingPromptCursorUTF16 = draftCursor
        }
        promptCursorUTF16 = pendingPromptCursorUTF16 ?? 0
        return true
    }

    private func sendPrompt(in thread: ThreadItem) {
        guard store.selectedThreadId == thread.id else { return }
        let recalled = promptHistory?.threadID == thread.id ? promptHistory?.text : nil
        if store.sendCurrentDraft(recalledPrompt: recalled) {
            promptHistory = nil
        }
    }

    private func applySkillCompletion(_ skill: SkillOption, match: SkillTriggerMatch, provider: ProviderKind) {
        let applied = applySkillSelection(skill, match: match, in: store.draftPrompt, provider: provider)
        dismissedSkillRange = nil
        skillCompletionIndex = 0
        store.draftPrompt = applied.text
        pendingPromptCursorUTF16 = applied.cursorUTF16
        promptCursorUTF16 = applied.cursorUTF16
        store.scheduleDraftSave()
        store.focusPromptTrigger += 1
    }

    private func insertSkillTrigger(for provider: ProviderKind, in prompt: String) {
        store.loadSkillsForCurrentEditor()
        let trigger = String(skillTriggerCharacter(for: provider))
        let ns = prompt as NSString
        let loc = max(0, min(promptCursorUTF16, ns.length))
        var prefix = ""
        if loc > 0 {
            let prev = ns.character(at: loc - 1)
            if let scalar = UnicodeScalar(prev), !CharacterSet.whitespacesAndNewlines.contains(scalar) {
                prefix = " "
            }
        }
        let insertion = prefix + trigger
        let updated = ns.replacingCharacters(in: NSRange(location: loc, length: 0), with: insertion)
        let nextCursor = loc + (insertion as NSString).length
        dismissedSkillRange = nil
        skillCompletionIndex = 0
        promptHistory = nil
        store.draftPrompt = updated
        pendingPromptCursorUTF16 = nextCursor
        promptCursorUTF16 = nextCursor
        store.scheduleDraftSave()
        store.focusPromptTrigger += 1
    }

    private func addPromptAttachments(_ additions: [PromptAttachment]) {
        let attachments = store.draftAttachments + additions
        guard attachments.filter({ $0.image != nil }).count <= 4 else {
            store.alertMessage = ImageAttachmentError.tooMany.localizedDescription
            return
        }
        // Leave room for the RPC envelope and draft settings within its 1 MiB limit.
        let encoder = JSONEncoder()
        encoder.outputFormatting = .withoutEscapingSlashes
        guard let data = try? encoder.encode(
            DraftPayload(prompt: store.draftPrompt, provider: store.activeEditorProvider, model: store.draftModel, attachments: attachments)
        ), data.count < (1 << 20) - 8192 else {
            store.alertMessage = "メッセージと添付が 1 MiB の上限を超えています"
            return
        }
        store.draftAttachments = attachments
        store.scheduleDraftSave()
    }

    private func choosePromptImages() {
        let panel = NSOpenPanel()
        panel.allowedContentTypes = [.image]
        panel.allowsMultipleSelection = true
        guard panel.runModal() == .OK else { return }
        do {
            guard panel.urls.count <= 4 else { throw ImageAttachmentError.tooMany }
            addPromptAttachments(try panel.urls.map { try PromptAttachment(image: attachmentImage(at: $0)) })
            store.focusPromptTrigger += 1
        } catch {
            store.alertMessage = error.localizedDescription
        }
    }

    private func relativeTimeString(_ iso: String) -> String {
        guard let date = parseISO8601Date(iso) else { return "" }
        let elapsed = Date().timeIntervalSince(date)
        if elapsed < 60 { return "今" }
        if elapsed < 3600 { return "\(Int(elapsed / 60))分" }
        if elapsed < 86400 { return "\(Int(elapsed / 3600))時間" }
        return "\(Int(elapsed / 86400))日"
    }
}

// MARK: - Turn & Events

private struct QueuedMessagesView: View {
    let thread: ThreadItem
    let messages: [QueuedMessage]
    let store: AppStore

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 8) {
                Label("送信待ち（\(messages.count)件）", systemImage: "clock")
                    .shioriFont(.caption, weight: .semibold)
                    .foregroundStyle(.secondary)
                if !thread.status.isActive {
                    Text("自動送信を一時停止中")
                        .shioriFont(.caption2)
                        .foregroundStyle(.orange)
                }
                Spacer(minLength: 0)
                if !thread.status.isActive {
                    Button {
                        store.sendNextQueued()
                    } label: {
                        Label("先頭を送信", systemImage: "play.fill")
                            .shioriFont(.caption)
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    .disabled(store.isSending || thread.provider.isDisabled || store.editorLowQuota == 0)
                }
            }

            let isSteeringThread = messages.contains { store.steeringMessageIds.contains($0.id) }
            let list = VStack(alignment: .leading, spacing: 4) {
                ForEach(Array(messages.enumerated()), id: \.element.id) { index, message in
                    let isSteeringThis = store.steeringMessageIds.contains(message.id)
                    HStack(alignment: .top, spacing: 8) {
                        Text("\(index + 1).")
                            .shioriFont(.caption, design: .monospaced)
                            .foregroundStyle(.secondary)
                            .frame(minWidth: 18, alignment: .trailing)

                        VStack(alignment: .leading, spacing: 2) {
                            let trimmed = message.prompt.trimmingCharacters(in: .whitespacesAndNewlines)
                            if !trimmed.isEmpty {
                                Text(trimmed)
                                    .shioriFont(.callout)
                                    .lineLimit(2)
                                    .truncationMode(.tail)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                            }
                            if let attachments = message.attachments, !attachments.isEmpty {
                                Label("添付 \(attachments.count)件", systemImage: "paperclip")
                                    .shioriFont(.caption2)
                                    .foregroundStyle(.secondary)
                            }
                        }

                        if thread.status.isActive && thread.allowsQueuedSteer {
                            Button {
                                store.steerQueuedMessage(message)
                            } label: {
                                Label(isSteeringThis ? "反映中…" : "今すぐ反映", systemImage: "bolt.fill")
                                    .shioriFont(.caption)
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.small)
                            .disabled(isSteeringThread || thread.provider.isDisabled || store.editorLowQuota == 0)
                            .help(
                                thread.provider == .codex
                                    ? "実行中の処理を止めずに、この指示を今すぐ反映します"
                                    : "実行中の処理を中断し、この指示をすぐに送信します"
                            )
                        }

                        Button {
                            store.editQueuedMessage(message)
                        } label: {
                            Label("入力欄へ戻す", systemImage: "arrow.uturn.down")
                                .labelStyle(.iconOnly)
                        }
                        .buttonStyle(.borderless)
                        .foregroundStyle(.secondary)
                        .disabled(isSteeringThis)
                        .help("入力欄へ戻して編集")

                        Button {
                            store.removeQueuedMessage(id: message.id)
                        } label: {
                            Label("キューから削除", systemImage: "xmark")
                                .labelStyle(.iconOnly)
                        }
                        .buttonStyle(.borderless)
                        .foregroundStyle(.secondary)
                        .disabled(isSteeringThis)
                        .help("送信待ちから削除")
                    }
                    .padding(.horizontal, 8)
                    .padding(.vertical, 5)
                    .background(Color(nsColor: .textBackgroundColor).opacity(0.7), in: RoundedRectangle(cornerRadius: 6))
                }
            }

            if messages.count > 3 {
                ScrollView {
                    list
                }
                .frame(maxHeight: 140)
            } else {
                list
            }
        }
        .padding(10)
        .background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 9))
        .overlay {
            RoundedRectangle(cornerRadius: 9)
                .strokeBorder(.quaternary)
                .allowsHitTesting(false)
        }
    }
}

private struct PermissionRequestsView: View {
    let thread: ThreadItem
    let store: AppStore

    var body: some View {
        if thread.status == .waitingPermission, !thread.readOnly, let turn = thread.turns.last {
            ForEach(turn.events.filter {
                $0.type == "permission" && $0.requestId != nil && $0.autoApproved != true && $0.decision == nil
            }, id: \.requestId) { event in
                EventRowView(event: event, answeringRequestIds: store.answeringRequestIds) { requestId, optionId in
                    store.answerPermission(turnId: turn.id, requestId: requestId, optionId: optionId)
                }
                .disabled(thread.canAnswerPermission == false)
                .help(thread.canAnswerPermission == false ? "この実行元には回答できません" : "")
            }
        }
    }
}

private struct RunningStatusBanner: View {
    let thread: ThreadItem
    @Environment(\.disclosureTestDriver) private var disclosureDriver
    @State private var showsActivity = false

    var body: some View {
        let activity = runningActivity(for: thread)
        let thoughtSummary = activity == nil ? runningThoughtSummary(for: thread) : nil
        let thinkingStart = thinkingStartedAt(for: thread)
        let title = activity?.displayText ?? (thinkingStart == nil ? "処理中" : "思考中")
        let isWaitingReview = activity?.isWaitingReview == true

        VStack(alignment: .leading, spacing: 0) {
            VStack(alignment: .leading, spacing: 6) {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    if isWaitingReview {
                        Image(systemName: "eye.circle.fill")
                            .foregroundStyle(.orange)
                            .accessibilityHidden(true)
                    } else {
                        RunningSpinner(size: 14, lineWidth: 2.2, color: .blue)
                            .accessibilityHidden(true)
                    }
                    Text(title)
                        .shioriFont(.callout, weight: .semibold, design: isWaitingReview || activity?.command == nil ? .default : .monospaced)
                        .lineLimit(2)
                        .truncationMode(.middle)
                        .textSelection(.enabled)
                    if isWaitingReview {
                        Spacer(minLength: 0)
                    }
                    if let startedAt = activity == nil ? thinkingStart : activity?.startedAt {
                        TimelineView(.periodic(from: .now, by: 1)) { context in
                            Text(formatElapsedDuration(context.date.timeIntervalSince(startedAt)))
                                .shioriFont(.caption, weight: isWaitingReview ? .regular : .medium)
                                .monospacedDigit()
                                .foregroundStyle(isWaitingReview ? Color.secondary : .blue)
                        }
                        .fixedSize()
                    }
                    if !isWaitingReview {
                        Spacer(minLength: 0)
                    }
                    Image(systemName: showsActivity ? "chevron.up" : "chevron.down")
                        .shioriFont(.caption, weight: .medium)
                        .foregroundStyle(.secondary)
                        .accessibilityHidden(true)
                }
                if let thoughtSummary {
                    Text(thoughtSummary)
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                        .lineLimit(2)
                        .textSelection(.enabled)
                        .padding(.leading, 22)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(12)
            .contentShape(Rectangle())
            .simultaneousGesture(TapGesture().onEnded { toggleActivity() })
            .accessibilityElement(children: .combine)
            .accessibilityValue(showsActivity ? "展開中" : "折りたたみ中")
            .accessibilityAddTraits(.isButton)
            .accessibilityAction { toggleActivity() }
            .help(showsActivity ? "処理中のメッセージを閉じる" : "処理中のメッセージを表示")

            if isWaitingReview || showsActivity {
                VStack(alignment: .leading, spacing: 8) {
                    if let activity, isWaitingReview {
                        reviewInstructions(activity)
                    }
                    if showsActivity {
                        Divider()
                        RunningActivityDetails(thread: thread)
                    }
                }
                .padding([.horizontal, .bottom], 12)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(isWaitingReview ? Color.orange.opacity(0.12) : Color.blue.opacity(0.10), in: RoundedRectangle(cornerRadius: 10))
        .overlay {
            RoundedRectangle(cornerRadius: 10)
                .strokeBorder(isWaitingReview ? Color.clear : Color.blue.opacity(0.32), lineWidth: 1)
                .allowsHitTesting(false)
        }
        .onChange(of: thread.turns.last?.id) {
            showsActivity = false
        }
        .onAppear {
            disclosureDriver?.register(key: "running-activity", toggle: toggleActivity, isExpanded: { showsActivity })
        }
    }

    private func toggleActivity() {
        showsActivity.toggle()
    }

    @ViewBuilder
    private func reviewInstructions(_ activity: RunningActivity) -> some View {
        if let url = activity.reviewURL {
            Text("ブラウザで差分を確認し、Finish Review を押すと再開します。")
                .shioriFont(.caption)
                .foregroundStyle(.secondary)
            HStack(spacing: 10) {
                Button("レビューを開く") {
                    NSWorkspace.shared.open(url)
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.small)

                Text(url.absoluteString)
                    .shioriFont(.caption, design: .monospaced)
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
                    .lineLimit(1)
                    .truncationMode(.middle)
            }
        } else {
            Text("ブラウザで Finish Review を押すまで待機しています（URL 未出力のため、必要なら端末で crit status を確認してください）。")
                .shioriFont(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
        }

        if let command = activity.command {
            Text(runningCommandPreview(command))
                .shioriFont(.caption, design: .monospaced)
                .foregroundStyle(.secondary)
                .lineLimit(2)
                .textSelection(.enabled)
        }
    }
}

private struct RunningActivityDetails: View {
    let thread: ThreadItem
    @State private var historyEnd: Int?
    private let pageSize = 5

    var body: some View {
        let events = runningActivityEvents(thread.turns.last?.events ?? [])
        let end = min(historyEnd ?? events.count, events.count)
        let start = max(0, end - pageSize)

        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text("処理中のメッセージ")
                    .shioriFont(.callout, weight: .semibold)
                    .accessibilityAddTraits(.isHeader)
                Spacer()
                if let updatedAt = parseISO8601Date(thread.updatedAt) {
                    Text("履歴の更新 \(updatedAt.formatted(date: .abbreviated, time: .standard))")
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                }
            }
            if events.isEmpty {
                Text("このターンのメッセージをまだ受信していません。")
                    .shioriFont(.callout)
                    .foregroundStyle(.secondary)
            } else {
                ScrollView {
                    VStack(alignment: .leading, spacing: 8) {
                        ForEach(start..<end, id: \.self) { index in
                            let event = events[index]
                            if let text = event.text, event.type == "text" || event.type == "thought" {
                                VStack(alignment: .leading, spacing: 4) {
                                    Text(event.type == "thought" ? "思考" : "メッセージ")
                                        .shioriFont(.caption)
                                        .foregroundStyle(.secondary)
                                    Text(verbatim: text)
                                        .shioriFont(.callout)
                                        .textSelection(.enabled)
                                }
                                .frame(maxWidth: .infinity, alignment: .leading)
                            } else {
                                EventRowView(event: event, cwd: thread.cwd)
                            }
                            if index + 1 < end { Divider() }
                        }
                    }
                }
                .id(historyEnd)
                .frame(height: 260)
                if events.count > pageSize {
                    HStack {
                        Button("以前のメッセージ") { historyEnd = start }
                            .disabled(start == 0)
                        Spacer()
                        Text("\(start + 1)–\(end) / \(events.count)")
                            .monospacedDigit()
                            .foregroundStyle(.secondary)
                        Spacer()
                        Button("新しいメッセージ") {
                            let nextEnd = end + pageSize
                            historyEnd = nextEnd < events.count ? nextEnd : nil
                        }
                        .disabled(end == events.count)
                    }
                    .shioriFont(.caption)
                }
            }
        }
    }
}

struct SubagentThreadRow: View {
    let link: SubagentLink
    let thread: ThreadItem?
    let onOpen: (String) -> Void

    var body: some View {
        Button {
            onOpen(link.threadId)
        } label: {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 8) {
                    Image(systemName: "arrow.triangle.branch")
                        .foregroundStyle(Color.accentColor)
                    Text(thread?.title ?? link.threadId)
                        .lineLimit(1)
                        .truncationMode(.middle)
                    if let thread {
                        Text(thread.provider.rawValue)
                            .foregroundStyle(.secondary)
                    }
                    if link.launchStatus == "failed" {
                        StatusBadge(status: .error)
                    } else if let thread {
                        StatusBadge(status: thread.status)
                    } else {
                        Text("一覧にありません")
                            .foregroundStyle(.secondary)
                    }
                    Spacer(minLength: 0)
                    Text("開く")
                        .foregroundStyle(Color.accentColor)
                }
                if link.launchStatus == "failed" {
                    Text(link.error ?? "起動に失敗しました")
                        .shioriFont(.caption)
                        .foregroundStyle(.red)
                        .lineLimit(2)
                        .help(link.error ?? "起動に失敗しました")
                }
            }
            .shioriFont(.callout)
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Color.accentColor.opacity(0.08), in: RoundedRectangle(cornerRadius: 7))
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("subagent-open-\(link.threadId)")
        .help("サブセッションを開く")
    }
}

private struct SubsessionResult: Decodable {
    enum Status: String, Decodable {
        case completed, error, stopped
    }

    let status: Status
    let answer: String?
    let error: String?
    let truncated: Bool?

    static func decode(prompt: String, messageID: String) -> Self? {
        // The core uses the result's queue ID for both a new turn and an in-flight steer.
        let closing = "\n</subsession_result>"
        guard messageID.hasPrefix("subagent-result-"),
              let opening = prompt.range(of: "\n<subsession_result>\n"),
              prompt.hasSuffix(closing) else { return nil }
        let end = prompt.index(prompt.endIndex, offsetBy: -closing.count)
        guard opening.upperBound <= end else { return nil }
        return try? JSONDecoder().decode(Self.self, from: Data(prompt[opening.upperBound..<end].utf8))
    }
}

private struct SubsessionResultCard: View {
    let result: SubsessionResult
    let messageID: String
    let cwd: String
    @Environment(\.disclosureTestDriver) private var disclosureDriver
    @State private var isExpanded = false

    var body: some View {
        let title = switch result.status {
        case .completed: "サブセッションからの返答"
        case .error: "サブセッションでエラー"
        case .stopped: "サブセッションを停止"
        }
        DisclosureGroup(isExpanded: $isExpanded) {
            VStack(alignment: .leading, spacing: 8) {
                if let answer = result.answer, !answer.isEmpty {
                    MarkdownTextView(text: answer, cwd: cwd)
                }
                if let error = result.error, !error.isEmpty {
                    Text(error)
                        .shioriFont(.callout)
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }
                if result.truncated == true {
                    Text("返答の一部は省略されています")
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                }
            }
            .padding(.top, 8)
        } label: {
            Label(title, systemImage: "arrow.turn.down.right")
                .shioriFont(.caption, weight: .semibold)
                .foregroundStyle(.secondary)
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.08), in: RoundedRectangle(cornerRadius: 12))
        .onAppear {
            disclosureDriver?.register(
                key: "subsession-result:\(messageID)",
                toggle: { isExpanded.toggle() },
                isExpanded: { isExpanded }
            )
        }
    }
}

struct TurnCardView: View {
    let turn: TurnItem
    var cwd: String = ""
    var provider: ProviderKind? = nil
    var subagentLinks: [SubagentLink] = []
    var subagentThreads: [ThreadItem] = []
    var onOpenSubagent: ((String) -> Void)? = nil
    @Environment(\.disclosureTestDriver) private var disclosureDriver
    @State private var copiedTurn = false
    @State private var isPromptExpanded = false
    @State private var isThoughtExpanded = false
    @State private var isActivityExpanded = false

    var body: some View {
        let fullTurn = organizeTurnEvents(turn.events, provider: provider)
        let spawnTools = subagentSpawnTools(links: subagentLinks, events: fullTurn.activity)
        let matchedToolIds = Set(spawnTools.values.map(\.id))
        let organized = {
            var remaining = fullTurn
            remaining.activity.removeAll { matchedToolIds.contains($0.id) }
            return remaining
        }()
        let errors = organized.activity.filter { $0.type == "error" }
        let activity = organized.activity.filter { $0.type != "error" }
        let fullResponseText = organized.messages.compactMap(\.text).joined()
        let incomingResult = SubsessionResult.decode(prompt: turn.prompt, messageID: turn.id)

        VStack(alignment: .leading, spacing: 12) {
            if let incomingResult {
                SubsessionResultCard(result: incomingResult, messageID: turn.id, cwd: cwd)
            } else {
                HStack {
                    Spacer(minLength: 60)
                    VStack(alignment: .leading, spacing: 7) {
                        if !turn.prompt.isEmpty {
                            let isLong = isLongPrompt(turn.prompt)
                            Text(turn.prompt)
                                .shioriFont(.body, lineSpacing: 3)
                                .textSelection(.enabled)
                                .lineLimit(isLong && !isPromptExpanded ? 6 : nil)
                                .fixedSize(horizontal: false, vertical: true)
                            if isLong {
                                Button(isPromptExpanded ? "折りたたむ" : "全文を表示") {
                                    isPromptExpanded.toggle()
                                }
                                .buttonStyle(.link)
                                .shioriFont(.caption)
                            }
                        }
                        if let attachments = turn.attachments, !attachments.isEmpty {
                            PromptAttachmentsView(attachments: attachments)
                        }
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 9)
                    .background(Color.accentColor.opacity(0.13), in: RoundedRectangle(cornerRadius: 12))
                    .contextMenu {
                        let text = ([turn.prompt] + (turn.attachments ?? []).compactMap(\.text))
                            .filter { !$0.isEmpty }.joined(separator: "\n\n")
                        if !text.isEmpty {
                            Button("指示をコピー") { copyToPasteboard(text) }
                        }
                    }
                    .frame(maxWidth: 680, alignment: .trailing)
                }
            }

            timestamp(turn.sentAt, alignment: incomingResult == nil ? .trailing : .leading)

            if turn.status == "stopped", let hint = critWaitRecoveryHint(in: turn) {
                HStack(alignment: .top, spacing: 8) {
                    Image(systemName: "eye.slash")
                        .foregroundStyle(.orange)
                    Text(hint)
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                        .textSelection(.enabled)
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(.orange.opacity(0.12), in: RoundedRectangle(cornerRadius: 9))
            }

            let fileSummary = summarizeTurnActivity(turn.events, cwd: cwd)
            let toolCount = fullTurn.activity.filter { $0.type == "tool" }.count

            if let thought = organized.thought,
               !thought.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                DisclosureGroup(isExpanded: $isThoughtExpanded) {
                    MarkdownTextView(text: thought, cwd: cwd, isSecondary: true)
                        .padding(.top, 6)
                        .padding(.leading, 10)
                        .overlay(alignment: .leading) {
                            RoundedRectangle(cornerRadius: 1)
                                .fill(Color.secondary.opacity(0.25))
                                .frame(width: 2)
                                .padding(.top, 6)
                        }
                } label: {
                    HStack(spacing: 6) {
                        Text("思考")
                            .shioriFont(.callout)
                            .foregroundStyle(.secondary)
                        if !isThoughtExpanded, let summary = extractLatestThoughtSummary(thought, maxLength: 72) {
                            Text("· \(summary)")
                                .shioriFont(.caption)
                                .foregroundStyle(.tertiary)
                                .lineLimit(1)
                                .truncationMode(.tail)
                        }
                    }
                }
                .onAppear {
                    disclosureDriver?.register(
                        key: "thought:\(turn.id)",
                        toggle: { isThoughtExpanded.toggle() },
                        isExpanded: { isThoughtExpanded }
                    )
                }
            }

            if !activity.isEmpty || organized.usage != nil || !organized.otherRaw.isEmpty {
                DisclosureGroup(isExpanded: $isActivityExpanded) {
                    activityDetails(organized, events: activity)
                        .padding(.top, 6)
                } label: {
                    Text(activitySummaryLabel(organized).map { "アクティビティ · \($0)" } ?? "アクティビティ")
                        .shioriFont(.callout)
                        .foregroundStyle(.secondary)
                }
                .onAppear {
                    disclosureDriver?.register(
                        key: "activity:\(turn.id)",
                        toggle: { isActivityExpanded.toggle() },
                        isExpanded: { isActivityExpanded }
                    )
                }
            }

            if !organized.planEntries.isEmpty {
                PlanChecklistView(entries: organized.planEntries, isRunning: turn.status == "running")
            }

            ForEach(subagentLinks) { link in
                HStack(alignment: .top) {
                    if let tool = spawnTools[link.threadId] {
                        EventRowView(event: tool, cwd: cwd, disclosureKey: "subagent-tool:\(turn.id):\(link.threadId)")
                    }
                    SubagentThreadRow(
                        link: link,
                        thread: subagentThreads.first { $0.id == link.threadId },
                        onOpen: { onOpenSubagent?($0) }
                    )
                }
            }

            if !fileSummary.isEmpty {
                TurnFileSummaryBar(summary: fileSummary)
            }

            let firstNonEmptySegmentIndex = organized.segments.firstIndex {
                !$0.messages.compactMap(\.text).joined().isEmpty
            }

            ForEach(Array(organized.segments.enumerated()), id: \.offset) { index, segment in
                if let steer = segment.steer {
                    if let messageID = steer.queueMessageId,
                       let result = SubsessionResult.decode(prompt: steer.prompt, messageID: messageID) {
                        VStack(alignment: .leading, spacing: 4) {
                            SubsessionResultCard(result: result, messageID: messageID, cwd: cwd)
                            timestamp(steer.sentAt, alignment: .leading)
                        }
                    } else {
                        steerBubble(steer)
                    }
                }

                let segmentText = segment.messages.compactMap(\.text).joined()
                if !segmentText.isEmpty {
                    if index == firstNonEmptySegmentIndex {
                        Text("回答")
                            .shioriFont(.caption, weight: .semibold)
                            .accessibilityAddTraits(.isHeader)
                            .foregroundStyle(.secondary)
                    }

                    // フェンスの途中で受信イベントが分かれても、同一区間内の回答は一度に解釈する。
                    MarkdownTextView(text: segmentText, cwd: cwd)
                }
            }

            if !fullResponseText.isEmpty {
                HStack(spacing: 10) {
                    if let usage = organized.usage {
                        Text(usage.displayText)
                            .shioriFont(.caption)
                            .foregroundStyle(.tertiary)
                    }
                    if toolCount > 0 {
                        Text("ツール \(toolCount)件")
                            .shioriFont(.caption)
                            .foregroundStyle(.tertiary)
                    }
                    Spacer(minLength: 0)
                    Button {
                        copyToPasteboard(fullResponseText)
                        copiedTurn = true
                    } label: {
                        Label(copiedTurn ? "コピー済み" : "回答をコピー", systemImage: copiedTurn ? "checkmark" : "doc.on.doc")
                            .shioriFont(.caption)
                    }
                    .buttonStyle(.borderless)
                    .foregroundStyle(.secondary)
                    .help("回答全文をクリップボードにコピー")
                    .task(id: copiedTurn) {
                        if copiedTurn {
                            try? await Task.sleep(for: .seconds(1.5))
                            if !Task.isCancelled { copiedTurn = false }
                        }
                    }
                }
                .padding(.top, 2)
            }

            ForEach(Array(errors.enumerated()), id: \.offset) { _, event in
                EventRowView(
                    event: event,
                    fallbackErrorKind: turn.resolvedErrorKind,
                    fallbackResetAt: turn.errorResetAt
                )
            }
            if errors.isEmpty && turn.status == "error" {
                EventRowView(
                    event: AgentEventItem(
                        type: "error",
                        message: turn.error ?? "実行中にエラーが発生しました",
                        kind: turn.resolvedErrorKind ?? .unknown,
                        resetAt: turn.errorResetAt
                    ),
                    fallbackErrorKind: turn.resolvedErrorKind,
                    fallbackResetAt: turn.errorResetAt
                )
            }
        }
    }

    @ViewBuilder
    private func timestamp(_ iso: String?, alignment: Alignment) -> some View {
        if let iso, let sentAt = parseISO8601Date(iso) {
            Text(sentAt.formatted(date: .omitted, time: .shortened))
                .shioriFont(.caption)
                .foregroundStyle(.secondary)
                .frame(maxWidth: .infinity, alignment: alignment)
        }
    }

    private func steerBubble(_ steer: SteerEventItem) -> some View {
        VStack(alignment: .trailing, spacing: 4) {
            HStack {
                Spacer(minLength: 60)
                VStack(alignment: .leading, spacing: 6) {
                    Label("追加指示", systemImage: "bolt.fill")
                        .shioriFont(.caption2, weight: .semibold)
                        .foregroundStyle(Color.accentColor)
                    if !steer.prompt.isEmpty {
                        Text(steer.prompt)
                            .shioriFont(.body, lineSpacing: 3)
                            .textSelection(.enabled)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    if let attachments = steer.attachments, !attachments.isEmpty {
                        PromptAttachmentsView(attachments: attachments)
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
                .background(Color.accentColor.opacity(0.11), in: RoundedRectangle(cornerRadius: 12))
                .overlay {
                    RoundedRectangle(cornerRadius: 12)
                        .strokeBorder(Color.accentColor.opacity(0.25))
                        .allowsHitTesting(false)
                }
                .contextMenu {
                    let text = ([steer.prompt] + (steer.attachments ?? []).compactMap(\.text))
                        .filter { !$0.isEmpty }.joined(separator: "\n\n")
                    if !text.isEmpty {
                        Button("指示をコピー") { copyToPasteboard(text) }
                    }
                }
                .frame(maxWidth: 680, alignment: .trailing)
            }
            timestamp(steer.sentAt, alignment: .trailing)
        }
    }

    private func activityDetails(_ organized: OrganizedTurn, events: [AgentEventItem]) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            if let usage = organized.usage {
                Text(usage.displayText)
                    .shioriFont(.caption)
                    .foregroundStyle(.secondary)
            }

            ForEach(Array(events.enumerated()), id: \.offset) { offset, event in
                EventRowView(event: event, cwd: cwd, disclosureKey: "tool:\(turn.id):\(offset)")
            }

            if !organized.otherRaw.isEmpty {
                Text(organized.otherRaw.joined(separator: "\n"))
                    .shioriFont(.caption, design: .monospaced)
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
            }

        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}


// Only structured path fields are interpreted as files; command and output text remain selectable text.
func toolFileURLs(input: JSONValue?, cwd: String) -> [URL] {
    var paths: [String] = []
    func collect(_ value: JSONValue, pathField: Bool = false) {
        switch value {
        case .object(let object):
            for key in object.keys.sorted() {
                guard let child = object[key] else { continue }
                collect(child, pathField: ["path", "image_path", "file_path"].contains(key))
            }
        case .array(let values):
            for value in values { collect(value, pathField: pathField) }
        case .string(let text):
            if pathField && !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                paths.append(text)
            } else if !pathField, let data = text.data(using: .utf8),
                      let parsed = try? JSONDecoder().decode(JSONValue.self, from: data), parsed != value {
                collect(parsed)
            }
        default: break
        }
    }
    if let input { collect(input) }
    var seen = Set<URL>()
    return paths.compactMap { path in
        guard path.hasPrefix("/") || !cwd.isEmpty else { return nil }
        let url = path.hasPrefix("/") ? URL(fileURLWithPath: path) : URL(fileURLWithPath: cwd, isDirectory: true).appendingPathComponent(path)
        let resolved = url.standardizedFileURL
        return seen.insert(resolved).inserted ? resolved : nil
    }
}

func isPreviewImage(_ url: URL) -> Bool {
    ["png", "jpg", "jpeg", "gif", "webp", "heic", "tiff", "tif", "bmp"].contains(url.pathExtension.lowercased())
}

func filePreviewError(_ url: URL) -> String? {
    guard FileManager.default.fileExists(atPath: url.path) else { return "ファイルが見つかりません" }
    guard FileManager.default.isReadableFile(atPath: url.path) else { return "ファイルを読み取れません" }
    return nil
}

private struct ToolFileView: View {
    let url: URL
    @State private var showPreview = false
    @State private var error: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(url.path).shioriFont(.caption).textSelection(.enabled)
            HStack {
                if isPreviewImage(url) {
                    Button("プレビュー") {
                        error = filePreviewError(url)
                        if error == nil {
                            if NSImage(contentsOf: url) != nil { showPreview = true }
                            else { error = "画像を読み取れません" }
                        }
                    }
                    .popover(isPresented: $showPreview) {
                        if let image = NSImage(contentsOf: url) {
                            Image(nsImage: image).resizable().scaledToFit().frame(maxWidth: 640, maxHeight: 480).padding()
                        } else {
                            Text("画像を読み取れません").padding()
                        }
                    }
                }
                Button("Finderで表示") {
                    error = filePreviewError(url)
                    if error == nil { NSWorkspace.shared.activateFileViewerSelecting([url]) }
                }
                Button("開く") {
                    error = filePreviewError(url)
                    if error == nil && !NSWorkspace.shared.open(url) { error = "ファイルを開けません" }
                }
            }.buttonStyle(.borderless)
            if let error { Text(error).shioriFont(.caption).foregroundStyle(.red) }
        }
    }
}

private struct EventRowView: View {
    let event: AgentEventItem
    var cwd: String = ""
    var disclosureKey: String? = nil
    var fallbackErrorKind: ErrorKind? = nil
    var fallbackResetAt: String? = nil
    var answeringRequestIds: Set<String> = []
    var onAnswerPermission: ((String, String) -> Void)? = nil

    var body: some View {
        switch event.type {
        case "error":
            let kind = event.kind ?? fallbackErrorKind ?? .unknown
            let resetAt = event.resetAt ?? fallbackResetAt
            HStack(alignment: .top, spacing: 8) {
                Image(systemName: "exclamationmark.circle.fill")
                    .foregroundStyle(.red)
                    .padding(.top, 2)
                VStack(alignment: .leading, spacing: 4) {
                    HStack(spacing: 6) {
                        Text(kind.label)
                            .shioriFont(.caption, weight: .semibold)
                            .foregroundStyle(.red)
                        Text(kind.rawValue)
                            .shioriFont(.caption2, design: .monospaced)
                            .foregroundStyle(.secondary)
                        if let resetAt, !resetAt.isEmpty {
                            Text("リセット: \(resetAt)")
                                .shioriFont(.caption2)
                                .foregroundStyle(.secondary)
                        }
                    }
                    Text(event.message ?? "実行中にエラーが発生しました")
                        .shioriFont(.callout)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            .padding(10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(.red.opacity(0.10), in: RoundedRectangle(cornerRadius: 8))

        case "tool":
            ToolEventRowView(event: event, cwd: cwd, disclosureKey: disclosureKey)

        case "permission":
            if event.autoApproved == true {
                let reason = event.autoApprovedReason == "allowed_list" ? "許可リスト" : event.autoApprovedReason == "turn" ? "このターンで許可済み" : "読み取り専用"
                Text("自動許可（\(reason)）: \(event.title ?? "")")
                    .shioriFont(.caption)
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
            } else {
                VStack(alignment: .leading, spacing: 10) {
                    if onAnswerPermission != nil {
                        Label("承認が必要です", systemImage: "hand.raised.fill")
                            .shioriFont(.caption, weight: .semibold)
                            .accessibilityAddTraits(.isHeader)
                    }
                    Text(event.title ?? "権限リクエスト")
                        .shioriFont(.callout, weight: .medium)
                        .textSelection(.enabled)
                    if event.decision == "timed_out" {
                        Text("承認タイムアウト")
                            .shioriFont(.caption)
                            .foregroundStyle(.red)
                    } else if let decision = event.decision {
                        Text(decision == "cancelled" ? "承認リクエスト終了" : "回答済み · \(event.options?.first { $0.optionId == decision }?.name ?? decision)")
                            .shioriFont(.caption)
                            .foregroundStyle(.secondary)
                    } else if let requestId = event.requestId, let options = event.options, let onAnswerPermission {
                        let isAnswering = answeringRequestIds.contains(requestId)
                        ViewThatFits(in: .horizontal) {
                            HStack(spacing: 8) {
                                permissionButtons(options, requestId: requestId, action: onAnswerPermission)
                            }
                            VStack(alignment: .leading, spacing: 6) {
                                permissionButtons(options, requestId: requestId, action: onAnswerPermission)
                            }
                        }
                        .disabled(isAnswering)
                        if isAnswering {
                            ProgressView("回答を送信中…")
                                .controlSize(.small)
                        }
                    } else {
                        Text("未回答").shioriFont(.caption).foregroundStyle(.secondary)
                    }
                }
                .padding(12)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(.orange.opacity(0.12), in: RoundedRectangle(cornerRadius: 9))
            }

        default:
            Text(event.line ?? event.type)
                .shioriFont(.caption)
                .foregroundStyle(.secondary)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    private func permissionButtons(_ options: [PermissionOption], requestId: String, action: @escaping (String, String) -> Void) -> some View {
        ForEach(options) { option in
            Button(option.name) { action(requestId, option.optionId) }
                .buttonStyle(.bordered)
                .help(option.name)
        }
    }
}

struct MarkdownTextView: View {
    let text: String
    let cwd: String
    var isSecondary: Bool = false

    var body: some View {
        VStack(alignment: .leading, spacing: isSecondary ? 8 : 12) {
            ForEach(parseMarkdownBlocks(text)) { block in
                if block.isCode {
                    CodeBlockCard(language: block.language, code: block.content)
                        .opacity(isSecondary ? 0.9 : 1)
                } else {
                    MarkdownRichText(content: block.content, cwd: cwd, isSecondary: isSecondary)
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// 長いコードは会話を圧迫しないよう最大高さでスクロールさせる。
func codeBlockMaxHeight(lineCount: Int) -> CGFloat? {
    lineCount > 24 ? 420 : nil
}

private func diffAttributedString(from lines: [DiffLine]) -> AttributedString {
    var result = AttributedString()
    for (idx, line) in lines.enumerated() {
        var piece = AttributedString(idx + 1 < lines.count ? line.text + "\n" : line.text)
        switch line.kind {
        case .added:
            piece.foregroundColor = Color(nsColor: .systemGreen)
            piece.backgroundColor = Color.green.opacity(0.12)
        case .removed:
            piece.foregroundColor = Color(nsColor: .systemRed)
            piece.backgroundColor = Color.red.opacity(0.12)
        case .hunkHeader:
            piece.foregroundColor = Color.accentColor
            piece.backgroundColor = Color.accentColor.opacity(0.08)
        case .fileHeader:
            piece.foregroundColor = Color.secondary
        case .meta:
            piece.foregroundColor = Color.secondary
        case .context:
            piece.foregroundColor = Color.primary
        }
        result.append(piece)
    }
    return result
}

private struct CodeBlockCard: View {
    let language: String
    let code: String
    @State private var copied = false

    @Environment(\.colorScheme) private var colorScheme

    private var codeText: some View {
        Text(highlightedCode)
            .shioriFont(.callout, design: .monospaced)
            .textSelection(.enabled)
            .padding(10)
    }

    private var highlightedCode: AttributedString {
        if isDiffLanguage(language) {
            return diffAttributedString(from: classifyDiffLines(code))
        }
        let firstLine = String(code.prefix { !$0.isNewline })
        let syntax = detectSyntaxLanguage(firstLine: firstLine, fenceLanguage: language)
        let tokens = tokenizeSyntax(code, language: syntax)
        guard !tokens.isEmpty else { return AttributedString(code) }

        var styled = AttributedString(code)
        let utf16 = code.utf16
        var utf16Index = utf16.startIndex
        var utf16Offset = 0
        let isDark = colorScheme == .dark

        func advanceUTF16(to targetOffset: Int) -> String.Index? {
            guard targetOffset >= utf16Offset else { return nil }
            let delta = targetOffset - utf16Offset
            guard let next = utf16.index(utf16Index, offsetBy: delta, limitedBy: utf16.endIndex) else { return nil }
            utf16Index = next
            utf16Offset = targetOffset
            return next.samePosition(in: code)
        }

        for token in tokens {
            guard let lower = advanceUTF16(to: token.range.location),
                  let upper = advanceUTF16(to: NSMaxRange(token.range)),
                  let start = AttributedString.Index(lower, within: styled),
                  let end = AttributedString.Index(upper, within: styled) else { continue }
            styled[start..<end].foregroundColor = Color(nsColor: syntaxColor(token.kind, isDark: isDark))
        }
        return styled
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text(language.isEmpty ? "code" : language)
                    .shioriFont(.caption2, design: .monospaced)
                    .foregroundStyle(.secondary)
                Spacer()
                Button {
                    copyToPasteboard(code)
                    copied = true
                    Task {
                        try? await Task.sleep(for: .seconds(1.5))
                        copied = false
                    }
                } label: {
                    Label(copied ? "コピー済み" : "コピー", systemImage: copied ? "checkmark" : "doc.on.doc")
                        .shioriFont(.caption2)
                }
                .buttonStyle(.borderless)
                .help("コードをクリップボードにコピー")
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 5)
            .background(Color(nsColor: .controlBackgroundColor))

            Divider()

            let lineCount = code.split(separator: "\n", omittingEmptySubsequences: false).count
            if let maxHeight = codeBlockMaxHeight(lineCount: lineCount) {
                ScrollView([.horizontal, .vertical], showsIndicators: true) {
                    codeText
                }
                .frame(maxHeight: maxHeight)
            } else {
                ScrollView(.horizontal, showsIndicators: true) {
                    codeText
                }
            }
        }
        .background(Color.primary.opacity(0.035))
        .clipShape(RoundedRectangle(cornerRadius: 6))
        .overlay(
            RoundedRectangle(cornerRadius: 6)
                .stroke(Color(nsColor: .separatorColor), lineWidth: 1)
        )
    }
}

private struct PlanChecklistView: View {
    let entries: [PlanEntry]
    let isRunning: Bool
    @State private var showAll = false

    private var completedCount: Int {
        entries.filter { $0.status == .completed }.count
    }

    var body: some View {
        let visible = showAll ? entries : Array(entries.prefix(8))
        VStack(alignment: .leading, spacing: 5) {
            HStack(spacing: 6) {
                Image(systemName: "checklist")
                    .shioriFont(.caption)
                    .foregroundStyle(.secondary)
                Text("計画")
                    .shioriFont(.caption, weight: .medium)
                    .foregroundStyle(.secondary)
                Text("\(completedCount)/\(entries.count)")
                    .shioriFont(.caption2, weight: .medium, design: .monospaced)
                    .foregroundStyle(completedCount == entries.count ? .green : .secondary)
                    .padding(.horizontal, 5)
                    .padding(.vertical, 1)
                    .background(Color.primary.opacity(0.06), in: RoundedRectangle(cornerRadius: 4))
                Spacer(minLength: 0)
                if entries.count > 8 {
                    Button(showAll ? "一部を表示" : "ほか\(entries.count - 8)件") {
                        showAll.toggle()
                    }
                    .buttonStyle(.link)
                    .shioriFont(.caption)
                }
            }
            ForEach(visible) { entry in
                HStack(alignment: .top, spacing: 7) {
                    statusIcon(for: entry.status)
                        .frame(width: 13, height: 14, alignment: .center)
                        .padding(.top, 1)
                    Text(entry.content)
                        .shioriFont(.caption, weight: entry.status == .inProgress ? .medium : .regular)
                        .foregroundStyle(entry.status == .inProgress ? .primary : .secondary)
                        .fixedSize(horizontal: false, vertical: true)
                        .textSelection(.enabled)
                    Spacer(minLength: 0)
                }
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.primary.opacity(0.03), in: RoundedRectangle(cornerRadius: 8))
        .overlay(
            RoundedRectangle(cornerRadius: 8)
                .stroke(Color(nsColor: .separatorColor).opacity(0.7), lineWidth: 1)
        )
    }

    @ViewBuilder
    private func statusIcon(for status: PlanEntryStatus) -> some View {
        switch status {
        case .completed:
            Image(systemName: "checkmark.circle.fill")
                .shioriFont(.caption)
                .foregroundStyle(.green)
        case .inProgress:
            if isRunning {
                RunningSpinner(size: 11, lineWidth: 1.8, color: .blue)
            } else {
                Image(systemName: "clock.fill")
                    .shioriFont(.caption)
                    .foregroundStyle(.blue)
            }
        case .pending:
            Image(systemName: "circle")
                .shioriFont(.caption)
                .foregroundStyle(.tertiary)
        }
    }
}

private struct TurnFileSummaryBar: View {
    let summary: TurnFileSummary
    @State private var showAllFiles = false

    private var fileHeaderLabel: String {
        let hasChanged = summary.files.contains { $0.role == .changed }
        let hasEditTarget = summary.files.contains { $0.role == .editTarget }
        if hasChanged && hasEditTarget {
            return "変更・編集対象 \(summary.files.count)件"
        }
        if hasChanged {
            return "変更 \(summary.files.count)件"
        }
        return "編集対象 \(summary.files.count)件"
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if !summary.failedToolTitles.isEmpty {
                HStack(alignment: .top, spacing: 6) {
                    Image(systemName: "xmark.circle.fill")
                        .shioriFont(.caption)
                        .foregroundStyle(.red)
                    Text("失敗 \(summary.failedToolTitles.count)件: \(summary.failedToolTitles.prefix(3).joined(separator: ", "))\(summary.failedToolTitles.count > 3 ? " ほか\(summary.failedToolTitles.count - 3)件" : "")")
                        .shioriFont(.caption)
                        .foregroundStyle(.red)
                        .lineLimit(2)
                        .textSelection(.enabled)
                }
            }

            if !summary.files.isEmpty {
                let visible = showAllFiles ? summary.files : Array(summary.files.prefix(5))
                VStack(alignment: .leading, spacing: 4) {
                    HStack(spacing: 6) {
                        Image(systemName: "doc.badge.ellipsis")
                            .shioriFont(.caption)
                            .foregroundStyle(.secondary)
                        Text(fileHeaderLabel)
                            .shioriFont(.caption, weight: .medium)
                            .foregroundStyle(.secondary)
                        if summary.files.count > 5 {
                            Button(showAllFiles ? "一部を表示" : "ほか\(summary.files.count - 5)件") {
                                showAllFiles.toggle()
                            }
                            .buttonStyle(.link)
                            .shioriFont(.caption)
                        }
                    }
                    ForEach(visible) { item in
                        HStack(spacing: 6) {
                            Text(item.role.label)
                                .shioriFont(.caption2, weight: .medium)
                                .foregroundStyle(.secondary)
                                .padding(.horizontal, 5)
                                .padding(.vertical, 1)
                                .background(Color.primary.opacity(0.06), in: RoundedRectangle(cornerRadius: 4))
                            Text(item.displayName)
                                .shioriFont(.caption, design: .monospaced)
                                .foregroundStyle(.primary)
                                .lineLimit(1)
                                .truncationMode(.middle)
                                .textSelection(.enabled)
                        }
                    }
                }
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.primary.opacity(0.03), in: RoundedRectangle(cornerRadius: 8))
        .overlay(
            RoundedRectangle(cornerRadius: 8)
                .stroke(Color(nsColor: .separatorColor).opacity(0.7), lineWidth: 1)
        )
    }
}

private struct ToolEventRowView: View {
    let event: AgentEventItem
    let cwd: String
    var disclosureKey: String? = nil
    @Environment(\.disclosureTestDriver) private var disclosureDriver
    @State private var isExpanded = false
    @State private var copiedOutput = false

    var body: some View {
        let presentation = summarizeToolEvent(event, cwd: cwd, includeOutput: isExpanded)
        DisclosureGroup(isExpanded: $isExpanded) {
            VStack(alignment: .leading, spacing: 8) {
                if let command = presentation.commandText {
                    VStack(alignment: .leading, spacing: 4) {
                        Text("コマンド").shioriFont(.caption).foregroundStyle(.secondary)
                        Text(command)
                            .shioriFont(.caption, design: .monospaced)
                            .textSelection(.enabled)
                            .padding(8)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(Color.primary.opacity(0.04), in: RoundedRectangle(cornerRadius: 6))
                    }
                }

                if !presentation.fileChanges.isEmpty {
                    ForEach(presentation.fileChanges) { change in
                        VStack(alignment: .leading, spacing: 4) {
                            HStack(spacing: 6) {
                                Text(change.displayName)
                                    .shioriFont(.caption, weight: .medium, design: .monospaced)
                                    .textSelection(.enabled)
                                if let kindLabel = change.kindLabel {
                                    Text(kindLabel)
                                        .shioriFont(.caption2)
                                        .foregroundStyle(.secondary)
                                        .padding(.horizontal, 5)
                                        .padding(.vertical, 1)
                                        .background(Color.primary.opacity(0.06), in: RoundedRectangle(cornerRadius: 4))
                                }
                                if change.diffLines != nil {
                                    Text("+\(change.addedLines)")
                                        .shioriFont(.caption2, weight: .semibold, design: .monospaced)
                                        .foregroundStyle(.green)
                                    Text("-\(change.removedLines)")
                                        .shioriFont(.caption2, weight: .semibold, design: .monospaced)
                                        .foregroundStyle(.red)
                                }
                            }
                            if let diffLines = change.diffLines {
                                toolTextScroll(Text(diffAttributedString(from: diffLines)), lineCount: diffLines.count, maxHeight: 360)
                                .background(Color.primary.opacity(0.035), in: RoundedRectangle(cornerRadius: 6))
                                .overlay(
                                    RoundedRectangle(cornerRadius: 6)
                                        .stroke(Color(nsColor: .separatorColor), lineWidth: 1)
                                )
                            } else if let preview = change.rawContentPreview {
                                toolTextScroll(preview, maxHeight: 360)
                                .background(Color.primary.opacity(0.035), in: RoundedRectangle(cornerRadius: 6))
                                .overlay(
                                    RoundedRectangle(cornerRadius: 6)
                                        .stroke(Color(nsColor: .separatorColor), lineWidth: 1)
                                )
                            }
                        }
                    }
                }

                if let editReq = presentation.editRequest {
                    VStack(alignment: .leading, spacing: 6) {
                        HStack(spacing: 6) {
                            Text(editReq.actionLabel)
                                .shioriFont(.caption, weight: .medium)
                                .foregroundStyle(.secondary)
                            Text(editReq.displayName)
                                .shioriFont(.caption, design: .monospaced)
                                .textSelection(.enabled)
                        }
                        if let target = editReq.targetText {
                            Text("対象").shioriFont(.caption2).foregroundStyle(.secondary)
                            toolTextScroll(target, maxHeight: 200)
                            .background(Color.primary.opacity(0.035), in: RoundedRectangle(cornerRadius: 6))
                        }
                        if let replacement = editReq.replacementText {
                            Text("置換後").shioriFont(.caption2).foregroundStyle(.secondary)
                            toolTextScroll(replacement, maxHeight: 200)
                            .background(Color.primary.opacity(0.035), in: RoundedRectangle(cornerRadius: 6))
                        }
                        if let content = editReq.contentText {
                            Text("内容").shioriFont(.caption2).foregroundStyle(.secondary)
                            toolTextScroll(content, maxHeight: 280)
                            .background(Color.primary.opacity(0.035), in: RoundedRectangle(cornerRadius: 6))
                        }
                    }
                }

                if let outputText = presentation.outputText {
                    VStack(alignment: .leading, spacing: 4) {
                        HStack {
                            Text("出力").shioriFont(.caption).foregroundStyle(.secondary)
                            Spacer()
                            Button {
                                copyToPasteboard(outputText)
                                copiedOutput = true
                            } label: {
                                Label(copiedOutput ? "コピー済み" : "出力をコピー", systemImage: copiedOutput ? "checkmark" : "doc.on.doc")
                                    .shioriFont(.caption2)
                            }
                            .buttonStyle(.borderless)
                            .task(id: copiedOutput) {
                                if copiedOutput {
                                    try? await Task.sleep(for: .seconds(1.5))
                                    if !Task.isCancelled { copiedOutput = false }
                                }
                            }
                        }
                        toolTextScroll(outputText, maxHeight: 320)
                        .background(Color.primary.opacity(0.035), in: RoundedRectangle(cornerRadius: 6))
                        .overlay(
                            RoundedRectangle(cornerRadius: 6)
                                .stroke(Color(nsColor: .separatorColor), lineWidth: 1)
                        )
                    }
                }

                if isExpanded, event.input != nil || event.output != nil {
                    DisclosureGroup("生データ") {
                        VStack(alignment: .leading, spacing: 6) {
                            ForEach(toolFileURLs(input: event.input, cwd: cwd), id: \.self) { url in
                                ToolFileView(url: url)
                            }
                            if let input = event.input, input != .null {
                                Text("入力").shioriFont(.caption2).foregroundStyle(.secondary)
                                toolTextScroll(input.formattedString, maxHeight: 240, padding: 6)
                            }
                            if let output = event.output, output != .null {
                                Text("出力").shioriFont(.caption2).foregroundStyle(.secondary)
                                toolTextScroll(presentation.outputText ?? output.formattedString, maxHeight: 240, padding: 6)
                            }
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.top, 4)
                    }
                    .shioriFont(.caption)
                    .foregroundStyle(.secondary)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.top, 6)
        } label: {
            HStack(spacing: 6) {
                Image(systemName: presentation.iconName)
                    .shioriFont(.caption)
                    .foregroundStyle(.secondary)
                    .frame(width: 14)
                Text(presentation.title)
                    .shioriFont(.callout, design: presentation.category == .command ? .monospaced : .default)
                    .lineLimit(1)
                    .truncationMode(.middle)
                if let subtitle = presentation.subtitle {
                    Text(subtitle)
                        .shioriFont(.caption2, design: .monospaced)
                        .foregroundStyle(.secondary)
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1)
                        .background(Color.primary.opacity(0.06), in: RoundedRectangle(cornerRadius: 4))
                }
                Spacer(minLength: 4)
                toolStatusIcon(presentation.status)
            }
        }
        .onAppear {
            if let disclosureKey {
                disclosureDriver?.register(
                    key: disclosureKey,
                    toggle: { isExpanded.toggle() },
                    isExpanded: { isExpanded }
                )
            }
        }
    }

    private func toolTextScroll(_ text: String, maxHeight: CGFloat, padding: CGFloat = 8) -> some View {
        let lineCount = text.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline).count
        return toolTextScroll(Text(text), lineCount: lineCount, maxHeight: maxHeight, padding: padding)
    }

    private func toolTextScroll(_ text: Text, lineCount: Int, maxHeight: CGFloat, padding: CGFloat = 8) -> some View {
        let scrollsVertically = codeBlockMaxHeight(lineCount: lineCount) != nil
        return ScrollView(scrollsVertically ? [.horizontal, .vertical] : .horizontal, showsIndicators: true) {
            text
                .shioriFont(.caption, design: .monospaced)
                .textSelection(.enabled)
                .padding(padding)
        }
        .frame(maxHeight: scrollsVertically ? maxHeight : nil)
    }

    @ViewBuilder
    private func toolStatusIcon(_ status: ToolVisualStatus) -> some View {
        switch status {
        case .running:
            RunningSpinner(size: 11, lineWidth: 1.8, color: .blue)
        case .pending:
            Image(systemName: "clock")
                .shioriFont(.caption)
                .foregroundStyle(.secondary)
        case .completed:
            Image(systemName: "checkmark.circle.fill")
                .shioriFont(.caption)
                .foregroundStyle(.green)
        case .failed:
            Image(systemName: "xmark.circle.fill")
                .shioriFont(.caption)
                .foregroundStyle(.red)
        }
    }
}

func copyToPasteboard(_ text: String) {
    let pb = NSPasteboard.general
    pb.clearContents()
    pb.setString(text, forType: .string)
}

// MARK: - Badges & Popovers & Sheets

struct RunningSpinner: View {
    var size: CGFloat = 12
    var lineWidth: CGFloat = 2
    var color: Color = .blue
    @State private var isSpinning = false

    var body: some View {
        ZStack {
            Circle()
                .stroke(color.opacity(0.22), lineWidth: lineWidth)
            Circle()
                .trim(from: 0, to: 0.72)
                .stroke(color, style: StrokeStyle(lineWidth: lineWidth, lineCap: .round))
                .rotationEffect(.degrees(isSpinning ? 360 : 0))
        }
        .frame(width: size, height: size)
        .onAppear {
            guard !isSpinning else { return }
            withAnimation(.linear(duration: 0.9).repeatForever(autoreverses: false)) {
                isSpinning = true
            }
        }
    }
}

struct ProjectRunningBadge: View {
    let count: Int

    var body: some View {
        HStack(spacing: 4) {
            RunningSpinner(size: 9, lineWidth: 1.8, color: .white)
            Text("\(count)")
                .monospacedDigit()
        }
        .font(.caption2.weight(.bold))
        .padding(.horizontal, 6)
        .padding(.vertical, 2)
        .background(Color.blue, in: Capsule())
        .foregroundStyle(.white)
        .accessibilityLabel("処理中 \(count)件")
        .help(count == 1
            ? "処理中のスレッドが1件あります"
            : "処理中のスレッドが\(count)件あります")
    }
}

struct RunningThreadBadge: View {
    var activity: RunningActivity?
    var thinkingStart: Date?

    var body: some View {
        let title = activity?.displayText ?? (thinkingStart == nil ? "処理中" : "思考中")
        let startedAt = activity == nil ? thinkingStart : activity?.startedAt

        HStack(spacing: 6) {
            Text(title)
                .shioriFont(.caption2, weight: .semibold, design: activity?.command == nil ? .default : .monospaced)
                .lineLimit(1)
                .truncationMode(.middle)
                .help(activity?.isWaitingReview == true ? title : (activity?.command ?? title))
            if let startedAt {
                TimelineView(.periodic(from: .now, by: 1)) { context in
                    Text(formatElapsedDuration(context.date.timeIntervalSince(startedAt)))
                        .monospacedDigit()
                }
                .fixedSize()
            }
        }
        .font(.caption2.weight(.semibold))
        .padding(.horizontal, 6)
        .padding(.vertical, 2)
        .background(activity?.isWaitingReview == true ? Color.orange.opacity(0.18) : Color.blue.opacity(0.16), in: Capsule())
        .foregroundStyle(activity?.isWaitingReview == true ? Color.primary : Color.blue)
        .accessibilityElement(children: .combine)
    }
}

struct ProjectAttentionBadge: View {
    let count: Int

    var body: some View {
        HStack(spacing: 2) {
            Image(systemName: "hand.raised.fill")
                .foregroundStyle(.orange)
            Text("\(count)")
        }
        .font(.caption2.weight(.semibold))
        .padding(.horizontal, 6)
        .padding(.vertical, 1.5)
        .background(Color.orange.opacity(0.18), in: Capsule())
        .foregroundStyle(.primary)
        .help(count == 1
            ? "承認待ちのスレッドが1件あります。開いて承認してください"
            : "承認待ちのスレッドが\(count)件あります。開いて承認してください")
    }
}

// サイドバーのタイトル行に常時見える承認待ちバッジ（決定: 承認待ちはその行で常に見える）。
struct WaitingPermissionBadge: View {
    var needsPermission = false

    var body: some View {
        HStack(spacing: 3) {
            Image(systemName: "hand.raised.fill")
                .foregroundStyle(.orange)
            Text(needsPermission ? ThreadStatus.needsPermission.label : "承認待ち")
        }
        .font(.caption2.weight(.semibold))
        .padding(.horizontal, 6)
        .padding(.vertical, 1.5)
        .background(Color.orange.opacity(0.18), in: Capsule())
        .foregroundStyle(.primary)
        .help(needsPermission ? "操作の許可が得られなかったため、実行が終了しました" : "このスレッドは権限の承認待ちです。選んで承認してください")
    }
}

private struct StatusBadge: View {
    let status: ThreadStatus

    var body: some View {
        if status == .running {
            HStack(spacing: 5) {
                RunningSpinner(size: 10, lineWidth: 1.8, color: .white)
                Text(status.label)
            }
            .shioriFont(.caption2, weight: .bold)
            .padding(.horizontal, 8)
            .padding(.vertical, 3)
            .background(Color.blue, in: Capsule())
            .foregroundStyle(.white)
        } else {
            Text(status == .waitingPermission ? "承認待ち" : status.label)
                .shioriFont(.caption2, weight: .medium)
                .padding(.horizontal, 7)
                .padding(.vertical, 3)
                .background(color.opacity(0.14), in: Capsule())
                .foregroundStyle(.primary)
        }
    }

    private var color: Color {
        switch status {
        case .draft: .secondary
        case .running: .blue
        case .idle: .green
        case .error: .red
        case .stopped: .gray
        case .waitingPermission, .needsPermission: .orange
        }
    }
}

private struct PermissionPopupOverlay: View {
    let store: AppStore

    var body: some View {
        let popups = store.visiblePermissionPopups
        if !popups.isEmpty {
            let cards = VStack(alignment: .trailing, spacing: 10) {
                ForEach(popups) { popup in
                    PermissionPopupCard(popup: popup, store: store)
                        .transition(.move(edge: .trailing).combined(with: .opacity))
                }
            }
            Group {
                if popups.count > 2 {
                    ScrollView {
                        cards
                    }
                    .frame(maxHeight: 460)
                } else {
                    cards
                }
            }
            .padding(.top, 12)
            .padding(.trailing, 14)
            .animation(.easeOut(duration: 0.2), value: popups.map(\.id))
            .zIndex(50)
        }
    }
}

private struct PermissionPopupCard: View {
    let popup: PendingPermissionRequest
    let store: AppStore
    @State private var showsCommandCandidates = false
    @AppStorage("fontSize") private var fontSize: Double = 13

    var body: some View {
        let approveOption = resolveApprovalOption(in: popup.options)
        let rejectOption = resolveRejectionOption(in: popup.options)
        let isAnswering = store.answeringRequestIds.contains(popup.requestId)
        let contextLabel: String = {
            if let project = popup.projectName, !project.isEmpty {
                return "\(project) · \(popup.threadTitle)"
            }
            return popup.threadTitle
        }()

        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Image(systemName: "hand.raised.fill")
                    .foregroundStyle(.orange)
                    .shioriFont(.callout)
                Text("承認依頼")
                    .shioriFont(.callout, weight: .bold)
                Text(popup.provider.rawValue)
                    .shioriFont(.caption2, weight: .semibold)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 1.5)
                    .background(Color.orange.opacity(0.16), in: Capsule())
                    .foregroundStyle(.orange)
                Spacer(minLength: 4)
                Button {
                    store.dismissPermissionPopup(id: popup.id)
                } label: {
                    Image(systemName: "xmark")
                        .shioriFont(.caption, weight: .semibold)
                        .foregroundStyle(.secondary)
                        .frame(width: 20, height: 20)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .help("このポップアップを閉じる")
            }

            Button {
                store.selectThread(popup.threadId, focusPrompt: false)
            } label: {
                HStack(spacing: 4) {
                    Text(contextLabel)
                        .shioriFont(.caption, weight: .medium)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                    if store.selectedThreadId != popup.threadId {
                        Image(systemName: "arrow.up.right")
                            .shioriFont(.caption2)
                            .foregroundStyle(.tertiary)
                    }
                }
            }
            .buttonStyle(.plain)
            .help(store.selectedThreadId == popup.threadId ? "現在開いているセッション" : "このセッションを開く")

            PermissionMessageView(
                text: popup.title,
                pointSize: shioriFontPointSize(.callout, fontSize: fontSize)
            )
            .frame(height: 64 * fontSize / 13)

            if isAnswering {
                HStack(spacing: 6) {
                    ProgressView()
                        .controlSize(.small)
                    Text("回答を送信中…")
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                }
            } else {
                HStack(spacing: 8) {
                    if let approveOption {
                        Button("承認") {
                            store.answerPermission(
                                threadId: popup.threadId,
                                turnId: popup.turnId,
                                requestId: popup.requestId,
                                optionId: approveOption.optionId
                            )
                        }
                        .buttonStyle(.borderedProminent)
                        .tint(.orange)
                        .controlSize(.small)
                        .help(approveOption.name)
                    }
                    if let rejectOption {
                        Button("拒否") {
                            store.answerPermission(
                                threadId: popup.threadId,
                                turnId: popup.turnId,
                                requestId: popup.requestId,
                                optionId: rejectOption.optionId
                            )
                        }
                        .buttonStyle(.bordered)
                        .controlSize(.small)
                        .help(rejectOption.name)
                    }
                    if approveOption == nil && rejectOption == nil {
                        ForEach(popup.options.prefix(2)) { option in
                            Button(option.name) {
                                store.answerPermission(
                                    threadId: popup.threadId,
                                    turnId: popup.turnId,
                                    requestId: popup.requestId,
                                    optionId: option.optionId
                                )
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.small)
                        }
                    }
                    if !popup.commandCandidates.isEmpty {
                        Button("許可リストに登録") { showsCommandCandidates = true }
                            .buttonStyle(.bordered)
                            .controlSize(.small)
                            .popover(isPresented: $showsCommandCandidates) {
                                PermissionCommandCandidatesView(
                                    candidates: popup.commandCandidates,
                                    store: store,
                                    close: { showsCommandCandidates = false }
                                )
                            }
                    }
                    Spacer(minLength: 4)
                    Button("閉じる") {
                        store.dismissPermissionPopup(id: popup.id)
                    }
                    .buttonStyle(.borderless)
                    .controlSize(.small)
                    .foregroundStyle(.secondary)
                }
            }
        }
        .padding(12)
        .frame(width: 340, alignment: .leading)
        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 12))
        .overlay {
            RoundedRectangle(cornerRadius: 12)
                .strokeBorder(Color.orange.opacity(0.45), lineWidth: 1)
                .allowsHitTesting(false)
        }
        .shadow(color: .black.opacity(0.18), radius: 12, y: 4)
    }
}

struct PermissionMessageView: NSViewRepresentable {
    let text: String
    let pointSize: CGFloat

    func makeNSView(context: Context) -> NSScrollView {
        let scroll = NSTextView.scrollableTextView()
        scroll.hasVerticalScroller = true
        scroll.autohidesScrollers = true
        scroll.drawsBackground = false
        if let view = scroll.documentView as? NSTextView {
            view.isEditable = false
            view.isSelectable = true
            view.drawsBackground = false
            view.textContainer?.lineFragmentPadding = 0
            view.setAccessibilityLabel("承認依頼の全文")
        }
        return scroll
    }

    func updateNSView(_ scroll: NSScrollView, context: Context) {
        guard let view = scroll.documentView as? NSTextView else { return }
        if view.string != text { view.string = text }
        view.font = .systemFont(ofSize: pointSize, weight: .medium)
        view.textColor = .labelColor
    }
}

private struct PermissionCommandCandidatesView: View {
    let candidates: [String]
    let store: AppStore
    let close: () -> Void
    @State private var selection: Set<Int> = []
    @State private var isSaving = false
    @State private var didSave = false
    @State private var errorMessage: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("登録候補")
                .shioriFont(.headline)
            ScrollView {
                VStack(alignment: .leading, spacing: 8) {
                    ForEach(candidates.indices, id: \.self) { index in
                        Toggle(isOn: Binding(
                            get: { selection.contains(index) },
                            set: { selected in
                                if selected {
                                    selection.insert(index)
                                } else {
                                    selection.remove(index)
                                }
                            }
                        )) {
                            Text(candidates[index])
                                .shioriFont(.callout, design: .monospaced)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                        .toggleStyle(.checkbox)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .frame(maxHeight: 240)
            .disabled(isSaving || didSave)
            Text("完全一致で登録し、次のターンからこのマシンの全プロジェクトに適用します。コマンド置換やリダイレクトなどを含む実行は引き続き個別承認が必要です。")
                .shioriFont(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            if let errorMessage {
                Text(errorMessage)
                    .shioriFont(.caption)
                    .foregroundStyle(.red)
            }
            HStack {
                if didSave {
                    Label("登録しました", systemImage: "checkmark")
                        .foregroundStyle(.secondary)
                }
                Spacer()
                Button(didSave ? "閉じる" : "キャンセル", action: close)
                    .disabled(isSaving)
                    .keyboardShortcut(.cancelAction)
                if !didSave {
                    Button(isSaving ? "登録中…" : "登録") {
                        let commands = selection.sorted().map { candidates[$0] }
                        isSaving = true
                        Task { await register(commands) }
                    }
                    .buttonStyle(.borderedProminent)
                    .disabled(selection.isEmpty || isSaving)
                }
            }
        }
        .padding(14)
        .frame(width: 420)
    }

    private func register(_ commands: [String]) async {
        defer { isSaving = false }
        errorMessage = nil
        do {
            try await store.addExactApprovalCommands(commands)
            didSave = true
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}

private struct CoreStatusPopoverView: View {
    let store: AppStore

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("コアの状態")
                    .font(.headline)
                Spacer()
                Button("更新") {
                    Task { await store.loadCoreStatus() }
                }
            }
            if let status = store.coreStatus {
                VStack(alignment: .leading, spacing: 6) {
                    coreStatusRow("状態ディレクトリ", value: status.stateRoot, selectable: true)
                    coreStatusRow("マシン ID", value: status.machineId, selectable: true)
                    coreStatusRow("バージョン", value: status.version, selectable: false)
                    coreStatusRow(
                        "スレッド",
                        value: "自マシン \(status.ownThreads) / 他マシン \(status.otherThreads) / アーカイブ \(status.archivedThreads)",
                        selectable: false
                    )
                    coreStatusRow("実行中スレッド", value: "\(status.activeThreads)", selectable: false)
                    coreStatusRow("webhook", value: status.webhookConfigured ? "設定あり" : "未設定", selectable: false)
                    coreStatusRow("serve.lock", value: status.serveLockHeld ? "保持されています" : "未保持", selectable: false)
                }
                Text("このディレクトリは GUI と CLI（shiori status）で共通です。スレッドの見え方が不一致なときはまずここを照合してください。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            } else {
                Text("状態を取得できません")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            if !store.recentCoreWarnings.isEmpty {
                Divider()
                Text("コアのログ（直近 \(store.recentCoreWarnings.count) 行）")
                    .font(.subheadline.weight(.semibold))
                ScrollView {
                    VStack(alignment: .leading, spacing: 4) {
                        ForEach(Array(store.recentCoreWarnings.suffix(8).enumerated()), id: \.offset) { _, line in
                            Text(line)
                                .font(.caption.monospaced())
                                .foregroundStyle(.secondary)
                                .textSelection(.enabled)
                                .frame(maxWidth: .infinity, alignment: .leading)
                        }
                    }
                }
                .frame(maxHeight: 140)
            }
        }
        .padding(14)
        .frame(width: 380)
        .onAppear {
            Task { await store.loadCoreStatus() }
        }
    }

    private func coreStatusRow(_ title: String, value: String, selectable: Bool) -> some View {
        HStack(alignment: .firstTextBaseline) {
            Text(title)
                .font(.caption)
                .foregroundStyle(.secondary)
                .frame(width: 110, alignment: .leading)
            Text(value)
                .font(selectable ? .caption.monospaced() : .caption)
                .foregroundStyle(selectable ? .primary : .secondary)
                .textSelection(.enabled)
                .lineLimit(2)
                .truncationMode(.middle)
                .help(value)
            Spacer(minLength: 0)
        }
    }
}

private func quotaRemainingPercentText(_ remaining: Double) -> String {
    if remaining > 0 && remaining < 0.1 { return "0.1% 未満" }
    return (remaining / 100).formatted(.percent.precision(.fractionLength(0...1)))
}

private struct QuotaWarningLabel: View {
    let remaining: Double
    var modelLabel = "選択中のモデル"

    var body: some View {
        let amount = quotaRemainingPercentText(remaining)
        Label(
            remaining == 0 ? "\(modelLabel)の利用枠は残り 0% です。実行できません。" : "\(modelLabel)の利用枠は残り \(amount) です。",
            systemImage: remaining == 0 ? "exclamationmark.octagon.fill" : "exclamationmark.triangle.fill"
        )
        .shioriFont(.caption)
        .foregroundStyle(remaining == 0 ? Color.red : Color.orange)
    }
}

private struct QuotaSummaryButton: View {
    let store: AppStore
    let tool: String
    @State private var showsDetails = false

    var body: some View {
        let remaining = store.quotaSnapshots[tool]?.rows.compactMap(\.remaining).min()
        let amount = remaining.map(quotaRemainingPercentText) ?? "—"

        Button {
            showsDetails.toggle()
        } label: {
            Text("残り \(amount)")
                .shioriFont(.caption)
                .monospacedDigit()
                .fixedSize()
        }
        .buttonStyle(.borderless)
        .help("利用枠の詳細を表示して更新")
        .popover(isPresented: $showsDetails, arrowEdge: .bottom) {
            VStack(alignment: .leading, spacing: 0) {
                if store.isLoadingQuota(tool: tool) {
                    ProgressView("更新中")
                        .controlSize(.small)
                        .shioriFont(.caption)
                        .padding([.top, .horizontal], 16)
                }
                QuotaCardView(store: store, tool: tool)
            }
            .frame(width: 390)
            .task { await store.loadQuota(tool: tool) }
        }
    }
}

private struct QuotaOverviewView: View {
    let store: AppStore
    let close: () -> Void

    private var tools: [String] {
        let available = Set(store.quotaSnapshots.keys).union(store.quotaProviderErrors.keys)
        let order = ["codex", "opencode", "agy", "grokbot"]
        return order.filter { available.contains($0) } + available.subtracting(order).sorted()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack(spacing: 12) {
                Label("AI 利用枠", systemImage: "chart.bar")
                    .shioriFont(.title2, weight: .semibold)
                    .accessibilityAddTraits(.isHeader)
                Spacer()
                if store.isLoadingQuota() {
                    ProgressView("更新中")
                        .controlSize(.small)
                        .shioriFont(.caption)
                }
                Button {
                    Task { await store.loadQuota() }
                } label: {
                    Label("更新", systemImage: "arrow.clockwise")
                }
                .disabled(store.isLoadingQuota())
                Button("閉じる", action: close)
                    .keyboardShortcut(.cancelAction)
            }

            if let error = store.quotaError {
                Label(store.quotaSnapshots.isEmpty ? error : "更新できなかったため、前回の値を表示中", systemImage: "exclamationmark.circle")
                    .shioriFont(.caption)
                    .foregroundStyle(.orange)
                    .help(error)
            }

            if tools.isEmpty {
                if !store.isLoadingQuota() && store.quotaError == nil {
                    Text("利用枠の取得履歴がありません")
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                }
            } else {
                ScrollView {
                    LazyVGrid(
                        columns: Array(repeating: GridItem(.flexible(), spacing: 16, alignment: .topLeading), count: 2),
                        spacing: 16
                    ) {
                        ForEach(tools, id: \.self) { tool in
                            QuotaCardView(store: store, tool: tool)
                        }
                    }
                }
            }
        }
        .padding(24)
        .frame(maxWidth: 1160)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
        .background(Color(nsColor: .windowBackgroundColor))
        .accessibilityElement(children: .contain)
        .accessibilityLabel("AI 利用枠")
    }
}

private struct QuotaCardView: View {
    let store: AppStore
    let tool: String

    var body: some View {
        let snapshot = store.quotaSnapshots[tool]
        return VStack(alignment: .leading, spacing: 9) {
            HStack {
                Text(toolName(tool))
                    .shioriFont(.headline, weight: .semibold)
                Spacer()
                if let snapshot {
                    Text("取得 \(formatDate(snapshot.fetchedAt))")
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                }
            }
            if let error = store.quotaProviderErrors[tool] {
                Label(snapshot == nil ? "取得できませんでした" : "更新できなかったため、前回の値を表示中", systemImage: "exclamationmark.circle")
                    .shioriFont(.caption)
                    .foregroundStyle(.orange)
                    .help(error)
            }
            if let snapshot {
                ForEach(snapshot.rows) { row in quotaRow(row) }
            }
        }
        .padding(16)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 9))
    }

    private func quotaRow(_ row: QuotaRow) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack {
                if row.window != "-" {
                    Text(windowName(row.window))
                        .shioriFont(.subheadline, weight: .medium)
                }
                if let remaining = row.remaining {
                    Spacer()
                    Text("残り \(quotaRemainingPercentText(remaining))")
                        .shioriFont(.subheadline, weight: .semibold)
                        .monospacedDigit()
                } else {
                    Text(row.note == "disabled" ? "利用対象外" : "利用枠なし")
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                }
            }
            if let remaining = row.remaining {
                ProgressView(value: min(max(remaining, 0), 100), total: 100)
                    .tint(quotaColor(remaining))
                    .accessibilityLabel("残り利用枠")
            }
            let now = Date()
            let resetDate = row.reset.flatMap(parseISO8601Date)
            let timeLeft = quotaTimeLeftPercent(for: row, now: now)
            if row.reset != nil || timeLeft != nil {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    if let reset = row.reset {
                        if let resetDate {
                            Text("リセット \(formatDate(resetDate))（\(quotaRemainingTimeText(until: resetDate, now: now))）")
                                .shioriFont(.caption)
                                .foregroundStyle(.secondary)
                        } else {
                            Text("リセット \(reset)")
                                .shioriFont(.caption)
                                .foregroundStyle(.secondary)
                        }
                    }
                    if let timeLeft {
                        Spacer(minLength: 8)
                        Text("残り時間 \((timeLeft / 100).formatted(.percent.precision(.fractionLength(0...1))))")
                            .shioriFont(.caption)
                            .foregroundStyle(.secondary)
                            .monospacedDigit()
                    }
                }
            }
            if let note = row.note, !note.isEmpty, note != "live", note != "disabled" {
                Text(sourceNote(note))
                    .shioriFont(.caption)
                    .foregroundStyle(.secondary)
            }
        }
    }

    private func toolName(_ tool: String) -> String {
        switch tool {
        case "codex": "Codex"
        case "opencode": "OpenCode Go"
        case "agy": "Antigravity"
        case "grokbot": "Grok Bot"
        default: tool
        }
    }

    private func windowName(_ window: String) -> String {
        if window.hasPrefix("gemini-") {
            return "Gemini · \(windowName(String(window.dropFirst("gemini-".count))))"
        }
        if window.hasPrefix("3p-") {
            return "Claude / GPT · \(windowName(String(window.dropFirst("3p-".count))))"
        }
        if let amount = Int(window.dropLast()) {
            if window.hasSuffix("h") { return "\(amount)時間" }
            if window.hasSuffix("m") { return "\(amount)分" }
        }
        return switch window {
        case "weekly": "週間"
        case "monthly": "月間"
        case "unknown": "期間不明"
        default: window
        }
    }

    private func sourceNote(_ note: String) -> String {
        if note.hasPrefix("last seen at ") { return "履歴の値 \(note.dropFirst("last seen at ".count))" }
        if note.hasPrefix("bot read ") { return "Bot の確認値 \(note.dropFirst("bot read ".count))" }
        if note.hasPrefix("stale, bot read ") { return "Bot の過去の確認値 \(note.dropFirst("stale, bot read ".count))" }
        return note
    }

    private func quotaColor(_ remaining: Double) -> Color {
        if remaining <= 15 { return .red }
        if remaining <= 35 { return .orange }
        return .accentColor
    }

    private func formatDate(_ date: Date) -> String {
        date.formatted(date: .abbreviated, time: .shortened)
    }
}

func quotaRemainingTimeText(until resetDate: Date, now: Date = .now) -> String {
    let remaining = resetDate.timeIntervalSince(now)
    guard remaining > 0 else { return "経過済み" }
    let totalMinutes = max(1, Int(ceil(remaining / 60)))
    if totalMinutes >= 1440 {
        let days = totalMinutes / 1440
        let hours = (totalMinutes % 1440) / 60
        return hours > 0 ? "あと\(days)日\(hours)時間" : "あと\(days)日"
    }
    if totalMinutes >= 60 {
        let hours = totalMinutes / 60
        let minutes = totalMinutes % 60
        return minutes > 0 ? "あと\(hours)時間\(minutes)分" : "あと\(hours)時間"
    }
    return "あと\(totalMinutes)分"
}

func quotaWindowDurationSeconds(window: String, resetDate: Date, calendar: Calendar = .current) -> TimeInterval? {
    let stripped: String
    if window.hasPrefix("gemini-") {
        stripped = String(window.dropFirst("gemini-".count))
    } else if window.hasPrefix("3p-") {
        stripped = String(window.dropFirst("3p-".count))
    } else {
        stripped = window
    }
    switch stripped {
    case "weekly":
        return 168 * 3600
    case "monthly":
        guard let previous = calendar.date(byAdding: .month, value: -1, to: resetDate) else { return nil }
        let interval = resetDate.timeIntervalSince(previous)
        return interval > 0 ? interval : nil
    default:
        if stripped.hasSuffix("h"), let hours = Int(stripped.dropLast()), hours > 0 {
            return TimeInterval(hours * 3600)
        }
        if stripped.hasSuffix("m"), let minutes = Int(stripped.dropLast()), minutes > 0 {
            return TimeInterval(minutes * 60)
        }
        return nil
    }
}

func quotaTimeLeftPercent(for row: QuotaRow, now: Date = .now, calendar: Calendar = .current) -> Double? {
    guard row.note != "disabled" else { return nil }
    if let reset = row.reset,
       let resetDate = parseISO8601Date(reset),
       let duration = quotaWindowDurationSeconds(window: row.window, resetDate: resetDate, calendar: calendar) {
        let remaining = max(0, resetDate.timeIntervalSince(now))
        return min(max((remaining / duration) * 100, 0), 100)
    }
    return row.timeLeft.map { min(max($0, 0), 100) }
}

private struct ProjectEditorSheet: View {
    let store: AppStore
    let existing: ProjectItem?
    @Environment(\.dismiss) private var dismiss

    @State private var name: String
    @State private var cwd: String
    @State private var additionalDirs: [String]
    @State private var isSaving = false
    @State private var errorMessage: String?
    @State private var showRemoveConfirm = false

    init(store: AppStore, existing: ProjectItem?, initialCwd: String) {
        self.store = store
        self.existing = existing
        let resolvedCwd = existing?.cwd ?? initialCwd
        let fallbackName = URL(fileURLWithPath: resolvedCwd).lastPathComponent
        _name = State(initialValue: existing?.name ?? (fallbackName.isEmpty ? resolvedCwd : fallbackName))
        _cwd = State(initialValue: resolvedCwd)
        _additionalDirs = State(initialValue: existing?.additionalDirs ?? [])
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text(existing == nil ? "プロジェクトを追加" : "プロジェクト設定")
                .shioriFont(.title3, weight: .bold)

            if let errorMessage {
                Text(errorMessage)
                    .shioriFont(.caption)
                    .foregroundStyle(.red)
                    .textSelection(.enabled)
            }

            Form {
                TextField("プロジェクト名", text: $name)
                LabeledContent("作業ディレクトリ") {
                    HStack {
                        TextField("", text: $cwd)
                            .labelsHidden()
                        Button("選択…") {
                            let panel = NSOpenPanel()
                            panel.canChooseDirectories = true
                            panel.canChooseFiles = false
                            panel.allowsMultipleSelection = false
                            if FileManager.default.fileExists(atPath: cwd) {
                                panel.directoryURL = URL(fileURLWithPath: cwd)
                            }
                            if panel.runModal() == .OK, let url = panel.url {
                                cwd = url.path
                                if name.trimmingCharacters(in: .whitespaces).isEmpty || existing == nil {
                                    name = url.lastPathComponent
                                }
                            }
                        }
                    }
                }

                Section("追加ディレクトリ（codex / agy / claude / cursor は --add-dir で渡されます）") {
                    if additionalDirs.isEmpty {
                        Text("なし")
                            .shioriFont(.caption)
                            .foregroundStyle(.secondary)
                    } else {
                        ForEach(additionalDirs, id: \.self) { dir in
                            HStack(spacing: 8) {
                                Text(dir)
                                    .shioriFont(.caption, design: .monospaced)
                                    .lineLimit(1)
                                    .truncationMode(.middle)
                                    .help(dir)
                                Spacer()
                                Button(role: .destructive) {
                                    additionalDirs.removeAll { $0 == dir }
                                } label: {
                                    Image(systemName: "trash")
                                }
                                .buttonStyle(.borderless)
                                .help("追加ディレクトリから削除")
                            }
                        }
                    }
                    Button("追加ディレクトリを選択…") {
                        let panel = NSOpenPanel()
                        panel.canChooseDirectories = true
                        panel.canChooseFiles = false
                        panel.allowsMultipleSelection = true
                        if panel.runModal() == .OK {
                            let primaryNorm = normalizeDirectoryPath(cwd)
                            for url in panel.urls {
                                let norm = normalizeDirectoryPath(url.path)
                                if norm != primaryNorm && !additionalDirs.contains(where: { normalizeDirectoryPath($0) == norm }) {
                                    additionalDirs.append(url.path)
                                }
                            }
                        }
                    }
                }
            }
            .formStyle(.grouped)

            HStack {
                if existing != nil {
                    Button("プロジェクト登録を解除", role: .destructive) {
                        showRemoveConfirm = true
                    }
                }
                Spacer()
                Button("キャンセル") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Button(existing == nil ? "追加" : "保存") {
                    isSaving = true
                    errorMessage = nil
                    Task {
                        let err = await store.saveProject(
                            id: existing?.id,
                            name: name.trimmingCharacters(in: .whitespacesAndNewlines),
                            cwd: cwd.trimmingCharacters(in: .whitespacesAndNewlines),
                            additionalDirs: additionalDirs
                        )
                        isSaving = false
                        if let err {
                            errorMessage = err
                        } else {
                            dismiss()
                        }
                    }
                }
                .buttonStyle(.borderedProminent)
                .keyboardShortcut(.defaultAction)
                .disabled(isSaving || cwd.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
        .padding(18)
        .frame(width: 540, height: 380)
        .confirmationDialog("このプロジェクトの登録を解除しますか？", isPresented: $showRemoveConfirm) {
            Button("登録を解除", role: .destructive) {
                if let existing {
                    Task {
                        if let err = await store.deleteProject(id: existing.id) {
                            errorMessage = err
                        } else {
                            dismiss()
                        }
                    }
                }
            }
            Button("キャンセル", role: .cancel) {}
        } message: {
            Text("スレッドやローカルファイルは削除されません。")
        }
    }
}

private struct RenameThreadSheet: View {
    @Bindable var store: AppStore
    let thread: ThreadItem
    @Environment(\.dismiss) private var dismiss

    @State private var title: String
    @State private var isSaving = false
    @State private var errorMessage: String?
    @FocusState private var isTitleFocused: Bool

    init(store: AppStore, thread: ThreadItem) {
        self.store = store
        self.thread = thread
        _title = State(initialValue: thread.title)
    }

    private var normalizedTitle: String {
        ThreadItem.normalizeTitle(title)
    }

    private var trimmedLength: Int {
        ThreadItem.trimmedTitleLength(title)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 8) {
                Text("セッション名を変更")
                    .shioriFont(.title3, weight: .bold)
                Text("#\(thread.displayShortId)")
                    .shioriFont(.caption, weight: .medium, design: .monospaced)
                    .foregroundStyle(.secondary)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(Color.secondary.opacity(0.12), in: Capsule())
            }

            if let errorMessage {
                Text(errorMessage)
                    .shioriFont(.caption)
                    .foregroundStyle(.red)
                    .textSelection(.enabled)
            }

            VStack(alignment: .leading, spacing: 6) {
                TextField("セッション名", text: $title)
                    .textFieldStyle(.roundedBorder)
                    .focused($isTitleFocused)
                    .onSubmit {
                        submit()
                    }
                    .accessibilityLabel("セッション名")

                HStack {
                    if trimmedLength > ThreadItem.maxTitleLength {
                        Text("\(trimmedLength) / \(ThreadItem.maxTitleLength)文字（保存時に先頭\(ThreadItem.maxTitleLength)文字までになります）")
                            .foregroundStyle(.orange)
                    } else {
                        Text("\(trimmedLength) / \(ThreadItem.maxTitleLength)文字")
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                }
                .shioriFont(.caption)
                .monospacedDigit()
            }

            HStack {
                Spacer()
                Button("キャンセル") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                    .disabled(isSaving)
                Button("保存") {
                    submit()
                }
                .buttonStyle(.borderedProminent)
                .keyboardShortcut(.defaultAction)
                .disabled(isSaving || normalizedTitle.isEmpty)
            }
        }
        .padding(18)
        .frame(width: 440)
        .onAppear {
            isTitleFocused = true
        }
    }

    private func submit() {
        let next = normalizedTitle
        guard !isSaving, !next.isEmpty else { return }
        if next == thread.title {
            dismiss()
            return
        }
        isSaving = true
        errorMessage = nil
        Task {
            let err = await store.renameThread(id: thread.id, title: next)
            isSaving = false
            if let err {
                errorMessage = err
            } else {
                dismiss()
            }
        }
    }
}

private struct ModelPickerButton: View {
    @Binding var selection: String
    let options: [ModelOption]
    let recentIds: [String]
    let isLoading: Bool
    let disabled: Bool
    var onClose: ((Bool) -> Void)? = nil
    let onSelect: (String) -> Void

    @State private var isPresented = false
    @State private var searchQuery = ""
    @State private var highlightedId: String?
    @State private var didSelectInSession = false
    @State private var previousWindow: NSWindow?
    @State private var previousResponder: NSResponder?
    @State private var searchFocusTrigger = 0

    private var selectedLabel: String {
        if let found = options.first(where: { $0.id == selection }) {
            return found.label
        }
        if !selection.isEmpty {
            return selection
        }
        return isLoading ? "モデル読み込み中…" : "モデルなし"
    }

    var body: some View {
        Button {
            if !isPresented {
                previousWindow = NSApp.keyWindow
                previousResponder = NSApp.keyWindow?.firstResponder
                didSelectInSession = false
                searchQuery = ""
                let ordered = orderModelOptions(options, recentIds: recentIds, query: "")
                let flat = ordered.recent + ordered.others
                highlightedId = flat.contains(where: { $0.id == selection }) ? selection : flat.first?.id
            }
            isPresented.toggle()
        } label: {
            HStack(spacing: 6) {
                Text(selectedLabel)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .foregroundStyle(selection.isEmpty ? .secondary : .primary)
                Spacer(minLength: 4)
                Image(systemName: "chevron.up.chevron.down")
                    .shioriFont(.caption2)
                    .foregroundStyle(.secondary)
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 4)
            .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 6))
            .overlay(
                RoundedRectangle(cornerRadius: 6)
                    .stroke(Color.secondary.opacity(0.35), lineWidth: 1)
            )
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(disabled || options.isEmpty)
        .accessibilityLabel("モデル")
        .accessibilityValue(selectedLabel)
        .help(selection.isEmpty ? "モデルを選択" : "モデル: \(selectedLabel)")
        .popover(isPresented: $isPresented, arrowEdge: .bottom) {
            popoverContent
        }
        .onChange(of: isPresented) { wasPresented, nowPresented in
            if wasPresented && !nowPresented {
                let selected = didSelectInSession
                let win = previousWindow
                let responder = previousResponder
                previousWindow = nil
                previousResponder = nil
                didSelectInSession = false
                DispatchQueue.main.async {
                    if let win {
                        win.makeKey()
                        if let responder {
                            win.makeFirstResponder(responder)
                        }
                    }
                    onClose?(selected)
                }
            }
        }
    }

    private func selectOption(_ id: String) {
        selection = id
        didSelectInSession = true
        onSelect(id)
        isPresented = false
    }

    private func moveHighlight(delta: Int, in flat: [ModelOption]) {
        guard !flat.isEmpty else {
            highlightedId = nil
            return
        }
        if let current = highlightedId, let idx = flat.firstIndex(where: { $0.id == current }) {
            let nextIdx = min(max(idx + delta, 0), flat.count - 1)
            highlightedId = flat[nextIdx].id
        } else {
            highlightedId = delta >= 0 ? flat.first?.id : flat.last?.id
        }
    }

    private func commitHighlighted(in flat: [ModelOption]) {
        if let current = highlightedId, flat.contains(where: { $0.id == current }) {
            selectOption(current)
        } else if let first = flat.first {
            selectOption(first.id)
        }
    }

    private var popoverContent: some View {
        let ordered = orderModelOptions(options, recentIds: recentIds, query: searchQuery)
        let flat = ordered.recent + ordered.others
        return VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Image(systemName: "magnifyingglass")
                    .shioriFont(.caption)
                    .foregroundStyle(.secondary)
                PopoverSearchField(
                    text: $searchQuery,
                    placeholder: "モデルを絞り込み…",
                    focusTrigger: searchFocusTrigger,
                    onMoveDown: { moveHighlight(delta: 1, in: flat) },
                    onMoveUp: { moveHighlight(delta: -1, in: flat) },
                    onSubmit: { commitHighlighted(in: flat) },
                    onCancel: { isPresented = false }
                )
                .frame(height: 20)
                if !searchQuery.isEmpty {
                    Button {
                        searchQuery = ""
                        searchFocusTrigger += 1
                    } label: {
                        Image(systemName: "xmark.circle.fill")
                            .foregroundStyle(.secondary)
                    }
                    .buttonStyle(.plain)
                    .help("絞り込みをクリア")
                }
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 6)
            .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 6))
            .overlay(
                RoundedRectangle(cornerRadius: 6)
                    .stroke(Color.secondary.opacity(0.25), lineWidth: 1)
            )

            if ordered.isEmpty {
                Text("一致するモデルがありません")
                    .shioriFont(.caption)
                    .foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .center)
            } else {
                ScrollViewReader { proxy in
                    ScrollView {
                        LazyVStack(alignment: .leading, spacing: 2) {
                            if !ordered.recent.isEmpty {
                                Text("最近使ったモデル")
                                    .shioriFont(.caption2, weight: .semibold)
                                    .foregroundStyle(.secondary)
                                    .padding(.horizontal, 8)
                                    .padding(.top, 2)
                                    .padding(.bottom, 2)
                                ForEach(ordered.recent) { option in
                                    optionRow(option)
                                        .id(option.id)
                                }
                                if !ordered.others.isEmpty {
                                    Divider()
                                        .padding(.vertical, 4)
                                    Text("すべてのモデル")
                                        .shioriFont(.caption2, weight: .semibold)
                                        .foregroundStyle(.secondary)
                                        .padding(.horizontal, 8)
                                        .padding(.bottom, 2)
                                }
                            }
                            ForEach(ordered.others) { option in
                                optionRow(option)
                                    .id(option.id)
                            }
                        }
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .onChange(of: highlightedId) { _, target in
                        if let target {
                            withAnimation(.easeOut(duration: 0.08)) {
                                proxy.scrollTo(target, anchor: .center)
                            }
                        }
                    }
                }
            }
        }
        .padding(10)
        .frame(width: 340, height: 340, alignment: .topLeading)
        .onKeyPress(.downArrow) {
            moveHighlight(delta: 1, in: flat)
            return .handled
        }
        .onKeyPress(.upArrow) {
            moveHighlight(delta: -1, in: flat)
            return .handled
        }
        .onKeyPress(.return) {
            commitHighlighted(in: flat)
            return .handled
        }
        .onKeyPress(.escape) {
            isPresented = false
            return .handled
        }
        .onChange(of: searchQuery) { _, newQuery in
            let nextOrdered = orderModelOptions(options, recentIds: recentIds, query: newQuery)
            let nextFlat = nextOrdered.recent + nextOrdered.others
            if let current = highlightedId, nextFlat.contains(where: { $0.id == current }) {
                return
            }
            highlightedId = nextFlat.first?.id
        }
        .onAppear {
            if highlightedId == nil || !flat.contains(where: { $0.id == highlightedId }) {
                highlightedId = flat.contains(where: { $0.id == selection }) ? selection : flat.first?.id
            }
            searchFocusTrigger += 1
        }
    }

    private func optionRow(_ option: ModelOption) -> some View {
        let isSelected = (option.id == selection)
        let isHighlighted = (option.id == highlightedId)
        return Button {
            selectOption(option.id)
        } label: {
            HStack(spacing: 8) {
                Image(systemName: "checkmark")
                    .shioriFont(.caption, weight: .semibold)
                    .foregroundStyle(isSelected ? Color.accentColor : Color.clear)
                    .frame(width: 14)
                VStack(alignment: .leading, spacing: 1) {
                    Text(option.label)
                        .shioriFont(.callout)
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                    if option.id != option.label {
                        Text(option.id)
                            .shioriFont(.caption2, design: .monospaced)
                            .foregroundStyle(.secondary)
                            .lineLimit(1)
                    }
                }
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 5)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                isHighlighted
                    ? Color.accentColor.opacity(0.22)
                    : (isSelected ? Color.accentColor.opacity(0.10) : Color.clear),
                in: RoundedRectangle(cornerRadius: 5)
            )
            .overlay(
                RoundedRectangle(cornerRadius: 5)
                    .stroke(isHighlighted ? Color.accentColor.opacity(0.55) : Color.clear, lineWidth: 1)
            )
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .onHover { hovering in
            if hovering {
                highlightedId = option.id
            }
        }
    }
}

// MARK: - Handoff Sheet（別のプロバイダで続ける）

private struct HandoffSheet: View {
    let store: AppStore
    let parent: ThreadItem
    @Environment(\.dismiss) private var dismiss

    private let config: HandoffSheetConfig

    @State private var provider: ProviderKind
    @State private var model: String
    @State private var effort: EffortLevel?
    @State private var mode: HandoffMode
    @State private var turns: Int
    @State private var instruction: String
    @State private var isRunning = false
    @State private var errorMessage: String?

    init(store: AppStore, parent: ThreadItem, preferredMode: HandoffMode? = nil) {
        self.store = store
        self.parent = parent
        let parentErrorKind = parent.status == .error ? parent.resolvedErrorKind : nil
        let config = handoffSheetConfig(
            parentProvider: parent.provider,
            parentErrorKind: parentErrorKind,
            preferredMode: preferredMode
        )
        self.config = config
        let initialProvider = config.childProviders.first ?? .codex
        _provider = State(initialValue: initialProvider)
        _model = State(initialValue: store.preferredModelId(for: initialProvider))
        _mode = State(initialValue: config.defaultMode)
        _turns = State(initialValue: 5)
        _instruction = State(initialValue: "")
        let caps = providerUICapabilities(
            for: initialProvider,
            selectedModelOrBase: store.preferredModelId(for: initialProvider),
            catalog: store.modelCatalog
        )
        if let parentEffort = parent.effort, caps.availableEfforts.contains(parentEffort) {
            _effort = State(initialValue: parentEffort)
        } else {
            _effort = State(initialValue: defaultEffortLevel(in: caps.availableEfforts))
        }
    }

    private var caps: ProviderUICapabilities {
        providerUICapabilities(for: provider, selectedModelOrBase: model, catalog: store.modelCatalog)
    }

    /// メモ作成フェーズが走るか（メモ作成可能な親 + 通常モード）。
    private var runsMemo: Bool {
        config.memoEnabled && mode == .standard
    }

    private var resolvedPrompt: String? {
        resolvedHandoffPrompt(instruction: instruction, mode: mode, parent: parent)
    }

    private var modeDescription: String {
        if let note = config.memoNote, mode == config.defaultMode {
            return note
        }
        switch mode {
        case .standard:
            return "親スレッドで 1 ターン追加して、旧プロバイダに引き継ぎメモを書かせます。"
        case .quick:
            return "親スレッドへ質問せず、直近 \(turns) ターンのやり取りを引き継ぎ先へそのまま渡します。"
        }
    }

    /// 実行中のメモ本文（親スレッドの詳細ポーリングで得た実行中ターンの本文）。
    private var liveMemoText: String {
        guard let thread = store.selectedThread, thread.id == parent.id,
              thread.status == .running || thread.status == .waitingPermission,
              let turn = thread.turns.last else { return "" }
        let text = turn.events.compactMap { $0.type == "text" ? $0.text : nil }.joined()
        return String(text.suffix(800))
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text(mode == .quick ? "簡易引き継ぎ（別のプロバイダで続ける）" : "別のプロバイダで続ける")
                .font(.title3.bold())
            Text(
                mode == .quick
                    ? "親スレッド「\(parent.title)」に質問せず、直近 \(turns) ターンのやり取りを新しいスレッドへ渡して自動で送信します。"
                    : "親スレッド「\(parent.title)」の内容を引き継いだ新しいスレッドを作り、自動で送信します。"
            )
            .font(.callout)
            .foregroundStyle(.secondary)

            if let errorMessage {
                Text(errorMessage)
                    .font(.caption)
                    .foregroundStyle(.red)
                    .textSelection(.enabled)
            }

            if isRunning {
                progressView
            } else {
                formView
            }
        }
        .padding(18)
        .frame(width: 560)
    }

    private var progressView: some View {
        VStack(alignment: .leading, spacing: 12) {
            if runsMemo {
                HStack(spacing: 8) {
                    ProgressView()
                        .controlSize(.small)
                    Text("親スレッドで引き継ぎメモを作成中…（\(parent.provider.rawValue)）")
                        .font(.callout)
                }
                if let thread = store.selectedThread, thread.id == parent.id {
                    PermissionRequestsView(thread: thread, store: store)
                }
                if !liveMemoText.isEmpty {
                    ScrollView {
                        Text(liveMemoText)
                            .font(.system(.caption, design: .monospaced))
                            .foregroundStyle(.secondary)
                            .textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    .frame(height: 140)
                }
                HStack {
                    Button("中断", role: .destructive) {
                        Task { await store.stopThread(id: parent.id) }
                    }
                    .help("メモ作成ターンを停止します（再実行すればメモなしで続けられます）")
                    Spacer()
                }
            } else {
                HStack(spacing: 8) {
                    ProgressView()
                        .controlSize(.small)
                    Text("引き継ぎパッケージを作成して送信中…")
                        .font(.callout)
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private var formView: some View {
        let childLowQuota = store.lowQuota(for: provider, model: model)
        let parentLowQuota = runsMemo ? store.lowQuota(for: parent.provider, model: parent.model) : nil

        return VStack(alignment: .leading, spacing: 12) {
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 10) {
                    Text("方式")
                        .font(.callout)
                    Picker("引き継ぎ方式", selection: $mode) {
                        ForEach(HandoffMode.allCases) { item in
                            Text(item.label).tag(item)
                        }
                    }
                    .labelsHidden()
                    .pickerStyle(.segmented)
                    .disabled(!config.memoEnabled)
                }
                Text(modeDescription)
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }

            HStack(spacing: 10) {
                Text("プロバイダ")
                    .font(.callout)
                Picker("プロバイダ", selection: $provider) {
                    ForEach(config.childProviders) { child in
                        Text(child.rawValue).tag(child)
                    }
                }
                .labelsHidden()
                .pickerStyle(.menu)
                .frame(width: 120)
                .onChange(of: provider) { _, newProvider in
                    let baseCaps = providerUICapabilities(
                        for: newProvider, selectedModelOrBase: "", catalog: store.modelCatalog
                    )
                    if model.isEmpty || !baseCaps.modelOptions.contains(where: { $0.id == model }) {
                        model = store.preferredModelId(for: newProvider)
                    }
                    let nextCaps = providerUICapabilities(
                        for: newProvider, selectedModelOrBase: model, catalog: store.modelCatalog
                    )
                    if nextCaps.availableEfforts.isEmpty {
                        effort = nil
                    } else if let current = effort, nextCaps.availableEfforts.contains(current) {
                        // 維持
                    } else {
                        effort = defaultEffortLevel(in: nextCaps.availableEfforts)
                    }
                }

                Text("直近の引き継ぎターン数")
                    .font(.callout)
                Stepper("\(turns)", value: $turns, in: 1...50)
                    .frame(width: 110)
            }

            HStack(spacing: 10) {
                Text("モデル")
                    .font(.callout)
                ModelPickerButton(
                    selection: $model,
                    options: caps.modelOptions,
                    recentIds: store.recentModels(for: provider),
                    isLoading: store.isLoadingModels,
                    disabled: false
                ) { newModel in
                    store.recordRecentModel(provider: provider, modelId: newModel)
                    let nextCaps = providerUICapabilities(
                        for: provider, selectedModelOrBase: newModel, catalog: store.modelCatalog
                    )
                    if nextCaps.availableEfforts.isEmpty {
                        effort = nil
                    } else if let current = effort, nextCaps.availableEfforts.contains(current) {
                        // 維持
                    } else {
                        effort = defaultEffortLevel(in: nextCaps.availableEfforts)
                    }
                }
                .frame(minWidth: 220)

                if !caps.availableEfforts.isEmpty && provider != .agy && provider != .cursor {
                    Picker("Effort", selection: $effort) {
                        ForEach(caps.availableEfforts) { level in
                            Text(level.label).tag(Optional(level))
                        }
                    }
                    .frame(width: 130)
                }
            }

            if let childLowQuota {
                QuotaWarningLabel(remaining: childLowQuota, modelLabel: "引き継ぎ先のモデル")
            }
            if let parentLowQuota {
                QuotaWarningLabel(remaining: parentLowQuota, modelLabel: "メモを作成するモデル")
            }

            VStack(alignment: .leading, spacing: 6) {
                Text(mode == .quick ? "次の指示（任意）" : "次の指示")
                    .font(.callout)
                TextEditor(text: $instruction)
                    .font(.body)
                    .frame(height: 96)
                    .padding(4)
                    .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 7))
                    .overlay(
                        RoundedRectangle(cornerRadius: 7)
                            .stroke(Color(nsColor: .separatorColor), lineWidth: 1)
                    )
                if mode == .quick {
                    Text(
                        parent.hasIncompleteLastTurn
                            ? "空欄のまま実行すると、直前の未完了ターンの依頼内容をそのまま引き継ぎます。"
                            : "空欄のまま実行すると、直近のやり取りを引き継いで続行します。"
                    )
                    .font(.caption)
                    .foregroundStyle(.secondary)
                }
            }

            HStack {
                if errorMessage != nil {
                    Button("破棄", role: .destructive) {
                        Task {
                            if let err = await store.cancelHandoff(id: parent.id) {
                                errorMessage = err
                            } else {
                                dismiss()
                            }
                        }
                    }
                    .help("進行中のハンドオフを破棄します")
                }
                Spacer()
                Button("キャンセル") {
                    dismiss()
                }
                .keyboardShortcut(.cancelAction)
                Button(mode == .quick ? "簡易引き継ぎ" : "続ける") {
                    guard let prompt = resolvedPrompt else { return }
                    errorMessage = nil
                    isRunning = true
                    Task {
                        let err = await store.performHandoff(
                            parentID: parent.id,
                            provider: provider,
                            model: model,
                            effort: effort,
                            noMemo: !runsMemo,
                            turns: turns,
                            newChild: !(parent.handoffTo ?? []).isEmpty,
                            prompt: prompt
                        )
                        isRunning = false
                        if let err {
                            errorMessage = err
                        } else {
                            dismiss()
                        }
                    }
                }
                .buttonStyle(.borderedProminent)
                .keyboardShortcut(.defaultAction)
                .disabled(
                    resolvedPrompt == nil
                        || model.isEmpty
                        || childLowQuota == 0
                        || parentLowQuota == 0
                        || (!caps.availableEfforts.isEmpty && provider != .agy && provider != .cursor && effort == nil)
                )
            }
        }
    }
}


private struct SkillCompletionPopover: View {
    let skills: [SkillOption]
    let provider: ProviderKind
    let selectedIndex: Int
    let onSelect: (SkillOption) -> Void

    var body: some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 2) {
                    ForEach(Array(skills.enumerated()), id: \.element.id) { index, skill in
                        let isSelected = index == selectedIndex
                        Button {
                            onSelect(skill)
                        } label: {
                            VStack(alignment: .leading, spacing: 2) {
                                HStack(spacing: 6) {
                                    Text(skillInvocationText(name: skill.name, provider: provider))
                                        .shioriFont(.callout, weight: .semibold, design: .monospaced)
                                        .foregroundStyle(isSelected ? .primary : .primary)
                                        .lineLimit(1)
                                    if skill.source == "project" {
                                        Text("project")
                                            .shioriFont(.caption2, weight: .medium)
                                            .padding(.horizontal, 5)
                                            .padding(.vertical, 1)
                                            .background(Color.accentColor.opacity(0.16), in: Capsule())
                                            .foregroundStyle(Color.accentColor)
                                    }
                                    Spacer(minLength: 0)
                                }
                                if !skill.description.isEmpty {
                                    Text(skill.description)
                                        .shioriFont(.caption)
                                        .foregroundStyle(.secondary)
                                        .lineLimit(1)
                                        .truncationMode(.tail)
                                }
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 6)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(
                                isSelected ? Color.accentColor.opacity(0.16) : Color.clear,
                                in: RoundedRectangle(cornerRadius: 6)
                            )
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .id(skill.id)
                    }
                }
                .padding(6)
            }
            .onChange(of: selectedIndex) { _, next in
                guard next >= 0, next < skills.count else { return }
                proxy.scrollTo(skills[next].id, anchor: .center)
            }
        }
        .frame(width: 420)
        .frame(maxHeight: 220)
        .fixedSize(horizontal: false, vertical: true)
        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 10))
        .overlay {
            RoundedRectangle(cornerRadius: 10)
                .strokeBorder(.quaternary)
                .allowsHitTesting(false)
        }
        .shadow(color: .black.opacity(0.16), radius: 10, y: 4)
    }
}
