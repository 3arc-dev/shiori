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

extension LiveSession {
    // Keep the owner projection separate from the replica, including after rewinds.
    func updates(after synced: [TurnItem]) -> [Turn] {
        let known = Dictionary(uniqueKeysWithValues: synced.map { ($0.id, $0) })
        let page = turns ?? []
        // Earlier synced turns may be outside the loaded history window.
        let start = page.lastIndex { known[$0.id ?? ""] != nil } ?? 0
        return page[start...].reversed().compactMap { turn -> Turn? in
            guard let id = turn.id, let prior = known[id] else { return turn }
            guard prior.status == "running" else { return nil }
            let shown = prior.events.filter { $0.type == "text" }.compactMap(\.text).joined()
            var update = turn
            update.prompt = nil
            if let output = turn.output {
                update.output = output.hasPrefix(shown) ? String(output.dropFirst(shown.count)) : nil
            }
            return update
        }.filter { turn in
            turn.prompt?.isEmpty == false || turn.output?.isEmpty == false ||
                turn.error?.isEmpty == false || turn.truncated == true
        }
    }
}

struct PeerDangerLabel: View {
    let danger: ApprovalDanger
    let language: UILanguage

    var body: some View {
        if danger.warns {
            Label(language.approvalInsight(danger), systemImage: "exclamationmark.triangle.fill")
                .bold().foregroundStyle(.red).padding(6)
                .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(.red, lineWidth: 2))
        } else {
            Text(verbatim: language.approvalInsight(danger))
        }
    }
}

struct LiveSessionPanel: View {
    let store: AppStore
    let control: LiveControl
    let synced: [TurnItem]
    let language: UILanguage
    let onEscape: () -> Void
    @State private var confirmation: PeerConfirmation?

    private struct Watch: Equatable {
        let client: ObjectIdentifier?
        let revision: Int
    }

    private var ja: Bool { language.resolved() == .japanese }

    var body: some View {
        let api = store.liveClient
        VStack(alignment: .leading, spacing: 6) {
            header
            let live = control.session
            let updates = live?.updates(after: synced) ?? []
            let hasLiveContent = control.unavailable || control.storageFailed || control.pending != nil
                || control.result?.outcome == "rejected" || live?.problem?.isEmpty == false
                || (api != nil && live?.approvals?.isEmpty == false) || !updates.isEmpty
            if hasLiveContent {
                ScrollView {
                    VStack(alignment: .leading, spacing: 6) {
                        notices
                        if let live {
                            if let problem = live.problem, !problem.isEmpty {
                                Text(language.liveProblem(problem)).foregroundStyle(.secondary)
                            }
                            if let api { approvals(live, api: api) }
                            ForEach(updates, id: \.id) { turn in
                                if let prompt = turn.prompt, !prompt.isEmpty {
                                    Text(verbatim: prompt).foregroundStyle(.secondary)
                                }
                                if let output = turn.output, !output.isEmpty { Text(verbatim: output) }
                                if let error = turn.error, !error.isEmpty { Text(verbatim: error).foregroundStyle(.red) }
                                if turn.truncated == true {
                                    Text(ja ? "回答は途中で省略されています" : "Response truncated")
                                        .foregroundStyle(.orange)
                                }
                            }
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                }
                .frame(minHeight: 40, maxHeight: 155)
            }
            if let live = control.session, let target = live.registration,
               live.online == true, let api {
                if live.promptAction != nil && control.needsReview(live) && !control.locked {
                    Text(ja ? "入力後にターンまたは実行設定が変わりました。最新の指示と権限を確認してください。" :
                            "The turn or execution settings changed. Review the latest prompt and permissions.")
                        .foregroundStyle(.orange)
                    Button(ja ? "現在のターンと設定で入力を使う" : "Use this text with the current turn and settings") {
                        control.useCurrentContext(live)
                    }
                }
                HStack {
                    if let action = live.promptAction {
                        editor(live, target: target, action: action, api: api)
                    }
                    if let stop = LiveOperation(live, action: .stop) {
                        Button(language.liveAction(.stop), role: .destructive) { perform(stop, api: api) }
                    }
                }
                .disabled(control.locked)
            }
        }
        .lineLimit(nil)
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
        .frame(maxWidth: 840, alignment: .leading)
        .frame(maxWidth: .infinity)
        .background(.quaternary.opacity(0.3))
        .peerConfirmation($confirmation, language: language)
        .task(id: control.journal.ref) { await store.refreshPeerTargets() }
        .onDisappear { confirmation = nil; control.detach() }
        .task(id: Watch(client: api.map(ObjectIdentifier.init), revision: control.revision)) {
            await control.observe(api)
        }
    }

    private var header: some View {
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
    private func approvals(_ live: LiveSession, api: APIClient) -> some View {
        ForEach(live.approvals ?? []) { approval in
            Divider()
            Text(verbatim: language.approvalTitle(approval.title)).bold()
            if let danger = approval.danger { PeerDangerLabel(danger: danger, language: language) }
            if let summary = approval.approvalSummary { Text(verbatim: language.approvalMessage(summary)) }
            if let reason = approval.approvalReason { Text(verbatim: language.approvalMessage(reason)) }
            if live.scope != "full" {
                Text(ja ? "回答には所有マシンでフル権限を付与してください。" :
                        "Grant Full access on the owner to answer this request.")
            }
            if let command = approval.command {
                Text(verbatim: command).font(.body.monospaced())
            }
            ForEach(approval.options) { option in
                let operation = LiveOperation(live, action: .answer, requestId: approval.requestId, optionId: option.id)
                Button {
                    guard let operation else { return }
                    let detail = """
                    \(operation.name) · \(operation.machineId) · \(operation.id)
                    deviceId \(operation.deviceId) · turnId \(operation.turnId)
                    requestId \(approval.requestId) · optionId \(option.optionId)
                    \(language.approvalTitle(approval.title))
                    \(approval.danger.map(language.approvalInsight) ?? "")
                    \(language.approvalMessage(approval.approvalSummary ?? ""))
                    \(language.approvalMessage(approval.approvalReason ?? ""))
                    \(approval.command ?? "")

                    \(UIString.peerOption.text(language)) · \(option.remoteLabel(language))
                    """
                    confirmation = PeerConfirmation(title: UIString.peerAnswer.text(language),
                                                    detail: detail, destructive: false) {
                        perform(operation, api: api, approval: approval)
                    }
                } label: {
                    Text(verbatim: option.remoteLabel(language)).multilineTextAlignment(.leading)
                        .fixedSize(horizontal: false, vertical: true)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .buttonStyle(.bordered)
                .disabled(control.locked || operation == nil)
            }
        }
    }

    @ViewBuilder
    private func editor(_ live: LiveSession, target: LiveRegistration, action: LiveOperation.Action,
                        api: APIClient) -> some View {
        let submit = {
            if !control.needsReview(live), let operation = LiveOperation(live, action: action, prompt: control[target]) {
                perform(operation, api: api)
            }
        }
        PromptEditor(text: Binding(get: { control[target] }, set: { control[target] = $0 }),
                     focusTrigger: 0, isEditable: !control.locked,
                     placeholder: UIString.enterFollowUp.text(language),
                     onRewindKey: { key in
                         guard key == .messages else { return false }
                         onEscape()
                         return true
                     }, onAttachments: nil,
                     onError: { _ in }, onSubmit: submit)
            .id(target)
            .frame(minHeight: 44, idealHeight: 54, maxHeight: 76)
            .overlay(RoundedRectangle(cornerRadius: 5).stroke(.secondary.opacity(0.5)))
        Button(language.liveAction(action), action: submit)
            .buttonStyle(.borderedProminent)
            .disabled(control.needsReview(live) || LiveOperation(live, action: action, prompt: control[target]) == nil)
    }

    private func perform(_ operation: LiveOperation, api: APIClient, approval: PeerApproval? = nil) {
        Task { @MainActor in
            guard store.liveClient === api, let selected = store.selectedThread,
                  store.liveControl(for: selected) === control else { return }
            if let approval, control.session?.approvals?.contains(approval) != true { return }
            await control.perform(operation, via: api)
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

struct OriginalLivePanel: View {
    let store: AppStore
    let control: LiveControl
    let synced: [TurnItem]
    let language: UILanguage
    let onEscape: () -> Void
    @State private var confirmation: PeerConfirmation?

    private struct Watch: Equatable {
        let client: ObjectIdentifier?
        let revision: Int
    }

    private var ja: Bool { language.resolved() == .japanese }

    var body: some View {
        let api = store.liveClient
        VStack(alignment: .leading, spacing: 6) {
            header
            ScrollView {
                VStack(alignment: .leading, spacing: 6) {
                    notices
                    if let live = control.session {
                        if let problem = live.problem, !problem.isEmpty {
                            Text(language.liveProblem(problem)).foregroundStyle(.secondary)
                        }
                        if let api { approvals(live, api: api) }
                        ForEach(live.updates(after: synced), id: \.id) { turn in
                            if let prompt = turn.prompt, !prompt.isEmpty {
                                Text(verbatim: prompt).foregroundStyle(.secondary)
                            }
                            if let output = turn.output { Text(verbatim: output) }
                            if let error = turn.error { Text(verbatim: error).foregroundStyle(.red) }
                            if turn.truncated == true {
                                Text(ja ? "回答は途中で省略されています" : "Response truncated")
                                    .foregroundStyle(.orange)
                            }
                        }
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
            }
            .frame(minHeight: 40, idealHeight: 100, maxHeight: 155)
            if let live = control.session, let target = live.registration,
               live.online == true, let api {
                if live.promptAction != nil && control.needsReview(live) && !control.locked {
                    Text(ja ? "入力後にターンまたは実行設定が変わりました。最新の指示と権限を確認してください。" :
                            "The turn or execution settings changed. Review the latest prompt and permissions.")
                        .foregroundStyle(.orange)
                    Button(ja ? "現在のターンと設定で入力を使う" : "Use this text with the current turn and settings") {
                        control.useCurrentContext(live)
                    }
                }
                HStack {
                    if let action = live.promptAction {
                        editor(live, target: target, action: action, api: api)
                    }
                    if let stop = LiveOperation(live, action: .stop) {
                        Button(language.liveAction(.stop), role: .destructive) { perform(stop, api: api) }
                    }
                }
                .disabled(control.locked)
            }
        }
        .lineLimit(nil)
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
        .background(.quaternary.opacity(0.3))
        .peerConfirmation($confirmation, language: language)
        .task(id: control.journal.ref) { await store.refreshPeerTargets() }
        .onDisappear { confirmation = nil; control.detach() }
        .task(id: Watch(client: api.map(ObjectIdentifier.init), revision: control.revision)) {
            await control.observe(api)
        }
    }

    private var header: some View {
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
    private func approvals(_ live: LiveSession, api: APIClient) -> some View {
        ForEach(live.approvals ?? []) { approval in
            Divider()
            Text(verbatim: language.approvalTitle(approval.title)).bold()
            if let danger = approval.danger { PeerDangerLabel(danger: danger, language: language) }
            if let summary = approval.approvalSummary { Text(verbatim: language.approvalMessage(summary)) }
            if let reason = approval.approvalReason { Text(verbatim: language.approvalMessage(reason)) }
            if live.scope != "full" {
                Text(ja ? "回答には所有マシンでフル権限を付与してください。" :
                        "Grant Full access on the owner to answer this request.")
            }
            if let command = approval.command {
                Text(verbatim: command).font(.body.monospaced())
            }
            ForEach(approval.options) { option in
                let operation = LiveOperation(live, action: .answer, requestId: approval.requestId, optionId: option.id)
                Button {
                    guard let operation else { return }
                    let detail = """
                    \(operation.name) · \(operation.machineId) · \(operation.id)
                    deviceId \(operation.deviceId) · turnId \(operation.turnId)
                    requestId \(approval.requestId) · optionId \(option.optionId)
                    \(language.approvalTitle(approval.title))
                    \(approval.danger.map(language.approvalInsight) ?? "")
                    \(language.approvalMessage(approval.approvalSummary ?? ""))
                    \(language.approvalMessage(approval.approvalReason ?? ""))
                    \(approval.command ?? "")

                    \(UIString.peerOption.text(language)) · \(option.remoteLabel(language))
                    """
                    confirmation = PeerConfirmation(title: UIString.peerAnswer.text(language),
                                                    detail: detail, destructive: false) {
                        perform(operation, api: api, approval: approval)
                    }
                } label: {
                    Text(verbatim: option.remoteLabel(language)).multilineTextAlignment(.leading)
                        .fixedSize(horizontal: false, vertical: true)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .buttonStyle(.bordered)
                .disabled(control.locked || operation == nil)
            }
        }
    }

    @ViewBuilder
    private func editor(_ live: LiveSession, target: LiveRegistration, action: LiveOperation.Action,
                        api: APIClient) -> some View {
        let submit = {
            if !control.needsReview(live), let operation = LiveOperation(live, action: action, prompt: control[target]) {
                perform(operation, api: api)
            }
        }
        PromptEditor(text: Binding(get: { control[target] }, set: { control[target] = $0 }),
                     focusTrigger: 0, isEditable: !control.locked,
                     onRewindKey: { key in
                         guard key == .messages else { return false }
                         onEscape()
                         return true
                     }, onAttachments: nil,
                     onError: { _ in }, onSubmit: submit)
            .id(target)
            .frame(minHeight: 44, idealHeight: 54, maxHeight: 74)
            .overlay(RoundedRectangle(cornerRadius: 5).stroke(.secondary.opacity(0.5)))
        Button(language.liveAction(action), action: submit)
            .buttonStyle(.borderedProminent)
            .disabled(control.needsReview(live) || LiveOperation(live, action: action, prompt: control[target]) == nil)
    }

    private func perform(_ operation: LiveOperation, api: APIClient, approval: PeerApproval? = nil) {
        Task { @MainActor in
            guard store.liveClient === api, let selected = store.selectedThread,
                  store.liveControl(for: selected) === control else { return }
            if let approval, control.session?.approvals?.contains(approval) != true { return }
            await control.perform(operation, via: api)
        }
    }
}
