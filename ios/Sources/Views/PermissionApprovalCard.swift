import SwiftUI
import ShioriShared

struct PermissionApprovalItem: Identifiable, Equatable, Sendable {
    let turnID: String
    let requestID: String
    let title: String
    let appName: String?
    let bundleId: String?
    let serverName: String?
    let context: ApprovalContext?
    let approvalSummary: String?
    let approvalReason: String?
    let danger: ApprovalDanger?
    let options: [PermissionOption]

    var id: String { "\(turnID):\(requestID)" }

    func metadataBadges(_ language: UILanguage) -> [String] {
        let app = language.resolved() == .japanese ? "アプリ" : "App"
        var badges: [String] = []
        if let appName {
            if let bundleId, bundleId != appName {
                badges.append("\(app): \(appName) (\(bundleId))")
            } else {
                badges.append("\(app): \(appName)")
            }
        } else if let bundleId {
            badges.append("\(app): \(bundleId)")
        }
        if let serverName {
            badges.append("MCP: \(serverName)")
        }
        return badges
    }
}

enum PermissionApprovalState: Equatable, Sendable {
    case pending([PermissionApprovalItem], blockedReason: String?)
    case unavailable(String)

    static func resolve(
        detail: MobileThreadDetails,
        connection: AppStore.Connection,
        language: UILanguage = .stored()
    ) -> PermissionApprovalState {
        let japanese = language.resolved() == .japanese
        let loadFailure = japanese ? "承認リクエストを読み込めませんでした。更新して再試行してください。"
            : "Could not load the approval request. Refresh to try again."
        if detail.thread.readOnly || detail.thread.isArchived {
            return .unavailable(japanese ? "このセッションは読み取り専用です。" : "This session is read-only.")
        }
        if detail.thread.canAnswerPermission != true {
            return .unavailable(japanese
                ? "このiPhoneから回答するにはフル権限が必要です。接続先で shiori remote devices と shiori remote allowed-projects を確認してください。信頼できる端末に限り、必要に応じて shiori remote scope DEVICE_ID full で権限を変更し、プロジェクト制限がある場合は shiori remote allow-project PROJECT_ID on で許可してから更新してください。セッションのディレクトリに一致する登録済みプロジェクトがちょうど1件でなければ、接続先で回答してください。"
                : "Answering requires Full access. On the receiving computer, check shiori remote devices and shiori remote allowed-projects. For a trusted device only, use shiori remote scope DEVICE_ID full if needed. For project-limited access, run shiori remote allow-project PROJECT_ID on, then refresh. If the session directories do not match exactly one registered project, answer on the receiving computer.")
        }
        guard detail.thread.status == .waitingPermission, let turn = detail.turns.last,
              detail.thread.currentTurnId == nil || detail.thread.currentTurnId == turn.id else {
            return .unavailable(loadFailure)
        }
        let items = turn.events.compactMap { event -> PermissionApprovalItem? in
            guard let requestID = event.unansweredPermissionID else {
                return nil
            }
            let title = event.permissionMessage ?? UIString.sharedPermissionRequest.text(language)
            return PermissionApprovalItem(
                turnID: turn.id,
                requestID: requestID,
                title: language.approvalTitle(title),
                appName: normalized(event.appName),
                bundleId: normalized(event.bundleId),
                serverName: normalized(event.serverName),
                context: event.approvalContext,
                approvalSummary: normalized(event.approvalSummary),
                approvalReason: normalized(event.approvalReason),
                danger: event.danger,
                options: event.options ?? []
            )
        }
        guard !items.isEmpty else {
            return .unavailable(loadFailure)
        }
        let blockedReason: String? = switch connection {
        case .online: nil
        case .offline: japanese ? "オフラインです。接続を確認してから回答してください。" : "You're offline. Check your connection before answering."
        case .connecting: japanese ? "接続が完了してから回答してください。" : "Wait for the connection before answering."
        case .unauthorized: japanese ? "この端末を再度ペアリングしてから回答してください。" : "Pair this device again before answering."
        case .unpaired: japanese ? "コンピュータに接続してから回答してください。" : "Connect to your computer before answering."
        }
        return .pending(items, blockedReason: blockedReason)
    }

    private static func normalized(_ value: String?) -> String? {
        guard let trimmed = value?.trimmingCharacters(in: .whitespacesAndNewlines),
              !trimmed.isEmpty else {
            return nil
        }
        return trimmed
    }
}

struct PermissionApprovalCard: View {
    @AppStorage(UILanguage.defaultsKey) private var language = UILanguage.system
    let detail: MobileThreadDetails
    let connection: AppStore.Connection
    let busy: Bool
    let onAnswer: (PermissionApprovalItem, PermissionOption) async -> Void
    let onRefresh: () async -> Void

    @State private var answeringKey: String?

    private var japanese: Bool { language.resolved() == .japanese }

    private var state: PermissionApprovalState {
        PermissionApprovalState.resolve(detail: detail, connection: connection, language: language)
    }

    private var isAnswering: Bool {
        answeringKey != nil || busy
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            switch state {
            case .unavailable(let reason):
                header(count: nil)
                Text(reason)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
                if !detail.thread.readOnly, !detail.thread.isArchived {
                    Button(UIString.contentRefresh.text(language)) {
                        Task { await onRefresh() }
                    }
                    .buttonStyle(.bordered)
                    .frame(minWidth: 44, minHeight: 44)
                    .disabled(busy)
                }

            case .pending(let items, let blockedReason):
                header(count: items.count > 1 ? items.count : nil, warns: items.contains { $0.danger?.warns == true })
                if isAnswering {
                    HStack(spacing: 8) {
                        ProgressView()
                            .controlSize(.small)
                        Text(japanese ? "回答を送信中…" : "Sending response…")
                            .font(.footnote)
                            .foregroundStyle(.secondary)
                    }
                } else if let blockedReason {
                    Text(blockedReason)
                        .font(.footnote)
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }

                if items.count == 1, let item = items.first {
                    requestSection(item, index: nil, total: 1, disabled: isAnswering || blockedReason != nil)
                } else {
                    ScrollView {
                        VStack(alignment: .leading, spacing: 12) {
                            ForEach(Array(items.enumerated()), id: \.element.id) { index, item in
                                if index > 0 {
                                    Divider()
                                }
                                requestSection(
                                    item,
                                    index: index + 1,
                                    total: items.count,
                                    disabled: isAnswering || blockedReason != nil
                                )
                            }
                        }
                    }
                    .frame(maxHeight: 280)
                }
            }
        }
    }

    private func header(count: Int?, warns: Bool = false) -> some View {
        HStack(spacing: 8) {
            Label(UIString.statusAwaiting.text(language), systemImage: warns ? "exclamationmark.triangle.fill" : "hand.raised.fill")
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(warns ? Color.red : .orange)
            if let count {
                Text(japanese ? "\(count) 件" : "\(count) requests")
                    .font(.caption.weight(.semibold))
                    .padding(.horizontal, 8)
                    .padding(.vertical, 2)
                    .background((warns ? Color.red : .orange).opacity(0.16), in: Capsule())
                    .foregroundStyle(warns ? Color.red : .orange)
            }
            Spacer()
        }
    }

    @ViewBuilder
    private func requestSection(
        _ item: PermissionApprovalItem,
        index: Int?,
        total: Int,
        disabled: Bool
    ) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            if let index {
                Text(japanese ? "リクエスト \(index)/\(total)" : "Request \(index) of \(total)")
                    .font(.caption.weight(.medium))
                    .foregroundStyle(.secondary)
            }

            let badges = item.metadataBadges(language)
            if !badges.isEmpty {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(badges, id: \.self) { badge in
                        Text(badge)
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .textSelection(.enabled)
                    }
                }
            }

            if let danger = item.danger {
                if danger.warns {
                    Label(language.approvalInsight(danger), systemImage: "exclamationmark.triangle.fill")
                        .font(.subheadline.bold()).foregroundStyle(.red)
                } else {
                    Text(verbatim: language.approvalInsight(danger)).font(.subheadline)
                }
            }
            let details = item.context.map(language.approvalDetails) ?? []
            ScrollView {
                VStack(alignment: .leading, spacing: 8) {
                    Text(verbatim: item.title).font(.headline)
                    ForEach(details.indices, id: \.self) { index in
                        VStack(alignment: .leading, spacing: 2) {
                            Text(verbatim: details[index].label).font(.caption.bold()).foregroundStyle(.secondary)
                            Text(verbatim: details[index].value).font(.subheadline)
                        }
                    }
                    if let summary = item.approvalSummary {
                        Text(verbatim: language.approvalMessage(summary)).font(.subheadline.weight(.medium))
                    }
                    if let reason = item.approvalReason {
                        Text(verbatim: language.approvalMessage(reason)).font(.subheadline).foregroundStyle(.secondary)
                    }
                }
                .textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .frame(maxHeight: total == 1 ? 230 : 160)

            if item.options.isEmpty {
                Text(japanese ? "選択肢を確認するには、パソコンでこのリクエストを開いてください。" : "Review this request on your computer to see the available choices.")
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            } else {
                VStack(spacing: 8) {
                    ForEach(item.options) { option in
                        optionButton(item: item, option: option, disabled: disabled)
                    }
                }
            }
        }
        .padding(item.danger?.warns == true ? 8 : 0)
        .overlay {
            if item.danger?.warns == true {
                RoundedRectangle(cornerRadius: 9).strokeBorder(.red, lineWidth: 2)
            }
        }
    }

    @ViewBuilder
    private func optionButton(
        item: PermissionApprovalItem,
        option: PermissionOption,
        disabled: Bool
    ) -> some View {
        let key = "\(item.id):\(option.optionId)"
        Button {
            guard answeringKey == nil else { return }
            answeringKey = key
            Task {
                defer { answeringKey = nil }
                await onAnswer(item, option)
            }
        } label: {
            HStack(spacing: 8) {
                if answeringKey == key {
                    ProgressView()
                        .controlSize(.small)
                }
                Text(verbatim: option.remoteLabel(language, among: item.options))
                    .multilineTextAlignment(.center)
            }
            .frame(maxWidth: .infinity, minHeight: 44)
        }
        .buttonStyle(.bordered)
        .disabled(disabled)
    }
}
