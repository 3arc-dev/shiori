import SwiftUI
import ShioriShared

struct RelatedThreadsSection: View {
    @EnvironmentObject private var store: AppStore
    let thread: ThreadItem

    var body: some View {
        let links = RelatedThreadLink.links(for: thread, in: store.threads)
        if !links.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                Text("Related Sessions").font(.caption).foregroundStyle(.secondary)
                ForEach(links) { link in
                    Button {
                        Task { await store.select(link.threadID) }
                    } label: {
                        HStack(spacing: 8) {
                            VStack(alignment: .leading, spacing: 2) {
                                Text("\(link.kind.rawValue) #:\(link.shortID)")
                                    .font(.caption2)
                                    .foregroundStyle(.secondary)
                                Text(link.title)
                                    .font(.subheadline)
                                    .foregroundStyle(.primary)
                                    .lineLimit(1)
                            }
                            Spacer()
                            if link.isArchived {
                                Text("Archive")
                                    .font(.caption2)
                                    .foregroundStyle(.secondary)
                            } else if let statusLabel = link.statusLabel {
                                Text(statusLabel)
                                    .font(.caption2)
                                    .foregroundStyle(.secondary)
                            }
                            Image(systemName: "chevron.right")
                                .font(.caption2)
                                .foregroundStyle(.tertiary)
                        }
                        .padding(.vertical, 6)
                        .padding(.horizontal, 10)
                        .background(Color(.secondarySystemBackground), in: RoundedRectangle(cornerRadius: 8))
                    }
                    .buttonStyle(.plain)
                }
            }
        }
    }
}
