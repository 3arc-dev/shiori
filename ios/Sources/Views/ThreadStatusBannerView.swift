import Foundation
import SwiftUI
import ShioriShared

enum MobileStatusFormatter {
    static func formatResetAt(_ raw: String?, timeZone: TimeZone = .current) -> String? {
        guard let raw, !raw.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let date = parseISO8601(trimmed) else { return "Resets at: \(trimmed)" }
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.timeZone = timeZone
        formatter.dateFormat = "M/d HH:mm"
        return "Resets at: \(formatter.string(from: date))"
    }

    static func errorGuidance(for kind: ErrorKind) -> String {
        switch kind {
        case .usageLimit:
            "You've reached the usage limit. Try again after the limit resets."
        case .auth:
            "Authentication failed. Check your sign-in on the Mac."
        case .providerError:
            "The provider returned an error. Try again later."
        case .network:
            "A network error occurred. Check your connection and try again."
        case .sandbox:
            "Permission restrictions blocked the run. Check the permission settings on your Mac."
        case .canceled:
            "The run was canceled."
        case .internal:
            "An internal error occurred. Check the logs on your Mac."
        case .unknown:
            "An error occurred."
        }
    }

    static func crashRecoverySummary(_ recovery: CrashRecoveryInfo) -> (title: String, detail: String) {
        if recovery.isManualRequired {
            return (
                "Interrupted by a crash",
                "Automatic recovery reached its limit (\(recovery.attempts)/\(recovery.maxAttempts) attempts). Review and resume the turn on your Mac."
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
            if let recovery = thread.crashRecovery {
                let summary = MobileStatusFormatter.crashRecoverySummary(recovery)
                bannerCard(
                    icon: "arrow.trianglehead.2.counterclockwise.rotate.90",
                    tint: .orange,
                    title: summary.title,
                    subtitle: summary.detail,
                    detail: recovery.error
                )
            }

            if thread.status == .needsPermission {
                bannerCard(
                    icon: "hand.raised.fill",
                    tint: .orange,
                    title: ThreadStatus.needsPermission.label,
                    subtitle: "The run ended before permissions were approved. Check permission settings on your Mac.",
                    detail: nil
                )
            }

            if thread.status == .error || thread.errorKind != nil {
                let kind = thread.errorKind ?? latestTurn?.errorKind ?? .unknown
                let resetAt = MobileStatusFormatter.formatResetAt(thread.errorResetAt ?? latestTurn?.errorResetAt)
                let rawError = nonEmpty(thread.error) ?? nonEmpty(latestTurn?.error)
                bannerCard(
                    icon: "exclamationmark.octagon.fill",
                    tint: .red,
                    title: kind.label,
                    subtitle: resetAt ?? MobileStatusFormatter.errorGuidance(for: kind),
                    detail: resetAt != nil ? [MobileStatusFormatter.errorGuidance(for: kind), rawError].compactMap { $0 }.joined(separator: "\n") : rawError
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
