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

private extension View {
    func turnOrigin(_ index: Int) -> some View {
        background {
            GeometryReader { geometry in
                Color.clear.preference(key: TurnOrigins.self, value: [index: geometry.frame(in: .scrollView).minY])
            }
        }
    }

    @ViewBuilder func conversationScrollAnchor() -> some View {
        if #available(macOS 15, *) {
            defaultScrollAnchor(.bottom, for: .initialOffset)
        } else {
            defaultScrollAnchor(.bottom)
        }
    }
}

private struct TurnOrigins: PreferenceKey {
    static let defaultValue: [Int: CGFloat] = [:]

    static func reduce(value: inout [Int: CGFloat], nextValue: () -> [Int: CGFloat]) {
        value.merge(nextValue(), uniquingKeysWith: { _, new in new })
    }
}

@MainActor
func promptJumpStep(key: KeyEquivalent, modifiers: EventModifiers, composing: Bool) -> Int {
    guard !composing else { return 0 }
    switch Keymap.current.action("session_messages", KeyStroke(key, modifiers)) {
    case "previousPrompt": return -1
    case "nextPrompt": return 1
    default: return 0
    }
}

func promptTarget(in turns: [TurnItem], origins: [Int: CGFloat], forward: Bool) -> Int? {
    // Lazy stacks report only the rows near the viewport. Search beyond those rows by index.
    guard !turns.isEmpty, let first = origins.keys.min(), let last = origins.keys.max() else { return nil }
    let start = forward
        ? origins.filter { $0.key > 0 && $0.value > 1 }.keys.min() ?? last + 1
        : origins.filter { $0.value < -1 }.keys.max() ?? first - 1
    var index = start
    while turns.indices.contains(index) {
        let turn = turns[index]
        if SubsessionResult.decode(prompt: turn.prompt, messageID: turn.id) == nil { return index }
        index += forward ? 1 : -1
    }
    return nil
}

struct ConversationScrollMetrics: Equatable {
    let distanceFromBottom: Int
    let scrollOffset: Int
    let viewportHeight: Int
    let tailHeight: Int
    let position: ThreadReadPosition
    let latestTurnID: String?

    var isAtBottom: Bool { distanceFromBottom <= 8 }
    var visibleEnd: ThreadReadPosition? { isAtBottom ? position : nil }

    // Align the same fraction of the content and viewport to recover the saved offset.
    func anchor(for offset: Int) -> UnitPoint {
        let range = max(1, scrollOffset + distanceFromBottom)
        return UnitPoint(x: 0.5, y: min(1, max(0, CGFloat(offset) / CGFloat(range))))
    }
}

private struct ConversationScrollProbe: NSViewRepresentable {
    let owner: ScrollToBottomCoalescer
    func makeNSView(context: Context) -> NSView { NSView() }
    func updateNSView(_ view: NSView, context: Context) { owner.probe = view }
}

@MainActor
private final class ScrollToBottomCoalescer {
    weak var probe: NSView?
    private var pendingScroll: (targetID: String, work: DispatchWorkItem)?
    private(set) var restoring = false
    private(set) var lastMetrics: ConversationScrollMetrics?

    var saved: [String: ConversationScrollMetrics] = [:]

    func reset() {
        pendingScroll?.work.cancel()
        pendingScroll = nil
        restoring = false
        lastMetrics = nil
    }

    func updateMetrics(_ metrics: ConversationScrollMetrics) -> Bool {
        let previous = lastMetrics
        lastMetrics = metrics
        guard let previous else { return false }
        return previous.isAtBottom
            && !metrics.isAtBottom
            && metrics.scrollOffset >= previous.scrollOffset
            && (metrics.viewportHeight < previous.viewportHeight
                || metrics.tailHeight > previous.tailHeight
                || metrics.latestTurnID != previous.latestTurnID)
    }

    // Keep any queued follow aimed at the latest row without changing its user-scroll guard.
    func retargetBottom(from oldID: String, to newID: String) {
        if pendingScroll?.targetID == oldID { pendingScroll?.targetID = newID }
    }

    func schedule(proxy: ScrollViewProxy, targetID: String, following: Bool = false, restoreOffset: Int? = nil) {
        guard pendingScroll == nil else { return }
        restoring = restoreOffset != nil
        let offset = following ? lastMetrics?.scrollOffset : nil
        let work = DispatchWorkItem { [weak self] in
            guard let self, let targetID = self.pendingScroll?.targetID else { return }
            self.pendingScroll = nil
            self.restoring = false
            if let restoreOffset, let metrics = self.lastMetrics {
                proxy.scrollTo(targetID, anchor: metrics.anchor(for: restoreOffset))
                return
            }
            if let offset, let metrics = self.lastMetrics,
               metrics.scrollOffset < offset || metrics.isAtBottom {
                return
            }
            proxy.scrollTo(targetID, anchor: .bottom)
        }
        pendingScroll = (targetID, work)
        DispatchQueue.main.async(execute: work)
    }
}

private struct ProjectSheetTarget: Identifiable {
    let id = UUID()
    let existing: ProjectItem?
    let initialCwd: String
}

private struct RenameThreadSheetTarget: Identifiable {
    let id = UUID()
    let thread: ThreadItem
}

struct RecentSessions {
    static let moreRowId = "more:recent"
    let rows: [SidebarThreadFamily]
    let hidden: [SidebarThreadFamily]
    let next: ArraySlice<SidebarThreadFamily>
    let nextAdditionalRows: Int

    init(_ families: [SidebarThreadFamily], pageSize: Int, additionalRows: Int, selectedId: String? = nil) {
        let limit = pageSize + additionalRows
        var visible = Array(families.prefix(limit))
        var older = Array(families.dropFirst(limit))
        // History, search and notifications can open a session outside the current page.
        if let selectedId, let index = older.firstIndex(where: { $0.id == selectedId || $0.depths[selectedId] != nil }) {
            visible.append(older.remove(at: index))
        }
        rows = visible
        hidden = older
        next = older.prefix(pageSize)
        // Advance through the original order even when the selection was inside the next page.
        if let last = next.last, let index = families.firstIndex(where: { $0.id == last.id }) {
            nextAdditionalRows = index + 1 - pageSize
        } else {
            nextAdditionalRows = additionalRows
        }
    }
}

private extension AppStore.ProjectGroup {
    var headerRowId: String { "project:" + id }
    var moreRowId: String { "more:" + id }
}

extension AppStore {
    func changeSidebarLevel(
        expanding: Bool, groups: [ProjectGroup], visibleRows: [SidebarThreadFamily], cursor: String?
    ) -> String? {
        let projectIds = Set(groups.map(\.id))
        if expanding && !projectIds.isSubset(of: sidebarExpansion.expandedIds) {
            for group in groups where !sidebarExpansion.expandedIds.contains(group.id) {
                expandedSubagentParentIds.subtract(group.families.map(\.id))
            }
            sidebarExpansion.expandedIds = projectIds
            return cursor
        }

        let parents = visibleRows.filter { !$0.children.isEmpty }
        if expanding {
            expandedSubagentParentIds.formUnion(parents.map(\.id))
            return cursor
        }
        let openParents = parents.filter { expandedSubagentParentIds.contains($0.id) }
        if !openParents.isEmpty {
            expandedSubagentParentIds.subtract(openParents.map(\.id))
            return openParents.first { $0.children.contains { $0.id == cursor } }?.id ?? cursor
        }
        guard !groups.isEmpty else { return cursor }
        sidebarExpansion.expandedIds = []
        return groups.first { $0.moreRowId == cursor || $0.threads.contains { $0.id == cursor } }?.headerRowId ?? cursor
    }
}

private struct SidebarDragPreview {
    let title: String
    let icon: String
    let location: CGPoint
    let targetId: String?
    let insertAfter: Bool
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

private struct PinnedProjectRowBoundsKey: PreferenceKey {
    static let defaultValue: [String: CGRect] = [:]

    static func reduce(value: inout [String: CGRect], nextValue: () -> [String: CGRect]) {
        value.merge(nextValue(), uniquingKeysWith: { _, new in new })
    }
}

private struct SidebarSearchField: View {
    @Binding var query: String
    let focused: FocusState<Bool>.Binding
    let language: UILanguage
    let onTab: () -> Void
    @State private var draft = ""

    var body: some View {
        TextField(UIString.searchThreadsEllipsis.text(language), text: $draft)
            .textFieldStyle(.plain)
            .shioriFont(.callout)
            .accessibilityLabel(UIString.searchThreadsPlain.text(language))
            .focused(focused)
            .onSubmit { query = draft }
            .onChange(of: query, initial: true) { draft = query }
            .onKeyPress { press in
                if press.key == .tab && press.modifiers.isEmpty {
                    onTab()
                    return .handled
                }
                guard press.binding("search") == "clear" else { return .ignored }
                clear()
                return .handled
            }
        if !draft.isEmpty || !query.isEmpty {
            Button {
                clear()
            } label: {
                Image(systemName: "xmark.circle.fill")
                    .foregroundStyle(.secondary)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(UIString.clearSearch.text(language))
            .help(UIString.clearSearch.text(language))
        }
    }

    private func clear() {
        draft = ""
        query = ""
    }
}

struct ContentView: View {
    @Environment(\.disclosureTestDriver) private var navigationDriver
    @Environment(\.systemAppearanceOverride) private var systemAppearanceOverride
    @State private var themes: ThemePreferences
    @State private var previewThemes: ThemePreferences?
    @State private var editingAppearance = ColorScheme.dark
    private let themeDefaults: UserDefaults

    private var systemAppearanceObserver: SystemAppearanceObserver { .shared }
    private var systemAppearance: ColorScheme {
        systemAppearanceOverride ?? systemAppearanceObserver.colorScheme
    }
    private var appliedPalette: EditorPalette? {
        themes.palette(for: systemAppearance)
    }
    private var palette: EditorPalette? {
        if let previewThemes {
            return previewThemes.palette(for: editingAppearance)
        }
        return appliedPalette
    }
    private var windowAppearance: ColorScheme {
        appliedPalette?.appearance ?? systemAppearance
    }
    private var windowAppearanceOverride: ColorScheme? {
        windowAppearance == systemAppearanceObserver.colorScheme ? nil : windowAppearance
    }
    private var choosingTheme: Bool { previewThemes != nil }
    private enum KeyboardPanel { case shortcuts, search }

    @Bindable var store: AppStore

    init(
        store: AppStore,
        initialThemes: ThemePreferences? = nil,
        initialPreviewThemes: ThemePreferences? = nil,
        themeDefaults: UserDefaults = .standard
    ) {
        self.store = store
        self.themeDefaults = themeDefaults
        _themes = State(initialValue: initialThemes ?? ThemePreferences.load(from: themeDefaults))
        _previewThemes = State(initialValue: initialPreviewThemes)
    }
    @Environment(\.appearsActive) private var appearsActive
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    @State private var keyboardPanel: KeyboardPanel?
    @State private var shortcutScope: SessionShortcutKeys.Scope = .messages
    @State private var shortcutTargetId: String?
    @State private var keyboardPanelFocus: NSResponder?
    @State private var showQuota = false
    @State private var showCoreStatus = false
    @State private var showManualResumePopover = false
    @State private var projectSheet: ProjectSheetTarget?
    @State private var hoveredProjectGroupId: String?
    @Namespace private var sidebarThreadDragSpace
    @State private var pinnedThreadRowBounds: [String: PinnedThreadRowBounds] = [:]
    @GestureState private var pinnedThreadDragPreview: SidebarDragPreview?
    @State private var pinnedProjectRowBounds: [String: CGRect] = [:]
    @GestureState private var pinnedProjectDragPreview: SidebarDragPreview?
    @State private var isRenameButtonHovered = false
    @State private var copiedHeaderShortId: String?
    @State private var sidebarVisibility: NavigationSplitViewVisibility = .automatic
    private enum EditorFocus { case settings, messages }
    private typealias Setting = ComposerModelPicker.Field
    @FocusState private var editorFocus: EditorFocus?
    @State private var selectedSetting: Setting = .provider
    @State private var openModelTrigger = 0
    @State private var rewindTrigger = 0
    @State private var waitingForG = false
    @State private var promptJump = 0
    @FocusState private var isSearchFocused: Bool
    @FocusState private var isSidebarSessionListFocused: Bool
    @State private var pendingShortcutFocus: SessionShortcut?
    @State private var sidebarFocusTrigger = 0
    @State private var lastSearchFocusTrigger = 0
    @State private var lastSidebarFocusTrigger = 0
    @State private var renameSheet: RenameThreadSheetTarget?
    @State private var showArchivedSection = false
    @State private var sidebarCursor = SidebarCursor()
    @State private var sidebarVisibleFraction: CGFloat = 0
    @AppStorage("sidebarRecent") private var showsRecent = false
    @AppStorage("fontSize") private var sidebarFontSize: Double = 13
    @State private var recentPageSize = 12
    @State private var additionalRecentRows = 0
    @State private var previousFieldTrigger = 0
    @State private var sidebarScrollTarget: String?
    @State private var previewedFile: FilePreviewTarget?
    @State private var reviewing = false
    @State private var reviews: [ReviewTarget: ReviewDraft] = [:]
    private var hasRightPane: Bool { (reviewing && store.reviewTarget != nil) || previewedFile != nil }
    @State private var previewPaneWidth: CGFloat?
    @State private var isCompactForFilePreview = false
    @State private var editorControlsHeight: CGFloat?
    @State private var visibleEnd: ThreadReadPosition?
    @State private var scrollCoalescer = ScrollToBottomCoalescer()

    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    var body: some View {
        Group {
            if let fatal = store.fatalError {
                VStack(spacing: 16) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .font(.system(size: 40))
                        .foregroundStyle(.red)
                    Text(UIString.encounteredError.text(language))
                        .shioriFont(.title2, weight: .bold)
                    ScrollView {
                        Text(fatal)
                            .shioriFont(.body, design: .monospaced)
                            .textSelection(.enabled)
                            .frame(maxWidth: 640, alignment: .leading)
                    }
                    .frame(maxHeight: 240)
                    Button(UIString.tryRestarting.text(language)) {
                        store.retryBoot()
                    }
                    .buttonStyle(.borderedProminent)
                }
                .padding(32)
            } else if store.isBooting {
                VStack(spacing: 12) {
                    ProgressView()
                    Text(UIString.startingShiori.text(language))
                        .foregroundStyle(.secondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                NavigationSplitView(columnVisibility: Binding(
                    get: { hasRightPane && isCompactForFilePreview ? .detailOnly : sidebarVisibility },
                    set: { if !hasRightPane || !isCompactForFilePreview { sidebarVisibility = $0 } }
                )) {
                    sidebarView
                } detail: {
                    detailWithFilePreview
                }
                .onGeometryChange(for: Bool.self) { $0.size.width < 1100 } action: { isCompactForFilePreview = $0 }
                .toolbarBackground(Color(nsColor: palette?[1] ?? .windowBackgroundColor), for: .windowToolbar)
                .toolbarBackground(.visible, for: .windowToolbar)
            }
        }
        .environment(\.editorPalette, palette)
        .environment(\.colorScheme, palette?.appearance ?? systemAppearance)
        .foregroundStyle(Color(nsColor: palette?.bodyText ?? .labelColor))
        .accentColor(palette.map { Color(nsColor: $0[13]) })
        .frame(minWidth: 820, minHeight: 560)
        .background {
            SessionShortcutMonitor(
                scope: sessionKeyScope,
                run: runSessionShortcut
            )
        }
        .disabled(showQuota || store.showsSettings || keyboardPanel == .search)
        .accessibilityHidden(showQuota || store.showsSettings || keyboardPanel == .search)
        .overlay {
            if store.showsSettings {
                SettingsView(store: store, chooseTheme: {
                    editingAppearance = systemAppearance
                    previewThemes = themes
                }) { store.showsSettings = false }
                .opacity(choosingTheme ? 0 : 1)
                .disabled(choosingTheme)
                .allowsHitTesting(!choosingTheme)
                .accessibilityHidden(choosingTheme)
                if previewThemes != nil {
                    PaletteSettings(
                        language: language,
                        draft: Binding(
                            get: { previewThemes ?? themes },
                            set: { if previewThemes != nil { previewThemes = $0 } }
                        ),
                        target: $editingAppearance
                    ) { save in
                        if save, var updated = previewThemes {
                            updated.save(for: editingAppearance, to: themeDefaults)
                            themes = updated
                        }
                        previewThemes = nil
                    }
                }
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
            UIString.errorTitle.text(language),
            isPresented: Binding(
                get: { store.alertMessage != nil },
                set: { if !$0 { store.alertMessage = nil } }
            )
        ) {
            Button(UIString.ok.text(language), role: .cancel) { store.alertMessage = nil }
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
            Button(UIString.cancelAction.text(language), role: .cancel) {
                store.pendingConfirmation = nil
            }
        } message: {
            Text(confirmationMessage)
        }
        .sheet(item: $projectSheet) { target in
            ProjectEditorSheet(store: store, existing: target.existing, initialCwd: target.initialCwd)
        }
        .peerConfirmation($store.remoteConfirmation, language: language)
        .sheet(item: $store.handoffSheet) { target in
            if !target.chooseDestination {
                HandoffSheet(store: store, parent: target.parent, preferredMode: target.preferredMode)
            } else {
                SessionDestination(store: store, language: language, source: target.parent,
                                   allowLocal: canHandoffLocally(target.parent), selected: target.destination) {
                    HandoffSheet(store: store, parent: target.parent, preferredMode: target.preferredMode)
                }
            }
        }
        .sheet(item: $renameSheet) { target in
            RenameThreadSheet(store: store, thread: target.thread)
        }
        .onChange(of: store.selectedThreadId) { _, newId in
            previewedFile = nil
            reviewing = false
            if isSidebarSessionListFocused { sidebarCursor.id = newId }
            sidebarScrollTarget = newId
            guard let newId else { return }
            if isSidebarSearching && !sidebarRowIds.contains(newId) {
                store.searchQuery = ""
            }
            if let groupId = selectedSidebarGroupId(in: store.groupedThreads) {
                store.sidebarExpansion.expandedIds.insert(groupId)
            } else if store.archivedThreads.contains(where: { $0.id == newId }) {
                showArchivedSection = true
            }
        }
        .onChange(of: store.searchFocusTrigger) {
            if keyboardPanel == .search { dismissKeyboardPanel(restoreFocus: false) }
            sidebarVisibility = .all
        }
        .onChange(of: store.showsSettings) {
            if !store.showsSettings {
                previewThemes = nil
                store.requestListRefresh()
                Task { await store.refreshPeerTargets() }
            }
            if store.showsSettings && keyboardPanel == .search { dismissKeyboardPanel(restoreFocus: false) }
        }
        .onChange(of: store.renameThreadTrigger) {
            if let current = store.selectedThread,
               current.id == store.selectedThreadId,
               !current.readOnly {
                presentRename(current)
            }
        }
        .environment(\.colorScheme, windowAppearance)
        .background(
            WindowAppearanceSync(
                appearance: windowAppearanceOverride,
                highContrast: systemAppearanceObserver.increaseContrast
            )
        )
    }

    private func presentRename(_ thread: ThreadItem) {
        guard canPresentRename else { return }
        renameSheet = RenameThreadSheetTarget(thread: thread)
    }

    private var canPresentRename: Bool { keyboardPanel == nil && canRunSessionShortcuts && !store.renameBlocked }

    private var sessionKeyScope: SessionShortcutKeys.Scope? {
        guard keyboardPanel == nil, canRunSessionShortcuts, !isSearchFocused else { return nil }
        if isSidebarSessionListFocused { return .sidebar }
        return editorFocus == .messages ? .messages : nil
    }

    private var canRunSessionShortcuts: Bool {
        !store.isBooting && store.fatalError == nil && !store.showsSettings && !showQuota && !showCoreStatus
            && projectSheet == nil && store.canStartSession && renameSheet == nil
            && store.pendingConfirmation == nil && store.alertMessage == nil
    }

    private var shortcutTarget: ThreadItem? {
        let id = keyboardPanel == .shortcuts ? shortcutTargetId
            : isSidebarSessionListFocused ? sidebarCursor.id : store.selectedThreadId
        guard let id else { return nil }
        if let current = store.selectedThread, current.id == id {
            return store.threads.first { $0.id == id && $0.ownerMachineId == current.ownerMachineId } ?? current
        }
        return store.threads.first { $0.id == id }
    }

    private func canRun(_ shortcut: SessionShortcut) -> Bool {
        guard canRunSessionShortcuts else { return false }
        switch shortcut {
        case .sidebar: return !hasRightPane || !isCompactForFilePreview
        case .messages: return store.canFocusMessages
        case .search, .newProject, .shortcuts: return true
        case .rename: return shortcutTarget?.readOnly == false && !store.renameBlocked
        case .archive: return shortcutTarget.map(store.canArchive) ?? false
        case .copy: return shortcutTarget != nil
        case .pin: return shortcutTarget.map { store.canToggleThreadPin($0.id) } ?? false
        case .newSession: return !store.isSelectingThread && !store.isSending
        case .back: return store.canVisitSession(older: true)
        case .forward: return store.canVisitSession(older: false)
        case .nextUnread: return !store.isSelectingThread && store.nextUnreadId(recent: showsRecent) != nil
        }
    }

    private func showKeyboardPanel(_ panel: KeyboardPanel) {
        if keyboardPanel == nil {
            keyboardPanelFocus = (NSApp.keyWindow?.firstResponder as? NSTextView).flatMap {
                $0.isFieldEditor ? $0.delegate as? NSView : nil
            } ?? NSApp.keyWindow?.firstResponder
        }
        if panel == .shortcuts {
            shortcutScope = isSidebarSessionListFocused ? .sidebar : .messages
            shortcutTargetId = shortcutTarget?.id
        }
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

    private func sessionNavigationButton(_ shortcut: SessionShortcut, systemImage: String) -> some View {
        let title = shortcut.localizedTitle(language)
        return Button {
            runSessionShortcut(shortcut)
        } label: {
            Label(title, systemImage: systemImage)
        }
        .help(title)
        .disabled(!canRun(shortcut))
    }

    private func runSessionShortcut(_ shortcut: SessionShortcut) {
        guard canRun(shortcut) else { return }
        if keyboardPanel == .shortcuts && (shortcut == .messages || shortcut == .sidebar) {
            pendingShortcutFocus = shortcut
            dismissKeyboardPanel(restoreFocus: false)
            return
        }
        let target = shortcutTarget
        if shortcut != .search && shortcut != .shortcuts { dismissKeyboardPanel(restoreFocus: false) }
        switch shortcut {
        case .sidebar:
            sidebarVisibility = .all
            sidebarFocusTrigger += 1
        case .messages:
            editorFocus = .messages
        case .search: showKeyboardPanel(.search)
        case .newSession:
            store.createNewDraft()
        case .newProject: openProjectCreation()
        case .shortcuts:
            if keyboardPanel == .shortcuts { dismissKeyboardPanel(restoreFocus: true) }
            else { showKeyboardPanel(.shortcuts) }
        case .rename:
            if let target { presentRename(target) }
        case .archive:
            if let target { store.pendingConfirmation = .archiveThread(target) }
        case .copy:
            if let target { copyToPasteboard(target.sidebarSessionID) }
        case .pin:
            if let target { store.toggleThreadPin(target.id) }
        case .back: store.visitSession(older: true)
        case .forward: store.visitSession(older: false)
        case .nextUnread:
            if let id = store.nextUnreadId(recent: showsRecent) { store.selectThread(id, focusPrompt: false) }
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

    private func selectedSidebarGroupId(in groups: [AppStore.ProjectGroup]) -> String? {
        let id = store.selectedThreadId
        return sidebarGroupId(
            containingThreadId: id,
            in: groups.map { ($0.id, $0.threads.map(\.id)) }
        )
    }

    private var confirmationTitle: String {
        switch store.pendingConfirmation {
        case .archiveThread(let thread):
            return String(format: UIString.archiveQuestion.text(language), thread.title)
        case .archiveGroup(let cwd, let project, _):
            let key: UIString = project == nil ? .archiveGroupQuestion : .removeGroupQuestion
            return String(format: key.text(language), project?.name ?? cwd)
        case .deleteThread(let thread):
            return String(format: UIString.deleteThreadQuestion.text(language), thread.title)
        case .deleteProject(let project):
            return String(format: UIString.unregisterQuestion.text(language), project.name)
        case .switchProvider(_, let from, let to, _):
            return String(format: UIString.switchProviderQuestion.text(language), from.displayName, to.displayName)
        case nil:
            return ""
        }
    }

    private var confirmationButtonLabel: String {
        switch store.pendingConfirmation {
        case .archiveThread: return UIString.archive.text(language)
        case .archiveGroup(_, let project, _):
            return (project == nil ? UIString.archive : .removeGroupAction).text(language)
        case .deleteThread: return UIString.deleteThread.text(language)
        case .deleteProject: return UIString.unregister.text(language)
        case .switchProvider: return UIString.switchProvider.text(language)
        case nil: return UIString.ok.text(language)
        }
    }

    private var confirmationMessage: String {
        switch store.pendingConfirmation {
        case .archiveThread(let thread):
            if store.pinnedThreadIds.contains(thread.id) { return UIString.archivePinnedInfo.text(language) }
            return String(format: UIString.archiveRetention.text(language), ThreadItem.archiveRetentionDays().formatted())
        case .archiveGroup(_, _, let ids):
            return String(format: UIString.archiveGroupInfo.text(language), Int64(ids.count)) + "\n"
                + String(format: UIString.archiveRetention.text(language), ThreadItem.archiveRetentionDays().formatted())
        case .deleteThread:
            return UIString.deleteThreadInfo.text(language)
        case .deleteProject:
            return UIString.unregisterInfo.text(language)
        case .switchProvider:
            return UIString.switchProviderInfo.text(language)
        case nil:
            return ""
        }
    }

    // MARK: - Sidebar

    private var sidebarGroups: [AppStore.ProjectGroup] {
        showsRecent ? [] : store.groupedThreads
    }

    private var recentSessions: RecentSessions? {
        guard showsRecent else { return nil }
        let families = store.activeSidebarFamilies
        return RecentSessions(families, pageSize: isSidebarSearching ? families.count : recentPageSize,
                              additionalRows: additionalRecentRows, selectedId: store.selectedThreadId)
    }

    private func showOlderSessions(_ page: RecentSessions) {
        guard let first = page.next.first else { return }
        additionalRecentRows = page.nextAdditionalRows
        if isSidebarSessionListFocused { sidebarCursor.id = first.id }
        sidebarScrollTarget = first.id
    }

    private func changeSidebarLevel(expanding: Bool) {
        guard !isSidebarSearching else { return }
        let groups = sidebarGroups
        let recent = recentSessions
        let rows = recent?.rows ?? groups.filter { store.sidebarExpansion.expandedIds.contains($0.id) }
            .flatMap { sidebarThreadList(for: $0).rows }
        sidebarCursor.id = store.changeSidebarLevel(
            expanding: expanding, groups: groups, visibleRows: rows, cursor: sidebarCursor.id
        )
        if isSidebarSessionListFocused { sidebarScrollTarget = sidebarCursor.id }
    }

    private func sidebarLevelButton(expanding: Bool) -> some View {
        let title = (expanding ? UIString.expandSidebarLevel : .collapseSidebarLevel).text(language)
        return Button {
            changeSidebarLevel(expanding: expanding)
        } label: {
            HStack(spacing: 1) {
                Image(systemName: expanding ? "chevron.left" : "chevron.right")
                Image(systemName: expanding ? "chevron.right" : "chevron.left")
            }
        }
        .accessibilityLabel(title)
        .help(title)
    }

    private var sidebarView: some View {
        let groups = sidebarGroups
        let recent = recentSessions
        return VStack(spacing: 0) {
            Picker(UIString.sidebarViewMode.text(language), selection: $showsRecent) {
                Text(UIString.sidebarProjects.text(language)).tag(false)
                Text(UIString.sidebarRecent.text(language)).tag(true)
            }
            .labelsHidden()
            .pickerStyle(.segmented)
            .padding(.horizontal, 12)
            .padding(.top, 6)
            .onChange(of: showsRecent) {
                additionalRecentRows = 0
                sidebarScrollTarget = sidebarRowIds.first
            }

            HStack(spacing: 8) {
                Image(systemName: "magnifyingglass")
                    .foregroundStyle(.secondary)
                    .shioriFont(.caption)
                    .help(UIString.searchThreadsPlain.text(language))
                SidebarSearchField(query: $store.searchQuery, focused: $isSearchFocused, language: language) {
                    runSessionShortcut(.sidebar)
                }
                .task(id: store.searchFocusTrigger) {
                    guard lastSearchFocusTrigger != store.searchFocusTrigger else { return }
                    lastSearchFocusTrigger = store.searchFocusTrigger
                    isSearchFocused = true
                }
                Group {
                    sidebarLevelButton(expanding: false)
                    sidebarLevelButton(expanding: true)
                }
                .buttonStyle(.borderless)
                .disabled(isSidebarSearching || (recent?.rows.isEmpty ?? groups.isEmpty))
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .background(.quaternary.opacity(0.5), in: RoundedRectangle(cornerRadius: 8))
            .overlay {
                KeyboardFocusRing(focused: isSearchFocused, surface: palette?[1] ?? .windowBackgroundColor)
            }
            .padding(.horizontal, 12)
            .padding(.top, 6)
            .padding(.bottom, 8)

            ScrollViewReader { proxy in
                ScrollView {
                    VStack(alignment: .leading, spacing: 8) {
                        let selectedGroupId = selectedSidebarGroupId(in: groups)
                        if (recent?.rows.isEmpty ?? groups.isEmpty) && store.archivedThreads.isEmpty {
                            Text(isSidebarSearching ? UIString.noMatchingThreads.text(language) : UIString.noThreadsYet.text(language))
                                .shioriFont(.callout)
                                .foregroundStyle(.secondary)
                                .padding(16)
                        } else {
                            if let recent {
                                recentSessionSection(recent)
                            } else {
                                ForEach(groups) { group in
                                    sidebarProjectSection(group, selectedGroupId: selectedGroupId)
                                }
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
                    .onGeometryChange(for: CGFloat.self) { geometry in
                        (geometry.bounds(of: .scrollView)?.height ?? 0) / max(1, geometry.size.height)
                    } action: { fraction in
                        sidebarVisibleFraction = fraction
                    }
                }
                .overlay(alignment: .topLeading) {
                    if let preview = pinnedProjectDragPreview ?? pinnedThreadDragPreview {
                        sidebarDragPreview(preview)
                            .offset(x: max(0, preview.location.x - 200), y: preview.location.y + 12)
                            .allowsHitTesting(false)
                    }
                }
                .onGeometryChange(for: Int.self) { [sidebarFontSize] geometry in
                    // Reserve room for Show More and estimate two lines plus row padding.
                    max(1, Int((geometry.size.height - 42) / (18 + 2.2 * sidebarFontSize)))
                } action: { recentPageSize = $0 }
                .coordinateSpace(name: sidebarThreadDragSpace)
                .onPreferenceChange(PinnedThreadRowBoundsKey.self) { pinnedThreadRowBounds = $0 }
                .onPreferenceChange(PinnedProjectRowBoundsKey.self) { pinnedProjectRowBounds = $0 }
                .focusable()
                .focusEffectDisabled()
                .focused($isSidebarSessionListFocused)
                .task(id: sidebarFocusTrigger) {
                    guard lastSidebarFocusTrigger != sidebarFocusTrigger else { return }
                    lastSidebarFocusTrigger = sidebarFocusTrigger
                    isSidebarSessionListFocused = true
                    sidebarCursor.move(in: sidebarRowIds, selected: store.selectedThreadId)
                    if let id = sidebarCursor.id { proxy.scrollTo(id) }
                }
                .overlay {
                    KeyboardFocusRing(focused: isSidebarSessionListFocused, surface: palette?[1] ?? .windowBackgroundColor)
                }
                // Wait for the destination section to render its rows before scrolling.
                .onChange(of: sidebarScrollTarget) { _, id in
                    if let id {
                        proxy.scrollTo(id)
                        sidebarScrollTarget = nil
                    }
                }
                .onChange(of: isSidebarSessionListFocused ? sidebarRowIds : nil) { previous, ids in
                    guard let ids else { sidebarCursor = SidebarCursor(); return }
                    if let id = sidebarCursor.id, ids.contains(id) { return }
                    sidebarCursor.move(in: ids, selected: store.selectedThreadId)
                    // Mouse-down focuses the list before the row button receives mouse-up.
                    if previous != nil, let id = sidebarCursor.id { proxy.scrollTo(id) }
                }
                .onKeyPress { press in
                    handleSidebarKey(press, proxy: proxy)
                }
            }
        }
        .foregroundStyle(Color(nsColor: palette?.chromeText ?? .labelColor))
        .background(Color(nsColor: palette?[1] ?? .windowBackgroundColor).ignoresSafeArea())
        .navigationSplitViewColumnWidth(min: 250, ideal: 290, max: 420)
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button {
                    openProjectCreation()
                } label: {
                    Label(UIString.addProject.text(language), systemImage: "folder.badge.plus")
                }
                .help(UIString.addProjectHelp.text(language))
            }
            ToolbarItem(placement: .primaryAction) {
                Button {
                    store.createNewDraft()
                } label: {
                    Label(UIString.newDraftTitle.text(language), systemImage: "square.and.pencil")
                }
                .help(String(format: UIString.newDraftShortcut.text(language), Keymap.current.label("app.newSession")))
            }
        }
    }

    private var isSidebarArchiveExpanded: Bool {
        showArchivedSection || isSidebarSearching
    }

    private func handleSidebarKey(_ press: KeyPress, proxy: ScrollViewProxy) -> KeyPress.Result {
        guard isSidebarSessionListFocused else { return .ignored }
        let action = press.binding("sessions")
        let ids = sidebarRowIds
        sidebarCursor.navigate(action, in: ids, selected: store.selectedThreadId,
                               halfPage: max(1, Int(sidebarVisibleFraction * CGFloat(ids.count) / 2)),
                               repeating: press.phase == .repeat)
        guard let action else { return .ignored }
        switch action {
        case "prompt":
            guard store.canTypePrompt else { return .ignored }
            store.focusPromptTrigger += 1
        case "messages": runSessionShortcut(.messages)
        case "previousField": previousFieldTrigger += 1
        case "search": runSessionShortcut(.search)
        case "expandAll", "collapseAll":
            if press.phase == .down { changeSidebarLevel(expanding: action == "expandAll") }
        case "open", "left", "right":
            guard press.phase == .down, let id = sidebarCursor.id, ids.contains(id) else { return .handled }
            let groups = sidebarGroups
            let recent = recentSessions
            if let recent, id == RecentSessions.moreRowId {
                if action != "left" { showOlderSessions(recent) }
            } else if let group = groups.first(where: { $0.headerRowId == id }) {
                let selected = selectedSidebarGroupId(in: groups)
                let expanded = isSidebarProjectExpanded(group, selectedGroupId: selected)
                if action == "open" || (action == "left" && expanded) || (action == "right" && !expanded) {
                    store.sidebarExpansion.toggle(groupId: group.id, selectedGroupId: selected)
                }
            } else if action != "open", !isSidebarSearching,
                      let family = recent?.rows.first(where: { $0.id == id })
                        ?? groups.lazy.flatMap(\.families).first(where: { $0.id == id })
                        ?? (isSidebarArchiveExpanded ? sidebarThreadFamilies(store.archivedThreads).first { $0.id == id } : nil),
                      family.shouldToggleDisclosure(action, expanded: isSubagentExpanded(family)) {
                toggleSubagentDisclosure(family)
                return .handled
            } else if action == "left" {
                if !isSidebarSearching, let group = groups.first(where: {
                    $0.moreRowId == id || $0.threads.contains { $0.id == id }
                }) {
                    sidebarCursor.id = group.headerRowId
                    proxy.scrollTo(group.headerRowId)
                }
            } else if let group = groups.first(where: { $0.moreRowId == id }) {
                if action == "right" && showsAllSidebarThreads(in: group) { return .handled }
                store.sidebarExpansion.toggleFullList(group.id)
                sidebarScrollTarget = id
            } else {
                let selection = store.selectThread(id, focusPrompt: false)
                if action == "right" {
                    let generation = store.selectionGeneration
                    Task {
                        await selection?.value
                        guard store.selectionGeneration == generation, store.selectedThreadId == id,
                              isSidebarSessionListFocused, sidebarCursor.id == id else { return }
                        runSessionShortcut(.messages)
                    }
                }
            }
        default:
            if let id = sidebarCursor.id { proxy.scrollTo(id) }
        }
        return .handled
    }

    private func isSidebarProjectExpanded(_ group: AppStore.ProjectGroup, selectedGroupId: String?) -> Bool {
        store.sidebarExpansion.isExpanded(
            groupId: group.id,
            selectedGroupId: selectedGroupId,
            isSearching: isSidebarSearching
        )
    }

    private func showsAllSidebarThreads(in group: AppStore.ProjectGroup) -> Bool {
        store.sidebarExpansion.showsAll(group.id, isSearching: isSidebarSearching)
    }

    private func sidebarThreadList(for group: AppStore.ProjectGroup) -> (rows: [SidebarThreadFamily], hiddenCount: Int) {
        let families = group.families
        let unreadIds = Set(group.threads.lazy.filter(store.isThreadUnread).map(\.id))
        let preview = sidebarPreviewFamilies(
            families, selectedId: store.selectedThreadId, pinnedIds: Set(store.pinnedThreadIds), unreadIds: unreadIds
        )
        let rows = store.sidebarExpansion.rows(for: group.id, families: families, preview: preview, isSearching: isSidebarSearching)
        return (rows, families.count - preview.count)
    }

    private func isSubagentExpanded(_ family: SidebarThreadFamily) -> Bool {
        isSidebarSearching || store.expandedSubagentParentIds.contains(family.id)
    }

    private func toggleSubagentDisclosure(_ family: SidebarThreadFamily) {
        if isSubagentExpanded(family) {
            store.expandedSubagentParentIds.remove(family.id)
        } else {
            store.expandedSubagentParentIds.insert(family.id)
        }
    }

    private func visibleThreads(in families: [SidebarThreadFamily]) -> [ThreadItem] {
        families.flatMap { isSubagentExpanded($0) ? $0.allThreads : [$0.thread] }
    }

    private var sidebarRowIds: [String] {
        let groups = sidebarGroups
        let recent = recentSessions
        let selectedGroupId = selectedSidebarGroupId(in: groups)
        var ids: [String] = []
        if let recent {
            ids = visibleThreads(in: recent.rows).map(\.id)
            if !recent.next.isEmpty { ids.append(RecentSessions.moreRowId) }
        }
        for group in groups {
            if !isSidebarSearching { ids.append(group.headerRowId) }
            guard isSidebarProjectExpanded(group, selectedGroupId: selectedGroupId) else { continue }
            let list = sidebarThreadList(for: group)
            ids += visibleThreads(in: list.rows).map(\.id)
            if !isSidebarSearching && list.hiddenCount > 0 { ids.append(group.moreRowId) }
        }
        if isSidebarArchiveExpanded {
            ids += visibleThreads(in: sidebarThreadFamilies(store.archivedThreads)).map(\.id)
        }
        return ids
    }

    private func sidebarControlRing(_ id: String) -> some View {
        KeyboardFocusRing(focused: isSidebarSessionListFocused && sidebarCursor.id == id,
                          surface: palette?[1] ?? .windowBackgroundColor)
    }

    private func recentSessionSection(_ page: RecentSessions) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            ForEach(page.rows) { family in
                sidebarThreadFamily(family)
                    .padding(.leading, sidebarSessionRowLeadingPadding)
            }
            if !page.next.isEmpty {
                Button {
                    showOlderSessions(page)
                } label: {
                    HStack {
                        Text(String(format: UIString.showMore.text(language), Int64(page.next.count)))
                        HiddenSessionBadges(threads: page.hidden.flatMap(\.allThreads), isUnread: store.isThreadUnread, language: language)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 6)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .shioriFont(.callout)
                .foregroundStyle(Color.accentColor)
                .id(RecentSessions.moreRowId)
                .overlay { sidebarControlRing(RecentSessions.moreRowId) }
            }
        }
    }

    private func sidebarProjectSection(_ group: AppStore.ProjectGroup, selectedGroupId: String?) -> some View {
        let isCollapsed = !isSidebarProjectExpanded(group, selectedGroupId: selectedGroupId)
        let list = isCollapsed ? nil : sidebarThreadList(for: group)
        let hidden: [ThreadItem]
        if isCollapsed {
            hidden = group.threads
        } else if showsAllSidebarThreads(in: group) {
            hidden = []
        } else {
            // Visible parents own the counts for their collapsed descendants.
            let visible = Set(list?.rows.map(\.id) ?? [])
            hidden = group.families.filter { !visible.contains($0.id) }.flatMap(\.allThreads)
        }
        let hasCollapsedRunning = isCollapsed && sidebarRunningCount(in: hidden) > 0
        let hasCollapsedSelection = isCollapsed && selectedGroupId == group.id
        let isPinned = group.isPinned
        let isHovered = hoveredProjectGroupId == group.id
        let pinButtonIcon = sidebarProjectPinButtonIcon(isPinned: isPinned, isHovered: isHovered)
        return VStack(alignment: .leading, spacing: 2) {
            HStack(spacing: 4) {
                Button {
                    if isSidebarSessionListFocused { sidebarCursor.id = group.headerRowId }
                    store.sidebarExpansion.toggle(groupId: group.id, selectedGroupId: selectedGroupId)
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
                        if !hidden.isEmpty {
                            HiddenSessionBadges(threads: hidden, isUnread: store.isThreadUnread, language: language)
                        }
                        Spacer(minLength: 4)
                    }
                    .padding(.vertical, 7)
                    .padding(.horizontal, 4)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(isSidebarSearching)
                .id(group.headerRowId)
                .overlay { sidebarControlRing(group.headerRowId) }
                .help((isCollapsed ? UIString.expand.text(language) : UIString.collapse.text(language)) + " · " + group.cwd)

                if isPinned && !isSidebarSearching {
                    Image(systemName: "line.3.horizontal")
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                        .frame(width: 20, height: 22)
                        .contentShape(Rectangle())
                        .gesture(pinnedProjectDrag(groupId: group.id, title: group.title, icon: group.project != nil ? "folder.fill" : "folder"))
                        .accessibilityLabel(String(format: UIString.projectReorder.text(language), group.title))
                        .help(UIString.reorderPinnedProjects.text(language))
                }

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
                    .accessibilityLabel(isPinned ? String(format: UIString.unpinNamed.text(language), group.title) : String(format: UIString.pinNamed.text(language), group.title))
                    .help(isPinned ? UIString.unpin.text(language) : UIString.pin.text(language))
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
                .accessibilityLabel(String(format: UIString.newDraftIn.text(language), group.title))
                .help(String(format: UIString.newDraftIn.text(language), group.title))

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
                    .accessibilityLabel(UIString.projectSettings.text(language))
                    .help(UIString.projectSettings.text(language))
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
                    .accessibilityLabel(UIString.registerProject.text(language))
                    .help(UIString.registerProject.text(language))
                }
            }
            .padding(.trailing, 2)
            .contentShape(Rectangle())
            .background {
                if isPinned && !isSidebarSearching {
                    GeometryReader { proxy in
                        let space = CoordinateSpace.named(sidebarThreadDragSpace)
                        let viewport = proxy.bounds(of: .named(sidebarThreadDragSpace))?.size ?? .zero
                        let frame = proxy.frame(in: space).intersection(CGRect(origin: .zero, size: viewport))
                        Color.clear.preference(key: PinnedProjectRowBoundsKey.self, value: [group.id: frame])
                    }
                }
            }
            .onHover { hovering in
                if hovering {
                    hoveredProjectGroupId = group.id
                } else if hoveredProjectGroupId == group.id {
                    hoveredProjectGroupId = nil
                }
            }
            .background(
                hasCollapsedRunning
                    ? Color.accentColor.opacity(0.09)
                    : (hasCollapsedSelection ? Color.accentColor.opacity(0.08) : Color.clear),
                in: RoundedRectangle(cornerRadius: 7)
            )
            .overlay {
                if hasCollapsedRunning {
                    RoundedRectangle(cornerRadius: 7)
                        .strokeBorder(Color.accentColor.opacity(0.28), lineWidth: 1)
                        .allowsHitTesting(false)
                }
            }
            .contextMenu {
                Button {
                    withAnimation(.easeInOut(duration: 0.15)) {
                        store.toggleProjectPin(groupId: group.id)
                    }
                } label: {
                    Label(isPinned ? UIString.unpin.text(language) : UIString.pin.text(language), systemImage: isPinned ? "pin.slash" : "pin")
                }
                Button(UIString.newDraftTitle.text(language)) {
                    store.createNewDraft(project: group.project, inCwd: group.cwd)
                }
                Button(UIString.openFinder.text(language)) {
                    store.revealInFinder(group.cwd)
                }
                Divider()
                if let project = group.project {
                    Button(UIString.projectSettingsMenu.text(language)) {
                        projectSheet = ProjectSheetTarget(existing: project, initialCwd: project.cwd)
                    }
                    Button(UIString.unregisterProjectMenu.text(language), role: .destructive) {
                        store.requestDeleteProject(project)
                    }
                } else {
                    Button(UIString.registerProjectMenu.text(language)) {
                        projectSheet = ProjectSheetTarget(existing: nil, initialCwd: group.cwd)
                    }
                }
                if group.threads.contains(where: { !$0.readOnly }) {
                    Divider()
                    Button((group.project == nil ? UIString.archiveGroupMenu : .removeGroupMenu).text(language), role: .destructive) {
                        store.requestArchiveGroup(group)
                    }
                }
            }

            if let list {
                if group.families.isEmpty {
                    Text(UIString.noThreads.text(language))
                        .shioriFont(.caption)
                        .foregroundStyle(.tertiary)
                        .padding(.leading, sidebarSessionRowLeadingPadding)
                        .padding(.vertical, 3)
                } else {
                    let (rows, hiddenCount) = list
                    ForEach(rows) { family in
                        sidebarThreadFamily(family, groupId: group.id)
                            .padding(.leading, sidebarSessionRowLeadingPadding)
                    }
                    if hiddenCount > 0 && !isSidebarSearching {
                        let showAll = showsAllSidebarThreads(in: group)
                        Button {
                            if isSidebarSessionListFocused { sidebarCursor.id = group.moreRowId }
                            store.sidebarExpansion.toggleFullList(group.id)
                        } label: {
                            Text(showAll ? UIString.showFewer.text(language) : String(format: UIString.showMore.text(language), Int64(hiddenCount)))
                                .padding(.horizontal, 8)
                                .padding(.vertical, 4)
                                .contentShape(Rectangle())
                        }
                        .id(group.moreRowId)
                        .overlay { sidebarControlRing(group.moreRowId) }
                        .buttonStyle(.plain)
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                        .padding(.leading, sidebarSessionRowLeadingPadding)
                    }
                }
            }
        }
        .overlay {
            if let preview = pinnedProjectDragPreview, preview.targetId == group.id {
                sidebarDropIndicator(after: preview.insertAfter)
            }
        }
    }

    private func pinnedProjectDrag(groupId: String, title: String, icon: String) -> some Gesture {
        func targetId(at location: CGPoint) -> String? {
            pinnedProjectRowBounds.first { id, frame in
                id != groupId && frame.contains(location)
            }?.key
        }

        return DragGesture(minimumDistance: 5, coordinateSpace: .named(sidebarThreadDragSpace))
            .updating($pinnedProjectDragPreview) { value, preview, _ in
                let target = targetId(at: value.location)
                let sourceY = pinnedProjectRowBounds[groupId]?.midY ?? value.startLocation.y
                let targetY = target.flatMap { pinnedProjectRowBounds[$0]?.midY } ?? sourceY
                preview = SidebarDragPreview(title: title, icon: icon, location: value.location, targetId: target, insertAfter: targetY > sourceY)
            }
            .onEnded { value in
                guard let target = targetId(at: value.location) else { return }
                withAnimation(.easeInOut(duration: 0.15)) {
                    store.movePinnedProject(groupId, onto: target)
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
                    Text(String(format: UIString.archiveCount.text(language), Int64(store.archivedThreads.count)))
                        .shioriFont(.caption, weight: .semibold)
                        .foregroundStyle(.secondary)
                    if !expanded && store.archivedThreads.contains(where: store.isThreadUnread) {
                        sidebarUnreadIndicator(UIString.hasUnreadThreads.text(language))
                    }
                    Spacer()
                }
                .padding(.vertical, 4)
                .padding(.horizontal, 4)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(isSidebarSearching)
            .help(expanded ? UIString.collapseArchive.text(language) : UIString.expandArchive.text(language))

            if expanded {
                Text(String(format: UIString.archiveRetention.text(language), ThreadItem.archiveRetentionDays().formatted()))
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
                        .padding(.leading, 24 * CGFloat(min(family.depths[child.id] ?? 1, 4)))
                }
            }
        }
        .overlay {
            if let preview = pinnedThreadDragPreview, preview.targetId == family.id {
                sidebarDropIndicator(after: preview.insertAfter)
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
                        toggleSubagentDisclosure(family)
                    } label: {
                        Image(systemName: isExpanded ? "chevron.down" : "chevron.right")
                            .shioriFont(.caption2, weight: .semibold)
                            .frame(width: sidebarSessionRowLeadingPadding, height: 28)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .padding(.leading, -sidebarSessionRowLeadingPadding)
                    .disabled(isSidebarSearching)
                    .accessibilityLabel(String(format: (family.children.contains { $0.forkFrom != nil } ? UIString.childThreadsFor : .subsessionsFor).text(language), isExpanded ? UIString.collapse.text(language) : UIString.expand.text(language), family.thread.title))
                }
                sidebarThreadRow(
                    family.thread, children: family.children, childrenCollapsed: !isExpanded,
                    canPin: groupId != nil
                )
                if isPinned {
                    if let reorderGroupId {
                        Image(systemName: "line.3.horizontal")
                            .shioriFont(.caption)
                            .foregroundStyle(.secondary)
                            .frame(width: 20, height: 26)
                            .contentShape(Rectangle())
                            .gesture(pinnedThreadDrag(threadId: family.id, groupId: reorderGroupId, title: family.thread.title))
                            .accessibilityLabel(UIString.reorderPinnedThreads.text(language))
                            .help(UIString.reorderPinnedThreads.text(language))
                    }
                    Image(systemName: "pin.fill")
                        .shioriFont(.caption)
                        .foregroundStyle(Color.accentColor)
                        .frame(width: 24, height: 26)
                        .contentShape(Rectangle())
                        .accessibilityLabel(UIString.pinned.text(language))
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
        } else {
            header
        }
    }

    private func pinnedThreadDrag(threadId: String, groupId: String, title: String) -> some Gesture {
        func targetId(at location: CGPoint) -> String? {
            pinnedThreadRowBounds.first { id, bounds in
                id != threadId && bounds.groupId == groupId && bounds.frame.contains(location)
            }?.key
        }

        return DragGesture(minimumDistance: 5, coordinateSpace: .named(sidebarThreadDragSpace))
            .updating($pinnedThreadDragPreview) { value, preview, _ in
                let target = targetId(at: value.location)
                let sourceY = pinnedThreadRowBounds[threadId]?.frame.midY ?? value.startLocation.y
                let targetY = target.flatMap { pinnedThreadRowBounds[$0]?.frame.midY } ?? sourceY
                preview = SidebarDragPreview(title: title, icon: "pin.fill", location: value.location, targetId: target, insertAfter: targetY > sourceY)
            }
            .onEnded { value in
                guard let target = targetId(at: value.location) else { return }
                withAnimation(.easeInOut(duration: 0.15)) {
                    _ = store.movePinnedThread(threadId, onto: target, in: groupId)
                }
            }
    }

    private func sidebarDragPreview(_ preview: SidebarDragPreview) -> some View {
        HStack(spacing: 6) {
            Image(systemName: preview.icon)
                .foregroundStyle(Color.accentColor)
            Text(preview.title)
                .lineLimit(1)
        }
        .shioriFont(.callout)
        .padding(.horizontal, 10)
        .padding(.vertical, 7)
        .frame(width: 190, alignment: .leading)
        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 7))
        .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(Color.primary.opacity(0.15)))
        .shadow(radius: 4, y: 2)
        .accessibilityHidden(true)
    }

    private func sidebarDropIndicator(after: Bool) -> some View {
        VStack(spacing: 0) {
            if after { Spacer(minLength: 0) }
            Capsule().fill(Color.accentColor).frame(height: 3)
            if !after { Spacer(minLength: 0) }
        }
        .allowsHitTesting(false)
    }

    private func sidebarThreadRow(
        _ thread: ThreadItem, children: [ThreadItem] = [], childrenCollapsed: Bool = false,
        isChild: Bool = false, canPin: Bool = false
    ) -> some View {
        let isPinned = store.pinnedThreadIds.contains(thread.id)
        let isSelected = (store.selectedThreadId == thread.id)
        let isUnread = store.isThreadUnread(thread)
        let help = sidebarThreadHelpText(thread)
        let sessionNumber = thread.sidebarSessionID
        let hidden = childrenCollapsed ? children : []
        return Button {
            sidebarCursor.id = thread.id
            isSidebarSessionListFocused = true
            store.selectThread(thread.id, focusPrompt: false)
        } label: {
            SidebarSessionLabel(
                thread: thread, selected: isSelected, unread: isUnread, isChild: isChild,
                childCount: children.count, hidden: hidden, isUnread: store.isThreadUnread,
                time: relativeTimeString(thread.updatedAt), language: language,
                showProject: showsRecent && !thread.isArchived && !isChild
            )
            .padding(.horizontal, 10)
            .padding(.vertical, 7)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                isSelected ? (palette.map { Color(nsColor: $0.selection) } ?? Color.accentColor.opacity(0.18)) : Color.clear,
                in: RoundedRectangle(cornerRadius: 7)
            )
            .overlay {
                KeyboardFocusRing(focused: isSidebarSessionListFocused && sidebarCursor.id == thread.id,
                                  surface: palette?[1] ?? .windowBackgroundColor)
            }
            .overlay(alignment: .leading) {
                if isSelected, let palette, EditorPalette.contrast(palette.selection, palette[1]) < 3 {
                    Capsule().fill(palette.mark(13, on: palette.selection))
                        .frame(width: 3).padding(.vertical, 5).padding(.leading, 3)
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .id(thread.id)
        .accessibilityAddTraits(isSelected ? .isSelected : [])
        .help(help)
        .accessibilityHint(help)
        .contextMenu {
            if canPin || isPinned {
                Button {
                    withAnimation(.easeInOut(duration: 0.15)) {
                        store.toggleThreadPin(thread.id)
                    }
                } label: {
                    Label(isPinned ? UIString.unpin.text(language) : UIString.pin.text(language), systemImage: isPinned ? "pin.slash" : "pin")
                }
            }
            if !thread.readOnly {
                forkMenuButton(thread)
                Button(UIString.renameEllipsis.text(language)) {
                    presentRename(thread)
                }
                .disabled(!canPresentRename)
                Divider()
            }
            Button(String(format: UIString.copySessionMenu.text(language), sessionNumber)) {
                copyToPasteboard(sessionNumber)
            }
            Button(language.resolved() == .japanese ? "セッションリンクをコピー" : "Copy Session Link") {
                copyToPasteboard("shiori://session/\(thread.id)")
            }
            Button(UIString.openWorkingFinder.text(language)) {
                store.revealInFinder(thread.cwd)
            }
            if !thread.readOnly && thread.isArchived {
                Divider()
                Button(UIString.restoreArchive.text(language)) {
                    store.unarchiveThread(thread)
                }
                Button(UIString.deleteThreadEllipsis.text(language), role: .destructive) {
                    store.requestDeleteThread(thread)
                }
            } else if !thread.readOnly {
                Divider()
                Button(String(format: UIString.archiveDeletes.text(language), ThreadItem.archiveRetentionDays().formatted())) {
                    store.archiveThread(thread)
                }
                .disabled(!store.canArchive(thread))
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
        let status = thread.displayStatus
        var lines = ["\(thread.sidebarSessionID) \(thread.title)"]
        if let owner = thread.ownerDisplayName { lines.append(owner) }
        if let badge = thread.desktopStatus { lines.append(badge.label(language, error: thread.resolvedErrorKind)) }
        if thread.readOnly { lines.append(UIString.readOnly.text(language)) }
        if thread.forkFrom != nil { lines.append(UIString.forkLabel.text(language)) }
        if thread.handoffFrom?.isEmpty == false { lines.append(UIString.handedOffFrom.text(language)) }
        if thread.handoffTo?.isEmpty == false { lines.append(UIString.handedOffTo.text(language)) }
        switch status {
        case .outcomeUnknown: lines.append(UIString.approvalOutcomeUnknown.text(language))
        case .manualRecovery: lines.append(thread.crashRecovery?.localizedError(language) ?? UIString.interruptedShutdown.text(language))
        case .run(.waitingPermission) where !thread.readOnly && !thread.isArchived:
            lines.append((thread.canAnswerPermission == false ? UIString.cannotAnswer : .awaitingApprovalHelp).text(language))
        case .run(.needsPermission) where !thread.readOnly && !thread.isArchived:
            lines.append(UIString.permissionContinue.text(language))
        case .run(.error):
            if let message = thread.resolvedErrorMessage { lines.append(message) }
        default: break
        }
        return lines.joined(separator: "\n")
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
                detailView(compactEditor: geometry.size.height < 700)
                    .frame(width: !hasRightPane ? availableWidth : availableWidth - previewWidth - dividerWidth)
                    .clipped()
                    .overlay(alignment: .topTrailing) {
                        PermissionPopupOverlay(store: store)
                    }

                if hasRightPane {
                    Rectangle()
                        .fill(Color(nsColor: .separatorColor))
                        .frame(width: 1)
                        .frame(width: dividerWidth)
                        .contentShape(Rectangle())
                        .gesture(DragGesture(minimumDistance: 0, coordinateSpace: .named("file-preview-split"))
                            .onChanged { previewPaneWidth = availableWidth - $0.location.x - dividerWidth / 2 })
                        .help(UIString.resizePreview.text(language))
                        .accessibilityLabel(UIString.previewWidth.text(language))
                        .accessibilityAdjustableAction { direction in
                            switch direction {
                            case .increment: previewPaneWidth = previewWidth + 24
                            case .decrement: previewPaneWidth = previewWidth - 24
                            @unknown default: break
                            }
                        }

                    if reviewing, let target = store.reviewTarget {
                        let review = Binding(
                            get: { reviews[target] ?? ReviewDraft() },
                            set: { reviews[target] = $0 }
                        )
                        ReviewPane(
                            cwd: target.cwd, file: previewedFile, draft: review, language: language,
                            canSubmit: store.canTypePrompt,
                            onSubmit: { store.appendReview($0, to: target) },
                            onClose: { reviewing = false }
                        )
                        .id(target)
                        .frame(width: previewWidth)
                    } else if let previewedFile {
                        FileLinkPreviewPane(target: previewedFile) { self.previewedFile = nil }
                            .frame(width: previewWidth)
                    }
                }
            }
            .environment(\.openFileLinkPreview, { reviewing = false; previewedFile = $0 })
            .coordinateSpace(name: "file-preview-split")
        }
    }

    @ViewBuilder
    private func detailView(compactEditor: Bool) -> some View {
        VStack(spacing: 0) {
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
                    .help(UIString.dismissNotification.text(language))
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
                    Text(String(format: UIString.coreNotice.text(language), notice))
                        .font(.callout)
                        .lineLimit(2)
                        .truncationMode(.tail)
                    Spacer()
                    Button(UIString.checkStatus.text(language)) {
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
                    .help(UIString.dismissCoreWarning.text(language))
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
                    Button(UIString.retry.text(language)) {
                        store.requestListRefresh()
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
                    Label(UIString.couldNotOpenThread.text(language), systemImage: "exclamationmark.triangle")
                } description: {
                    Text(detailError).textSelection(.enabled)
                } actions: {
                    Button(UIString.retry.text(language)) {
                        store.selectThread(store.selectedThreadId, focusPrompt: false)
                    }
                }
            } else if let id = store.selectedThreadId {
                if let replica = store.selectedThread, replica.id == id {
                    let control = store.liveControl(for: replica)
                    let thread = control?.display(replica) ?? replica
                    VStack(spacing: 0) {
                        threadHeader(thread)
                        if thread.displayStatus == .outcomeUnknown {
                            Divider()
                            HStack {
                                Label(UIString.approvalOutcomeUnknown.text(language), systemImage: thread.displayStatus.symbol)
                                Spacer()
                                if !thread.readOnly && !thread.isArchived {
                                    Button(UIString.approvalReview.text(language)) { store.reviewApprovalRecovery(threadId: thread.id) }
                                        .disabled(store.isSending)
                                }
                            }
                            .padding(12)
                            .background(.orange.opacity(0.10))
                        } else if thread.displayStatus == .manualRecovery, let recovery = thread.crashRecovery {
                            Divider()
                            if thread.needsManualCrashResume {
                                crashRecoveryBanner(thread, recovery: recovery)
                            } else {
                                Label(recovery.localizedError(language) ?? UIString.interruptedShutdown.text(language), systemImage: thread.displayStatus.symbol)
                                    .padding(12)
                            }
                        }
                        if thread.status == .error {
                            Divider()
                            threadErrorBanner(thread)
                        } else if thread.displayStatus == .run(.needsPermission) {
                            Divider()
                            permissionEndedBanner(thread)
                        }
                        Divider()
                        conversationView(thread)
                            .onChange(of: previousFieldTrigger) {
                                guard canRun(.messages) else { return }
                                focusSettings(backwards: true, thread: thread, compact: compactEditor)
                            }
                            .overlay {
                                KeyboardFocusRing(focused: editorFocus == .messages, surface: palette?[0] ?? .textBackgroundColor)
                            }
                            .onKeyPress { press in
                                // A focusable child such as the running banner can receive
                                // message focus. Keep pane traversal available there.
                                if editorFocus != .messages {
                                    guard !(NSApp.keyWindow?.firstResponder is NSTextView),
                                          let action = press.binding("session_messages"),
                                          ["prompt", "settings", "sessionList"].contains(action) else { return .ignored }
                                }
                                return handleMessageKey(press, thread: thread, compact: compactEditor)
                            }
                            .frame(minHeight: 120)
                            .onChange(of: thread.rewindTurnId) {
                                scrollCoalescer.saved[thread.id] = nil
                            }
                        if !thread.readOnly && !thread.isArchived || control != nil {
                            editorView(thread, compact: compactEditor, live: control)
                                .layoutPriority(1)
                        } else {
                            Divider()
                            threadAccessBar(thread)
                        }
                    }
                    .background {
                        if let control {
                            LiveObservation(store: store, control: control, knownTurnId: replica.turns.last?.id)
                                .id(control.journal.ref)
                        }
                    }
                    .onChange(of: visibleReadPosition(for: replica), initial: true) { _, position in
                        if let position { store.markThreadRead(position) }
                    }
                } else {
                    ProgressView(UIString.loadingThread.text(language))
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            } else {
                ContentUnavailableView {
                    Label(store.threads.isEmpty ? UIString.startConversationShiori.text(language) : UIString.selectThread.text(language), systemImage: "bubble.left.and.bubble.right")
                } description: {
                    Text(store.threads.isEmpty
                         ? UIString.chooseFolderInstruction.text(language)
                         : UIString.openConversationInstruction.text(language))
                } actions: {
                    Button(UIString.newDraftTitle.text(language)) { store.createNewDraft() }
                        .buttonStyle(.borderedProminent)
                        .help(String(format: UIString.newDraftShortcut.text(language), Keymap.current.label("app.newSession")))
                }
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background {
            // Keep the keyboard target mounted while the conversation is replaced by a loading view.
            Color(nsColor: palette?[0] ?? .textBackgroundColor)
                .ignoresSafeArea(edges: .top)
                .focusable(store.selectedThreadId != nil && store.detailError == nil)
                .focusEffectDisabled()
                .focused($editorFocus, equals: .messages)
                .onChange(of: editorFocus) {
                    waitingForG = false
                }
                .onChange(of: store.selectedThreadId) {
                    waitingForG = false
                }
                .onKeyPress { press in
                    guard store.detailError == nil, let thread = store.selectedThread,
                          thread.id == store.selectedThreadId else { return .ignored }
                    return handleMessageKey(press, thread: thread, compact: compactEditor)
                }
        }
        .toolbar {
            ToolbarItemGroup(placement: .navigation) {
                sessionNavigationButton(.back, systemImage: "chevron.backward")
                sessionNavigationButton(.forward, systemImage: "chevron.forward")
            }
            ToolbarItem(placement: .automatic) {
                let title = language.resolved() == .japanese ? "レビュー" : "Review"
                Button { reviewing.toggle() } label: {
                    Label(title, systemImage: reviewing ? "text.bubble.fill" : "text.bubble")
                }
                .help(title)
                .disabled(!reviewing && (!store.canTypePrompt || store.remoteDraft != nil))
            }
            ToolbarItem(placement: .automatic) {
                Button {
                    showCoreStatus.toggle()
                    if showCoreStatus {
                        Task { await store.loadCoreStatus() }
                    }
                } label: {
                    Label(UIString.status.text(language), systemImage: "externaldrive")
                }
                .popover(isPresented: $showCoreStatus) {
                    CoreStatusPopoverView(store: store)
                }
                .help(UIString.showCoreStatus.text(language))
            }
            ToolbarItem(placement: .automatic) {
                Button {
                    showQuota = true
                    Task { await store.loadQuota() }
                } label: {
                    Label(UIString.aiQuotasTitle.text(language), systemImage: "chart.bar")
                }
                .help(UIString.showQuotas.text(language))
            }
            ToolbarItem(placement: .automatic) {
                Button {
                    store.showsSettings = true
                } label: {
                    Label(UIString.settingsTitle.text(language), systemImage: "gearshape")
                }
                .help(String(format: UIString.openSettings.text(language), Keymap.current.label("app.settings")))
            }
            ToolbarItem(placement: .automatic) {
                Button {
                    runSessionShortcut(.shortcuts)
                } label: {
                    Label(UIString.shortcuts.text(language), systemImage: "keyboard")
                }
                .help(UIString.showShortcuts.text(language))
                .popover(isPresented: Binding(
                    get: { keyboardPanel == .shortcuts },
                    set: { if !$0 && keyboardPanel == .shortcuts { dismissKeyboardPanel(restoreFocus: true) } }
                )) {
                    let pinned = shortcutTarget.map { store.pinnedThreadIds.contains($0.id) } ?? false
                    VStack(spacing: 4) {
                        ForEach(SessionShortcut.allCases) { shortcut in
                            Button {
                                runSessionShortcut(shortcut)
                            } label: {
                                HStack {
                                    Text(shortcut.localizedTitle(language, pinned: pinned))
                                    Spacer(minLength: 20)
                                    Text(Keymap.current.label(shortcut.bindingName(in: shortcutScope)))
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
                    .onDisappear {
                        guard let shortcut = pendingShortcutFocus else { return }
                        pendingShortcutFocus = nil
                        runSessionShortcut(shortcut)
                    }
                }
            }
        }
    }

    private func visibleReadPosition(for thread: ThreadItem) -> ThreadReadPosition? {
        guard !thread.turns.isEmpty, appearsActive,
              !store.showsSettings, !showQuota, keyboardPanel != .search else { return nil }
        return visibleEnd == ThreadReadPosition(thread) ? visibleEnd : nil
    }

    private func sharedHandoffRow(_ target: ThreadRef, toChild: Bool) -> some View {
        let resolved = target.canOpen(in: store.threads)
        let reference = "\(target.machineId) / \(target.threadId)"
        let label = toChild
            ? String(format: UIString.continuedIn.text(language), reference, "")
            : String(format: UIString.continuedFrom.text(language), reference)
        return Button {
            store.openHandoff(target)
        } label: {
            HStack(spacing: 6) {
                Image(systemName: toChild ? "arrow.turn.up.right" : "arrow.turn.down.left")
                Text(verbatim: label)
                    .fixedSize(horizontal: false, vertical: true)
                if !resolved {
                    Text(UIString.unresolvedHandoff.text(language))
                        .foregroundStyle(.secondary)
                }
            }
            .shioriFont(.callout)
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Color.accentColor.opacity(0.08), in: RoundedRectangle(cornerRadius: 7))
        }
        .buttonStyle(.plain)
        .disabled(!resolved)
    }

    @ViewBuilder
    private func conversationView(_ thread: ThreadItem) -> some View {
        let hasSharedLinks = thread.parentHandoff != nil || thread.childHandoffs?.isEmpty == false
        let linkRows = handoffLinkRows(for: thread) { store.threadTitle(for: $0) }
        let outgoing = store.outgoingDraft.flatMap { $0.id == thread.id ? $0.draft : nil }
        let contentSpace = "conversation-content"
        let latestTurnID = thread.turns.last?.id
        let bottomID = latestTurnID ?? "conversation-bottom"
        let rowIDs = thread.turns.isEmpty ? [bottomID] : thread.turns.map(\.id)
        let position = ThreadReadPosition(store.selectedThread ?? thread)
        if outgoing == nil && thread.turns.isEmpty && linkRows.isEmpty && !hasSharedLinks && !thread.readOnly && !thread.isArchived {
            ContentUnavailableView(
                UIString.startConversation.text(language),
                systemImage: "bubble.left",
                description: Text(UIString.sendFirstMessage.text(language))
            )
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            ScrollViewReader { proxy in
                let earlier: () -> Void = {
                    Task {
                        await store.loadEarlierTurns()
                        guard let full = store.selectedThread, full.id == thread.id,
                              let first = thread.turns.first,
                              let index = full.turns.firstIndex(where: { $0.id == first.id }),
                              let previous = promptTarget(in: full.turns, origins: [index: 0], forward: false) else { return }
                        proxy.scrollTo(full.turns[previous].id, anchor: .top)
                    }
                }
                GeometryReader { viewport in
                    ScrollView {
                        LazyVStack(alignment: .leading, spacing: 22) {
                            if thread.hasEarlierTurns {
                                Button(UIString.loadEarlierTurns.text(language), action: earlier)
                                    .disabled(store.loadingHistory)
                                    .frame(maxWidth: .infinity)
                            }
                            if hasSharedLinks || !linkRows.isEmpty {
                                VStack(alignment: .leading, spacing: 6) {
                                    if let link = thread.parentHandoff {
                                        sharedHandoffRow(link.parent, toChild: false)
                                    }
                                    ForEach(thread.childHandoffs ?? [], id: \.self) { link in
                                        sharedHandoffRow(link.child, toChild: true)
                                    }
                                    ForEach(linkRows) { row in
                                        Button {
                                            store.selectThread(row.id, focusPrompt: false)
                                        } label: {
                                            HStack(spacing: 6) {
                                                Image(systemName: row.toChild ? "arrow.turn.up.right" : "arrow.turn.down.left")
                                                    .shioriFont(.caption, weight: .semibold)
                                                    .foregroundStyle(Color.accentColor)
                                                let title = store.threadTitle(for: row.id).flatMap { $0.isEmpty ? nil : $0 } ?? row.id
                                                let extra = row.extraCount > 0 ? String(format: UIString.andMore.text(language), Int64(row.extraCount)) : ""
                                                Text(row.toChild
                                                    ? String(format: UIString.continuedIn.text(language), title, extra)
                                                    : String(format: UIString.continuedFrom.text(language), title))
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
                                        .help(row.toChild ? UIString.openDestination.text(language) : UIString.openSource.text(language))
                                    }
                                }
                            }

                            // Keep the long reply in the same lazy row when a new turn becomes the tail.
                            ForEach(Array(rowIDs.enumerated()), id: \.element) { index, id in
                                let isTail = id == bottomID
                                VStack(alignment: .leading, spacing: 22) {
                                    if !thread.turns.isEmpty {
                                        conversationTurn(thread, index: index, turn: thread.turns[index])
                                    }
                                    if isTail, store.sessionStatus(thread) == .run(.running) {
                                        RunningStatusBanner(thread: thread)
                                    }

                                    if isTail, let outgoing {
                                        VStack(alignment: .trailing, spacing: 6) {
                                            if !outgoing.prompt.isEmpty {
                                                Text(verbatim: outgoing.prompt)
                                                    .shioriFont(.body, lineSpacing: 3)
                                                    .lineLimit(6)
                                            }
                                            if let attachments = outgoing.attachments {
                                                PromptAttachmentsView(attachments: attachments)
                                            }
                                            Label(UIString.sending.text(language), systemImage: "clock")
                                                .shioriFont(.caption)
                                                .foregroundStyle(.secondary)
                                        }
                                        .padding(.horizontal, 12)
                                        .padding(.vertical, 9)
                                        .background(Color.accentColor.opacity(0.13), in: RoundedRectangle(cornerRadius: 12))
                                        .frame(maxWidth: .infinity, alignment: .trailing)
                                    }
                                    if isTail {
                                        Color.clear.frame(height: 1)
                                    }
                                }
                                .turnOrigin(thread.turns.isEmpty ? -1 : index)
                                .onGeometryChange(for: ConversationScrollMetrics?.self) { geometry in
                                    guard isTail, let bounds = geometry.bounds(of: .scrollView), bounds.height > 0 else { return nil }
                                    let frame = geometry.frame(in: .scrollView)
                                    return ConversationScrollMetrics(
                                        distanceFromBottom: Int((frame.maxY - bounds.height).rounded()),
                                        scrollOffset: Int((geometry.frame(in: .named(contentSpace)).minY - frame.minY).rounded()),
                                        viewportHeight: Int(bounds.height.rounded()),
                                        tailHeight: Int(frame.height.rounded()),
                                        position: position,
                                        latestTurnID: latestTurnID
                                    )
                                } action: { metrics in
                                    guard let metrics, store.selectedThreadId == thread.id else { return }
                                    if scrollCoalescer.lastMetrics?.position.id != thread.id {
                                        scrollCoalescer.reset()
                                    }
                                    let first = scrollCoalescer.lastMetrics == nil
                                    let follow = scrollCoalescer.updateMetrics(metrics)
                                    if first {
                                        if let saved = scrollCoalescer.saved[thread.id],
                                           !saved.isAtBottom || saved.position != position {
                                            let offset = max(0, saved.scrollOffset)
                                            let anchor = metrics.anchor(for: offset)
                                            if metrics.scrollOffset != offset, !metrics.isAtBottom || anchor.y < 1 {
                                                visibleEnd = nil
                                                scrollCoalescer.schedule(proxy: proxy, targetID: contentSpace, restoreOffset: offset)
                                                return
                                            }
                                        } else {
                                            scrollCoalescer.schedule(proxy: proxy, targetID: contentSpace)
                                        }
                                    }
                                    guard !scrollCoalescer.restoring else { return }
                                    scrollCoalescer.saved[thread.id] = metrics
                                    visibleEnd = metrics.visibleEnd
                                    if follow {
                                        scrollCoalescer.schedule(proxy: proxy, targetID: bottomID, following: true)
                                    }
                                }
                            }
                        }
                        .padding(.horizontal, 24)
                        .padding(.top, 22)
                        .frame(maxWidth: 840)
                        .frame(maxWidth: .infinity, minHeight: viewport.size.height, alignment: .top)
                        // Lazy layout can revise the estimated height before the tail is visible.
                        // Keep targeting the last row until it reports its own geometry.
                        .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { _ in
                            guard store.selectedThreadId == thread.id,
                                  scrollCoalescer.lastMetrics?.position.id != thread.id else { return }
                            scrollCoalescer.schedule(proxy: proxy, targetID: bottomID)
                        }
                        .background(ConversationScrollProbe(owner: scrollCoalescer))
                        .id(contentSpace)
                        .coordinateSpace(name: contentSpace)
                        .environment(\.messageThreadLinks, MessageThreadLinks(store.threads) { id in
                            store.selectThread(id, focusPrompt: false)
                        })
                    }
                    .conversationScrollAnchor()
                    .onChange(of: bottomID) { oldID, newID in
                        scrollCoalescer.retargetBottom(from: oldID, to: newID)
                        // The old tail can leave the lazy viewport before the new one reports its geometry.
                        // Queued turns advance the finished count and use the existing geometry-based follow.
                        guard visibleEnd == position else { return }
                        scrollCoalescer.schedule(proxy: proxy, targetID: bottomID)
                    }
                    .onChange(of: thread.rewindTurnId) {
                        scrollCoalescer.reset()
                        scrollCoalescer.schedule(proxy: proxy, targetID: bottomID)
                    }
                    .onDisappear {
                        if scrollCoalescer.lastMetrics?.position.id == thread.id {
                            scrollCoalescer.reset()
                            visibleEnd = nil
                        }
                    }
                    .overlayPreferenceValue(TurnOrigins.self) { origins in
                        VStack {
                            ForEach([false, true], id: \.self) { forward in
                                let target = promptTarget(in: thread.turns, origins: origins, forward: forward)
                                let title = (forward ? UIString.nextPrompt : .previousPrompt).text(language)
                                let jump: () -> Void = {
                                    guard let target else {
                                        if forward {
                                            proxy.scrollTo(bottomID, anchor: .bottom)
                                        } else if thread.hasEarlierTurns {
                                            earlier()
                                        }
                                        return
                                    }
                                    proxy.scrollTo(thread.turns[target].id, anchor: .top)
                                }
                                let disabled = forward
                                    ? thread.turns.isEmpty || (origins[thread.turns.count - 1] != nil && visibleEnd == position)
                                    : target == nil && (!thread.hasEarlierTurns || store.loadingHistory)
                                Button(action: jump) {
                                    Label(title, systemImage: forward ? "arrow.down" : "arrow.up")
                                        .labelStyle(.iconOnly)
                                }
                                .onChange(of: disabled ? nil : (target ?? thread.turns.count), initial: true) { _, _ in
                                    navigationDriver?.register(key: forward ? "next-prompt" : "previous-prompt", toggle: jump, isExpanded: { !disabled })
                                }
                                .disabled(disabled)
                                .onChange(of: promptJump) { old, new in
                                    if !disabled && forward == (new > old) { jump() }
                                }
                                .help(title)
                            }
                        }
                        .buttonStyle(.bordered)
                        .buttonBorderShape(.circle)
                        .padding(12)
                        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottomTrailing)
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
        if let notice = turn.liveConversationNotice {
            Label(notice, systemImage: "info.circle").foregroundStyle(.secondary).shioriFont(.caption)
        }
        TurnCardView(
            turn: turn, cwd: thread.cwd, provider: thread.provider,
            hasLiveTail: store.sessionStatus(thread) == .run(.running) && index == thread.turns.count - 1,
            readOnly: thread.readOnly && !(turn.id == thread.currentTurnId && store.sessionStatus(thread) != nil),
            subagentLinks: (thread.subagentTo ?? []).filter { $0.parentTurnId == turn.id },
            subagentThreads: store.threads,
            onOpenSubagent: { store.selectThread($0, focusPrompt: false) },
            onRewind: store.canRewindSelection(thread) && !store.isSending && !store.isSelectingThread ? {
                Task { await store.changeRewind(in: thread, to: turn.id) }
            } : nil,
            onFork: thread.readOnly || thread.isArchived ? nil : {
                Task { await store.forkThread(id: thread.id, turnId: turn.id) }
            }
        )
        if turn.id == thread.forkTurnId {
            HStack(spacing: 10) {
                Divider()
                Label(UIString.forkDivider.text(language), systemImage: "arrow.triangle.branch")
                    .shioriFont(.caption)
                    .fixedSize()
                Divider()
            }
            .foregroundStyle(.secondary)
        }
    }

    private func threadAccessBar(_ thread: ThreadItem) -> some View {
        let remaining = thread.archiveDaysRemaining()
        let expiration = switch remaining {
        case _ where thread.archiveExpired, 0?: UIString.retentionExpired.text(language)
        case let days?: days == 1 ? UIString.oneDayRemaining.text(language) : String(format: UIString.daysRemaining.text(language), Int64(days))
        case nil: ""
        }
        return HStack(spacing: 12) {
            if thread.isArchived {
                Label(String(format: UIString.archivedWithExpiration.text(language), expiration), systemImage: "archivebox")
            } else {
                Label(UIString.remoteReadOnly.text(language), systemImage: "lock")
                    .help(thread.ownerMachineId ?? "")
            }
            Spacer()
            if !thread.readOnly {
                Button(UIString.restore.text(language)) { store.unarchiveThread(thread) }
                    .buttonStyle(.borderedProminent)
            }
        }
        .shioriFont(.callout)
        .foregroundStyle(.secondary)
        .padding(.horizontal, 24)
        .padding(.vertical, 12)
        .foregroundStyle(Color(nsColor: palette?.chromeText ?? .labelColor))
        .background(Color(nsColor: palette?[1] ?? .windowBackgroundColor))
    }

    private func threadHeader(_ thread: ThreadItem) -> some View {
        let listed = store.threads.first { $0.id == thread.id && $0.ownerMachineId == thread.ownerMachineId }
        let sessionNumber = (listed ?? thread).sidebarSessionID
        let showHandoff = canHandoff(thread)
        let copiedShortId = (copiedHeaderShortId == thread.id)

        return HStack(alignment: .top, spacing: 14) {
            VStack(alignment: .leading, spacing: 7) {
                HStack(spacing: 8) {
                    Text(thread.title)
                        .shioriFont(.title2, weight: .semibold)
                        .lineLimit(1)
                        .truncationMode(.tail)
                        .textSelection(.enabled)
                        .accessibilityAddTraits(.isHeader)
                        .help(thread.title)
                    if !thread.readOnly {
                        Button {
                            presentRename(thread)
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
                        .disabled(!canPresentRename)
                        .help(String(format: UIString.renameSessionHelp.text(language), Keymap.current.label("app.rename")))
                        .accessibilityLabel(UIString.renameSession.text(language))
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
                        .foregroundStyle(Color(nsColor: palette.map { $0.text(on: $0[1], secondary: !copiedShortId) } ?? .secondaryLabelColor))
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                    }
                    .buttonStyle(.plain)
                    .fixedSize()
                    .help(String(format: UIString.copySessionHelp.text(language), sessionNumber, thread.id))
                    .accessibilityLabel(String(format: UIString.copySessionLabel.text(language), sessionNumber))
                    .task(id: copiedHeaderShortId) {
                        if copiedHeaderShortId == thread.id {
                            try? await Task.sleep(for: .seconds(1.5))
                            if !Task.isCancelled && copiedHeaderShortId == thread.id {
                                copiedHeaderShortId = nil
                            }
                        }
                    }
                    if let live = store.liveControl(for: thread), live.session?.online != true {
                        let checking = live.session == nil && !live.unavailable
                        Text(checking ? (language.resolved() == .japanese ? "照会中" : "Checking") :
                                String(format: UIString.statusAtSync.text(language), thread.displayStatus.label(language)))
                            .shioriFont(.caption).foregroundStyle(.secondary)
                        if !checking { Image(systemName: "wifi.slash").help(language.liveProblem("offline")) }
                    } else if thread.readOnly && store.liveControl(for: thread)?.session?.promptAction == nil {
                        Image(systemName: "lock")
                            .foregroundStyle(Color(nsColor: palette.map { $0.text(on: $0[1], secondary: true) } ?? .secondaryLabelColor))
                            .accessibilityLabel(UIString.readOnly.text(language))
                    }
                    if !thread.isArchived, let status = store.sessionStatus(thread) {
                        LocalizedStatusBadge(status: status, error: thread.resolvedErrorKind)
                            .fixedSize()
                    }
                }

                SessionLocation(store: store, thread: thread, ownerName: listed?.ownerDisplayName, language: language,
                                canHandoff: showHandoff)
                .shioriFont(.caption)
                .foregroundStyle(Color(nsColor: palette.map { $0.text(on: $0[1], secondary: true) } ?? .secondaryLabelColor))
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            if !thread.readOnly || showHandoff {
                Menu {
                    if showHandoff {
                        Button {
                            store.presentHandoff(thread, preferredMode: nil)
                        } label: {
                            Label(UIString.handOff.text(language), systemImage: "arrow.right.circle")
                        }
                        .help(UIString.handoffHelp.text(language))
                        .disabled(store.isSending)
                    }
                    if !thread.readOnly {
                        forkMenuButton(thread)
                        Button(UIString.renameEllipsis.text(language)) {
                            presentRename(thread)
                        }
                        .disabled(!canPresentRename)
                        Divider()
                        if thread.isArchived {
                            Button(UIString.deleteThreadEllipsis.text(language), role: .destructive) {
                                store.requestDeleteThread(thread)
                            }
                        } else {
                            Button(UIString.archiveTitle.text(language)) {
                                store.archiveThread(thread)
                            }
                            .disabled(!store.canArchive(thread) || store.isSending)
                        }
                    }
                } label: {
                    Label(UIString.threadActions.text(language), systemImage: "ellipsis.circle")
                        .labelStyle(.iconOnly)
                }
                .menuStyle(.borderlessButton)
                .menuIndicator(.hidden)
                .fixedSize()
                .help(UIString.threadActionsHelp.text(language))
            }
        }
        .padding(.horizontal, 24)
        .padding(.vertical, 15)
        .foregroundStyle(Color(nsColor: palette?.chromeText ?? .labelColor))
        .background(Color(nsColor: palette?[1] ?? .windowBackgroundColor))
    }

    @ViewBuilder
    private func forkMenuButton(_ thread: ThreadItem) -> some View {
        if !thread.isArchived {
            Button {
                Task { await store.forkThread(id: thread.id) }
            } label: {
                Label(UIString.forkLatestReply.text(language), systemImage: "arrow.triangle.branch")
            }
            .disabled(store.isSending || store.isSelectingThread || (thread.finishedTurnCount ?? thread.turns.count) == 0)
        }
    }

    private func canHandoff(_ thread: ThreadItem) -> Bool {
        canHandoffLocally(thread) || (!thread.isArchived && !store.sessionDestinations(for: thread).isEmpty)
    }

    private func canHandoffLocally(_ thread: ThreadItem) -> Bool {
        guard store.sessionProviders.contains(where: { $0 != thread.provider }) else { return false }
        return !thread.readOnly && !thread.isArchived && !thread.status.isActive && !thread.turns.isEmpty
    }

    private func globalManualResumeBanner(_ threads: [ThreadItem]) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "arrow.clockwise.circle.fill")
                .foregroundStyle(.orange)
            if threads.count == 1, let only = threads.first {
                Text(String(format: UIString.resumeOneFailed.text(language), only.title))
                    .font(.callout)
                    .lineLimit(1)
                    .truncationMode(.tail)
                Spacer()
                Button(UIString.openAction.text(language)) {
                    store.selectThread(only.id, focusPrompt: false)
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                if let recovery = only.crashRecovery {
                    Button(UIString.resume.text(language)) {
                        store.resumeInterruptedThread(threadId: only.id, turnId: recovery.interruptedTurnId)
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)
                    .disabled(store.isSending || only.provider.isDisabled || store.lowQuota(for: only.provider, model: only.model) == 0)
                }
            } else {
                Text(String(format: UIString.resumeManyFailed.text(language), Int64(threads.count)))
                    .font(.callout)
                    .lineLimit(1)
                Spacer()
                Button(UIString.showSessions.text(language)) {
                    showManualResumePopover = true
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .popover(isPresented: $showManualResumePopover) {
                    VStack(alignment: .leading, spacing: 8) {
                        Text(UIString.sessionsManualResume.text(language))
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
                                            if let detail = item.crashRecovery?.localizedError(language) {
                                                Text(detail)
                                                    .shioriFont(.caption)
                                                    .foregroundStyle(.secondary)
                                                    .lineLimit(2)
                                            }
                                        }
                                        Spacer(minLength: 8)
                                        Button(UIString.openAction.text(language)) {
                                            showManualResumePopover = false
                                            store.selectThread(item.id, focusPrompt: false)
                                        }
                                        .buttonStyle(.bordered)
                                        .controlSize(.small)
                                        if let recovery = item.crashRecovery {
                                            Button(UIString.resume.text(language)) {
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
                                        .help(UIString.dismissThisNotification.text(language))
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
                Button(UIString.resumeAll.text(language)) {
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
                    Text(UIString.interruptedShutdown.text(language))
                        .shioriFont(.callout, weight: .semibold)
                        .foregroundStyle(.orange)
                    if recovery.attempts > 0 {
                        Text(String(format: UIString.resumeAttempts.text(language), Int64(recovery.attempts), Int64(recovery.maxAttempts)))
                            .shioriFont(.caption)
                            .foregroundStyle(.secondary)
                    }
                }
                Text(recovery.localizedError(language) ?? UIString.resumeFailed.text(language))
                    .shioriFont(.callout)
                    .foregroundStyle(.primary)
                    .lineLimit(3)
                    .truncationMode(.tail)
                    .textSelection(.enabled)
            }
            Spacer(minLength: 0)
            Button(UIString.resume.text(language)) {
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
            .help(UIString.dismissResume.text(language))
        }
        .padding(.horizontal, 24)
        .padding(.vertical, 10)
        .background(.orange.opacity(0.10))
    }

    private func permissionEndedBanner(_ thread: ThreadItem) -> some View {
        HStack(alignment: .top, spacing: 10) {
            Image(systemName: SessionStatus.run(.needsPermission).symbol)
                .foregroundStyle(.orange)
                .padding(.top, 2)
            VStack(alignment: .leading, spacing: 4) {
                Text(UIString.statusNeedsPermission.text(language))
                    .shioriFont(.callout, weight: .semibold)
                Text(thread.resolvedErrorMessage ?? UIString.permissionEnded.text(language))
                    .shioriFont(.callout)
                    .textSelection(.enabled)
                if !thread.isArchived && !thread.readOnly {
                    Text(UIString.permissionContinue.text(language))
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
            Image(systemName: SessionStatus.run(.error).symbol)
                .foregroundStyle(.red)
                .padding(.top, 2)
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(kind.localizedContentLabel(language))
                        .shioriFont(.callout, weight: .semibold)
                        .foregroundStyle(.red)
                    Text(kind.rawValue)
                        .shioriFont(.caption2, design: .monospaced)
                        .foregroundStyle(.secondary)
                    if let resetAt {
                        Text(String(format: UIString.resetsAt.text(language), resetAt))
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
                Button(UIString.retry.text(language)) { store.retryComputerUse(turnId: turn.id) }
                    .buttonStyle(.bordered)
                    .disabled(store.isSending || store.lowQuota(for: thread.provider, model: thread.model) == 0)
            } else if kind == .usageLimit && canHandoff(thread) {
                Button {
                    store.presentHandoff(thread, preferredMode: .quick)
                } label: {
                    Label(UIString.quickHandoff.text(language), systemImage: "arrow.triangle.branch")
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .help(UIString.quickHandoffHelp.text(language))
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
                UIString.warningSandbox.text(language)
            case .agyTurbo:
                UIString.warningSandboxApproval.text(language)
            default:
                UIString.warningApproval.text(language)
            }
            Label {
                Text(message)
                    .fixedSize(horizontal: false, vertical: true)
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

    private func availableSettings(_ thread: ThreadItem) -> [Setting] {
        if thread.readOnly { return store.liveControl(for: thread)?.canEditModel == true ? [.model] : [] }
        if thread.isArchived { return [] }
        guard !thread.status.isActive, !store.isSending else { return [] }
        let caps = providerUICapabilities(for: store.activeEditorProvider, selectedModelOrBase: store.draftModel,
                                          catalog: store.modelCatalog)
        var settings: [Setting] = [.provider]
        if !caps.modelOptions.isEmpty { settings.append(.model) }
        if !caps.availableEfforts.isEmpty { settings.append(.effort) }
        return settings
    }

    private var canTraverseSidebar: Bool {
        canRun(.sidebar) && Keymap.current.traversesSidebar
    }

    private func focusSettings(backwards: Bool, thread: ThreadItem, compact: Bool) {
        let settings = availableSettings(thread)
        let index = settings.firstIndex(of: selectedSetting)
        let next = editorFocus == .settings ? (index ?? 0) + (backwards ? -1 : 1)
            : (backwards ? settings.count - 1 : 0)
        if next < 0 {
            if store.canTypePrompt { store.focusPromptTrigger += 1 }
            else { editorFocus = .messages }
        } else if next >= settings.count && canTraverseSidebar {
            runSessionShortcut(.sidebar)
        } else if next >= settings.count {
            editorFocus = .messages
        } else {
            selectedSetting = settings[next]
            editorFocus = .settings
        }
    }

    private func handleMessageKey(_ press: KeyPress, thread: ThreadItem, compact: Bool) -> KeyPress.Result {
        let action = press.binding("session_messages")
        if action == "rewind", press.phase == .down, store.canRewindSelection(thread) {
            rewindTrigger += 1
            store.focusPromptTrigger += 1
            return .handled
        }
        let pending = waitingForG
        waitingForG = false
        if action == "sessionList" {
            if KeyStroke(press.key, press.modifiers) == KeyStroke(.tab, .shift) && !canTraverseSidebar {
                focusSettings(backwards: true, thread: thread, compact: compact)
            } else {
                runSessionShortcut(.sidebar)
            }
            return .handled
        }
        if action == "prompt", !store.canTypePrompt, press.key == .tab, canTraverseSidebar {
            runSessionShortcut(.sidebar)
            return .handled
        }
        if !thread.isArchived {
            if action == "settings" {
                focusSettings(backwards: true, thread: thread, compact: compact)
                return .handled
            }
            if action == "prompt" && store.canTypePrompt {
                store.focusPromptTrigger += 1
                return .handled
            }
        }
        guard let scroll = scrollCoalescer.probe?.enclosingScrollView else { return .ignored }
        let step = promptJumpStep(key: press.key, modifiers: press.modifiers,
                                  composing: (scroll.window?.firstResponder as? NSTextInputClient)?.hasMarkedText() == true)
        if step != 0 {
            promptJump += step
            return .handled
        }
        let clip = scroll.contentView
        var point = clip.bounds.origin
        switch action {
        case "down": point.y += scroll.verticalLineScroll
        case "up": point.y -= scroll.verticalLineScroll
        case "halfDown": point.y += clip.bounds.height / 2
        case "halfUp": point.y -= clip.bounds.height / 2
        case "bottom": point.y = clip.documentRect.maxY - clip.bounds.height
        case "topTwice":
            guard pending else {
                waitingForG = press.phase == .down
                return .handled
            }
            point.y = 0
        default: return .ignored
        }
        clip.scroll(to: clip.constrainBoundsRect(CGRect(origin: point, size: clip.bounds.size)).origin)
        scroll.reflectScrolledClipView(clip)
        return .handled
    }

    private func editorView(_ thread: ThreadItem, compact: Bool, live: LiveControl?) -> some View {
        let canEditOptions = live?.canEditModel ?? (!thread.status.isActive && !store.isSending)
        let activeProvider = live == nil ? store.activeEditorProvider : thread.provider
        let lowQuota = live == nil ? store.editorLowQuota : nil
        let permissionMode = PermissionMode.displayed(stored: store.remoteDraft?.mode ?? thread.permissionMode, provider: activeProvider)
        let caps = providerUICapabilities(
            for: activeProvider,
            selectedModelOrBase: store.draftModel,
            catalog: store.modelCatalog
        )

        let controls = VStack(alignment: .leading, spacing: 10) {
            if let live {
                LiveNotices(store: store, control: live, language: language)
                if let count = live.session?.queuedCount, count > 0 {
                    Text(String(format: UIString.queuedCount.text(language), Int64(count))).shioriFont(.caption)
                }
            } else {
                PermissionRequestsView(store: store, showsHeading: false)
            }
            if live == nil, let queued = thread.queuedMessages, !queued.isEmpty {
                QueuedMessagesView(thread: thread, messages: queued, store: store, compact: compact)
            }

            if thread.isForkDraft {
                Label(String(format: UIString.forkSharing.text(language), activeProvider.displayName), systemImage: "info.circle")
                    .shioriFont(.caption)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }

            if live == nil, let error = store.modelsError {
                Label(error, systemImage: "exclamationmark.circle")
                    .shioriFont(.caption)
                    .foregroundStyle(.orange)
                    .help(error)
            }

            if thread.rewindTurnId != nil {
                Button {
                    Task { await store.changeRewind(in: thread, to: nil) }
                } label: {
                    Label(UIString.undoRewind.text(language), systemImage: "arrow.uturn.backward")
                }
                .disabled(live.map { $0.locked || $0.session?.canUndoRewind != true } ?? (!thread.canChangeRewind || store.isSending || store.isSelectingThread))
            }
        }

        return VStack(alignment: .leading, spacing: 4) {
            let requests = store.inlinePermissionRequests
            let approvals = live?.session?.approvals ?? []
            let count = live == nil ? requests.count : approvals.count
            let warns = live == nil ? requests.contains { $0.danger?.warns == true } : approvals.contains { $0.danger?.warns == true }
            if count > 0 {
                Label("\(UIString.contentApprovalRequired.text(language)) (\(count))", systemImage: warns ? "exclamationmark.triangle.fill" : "hand.raised.fill")
                    .shioriFont(.caption, weight: .semibold)
                    .foregroundStyle(warns ? Color.red : (palette.map { $0.mark(9, on: $0[1]) } ?? .orange))
                    .accessibilityAddTraits(.isHeader)
            }
            if live == nil || live?.session?.online == true { permissionWarning(permissionMode) }
            if lowQuota == 0 { QuotaWarningLabel(remaining: 0) }
            // Keep a single set of controls so expanding a queue row can start scrolling without losing its state.
            ScrollView {
                controls
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { editorControlsHeight = $0 }
            }
            .frame(maxHeight: editorControlsHeight)
            .id(thread.id)

            if live == nil || live?.session?.promptAction != nil || live?.session?.canStop == true {
                PromptComposer(
                    store: store, live: live, target: live?.session?.registration, thread: thread, language: language, compact: compact,
                    activeProvider: activeProvider, lowQuota: lowQuota, permissionMode: permissionMode,
                    rewindTrigger: rewindTrigger,
                    onEscape: {
                        editorFocus = .messages
                    },
                    onTab: { backwards in
                        if backwards { editorFocus = .messages }
                        else { focusSettings(backwards: false, thread: thread, compact: compact) }
                    }
                ) {
                    ComposerModelPicker(store: store, language: language,
                                        focusedField: editorFocus == .settings ? selectedSetting : nil,
                                        openTrigger: openModelTrigger, disabled: !canEditOptions, live: live)
                        .focusable()
                        .focusEffectDisabled()
                        .focused($editorFocus, equals: .settings)
                        .onKeyPress { press in
                            guard editorFocus == .settings else { return .ignored }
                            let action = press.binding("options")
                            if action == "nextField" || action == "previousField" {
                                focusSettings(backwards: action == "previousField", thread: thread, compact: compact)
                                return .handled
                            }
                            guard canEditOptions else { return .ignored }
                            if action == "open" || (selectedSetting == .model && action == "next") {
                                openModelTrigger += 1
                                return .handled
                            }
                            guard live == nil, action == "previous" || action == "next" else { return .ignored }
                            let delta = action == "previous" ? -1 : 1
                            if selectedSetting == .provider {
                                let providers = ProviderKind.allCases.filter { !$0.isDisabled && store.sessionProviders.contains($0) }
                                if let index = providers.firstIndex(of: store.draftProvider), providers.indices.contains(index + delta) {
                                    store.requestProviderChange(to: providers[index + delta])
                                }
                            } else if selectedSetting == .effort {
                                let levels = (caps.allowsUnspecifiedEffort ? [nil] : []) + caps.availableEfforts.map(Optional.some)
                                if let index = levels.firstIndex(of: store.draftEffort), levels.indices.contains(index + delta) {
                                    store.draftEffort = levels[index + delta]
                                    store.recordCurrentEditorModelSettings()
                                    store.scheduleDraftSave()
                                }
                            } else { return .ignored }
                            return .handled
                        }
                }
                .fixedSize(horizontal: false, vertical: true)
                .id(thread.rewindTurnId)
                .id(thread.id)
                .id(live?.session?.registration)
            }
        }
        .padding(.horizontal, 24)
        .padding(.vertical, 6)
        .frame(maxWidth: 840)
        .frame(maxWidth: .infinity)
        .foregroundStyle(Color(nsColor: palette?.chromeText ?? .labelColor))
        .background(Color(nsColor: palette?[1] ?? .windowBackgroundColor))
    }

    private func relativeTimeString(_ iso: String) -> String {
        guard let date = parseISO8601Date(iso) else { return "" }
        let elapsed = Date().timeIntervalSince(date)
        if elapsed < 60 { return UIString.now.text(language) }
        if elapsed < 3600 { return String(format: UIString.minutesAgo.text(language), Int64(elapsed / 60)) }
        if elapsed < 86400 { return String(format: UIString.hoursAgo.text(language), Int64(elapsed / 3600)) }
        return String(format: UIString.daysAgo.text(language), Int64(elapsed / 86400))
    }
}

extension ThreadItem {
    func queuedActionTitle(_ language: UILanguage) -> String {
        (provider == .codex ? UIString.addToRun : .interruptAndSend).text(language)
    }
}

// Keep draft and cursor observation local so typing doesn't rebuild the conversation or model controls.
private struct PromptComposer<ModelControl: View>: View {
    @Environment(\.editorPalette) private var palette
    let store: AppStore
    let live: LiveControl?
    let target: LiveRegistration?
    let thread: ThreadItem
    let language: UILanguage
    let compact: Bool
    let activeProvider: ProviderKind
    let lowQuota: Double?
    let permissionMode: PermissionMode
    let rewindTrigger: Int
    let onEscape: () -> Void
    let onTab: (Bool) -> Void
    @ViewBuilder let modelControl: () -> ModelControl

    @State private var showsAttachments = false
    @State private var suggestion = PromptSuggestion()
    @State private var promptFocused = false
    @State private var promptCursorUTF16: Int = 0
    @State private var pendingPromptCursorUTF16: Int? = nil
    @State private var promptHistory: (threadID: String, offsetFromEnd: Int, text: String, draftCursor: Int)?
    @State private var rewindSelection: String?
    @State private var skillCompletionIndex: Int = 0
    @State private var dismissedSkillRange: NSRange? = nil

    var body: some View {
        let isInitialDraft = thread.turns.isEmpty && thread.rewindTurnId == nil
        let canEditOptions = live == nil && !thread.status.isActive && !store.isSending
        let canType = store.canTypePrompt && store.selectedThreadId == thread.id
        let recalledPrompt = promptHistory?.threadID == thread.id ? promptHistory?.text : nil
        let displayedPrompt = recalledPrompt ?? draftText
        let busy = live?.busy ?? store.isSending
        let attach: (([PromptAttachment]) -> Void)? = live == nil ? { addPromptAttachments($0) } : nil
        let showStop = live == nil ? thread.status.isActive : live?.session?.canStop == true
        let canSuggest = live == nil && canType && !store.isSending && recalledPrompt == nil
            && rewindSelection == nil && displayedPrompt.isEmpty && store.draftAttachments.isEmpty
        let target = canSuggest ? PromptSuggestion.Target(thread, settingsRevision: store.suggestionSettingsRevision) : nil
        let rawSkillMatch: SkillTriggerMatch? = (live != nil || recalledPrompt != nil || !canType)
            ? nil
            : detectSkillTrigger(in: store.draftPrompt, cursorUTF16: promptCursorUTF16, provider: activeProvider)
        let activeSkillMatch: SkillTriggerMatch? = (rawSkillMatch?.range == dismissedSkillRange) ? nil : rawSkillMatch
        let matchedSkills: [SkillOption] = activeSkillMatch.map { filterSkillOptions(store.availableSkills, query: $0.query) } ?? []
        let selectedSkillIndex = matchedSkills.isEmpty ? 0 : max(0, min(skillCompletionIndex, matchedSkills.count - 1))

        return VStack(alignment: .leading, spacing: 0) {
            if live == nil && !store.draftAttachments.isEmpty {
                let attachments = PromptAttachmentsView(attachments: store.draftAttachments) { index in
                    store.draftAttachments.remove(at: index)
                    store.scheduleDraftSave()
                }
                .disabled(!canType || live != nil)
                Group {
                    if compact {
                        let count = store.draftAttachments.count
                        Button {
                            showsAttachments.toggle()
                        } label: {
                            Label(count == 1 ? UIString.oneAttachment.text(language) :
                                  String(format: UIString.attachmentCount.text(language), Int64(count)),
                                  systemImage: "paperclip")
                                .shioriFont(.caption)
                        }
                        .buttonStyle(.borderless)
                        .popover(isPresented: $showsAttachments) {
                            attachments.frame(width: 320).padding(12)
                        }
                        .onDisappear { showsAttachments = false }
                    } else {
                        attachments
                    }
                }
                .padding([.horizontal, .top], 8)
            }
            PromptEditor(
                text: Binding(
                    get: { displayedPrompt },
                    set: {
                        rewindSelection = nil
                        promptHistory = nil
                        updateDraft($0)
                        dismissedSkillRange = nil
                        skillCompletionIndex = 0
                    }
                ),
                focusTrigger: store.focusPromptTrigger,
                isEditable: canType,
                maximumHeight: compact ? 56 : 76,
                placeholder: isInitialDraft
                    ? UIString.enterMessage.text(language)
                    : (thread.status.isActive
                        ? (live == nil && thread.allowsQueuedSteer
                            ? String(format: UIString.queueWithAction.text(language), thread.queuedActionTitle(language))
                            : UIString.queueFollowUp.text(language))
                        : UIString.enterFollowUp.text(language)),
                suggestion: suggestion.visible(for: target),
                onDismissSuggestion: suggestion.dismiss,
                onFocusChange: { promptFocused = $0 },
                onTab: onTab,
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
                onRewindKey: handleRewindKey,
                onHistoryKey: { older, cursor in
                    recallPrompt(in: thread, older: older, cursor: cursor)
                },
                onAttachments: attach,
                onError: { store.alertMessage = $0 },
                onSubmit: { sendPrompt(in: thread) }
            )
            .frame(maxWidth: .infinity)
            .task(id: target) { await store.loadSuggestion(suggestion, for: target) }
            .onChange(of: rewindTrigger) {
                rewindSelection = userPrompts.last?.id
                if thread.hasEarlierTurns { Task { await store.loadEarlierTurns() } }
            }
            .overlay {
                KeyboardFocusRing(focused: promptFocused, surface: palette?[0] ?? .textBackgroundColor)
            }

            HStack(spacing: 8) {
                Button {
                    choosePromptImages()
                } label: {
                    Label(UIString.attachImage.text(language), systemImage: "paperclip")
                        .labelStyle(.iconOnly)
                }
                .buttonStyle(.borderless)
                .help(UIString.attachImageHelp.text(language))
                .disabled(!canType || live != nil)

                modelControl().frame(minWidth: 80, maxWidth: 330)

                Picker(UIString.permissionMode.text(language), selection: Binding(
                    get: { permissionMode },
                    set: {
                        if store.remoteDraft != nil { store.destinations[thread.id]?.mode = $0 }
                        else { store.setPermissionMode($0) }
                    }
                )) {
                    ForEach(permissionModes(for: activeProvider).filter { mode in
                        store.remoteDraft == nil || ![PermissionMode.allowAll, .agyTurbo, .sandboxDangerFullAccess, .claudeDontAsk, .claudeBypass, .cursorForce].contains(mode)
                    }) { mode in
                        Text(mode.localizedContentLabel(for: activeProvider, language: language)).tag(mode)
                    }
                }
                .labelsHidden()
                .pickerStyle(.menu)
                .lineLimit(1)
                .frame(minWidth: 64, maxWidth: compact ? 115 : 190)
                .help(canEditOptions ? UIString.permissionNextMessage.text(language) : UIString.permissionLocked.text(language))
                .disabled(!canEditOptions)

                Spacer(minLength: 0)
                if showsSaveState {
                    saveIndicator
                }
                if live == nil, let tool = store.editorQuotaTool {
                    QuotaSummaryButton(store: store, tool: tool)
                        .id(tool).layoutPriority(1)
                }

                if showStop {
                    Button(role: .destructive) {
                        store.stopCurrentThread()
                    } label: {
                        Label(UIString.stop.text(language), systemImage: "stop.fill")
                    }
                    .labelStyle(.iconOnly)
                    .buttonStyle(.bordered)
                    .disabled(!store.canStopSelection)
                    .help(live == nil && thread.canStop == false ? UIString.stopFromCLI.text(language) : String(format: UIString.stopShortcut.text(language), Keymap.current.label("app.stop")))
                }
                if live == nil && thread.status == .draft && store.hasDraftContent {
                    let saved = store.isSavedDraft(thread.id)
                    Button { store.saveCurrentDraft() } label: {
                        Label(saved ? UIString.draftSaved.text(language) : UIString.keepDraft.text(language),
                              systemImage: saved ? "checkmark" : "bookmark")
                            .labelStyle(.iconOnly)
                    }
                    .buttonStyle(.bordered)
                    .fixedSize()
                    .disabled(!store.canSaveCurrentDraft || recalledPrompt != nil)
                    .help(String(format: UIString.saveDraftHelp.text(language), Keymap.current.label("app.newSession")))
                }
                Button {
                    sendPrompt(in: thread)
                } label: {
                    if busy {
                        Label(UIString.sending.text(language), systemImage: "arrow.up")
                    } else if thread.status.isActive {
                        Label(UIString.queue.text(language), systemImage: "arrow.up")
                    } else {
                        Label(UIString.send.text(language), systemImage: "arrow.up")
                    }
                }
                .labelStyle(.iconOnly)
                .buttonStyle(.borderedProminent)
                .help(
                    thread.status.isActive
                        ? (live == nil && thread.allowsQueuedSteer
                            ? String(format: UIString.queueSteerHelp.text(language), Keymap.current.label("prompt_field.send"), Keymap.current.label("prompt_field.newline"), thread.queuedActionTitle(language))
                            : String(format: UIString.queueHelp.text(language), Keymap.current.label("prompt_field.send"), Keymap.current.label("prompt_field.newline")))
                        : String(format: UIString.sendHelp.text(language), Keymap.current.label("prompt_field.send"), Keymap.current.label("prompt_field.newline"))
                )
                .disabled(!canSubmit(displayedPrompt, recalled: recalledPrompt != nil))
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 5)
            if showsSaveState, case .checkSaved = store.saveState {
                Label(store.saveStateText, systemImage: "exclamationmark.triangle.fill")
                    .shioriFont(.caption)
                    .lineLimit(2)
                    .textSelection(.enabled)
                    .help(store.saveStateText)
                    .padding(.horizontal, 8)
                    .padding(.bottom, 5)
            }
        }
        .foregroundStyle(Color(nsColor: palette?.bodyText ?? .labelColor))
        .background { RoundedRectangle(cornerRadius: 11).fill(Color(nsColor: palette?[0] ?? .textBackgroundColor)) }
        .overlay {
            RoundedRectangle(cornerRadius: 11)
                .strokeBorder(.quaternary)
                .allowsHitTesting(false)
        }
        .onChange(of: store.draftPrompt) {
            if !store.draftPrompt.isEmpty { promptHistory = nil }
        }
        .overlay(alignment: .topLeading) {
            if let rewindSelection, store.canRewindSelection(thread) {
                rewindPicker(selected: rewindSelection)
                    .alignmentGuide(.top) { $0[.bottom] + 6 }
                    .zIndex(20)
            } else if let match = activeSkillMatch, !matchedSkills.isEmpty {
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
    }

    private var showsSaveState: Bool {
        live == nil && !store.isSending && !thread.status.isActive && store.hasDraftContent
    }

    private var saveIndicator: some View {
        Group {
            switch store.saveState {
            case .saved: Image(systemName: "checkmark.circle")
            case .unsaved: Image(systemName: "clock")
            case .checkSaved: EmptyView()
            }
        }
        .foregroundStyle(.secondary)
        .accessibilityLabel(store.saveStateText)
        .help(store.saveStateText)
    }

    private var userPrompts: [TurnItem] {
        thread.turns.filter { SubsessionResult.decode(prompt: $0.prompt, messageID: $0.id) == nil }
    }

    private func handleRewindKey(_ key: RewindKey) -> Bool {
        if key == .messages {
            onEscape()
            return true
        }
        guard store.canRewindSelection(thread) else {
            rewindSelection = nil
            return false
        }
        guard let selected = rewindSelection else { return false }
        switch key {
        case .moveUp, .moveDown:
            let prompts = userPrompts
            if let index = prompts.firstIndex(where: { $0.id == selected }) {
                rewindSelection = prompts[min(max(0, index + (key == .moveUp ? -1 : 1)), prompts.count - 1)].id
            }
        case .confirm:
            rewindSelection = nil
            Task { await store.changeRewind(in: thread, to: selected) }
        case .cancel, .dismiss, .messages:
            rewindSelection = nil
            return key == .cancel
        }
        return true
    }

    private func rewindPicker(selected: String) -> some View {
        let prompts = userPrompts
        return ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 2) {
                    ForEach(prompts) { turn in
                        Button {
                            rewindSelection = nil
                            Task { await store.changeRewind(in: thread, to: turn.id) }
                        } label: {
                            Text(turn.prompt.isEmpty
                                ? String(format: UIString.attachmentCount.text(language), Int64(turn.attachments?.count ?? 0))
                                : turn.prompt)
                                .lineLimit(1)
                                .frame(maxWidth: .infinity, minHeight: 26, alignment: .leading)
                                .padding(.horizontal, 6)
                                .background(turn.id == selected ? Color.accentColor.opacity(0.2) : .clear)
                        }
                        .buttonStyle(.plain)
                        .id(turn.id)
                    }
                }
            }
            .frame(height: CGFloat(min(prompts.count, 6)) * 28)
            .onChange(of: selected, initial: true) { proxy.scrollTo(selected) }
        }
        .accessibilityLabel(UIString.rewindToHere.text(language))
        .padding(6)
        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 8))
        .shadow(radius: 4)
    }

    private func recallPrompt(in thread: ThreadItem, older: Bool, cursor: Int) -> Bool {
        let history = promptHistory?.threadID == thread.id ? promptHistory : nil
        guard history != nil || (older && draftText.isEmpty) else { return false }
        let prompts = userPrompts.map(\.prompt).filter {
            !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        }
        guard !prompts.isEmpty else { return false }
        if older && thread.hasEarlierTurns && !store.loadingHistory { Task { await store.loadEarlierTurns() } }
        let next = prompts.count - (history?.offsetFromEnd ?? 0) + (older ? -1 : 1)
        if next < 0 { return true }
        let draftCursor = history?.draftCursor ?? cursor
        if next < prompts.count {
            let text = prompts[next]
            promptHistory = (thread.id, prompts.count - next, text, draftCursor)
            pendingPromptCursorUTF16 = older ? 0 : text.utf16.count
        } else {
            promptHistory = nil
            pendingPromptCursorUTF16 = draftCursor
        }
        promptCursorUTF16 = pendingPromptCursorUTF16 ?? 0
        return true
    }

    private var draftText: String {
        guard let live else { return store.draftPrompt }
        return target.map { live[$0] } ?? ""
    }

    private func updateDraft(_ text: String) {
        if let live {
            guard let target, live.session?.registration == target, !live.locked else { return }
            live[target] = text
        } else {
            store.draftPrompt = text
            store.scheduleDraftSave()
        }
    }

    private func canSubmit(_ text: String, recalled: Bool) -> Bool {
        if let live {
            guard let session = live.session, session.registration == target else { return false }
            return live.submission(session, text: text) != nil
        }
        return store.canSendToDestination && !store.isSending && (recalled || store.hasDraftContent)
            && !activeProvider.isDisabled && lowQuota != 0
    }

    private func sendPrompt(in thread: ThreadItem) {
        guard store.selectedThreadId == thread.id else { return }
        let recalled = promptHistory?.threadID == thread.id ? promptHistory?.text : nil
        if let live {
            guard let session = live.session, session.registration == target, store.selectedLiveControl === live,
                  session.turnId == thread.currentTurnId, session.draftGeneration == thread.draftGeneration,
                  let op = live.submission(session, text: recalled ?? draftText) else { return }
            if let recalled { updateDraft(recalled) }
            promptHistory = nil
            store.performLive(op, control: live)
        } else if store.sendCurrentDraft(recalledPrompt: recalled) {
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
            store.alertMessage = UIString.messageTooLarge.text(language)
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
}

// MARK: - Turn & Events

private struct QueuedMessagesView: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    let thread: ThreadItem
    let messages: [QueuedMessage]
    let store: AppStore
    let compact: Bool
    @State private var showsMessages = false
    @State private var expandedID: String?
    @Environment(\.disclosureTestDriver) private var disclosureDriver

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 8) {
                let count = String(format: UIString.queuedCount.text(language), Int64(messages.count))
                if compact {
                    let toggle = { showsMessages.toggle() }
                    Button(action: toggle) {
                        Label(count, systemImage: showsMessages ? "chevron.down" : "chevron.right")
                            .shioriFont(.caption, weight: .semibold)
                    }
                    .buttonStyle(.plain)
                    .onAppear {
                        disclosureDriver?.register(key: "queue", toggle: toggle, isExpanded: { showsMessages })
                    }
                } else {
                    Label(count, systemImage: "clock")
                        .shioriFont(.caption, weight: .semibold)
                        .foregroundStyle(.secondary)
                }
                if !thread.status.isActive {
                    Text(UIString.sendingPaused.text(language))
                        .shioriFont(.caption2)
                        .foregroundStyle(.orange)
                }
                Spacer(minLength: 0)
                if !thread.status.isActive {
                    Button {
                        store.sendNextQueued()
                    } label: {
                        Label(UIString.sendNext.text(language), systemImage: "play.fill")
                            .shioriFont(.caption)
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    .disabled(store.isSending || thread.provider.isDisabled || store.editorLowQuota == 0)
                }
            }

            if !compact || showsMessages {
                let isSteeringThread = messages.contains { store.steeringMessageIds.contains($0.id) }
                ForEach(Array(messages.enumerated()), id: \.element.id) { index, message in
                    row(message, index: index, isSteeringThread: isSteeringThread)
                }
            }
        }
        .onChange(of: compact) {
            if compact, expandedID != nil { showsMessages = true }
        }
        .padding(compact ? 6 : 10)
        .background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 9))
        .overlay {
            RoundedRectangle(cornerRadius: 9)
                .strokeBorder(.quaternary)
                .allowsHitTesting(false)
        }
    }

    private func row(_ message: QueuedMessage, index: Int, isSteeringThread: Bool) -> some View {
        let isSteeringThis = store.steeringMessageIds.contains(message.id)
        let expanded = expandedID == message.id
        let toggle = { expandedID = expandedID == message.id ? nil : message.id }

        return VStack(alignment: .leading, spacing: 6) {
            HStack(alignment: .top, spacing: 8) {
                Button(action: toggle) {
                    HStack(alignment: .top, spacing: 6) {
                        Label("\(index + 1).", systemImage: expanded ? "chevron.down" : "chevron.right")
                            .shioriFont(.caption, design: .monospaced)
                            .foregroundStyle(.secondary)
                        if !expanded {
                            VStack(alignment: .leading, spacing: 2) {
                                let trimmed = message.prompt.trimmingCharacters(in: .whitespacesAndNewlines)
                                if !trimmed.isEmpty {
                                    Text(trimmed)
                                        .shioriFont(.callout)
                                        .lineLimit(2)
                                }
                                if let attachments = message.attachments, !attachments.isEmpty {
                                    Label(attachments.count == 1 ? UIString.oneAttachment.text(language) : String(format: UIString.attachmentCount.text(language), Int64(attachments.count)), systemImage: "paperclip")
                                        .shioriFont(.caption2)
                                        .foregroundStyle(.secondary)
                                }
                            }
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .help((expanded ? UIString.collapse : .expand).text(language))
                .onAppear {
                    disclosureDriver?.register(key: "queued:\(message.id)", toggle: toggle, isExpanded: { expandedID == message.id })
                }

                if thread.status.isActive && thread.allowsQueuedSteer {
                    Button {
                        store.steerQueuedMessage(message)
                    } label: {
                        Label(isSteeringThis ? UIString.applying.text(language) : thread.queuedActionTitle(language), systemImage: "bolt.fill")
                            .shioriFont(.caption)
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    .disabled(isSteeringThread || thread.provider.isDisabled || store.editorLowQuota == 0)
                    .help(
                        thread.provider == .codex
                            ? UIString.applyWhileRunning.text(language)
                            : UIString.interruptAndApply.text(language)
                    )
                }

                Button {
                    store.editQueuedMessage(message)
                } label: {
                    Label(UIString.returnComposer.text(language), systemImage: "arrow.uturn.down")
                        .labelStyle(.iconOnly)
                }
                .buttonStyle(.borderless)
                .foregroundStyle(.secondary)
                .disabled(isSteeringThis)
                .help(UIString.returnComposerHelp.text(language))

                Button {
                    store.removeQueuedMessage(id: message.id)
                } label: {
                    Label(UIString.removeQueue.text(language), systemImage: "xmark")
                        .labelStyle(.iconOnly)
                }
                .buttonStyle(.borderless)
                .foregroundStyle(.secondary)
                .disabled(isSteeringThis)
                .help(UIString.removeQueueHelp.text(language))
            }
            if expanded {
                if !message.prompt.isEmpty {
                    Text(message.prompt)
                        .shioriFont(.callout)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                }
                if let attachments = message.attachments, !attachments.isEmpty {
                    PromptAttachmentsView(attachments: attachments)
                }
            }
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 5)
        .background(Color(nsColor: .textBackgroundColor).opacity(0.7), in: RoundedRectangle(cornerRadius: 6))
    }
}

private extension View {
    func approvalBox(danger: ApprovalDanger?, popup: Bool = false) -> some View {
        let high = danger?.warns == true
        let shape = RoundedRectangle(cornerRadius: popup ? 12 : 9)
        let fill: Color = high ? .red.opacity(0.12) : (popup ? .clear : .orange.opacity(0.12))
        return background(fill, in: shape)
            .overlay {
                if high || popup {
                    shape.strokeBorder(high ? Color.red : Color.orange.opacity(0.45), lineWidth: high ? 2 : 1)
                        .allowsHitTesting(false)
                }
            }
    }
}

private struct ApprovalExplanation: View {
    let language: UILanguage
    var title: String? = nil
    let context: ApprovalContext?
    let summary: String?
    let reason: String?
    let danger: ApprovalDanger?
    var pending = true

    var body: some View {
        let high = pending && danger?.warns == true
        let insight = danger.map(language.approvalInsight)
        let details = context.map(language.approvalDetails) ?? []
        if title != nil || !details.isEmpty || summary != nil || reason != nil || insight != nil {
            let content = VStack(alignment: .leading, spacing: 8) {
                if let title {
                    Text(verbatim: language.approvalTitle(title))
                        .shioriFont(.body, weight: .medium)
                }
                if high, let insight {
                    Label {
                        Text(verbatim: insight)
                    } icon: {
                        Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.red)
                    }
                    .shioriFont(.body, weight: .bold)
                    .accessibilityAddTraits(.isHeader)
                }
                if high, let reason {
                    Text(verbatim: language.approvalMessage(reason))
                        .shioriFont(.body, weight: .semibold)
                        .fixedSize(horizontal: false, vertical: true)
                }
                ForEach(details.indices, id: \.self) { index in
                    HStack(alignment: .firstTextBaseline, spacing: 10) {
                        Text(verbatim: details[index].label)
                            .shioriFont(.callout, weight: .semibold)
                            .foregroundStyle(.secondary)
                            .frame(width: 112, alignment: .leading)
                        Text(verbatim: details[index].value).shioriFont(.body)
                    }
                }
                if let summary {
                    Text(verbatim: language.approvalMessage(summary)).shioriFont(.body)
                }
                if !high, let insight {
                    Text(verbatim: insight).shioriFont(.callout, weight: .semibold)
                }
                if !high, let reason {
                    Label {
                        Text(verbatim: language.approvalMessage(reason))
                    } icon: {
                        Image(systemName: "info.circle")
                    }
                    .shioriFont(.callout)
                    .foregroundStyle(.secondary)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .fixedSize(horizontal: false, vertical: true)
            .textSelection(.enabled)

            ViewThatFits(in: .vertical) {
                content
                ScrollView { content }
            }
            .frame(maxHeight: 280, alignment: .topLeading)
        }
    }
}

struct ApprovalCard<Actions: View>: View {
    @AppStorage(UILanguage.defaultsKey) private var language = UILanguage.system
    let title: String
    let context: ApprovalContext?
    let summary, reason: String?
    let danger: ApprovalDanger?
    let showsHeading: Bool
    @ViewBuilder let actions: () -> Actions

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            if showsHeading {
                Label(UIString.contentApprovalRequired.text(language), systemImage: "hand.raised.fill")
                    .shioriFont(.caption, weight: .semibold)
                    .foregroundStyle(danger?.warns == true ? Color.primary : .orange)
                    .accessibilityAddTraits(.isHeader)
            }
            ApprovalExplanation(
                language: language, title: title,
                context: context, summary: summary, reason: reason,
                danger: danger
            )
            actions()
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .approvalBox(danger: danger)
    }
}

private struct PermissionRequestsView: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    let store: AppStore
    var showsHeading = true

    var body: some View {
        ForEach(store.inlinePermissionRequests) { request in
            ApprovalCard(title: request.title, context: request.approvalContext, summary: request.approvalSummary,
                         reason: request.approvalReason, danger: request.danger, showsHeading: showsHeading) {
                PermissionActions(request: request, options: request.options, store: store)
            }
        }
    }
}

private struct PermissionActions: View {
    @AppStorage(UILanguage.defaultsKey) private var language = UILanguage.system
    let request: PendingPermissionRequest
    let options: [PermissionOption]
    let store: AppStore

    var body: some View {
        PermissionButtons(options: options, allOptions: request.options, remote: false, sending: store.answeringRequestIds.contains(request.id),
                          enabled: store.canAnswer(request), disabledReason: nil) { option in
            store.answerPermission(request, optionId: option.optionId)
        }
    }
}

struct PermissionButtons: View {
    @AppStorage(UILanguage.defaultsKey) private var language = UILanguage.system
    let options, allOptions: [PermissionOption]
    let remote, sending, enabled: Bool
    let disabledReason: String?
    let answer: (PermissionOption) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 8) { buttons }
                VStack(alignment: .leading, spacing: 6) { buttons }
            }
            .disabled(!enabled)
            if sending {
                ProgressView(UIString.contentSendingResponse.text(language))
                    .controlSize(.small)
            } else if !enabled {
                Text(disabledReason ?? UIString.cannotAnswer.text(language))
                    .shioriFont(.caption)
                    .foregroundStyle(.secondary)
            }
        }
    }

    private var buttons: some View {
        ForEach(options) { option in
            Button(remote ? option.remoteLabel(language, among: allOptions) : option.approvalLabel(language, among: allOptions)) {
                answer(option)
            }
            .buttonStyle(.bordered)
        }
    }
}

private struct RunningStatusBanner: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.editorPalette) private var palette
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    let thread: ThreadItem
    @Environment(\.disclosureTestDriver) private var disclosureDriver
    @State private var showsActivity = false

    init(thread: ThreadItem) { self.thread = thread }

    var body: some View {
        let activity = runningActivity(for: thread)
        let isWaitingReview = activity?.isWaitingReview == true
        let summary = summarizeTurnActivity(thread.turns.last?.events ?? [], cwd: thread.cwd)
        VStack(alignment: .leading, spacing: 0) {
            heading(activity)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(12)
                .contentShape(Rectangle())
                .onTapGesture { toggleActivity() }
                .focusable()
                .onKeyPress { press in
                    guard press.binding("activity") == "toggle" else { return .ignored }
                    toggleActivity()
                    return .handled
                }
                .accessibilityElement(children: .combine)
                .accessibilityValue(showsActivity ? UIString.expanded.text(language) : UIString.collapsed.text(language))
                .accessibilityAddTraits(.isButton)
                .accessibilityAction { toggleActivity() }
                .help(showsActivity ? UIString.hideRunMessages.text(language) : UIString.showRunMessages.text(language))

            if !summary.isEmpty {
                TurnFileSummaryBar(summary: summary)
                    .padding([.horizontal, .bottom], 12)
            }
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
        .foregroundStyle(Color(nsColor: palette?.chromeText ?? .labelColor))
        .background(Color(nsColor: palette?[1] ?? .windowBackgroundColor), in: RoundedRectangle(cornerRadius: 10))
        .transaction { if reduceMotion { $0.disablesAnimations = true } }
        .overlay {
            RoundedRectangle(cornerRadius: 10)
                .strokeBorder(isWaitingReview ? Color.orange : Color.accentColor.opacity(0.32), lineWidth: 1)
                .allowsHitTesting(false)
        }
        .onChange(of: thread.turns.last?.id) {
            showsActivity = false
        }
        .onAppear {
            disclosureDriver?.register(key: "running-activity", toggle: toggleActivity, isExpanded: { showsActivity })
        }
    }

    private func heading(_ activity: RunningActivity?) -> some View {
        let thoughtSummary = activity == nil ? runningThoughtSummary(for: thread) : nil
        let thinkingStart = thinkingStartedAt(for: thread)
        let title = localizedRunningTitle(activity, thinkingStart: thinkingStart, language: language)
        let isWaitingReview = activity?.isWaitingReview == true
        let timerColor = Color(nsColor: palette.map { $0.text(on: $0[1], secondary: true) } ?? .secondaryLabelColor)

        return VStack(alignment: .leading, spacing: 6) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                if isWaitingReview {
                    Image(systemName: "eye.circle.fill")
                        .foregroundStyle(.orange)
                        .accessibilityHidden(true)
                } else {
                    RunningSpinner(size: 14, lineWidth: 2.2, color: palette.map { $0.mark(13, on: $0[1]) } ?? .accentColor)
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
                            .foregroundStyle(timerColor)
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
    }

    private func toggleActivity() {
        showsActivity.toggle()
    }

    @ViewBuilder
    private func reviewInstructions(_ activity: RunningActivity) -> some View {
        if let url = activity.reviewURL {
            Text(UIString.reviewInstructions.text(language))
                .shioriFont(.caption)
                .foregroundStyle(.secondary)
            HStack(spacing: 10) {
                Button(UIString.openReview.text(language)) {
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
            Text(UIString.reviewInstructionsNoURL.text(language))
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
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    let thread: ThreadItem
    var body: some View {
        let turn = thread.turns.last
        let links = (thread.subagentTo ?? []).filter { $0.parentTurnId == turn?.id }
        let source = turn?.events ?? []
        let matched = Set(subagentSpawnTools(links: links, events: source).values.map(\.id))
        let events = runningActivityEvents(source.filter { !matched.contains($0.id) })

        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text(UIString.currentRunMessages.text(language))
                    .shioriFont(.callout, weight: .semibold)
                    .accessibilityAddTraits(.isHeader)
                Spacer()
                if let updatedAt = parseISO8601Date(thread.updatedAt) {
                    Text(String(format: UIString.historyUpdated.text(language), language.timestamp(updatedAt, date: .abbreviated, time: .standard)))
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                }
            }
            if events.isEmpty {
                Text(UIString.waitingMessages.text(language))
                    .shioriFont(.callout)
                    .foregroundStyle(.secondary)
            } else {
                ScrollView {
                    VStack(alignment: .leading, spacing: 8) {
                        ForEach(events.indices, id: \.self) { index in
                            let event = events[index]
                            if let text = event.text, event.type == "text" || event.type == "thought" {
                                VStack(alignment: .leading, spacing: 4) {
                                    Text(event.type == "thought" ? UIString.thought.text(language) : UIString.messageTitle.text(language))
                                        .shioriFont(.caption)
                                        .foregroundStyle(.secondary)
                                    Text(verbatim: text)
                                        .shioriFont(.callout)
                                        .textSelection(.enabled)
                                }
                                .frame(maxWidth: .infinity, alignment: .leading)
                            } else {
                                EventRowView(event: event, cwd: thread.cwd, disclosureKey: "live-tool:\(turn?.id ?? ""):\(index)")
                            }
                            if index + 1 < events.count { Divider() }
                        }
                    }
                }
                .frame(height: 300)
            }
        }
    }
}

struct SubagentThreadRow: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    let link: SubagentLink
    let thread: ThreadItem?
    let onOpen: (String) -> Void

    init(link: SubagentLink, thread: ThreadItem?, onOpen: @escaping (String) -> Void) {
        self.link = link
        self.thread = thread
        self.onOpen = onOpen
    }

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
                        Text(thread.provider.displayName)
                            .foregroundStyle(.secondary)
                    }
                    if link.launchStatus == "failed" {
                        LocalizedStatusBadge(status: .run(.error))
                    } else if let thread {
                        if let status = thread.desktopStatus {
                            LocalizedStatusBadge(status: status, error: thread.resolvedErrorKind)
                        }
                    } else {
                        Text(UIString.missingFromList.text(language))
                            .foregroundStyle(.secondary)
                    }
                    Spacer(minLength: 0)
                    Text(UIString.openAction.text(language))
                        .foregroundStyle(Color.accentColor)
                }
                if link.launchStatus == "failed" {
                    Text(link.error ?? UIString.subsessionStartFailed.text(language))
                        .shioriFont(.caption)
                        .foregroundStyle(.red)
                        .lineLimit(2)
                        .help(link.error ?? UIString.subsessionStartFailed.text(language))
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
        .help(UIString.openSubsession.text(language))
    }
}

private func localizedRunningTitle(_ activity: RunningActivity?, thinkingStart: Date?, language: UILanguage) -> String {
    guard let activity else { return (thinkingStart == nil ? UIString.working : UIString.thinking).text(language) }
    if activity.isWaitingReview { return UIString.waitingReview.text(language) }
    if activity.command != nil || activity.detail != nil { return activity.displayText }
    return String(format: UIString.runningTool.text(language), activity.toolName)
}

private extension EffortLevel {
    func localizedContentLabel(_ language: UILanguage) -> String {
        let key: UIString
        switch self {
        case .low: key = .effortLow
        case .medium: key = .effortMedium
        case .high: key = .effortHigh
        case .xhigh: key = .effortXHigh
        case .max: key = .effortMax
        case .off, .minimal, .ultra, .persistent: return label
        }
        return key.text(language)
    }
}

private extension PermissionMode {
    func localizedContentLabel(for provider: ProviderKind, language: UILanguage) -> String {
        let key: UIString
        switch self {
        case .ask: key = .modeAsk
        case .readOnly: key = .modeReads
        case .allowAll, .cursorSandbox: key = .modeSandbox
        case .inherit:
            switch provider {
            case .pi: key = .modeDefaultPi
            case .claude: key = .modeDefaultClaude
            case .cursor: key = .modeDefaultCursor
            case .agy: key = .modeDefaultAgy
            case .codex: key = .modeDefaultCodex
            }
        case .agyPlan, .cursorPlan: key = .modePlan
        case .agyAcceptEdits, .claudeAcceptEdits: key = .modeEdits
        case .agyAuto, .claudeAuto: key = .modeAuto
        case .agyTurbo: key = .modeTurbo
        case .sandboxReadOnly, .toolsReadOnly: key = .modeReadOnly
        case .sandboxWorkspaceWrite: key = .modeWorkspace
        case .sandboxDangerFullAccess: key = .modeFull
        case .claudePlan: key = .modeClaudePlan
        case .claudeDontAsk: key = .modeDontAsk
        case .claudeBypass: key = .modeBypass
        case .cursorAsk: key = .modeCursorAsk
        case .cursorForce: key = .modeForce
        }
        return key.text(language)
    }
}

private struct LocalizedRunningThreadBadge: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    var activity: RunningActivity?
    var thinkingStart: Date?

    init(activity: RunningActivity?, thinkingStart: Date?) {
        self.activity = activity
        self.thinkingStart = thinkingStart
    }

    var body: some View {
        let title = localizedRunningTitle(activity, thinkingStart: thinkingStart, language: language)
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
        .background(activity?.isWaitingReview == true ? Color.orange.opacity(0.18) : Color.accentColor.opacity(0.16), in: Capsule())
        .foregroundStyle(activity?.isWaitingReview == true ? Color.primary : Color.accentColor)
        .accessibilityElement(children: .combine)
    }
}

private extension SessionStatus {
    func color(in scheme: ColorScheme, palette: EditorPalette?, selected: Bool = false) -> Color {
        if let palette {
            let surface = selected ? palette.selection : palette[1]
            switch self {
            case .manualRecovery, .outcomeUnknown, .run(.waitingPermission), .run(.needsPermission):
                return palette.mark(9, on: surface)
            case .run(.error): return palette.mark(8, on: surface)
            default: return palette.mark(4, on: surface)
            }
        }
        return fallbackColor(in: scheme)
    }

    private func fallbackColor(in scheme: ColorScheme) -> Color {
        switch self {
        case .manualRecovery, .outcomeUnknown, .run(.waitingPermission), .run(.needsPermission):
            scheme == .dark ? .orange : Color(nsColor: .systemBrown)
        case .run(.error): .red
        default: .secondary
        }
    }
}

struct HiddenSessionBadges: View {
    @Environment(\.editorPalette) private var palette
    @Environment(\.colorScheme) private var scheme
    var selected = false
    let running: Int
    let waiting: Int
    let ended: Int
    let unread: Int
    let language: UILanguage

    init(threads: [ThreadItem], isUnread: (ThreadItem) -> Bool, language: UILanguage, selected: Bool = false) {
        self.selected = selected
        running = sidebarRunningCount(in: threads)
        waiting = sidebarWaitingPermissionCount(in: threads)
        ended = threads.filter { $0.status == .needsPermission }.count
        unread = threads.filter(isUnread).count
        self.language = language
    }

    var body: some View {
        ViewThatFits(in: .horizontal) {
            counts(includeRunning: true)
            counts(includeRunning: false)
        }
    }

    private func counts(includeRunning: Bool) -> some View {
        HStack(spacing: 4) {
            if includeRunning && running > 0 { badge(.running, running) }
            if waiting > 0 { badge(.waitingPermission, waiting) }
            if ended > 0 { badge(.needsPermission, ended) }
            if unread > 0 {
                HStack(spacing: 2) {
                    Circle().fill(palette.map { $0.mark(13, on: selected ? $0.selection : $0[1]) } ?? .accentColor).frame(width: 7, height: 7)
                    Text("\(unread)")
                }
                .accessibilityElement(children: .ignore)
                .accessibilityLabel("\(UIString.unread.text(language)) \(unread)")
                .help(UIString.hasUnreadThreads.text(language))
            }
        }
        .shioriFont(.caption, weight: .medium)
        .monospacedDigit()
        .fixedSize()
    }

    private func badge(_ status: ThreadStatus, _ count: Int) -> some View {
        let mark = SessionStatus.run(status)
        let text = "\(mark.label(language)) \(count)"
        return HStack(spacing: 2) {
            Image(systemName: mark.symbol).foregroundStyle(mark.color(in: scheme, palette: palette, selected: selected))
            Text("\(count)")
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(text)
        .help(text)
    }
}

struct SidebarSessionLabel: View {
    @Environment(\.editorPalette) private var palette
    @Environment(\.colorScheme) private var scheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @AppStorage("fontSize") private var fontSize: Double = 13
    let thread: ThreadItem
    let selected: Bool
    let unread: Bool
    let isChild: Bool
    let childCount: Int
    let hidden: [ThreadItem]
    let isUnread: (ThreadItem) -> Bool
    let time: String
    let language: UILanguage
    var showProject = false

    var body: some View {
        let status = thread.desktopStatus
        let titleSize = shioriFontPointSize(.callout, fontSize: fontSize)
        let state = status?.label(language, error: thread.resolvedErrorKind) ?? UIString.readOnly.text(language)
        HStack(spacing: 5) {
            Circle().fill(palette.map { $0.mark(13, on: selected ? $0.selection : $0[1]) } ?? .accentColor).frame(width: 7, height: 7)
                .opacity(unread ? 1 : 0)
                .accessibilityLabel(UIString.unread.text(language))
                .accessibilityHidden(!unread)
            ZStack {
                if let status, status == .run(.running) && !reduceMotion {
                    RunningSpinner(size: titleSize, lineWidth: 1.5, color: status.color(in: scheme, palette: palette, selected: selected))
                } else if let status, status != .run(.idle) {
                    Image(systemName: status.symbol)
                        .font(.system(size: titleSize, weight: .medium))
                        .foregroundStyle(status.color(in: scheme, palette: palette, selected: selected))
                }
            }
            .frame(width: ceil(titleSize * 1.5))
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(state)
            VStack(alignment: .leading, spacing: 2) {
                Text(thread.title)
                    .shioriFont(.callout, weight: selected || unread ? .semibold : .regular)
                if showProject {
                    Text(thread.project?.name ?? URL(fileURLWithPath: thread.cwd).lastPathComponent)
                        .foregroundStyle(.secondary)
                }
            }
            .frame(minWidth: titleSize * 2, maxWidth: .infinity, alignment: .leading)
            if childCount > 0 {
                Text("\(childCount)")
                    .help(String(format: UIString.childThreadCount.text(language), Int64(childCount)))
                if !hidden.isEmpty {
                    HiddenSessionBadges(threads: hidden, isUnread: isUnread, language: language, selected: selected)
                }
            }
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 5) {
                    if thread.forkFrom != nil {
                        Label(UIString.forkLabel.text(language), systemImage: "arrow.triangle.branch")
                    }
                    if isChild { Text(thread.provider.displayName) }
                    if thread.handoffTo?.isEmpty == false {
                        Image(systemName: "arrow.turn.up.right").help(UIString.handedOffTo.text(language))
                    }
                    if thread.handoffFrom?.isEmpty == false {
                        Image(systemName: "arrow.turn.down.left").help(UIString.handedOffFrom.text(language))
                    }
                    sessionID
                    trailing(status, state)
                }
                HStack(spacing: 5) {
                    sessionID
                    trailing(status, state)
                }
                sessionID
                Color.clear.frame(width: 0, height: 0)
            }
            .foregroundStyle(Color(nsColor: palette.map { $0.text(on: selected ? $0.selection : $0[1], secondary: true) } ?? .secondaryLabelColor))
        }
        .foregroundStyle(Color(nsColor: palette.map { $0.text(on: selected ? $0.selection : $0[1]) } ?? .labelColor))
        .shioriFont(.caption2)
        .lineLimit(1)
        .frame(height: showProject ? nil : ceil(titleSize * 1.5))
    }

    private var sessionID: some View {
        HStack(spacing: 0) {
            if let prefix = thread.ownerPrefix {
                Text(verbatim: prefix).truncationMode(.middle)
                    .frame(maxWidth: prefix.count > 8 ? shioriFontPointSize(.callout, fontSize: fontSize) * 6 : nil, alignment: .trailing)
            }
            Text("#:\(thread.displayShortId)").fixedSize()
        }
        .monospaced().minimumScaleFactor(0.8)
    }

    @ViewBuilder private func trailing(_ status: SessionStatus?, _ state: String) -> some View {
        switch status {
        case .run(.waitingPermission), .run(.needsPermission):
            Text(state).foregroundStyle(Color(nsColor: palette.map { $0.text(on: selected ? $0.selection : $0[1]) } ?? .labelColor))
        case .run(.running): EmptyView()
        default: Text(time).monospacedDigit()
        }
    }
}

struct LocalizedStatusBadge: View {
    @Environment(\.editorPalette) private var palette
    @Environment(\.colorScheme) private var scheme
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    let status: SessionStatus
    var error: ErrorKind?

    var body: some View {
        let language = UILanguage(rawValue: languageRaw) ?? .system
        let running = status == .run(.running)
        let fill = palette.map { Color(nsColor: $0[running ? 13 : 1]) } ?? (running ? .accentColor : Color(nsColor: .windowBackgroundColor))
        let text = palette.map { Color(nsColor: running ? $0.runningText : $0.chromeText) } ?? (running ? .white : .primary)
        Label {
            Text(status.label(language, error: error))
        } icon: {
            Image(systemName: status.symbol)
                .foregroundStyle(running ? text : status.color(in: scheme, palette: palette))
        }
        .shioriFont(.caption2, weight: .medium)
        .padding(.horizontal, 7)
        .padding(.vertical, 3)
        .background(fill, in: Capsule())
        .foregroundStyle(text)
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
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let result: SubsessionResult
    let messageID: String
    let cwd: String
    @Environment(\.disclosureTestDriver) private var disclosureDriver
    @State private var isExpanded = false

    var body: some View {
        let title = switch result.status {
        case .completed: UIString.contentSubsessionResponse.text(uiLanguage)
        case .error: UIString.contentSubsessionError.text(uiLanguage)
        case .stopped: UIString.contentSubsessionStopped.text(uiLanguage)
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
                    Text(UIString.contentResponseOmitted.text(uiLanguage))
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
    @Environment(\.messageThreadLinks) private var threadLinks
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let turn: TurnItem
    var cwd: String = ""
    var provider: ProviderKind? = nil
    var hasLiveTail = false
    var readOnly = false
    var subagentLinks: [SubagentLink] = []
    var subagentThreads: [ThreadItem] = []
    var onOpenSubagent: ((String) -> Void)? = nil
    var onRewind: (() -> Void)? = nil
    var onFork: (() -> Void)? = nil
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
            remaining.activity.removeAll { matchedToolIds.contains($0.id) || (hasLiveTail && $0.type == "tool") }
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
                            Text(threadLinks.prompt(turn.prompt))
                                .environment(\.openURL, OpenURLAction { threadLinks.open($0) ? .handled : .discarded })
                                .shioriFont(.body, lineSpacing: 3)
                                .textSelection(.enabled)
                                .lineLimit(isLong && !isPromptExpanded ? 6 : nil)
                                .fixedSize(horizontal: false, vertical: true)
                            if isLong {
                                Button(isPromptExpanded ? UIString.contentCollapse.text(uiLanguage) : UIString.contentShowFullMessage.text(uiLanguage)) {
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
                            Button(UIString.contentCopyInstruction.text(uiLanguage)) { copyToPasteboard(text) }
                        }
                    }
                    .frame(maxWidth: 680, alignment: .trailing)
                }
            }

            HStack {
                if incomingResult == nil {
                    Spacer()
                    Button { onRewind?() } label: {
                        Label(UIString.rewindToHere.text(uiLanguage), systemImage: "backward.end")
                            .shioriFont(.caption)
                    }
                    .buttonStyle(.borderless)
                    .disabled(onRewind == nil)
                }
                timestamp(turn.sentAt, alignment: incomingResult == nil ? .trailing : .leading)
                    .fixedSize()
            }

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

            let fileSummary = hasLiveTail ? TurnFileSummary() : summarizeTurnActivity(turn.events, cwd: cwd)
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
                        Text(UIString.contentThinking.text(uiLanguage))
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
                    Text(activitySummaryLabel(organized).map { String(format: UIString.contentActivitySummary.text(uiLanguage), $0) } ?? UIString.contentActivity.text(uiLanguage))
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
                PlanChecklistView(entries: organized.planEntries, isRunning: !readOnly && turn.status == "running")
            }

            ForEach(subagentLinks) { link in
                HStack(alignment: .top) {
                    if let tool = spawnTools[link.threadId] {
                        EventRowView(event: tool, cwd: cwd, disclosureKey: "subagent-tool:\(turn.id):\(link.threadId)", readOnly: readOnly)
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
                        Text(UIString.contentResponse.text(uiLanguage))
                            .shioriFont(.caption, weight: .semibold)
                            .accessibilityAddTraits(.isHeader)
                            .foregroundStyle(.secondary)
                    }

                    // Parse the whole response segment together, even when a code fence spans multiple events.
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
                        Text(toolCount == 1 ? UIString.contentOneTool.text(uiLanguage) : String(format: UIString.contentTools.text(uiLanguage), Int64(toolCount)))
                            .shioriFont(.caption)
                            .foregroundStyle(.tertiary)
                    }
                    Spacer(minLength: 0)
                    if turn.status == "completed", let onFork {
                        Button(action: onFork) {
                            Label(UIString.forkFromHere.text(uiLanguage), systemImage: "arrow.triangle.branch")
                                .shioriFont(.caption)
                        }
                        .buttonStyle(.borderless)
                        .foregroundStyle(.secondary)
                    }
                    Button {
                        copyToPasteboard(fullResponseText)
                        copiedTurn = true
                    } label: {
                        Label(copiedTurn ? UIString.contentCopied.text(uiLanguage) : UIString.contentCopyResponse.text(uiLanguage), systemImage: copiedTurn ? "checkmark" : "doc.on.doc")
                            .shioriFont(.caption)
                    }
                    .buttonStyle(.borderless)
                    .foregroundStyle(.secondary)
                    .help(UIString.contentCopyFullResponse.text(uiLanguage))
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
                        message: turn.error ?? UIString.contentRunError.text(uiLanguage),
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
            Text(uiLanguage.timestamp(sentAt, date: .omitted, time: .shortened))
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
                    Label(UIString.contentFollowup.text(uiLanguage), systemImage: "bolt.fill")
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
                        Button(UIString.contentCopyInstruction.text(uiLanguage)) { copyToPasteboard(text) }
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
                EventRowView(event: event, cwd: cwd, disclosureKey: "tool:\(turn.id):\(offset)", readOnly: readOnly)
            }

            if !organized.otherRaw.isEmpty {
                DisclosureGroup(UIString.contentRawData.text(uiLanguage)) {
                    ScrollView {
                        Text(verbatim: organized.otherRaw.joined(separator: "\n"))
                            .shioriFont(.caption, design: .monospaced)
                            .textSelection(.enabled)
                    }
                    .frame(maxHeight: 240)
                }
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
    guard FileManager.default.fileExists(atPath: url.path) else { return UIString.contentFileNotFound.text(UILanguage.stored()) }
    guard FileManager.default.isReadableFile(atPath: url.path) else { return UIString.contentFileUnreadable.text(UILanguage.stored()) }
    return nil
}

private struct ToolFileView: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let url: URL
    @State private var showPreview = false
    @State private var error: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(url.path).shioriFont(.caption).textSelection(.enabled)
            HStack {
                if isPreviewImage(url) {
                    Button(UIString.contentPreview.text(uiLanguage)) {
                        error = filePreviewError(url)
                        if error == nil {
                            if NSImage(contentsOf: url) != nil { showPreview = true }
                            else { error = UIString.contentImageUnreadable.text(uiLanguage) }
                        }
                    }
                    .popover(isPresented: $showPreview) {
                        if let image = NSImage(contentsOf: url) {
                            Image(nsImage: image).resizable().scaledToFit().frame(maxWidth: 640, maxHeight: 480).padding()
                        } else {
                            Text(UIString.contentImageUnreadable.text(uiLanguage)).padding()
                        }
                    }
                }
                Button(UIString.contentShowFinder.text(uiLanguage)) {
                    error = filePreviewError(url)
                    if error == nil { NSWorkspace.shared.activateFileViewerSelecting([url]) }
                }
                Button(UIString.contentOpen.text(uiLanguage)) {
                    error = filePreviewError(url)
                    if error == nil && !NSWorkspace.shared.open(url) { error = UIString.contentFileOpenError.text(uiLanguage) }
                }
            }.buttonStyle(.borderless)
            if let error { Text(error).shioriFont(.caption).foregroundStyle(.red) }
        }
    }
}

private struct EventRowView: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let event: AgentEventItem
    var cwd: String = ""
    var disclosureKey: String? = nil
    var readOnly = false
    var fallbackErrorKind: ErrorKind? = nil
    var fallbackResetAt: String? = nil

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
                            Text(String(format: UIString.contentResetsAt.text(uiLanguage), resetAt))
                                .shioriFont(.caption2)
                                .foregroundStyle(.secondary)
                        }
                    }
                    Text(event.message ?? UIString.contentRunError.text(uiLanguage))
                        .shioriFont(.callout)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            .padding(10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(.red.opacity(0.10), in: RoundedRectangle(cornerRadius: 8))

        case "tool":
            ToolEventRowView(event: event, cwd: cwd, disclosureKey: disclosureKey, readOnly: readOnly)

        case "permission":
            if event.autoApproved == true || event.autoApprovedReason == "model" {
                let reason = event.autoApprovedReason == "model" ? UIString.contentModelApproval.text(uiLanguage) : event.autoApprovedReason == "allowed_list" ? UIString.contentAllowlist.text(uiLanguage) : event.autoApprovedReason == "turn" ? UIString.contentApprovedTurn.text(uiLanguage) : UIString.contentReadOnly.text(uiLanguage)
                VStack(alignment: .leading, spacing: 3) {
                    if event.autoApprovedReason == "model" {
                        Text(UIString.contentModelApproval.text(uiLanguage))
                        if let danger = event.danger { Text(verbatim: uiLanguage.approvalInsight(danger)) }
                        if let summary = event.approvalSummary { Text(verbatim: uiLanguage.approvalMessage(summary)) }
                        if let detail = event.approvalReason {
                            Text(verbatim: uiLanguage.approvalMessage(detail))
                        } else if event.reasonCode == "allowed" {
                            Text("\(UIString.approvalAuditReason.text(uiLanguage)): \(UIString.approvalReasonAllowed.text(uiLanguage))")
                        }
                        if let command = event.command, !command.isEmpty { Text("\(UIString.approvalAuditCommand.text(uiLanguage)): \(command)") }
                        if let timestamp = validatedApprovalTimestamp(event.timestamp) {
                            let display = uiLanguage.resolved() == .japanese
                                ? parseISO8601Date(timestamp).map { uiLanguage.timestamp($0, date: .abbreviated, time: .standard) } ?? timestamp
                                : timestamp
                            Text("\(UIString.approvalAuditTime.text(uiLanguage)): \(display)")
                        }
                        if let model = publicApprovalModel(event.model) { Text("\(UIString.approvalAuditModel.text(uiLanguage)): \(uiLanguage.approvalMessage(model))") }
                        if let latency = event.latencyMs, (0...86_400_000).contains(latency) { Text("\(UIString.approvalAuditLatency.text(uiLanguage)): \(latency) ms") }
                        if let outcome = event.outcome {
                            Text("\(UIString.approvalAuditOutcome.text(uiLanguage)): \(uiLanguage.approvalHistoryLabel(outcome))")
                        }
                    } else {
                        Text(String(format: UIString.contentAutoApproved.text(uiLanguage), reason, event.title ?? ""))
                        if let lines = event.approvalRuleLines, !lines.isEmpty {
                            Text(String(format: UIString.approvalLines.text(uiLanguage), lines.map(String.init).joined(separator: ", ")))
                        }
                    }
                }
                .shioriFont(.caption)
                .foregroundStyle(.secondary)
                .textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading)
            } else {
                VStack(alignment: .leading, spacing: 10) {
                    ApprovalExplanation(
                        language: uiLanguage, title: event.permissionMessage ?? UIString.contentPermissionRequest.text(uiLanguage),
                        context: event.approvalContext, summary: event.approvalSummary, reason: event.approvalReason,
                        danger: event.danger, pending: false
                    )
                    if event.decision == "timed_out" {
                        Text(UIString.contentApprovalTimedOut.text(uiLanguage))
                            .shioriFont(.caption)
                            .foregroundStyle(.red)
                    } else if let decision = event.decision {
                        let options = event.options ?? []
                        let label = options.first { $0.optionId == decision }?.approvalLabel(uiLanguage, among: options) ?? decision
                        Text(decision == "cancelled" ? UIString.contentApprovalClosed.text(uiLanguage) : String(format: UIString.contentAnswered.text(uiLanguage), label))
                            .shioriFont(.caption)
                            .foregroundStyle(.secondary)
                    } else {
                        let label = UIString.contentUnanswered.text(uiLanguage)
                        Text(readOnly ? String(format: UIString.statusAtSync.text(uiLanguage), label) : label)
                            .shioriFont(.caption).foregroundStyle(.secondary)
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
}

struct MarkdownTextView: View {
    let text: String
    let cwd: String
    var isSecondary: Bool = false

    var body: some View {
        VStack(alignment: .leading, spacing: isSecondary ? 8 : 12) {
            ForEach(parseMarkdownBlocks(text)) { block in
                if block.isCode && block.language.lowercased() == "mermaid" {
                    MermaidPreview(block.content) { CodeBlockCard(language: block.language, code: block.content) }
                } else if block.isCode {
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

/// Cap the height of long code blocks and allow scrolling to keep the conversation readable.
func codeBlockMaxHeight(lineCount: Int) -> CGFloat? {
    lineCount > 24 ? 420 : nil
}

private func diffAttributedString(from lines: [DiffLine], palette: EditorPalette?) -> AttributedString {
    var result = AttributedString()
    for (idx, line) in lines.enumerated() {
        var piece = AttributedString(idx + 1 < lines.count ? line.text + "\n" : line.text)
        switch line.kind {
        case .added:
            piece.foregroundColor = Color(nsColor: palette?[11] ?? .systemGreen)
            piece.backgroundColor = Color.green.opacity(0.12)
        case .removed:
            piece.foregroundColor = Color(nsColor: palette?[8] ?? .systemRed)
            piece.backgroundColor = Color.red.opacity(0.12)
        case .hunkHeader:
            piece.foregroundColor = Color.accentColor
            piece.backgroundColor = Color.accentColor.opacity(0.08)
        case .fileHeader:
            piece.foregroundColor = Color.secondary
        case .meta:
            piece.foregroundColor = Color.secondary
        case .context:
            piece.foregroundColor = Color(nsColor: palette?[5] ?? .labelColor)
        }
        result.append(piece)
    }
    return result
}

private struct CodeBlockCard: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let language: String
    let code: String
    @State private var copied = false

    @Environment(\.editorPalette) private var palette
    @Environment(\.colorScheme) private var colorScheme

    private var codeText: some View {
        Text(highlightedCode)
            .shioriFont(.callout, design: .monospaced)
            .textSelection(.enabled)
            .padding(10)
    }

    private var highlightedCode: AttributedString {
        if isDiffLanguage(language) {
            return diffAttributedString(from: classifyDiffLines(code), palette: palette)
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
            styled[start..<end].foregroundColor = Color(nsColor: palette?.syntax(token.kind) ?? syntaxColor(token.kind, isDark: isDark))
        }
        return styled
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text(language.isEmpty ? UIString.contentCode.text(uiLanguage) : language)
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
                    Label(copied ? UIString.contentCopied.text(uiLanguage) : UIString.contentCopy.text(uiLanguage), systemImage: copied ? "checkmark" : "doc.on.doc")
                        .shioriFont(.caption2)
                }
                .buttonStyle(.borderless)
                .help(UIString.contentCopyCode.text(uiLanguage))
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 5)
            .background(Color(nsColor: palette?[1] ?? .controlBackgroundColor))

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
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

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
                Text(UIString.contentPlan.text(uiLanguage))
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
                    Button(showAll ? UIString.contentShowFewer.text(uiLanguage) : String(format: UIString.contentShowMore.text(uiLanguage), Int64(entries.count - 8))) {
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
                RunningSpinner(size: 11, lineWidth: 1.8, color: .accentColor)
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
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    @Environment(\.editorPalette) private var palette
    let summary: TurnFileSummary
    @State private var showAllFiles = false

    private var fileHeaderLabel: String {
        let hasChanged = summary.files.contains { $0.role == .changed }
        let hasEditTarget = summary.files.contains { $0.role == .editTarget }
        if hasChanged && hasEditTarget {
            return String(format: UIString.contentFileChanges.text(uiLanguage), Int64(summary.files.count))
        }
        if hasChanged {
            return String(format: UIString.contentFilesChanged.text(uiLanguage), Int64(summary.files.count))
        }
        return String(format: UIString.contentFilesSelected.text(uiLanguage), Int64(summary.files.count))
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if !summary.failedToolTitles.isEmpty {
                HStack(alignment: .top, spacing: 6) {
                    Image(systemName: "xmark.circle.fill")
                        .shioriFont(.caption)
                        .foregroundStyle(palette.map { $0.mark(8, on: $0[1]) } ?? .red)
                    Text(String(format: UIString.contentFailedTools.text(uiLanguage), Int64(summary.failedToolTitles.count), summary.failedToolTitles.prefix(3).joined(separator: ", "), summary.failedToolTitles.count > 3 ? String(format: UIString.contentAndMore.text(uiLanguage), Int64(summary.failedToolTitles.count - 3)) : ""))
                        .shioriFont(.caption)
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
                            Button(showAllFiles ? UIString.contentShowFewer.text(uiLanguage) : String(format: UIString.contentShowMoreFiles.text(uiLanguage), Int64(summary.files.count - 5))) {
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
        .foregroundStyle(Color(nsColor: palette?.chromeText ?? .labelColor))
        .background(Color(nsColor: palette?[1] ?? .windowBackgroundColor), in: RoundedRectangle(cornerRadius: 8))
        .overlay(
            RoundedRectangle(cornerRadius: 8)
                .stroke(Color(nsColor: .separatorColor).opacity(0.7), lineWidth: 1)
        )
    }
}

private struct ToolEventRowView: View {
    @AppStorage("fontSize") private var fontSize: Double = 13
    @Environment(\.editorPalette) private var palette
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let event: AgentEventItem
    let cwd: String
    var disclosureKey: String? = nil
    let readOnly: Bool
    @Environment(\.disclosureTestDriver) private var disclosureDriver
    @State private var isExpanded = false
    @State private var copiedOutput = false

    var body: some View {
        let presentation = summarizeToolEvent(event, cwd: cwd, includeOutput: isExpanded)
        DisclosureGroup(isExpanded: $isExpanded) {
            VStack(alignment: .leading, spacing: 8) {
                if let command = presentation.commandText {
                    VStack(alignment: .leading, spacing: 4) {
                        Text(UIString.contentCommand.text(uiLanguage)).shioriFont(.caption, weight: .medium)
                        toolBlock(command, limit: 160)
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
                                toolTextScroll(Text(diffAttributedString(from: diffLines, palette: palette)), lineCount: diffLines.count, maxHeight: 360)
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
                            Text(UIString.contentTarget.text(uiLanguage)).shioriFont(.caption2).foregroundStyle(.secondary)
                            toolTextScroll(target, maxHeight: 200)
                            .background(Color.primary.opacity(0.035), in: RoundedRectangle(cornerRadius: 6))
                        }
                        if let replacement = editReq.replacementText {
                            Text(UIString.contentReplacement.text(uiLanguage)).shioriFont(.caption2).foregroundStyle(.secondary)
                            toolTextScroll(replacement, maxHeight: 200)
                            .background(Color.primary.opacity(0.035), in: RoundedRectangle(cornerRadius: 6))
                        }
                        if let content = editReq.contentText {
                            Text(UIString.contentContents.text(uiLanguage)).shioriFont(.caption2).foregroundStyle(.secondary)
                            toolTextScroll(content, maxHeight: 280)
                            .background(Color.primary.opacity(0.035), in: RoundedRectangle(cornerRadius: 6))
                        }
                    }
                }

                if let outputText = presentation.outputText {
                    VStack(alignment: .leading, spacing: 4) {
                        HStack {
                            Text(UIString.contentOutput.text(uiLanguage)).shioriFont(.caption, weight: .medium)
                            Spacer()
                            Button {
                                copyToPasteboard(outputText)
                                copiedOutput = true
                            } label: {
                                Label(copiedOutput ? UIString.contentCopied.text(uiLanguage) : UIString.contentCopyOutput.text(uiLanguage), systemImage: copiedOutput ? "checkmark" : "doc.on.doc")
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
                        toolBlock(outputText, limit: 320)
                    }
                }

                if isExpanded, event.input != nil || event.output != nil {
                    DisclosureGroup(UIString.contentRawData.text(uiLanguage)) {
                        VStack(alignment: .leading, spacing: 6) {
                            ForEach(toolFileURLs(input: event.input, cwd: cwd), id: \.self) { url in
                                ToolFileView(url: url)
                            }
                            if let input = event.input, input != .null {
                                Text(UIString.contentInput.text(uiLanguage)).shioriFont(.caption2).foregroundStyle(.secondary)
                                toolTextScroll(input.formattedString, maxHeight: 240, padding: 6)
                            }
                            if let output = event.output, output != .null {
                                Text(UIString.contentOutput.text(uiLanguage)).shioriFont(.caption2).foregroundStyle(.secondary)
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
                let label = outcome(presentation.status).text(uiLanguage)
                HStack(spacing: 4) {
                    if readOnly && (presentation.status == .running || presentation.status == .pending) {
                        Text(String(format: UIString.statusAtSync.text(uiLanguage), label))
                            .foregroundStyle(.secondary)
                    } else {
                        toolStatusIcon(presentation.status)
                        Text(label)
                    }
                }
                .shioriFont(.caption2, weight: .medium)
                .fixedSize()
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

    private func outcome(_ status: ToolVisualStatus) -> UIString {
        switch status {
        case .running: .statusRunning
        case .pending: .toolPending
        case .completed: .statusCompleted
        case .failed: .toolFailed
        }
    }

    private func toolBlock(_ text: String, limit: CGFloat) -> some View {
        let font = NSFont.monospacedSystemFont(ofSize: shioriFontPointSize(.caption, fontSize: fontSize), weight: .regular)
        let value = NSAttributedString(string: text, attributes: [
            .font: font, .foregroundColor: palette?.bodyText ?? NSColor.textColor
        ])
        return ScrollView([.horizontal, .vertical]) {
            LinkTextRepresentable(text: value).padding(8)
        }
        .frame(maxWidth: .infinity, maxHeight: limit, alignment: .topLeading)
        .scrollBounceBehavior(.basedOnSize)
        .background(Color(nsColor: palette?[0] ?? .textBackgroundColor), in: RoundedRectangle(cornerRadius: 6))
        .overlay { RoundedRectangle(cornerRadius: 6).strokeBorder(.quaternary).allowsHitTesting(false) }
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
            RunningSpinner(size: 11, lineWidth: 1.8, color: .accentColor)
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
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    var size: CGFloat = 12
    var lineWidth: CGFloat = 2
    var color: Color = .blue
    @State private var isSpinning = false

    var body: some View {
        if reduceMotion {
            Image(systemName: SessionStatus.run(.running).symbol)
                .font(.system(size: size))
                .foregroundStyle(color)
        } else {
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
}

struct ProjectRunningBadge: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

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
        .accessibilityLabel(String(format: UIString.contentRunningCount.text(uiLanguage), Int64(count)))
        .help(count == 1
            ? UIString.contentOneRunning.text(uiLanguage)
            : String(format: UIString.contentThreadsRunning.text(uiLanguage), Int64(count)))
    }
}

struct RunningThreadBadge: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    var activity: RunningActivity?
    var thinkingStart: Date?

    var body: some View {
        let title = localizedRunningTitle(activity, thinkingStart: thinkingStart, language: uiLanguage)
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
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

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
            ? UIString.contentOneApproval.text(uiLanguage)
            : String(format: UIString.contentThreadsApproval.text(uiLanguage), Int64(count)))
    }
}

// Keep the approval badge visible on the thread’s title row in the sidebar.
struct WaitingPermissionBadge: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    var needsPermission = false

    var body: some View {
        HStack(spacing: 3) {
            Image(systemName: "hand.raised.fill")
                .foregroundStyle(.orange)
            Text(needsPermission ? ThreadStatus.needsPermission.localizedContentLabel(uiLanguage) : UIString.contentAwaitingApproval.text(uiLanguage))
        }
        .font(.caption2.weight(.semibold))
        .padding(.horizontal, 6)
        .padding(.vertical, 1.5)
        .background(Color.orange.opacity(0.18), in: Capsule())
        .foregroundStyle(.primary)
        .help(needsPermission ? UIString.contentNeedPermission.text(uiLanguage) : UIString.contentWaitingHelp.text(uiLanguage))
    }
}

private struct StatusBadge: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let status: ThreadStatus

    var body: some View {
        if status == .running {
            HStack(spacing: 5) {
                RunningSpinner(size: 10, lineWidth: 1.8, color: .white)
                Text(status.localizedContentLabel(uiLanguage))
            }
            .shioriFont(.caption2, weight: .bold)
            .padding(.horizontal, 8)
            .padding(.vertical, 3)
            .background(Color.blue, in: Capsule())
            .foregroundStyle(.white)
        } else {
            Text(status == .waitingPermission ? UIString.contentAwaitingApproval.text(uiLanguage) : status.localizedContentLabel(uiLanguage))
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
                if popups.count > 1 {
                    ScrollView {
                        cards
                    }
                    .frame(width: 440)
                    .frame(maxHeight: 560)
                    .overlay {
                        if popups.contains(where: { $0.danger?.warns == true }) {
                            RoundedRectangle(cornerRadius: 12).strokeBorder(.red, lineWidth: 2)
                                .allowsHitTesting(false)
                        }
                    }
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
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let popup: PendingPermissionRequest
    let store: AppStore
    @AppStorage("fontSize") private var fontSize: Double = 13

    var body: some View {
        let headingColor: Color = popup.danger?.warns == true ? .primary : .orange
        // Broader or untyped choices require opening the session to review the full list.
        let contextLabel: String = {
            if let project = popup.projectName, !project.isEmpty {
                return "\(project) · \(popup.threadTitle)"
            }
            return popup.threadTitle
        }()

        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Image(systemName: "hand.raised.fill")
                    .foregroundStyle(headingColor)
                    .shioriFont(.callout)
                Text(UIString.contentApprovalRequest.text(uiLanguage))
                    .foregroundStyle(headingColor)
                    .shioriFont(.callout, weight: .bold)
                Text(popup.provider.displayName)
                    .shioriFont(.caption2, weight: .semibold)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 1.5)
                    .background(headingColor.opacity(0.16), in: Capsule())
                    .foregroundStyle(headingColor)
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
                .help(UIString.contentDismissPopup.text(uiLanguage))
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
            .help(store.selectedThreadId == popup.threadId ? UIString.contentCurrentlyOpen.text(uiLanguage) : UIString.contentOpenSession.text(uiLanguage))

            PermissionMessageView(
                text: uiLanguage.approvalTitle(popup.title),
                pointSize: shioriFontPointSize(.body, fontSize: fontSize)
            )
            .frame(height: 64 * fontSize / 13)
            ApprovalExplanation(
                language: uiLanguage, context: popup.approvalContext,
                summary: popup.approvalSummary, reason: popup.approvalReason,
                danger: popup.danger
            )

            PermissionActions(request: popup, options: popup.quickOptions, store: store)
                .controlSize(.small)
            HStack(spacing: 8) {
                Button(UIString.openAction.text(uiLanguage)) {
                    store.selectThread(popup.threadId, focusPrompt: false)
                }
                .controlSize(.small)
                Spacer(minLength: 4)
                Button(UIString.contentClose.text(uiLanguage)) {
                    store.dismissPermissionPopup(id: popup.id)
                }
                .buttonStyle(.borderless)
                .controlSize(.small)
                .foregroundStyle(.secondary)
            }
        }
        .padding(12)
        .frame(width: 440, alignment: .leading)
        .approvalBox(danger: popup.danger, popup: true)
        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 12))
        .shadow(color: .black.opacity(0.18), radius: 12, y: 4)
    }
}

struct PermissionMessageView: NSViewRepresentable {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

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
            view.setAccessibilityLabel(UIString.contentFullApproval.text(uiLanguage))
        }
        return scroll
    }

    func updateNSView(_ scroll: NSScrollView, context: Context) {
        guard let view = scroll.documentView as? NSTextView else { return }
        if view.string != text { view.string = text }
        view.setAccessibilityLabel(UIString.contentFullApproval.text(uiLanguage))
        view.font = .systemFont(ofSize: pointSize, weight: .medium)
        view.textColor = .labelColor
    }
}

private struct CoreStatusPopoverView: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let store: AppStore

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text(UIString.contentCoreStatus.text(uiLanguage))
                    .font(.headline)
                Spacer()
                Button(UIString.contentRefresh.text(uiLanguage)) {
                    Task { await store.loadCoreStatus() }
                }
            }
            if let status = store.coreStatus {
                VStack(alignment: .leading, spacing: 6) {
                    coreStatusRow(UIString.contentStateDirectory.text(uiLanguage), value: status.stateRoot, selectable: true)
                    coreStatusRow(UIString.contentMachineID.text(uiLanguage), value: status.machineId, selectable: true)
                    coreStatusRow(UIString.contentVersion.text(uiLanguage), value: status.version, selectable: false)
                    coreStatusRow(
                        UIString.contentThreads.text(uiLanguage),
                        value: String(format: UIString.contentCoreThreads.text(uiLanguage), Int64(status.ownThreads), Int64(status.otherThreads), Int64(status.archivedThreads)),
                        selectable: false
                    )
                    coreStatusRow(UIString.contentRunningThreads.text(uiLanguage), value: "\(status.activeThreads)", selectable: false)
                    coreStatusRow("webhook", value: status.webhookConfigured ? UIString.contentConfigured.text(uiLanguage) : UIString.contentNotConfigured.text(uiLanguage), selectable: false)
                    coreStatusRow("serve.lock", value: status.serveLockHeld ? UIString.contentHeld.text(uiLanguage) : UIString.contentNotHeld.text(uiLanguage), selectable: false)
                }
                Text(UIString.contentCoreStatusHelp.text(uiLanguage))
                    .font(.caption)
                    .foregroundStyle(.secondary)
            } else {
                Text(UIString.contentCoreStatusError.text(uiLanguage))
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            if !store.recentCoreWarnings.isEmpty {
                Divider()
                Text(String(format: UIString.contentCoreLog.text(uiLanguage), Int64(store.recentCoreWarnings.count)))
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

func quotaRemainingPercentText(_ remaining: Double) -> String {
    if remaining > 0 && remaining < 1 { return "<1%" }
    return (remaining / 100).formatted(.percent.precision(.fractionLength(0...2)))
}

private extension QuotaReading {
    var tint: Color {
        switch self {
        case .low: .orange
        case .exhausted: .red
        default: .secondary
        }
    }

    @ViewBuilder
    func label(_ language: UILanguage) -> some View {
        switch self {
        case .normal(let amount):
            Text(String(format: UIString.contentQuotaLeft.text(language), quotaRemainingPercentText(amount)))
                .foregroundStyle(.primary)
        case .low(let amount):
            Label {
                Text(UIString.quotaLow.text(language) + " · " + quotaRemainingPercentText(amount))
            } icon: {
                Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(tint)
            }
        case .exhausted:
            Label {
                Text(UIString.quotaExhausted.text(language) + " · 0%")
            } icon: {
                Image(systemName: "exclamationmark.octagon.fill").foregroundStyle(tint)
            }
        case .stale: Text(UIString.quotaStale.text(language))
        case .disabled: Text(UIString.contentIneligible.text(language))
        case .unknown: Text(UIString.quotaUnknown.text(language))
        }
    }
}

private struct QuotaWarningLabel: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let remaining: Double
    var modelLabel: String? = nil

    var body: some View {
        let message: String
        if remaining > 0 {
            message = String(format: UIString.contentQuotaRemains.text(uiLanguage),
                             quotaRemainingPercentText(remaining), modelLabel ?? UIString.contentSelectedModel.text(uiLanguage))
        } else if let modelLabel {
            message = String(format: UIString.contentQuotaExhausted.text(uiLanguage), modelLabel)
        } else {
            message = UIString.quotaPaused.text(uiLanguage)
        }
        return Label {
            Text(message)
        } icon: {
            Image(systemName: remaining == 0 ? "exclamationmark.octagon.fill" : "exclamationmark.triangle.fill")
                .foregroundStyle(remaining == 0 ? Color.red : Color.orange)
        }
        .shioriFont(.caption)
    }
}

private struct QuotaSummaryButton: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let store: AppStore
    let tool: String
    @State private var showsDetails = false

    var body: some View {
        Button {
            showsDetails.toggle()
        } label: {
            HStack(spacing: 4) {
                ViewThatFits(in: .horizontal) {
                    store.editorQuotaReading.label(uiLanguage).fixedSize()
                    if let value = store.editorQuotaReading.remaining {
                        Text(quotaRemainingPercentText(value)).foregroundStyle(store.editorQuotaReading.tint).fixedSize()
                    } else {
                        Image(systemName: "chart.bar")
                    }
                }
                if store.isLoadingQuota() || store.isLoadingQuota(tool: tool) {
                    Image(systemName: "arrow.clockwise")
                } else if store.quotaProviderErrors[tool] != nil || store.quotaError != nil {
                    Image(systemName: "exclamationmark.circle")
                        .accessibilityLabel(UIString.contentQuotaLoadError.text(uiLanguage))
                }
            }
            .shioriFont(.caption)
            .monospacedDigit()
        }
        .buttonStyle(.borderless)
        .help(UIString.contentQuotaHelp.text(uiLanguage))
        .popover(isPresented: $showsDetails, arrowEdge: .bottom) {
            QuotaCardView(store: store, tool: tool, inPopover: true)
                .frame(width: 390)
                .task {
                    if store.quotaProviderErrors[tool] == nil && store.quotaError == nil {
                        await store.loadQuota(tool: tool)
                    }
                }
        }
    }
}

private struct QuotaOverviewView: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let store: AppStore
    let close: () -> Void

    private var tools: [String] {
        let available = Set(store.quotaSnapshots.keys).union(store.quotaProviderErrors.keys).subtracting(store.hiddenQuotaTools)
        let order = AppStore.quotaTools
        return order.filter { available.contains($0) } + available.subtracting(order).sorted()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack(spacing: 12) {
                Label(UIString.contentAIQuotas.text(uiLanguage), systemImage: "chart.bar")
                    .shioriFont(.title2, weight: .semibold)
                    .accessibilityAddTraits(.isHeader)
                Spacer()
                if store.isLoadingQuota() {
                    ProgressView(UIString.contentRefreshing.text(uiLanguage))
                        .controlSize(.small)
                        .shioriFont(.caption)
                }
                Button {
                    Task { await store.loadQuota() }
                } label: {
                    Label(UIString.contentRefresh.text(uiLanguage), systemImage: "arrow.clockwise")
                }
                .keyboardShortcut(Keymap.current.shortcut("dialog.refresh"))
                .disabled(store.isLoadingQuota())
                Button(UIString.contentClose.text(uiLanguage), action: close)
                    .keyboardShortcut(Keymap.current.shortcut("dialog.cancel"))
            }

            if let error = store.quotaError {
                Label(UIString.contentQuotaLoadError.text(uiLanguage) + " · " + error, systemImage: "exclamationmark.circle")
                    .shioriFont(.caption)
                    .foregroundStyle(.orange)
                    .textSelection(.enabled)
            }

            if tools.isEmpty {
                if !store.isLoadingQuota() && store.quotaError == nil {
                    Text(UIString.contentNoQuotaHistory.text(uiLanguage))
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
        .accessibilityLabel(UIString.contentAIQuotasAccessibility.text(uiLanguage))
    }
}

private struct QuotaCardView: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    let store: AppStore
    let tool: String
    var inPopover = false

    var body: some View {
        let snapshot = store.quotaSnapshots[tool]
        return VStack(alignment: .leading, spacing: 9) {
            HStack {
                Text(AppStore.toolName(tool))
                    .shioriFont(.headline, weight: .semibold)
                Spacer()
                if let snapshot {
                    Text(String(format: UIString.contentQuotaUpdated.text(uiLanguage), formatDate(snapshot.fetchedAt)))
                        .shioriFont(.caption)
                        .foregroundStyle(.secondary)
                }
            }
            if store.isLoadingQuota(tool: tool) || (inPopover && store.isLoadingQuota()) {
                ProgressView(UIString.contentRefreshing.text(uiLanguage))
                    .controlSize(.small)
                    .shioriFont(.caption)
            } else if let error = store.quotaProviderErrors[tool] ?? (inPopover ? store.quotaError : nil) {
                Label(snapshot == nil ? UIString.contentQuotaLoadError.text(uiLanguage) : UIString.contentRefreshFailed.text(uiLanguage), systemImage: "exclamationmark.circle")
                    .shioriFont(.caption)
                    .foregroundStyle(.orange)
                Text(error).shioriFont(.caption).textSelection(.enabled)
                Button(UIString.retry.text(uiLanguage)) {
                    Task { await store.loadQuota(tool: store.quotaProviderErrors[tool] == nil ? nil : tool) }
                }
                .keyboardShortcut(inPopover ? Keymap.current.shortcut("dialog.refresh") : nil)
            } else if snapshot == nil {
                Text(UIString.quotaUnknown.text(uiLanguage)).shioriFont(.caption)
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
        let now = Date()
        let reading = QuotaReading(row: row, now: now)
        return VStack(alignment: .leading, spacing: 4) {
            HStack {
                if row.window != "-" {
                    Text(quotaWindowName(row.window, language: uiLanguage))
                        .shioriFont(.subheadline, weight: .medium)
                }
                Spacer()
                reading.label(uiLanguage)
                    .shioriFont(.subheadline, weight: .semibold)
                    .monospacedDigit()
            }
            if let remaining = reading.remaining {
                ProgressView(value: remaining, total: 100)
                    .tint(reading.tint)
                    .accessibilityLabel(UIString.contentRemainingQuota.text(uiLanguage))
            }
            let resetDate = row.reset.flatMap(parseISO8601Date)
            let timeLeft = quotaTimeLeftPercent(for: row, now: now)
            if row.reset != nil || timeLeft != nil {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    if let reset = row.reset {
                        if let resetDate {
                            Text(String(format: UIString.contentResetsDate.text(uiLanguage), formatDate(resetDate), quotaRemainingTimeText(until: resetDate, now: now)))
                                .shioriFont(.caption)
                                .foregroundStyle(.secondary)
                        } else {
                            Text(String(format: UIString.contentResets.text(uiLanguage), reset))
                                .shioriFont(.caption)
                                .foregroundStyle(.secondary)
                        }
                    }
                    if let timeLeft {
                        Spacer(minLength: 8)
                        Text(String(format: UIString.contentWindowRemains.text(uiLanguage), (timeLeft / 100).formatted(.percent.precision(.fractionLength(0...1)))))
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

    private func sourceNote(_ note: String) -> String {
        if note.hasPrefix("last seen at ") { return String(format: UIString.tailLastSeen.text(uiLanguage), String(note.dropFirst("last seen at ".count))) }
        if note.hasPrefix("bot read ") { return String(format: UIString.tailBotChecked.text(uiLanguage), String(note.dropFirst("bot read ".count))) }
        if note.hasPrefix("stale, bot read ") { return String(format: UIString.tailStaleBotChecked.text(uiLanguage), String(note.dropFirst("stale, bot read ".count))) }
        return note
    }

    private func formatDate(_ date: Date) -> String {
        uiLanguage.timestamp(date, date: .abbreviated, time: .shortened)
    }
}

func quotaWindowName(_ window: String, language: UILanguage) -> String {
    if window.hasPrefix("gemini-") {
        return "Gemini · \(quotaWindowName(String(window.dropFirst("gemini-".count)), language: language))"
    }
    if window.hasPrefix("3p-") {
        return "Claude / GPT · \(quotaWindowName(String(window.dropFirst("3p-".count)), language: language))"
    }
    if let amount = Int(window.dropLast()) {
        if window.hasSuffix("h") { return "\(amount)h" }
        if window.hasSuffix("m") { return "\(amount)m" }
    }
    return switch window {
    case "weekly": UIString.contentWeekly.text(language)
    case "monthly": UIString.contentMonthly.text(language)
    case "unknown": UIString.contentUnknownWindow.text(language)
    default: window
    }
}

func quotaRemainingTimeText(until resetDate: Date, now: Date = .now, language: UILanguage = .stored()) -> String {
    let remaining = resetDate.timeIntervalSince(now)
    guard remaining > 0 else { return UIString.contentElapsed.text(language) }
    let totalMinutes = max(1, Int(ceil(remaining / 60)))
    if totalMinutes >= 1440 {
        let days = totalMinutes / 1440
        let hours = (totalMinutes % 1440) / 60
        return hours > 0 ? String(format: UIString.tailInDaysHours.text(language), Int64(days), Int64(hours)) : String(format: UIString.tailInDays.text(language), Int64(days))
    }
    if totalMinutes >= 60 {
        let hours = totalMinutes / 60
        let minutes = totalMinutes % 60
        return minutes > 0 ? String(format: UIString.tailInHoursMinutes.text(language), Int64(hours), Int64(minutes)) : String(format: UIString.tailInHours.text(language), Int64(hours))
    }
    return String(format: UIString.tailInMinutes.text(language), Int64(totalMinutes))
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
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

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
            Text(existing == nil ? UIString.contentAddProject.text(uiLanguage) : UIString.contentProjectSettings.text(uiLanguage))
                .shioriFont(.title3, weight: .bold)

            if let errorMessage {
                Text(errorMessage)
                    .shioriFont(.caption)
                    .foregroundStyle(.red)
                    .textSelection(.enabled)
            }

            Form {
                TextField(UIString.contentProjectName.text(uiLanguage), text: $name)
                LabeledContent(UIString.contentWorkingDirectory.text(uiLanguage)) {
                    HStack {
                        TextField("", text: $cwd)
                            .labelsHidden()
                        Button(UIString.contentChoose.text(uiLanguage)) {
                            let panel = NSOpenPanel()
                            panel.canChooseDirectories = true
                            panel.canChooseFiles = false
                            panel.allowsMultipleSelection = false
                            if FileManager.default.fileExists(atPath: cwd) {
                                panel.directoryURL = URL(fileURLWithPath: cwd)
                            }
                            if panel.runModal() == .OK, let url = panel.url {
                                if name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                                    || (existing == nil && name == URL(fileURLWithPath: cwd).lastPathComponent) {
                                    name = url.lastPathComponent
                                }
                                cwd = url.path
                            }
                        }
                    }
                }

                Section(UIString.contentAdditionalDirs.text(uiLanguage)) {
                    if additionalDirs.isEmpty {
                        Text(UIString.contentNone.text(uiLanguage))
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
                                .help(UIString.contentRemoveDir.text(uiLanguage))
                            }
                        }
                    }
                    Button(UIString.contentChooseAdditional.text(uiLanguage)) {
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
                    Button(UIString.contentUnregisterProject.text(uiLanguage), role: .destructive) {
                        showRemoveConfirm = true
                    }
                }
                Spacer()
                Button(UIString.contentCancel.text(uiLanguage)) { dismiss() }
                    .keyboardShortcut(Keymap.current.shortcut("dialog.cancel"))
                Button(existing == nil ? UIString.contentAdd.text(uiLanguage) : UIString.contentSave.text(uiLanguage)) {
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
                .keyboardShortcut(Keymap.current.shortcut("dialog.confirm"))
                .disabled(isSaving || cwd.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
        .padding(18)
        .frame(width: 540, height: 380)
        .confirmationDialog(UIString.contentUnregisterQuestion.text(uiLanguage), isPresented: $showRemoveConfirm) {
            Button(UIString.contentUnregister.text(uiLanguage), role: .destructive) {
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
            Button(UIString.contentCancel.text(uiLanguage), role: .cancel) {}
        } message: {
            Text(UIString.contentThreadsRemain.text(uiLanguage))
        }
    }
}

private struct RenameThreadSheet: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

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
                Text(UIString.contentRenameSession.text(uiLanguage))
                    .shioriFont(.title3, weight: .bold)
                Text(thread.sidebarSessionID)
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
                TextField(UIString.contentSessionName.text(uiLanguage), text: $title)
                    .textFieldStyle(.roundedBorder)
                    .focused($isTitleFocused)
                    .onSubmit {
                        if Keymap.current.action("dialog", KeyStroke(.return, [])) == "confirm" { submit() }
                    }
                    .accessibilityLabel(UIString.contentSessionName.text(uiLanguage))

                HStack {
                    if trimmedLength > ThreadItem.maxTitleLength {
                        Text(String(format: UIString.tailCharactersLimit.text(uiLanguage), Int64(trimmedLength), Int64(ThreadItem.maxTitleLength), Int64(ThreadItem.maxTitleLength)))
                            .foregroundStyle(.orange)
                    } else {
                        Text(String(format: UIString.tailCharacters.text(uiLanguage), Int64(trimmedLength), Int64(ThreadItem.maxTitleLength)))
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                }
                .shioriFont(.caption)
                .monospacedDigit()
            }

            HStack {
                Spacer()
                Button(UIString.contentCancel.text(uiLanguage)) { dismiss() }
                    .keyboardShortcut(Keymap.current.shortcut("dialog.cancel"))
                    .disabled(isSaving)
                Button(UIString.contentSave.text(uiLanguage)) {
                    submit()
                }
                .buttonStyle(.borderedProminent)
                .keyboardShortcut(Keymap.current.shortcut("dialog.confirm"))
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

struct ModelPickerHighlight {
    var highlightedId: String?
    private(set) var scrollTarget: String?
    private(set) var pointerAtNavigation: CGPoint?

    mutating func move(delta: Int, in flat: [ModelOption], pointer: CGPoint) {
        pointerAtNavigation = pointer
        guard !flat.isEmpty else {
            scrollTarget = nil
            highlightedId = nil
            return
        }
        if let current = highlightedId, let idx = flat.firstIndex(where: { $0.id == current }) {
            let nextIdx = min(max(idx + delta, 0), flat.count - 1)
            highlightedId = flat[nextIdx].id
        } else {
            highlightedId = delta >= 0 ? flat.first?.id : flat.last?.id
        }
        scrollTarget = highlightedId
    }

    mutating func filter(_ flat: [ModelOption], pointer: CGPoint) {
        if !flat.contains(where: { $0.id == highlightedId }) {
            highlightedId = flat.first?.id
        }
        pointerAtNavigation = pointer
        scrollTarget = highlightedId
    }

    mutating func hover(_ id: String, pointer: CGPoint) {
        guard pointer != pointerAtNavigation else { return }
        pointerAtNavigation = nil
        highlightedId = id
        scrollTarget = nil
    }

    mutating func consumeScrollTarget() -> String? {
        defer { scrollTarget = nil }
        return scrollTarget
    }
}

struct ModelPickerButton: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    @Binding var selection: String
    let options: [ModelOption]
    let recentIds: [String]
    let isLoading: Bool
    let disabled: Bool
    var openTrigger = 0
    var onClose: ((Bool) -> Void)? = nil
    let onSelect: (String) -> Void

    @State private var isPresented = false
    @State private var searchQuery = ""
    @State private var highlight = ModelPickerHighlight()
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
        return isLoading ? UIString.contentLoadingModels.text(uiLanguage) : UIString.contentNoModels.text(uiLanguage)
    }

    private func togglePicker() {
        if !isPresented {
            previousWindow = NSApp.keyWindow
            previousResponder = NSApp.keyWindow?.firstResponder
            didSelectInSession = false
            searchQuery = ""
            highlight = ModelPickerHighlight()
            let ordered = orderModelOptions(options, recentIds: recentIds, query: "")
            let flat = ordered.recent + ordered.others
            highlight.highlightedId = flat.contains(where: { $0.id == selection }) ? selection : flat.first?.id
        }
        isPresented.toggle()
    }

    var body: some View {
        Button(action: togglePicker) {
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
        .onChange(of: openTrigger) {
            if !disabled && !options.isEmpty && !isPresented { togglePicker() }
        }
        .accessibilityLabel(UIString.contentModel.text(uiLanguage))
        .accessibilityValue(selectedLabel)
        .help(selection.isEmpty ? UIString.contentChooseModel.text(uiLanguage) : String(format: UIString.contentModelLabel.text(uiLanguage), selectedLabel))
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

    private func commitHighlighted(in flat: [ModelOption]) {
        if let current = highlight.highlightedId, flat.contains(where: { $0.id == current }) {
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
                    placeholder: UIString.contentFilterModels.text(uiLanguage),
                    focusTrigger: searchFocusTrigger,
                    onMoveDown: { highlight.move(delta: 1, in: flat, pointer: NSEvent.mouseLocation) },
                    onMoveUp: { highlight.move(delta: -1, in: flat, pointer: NSEvent.mouseLocation) },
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
                    .help(UIString.contentClearFilter.text(uiLanguage))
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
                Text(UIString.contentNoMatchingModels.text(uiLanguage))
                    .shioriFont(.caption)
                    .foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .center)
            } else {
                ScrollViewReader { proxy in
                    ScrollView {
                        LazyVStack(alignment: .leading, spacing: 2) {
                            if !ordered.recent.isEmpty {
                                Text(UIString.contentRecentModels.text(uiLanguage))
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
                                    Text(UIString.contentAllModels.text(uiLanguage))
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
                    .onChange(of: highlight.scrollTarget, initial: true) {
                        if let target = highlight.consumeScrollTarget() {
                            proxy.scrollTo(target)
                        }
                    }
                }
            }
        }
        .padding(10)
        .frame(width: 340, height: 340, alignment: .topLeading)
        .onKeyPress { press in
            switch press.binding("picker") {
            case "next": highlight.move(delta: 1, in: flat, pointer: NSEvent.mouseLocation)
            case "previous": highlight.move(delta: -1, in: flat, pointer: NSEvent.mouseLocation)
            case "select": commitHighlighted(in: flat)
            case "cancel": isPresented = false
            default: return .ignored
            }
            return .handled
        }
        .onChange(of: searchQuery) { _, newQuery in
            let nextOrdered = orderModelOptions(options, recentIds: recentIds, query: newQuery)
            let nextFlat = nextOrdered.recent + nextOrdered.others
            highlight.filter(nextFlat, pointer: NSEvent.mouseLocation)
        }
        .onAppear {
            if highlight.highlightedId == nil || !flat.contains(where: { $0.id == highlight.highlightedId }) {
                highlight.highlightedId = flat.contains(where: { $0.id == selection }) ? selection : flat.first?.id
            }
            searchFocusTrigger += 1
        }
    }

    private func optionRow(_ option: ModelOption) -> some View {
        let isSelected = (option.id == selection)
        let isHighlighted = (option.id == highlight.highlightedId)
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
        .onContinuousHover { phase in
            if case .active = phase {
                highlight.hover(option.id, pointer: NSEvent.mouseLocation)
            }
        }
    }
}

// MARK: - Handoff Sheet

private struct HandoffSheet: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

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
            preferredMode: preferredMode,
            providers: store.sessionProviders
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
        _effort = State(initialValue: caps.defaultEffort)
    }

    private var caps: ProviderUICapabilities {
        providerUICapabilities(for: provider, selectedModelOrBase: model, catalog: store.modelCatalog)
    }

    /// Whether to request a handoff note from a parent that supports it in standard mode.
    private var runsMemo: Bool {
        config.memoEnabled && mode == .standard
    }

    private var resolvedPrompt: String? {
        resolvedHandoffPrompt(instruction: instruction, mode: mode, parent: parent)
    }

    private var modeDescription: String {
        let currentConfig = handoffSheetConfig(
            parentProvider: parent.provider,
            parentErrorKind: parent.status == .error ? parent.resolvedErrorKind : nil,
            preferredMode: config.defaultMode
        )
        if let note = currentConfig.memoNote, mode == config.defaultMode {
            return note
        }
        switch mode {
        case .standard:
            return UIString.contentHandoffStandardHelp.text(uiLanguage)
        case .quick:
            return String(format: UIString.contentQuickModeHelp.text(uiLanguage), Int64(turns))
        }
    }

    /// Live handoff note from the current turn, updated when the parent thread is polled.
    private var liveMemoText: String {
        guard let thread = store.selectedThread, thread.id == parent.id,
              thread.status == .running || thread.status == .waitingPermission,
              let turn = thread.turns.last else { return "" }
        let text = turn.events.compactMap { $0.type == "text" ? $0.text : nil }.joined()
        return String(text.suffix(800))
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text(mode == .quick ? UIString.contentQuickHandoff.text(uiLanguage) : UIString.contentContinueProvider.text(uiLanguage))
                .font(.title3.bold())
            Text(
                mode == .quick
                    ? String(format: UIString.contentQuickCreate.text(uiLanguage), Int64(turns), parent.title)
                    : String(format: UIString.contentHandoffCreate.text(uiLanguage), parent.title)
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
                    Text(String(format: UIString.contentWritingHandoff.text(uiLanguage), parent.provider.displayName))
                        .font(.callout)
                }
                if let thread = store.selectedThread, thread.id == parent.id {
                    PermissionRequestsView(store: store)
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
                    Button(UIString.contentStop.text(uiLanguage), role: .destructive) {
                        Task { await store.stopThread(id: parent.id) }
                    }
                    .help(UIString.contentStopHandoffHelp.text(uiLanguage))
                    Spacer()
                }
            } else {
                HStack(spacing: 8) {
                    ProgressView()
                        .controlSize(.small)
                    Text(UIString.contentPreparingHandoff.text(uiLanguage))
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
                    Text(UIString.contentMode.text(uiLanguage))
                        .font(.callout)
                    Picker(UIString.contentHandoffMode.text(uiLanguage), selection: $mode) {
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
                Text(UIString.contentProvider.text(uiLanguage))
                    .font(.callout)
                Picker(UIString.contentProvider.text(uiLanguage), selection: $provider) {
                    ForEach(config.childProviders) { child in
                        Text(child.displayName).tag(child)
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
                    effort = nextCaps.defaultEffort
                }

                Text(UIString.contentRecentTurns.text(uiLanguage))
                    .font(.callout)
                Stepper("\(turns)", value: $turns, in: 1...50)
                    .frame(width: 110)
            }

            HStack(spacing: 10) {
                Text(UIString.contentModel.text(uiLanguage))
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
                    effort = nextCaps.defaultEffort
                }
                .frame(minWidth: 220)

                if !caps.availableEfforts.isEmpty {
                    Picker(UIString.contentEffort.text(uiLanguage), selection: $effort) {
                        if caps.allowsUnspecifiedEffort {
                            Text(UIString.defaultValue.text(uiLanguage)).tag(EffortLevel?.none)
                        }
                        ForEach(caps.availableEfforts) { level in
                            Text(level.label).tag(Optional(level))
                        }
                    }
                    .frame(width: 130)
                }
            }

            if let childLowQuota {
                QuotaWarningLabel(remaining: childLowQuota, modelLabel: UIString.contentDestinationModel.text(uiLanguage))
            }
            if let parentLowQuota {
                QuotaWarningLabel(remaining: parentLowQuota, modelLabel: UIString.contentMemoModel.text(uiLanguage))
            }

            VStack(alignment: .leading, spacing: 6) {
                Text(mode == .quick ? UIString.contentNextInstructionOptional.text(uiLanguage) : UIString.contentNextInstruction.text(uiLanguage))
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
                            ? UIString.contentBlankReuse.text(uiLanguage)
                            : UIString.contentBlankContinue.text(uiLanguage)
                    )
                    .font(.caption)
                    .foregroundStyle(.secondary)
                }
            }

            HStack {
                if errorMessage != nil {
                    Button(UIString.contentDiscard.text(uiLanguage), role: .destructive) {
                        Task {
                            if let err = await store.cancelHandoff(id: parent.id) {
                                errorMessage = err
                            } else {
                                dismiss()
                            }
                        }
                    }
                    .help(UIString.contentDiscardHandoff.text(uiLanguage))
                }
                Spacer()
                Button(UIString.contentCancel.text(uiLanguage)) {
                    dismiss()
                }
                .keyboardShortcut(Keymap.current.shortcut("dialog.cancel"))
                Button(mode == .quick ? UIString.contentStartQuick.text(uiLanguage) : UIString.contentContinue.text(uiLanguage)) {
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
                .keyboardShortcut(Keymap.current.shortcut("dialog.confirm"))
                .disabled(
                    resolvedPrompt == nil
                        || model.isEmpty
                        || childLowQuota == 0
                        || parentLowQuota == 0
                        || (!caps.availableEfforts.isEmpty && !caps.allowsUnspecifiedEffort && effort == nil)
                )
            }
        }
    }
}


private struct SkillCompletionPopover: View {
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var uiLanguage: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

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
                                        Text(UIString.contentProject.text(uiLanguage))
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
