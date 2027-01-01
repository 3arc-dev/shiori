import ShioriCore
import SwiftUI

struct SessionSearchResult: Identifiable, Equatable {
    let id: String
    let shortID: String
    let title: String
    let project: String
    let archived: Bool
    let readOnly: Bool

    static func matching(_ query: String, threads: [ThreadItem], projects: [ProjectItem]) -> [Self] {
        let search = SessionQuery(query, projects: projects)
        func result(for thread: ThreadItem) -> Self {
            Self(id: thread.id, shortID: thread.sidebarSessionID, title: thread.title,
                 project: search.projectName(for: thread), archived: thread.isArchived, readOnly: thread.readOnly)
        }
        let text = query.trimmingCharacters(in: .whitespacesAndNewlines)
        if UUID(uuidString: text) != nil,
           let session = threads.first(where: { $0.id.caseInsensitiveCompare(text) == .orderedSame }) {
            return [result(for: session)]
        }
        return threads.compactMap { search.matches($0) ? result(for: $0) : nil }
    }
}

struct SessionSearchView: View {
    let threads: [ThreadItem]
    let projects: [ProjectItem]
    let onSelect: (String) -> Void
    let onCancel: () -> Void

    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    @State private var draft = ""
    @State private var query = ""
    @State private var results: [SessionSearchResult] = []
    @State private var highlightedID: String?

    @State private var queryFocused = false

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 10) {
                Image(systemName: "magnifyingglass")
                    .foregroundStyle(.secondary)
                PopoverSearchField(
                    text: $draft,
                    placeholder: UIString.searchPlaceholder.text(language),
                    focusTrigger: 0,
                    tabMovesSelection: true,
                    onFocusChange: { queryFocused = $0 },
                    onMoveDown: { moveHighlight(in: results, by: 1) },
                    onMoveUp: { moveHighlight(in: results, by: -1) },
                    onSubmit: {
                        if draft != query {
                            query = draft
                            refreshResults(resetHighlight: true)
                        } else if let highlightedID {
                            onSelect(highlightedID)
                        }
                    },
                    onCancel: onCancel
                )
                .frame(height: 24)
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 6)
            .background(.background, in: RoundedRectangle(cornerRadius: 8))
            .overlay { KeyboardFocusRing(focused: queryFocused, surface: .windowBackgroundColor) }

            if results.isEmpty {
                Text((SessionQuery(query).idPrefix?.isEmpty == true ? UIString.enterSessionID : .noMatchingSessions).text(language))
                    .foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollViewReader { proxy in
                    ScrollView {
                        LazyVStack(spacing: 2) {
                            ForEach(results) { result in
                                Button { onSelect(result.id) } label: {
                                    HStack(spacing: 12) {
                                        VStack(alignment: .leading, spacing: 3) {
                                            Text(result.title.isEmpty ? UIString.untitled.text(language) : result.title)
                                                .lineLimit(1)
                                            Text(result.project)
                                                .shioriFont(.caption)
                                                .foregroundStyle(.secondary)
                                                .lineLimit(1)
                                        }
                                        Spacer(minLength: 0)
                                        if result.archived {
                                            Image(systemName: "archivebox").accessibilityLabel(UIString.archiveTitle.text(language))
                                        }
                                        if result.readOnly {
                                            Image(systemName: "lock").accessibilityLabel(UIString.readOnly.text(language))
                                        }
                                        Text(result.shortID)
                                            .shioriFont(.caption, design: .monospaced)
                                            .foregroundStyle(.secondary)
                                    }
                                    .padding(.horizontal, 12)
                                    .padding(.vertical, 7)
                                    .contentShape(Rectangle())
                                    .background(
                                        highlightedID == result.id ? Color.accentColor.opacity(0.16) : .clear,
                                        in: RoundedRectangle(cornerRadius: 5)
                                    )
                                }
                                .buttonStyle(.plain)
                                .onHover { inside in
                                    if inside { highlightedID = result.id }
                                }
                                .id(result.id)
                            }
                        }
                    }
                    .onChange(of: highlightedID) { _, id in
                        if let id { proxy.scrollTo(id) }
                    }
                }
            }
        }
        .padding(16)
        .frame(maxWidth: 620, maxHeight: 420)
        .background(Color(nsColor: .windowBackgroundColor), in: RoundedRectangle(cornerRadius: 14))
        .overlay {
            RoundedRectangle(cornerRadius: 14)
                .strokeBorder(.quaternary)
                .allowsHitTesting(false)
        }
        .shadow(color: .black.opacity(0.22), radius: 20, y: 8)
        .accessibilityElement(children: .contain)
        .accessibilityLabel(Text(UIString.searchSessions.text(language)))
        .onAppear { refreshResults(resetHighlight: true) }
        .onChange(of: threads) { refreshResults() }
        .onChange(of: projects) { refreshResults() }
    }

    private func refreshResults(resetHighlight: Bool = false) {
        results = SessionSearchResult.matching(query, threads: threads, projects: projects)
        if resetHighlight {
            highlightedID = SessionQuery(query).idPrefix != nil && results.count > 1 ? nil : results.first?.id
        } else if let highlightedID, !results.contains(where: { $0.id == highlightedID }) {
            self.highlightedID = nil
        }
    }

    private func moveHighlight(in results: [SessionSearchResult], by delta: Int) {
        guard !results.isEmpty else { return }
        if let current = results.firstIndex(where: { $0.id == highlightedID }) {
            highlightedID = results[max(0, min(results.count - 1, current + delta))].id
        } else {
            highlightedID = (delta > 0 ? results.first : results.last)?.id
        }
    }
}
