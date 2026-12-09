import SwiftUI

struct OlderTurnsLoadView: View {
    let hasMore: Bool
    let isLoading: Bool
    let error: String?
    var disabled: Bool = false
    let onLoadMore: () -> Void

    var body: some View {
        if hasMore || isLoading || error != nil {
            VStack(spacing: 8) {
                if isLoading {
                    HStack(spacing: 8) {
                        ProgressView()
                            .controlSize(.small)
                        Text("以前のメッセージを読み込み中…")
                            .font(.footnote)
                            .foregroundStyle(.secondary)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 6)
                } else if hasMore {
                    Button(action: onLoadMore) {
                        Label("以前のメッセージを読み込む", systemImage: "clock.arrow.circlepath")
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
