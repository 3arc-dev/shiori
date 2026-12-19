import SwiftUI
import ShioriShared

struct ThreadExecutionInfo: View {
    let thread: ThreadItem
    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text("Model: \(thread.model ?? "Default")")
            Text("Reasoning: \(thread.effort?.rawValue ?? "Default")")
            Text("Permissions: \(thread.permissionMode?.rawValue ?? "Default")")
            if let queue = thread.queuedMessages, !queue.isEmpty {
                Text(UILanguage.stored().resolved() == .japanese ? "送信待ち（\(queue.count) 件）" : "Queued Messages (\(queue.count))").font(.headline)
                ForEach(queue) { Text($0.prompt).textSelection(.enabled) }
            }
        }.font(.footnote).foregroundStyle(.secondary)
    }
}

struct QueueComposer: View {
    @EnvironmentObject private var store: AppStore
    let threadID: String
    let turnID: String
    @State private var prompt = ""
    @State private var submitting = false
    var body: some View {
        let japanese = store.language == .japanese
        let queue = japanese ? "次のメッセージをキューに追加" : "Queue Next Message"
        VStack(alignment: .leading) {
            TextField(queue, text: $prompt, axis: .vertical)
                .lineLimit(2...5).textFieldStyle(.roundedBorder).disabled(submitting)
            Button(submitting ? (japanese ? "追加中…" : "Queueing…") : queue) {
                submitting = true
                let submitted = prompt
                Task {
                    if await store.enqueue(id: threadID, turnID: turnID, prompt: submitted) { prompt = "" }
                    submitting = false
                }
            }.disabled(submitting || store.busy || store.connection != .online || prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
        }.id(threadID)
    }
}
