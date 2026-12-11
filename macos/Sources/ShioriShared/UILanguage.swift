import Foundation

public enum UILanguage: String, CaseIterable, Sendable {
    case system
    case english
    case japanese

    public static let defaultsKey = "uiLanguage"

    public static func stored(in defaults: UserDefaults = .standard) -> UILanguage {
        UILanguage(rawValue: defaults.string(forKey: defaultsKey) ?? "") ?? .system
    }

    public func save(in defaults: UserDefaults = .standard) {
        defaults.set(rawValue, forKey: Self.defaultsKey)
    }

    public func resolved(preferredLanguages: [String] = Locale.preferredLanguages) -> UILanguage {
        guard self == .system else { return self }
        for language in preferredLanguages {
            let code = language.lowercased().split(whereSeparator: { $0 == "-" || $0 == "_" }).first
            if code == "ja" { return .japanese }
            if code == "en" { return .english }
        }
        return .english
    }
}

public enum UIString: String, CaseIterable, Sendable {
    case language, system, english, japanese
    case settings, close, display, keyboard, notifications, iphoneConnection
    case permissionsApprovals, aiQuotas, providerCLIs, settingsCategories, textSize
    case shortcutPrefix, prefixKey, notifyApproval, notifyCompletion, notifyDraft
    case newDraft, thread, searchThreads, rename, stopRun, archive
    case runningThreads, quitConfirmation, quit, cancel
    case searchPlaceholder, enterSessionID, noMatchingSessions, untitled, searchSessions
    case message, removeAttachment, enlargeImage, pastedLines, pastedCharacter, pastedCharacters
    case newSession, createProject, previousSession, nextSession

    public func text(_ language: UILanguage, preferredLanguages: [String] = Locale.preferredLanguages) -> String {
        if language.resolved(preferredLanguages: preferredLanguages) == .japanese {
            return switch self {
            case .searchPlaceholder: "プロジェクト名、タイトル、または #ID"
            case .enterSessionID: "セッション ID を入力"
            case .noMatchingSessions: "一致するセッションはありません"
            case .untitled: "無題"
            case .searchSessions: "セッションを検索"
            case .message: "メッセージ"
            case .removeAttachment: "添付ファイルを削除"
            case .enlargeImage: "添付画像を拡大"
            case .pastedLines: "貼り付けたテキスト · %lld 行"
            case .pastedCharacter: "貼り付けたテキスト · %lld 文字"
            case .pastedCharacters: "貼り付けたテキスト · %lld 文字"
            case .newSession: "新しいセッション"
            case .createProject: "プロジェクトを作成"
            case .previousSession: "前のセッションへ"
            case .nextSession: "次のセッションへ"
            case .language: "言語"
            case .system: "システム設定に従う"
            case .english: "英語"
            case .japanese: "日本語"
            case .settings: "設定"
            case .close: "閉じる"
            case .display: "表示"
            case .keyboard: "キーボード"
            case .notifications: "通知"
            case .iphoneConnection: "iPhone 接続"
            case .permissionsApprovals: "権限と承認"
            case .aiQuotas: "AI 利用枠"
            case .providerCLIs: "プロバイダー CLI"
            case .settingsCategories: "設定カテゴリ"
            case .textSize: "文字サイズ"
            case .shortcutPrefix: "ショートカットのプレフィックス"
            case .prefixKey: "プレフィックスキー"
            case .notifyApproval: "承認が必要なときに通知"
            case .notifyCompletion: "タスクの完了または失敗を通知"
            case .notifyDraft: "新しい下書きを通知"
            case .newDraft: "新しい下書き"
            case .thread: "スレッド"
            case .searchThreads: "スレッドを検索"
            case .rename: "名前を変更…"
            case .stopRun: "実行を停止"
            case .archive: "アーカイブ"
            case .runningThreads: "実行中のスレッドがあります"
            case .quitConfirmation: "Shiori を終了すると、実行中のプロバイダーが停止します。終了しますか？"
            case .quit: "終了"
            case .cancel: "キャンセル"
            }
        } else {
            return switch self {
            case .searchPlaceholder: "Project name, title, or #ID"
            case .enterSessionID: "Enter a session ID"
            case .noMatchingSessions: "No matching sessions"
            case .untitled: "Untitled"
            case .searchSessions: "Search Sessions"
            case .message: "Message"
            case .removeAttachment: "Remove Attachment"
            case .enlargeImage: "Enlarge Attached Image"
            case .pastedLines: "Pasted text · %lld lines"
            case .pastedCharacter: "Pasted text · %lld character"
            case .pastedCharacters: "Pasted text · %lld characters"
            case .newSession: "New Session"
            case .createProject: "Create Project"
            case .previousSession: "Go to Previous Session"
            case .nextSession: "Go to Next Session"
            case .language: "Language"
            case .system: "System"
            case .english: "English"
            case .japanese: "Japanese"
            case .settings: "Settings"
            case .close: "Close"
            case .display: "Display"
            case .keyboard: "Keyboard"
            case .notifications: "Notifications"
            case .iphoneConnection: "iPhone Connection"
            case .permissionsApprovals: "Permissions & Approvals"
            case .aiQuotas: "AI Quotas"
            case .providerCLIs: "Provider CLIs"
            case .settingsCategories: "Settings Categories"
            case .textSize: "Text Size"
            case .shortcutPrefix: "Shortcut Prefix"
            case .prefixKey: "Prefix Key"
            case .notifyApproval: "Notify when approval is required"
            case .notifyCompletion: "Notify when tasks complete or fail"
            case .notifyDraft: "Notify about new drafts"
            case .newDraft: "New Draft"
            case .thread: "Thread"
            case .searchThreads: "Search Threads"
            case .rename: "Rename…"
            case .stopRun: "Stop Run"
            case .archive: "Archive"
            case .runningThreads: "Threads are still running"
            case .quitConfirmation: "Quitting Shiori stops the providers that are currently running. Quit now?"
            case .quit: "Quit"
            case .cancel: "Cancel"
            }
        }
    }
}
