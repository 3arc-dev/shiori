import SwiftUI
import ShioriShared

struct ThreadExecutionInfo: View {
    let thread: ThreadItem
    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text("モデル: \(thread.model ?? "既定")")
            Text("推論量: \(thread.effort?.rawValue ?? "既定")")
            Text("権限: \(thread.permissionMode?.rawValue ?? "既定")")
            if let queue = thread.queuedMessages, !queue.isEmpty {
                Text("送信待ち (\(queue.count))").font(.headline)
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
        VStack(alignment: .leading) {
            TextField("次の指示を予約", text: $prompt, axis: .vertical)
                .lineLimit(2...5).textFieldStyle(.roundedBorder).disabled(submitting)
            Button(submitting ? "予約中…" : "次の指示を予約") {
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
