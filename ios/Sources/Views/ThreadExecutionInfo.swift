import SwiftUI
import ShioriShared

struct ThreadExecutionInfo: View {
    let thread: ThreadItem
    var body: some View {
        let language = UILanguage.stored().resolved()
        let fallback = UIString.defaultValue.text(language)
        VStack(alignment: .leading, spacing: 4) {
            Text("\(UIString.contentModel.text(language)): \(thread.model ?? fallback)")
            Text("\(UIString.reasoningEffort.text(language)): \(thread.effort?.rawValue ?? fallback)")
            Text("\(UIString.permissionsApprovals.text(language)): \(thread.permissionMode?.rawValue ?? fallback)")
            if let queue = thread.queuedMessages, !queue.isEmpty {
                Text(language == .japanese ? "送信待ち（\(queue.count) 件）" : "Queued Messages (\(queue.count))").font(.headline)
                ForEach(queue) { Text($0.prompt).textSelection(.enabled) }
            }
        }.font(.footnote).foregroundStyle(.secondary)
    }
}

struct QueueComposer: View {
    @EnvironmentObject private var store: AppStore
    let threadID: String
    let turnID: String
    @State private var submitting = false
    var body: some View {
        let japanese = store.language == .japanese
        let queue = japanese ? "次のメッセージをキューに追加" : "Queue Next Message"
        let prompt = store.queueDrafts[threadID] ?? ""
        VStack(alignment: .leading) {
            TextField(queue, text: Binding(
                get: { store.queueDrafts[threadID] ?? "" },
                set: { store.queueDrafts[threadID] = $0.isEmpty ? nil : $0 }
            ), axis: .vertical)
                .lineLimit(2...5).textFieldStyle(.roundedBorder).disabled(submitting)
            Button(submitting ? (japanese ? "追加中…" : "Queueing…") : queue) {
                submitting = true
                Task {
                    _ = await store.enqueue(id: threadID, turnID: turnID, prompt: prompt)
                    submitting = false
                }
            }.disabled(submitting || store.busy || store.connection != .online || prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
        }.id(threadID)
    }
}
