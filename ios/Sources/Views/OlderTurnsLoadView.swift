import SwiftUI
import ShioriShared

struct OlderTurnsLoadView: View {
    let hasMore: Bool
    let isLoading: Bool
    let error: String?
    var disabled: Bool = false
    let onLoadMore: () -> Void

    var body: some View {
        let japanese = UILanguage.stored().resolved() == .japanese
        if hasMore || isLoading || error != nil {
            VStack(spacing: 8) {
                if isLoading {
                    HStack(spacing: 8) {
                        ProgressView()
                            .controlSize(.small)
                        Text(japanese ? "以前のメッセージを読み込み中…" : "Loading earlier messages…")
                            .font(.footnote)
                            .foregroundStyle(.secondary)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 6)
                } else if hasMore {
                    Button(action: onLoadMore) {
                        Label(japanese ? "以前のメッセージを読み込む" : "Load Earlier Messages", systemImage: "clock.arrow.circlepath")
                            .font(.subheadline)
                            .frame(maxWidth: .infinity)
                    }
                    .buttonStyle(.bordered)
                    .disabled(disabled)
                }

                if let error, !error.isEmpty {
                    HStack(alignment: .top, spacing: 8) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .foregroundStyle(.orange)
                            .font(.footnote)
                        Text(error)
                            .font(.footnote)
                            .foregroundStyle(.secondary)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                }
            }
            .padding(.vertical, 4)
        }
    }
}
