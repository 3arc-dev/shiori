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

    private var filtered: [ThreadItem] {
        store.threads.filter { InboxFilter.matches($0, query: searchQuery, projectID: projectID, scope: scope) }
    }
    var body: some View {
        let language = store.language
        let sortedThreads = filtered.sorted { $0.updatedAt > $1.updatedAt }
        NavigationStack {
            List {
                Section {
                    HStack { Text(language == .japanese ? "接続" : "Connection"); Spacer(); Text(store.connection.label(language)).foregroundStyle(.secondary) }
                    Picker("Show", selection: $scope) {
                        ForEach(InboxScope.allCases) { Text($0.rawValue).tag($0) }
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
                    Picker("Project", selection: $projectID) {
                        Text("All").tag("")
                        ForEach(store.projects) { Text($0.name).tag($0.id) }
                    }
                }
                if scope == .active {
                    ForEach(InboxSection.allCases, id: \.self) { section in
                        threadSection(section.rawValue, sortedThreads.filter {
                            InboxSection(status: $0.status, errorConfirmed: store.isErrorConfirmed($0)) == section
                        })
                    }
                } else {
                    threadSection("Archive", sortedThreads)
                }
                if filtered.isEmpty {
                    Section {
                        Text(scope == .archived ? "No archived sessions" : "No matching sessions")
                            .font(.footnote)
                            .foregroundStyle(.secondary)
                    }
                }
            }
            .navigationTitle("Inbox")
            .searchable(text: $searchQuery, prompt: "Title, project, or #ID")
            .toolbar {
                ToolbarItem(placement: .navigationBarLeading) { Button(UIString.settings.text(language), systemImage: "gear") { showingSettings = true } }
                ToolbarItem(placement: .navigationBarTrailing) { Button("New", systemImage: "square.and.pencil") { showingNew = true }.disabled(store.connection != .online) }
            }
            .refreshable { await store.refresh() }
            .navigationDestination(isPresented: Binding(get: { store.selectedID != nil }, set: { if !$0 { Task { await store.select(nil) } } })) {
                ThreadDetailView()
            }
            .sheet(isPresented: $showingSettings) { SettingsView() }
            .sheet(isPresented: $showingNew) {
                let provider = store.lastModelProvider
                NewThreadView(provider: provider, model: store.lastModel(for: provider))
            }
            .alert("Shiori", isPresented: Binding(get: { !showingSettings && !showingNew && store.selectedID == nil && store.message != nil }, set: { if !$0 { store.message = nil } })) {
                Button(UIString.close.text(language), role: .cancel) { store.message = nil }
            } message: { Text(store.message ?? "") }
        }
    }
    @ViewBuilder private func threadSection(_ title: String, _ threads: [ThreadItem]) -> some View {
        if !threads.isEmpty {
            Section(title) {
                ForEach(threads) { thread in
                    Button { Task { await store.select(thread.id) } } label: {
                        VStack(alignment: .leading, spacing: 4) {
                            HStack(alignment: .firstTextBaseline, spacing: 6) {
                                Text(thread.title.isEmpty ? "Untitled" : thread.title)
                                    .foregroundStyle(.primary)
                                    .lineLimit(1)
                                Spacer(minLength: 4)
                                Text("#\(thread.displayShortId)")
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
                                    Text(thread.status.label)
                                } icon: {
                                    statusIcon(for: thread.status)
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
                }
            }
        }
    }

    @ViewBuilder private func statusIcon(for status: ThreadStatus) -> some View {
        switch status {
        case .running:
            if store.connection == .online && !reduceMotion {
                ProgressView()
                    .progressViewStyle(.circular)
                    .controlSize(.mini)
                    .tint(.blue)
            } else {
                Image(systemName: "arrow.triangle.2.circlepath").foregroundStyle(.blue)
            }
        case .waitingPermission:
            Image(systemName: "hand.raised.fill").foregroundStyle(.orange)
        case .needsPermission:
            Image(systemName: "hand.raised.slash.fill").foregroundStyle(.orange)
        case .error:
            Image(systemName: "exclamationmark.circle.fill").foregroundStyle(.red)
        case .draft:
            Image(systemName: "pencil").foregroundStyle(.secondary)
        case .idle:
            Image(systemName: "circle").foregroundStyle(.secondary)
        case .stopped:
            Image(systemName: "stop.circle").foregroundStyle(.secondary)
        }
    }

    private func subtitle(for thread: ThreadItem) -> String {
        var parts = [thread.project?.name ?? thread.provider.displayName]
        if let relation = InboxFilter.relationSummary(for: thread) {
            parts.append(relation)
        }
        return parts.joined(separator: " · ")
    }
}
