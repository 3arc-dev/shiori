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
                        Task { await store.select(link.threadID, expectedRef: link.ref) }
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
                                if let ref = link.ref {
                                    Text(verbatim: "\(ref.machineId) / \(ref.threadId)")
                                        .font(.caption2.monospaced())
                                        .foregroundStyle(.secondary)
                                        .fixedSize(horizontal: false, vertical: true)
                                }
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
                            if link.canOpen {
                                Image(systemName: "chevron.right")
                                    .font(.caption2)
                                    .foregroundStyle(.tertiary)
                            }
                        }
                        .padding(.vertical, 6)
                        .padding(.horizontal, 10)
                        .background(Color(.secondarySystemBackground), in: RoundedRectangle(cornerRadius: 8))
                    }
                    .buttonStyle(.plain)
                    .disabled(!link.canOpen)
                }
            }
        }
    }
}
