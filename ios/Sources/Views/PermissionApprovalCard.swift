import SwiftUI
import ShioriShared

struct PermissionApprovalItem: Identifiable, Equatable, Sendable {
    enum OptionTone: Equatable, Sendable {
        case approve
        case reject
        case neutral
    }

    let turnID: String
    let requestID: String
    let title: String
    let appName: String?
    let bundleId: String?
    let serverName: String?
    let options: [PermissionOption]

    var id: String { "\(turnID):\(requestID)" }

    var metadataBadges: [String] {
        var badges: [String] = []
        if let appName {
            if let bundleId, bundleId != appName {
                badges.append("App: \(appName) (\(bundleId))")
            } else {
                badges.append("App: \(appName)")
            }
        } else if let bundleId {
            badges.append("App: \(bundleId)")
        }
        if let serverName {
            badges.append("MCP: \(serverName)")
        }
        return badges
    }

    func tone(for option: PermissionOption) -> OptionTone {
        if resolveApprovalOption(in: options)?.optionId == option.optionId {
            return .approve
        }
        if resolveRejectionOption(in: options)?.optionId == option.optionId {
            return .reject
        }
        let kind = (option.kind ?? "").lowercased()
        if kind.hasPrefix("allow") {
            return .approve
        }
        if kind.hasPrefix("reject") {
            return .reject
        }
        return .neutral
    }
}

enum PermissionApprovalState: Equatable, Sendable {
    case pending([PermissionApprovalItem], blockedReason: String?)
    case unavailable(String)

    static func resolve(
        detail: MobileThreadDetails,
        connection: AppStore.Connection
    ) -> PermissionApprovalState {
        if detail.thread.readOnly || detail.thread.isArchived {
            return .unavailable("This thread is read-only.")
        }
        if detail.thread.canAnswerPermission != true {
            if detail.thread.executionOwner == "cli" {
                return .unavailable("Answer this request on the computer running the CLI.")
            }
            return .unavailable("Answer this request on your computer.")
        }
        guard let turn = detail.turns.last else {
            return .unavailable("Could not load the approval request. Refresh to try again.")
        }
        let items = turn.events.compactMap { event -> PermissionApprovalItem? in
            guard event.type == "permission",
                  event.decision == nil,
                  event.autoApproved != true,
                  // A model-reason request is a decided audit, never a pending
                  // answer. Exclude it even when the flag itself is malformed.
                  (event.autoApprovedReason ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased() != "model",
                  let requestID = event.requestId, !requestID.isEmpty else {
                return nil
            }
            if event.masked == true {
                // Masked cards reveal nothing: fixed localized title, no
                // provider metadata, and denial choices only.
                return PermissionApprovalItem(
                    turnID: turn.id,
                    requestID: requestID,
                    title: maskedTitle(),
                    appName: nil,
                    bundleId: nil,
                    serverName: nil,
                    options: (event.options ?? []).filter { option in
                        let kind = (option.kind ?? "").lowercased()
                        return kind == "reject_once" || kind == "reject_always"
                    }
                )
            }
            // A validated safe command is the most concrete sanitized title;
            // otherwise keep the core-sanitized title.
            let title = validatedApprovalCommand(event.command)
                ?? normalized(event.title)
                ?? "Permission Request"
            return PermissionApprovalItem(
                turnID: turn.id,
                requestID: requestID,
                title: title,
                appName: normalized(event.appName),
                bundleId: normalized(event.bundleId),
                serverName: normalized(event.serverName),
                options: event.options ?? []
            )
        }
        guard !items.isEmpty else {
            return .unavailable("Could not load the approval request. Refresh to try again.")
        }
        let blockedReason: String? = switch connection {
        case .online: nil
        case .offline: "You're offline. Check your connection before answering."
        case .connecting: "Wait for the connection before answering."
        case .unauthorized: "Pair this device again before answering."
        case .unpaired: "Connect to your Mac before answering."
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

    private static func maskedTitle() -> String {
        UILanguage.stored().resolved() == .japanese ? "権限リクエスト（詳細は非表示）" : "Permission request (details hidden)"
    }
}

struct PermissionApprovalCard: View {
    let detail: MobileThreadDetails
    let connection: AppStore.Connection
    let busy: Bool
    let onAnswer: (PermissionApprovalItem, PermissionOption) async -> Void
    let onRefresh: () async -> Void

    @State private var answeringKey: String?

    private var state: PermissionApprovalState {
        PermissionApprovalState.resolve(detail: detail, connection: connection)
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
                if detail.thread.canAnswerPermission == true, !detail.thread.readOnly, !detail.thread.isArchived {
                    Button("Refresh") {
                        Task { await onRefresh() }
                    }
                    .buttonStyle(.bordered)
                    .frame(minWidth: 44, minHeight: 44)
                    .disabled(busy)
                }

            case .pending(let items, let blockedReason):
                header(count: items.count > 1 ? items.count : nil)
                if isAnswering {
                    HStack(spacing: 8) {
                        ProgressView()
                            .controlSize(.small)
                        Text("Sending response…")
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

    private func header(count: Int?) -> some View {
        HStack(spacing: 8) {
            Label("Awaiting Approval", systemImage: "hand.raised.fill")
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(.orange)
            if let count {
                Text("\(count) requests")
                    .font(.caption.weight(.semibold))
                    .padding(.horizontal, 8)
                    .padding(.vertical, 2)
                    .background(.orange.opacity(0.16), in: Capsule())
                    .foregroundStyle(.orange)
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
                Text("Request \(index) of \(total)")
                    .font(.caption.weight(.medium))
                    .foregroundStyle(.secondary)
            }

            if !item.metadataBadges.isEmpty {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(item.metadataBadges, id: \.self) { badge in
                        Text(badge)
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .textSelection(.enabled)
                    }
                }
            }

            ScrollView {
                Text(item.title)
                    .font(.headline)
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .frame(maxHeight: total == 1 ? 130 : 96)

            if item.options.isEmpty {
                Text("Review this request on your computer to see the available choices.")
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
    }

    @ViewBuilder
    private func optionButton(
        item: PermissionApprovalItem,
        option: PermissionOption,
        disabled: Bool
    ) -> some View {
        let key = "\(item.id):\(option.optionId)"
        let tone = item.tone(for: option)
        let role: ButtonRole? = tone == .reject ? .destructive : nil

        let button = Button(role: role) {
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
                Text(option.name)
                    .fontWeight(tone == .approve ? .semibold : .regular)
                    .multilineTextAlignment(.center)
            }
            .frame(maxWidth: .infinity, minHeight: 44)
        }
        .disabled(disabled)

        if tone == .approve {
            button.buttonStyle(.borderedProminent)
        } else {
            button.buttonStyle(.bordered)
        }
    }
}
