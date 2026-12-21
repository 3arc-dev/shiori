import Foundation
import SwiftUI
import ShioriShared

enum MobileStatusFormatter {
    static func formatResetAt(_ raw: String?, timeZone: TimeZone = .current, language: UILanguage = .stored()) -> String? {
        guard let raw, !raw.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        let format = language.resolved() == .japanese ? UIString.resetsAt.text(language) : "Resets at: %@"
        guard let date = parseISO8601(trimmed) else { return String(format: format, trimmed) }
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.timeZone = timeZone
        formatter.dateFormat = "M/d HH:mm"
        return String(format: format, formatter.string(from: date))
    }

    static func errorGuidance(for kind: ErrorKind, language: UILanguage = .stored()) -> String {
        let japanese = language.resolved() == .japanese
        return switch kind {
        case .usageLimit:
            japanese ? "利用上限に達しました。上限がリセットされてから再試行してください。"
                : "You've reached the usage limit. Try again after the limit resets."
        case .auth:
            japanese ? "認証に失敗しました。接続先でログイン状態を確認してください。"
                : "Authentication failed. Check your sign-in on the computer."
        case .providerError:
            japanese ? "プロバイダーがエラーを返しました。しばらくしてから再試行してください。"
                : "The provider returned an error. Try again later."
        case .network:
            japanese ? "ネットワークエラーが発生しました。接続を確認して再試行してください。"
                : "A network error occurred. Check your connection and try again."
        case .sandbox:
            japanese ? "権限の制限により実行できませんでした。接続先で権限設定を確認してください。"
                : "Permission restrictions blocked the run. Check the permission settings on your computer."
        case .canceled:
            japanese ? "実行をキャンセルしました。"
                : "The run was canceled."
        case .internal:
            japanese ? "内部エラーが発生しました。接続先でログを確認してください。"
                : "An internal error occurred. Check the logs on your computer."
        case .unknown:
            japanese ? "エラーが発生しました。"
                : "An error occurred."
        }
    }

    static func crashRecoverySummary(_ recovery: CrashRecoveryInfo, language: UILanguage = .stored()) -> (title: String, detail: String) {
        if recovery.isManualRequired, recovery.reason != "retry_limit" {
            return language.resolved() == .japanese
                ? ("クラッシュにより中断しました", "このセッションは接続先で再開できます。")
                : ("Interrupted by a crash", "You can resume this session on your computer.")
        }
        if language.resolved() == .japanese {
            let progress = "\(recovery.attempts)/\(recovery.maxAttempts)"
            if recovery.isManualRequired {
                return ("クラッシュにより中断しました", "自動復旧の上限に達しました（\(progress) 回）。接続先でターンを確認して再開してください。")
            }
            return ("クラッシュから復旧中", "中断したターンを確認しています（\(progress) 回目）。")
        }
        if recovery.isManualRequired {
            return (
                "Interrupted by a crash",
                "Automatic recovery reached its limit (\(recovery.attempts)/\(recovery.maxAttempts) attempts). Review and resume the turn on your computer."
            )
        }
        return (
            "Recovering from a crash",
            "Checking the interrupted turn (attempt \(recovery.attempts) of \(recovery.maxAttempts))."
        )
    }

    private static func parseISO8601(_ value: String) -> Date? {
        let withFractional = ISO8601DateFormatter()
        withFractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = withFractional.date(from: value) { return date }
        let basic = ISO8601DateFormatter()
        basic.formatOptions = [.withInternetDateTime]
        return basic.date(from: value)
    }
}

struct ThreadStatusBannerView: View {
    let thread: ThreadItem
    var latestTurn: MobileTurn?

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            if thread.displayStatus == .outcomeUnknown {
                bannerCard(
                    icon: thread.displayStatus.symbol, tint: .orange,
                    title: thread.displayStatus.label(.stored()),
                    subtitle: UIString.approvalOutcomeUnknown.text(.stored()), detail: nil
                )
            } else if let recovery = thread.crashRecovery {
                let summary = MobileStatusFormatter.crashRecoverySummary(recovery)
                bannerCard(
                    icon: SessionStatus.manualRecovery.symbol,
                    tint: .orange,
                    title: summary.title,
                    subtitle: summary.detail,
                    detail: recovery.localizedError(.stored())
                )
            }

            if thread.displayStatus == .run(.needsPermission) {
                bannerCard(
                    icon: thread.displayStatus.symbol,
                    tint: .orange,
                    title: ThreadStatus.needsPermission.label,
                    subtitle: UIString.permissionEnded.text(.stored()),
                    detail: thread.readOnly || thread.isArchived ? nil : UIString.permissionContinue.text(.stored())
                )
            }

            if thread.status == .error || thread.errorKind != nil {
                let kind = thread.errorKind ?? latestTurn?.errorKind ?? .unknown
                let resetAt = MobileStatusFormatter.formatResetAt(thread.errorResetAt ?? latestTurn?.errorResetAt)
                let guidance = MobileStatusFormatter.errorGuidance(for: kind)
                let rawError = nonEmpty(thread.error) ?? nonEmpty(latestTurn?.error)
                bannerCard(
                    icon: SessionStatus.run(.error).symbol,
                    tint: .red,
                    title: kind.label,
                    subtitle: resetAt ?? guidance,
                    detail: resetAt != nil ? [guidance, rawError].compactMap { $0 }.joined(separator: "\n") : rawError
                )
            }
        }
    }

    private func nonEmpty(_ value: String?) -> String? {
        guard let value, !value.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return nil }
        return value
    }

    private func bannerCard(icon: String, tint: Color, title: String, subtitle: String, detail: String?) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Image(systemName: icon)
                    .foregroundStyle(tint)
                Text(title)
                    .font(.subheadline.weight(.semibold))
            }
            Text(subtitle)
                .font(.footnote)
                .foregroundStyle(.secondary)
            if let detail, !detail.isEmpty {
                Text(detail)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(tint.opacity(0.1), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
    }
}

struct TurnErrorView: View {
    let turn: MobileTurn

    var body: some View {
        if turn.errorKind != nil || !(turn.error?.isEmpty ?? true) || !(turn.errorResetAt?.isEmpty ?? true) {
            let kind = turn.errorKind ?? .unknown
            let resetAt = MobileStatusFormatter.formatResetAt(turn.errorResetAt)
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Image(systemName: "exclamationmark.circle.fill")
                        .foregroundStyle(.red)
                        .font(.footnote)
                    Text(kind.label)
                        .font(.footnote.weight(.semibold))
                }
                if let resetAt {
                    Text(resetAt)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                if let error = turn.error, !error.isEmpty {
                    Text(error)
                        .font(.footnote)
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }
            }
            .padding(10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Color.red.opacity(0.08), in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
    }
}
