import ShioriCore
import SwiftUI

struct SessionSearchResult: Identifiable, Equatable {
    let id: String
    let shortID: String
    let title: String
    let project: String

    static func matching(_ query: String, threads: [ThreadItem], projects: [ProjectItem]) -> [Self] {
        let searchingID = query.hasPrefix("#")
        let idPrefix = query.dropFirst().trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if searchingID && idPrefix.isEmpty { return [] }
        let terms = query.split(whereSeparator: \.isWhitespace)
        let projectNames = Dictionary(
            projects.map { (normalizeDirectoryPath($0.cwd), $0.name) },
            uniquingKeysWith: { first, _ in first }
        )
        return threads.compactMap { thread in
            let directoryName = URL(fileURLWithPath: thread.cwd).lastPathComponent
            let project = projectNames[thread.normalizedCwd] ?? (directoryName.isEmpty ? thread.cwd : directoryName)
            if searchingID {
                guard thread.id.lowercased().hasPrefix(idPrefix) else { return nil }
            } else {
                guard terms.allSatisfy({
                    project.localizedCaseInsensitiveContains(String($0)) || thread.title.localizedCaseInsensitiveContains(String($0))
                }) else { return nil }
            }
            return Self(id: thread.id, shortID: thread.displayShortId, title: thread.title, project: project)
        }
    }
}

struct SessionSearchView: View {
    let threads: [ThreadItem]
    let projects: [ProjectItem]
    let onSelect: (String) -> Void
    let onCancel: () -> Void

    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }
    @State private var query = ""
    @State private var highlightedID: String?

    var body: some View {
        let results = SessionSearchResult.matching(query, threads: threads, projects: projects)
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 10) {
                Image(systemName: "magnifyingglass")
                    .foregroundStyle(.secondary)
                PopoverSearchField(
                    text: $query,
                    placeholder: UIString.searchPlaceholder.text(language),
                    focusTrigger: 0,
                    tabMovesSelection: true,
                    onMoveDown: { moveHighlight(in: results, by: 1) },
                    onMoveUp: { moveHighlight(in: results, by: -1) },
                    onSubmit: {
                        if let highlightedID, results.contains(where: { $0.id == highlightedID }) {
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

            if results.isEmpty {
                Text((query == "#" ? UIString.enterSessionID : .noMatchingSessions).text(language))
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
                                        Text("#\(result.shortID)")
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
        .onAppear { resetHighlight(in: results) }
        .onChange(of: query) { resetHighlight(in: results) }
        .onChange(of: results.map(\.id)) { _, ids in
            if let highlightedID, !ids.contains(highlightedID) {
                self.highlightedID = nil
            }
        }
    }

    private func resetHighlight(in results: [SessionSearchResult]) {
        highlightedID = query.hasPrefix("#") && results.count > 1 ? nil : results.first?.id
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
