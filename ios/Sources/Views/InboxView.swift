import SwiftUI
import ShioriShared

struct InboxView: View {
    @EnvironmentObject private var store: AppStore
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var projectID = ""
    @State private var searchQuery = ""
    @State private var scope: InboxScope = .active
    @State private var showingSettings = false
    @State private var showingNew = false
    @State private var archiveGroup: AppStore.ArchiveGroup?

    var body: some View {
        let language = store.language
        let japanese = language == .japanese
        let sections = store.inboxSections(for: InboxFilter(query: searchQuery, projectID: projectID, scope: scope))
        NavigationStack(path: Binding(get: { store.sessionPath }, set: { store.popSessions(to: $0.count) })) {
            List {
                Section {
                    HStack { Text(language == .japanese ? "接続" : "Connection"); Spacer(); Text(store.connection.label(language)).foregroundStyle(.secondary) }
                    if let device = store.device {
                        Text(device.origin.absoluteString).font(.caption).foregroundStyle(.secondary)
                    }
                    Picker(japanese ? "表示" : "Show", selection: $scope) {
                        Text(japanese ? "通常" : InboxScope.active.rawValue).tag(InboxScope.active)
                        Text(UIString.archiveTitle.text(language)).tag(InboxScope.archived)
                    }
                    .pickerStyle(.segmented)
                    if store.connection != .online {
                        Text(store.connection.guidance(language))
                            .font(.footnote)
                            .foregroundStyle(.secondary)
                        if store.connection == .unpaired || store.connection == .unauthorized {
                            Button(language == .japanese ? "設定を開く" : "Open Settings") { showingSettings = true }
                        }
                    }
                    Picker(UIString.judgeProject.text(language), selection: $projectID) {
                        Text(UIString.themeAll.text(language)).tag("")
                        ForEach(store.projects) { Text($0.name).tag($0.id) }
                    }
                }
                if store.unconfirmedCreation != nil {
                    Section(japanese ? "作成結果が不明なセッション" : "Unconfirmed Session") {
                        Button(japanese ? "入力を復元" : "Restore Input") { showingNew = true }
                            .disabled(store.connection != .online)
                        Button(japanese ? "端末の控えを破棄" : "Discard Local Copy", role: .destructive) {
                            store.unconfirmedCreation = nil
                        }
                    }
                }
                if scope == .active {
                    ForEach(InboxSection.allCases, id: \.self) { section in
                        threadSection(section.label(language), sections.active[section] ?? [])
                    }
                } else {
                    threadSection(UIString.archiveTitle.text(language), sections.archived)
                }
                if sections.isEmpty {
                    Section {
                        Text(scope == .archived
                             ? (japanese ? "アーカイブ済みのセッションはありません" : "No archived sessions")
                             : UIString.noMatchingSessions.text(language))
                            .font(.footnote)
                            .foregroundStyle(.secondary)
                    }
                }
            }
            .navigationTitle("Inbox")
            .onChange(of: store.device?.machineID) { projectID = ""; archiveGroup = nil }
            .confirmationDialog(
                String(format: UIString.archiveGroupQuestion.text(language), archiveGroup?.name ?? ""),
                isPresented: Binding(get: { archiveGroup != nil }, set: { if !$0 { archiveGroup = nil } }),
                titleVisibility: .visible, presenting: archiveGroup
            ) { group in
                Button(UIString.archive.text(language), role: .destructive) { Task { await store.archive(group) } }
            } message: { group in
                Text(String(format: UIString.archiveGroupInfo.text(language), Int64(group.ids.count)) + "\n" +
                    (japanese ? "保存期間が過ぎると削除されます。" : "Archived sessions are deleted after the retention period."))
            }
            .searchable(text: $searchQuery, prompt: japanese ? "タイトル、プロジェクト、プロバイダー、パス、#:ID" : "Title, project, provider, path, or #:ID")
            .toolbar {
                ToolbarItem(placement: .navigationBarLeading) { Button(UIString.settings.text(language), systemImage: "gear") { showingSettings = true } }
                ToolbarItem(placement: .navigationBarTrailing) { Button(UIString.newSession.text(language), systemImage: "square.and.pencil") { showingNew = true }
                    .disabled(store.connection != .online || store.unconfirmedCreation != nil) }
            }
            .refreshable { await store.refresh() }
            .navigationDestination(for: AppStore.SessionRoute.self) { route in
                ThreadDetailView(route: route)
            }
            .sheet(isPresented: $showingSettings) { SettingsView() }
            .sheet(isPresented: $showingNew) {
                let provider = store.lastModelProvider
                NewThreadView(projectID: projectID, provider: provider, model: store.lastModel(for: provider), recovery: store.unconfirmedCreation)
            }
            .alert("Shiori", isPresented: Binding(get: { !showingSettings && !showingNew && store.selectedID == nil && store.message != nil }, set: { if !$0 { store.message = nil } })) {
                Button(UIString.close.text(language), role: .cancel) { store.message = nil }
            } message: { Text(store.message ?? "") }
        }
    }
    @ViewBuilder private func threadSection(_ title: String, _ families: [SidebarThreadFamily]) -> some View {
        if !families.isEmpty {
            Section(title) {
                ForEach(families) { family in
                    ForEach(family.allThreads) { thread in
                        threadRow(thread, depth: family.depths[thread.id] ?? 0)
                    }
                }
            }
        }
    }

    private func threadRow(_ thread: ThreadItem, depth: Int) -> some View {
        Button { Task { await store.select(thread.id) } } label: {
            VStack(alignment: .leading, spacing: 4) {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    if depth > 0 {
                        Image(systemName: "arrow.turn.down.right").font(.caption).foregroundStyle(.secondary)
                    }
                    Text(thread.title.isEmpty ? UIString.untitled.text(store.language) : thread.title)
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                    Spacer(minLength: 4)
                    Text(thread.sidebarSessionID)
                        .font(.caption2.monospaced())
                        .foregroundStyle(.secondary)
                }
                if let summary = InboxFilter.runningSummary(for: thread) {
                    Text(summary)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }
                HStack(spacing: 6) {
                    Label {
                        Text(thread.displayStatus.label(store.language, error: thread.resolvedErrorKind))
                    } icon: {
                        statusIcon(for: thread.displayStatus)
                            .accessibilityHidden(true)
                    }
                    .fontWeight(.medium)
                    .layoutPriority(1)
                    Text("· \(subtitle(for: thread))")
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }
                .font(.caption)
                .foregroundStyle(.primary)
            }
        }
        .padding(.leading, CGFloat(min(depth, 5)) * 14)
        .contextMenu {
            if !thread.isArchived && !thread.readOnly && (thread.project != nil || !thread.cwd.isEmpty) {
                Button(UIString.archiveGroupMenu.text(store.language), role: .destructive) {
                    archiveGroup = store.archiveGroup(for: thread)
                    if archiveGroup == nil { store.message = UIString.archiveGroupBusy.text(store.language) }
                }
                .disabled(store.busy || store.connection != .online)
            }
        }
    }

    @ViewBuilder private func statusIcon(for status: SessionStatus) -> some View {
        if status == .run(.running), store.connection == .online, !reduceMotion {
            ProgressView().progressViewStyle(.circular).controlSize(.mini).tint(.blue)
        } else {
            let color: Color = switch status {
            case .run(.running): .blue
            case .run(.error): .red
            case .run(.waitingPermission), .run(.needsPermission), .manualRecovery, .outcomeUnknown: .orange
            default: .secondary
            }
            Image(systemName: status.symbol).foregroundStyle(color)
        }
    }

    private func subtitle(for thread: ThreadItem) -> String {
        var parts = [thread.project?.name ?? thread.provider.displayName]
        if thread.readOnly, let owner = thread.ownerMachineId {
            parts.insert(store.devices.owner(of: thread)?.displayName ?? String(owner.prefix(8)), at: 0)
        }
        if let relation = InboxFilter.relationSummary(for: thread) {
            parts.append(relation)
        }
        return parts.joined(separator: " · ")
    }
}
