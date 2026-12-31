import SwiftUI
import ShioriShared

struct HostUpdatesSection: View {
    let machine: String
    let host: String
    @EnvironmentObject private var store: AppStore
    @State private var report: HostUpdateStatus?
    @State private var working = false
    @State private var revision = 0
    @State private var review = false
    @State private var wait = true
    @State private var open = true
    @State private var preview = false
    @State private var daily = false
    @State private var notice = ""
    @State private var rejection = ""
    @State private var lastContact: Date?
    @State private var attempts = 0
    private var japanese: Bool { store.language == .japanese }
    private func text(_ en: String, _ ja: String) -> String { japanese ? ja : en }

    private var active: Bool {
        guard let report else { return false }
        return ["confirming", "downloading", "verifying", "waiting for idle", "restarting",
                "checking startup", "authorizing recovery", "restoring"].contains(report.phase)
    }

    private func perform(_ action: String, poll: Bool = false) async {
        guard !working else { return }
        if !poll {
            rejection = ""
            revision += 1
            working = true
        }
        let expected = revision
        defer { if !poll { working = false } }
        do {
            let value = try await store.hostUpdate(action, version: report?.target ?? "", id: report?.id ?? "",
                                                   whenIdle: wait, open: open, channel: preview ? "preview" : "stable",
                                                   checks: daily ? "daily" : "manual", machine: machine)
            guard revision == expected, !Task.isCancelled else { return }
            report = value
            if !active { rejection = "" }
            lastContact = Date()
            preview = value.channel == "preview"
            daily = value.checks == "daily"
            notice = ""
            attempts = 0
        } catch {
            guard revision == expected, !Task.isCancelled, !(error is CancellationError) else { return }
            if case APIError.rpc(_, _) = error {
                rejection = text("The host rejected the request. Refresh status and check access on the host.",
                                 "ホストが操作を拒否しました。状態を更新し、ホスト側の権限を確認してください。")
                notice = ""
                if poll { attempts = 8 }
                return
            }
            attempts += 1
            notice = active && attempts < 8
                ? text("Restarting, reconnecting…", "再起動後に再接続中…")
                : text("Outcome unknown. Check the host or run shiori-recovery status there.",
                       "結果は不明です。ホストで shiori-recovery status を確認してください。")
        }
    }

    private func action(_ name: String, _ title: String) -> some View {
        Button(title) { Task { await perform(name) } }.disabled(working)
    }

    var body: some View {
        Section(text("Host updates", "ホストのアップデート")) {
            Text(host).font(.headline)
            if let s = report {
                Text(s.target.isEmpty ? "\(s.installed) · \(s.phase)" : "\(s.installed) → \(s.target) · \(s.phase)")
                if !s.message.isEmpty { Text(s.message).foregroundStyle(.secondary) }
                if s.withdrawn { Text(text("Installed version withdrawn", "インストール済みの版は撤回済みです")).foregroundStyle(.red) }
                if s.phase == "downloading" {
                    ProgressView(value: Double(min(s.bytes, s.total)), total: Double(max(1, s.total)))
                }
                if s.runs + s.approvals + s.queued > 0 {
                    Text("\(s.runs) running · \(s.approvals) approvals · \(s.queued) queued")
                }
                if s.phase == "recovery required" {
                    Text(text("Run shiori-recovery recover on the host.", "ホストで shiori-recovery recover を実行してください。"))
                } else if s.granted && s.phase != "unmanaged" {
                    if s.phase == "available" || s.phase == "busy" {
                        Toggle(text("Wait for idle", "待機中になってから更新"), isOn: $wait)
                        Toggle(text("Open app afterward", "更新後にアプリを開く"), isOn: $open)
                        action("propose", text("Request installation", "インストールをリクエスト"))
                    } else if s.phase == "awaiting confirmation" {
                        Button(text("Review request", "リクエストを確認")) { review = true }
                            .confirmationDialog("\(host) · \(s.target)", isPresented: $review, titleVisibility: .visible) {
                                action("confirm", text("Ask host to confirm", "ホストに承認を要求"))
                            } message: {
                                Text(text("Restart the host app and daemon. Wait for idle: \(s.whenIdle.description). Open: \(s.open.description). Authenticate on the host.",
                                          "ホストのアプリと daemon を再起動します。待機後に更新 \(s.whenIdle.description)、更新後に開く \(s.open.description)。ホストで認証してください。"))
                            }
                    } else if !active && s.phase != "confirmation interrupted" {
                        action("check", text("Check for updates", "更新を確認"))
                        Toggle(text("Include previews", "プレビュー版を含める"), isOn: $preview)
                        Toggle(text("Daily notifications", "毎日更新を確認"), isOn: $daily)
                        action("preferences", text("Save on host", "ホストに保存"))
                            .disabled(preview == (s.channel == "preview") && daily == (s.checks == "daily"))
                    }
                    if ["awaiting confirmation", "confirmation interrupted", "downloading", "verifying", "waiting for idle"].contains(s.phase) {
                        action("cancel", text("Cancel update", "更新をキャンセル"))
                    }
                } else {
                    Text(text("Management requires a managed release, Full scope and a separate host grant.",
                              "操作には管理対象リリース、Full 権限、ホストでの個別の許可が必要です。"))
                        .foregroundStyle(.secondary)
                }
            }
            if working { ProgressView() }
            if !rejection.isEmpty { Text(rejection) }
            if !notice.isEmpty {
                Text(notice)
                if let lastContact { Text(lastContact, style: .time) }
            }
            if store.status?.capabilities?.contains("host-updates-v1") == true || report != nil {
                action("status", text("Refresh status", "状態を更新"))
            } else {
                Text(text("Connect to a host that supports updates.", "更新機能に対応したホストに接続してください。"))
            }
        }
        .task(id: store.connection == .online && store.status?.capabilities?.contains("host-updates-v1") == true) {
            guard store.connection == .online, store.status?.capabilities?.contains("host-updates-v1") == true else { return }
            await perform("status")
        }
        .task(id: active && attempts < 8) {
            while active && attempts < 8 && !Task.isCancelled {
                do { try await Task.sleep(for: .seconds(min(8, 1 << min(3, attempts)))) } catch { break }
                if active && attempts < 8 { await perform("status", poll: true) }
            }
        }
    }
}
