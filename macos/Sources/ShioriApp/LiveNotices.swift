import ShioriCore
import SwiftUI

extension PeerScope {
    func label(_ language: UILanguage) -> String {
        switch self {
        case .readOnly: UIString.modeReadOnly.text(language)
        case .execute: UIString.peerExecute.text(language)
        case .full: UIString.peerFull.text(language)
        }
    }
}

struct LiveObservation: View {
    let store: AppStore
    let control: LiveControl
    let knownTurnId: String?
    private struct Watch: Equatable {
        let client: ObjectIdentifier?
        let revision: Int
    }

    var body: some View {
        let api = store.liveClient
        Color.clear
            .task { await store.refreshPeerTargets() }
            .onChange(of: knownTurnId, initial: true) { control.knownTurnId = knownTurnId }
            .task(id: Watch(client: api.map(ObjectIdentifier.init), revision: control.revision)) {
                await control.observe(api)
            }
            .onDisappear { control.detach() }
    }
}

struct LiveConnectionDetails: View {
    let store: AppStore
    let control: LiveControl
    let language: UILanguage
    private var ja: Bool { language.resolved() == .japanese }

    var body: some View {
        let live = control.session
        let target = live?.name?.isEmpty == false ? live?.name : nil
        let owner = store.peerConnections.targets.first {
            $0.machineId == live?.machineId && $0.deviceId == live?.deviceId
        }.map(store.peerConnections.label) ?? target ?? control.journal.ref.machineId
        let online = live?.online == true
        let connection = online ? (ja ? "接続中" : "Online") :
            (live == nil && !control.unavailable ? (ja ? "照会中" : "Checking") : (ja ? "オフライン" : "Offline"))
        let status = live?.status.flatMap(ThreadStatus.init(rawValue:)).map { SessionStatus.run($0).label(language) }
            ?? live?.status ?? "—"
        let scope = live?.scope.flatMap(PeerScope.init(rawValue:))?.label(language) ?? live?.scope ?? "—"
        let count = online ? live?.queuedCount.map { String($0) } ?? "—" : "—"
        return VStack(alignment: .leading, spacing: 2) {
            Text(ja ? "ライブ · ローカル daemon 経由 → \(owner) · \(connection)" :
                    "Live · via local daemon → \(owner) · \(connection)")
                .font(.headline)
            Text(ja ? "同期履歴は読み取り専用 · 権限 \(scope) · 状態 \(status) · キュー \(count)" :
                    "Synced history is read-only · Scope \(scope) · Status \(status) · Queued \(count)")
                .font(.caption)
            if let live, let turn = live.turnId, let mode = live.permissionMode {
                let provider = live.provider.flatMap(ProviderKind.init(rawValue:))
                let label = provider.flatMap { PermissionMode(rawValue: mode)?.label(for: $0) } ?? mode
                Text(verbatim: "\(provider?.displayName ?? live.provider ?? "") · \(label) · \(ja ? "ターン" : "Turn") \(turn)")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
        .fixedSize(horizontal: false, vertical: true)
        .textSelection(.enabled)
    }

}

struct LiveNotices: View {
    let store: AppStore
    let control: LiveControl
    let language: UILanguage
    @State private var confirmation: PeerConfirmation?
    private var ja: Bool { language.resolved() == .japanese }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            notices
            if let live = control.session {
                if let problem = live.problem, !problem.isEmpty {
                    Text(language.liveProblem(problem)).foregroundStyle(.secondary)
                }
                if live.online == true, store.liveClient != nil {
                    approvals(live)
                    if live.promptAction != nil && control.needsReview(live) && !control.locked {
                        Text(ja ? "入力後にターンまたは実行設定が変わりました。最新の指示と権限を確認してください。" :
                                "The turn or execution settings changed. Review the latest prompt and permissions.")
                            .foregroundStyle(.orange)
                        Button(ja ? "現在のターンと設定で入力を使う" : "Use this text with the current turn and settings") {
                            control.useCurrentContext(live)
                        }
                    }
                }
            }
        }
        .lineLimit(nil)
        .peerConfirmation($confirmation, language: language)
        .onDisappear { confirmation = nil }
    }

    @ViewBuilder
    private var notices: some View {
        if control.unavailable {
            Text(ja ? "ローカル daemon を有効にして接続を確認してください。同期履歴は引き続き閲覧できます。" :
                    "Enable the local daemon and check the connection. Synced history remains available.")
        }
        LiveStorageNotice(control: control, language: language)
        if !control.storageFailed, let operation = control.pending {
            LiveReceipt(control: control, operation: operation, language: language,
                        checked: control.session?.online == true ? control.session?.ref : nil,
                        deviceId: control.session?.deviceId)
            Divider()
        } else if control.result?.outcome == "rejected" {
            Text(ja ? "操作は拒否されました" : "Operation rejected").bold()
            if let reason = control.result?.problem, !reason.isEmpty {
                Text(language.liveProblem(reason))
            }
        }
    }

    @ViewBuilder
    private func approvals(_ live: LiveSession) -> some View {
        ForEach(live.approvals ?? []) { approval in
            let title = [approval.title, approval.command].compactMap { $0 }.joined(separator: "\n")
            ApprovalCard(title: title, context: nil, summary: approval.approvalSummary,
                         reason: approval.approvalReason, danger: approval.danger, showsHeading: false) {
                PermissionButtons(options: approval.options, allOptions: approval.options, remote: true,
                                  sending: control.busy,
                                  enabled: !control.locked && live.scope == "full" && live.canAnswer == true,
                                  disabledReason: live.scope == "full" ? nil :
                                    (ja ? "回答には所有マシンでフル権限を付与してください。" :
                                        "Grant Full access on the owner to answer this request.")) { option in
                    guard let operation = LiveOperation(live, action: .answer, requestId: approval.requestId,
                                                        optionId: option.optionId) else { return }
                    let detail = """
                    \(operation.name) · \(operation.machineId) · \(operation.id)
                    deviceId \(operation.deviceId) · turnId \(operation.turnId)
                    requestId \(approval.requestId) · optionId \(option.optionId)
                    \(language.approvalTitle(approval.title))
                    \(approval.danger.map(language.approvalInsight) ?? "")
                    \(language.approvalMessage(approval.approvalSummary ?? ""))
                    \(language.approvalMessage(approval.approvalReason ?? ""))
                    \(approval.command ?? "")

                    \(UIString.peerOption.text(language)) · \(option.remoteLabel(language, among: approval.options))
                    """
                    confirmation = PeerConfirmation(title: UIString.peerAnswer.text(language),
                                                    detail: detail, destructive: false) {
                        store.performLive(operation, control: control, approval: approval)
                    }
                }
            }
        }
    }
}

struct LiveStorageNotice: View {
    let control: LiveControl
    let language: UILanguage

    var body: some View {
        if control.storageFailed {
            Text(language.resolved() == .japanese ?
                 "操作記録を読み書きできません。ローカルの空き容量と権限を確認してください。" :
                 "Cannot access the operation record. Check local disk space and permissions.")
                .foregroundStyle(.red)
            Button(UIString.reload.text(language)) { control.reloadJournal() }
        }
    }
}

// The same record is visible and can be reviewed from either control surface.
struct LiveReceipt: View {
    let control: LiveControl
    let operation: LiveOperation
    let language: UILanguage
    let checked: ThreadRef?
    let deviceId: String?

    var body: some View {
        let ja = language.resolved() == .japanese
        let title = control.busy ? (ja ? "処理中" : "In progress") : (ja ? "結果未確定" : "Outcome unknown")
        Text("\(title) · \(language.liveAction(operation.action)) · \(operation.name)")
            .bold().foregroundStyle(.orange)
        Text(verbatim: "\(operation.machineId) / \(operation.id) · deviceId \(operation.deviceId) · turnId \(operation.turnId)")
        if let request = operation.requestId, let option = operation.optionId {
            Text(verbatim: "requestId \(request) · optionId \(option)")
        }
        if let prompt = operation.prompt { Text(verbatim: prompt) }
        if !control.busy {
            if let deviceId, deviceId != operation.deviceId {
                Text(ja ? "登録が変わりました。以前の操作の結果を所有マシンで確認してください。入力は新しい登録に移りません。" :
                        "Pairing changed. Verify the previous operation on the owner. Its text stays with the old pairing.")
            } else {
                Text(language.liveProblem("unknown"))
            }
            Button(ja ? "所有マシンで結果を確認済み・ロックを解除" : "I checked the result on the owner. Unlock controls") {
                if let checked { control.confirmAfterReview(operation, checked: checked) }
            }
            .disabled(control.storageFailed || checked != control.journal.ref)
        }
    }
}
