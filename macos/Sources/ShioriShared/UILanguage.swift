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

    public func timestamp(_ value: Date, date: Date.FormatStyle.DateStyle, time: Date.FormatStyle.TimeStyle) -> String {
        guard resolved() == .japanese else { return value.formatted(date: date, time: time) }
        return value.formatted(Date.FormatStyle(date: date, time: time).locale(Locale(identifier: "ja_JP")))
    }

    public func approvalStep(_ code: String) -> String {
        let ja = resolved() == .japanese
        switch code {
        case "xctest": return ja ? "XCTest を実行" : "Run XCTest"
        case "test": return ja ? "テストを実行" : "Run tests"
        case "build": return ja ? "ビルド" : "Build"
        case "install": return ja ? "インストール" : "Install"
        case "gitStatus": return ja ? "Git の状態を確認" : "Check Git status"
        case "gitDiff": return ja ? "Git の差分を表示" : "Show Git diff"
        case "gitCommit": return ja ? "変更をコミット" : "Commit changes"
        case "gitPush": return ja ? "リモートに push" : "Push to the remote"
        case "pullRequest": return ja ? "PR を作成" : "Create a pull request"
        case "read": return ja ? "ファイルを読み込み" : "Read files"
        case "search": return ja ? "検索" : "Search"
        case "write": return ja ? "ファイルに書き込み" : "Write to a file"
        case "append": return ja ? "ファイルに追記" : "Append to a file"
        case "remove": return ja ? "削除" : "Delete"
        case "copy": return ja ? "コピー" : "Copy"
        case "move": return ja ? "移動" : "Move"
        case "network": return ja ? "ネットワーク通信" : "Access the network"
        case "subprocess": return ja ? "別のプロセスを起動" : "Start a subprocess"
        case "script": return ja ? "スクリプトを実行" : "Run a script"
        case "exitStatus": return ja ? "保存した終了コードを返す" : "Return the saved exit code"
        case "redirect": return ja ? "出力をファイルに保存" : "Save output to a file"
        case "partial": return ja ? "一部のみ解析" : "Only partially analyzed"
        default:
            if code.hasPrefix("tail:") {
                let count = code.dropFirst(5)
                return ja ? "末尾 \(count) 行を表示" : "Show the last \(count) lines"
            }
            if code.hasPrefix("run:") {
                let name = code.dropFirst(4)
                return ja ? "\(name) を実行" : "Run \(name)"
            }
            return code
        }
    }

    public func approvalDetails(_ context: ApprovalContext) -> [(label: String, value: String)] {
        let ja = resolved() == .japanese
        let steps = context.steps ?? []
        var details: [(String, String)] = []
        let primary = steps.first == "script" ? context.scriptSteps?.first : steps.first
        let purpose: String? = switch primary {
        case "xctest", "test": ja ? "テスト結果の確認" : "Check test results"
        case "build": ja ? "ビルドの確認" : "Verify the build"
        case "gitStatus", "gitDiff": ja ? "変更内容の確認" : "Review changes"
        case "pullRequest": ja ? "変更をレビューに提出" : "Submit changes for review"
        case "install": ja ? "依存関係の準備" : "Prepare dependencies"
        case "gitCommit": ja ? "変更の記録" : "Record changes"
        case "gitPush": ja ? "リモートへの変更の反映" : "Update the remote"
        default: nil
        }
        if let purpose { details.append((ja ? "目的" : "Purpose", purpose)) }
        if let why = context.justification, !why.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            details.append((ja ? "必要性（依頼元）" : "Why needed (provider)", why))
        }
        if !steps.isEmpty {
            details.append((ja ? "実行内容" : "Actions", steps.map(approvalStep).joined(separator: " → ")))
        }
        if let script = context.script, !script.isEmpty {
            details.append((ja ? "ローカルスクリプト" : "Local script", script))
            if let note = context.scriptNote, !note.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                details.append((ja ? "作者のコメント" : "Author’s comment", note))
            }
            let actions = context.scriptSteps ?? []
            let description = actions.isEmpty ? (ja ? "内容未確認" : "Contents unverified")
                : actions.map(approvalStep).joined(separator: " → ")
            details.append((ja ? "処理（静的解析）" : "Actions (static analysis)", description))
        }
        return details
    }

    public func approvalTitle(_ title: String) -> String {
        switch title {
        case "Sensitive operation", "Model decision": approvalMessage(title)
        default: title
        }
    }

    public func approvalHistoryLabel(_ code: String) -> String {
        switch code {
        case "rule": UIString.contentAllowlist.text(self)
        case "model": UIString.contentModelApproval.text(self)
        case "manual": UIString.approvalOutcomeManual.text(self)
        case "secret": UIString.approvalSecret.text(self)
        case "allowed": UIString.approvalReasonAllowed.text(self)
        case "denied": UIString.approvalDenied.text(self)
        case "pending": UIString.approvalPending.text(self)
        case "decision_recorded": UIString.approvalOutcomeRecorded.text(self)
        case "response_sent": UIString.approvalOutcomeSent.text(self)
        case "completed": UIString.approvalOutcomeCompleted.text(self)
        case "outcome_unknown": UIString.approvalOutcomeUnknown.text(self)
        default: code
        }
    }

    public func approvalInsight(_ danger: ApprovalDanger) -> String {
        resolved() == .japanese
            ? "危険度 \(danger.score)/100 · 判定時の閾値 \(danger.threshold)"
            : "Danger \(danger.score)/100 · Threshold \(danger.threshold)"
    }

    public func approvalRoute(_ route: String?) -> String {
        let ja = resolved() == .japanese
        switch route {
        case "local": return ja ? "ローカル判定（手動承認）" : "Local check (manual)"
        case "static": return ja ? "許可ルール" : "Allow rule"
        case "model": return ja ? "モデル判定" : "Model review"
        default: return ja ? "判定不可" : "Unavailable"
        }
    }

    // Stored events and previews contain English core messages alongside free-form model text.
    public func approvalMessage(_ message: String) -> String {
        guard resolved() == .japanese else { return message }
        switch message {
        case "redacted": return "非公開"
        case "Timeout must be a whole number between 1 and 30 seconds.":
            return "タイムアウトは1〜30秒の整数で入力してください。"
        case "The approval destination changed. Reopen settings and confirm the new destination.":
            return "自動承認の送信先が変更されました。設定を開き直して新しい送信先を確認してください。"
        case "Danger threshold must be a whole number between 0 and 100.":
            return "危険度の閾値は0〜100の整数で入力してください。"
        case "Danger was below the configured threshold.":
            return "危険度が設定した閾値を下回りました。"
        case "Danger was at or above the configured threshold.":
            return "危険度が設定した閾値以上でした。"
        case "Registering automatic execution requires manual approval.":
            return "自動実行の登録には手動承認が必要です。"
        case "The review request exceeded the 16 KiB HTTP body limit.":
            return "判定リクエストが HTTP 本文の上限（16 KiB）を超えました。"
        case "Matched an allow rule.": return "許可ルールに一致しました。"
        case "No applicable allow rule. Model review is disabled.":
            return "適用できる許可ルールがなく、モデル判定は無効です。"
        case "The review queue is full.": return "判定待ちの件数が上限に達しました。"
        case "The reviewer classified this as a read-only inspection.":
            return "モデルが読み取りのみの確認と判定しました。"
        case "The reviewer classified this as a routine test.":
            return "モデルが通常のテストと判定しました。"
        case "The reviewer classified this as a routine build.":
            return "モデルが通常のビルドと判定しました。"
        case "The reviewer classified this as a local commit.":
            return "モデルがローカルのコミットと判定しました。"
        case "The reviewer classified this as opening a pull request.":
            return "モデルが PR の作成と判定しました。"
        case "The reviewer approved a verified push to the current PR branch.":
            return "現在の PR ブランチへの push であることを確認し、モデルが許可しました。"
        case "The reviewer approved this operation at or above the confidence threshold.":
            return "モデルが許可と判定し、信頼度が設定した基準を満たしました。"
        case "Changing the working directory requires manual approval.":
            return "作業ディレクトリの変更には手動承認が必要です。"
        case "Sensitive operation":
            return "機密情報を含む可能性のある操作"
        case "A potential secret was detected. Manual approval is required.":
            return "秘密情報の可能性がある文字列を検出しました。手動承認が必要です。"
        case "Model decision":
            return "モデル判定"
        case "allowed":
            return "許可"
        case "manual":
            return "手動確認"
        case "excluded":
            return "除外条件に一致しました。"
        case "The Codex approval request contains unsupported metadata.":
            return "Codex の承認リクエストに未対応の項目または不正な値が含まれています。"
        case "The command targets an unverified Codex environment.":
            return "Codex の実行環境がローカルであることを確認できませんでした。"
        case "The command directory is outside the session's approved worktrees.":
            return "コマンドの作業ディレクトリが、このセッションで許可された worktree と一致しません。"
        case "Codex replaced a command while its approval was under review.":
            return "自動判定中に Codex がコマンドの承認リクエストを差し替えました。"
        case "This request cannot be safely associated with a single shell approval.":
            return "承認対象のシェルコマンドを1件に特定できないため、手動で確認してください。"
        case "The working directory or additional directories do not match a registered project.":
            return "作業ディレクトリまたは追加ディレクトリが登録済みのプロジェクトと一致しません。"
        case "This tool request requires manual review.":
            return "このツールの実行には手動承認が必要です。"
        case "Automatic model review only evaluates shell commands; this request requires manual approval.":
            return "モデルによる自動判定はシェルコマンドのみが対象です。このリクエストは手動で確認してください。"
        case "Commands running outside the sandbox require manual approval.":
            return "サンドボックス外で実行するコマンドには手動承認が必要です。"
        case "This shell approval request does not offer a single allow-once option for automatic review.":
            return "「今回のみ許可」に該当する選択肢を1つに特定できないため、自動判定できません。"
        case "This shell approval request has unsupported options or parameters for automatic review.":
            return "この承認リクエストには自動判定に対応していない選択肢や引数が含まれます。"
        case "The command or its working directory matches an exclusion.":
            return "コマンドまたは作業ディレクトリが除外条件に一致しました。"
        case "An exclusion requires manual approval.":
            return "除外対象には手動承認が必要です。"
        case "The command may reference confidential data.":
            return "機密情報を参照する可能性があります。"
        case "Not sent to the review provider.":
            return "判定用プロバイダには送信していません。"
        case "Dynamic arguments, redirection or unsupported shell syntax require manual review.":
            return "動的な引数、リダイレクト、または未対応のシェル構文を含むため、手動で確認してください。"
        case "Merges a pull request.":
            return "プルリクエストをマージします。"
        case "Merging requires manual approval.":
            return "マージには手動承認が必要です。"
        case "This operation may publish Git changes.":
            return "Git の変更をリモートに公開する可能性があります。"
        case "Only a single explicit push from the current branch to the same non-default branch on the registered origin is eligible.":
            return "自動承認の対象は、現在のブランチから登録済みの origin の同名ブランチへ、送信元と送信先を明示した単独の push のみです。デフォルトブランチは対象外です。"
        case "Could not verify an open PR by the signed-in GitHub user for this branch in the same repository.":
            return "同じリポジトリ内で、ログイン中の GitHub ユーザーがこのブランチから作成したオープン中の PR を確認できませんでした。"
        case "Only an explicit, same-name push to this session's new PR branch on origin can be approved automatically.":
            return "自動承認できるのは、このセッションで作成した PR 用ブランチから origin の同名ブランチへ送信元と送信先を明示した push のみです。"
        case "Privilege changes and nested execution need manual review.":
            return "権限の変更やコマンドの入れ子実行には手動確認が必要です。"
        case "Matched a static command rule.":
            return "固定のコマンドルールに一致しました。"
        case "No matching rule or enabled session reviewer.":
            return "一致するルールがなく、セッションによる自動判定も無効です。"
        case "The operation changed or the approval expired before it could be sent.":
            return "承認を送信する前に操作内容が変わったか、承認の期限が切れました。"
        case "The reviewer was unavailable.":
            return "自動判定を利用できませんでした。"
        case "Automatic approval settings could not be loaded or are invalid.":
            return "自動承認の設定を読み込めないか、設定に誤りがあります。"
        case "The configured review provider does not support tool-free automatic approval.":
            return "選択したプロバイダは、ツールを使わない自動判定に対応していません。"
        case "The configured review provider is disabled.":
            return "判定用プロバイダが無効です。"
        case "Automatic approval is incomplete: configure a review model and provider consent in Settings.":
            return "設定で判定モデルを選び、プロバイダへの送信に同意してください。"
        case "Automatic approval did not run for this request.":
            return "このリクエストでは自動承認を実行しませんでした。"
        case "Automatic approval did not run because this command has no verified rule or evidence for the configured HTTP reviewer.":
            return "このコマンドには HTTP 判定用の検証済みルールや検証記録がないため、自動承認を実行しませんでした。"
        case "The approval settings changed.":
            return "承認設定が変更されました。"
        case "The operation or review settings changed.":
            return "操作内容または判定設定が変更されました。"
        case "The review was cancelled or timed out.":
            return "判定がキャンセルされたか、時間切れになりました。"
        case "The approval review timed out before starting.":
            return "自動判定を開始する前に時間切れになりました。"
        case "The review could not start because approval settings could not be verified.":
            return "承認設定を確認できなかったため、自動判定を開始できませんでした。"
        case "The reviewer requested manual approval.":
            return "モデルが手動承認を求めました。"
        case "The model review timed out.":
            return "モデルの判定が時間切れになりました。"
        case "The review was cancelled or the settings changed.":
            return "判定がキャンセルされたか、設定が変更されました。"
        case "The review provider failed. Check sign-in, quota and model availability.":
            return "判定に失敗しました。ログイン状態、利用枠、モデルの利用可否を確認してください。"
        case "The model returned an invalid decision.":
            return "モデルの判定結果を読み取れませんでした。"
        case "Model confidence was below the configured threshold.":
            return "モデルの確信度が設定したしきい値を下回りました。"
        default:
            let prefix = "Automatic approval settings are invalid: "
            if message.hasPrefix(prefix) {
                return "自動承認の設定に誤りがあります（\(message.dropFirst(prefix.count))）。"
            }
            return message
        }
    }
}

public enum UIString: String, CaseIterable, Sendable {
    case language, system, english, japanese
    case approvalRules, approvalProjectRules, approvalRuleHelp, approvalRulesInfo, approvalHistory
    case approvalHistoryEmpty, approvalSuggestion, approvalAddPatterns
    case organizeRules, organizeInfo, organizeSetup, organizeFailure, organizeSame, organizeDiff, organizeRestore
    case approvalPreviewInfo, approvalMatchCounts, approvalLines, approvalSelect, approvalSelectUnmatched
    case approvalDeniedMatch, approvalMatch, approvalDenied, approvalPending
    case approvalSecret
    case judgeLimits, autoApproval, judgeSession, judgePrompt, judgeAppend, judgeConsented, judgeConfirm, judgeConfirmTitle, judgeTest, judgeTestInfo, judgeAllow, judgeAsk
    case judgeProject, judgeGlobalSettings, judgeEffectiveProject, judgeEnable, judgeEnabled, judgePreset, judgeBaseURL, judgeModel, judgeModelID, judgeTimeout, judgeDangerThreshold, judgeExclusions, judgeEffectiveDestination, judgeNoInheritedKey, judgeConsent, judgeTitle, judgeKeyConfigured, judgeKeyMissing, judgeNewKey, judgeReplaceKey, judgeClearKey, judgeKeyInfo, judgeCredential, judgeNotSet, judgeOverride, judgeSettingsError, judgeCustom
    case editorColors, loadPalette, invalidPalette
    case themeMovePanel, themeAutomatic, themeFixed, themeEditing
    case themeLight, themeDark, themeSearch, themeAppearance
    case themeAll, themeShow, themeFavorites, themeRecent
    case themeRemoveFavorite, themeAddFavorite
    case computers, peerReceive, peerTargets, peerAccess, peerPhone
    case peerLocal, peerIssue, peerIssueInfo, peerReplace, peerEnable, peerEnableInfo
    case peerHide, peerCodeInfo, peerURI, peerCopyURI, peerPending, peerNoPending
    case peerExpires, peerApprove, peerDeny, peerScope, peerExecute
    case peerFull, peerScopeInfo, peerChangeScope, peerExecution, peerExecutionInfo
    case peerInherit, peerInheritInfo, peerNoProjects, peerAdd, peerAddFromURI, peerDiscardDraft, peerAlias
    case peerDeviceName, peerPairHelp, peerPairFailed, peerWaiting, peerTarget
    case peerSelect, peerAtPair, peerCheck, peerMismatch, peerRemove
    case peerRemoveInfo, peerRun, peerProject, peerReadOnlyInfo, peerRunInherit
    case peerSessions, peerEmptySessions, peerResult, peerNoResult, peerProblem, peerShortened
    case peerUnknown, peerAnswer, peerAnswerInfo, peerSync, peerAuto
    case peerPull, peerSyncInfo, peerRepair, peerLast, peerNever
    case peerImported, peerBusy, peerEnableSync, peerTimeout, peerCancelInfo
    case peerRuns, peerSessionList, peerSyncTab, peerPickTarget, peerNoSync
    case peerOption, peerCheckInfo, peerCurrent, peerRecheck, peerSyncFailed
    case peerHandoff, peerSource, peerRecent, peerNext
    case peerReviewHandoff, peerAcceptHandoff, peerSendHandoff, peerSavedHandoffs
    case peerCheckHandoff, peerSnapshot, peerOmitted, peerHandoffHint
    case peerHandoffWarning, peerHandoffRecovery, peerEnableWrites, peerDisableWrites
    case peerWrites, peerWriterNote, peerPreviewStatus, peerMissingStatus
    case peerPendingStatus, peerAcceptedStatus, peerSentStatus, peerChangedStatus
    case peerDeletedStatus, peerNewPreview, peerLoadHandoffs, peerEmptyHandoffs
    case peerChild, peerCheckout, peerReady, peerOff
    case deliveryInfo, deliveryActive, deliveryIdle, deliveryNone, deliveryStats
    case peerSyncWait, peerCopyLimit
    case settings, close, display, keyboard, notifications, iphoneConnection
    case sessionProviders, visibleQuotas
    case permissionsApprovals, aiQuotas, providerCLIs, settingsCategories, fontFamily, textSize
    case shortcutPrefix, prefixKey, notifyApproval, notifyCompletion, notifyDraft
    case newDraft, thread, searchThreads, rename, stopRun, archive
    case runningThreads, quitConfirmation, quit, cancel
    case searchPlaceholder, enterSessionID, noMatchingSessions, untitled, searchSessions
    case message, removeAttachment, enlargeImage, pastedLines, pastedCharacter, pastedCharacters
    case focusSessionList, focusMessages
    case newSession, createProject, previousSession, nextSession, nextUnread

    case resolvedDaemon, resolvedCore, resolvedPath, checkingCLIs, reload, providerExecutables, providerPathsInfo
    case serverName, toolName, command
    case regularExpression
    case save, saved, unsaved, saving, settingsSaveFailed, approvalsInfo, loadingRules, loadingModes
    case defaultModes, defaultModesInfo, newAPIKey, delete, openCodeKey, quotaConfigured, quotaCredentials
    case pairInstructions, showPairQR, showNewQR, creatingQR, pairQRLabel, scanInstructions, pairing
    case pairingEnableInfo, loadingDevices, enablePhone, noPairedDevices, unnamedDevice, revoke, reloadDevices
    case pairedDevices, revokeInfo, remoteInfo, remotePermissions, sendNtfy, ntfyEndpoint, includeProject
    case iphoneNotifications, notifySettingsInfo, revokeQuestion, revokeDeviceInfo, lastConnectedPaired, pairedAt, qrDisplayError
    case qrExpired, pairingUnsupported, daemonConnectError, qrCreateError, preview, openDefault, showFinder
    case openBrowser, copyLink, fileNotFound, rendered, source, copied, copyText
    case closePreview, firstMB, imageUnreadable, previewUnsupported, fileUnreadable, previewFailed, previewLoading
    case peerCredentials, peerUID, invalidConfig, invalidDaemonConfig, daemonBoolean, uiSocketPair, socketCloexec
    case startCore, coreExited, legacyState, coreVersion, daemonStart, socketPathLong, createSocket
    case connectDaemon, specifiedBinary, binaryInDir, bundledBinary, socketClosed, coreDisconnected, invalidRequest
    case pendingRequest, duplicateSocket, invalidFrame, invalidResponse, socketWrite, connectionLost, socketRead

    case modeAsk, modeReads, modeSandbox, modeDefaultPi, modeDefaultClaude, modeDefaultCursor, modeDefaultAgy
    case modeDefaultCodex, modePlan, modeEdits, modeAuto, modeTurbo, modeReadOnly, modeWorkspace
    case modeFull, modeClaudePlan, modeDontAsk, modeBypass, modeCursorAsk, modeForce

    case encounteredError
    case tryRestarting
    case startingShiori
    case errorTitle
    case ok
    case cancelAction
    case deleteThread
    case unregister
    case switchProvider
    case deleteThreadInfo
    case unregisterInfo
    case switchProviderInfo
    case searchThreadsPlain
    case searchThreadsEllipsis
    case clearSearch
    case collapseAllProjects
    case expandAllProjects
    case noMatchingThreads
    case noThreadsYet
    case addProject
    case addProjectHelp
    case newDraftTitle
    case newDraftShortcut
    case hasUnreadThreads
    case expand
    case collapse
    case reorderPinnedProjects
    case unpin
    case pin
    case projectSettings
    case registerProject
    case openFinder
    case projectSettingsMenu
    case unregisterProjectMenu
    case registerProjectMenu
    case noThreads
    case showFewer
    case collapseArchive
    case expandArchive
    case pinned
    case reorderPinnedThreads
    case unread
    case waitingManualResume
    case interruptedShutdown
    case hasUnreadSubsessions
    case unresolvedHandoff
    case handedOffTo
    case handedOffFrom
    case renameEllipsis
    case openWorkingFinder
    case restoreArchive
    case deleteThreadEllipsis
    case resizePreview
    case previewWidth
    case openAction
    case dismissBanner
    case dismissNotification
    case checkStatus
    case dismissCoreWarning
    case retry
    case couldNotOpenThread
    case loadingThread
    case startConversationShiori
    case selectThread
    case chooseFolderInstruction
    case openConversationInstruction
    case status
    case showCoreStatus
    case aiQuotasTitle
    case showQuotas
    case settingsTitle
    case openSettings
    case shortcuts
    case showShortcuts
    case startConversation
    case sendFirstMessage
    case openDestination
    case openSource
    case loadEarlierTurns
    case previousPrompt
    case nextPrompt
    case retentionExpired
    case oneDayRemaining
    case remoteReadOnly
    case restore
    case fast
    case renameSessionHelp
    case renameSession
    case readOnly
    case handOff
    case handoffHelp
    case archiveTitle
    case threadActions
    case threadActionsHelp
    case resume
    case showSessions
    case sessionsManualResume
    case dismissThisNotification
    case resumeAll
    case resumeFailed
    case dismissResume
    case permissionEnded
    case permissionContinue
    case quickHandoff
    case quickHandoffHelp
    case warningSandbox
    case warningSandboxApproval
    case warningApproval
    case workingDirectory
    case chooseWorkingFolder
    case chooseWorkingFolderHelp
    case provider
    case chooseProvider
    case switchProviderHelp
    case reloadModels
    case reloadModelsHelp
    case reasoningEffort
    case reasoningEffortHelp
    case defaultValue
    case fastHelp
    case enterMessage
    case queueWithAction
    case queueFollowUp
    case enterFollowUp
    case attachImage
    case attachImageHelp
    case insertSkill
    case permissionMode
    case permissionNextMessage
    case permissionLocked
    case stop
    case stopFromCLI
    case stopShortcut
    case draftSaved
    case saveDraft, keepDraft
    case saveDraftHelp
    case sending
    case queue
    case send
    case queueSteerHelp
    case queueHelp
    case sendHelp
    case messageTooLarge
    case now
    case sendingPaused
    case sendNext
    case oneAttachment
    case applying
    case addToRun
    case interruptAndSend
    case applyWhileRunning
    case interruptAndApply
    case returnComposer
    case returnComposerHelp
    case removeQueue
    case removeQueueHelp
    case cannotAnswer
    case permissionAnswerConflict
    case working
    case thinking
    case expanded
    case collapsed
    case hideRunMessages
    case showRunMessages
    case reviewInstructions
    case openReview
    case reviewInstructionsNoURL
    case currentRunMessages
    case waitingMessages
    case thought
    case messageTitle
    case olderMessages
    case newerMessages
    case missingFromList
    case subsessionStartFailed
    case openSubsession
    case deleteThreadQuestion
    case unregisterQuestion
    case switchProviderQuestion
    case projectReorder
    case unpinNamed
    case pinNamed
    case newDraftIn
    case showMore
    case archiveCount
    case autoArchive, archiveKeep, archiveHours, archiveInfo, archiveLoadError
    case archiveRetention
    case subsessionsFor
    case oneSubsession
    case subsessionCount
    case copySessionMenu
    case archivePinnedQuestion
    case archivePinnedInfo
    case archiveDeletes
    case incomingDraft
    case coreNotice
    case daysRemaining
    case archivedWithExpiration
    case copySessionHelp
    case copySessionLabel
    case openFinderPath
    case moreDirectories
    case resumeOneFailed
    case resumeManyFailed
    case resumeAttempts
    case resetsAt
    case providerDisabled
    case insertSkillHelp
    case queuedCount
    case attachmentCount
    case historyUpdated
    case runningTool
    case waitingReview

    case errorUsage
    case errorAuth
    case errorProvider
    case errorNetwork
    case errorSandbox
    case errorCanceled
    case errorInternal
    case errorUnknown
    case effortLow
    case effortMedium
    case effortHigh
    case effortXHigh
    case effortMax
    case statusDraft
    case statusRunning
    case statusAtSync
    case statusIdle, statusCompleted, statusOutcomeUnknown
    case statusStopped
    case statusAwaiting
    case statusNeedsPermission
    case countRunning
    case oneThreadRunning
    case threadsRunning
    case oneAwaitingApproval
    case manyAwaitingApproval
    case approvalDeniedHelp
    case awaitingApprovalHelp
    case continuedIn
    case continuedFrom
    case andMore

    case minutesAgo, hoursAgo, daysAgo

    case storePollFailure
    case storeNotificationError
    case storeTaskFailed
    case storeTaskCompleted
    case storeDaemonMismatch
    case storeDaemonVersionMismatch
    case storeNotConnected
    case storeHandoffDestinationQuota
    case storeHandoffParentQuota
    case storeHandoffNoteFailed
    case storeHandoffDraftFailed
    case storeNewDraft
    case storeApprovalRequired
    case storeReviewThread
    case storeSaveDraftSessionOpen
    case storeInspectThread
    case storeSaveCurrentDraft
    case storeModelsFailed
    case storeConnectCore
    case storeEmptyResponse
    case storeQuotaFailed
    case storeConfirmDraft
    case storeSaveDraftError
    case storeCheckDraftSaved
    case storeUnsaved
    case storeDraftRevisionFailed
    case storeSentFetchFailed
    case storeSettingsSaveFailed
    case storeEnterSessionName
    case storeSaveDraftFailed
    case storeArchiveCanceled
    case storeSelect
    case storeDaemonLost
    case storeNotificationTitle
    case sharedAwaitingApproval
    case sharedLow
    case sharedMedium
    case sharedHigh
    case sharedHandoffStandard
    case sharedHandoffQuick
    case sharedHandoffAgy
    case sharedHandoffLimit
    case sharedWaitingCrit
    case sharedRunningTool
    case sharedCritStopped
    case sharedCritCommand
    case sharedCritFile
    case sharedPermissionRequest
    case sharedUsageFull
    case sharedUsage
    case sharedContinuedIn
    case sharedContinuedFrom
    case sharedMore
    case sharedChanged
    case sharedEditTarget
    case sharedFiles
    case sharedSearch
    case sharedRead
    case sharedTool
    case sharedAdded
    case sharedDeleted
    case sharedMoved
    case sharedCreateSummary
    case sharedEditSummary
    case sharedImageInvalid
    case sharedImageTooMany
    case sharedImageTooLarge
    case sharedUnavailable
    case sharedNewProjectError
    case sharedUpdatedProjectError
    case sharedRequestTooLarge
    case sharedInvalidRPC

    case sharedOneImage
    case sharedImages
    case sharedOneTextAttachment
    case sharedTextAttachments
    case sharedOneAttachment
    case sharedAttachments
    case sharedOneCommandSearch
    case sharedCommandSearches
    case sharedOneError
    case sharedErrors
    case sharedFilesMore

    case sharedXHigh
    case sharedMax

    case contentSubsessionResponse
    case contentSubsessionError
    case contentSubsessionStopped
    case contentResponseOmitted
    case contentShowFullMessage
    case contentCollapse
    case contentCopyInstruction
    case contentThinking
    case contentActivity
    case contentResponse
    case contentOneTool
    case contentCopied
    case rewindToHere, undoRewind
    case forkFromHere
    case forkLatestReply
    case noReplyToFork
    case forkLabel
    case forkDivider
    case forkSharing
    case childThreadsFor
    case childThreadCount
    case unreadChildThreads
    case contentCopyResponse
    case contentCopyFullResponse
    case contentRunError
    case contentFollowup
    case contentFileNotFound
    case contentFileUnreadable
    case contentPreview
    case contentImageUnreadable
    case contentShowFinder
    case contentOpen
    case contentFileOpenError
    case contentAllowlist
    case contentApprovedTurn
    case contentReadOnly
    case contentModelApproval
    case approvalOutcomeUnknown, approvalSendBlocked, approvalReview, approvalConfirmTitle, approvalConfirmMessage, approvalConfirmAction
    case approvalAuditModel, approvalAuditLatency, approvalAuditOutcome, approvalAuditCommand, approvalAuditTime, approvalAuditReason, approvalReasonAllowed
    case approvalOutcomeRecorded, approvalOutcomeSent, approvalOutcomeCompleted, approvalOutcomeManual, approvalOutcomeJudging, approvalOutcomeResolving
    case contentApprovalRequired
    case contentPermissionRequest
    case contentApprovalTimedOut
    case contentApprovalClosed
    case contentSendingResponse
    case contentUnanswered
    case contentCode
    case contentCopy
    case contentCopyCode
    case contentPlan
    case contentShowFewer
    case contentCommand
    case contentTarget
    case contentReplacement
    case contentContents
    case contentOutput
    case contentCopyOutput
    case contentRawData
    case contentInput
    case contentWorking
    case contentAwaitingApproval
    case contentNeedPermission
    case contentWaitingHelp
    case contentApprovalRequest
    case contentDismissPopup
    case contentCurrentlyOpen
    case contentOpenSession
    case contentApprove, allowThisTurn, allowAlways
    case contentDeny
    case contentAddAllowlist
    case contentClose
    case contentFullApproval
    case contentCommandsAllow
    case contentExactMatches
    case contentAdded
    case contentCancel
    case contentAdding
    case contentAdd
    case contentCoreStatus
    case contentRefresh
    case contentStateDirectory
    case contentMachineID
    case contentVersion
    case contentThreads
    case contentRunningThreads
    case contentConfigured
    case contentNotConfigured
    case contentHeld
    case contentNotHeld
    case contentCoreStatusHelp
    case contentCoreStatusError
    case quotaLow, quotaExhausted, quotaStale, quotaUnknown, quotaPaused
    case contentSelectedModel
    case contentQuotaHelp
    case contentRefreshing
    case contentAIQuotas
    case contentRefreshFailed
    case contentNoQuotaHistory
    case contentAIQuotasAccessibility
    case contentQuotaLoadError
    case contentIneligible
    case contentNoQuota
    case contentRemainingQuota
    case contentWeekly
    case contentMonthly
    case contentUnknownWindow
    case contentElapsed
    case contentAddProject
    case contentProjectSettings
    case contentProjectName
    case contentWorkingDirectory
    case contentChoose
    case contentAdditionalDirs
    case contentNone
    case contentRemoveDir
    case contentChooseAdditional
    case contentUnregisterProject
    case contentSave
    case contentUnregisterQuestion
    case contentUnregister
    case contentThreadsRemain
    case contentRenameSession
    case contentSessionName
    case contentLoadingModels
    case contentNoModels
    case contentModel
    case contentChooseModel
    case contentFilterModels
    case contentClearFilter
    case contentNoMatchingModels
    case contentRecentModels
    case contentAllModels
    case contentHandoffStandardHelp
    case contentQuickHandoff
    case contentContinueProvider
    case contentStop
    case contentStopHandoffHelp
    case contentPreparingHandoff
    case contentMode
    case contentHandoffMode
    case contentProvider
    case contentRecentTurns
    case contentEffort
    case contentDestinationModel
    case contentMemoModel
    case contentNextInstructionOptional
    case contentNextInstruction
    case contentBlankReuse
    case contentBlankContinue
    case contentDiscard
    case contentDiscardHandoff
    case contentStartQuick
    case contentContinue
    case contentProject
    case contentActivitySummary
    case contentTools
    case contentResetsAt
    case contentAutoApproved
    case contentAnswered
    case contentShowMore
    case contentShowMoreFiles
    case contentFileChanges
    case contentFilesChanged
    case contentFilesSelected
    case contentRunningCount
    case contentThreadsRunning
    case contentThreadsApproval
    case contentOneRunning
    case contentOneApproval
    case contentCoreThreads
    case contentCoreLog
    case contentQuotaExhausted
    case contentQuotaRemains
    case contentQuotaLeft
    case contentQuotaUpdated
    case contentQuotaRowLeft
    case contentResetsDate
    case contentResets
    case contentWindowRemains
    case contentModelLabel
    case contentQuickModeHelp
    case contentQuickCreate
    case contentHandoffCreate
    case contentWritingHandoff
    case toolPending, toolFailed
    case contentFailedTools
    case contentAndMore

    case tailLastSeen
    case tailBotChecked
    case tailStaleBotChecked
    case tailInDaysHours
    case tailInDays
    case tailInHoursMinutes
    case tailInHours
    case tailInMinutes
    case tailCharactersLimit
    case tailCharacters

    public func text(_ language: UILanguage, preferredLanguages: [String] = Locale.preferredLanguages) -> String {
        if language.resolved(preferredLanguages: preferredLanguages) == .japanese {
            return switch self {
            case .autoApproval: "自動承認"
            case .approvalRules: "全体の許可（1 行に 1 正規表現）"
            case .approvalProjectRules: "このプロジェクトの追加許可（1 行に 1 正規表現）"
            case .approvalRuleHelp: "ルールの書き方と例"
            case .approvalRulesInfo: "許可ルールは1行ずつ、種別（shell / mcp / tool）と半角スペースに続けて正規表現（Go RE2）を入力。シェル引数の引用符と区切りの空白を統一して照合します。全操作の全文一致で許可し、除外を優先します。"
            case .approvalHistory: "最近の承認履歴（全セッション）"
            case .approvalHistoryEmpty: "承認履歴はない。"
            case .approvalSuggestion: "許可ルールの候補（編集可）"
            case .approvalAddPatterns: "許可欄に追加"
            case .organizeRules: "AIで整理"
            case .organizeInfo: "全セッションから選んだ対象のシェル候補（パスを含む）を %@ に送信します。git add はファイルの組み合わせや順序も変えられるため、追加前に差分を確認してください。"
            case .organizeSetup: "AIで整理するには、セッションの判定モデルを有効にし、送信先に同意して保存してください。"
            case .organizeFailure: "整理に失敗したか、過去の拒否操作に新しく一致したため、候補を変更しませんでした。"
            case .organizeSame: "まとめられる候補はありませんでした。"
            case .organizeDiff: "変更を確認（%d 件 → %d 件）"
            case .organizeRestore: "整理前の候補に戻す"
            case .approvalPreviewInfo: "全体の許可、選択したプロジェクトの追加許可、編集中の候補を履歴と照合。除外条件は含まない。"
            case .approvalMatchCounts: "一致 %d 件（うち過去に拒否 %d 件）"
            case .approvalLines: "適用行 %@"
            case .approvalSelect: "候補を編集"
            case .approvalSelectUnmatched: "ルールに未一致の手動許可 %d 件から候補を作成"
            case .approvalDeniedMatch: "一致・過去に拒否"
            case .approvalMatch: "一致"
            case .approvalDenied: "拒否"
            case .approvalPending: "承認待ち"
            case .approvalSecret: "秘密情報の検出"
            case .judgeLimits: "詳細設定"
            case .judgeSession: "セッションのプロバイダ"
            case .judgePrompt: "追加プロンプト"
            case .judgeAppend: "全体のプロンプトに追記"
            case .judgeConsented: "送信に同意済み"
            case .judgeConfirm: "送信に同意"
            case .judgeConfirmTitle: "判定用のデータを送信する？"
            case .judgeTest: "判定テスト"
            case .judgeTestInfo: "保存前の設定で判定する。入力したコマンドは実行しない。"
            case .judgeAllow: "自動承認"
            case .judgeAsk: "手動承認が必要"
            case .judgeProject: "プロジェクト"
            case .judgeGlobalSettings: "全体設定"
            case .judgeEffectiveProject: "選択中のプロジェクトの実効設定"
            case .judgeEnable: "モデルによる承認を有効化"
            case .judgeEnabled: "有効"
            case .judgePreset: "送信先プリセット"
            case .judgeBaseURL: "ベース URL"
            case .judgeModel: "モデル"
            case .judgeModelID: "モデル ID"
            case .judgeTimeout: "タイムアウト（秒）"
            case .judgeDangerThreshold: "自動承認の閾値"
            case .judgeExclusions: "除外正規表現（1 行に 1 件）"
            case .judgeEffectiveDestination: "実効送信先"
            case .judgeNoInheritedKey: "この送信先には全体設定のキーは引き継がれない。"
            case .judgeConsent: "対象のコマンド、MCP・CLI ツールの名前と引数、追加プロンプトを以下の送信先に送ります。モデルの判定に応じて、確認なしで実行を許可します。"
            case .judgeTitle: "モデルによる承認"
            case .judgeKeyConfigured: "全体設定のキーは設定済み"
            case .judgeKeyMissing: "全体設定のキーは未設定"
            case .judgeNewKey: "新しいキー"
            case .judgeReplaceKey: "キーを置き換える"
            case .judgeClearKey: "キーを消去"
            case .judgeKeyInfo: "キーは保存済みの全体送信先にのみ適用される。送信先の変更は先に保存する。消去後はプリセットの代替認証が使われる場合がある。"
            case .judgeCredential: "全体の認証情報"
            case .judgeNotSet: "未設定"
            case .judgeOverride: "上書き"
            case .judgeSettingsError: "判定設定が不正。修正してから編集する。"
            case .judgeCustom: "カスタム"
            case .tailLastSeen: "最終確認 %@"
            case .tailBotChecked: "Bot が確認 %@"
            case .tailStaleBotChecked: "情報が古い · Bot が確認 %@"
            case .tailInDaysHours: "%lld日%lld時間後"
            case .tailInDays: "%lld日後"
            case .tailInHoursMinutes: "%lld時間%lld分後"
            case .tailInHours: "%lld時間後"
            case .tailInMinutes: "%lld分後"
            case .tailCharactersLimit: "%lld / %lld 文字（先頭の %lld 文字のみ保存されます）"
            case .tailCharacters: "%lld / %lld 文字"
            case .contentSubsessionResponse: "サブセッションの応答"
            case .contentSubsessionError: "サブセッションのエラー"
            case .contentSubsessionStopped: "サブセッション停止"
            case .contentResponseOmitted: "応答の一部が省略された。"
            case .contentShowFullMessage: "メッセージ全体を表示"
            case .contentCollapse: "折りたたむ"
            case .contentCopyInstruction: "指示をコピー"
            case .contentThinking: "思考中"
            case .contentActivity: "アクティビティ"
            case .contentResponse: "応答"
            case .contentOneTool: "ツール1件"
            case .contentCopied: "コピー済み"
            case .rewindToHere: "ここまで巻き戻す"
            case .undoRewind: "巻き戻しを取り消す"
            case .forkFromHere: "ここから分岐"
            case .forkLatestReply: "最新の回答から分岐"
            case .noReplyToFork: "分岐できる完了済みの回答がありません。"
            case .forkLabel: "分岐"
            case .forkDivider: "ここで分岐"
            case .forkSharing: "送信すると、分岐線までの会話を %@ と共有します。長い履歴はローカルファイルから参照される場合があります。作業ファイルは両方のセッションで共通です。"
            case .childThreadsFor: "%@ · %@ のサブセッション"
            case .childThreadCount: "サブセッション %lld 件"
            case .unreadChildThreads: "未読のサブセッションがあります"
            case .contentCopyResponse: "応答をコピー"
            case .contentCopyFullResponse: "応答全体をクリップボードにコピー"
            case .contentRunError: "実行中にエラーが発生した"
            case .contentFollowup: "追加の指示"
            case .contentFileNotFound: "ファイルが見つからない"
            case .contentFileUnreadable: "ファイルを読み取れない"
            case .contentPreview: "プレビュー"
            case .contentImageUnreadable: "画像を読み取れない"
            case .contentShowFinder: "Finderで表示"
            case .contentOpen: "開く"
            case .contentFileOpenError: "ファイルを開けない"
            case .contentAllowlist: "許可リスト"
            case .contentApprovedTurn: "このターンでは承認済み"
            case .contentModelApproval: "モデル判定"
            case .approvalOutcomeUnknown: "承認した操作の結果が不明です。実際の結果を確認してから個別に解決してください。"
            case .approvalSendBlocked: "承認した操作の結果が不明なため、送信できません。画面上部の「結果を確認」を開き、実際の結果を確認した操作ごとに「確認して解決」を選んでから、もう一度送信してください。"
            case .approvalReview: "結果を確認"
            case .approvalConfirmTitle: "操作の結果を確認しましたか？"
            case .approvalConfirmMessage: "実際の操作結果を確認した場合のみ、この要求を解決してください。セッションは自動再開しません。"
            case .approvalConfirmAction: "確認して解決"
            case .approvalAuditModel: "モデル"
            case .approvalAuditLatency: "所要時間"
            case .approvalAuditOutcome: "状態"
            case .approvalAuditCommand: "コマンド"
            case .approvalAuditTime: "時刻"
            case .approvalAuditReason: "理由"
            case .approvalReasonAllowed: "許可"
            case .approvalOutcomeRecorded: "判定を記録"
            case .approvalOutcomeSent: "応答を送信"
            case .approvalOutcomeCompleted: "完了"
            case .approvalOutcomeManual: "手動確認"
            case .approvalOutcomeJudging: "判定中"
            case .approvalOutcomeResolving: "応答処理中"
            case .contentReadOnly: "読み取り専用"
            case .contentApprovalRequired: "承認が必要"
            case .contentPermissionRequest: "権限リクエスト"
            case .contentApprovalTimedOut: "承認がタイムアウトした"
            case .contentApprovalClosed: "承認リクエストは終了した"
            case .contentSendingResponse: "応答を送信中…"
            case .contentUnanswered: "未回答"
            case .contentCode: "コード"
            case .contentCopy: "コピー"
            case .contentCopyCode: "コードをクリップボードにコピー"
            case .contentPlan: "計画"
            case .contentShowFewer: "折りたたむ"
            case .contentCommand: "コマンド"
            case .contentTarget: "対象"
            case .contentReplacement: "置換後"
            case .contentContents: "内容"
            case .contentOutput: "出力"
            case .contentCopyOutput: "出力をコピー"
            case .contentRawData: "生データ"
            case .contentInput: "入力"
            case .contentWorking: "実行中"
            case .contentAwaitingApproval: "承認待ち"
            case .contentNeedPermission: "必要な権限が許可されなかったため実行が終了した"
            case .contentWaitingHelp: "このセッションは承認待ち。選択して応答する。"
            case .contentApprovalRequest: "承認リクエスト"
            case .contentDismissPopup: "このポップアップを閉じる"
            case .contentCurrentlyOpen: "現在開いているセッション"
            case .contentOpenSession: "このセッションを開く"
            case .contentApprove: "今回のみ許可"
            case .allowThisTurn: "このターンのみ許可"
            case .allowAlways: "常に許可"
            case .contentDeny: "今回のみ拒否"
            case .contentAddAllowlist: "許可リストに追加"
            case .contentClose: "閉じる"
            case .contentFullApproval: "承認リクエスト全文"
            case .contentCommandsAllow: "許可するコマンド"
            case .contentExactMatches: "引数の引用符と区切りの空白を統一した後に完全一致するコマンドは、次のターンからこのマシン上のすべてのプロジェクトで許可される。置換やリダイレクトを含むコマンドには引き続き個別の承認が必要。"
            case .contentAdded: "追加済み"
            case .contentCancel: "キャンセル"
            case .contentAdding: "追加中…"
            case .contentAdd: "追加"
            case .contentCoreStatus: "Coreの状態"
            case .contentRefresh: "更新"
            case .contentStateDirectory: "状態ディレクトリ"
            case .contentMachineID: "マシンID"
            case .contentVersion: "バージョン"
            case .contentThreads: "セッション"
            case .contentRunningThreads: "実行中のセッション"
            case .contentConfigured: "設定済み"
            case .contentNotConfigured: "未設定"
            case .contentHeld: "保持中"
            case .contentNotHeld: "未保持"
            case .contentCoreStatusHelp: "GUIとCLIで表示されるセッションが異なる場合は、shiori statusを実行し、その状態ディレクトリを上記と比較する。"
            case .contentCoreStatusError: "Coreの状態を取得できない"
            case .quotaLow: "残りわずか"
            case .quotaExhausted: "残量なし"
            case .quotaStale: "情報が古い"
            case .quotaUnknown: "残量不明"
            case .quotaPaused: "選択中のモデルの利用枠を使い切ったため、送信とキュー処理を一時停止中。"
            case .contentSelectedModel: "選択中のモデル"
            case .contentQuotaHelp: "詳細を表示してクォータを更新"
            case .contentRefreshing: "更新中…"
            case .contentAIQuotas: "AIクォータ"
            case .contentRefreshFailed: "更新に失敗した。最後に取得した値を表示中。"
            case .contentNoQuotaHistory: "クォータ履歴はまだない"
            case .contentAIQuotasAccessibility: "AIクォータ"
            case .contentQuotaLoadError: "クォータデータを読み込めなかった"
            case .contentIneligible: "対象外"
            case .contentNoQuota: "クォータなし"
            case .contentRemainingQuota: "残りのクォータ"
            case .contentWeekly: "週単位"
            case .contentMonthly: "月単位"
            case .contentUnknownWindow: "不明な期間"
            case .contentElapsed: "経過済み"
            case .contentAddProject: "プロジェクトを追加"
            case .contentProjectSettings: "プロジェクト設定"
            case .contentProjectName: "プロジェクト名"
            case .contentWorkingDirectory: "作業ディレクトリ"
            case .contentChoose: "選択…"
            case .contentAdditionalDirs: "追加ディレクトリ（--add-dirでCodex、Antigravity、Claude、Grok Buildに渡される）"
            case .contentNone: "なし"
            case .contentRemoveDir: "追加ディレクトリから削除"
            case .contentChooseAdditional: "追加ディレクトリを選択…"
            case .contentUnregisterProject: "プロジェクトの登録解除"
            case .contentSave: "保存"
            case .contentUnregisterQuestion: "このプロジェクトの登録を解除する？"
            case .contentUnregister: "登録解除"
            case .contentThreadsRemain: "セッションとローカルファイルは引き続き利用できる。"
            case .contentRenameSession: "セッション名を変更"
            case .contentSessionName: "セッション名"
            case .contentLoadingModels: "モデルを読み込み中…"
            case .contentNoModels: "モデルなし"
            case .contentModel: "モデル"
            case .contentChooseModel: "モデルを選択"
            case .contentFilterModels: "モデルを絞り込み…"
            case .contentClearFilter: "絞り込みを解除"
            case .contentNoMatchingModels: "一致するモデルがない"
            case .contentRecentModels: "最近使ったモデル"
            case .contentAllModels: "すべてのモデル"
            case .contentHandoffStandardHelp: "親セッションにターンを追加し、現在のプロバイダーに引き継ぎメモを作成させる。"
            case .contentQuickHandoff: "クイック引き継ぎ"
            case .contentContinueProvider: "別のプロバイダーで続行"
            case .contentStop: "停止"
            case .contentStopHandoffHelp: "メモの作成を停止する。引き継ぎを再実行するとメモなしで続行できる。"
            case .contentPreparingHandoff: "引き継ぎを準備して送信中…"
            case .contentMode: "モード"
            case .contentHandoffMode: "引き継ぎモード"
            case .contentProvider: "プロバイダー"
            case .contentRecentTurns: "含める最近のターン数"
            case .contentEffort: "推論強度"
            case .contentDestinationModel: "引き継ぎ先モデル"
            case .contentMemoModel: "引き継ぎメモを作成するモデル"
            case .contentNextInstructionOptional: "次の指示（任意）"
            case .contentNextInstruction: "次の指示"
            case .contentBlankReuse: "空欄の場合、最後の未完了ターンのリクエストを再利用する。"
            case .contentBlankContinue: "空欄の場合、最近の会話を引き継ぐ。"
            case .contentDiscard: "破棄"
            case .contentDiscardHandoff: "進行中の引き継ぎを破棄"
            case .contentStartQuick: "クイック引き継ぎを開始"
            case .contentContinue: "続行"
            case .contentProject: "プロジェクト"
            case .contentActivitySummary: "アクティビティ · %@"
            case .contentTools: "ツール%lld件"
            case .contentResetsAt: "%@にリセット"
            case .contentAutoApproved: "自動承認（%@）: %@"
            case .contentAnswered: "回答済み · %@"
            case .contentShowMore: "さらに%lld件表示"
            case .contentShowMoreFiles: "さらに%lld件表示"
            case .contentFileChanges: "変更または編集対象のファイル%lld件"
            case .contentFilesChanged: "変更されたファイル%lld件"
            case .contentFilesSelected: "編集対象のファイル%lld件"
            case .contentRunningCount: "実行中%lld件"
            case .contentThreadsRunning: "%lld件のセッションを実行中"
            case .contentThreadsApproval: "%lld件のセッションが承認待ち。応答するにはセッションを開く。"
            case .contentOneRunning: "1件のセッションを実行中"
            case .contentOneApproval: "1件のセッションが承認待ち。開いて応答する。"
            case .contentCoreThreads: "このマシン %lld / 他のマシン %lld / アーカイブ済み %lld"
            case .contentCoreLog: "Coreログ（直近%lld行）"
            case .contentQuotaExhausted: "%@のクォータを使い切ったため実行できない。"
            case .contentQuotaRemains: "残りわずか · 残り%@（%@のクォータ）。"
            case .contentQuotaLeft: "残り%@"
            case .contentQuotaUpdated: "更新日時: %@"
            case .contentQuotaRowLeft: "残り%@"
            case .contentResetsDate: "%@にリセット（%@）"
            case .contentResets: "%@にリセット"
            case .contentWindowRemains: "期間の残り%@"
            case .contentModelLabel: "モデル: %@"
            case .contentQuickModeHelp: "引き継ぎメモを依頼せず、直近%lldターンを新しいプロバイダーに渡す。"
            case .contentQuickCreate: "直近最大%lldターンを「%@」から自動送信する新しいセッションを作成する。"
            case .contentHandoffCreate: "「%@」のコンテキストを含む新しいセッションを作成し、最初のメッセージを自動送信する。"
            case .contentWritingHandoff: "親セッションで引き継ぎメモを作成中…（%@）"
            case .toolPending: "待機中"
            case .toolFailed: "失敗"
            case .contentFailedTools: "失敗（%lld）: %@%@"
            case .contentAndMore: " ほか%lld件"
            case .sharedXHigh: "非常に高い"
            case .sharedMax: "最大"
            case .sharedOneImage: "画像 1 件"
            case .sharedImages: "画像 %lld 件"
            case .sharedOneTextAttachment: "テキスト添付 1 件"
            case .sharedTextAttachments: "テキスト添付 %lld 件"
            case .sharedOneAttachment: "添付ファイル 1 件"
            case .sharedAttachments: "添付ファイル %lld 件"
            case .sharedOneCommandSearch: "コマンドまたは検索 1 件"
            case .sharedCommandSearches: "コマンドまたは検索 %lld 件"
            case .sharedOneError: "エラー 1 件"
            case .sharedErrors: "エラー %lld 件"
            case .sharedFilesMore: "%@、他 %lld 件"
            case .storePollFailure: "core への接続に %lld 回連続で失敗しました。表示されている情報が古い可能性があります。"
            case .storeNotificationError: "エラー: %@ (%@)"
            case .storeTaskFailed: "タスクが失敗しました (%@)"
            case .storeTaskCompleted: "タスクが完了しました (%@)"
            case .storeDaemonMismatch: "daemon の状態ディレクトリまたは機能が一致しません。詳細は shiori daemon status を実行して確認してください。"
            case .storeDaemonVersionMismatch: "daemon (%@) と同梱の core (%@) のバージョンが異なります。shiori daemon status で実行ファイルを確認し、shiori daemon stop を実行してバイナリを更新した後、shiori daemon start を実行してください。"
            case .storeNotConnected: "サーバーに接続されていません。"
            case .storeHandoffDestinationQuota: "引き継ぎ先のモデルには利用枠が残っていません。"
            case .storeHandoffParentQuota: "親セッションのモデルには利用枠が残っていないため、引き継ぎメモを作成できません。"
            case .storeHandoffNoteFailed: "引き継ぎメモを作成できませんでした。メモなしで引き継ぎを続行しました。"
            case .storeHandoffDraftFailed: "引き継ぎの下書きを送信できませんでした: %@"
            case .storeNewDraft: "新しい下書き (%@)"
            case .storeApprovalRequired: "承認が必要です"
            case .storeReviewThread: "セッションを開いて確認してください。"
            case .storeSaveDraftSessionOpen: "下書きを保存できませんでした。現在のセッションは開いたままです。"
            case .storeInspectThread: "%@\n確認コマンド: shiori show %@ --json"
            case .storeSaveCurrentDraft: "現在の下書きを保存できませんでした。"
            case .storeModelsFailed: "一部のモデルを読み込めませんでした (%@)。"
            case .storeConnectCore: "core に接続できませんでした。"
            case .storeEmptyResponse: "応答が空でした。"
            case .storeQuotaFailed: "利用枠の情報を読み込めませんでした。"
            case .storeConfirmDraft: "下書きが保存されたことを確認できませんでした。"
            case .storeSaveDraftError: "下書きを保存できませんでした: %@"
            case .storeCheckDraftSaved: "下書きが保存されたか確認してください: %@"
            case .storeUnsaved: "未保存…"
            case .storeDraftRevisionFailed: "下書きのリビジョンを読み込めませんでした。"
            case .storeSentFetchFailed: "送信しました。最新の状態を取得できませんでした。"
            case .storeSettingsSaveFailed: "設定を保存できませんでした。メッセージは送信されていません。"
            case .storeEnterSessionName: "セッション名を入力してください。"
            case .storeSaveDraftFailed: "下書きを保存できませんでした。"
            case .storeArchiveCanceled: "下書きを保存できなかったため、アーカイブを中止しました。"
            case .storeSelect: "選択"
            case .storeDaemonLost: "daemon との接続が切れました。再接続する前に、変更が保存され、メッセージが送信されたか確認してください。"
            case .storeNotificationTitle: "%@ (%@)"
            case .sharedAwaitingApproval: "承認待ち"
            case .sharedLow: "低"
            case .sharedMedium: "中"
            case .sharedHigh: "高"
            case .sharedHandoffStandard: "標準（引き継ぎメモを作成）"
            case .sharedHandoffQuick: "クイック（最近のターンを使用）"
            case .sharedHandoffAgy: "Antigravity は引き継ぎメモを自動生成できません。"
            case .sharedHandoffLimit: "親セッションが使用制限に達したため、クイック引き継ぎが選択されました。"
            case .sharedWaitingCrit: "crit のレビュー待ち"
            case .sharedRunningTool: "%@ を実行中"
            case .sharedCritStopped: "crit のレビュー待ちの間にターンが停止しました。"
            case .sharedCritCommand: " コメントを読むには crit comments --session %@ を実行してください。"
            case .sharedCritFile: " 最終結果は %@ にあります。"
            case .sharedPermissionRequest: "権限のリクエスト"
            case .sharedUsageFull: "使用量: %@/%@ (%lld%%)"
            case .sharedUsage: "使用量: %@"
            case .sharedContinuedIn: "引き継ぎ先: %@%@"
            case .sharedContinuedFrom: "引き継ぎ元: %@"
            case .sharedMore: "（他 %lld 件）"
            case .sharedChanged: "変更"
            case .sharedEditTarget: "編集対象"
            case .sharedFiles: "%lld ファイル"
            case .sharedSearch: "検索"
            case .sharedRead: "読み取り"
            case .sharedTool: "ツール"
            case .sharedAdded: "追加"
            case .sharedDeleted: "削除"
            case .sharedMoved: "移動"
            case .sharedCreateSummary: "作成リクエストの概要"
            case .sharedEditSummary: "編集リクエストの概要"
            case .sharedImageInvalid: "画像を読み込めませんでした"
            case .sharedImageTooMany: "一度に添付できる画像は 4 枚までです"
            case .sharedImageTooLarge: "メッセージと添付ファイルの合計が 1 MiB の上限を超えています"
            case .sharedUnavailable: "利用できません"
            case .sharedNewProjectError: "新しいプロジェクトを取得できませんでした"
            case .sharedUpdatedProjectError: "更新されたプロジェクトを取得できませんでした"
            case .sharedRequestTooLarge: "リクエストが 1 MiB の上限を超えています"
            case .sharedInvalidRPC: "RPC の応答が無効です"
            case .encounteredError: "Shiori でエラーが発生しました"
            case .tryRestarting: "再起動を試す"
            case .startingShiori: "Shiori を起動中…"
            case .errorTitle: "エラー"
            case .ok: "OK"
            case .cancelAction: "キャンセル"
            case .deleteThread: "セッションを削除"
            case .unregister: "登録解除"
            case .switchProvider: "プロバイダーを切り替え"
            case .deleteThreadInfo: "セッションとその下書きをアプリから削除します。過去のメッセージはローカル履歴に残ることがあります。"
            case .unregisterInfo: "セッションとローカルファイルは引き続き利用できます。"
            case .switchProviderInfo: "次のメッセージで、直近の最大 3 ターンを引き継いだ新しいセッションを開始します。会話履歴は引き続きここに表示されます。"
            case .searchThreadsPlain: "セッションを検索"
            case .searchThreadsEllipsis: "セッションを検索…"
            case .clearSearch: "検索をクリア"
            case .collapseAllProjects: "すべてのプロジェクトを閉じる"
            case .expandAllProjects: "すべてのプロジェクトを開く"
            case .noMatchingThreads: "一致するセッションはありません"
            case .noThreadsYet: "セッションはまだありません"
            case .addProject: "プロジェクトを追加"
            case .addProjectHelp: "プロジェクトを追加"
            case .newDraftTitle: "新しい下書き"
            case .newDraftShortcut: "新しい下書き（%@）"
            case .hasUnreadThreads: "未読のセッションがあります"
            case .expand: "展開"
            case .collapse: "折りたたむ"
            case .reorderPinnedProjects: "ドラッグしてピン留めしたプロジェクトを並べ替え"
            case .unpin: "ピン留めを解除"
            case .pin: "ピン留め"
            case .projectSettings: "プロジェクト設定"
            case .registerProject: "プロジェクトとして登録"
            case .openFinder: "Finder で開く"
            case .projectSettingsMenu: "プロジェクト設定…"
            case .unregisterProjectMenu: "プロジェクトの登録を解除…"
            case .registerProjectMenu: "プロジェクトとして登録…"
            case .noThreads: "セッションはありません"
            case .showFewer: "表示を減らす"
            case .collapseArchive: "アーカイブを折りたたむ"
            case .expandArchive: "アーカイブを展開"
            case .pinned: "ピン留め済み"
            case .reorderPinnedThreads: "ドラッグしてピン留めしたセッションを並べ替え"
            case .unread: "未読"
            case .waitingManualResume: "手動での再開を待機中"
            case .interruptedShutdown: "予期しない終了により中断されました"
            case .hasUnreadSubsessions: "未読のサブセッションがあります"
            case .unresolvedHandoff: "未解決"
            case .handedOffTo: "別のプロバイダーに引き継ぎました"
            case .handedOffFrom: "別のプロバイダーから引き継いだセッション"
            case .renameEllipsis: "名前を変更…"
            case .openWorkingFinder: "作業ディレクトリを Finder で開く"
            case .restoreArchive: "アーカイブから復元"
            case .deleteThreadEllipsis: "セッションを削除…"
            case .resizePreview: "ドラッグしてプレビューの幅を変更"
            case .previewWidth: "プレビューの幅"
            case .openAction: "開く"
            case .dismissBanner: "バナーを閉じる"
            case .dismissNotification: "通知を閉じる"
            case .checkStatus: "状態を確認"
            case .dismissCoreWarning: "core の警告を閉じる"
            case .retry: "再試行"
            case .couldNotOpenThread: "セッションを開けませんでした"
            case .loadingThread: "セッションを読み込み中…"
            case .startConversationShiori: "Shiori で会話を始める"
            case .selectThread: "セッションを選択"
            case .chooseFolderInstruction: "作業フォルダを選び、エージェントに指示を送信してください。"
            case .openConversationInstruction: "サイドバーから会話を開くか、新しい会話を始めてください。"
            case .status: "状態"
            case .showCoreStatus: "状態ディレクトリ、マシン ID、core の警告を表示"
            case .aiQuotasTitle: "AI 利用枠"
            case .showQuotas: "AI サービスの残りの利用枠を表示"
            case .settingsTitle: "設定"
            case .openSettings: "設定を開く（%@）"
            case .shortcuts: "ショートカット"
            case .showShortcuts: "キーボードショートカットを表示"
            case .startConversation: "会話を始める"
            case .sendFirstMessage: "下の入力欄から最初のメッセージを送信してください。"
            case .openDestination: "引き継ぎ先のセッションを開く"
            case .openSource: "引き継ぎ元のセッションを開く"
            case .loadEarlierTurns: "以前の会話を読み込む"
            case .previousPrompt: "前の自分の発言へ移動"
            case .nextPrompt: "次の自分の発言へ移動"
            case .retentionExpired: " · 保持期間が終了"
            case .oneDayRemaining: " · あと 1 日で削除"
            case .remoteReadOnly: "別のマシンのセッション · 読み取り専用"
            case .restore: "復元"
            case .fast: "Fast"
            case .renameSessionHelp: "セッション名を変更（%@）"
            case .renameSession: "セッション名を変更"
            case .readOnly: "読み取り専用"
            case .handOff: "引き継ぐ"
            case .handoffHelp: "この会話を別のプロバイダーで続ける"
            case .archiveTitle: "アーカイブ"
            case .threadActions: "セッション操作"
            case .threadActionsHelp: "セッション操作"
            case .resume: "再開"
            case .showSessions: "セッションを表示"
            case .sessionsManualResume: "手動で再開するセッション"
            case .dismissThisNotification: "この通知を閉じる"
            case .resumeAll: "すべて再開"
            case .resumeFailed: "自動再開に失敗しました。このセッションは手動で再開できます。"
            case .dismissResume: "再開バナーを閉じる"
            case .permissionEnded: "必要な権限が付与されなかったため、実行が終了しました。"
            case .permissionContinue: "続けるには、このセッションで指示を送信し、次の承認リクエストに回答してください。"
            case .quickHandoff: "クイック引き継ぎ"
            case .quickHandoffHelp: "親セッションに引き継ぎメモを要求せず、直近の会話を別のプロバイダーに渡す"
            case .warningSandbox: "サンドボックスなしでコマンドを実行します。"
            case .warningSandboxApproval: "サンドボックスや承認なしでコマンドの実行とファイル操作を行います。"
            case .warningApproval: "承認なしでコマンドの実行とファイル操作を行います。"
            case .workingDirectory: "作業ディレクトリ"
            case .chooseWorkingFolder: "作業フォルダを選択"
            case .chooseWorkingFolderHelp: "作業フォルダを選択"
            case .provider: "プロバイダー"
            case .chooseProvider: "プロバイダーを選択"
            case .switchProviderHelp: "プロバイダーを切り替え、新しいセッションのコンテキストで続行"
            case .reloadModels: "モデルを再読み込み"
            case .reloadModelsHelp: "モデル一覧を再読み込み"
            case .reasoningEffort: "推論の深さ"
            case .reasoningEffortHelp: "推論の深さ"
            case .defaultValue: "デフォルト"
            case .fastHelp: "Codex の Fast モードを有効にする（service_tier=fast）"
            case .enterMessage: "メッセージを入力…"
            case .queueWithAction: "キューに入れた後で「%@」を選べます…"
            case .queueFollowUp: "追加の指示をキューに入れる…"
            case .enterFollowUp: "追加の指示を入力…"
            case .attachImage: "画像を添付"
            case .attachImageHelp: "画像を添付またはペースト"
            case .insertSkill: "スキルを挿入"
            case .permissionMode: "権限モード"
            case .permissionNextMessage: "変更は次のメッセージから適用され、会話のコンテキストは維持されます。"
            case .permissionLocked: "実行中は権限モードを変更できません"
            case .stop: "停止"
            case .stopFromCLI: "開始元の CLI からこの実行を停止してください"
            case .stopShortcut: "実行を停止（%@）"
            case .draftSaved: "保持中"
            case .saveDraft: "下書きを保存"
            case .keepDraft: "下書きを保持"
            case .saveDraftHelp: "この下書きをサイドバーに残します。別のセッションを始めるには「新しい下書き」（%@）を使ってください。"
            case .sending: "送信中…"
            case .queue: "キューに入れる"
            case .send: "送信"
            case .queueSteerHelp: "%1$@ でキューに入れると、実行終了時に自動送信されます。早く送信するにはキューの「%3$@」を選択してください。改行は %2$@ を押してください。"
            case .queueHelp: "%1$@ でキューに入れると、実行終了時に自動送信されます。改行は %2$@ を押してください。"
            case .sendHelp: "%1$@ で送信、%2$@ で改行します。"
            case .messageTooLarge: "メッセージと添付ファイルが 1 MiB の上限を超えています。"
            case .now: "今"
            case .sendingPaused: "自動送信を一時停止中"
            case .sendNext: "次を送信"
            case .oneAttachment: "添付ファイル 1 件"
            case .applying: "適用中…"
            case .addToRun: "実行中に追加"
            case .interruptAndSend: "中断して送信"
            case .applyWhileRunning: "現在の実行を続けながら、この指示を追加"
            case .interruptAndApply: "現在の実行を中断し、この指示を今すぐ送信"
            case .returnComposer: "入力欄に戻す"
            case .returnComposerHelp: "編集するために入力欄に戻す"
            case .removeQueue: "キューから削除"
            case .removeQueueHelp: "キューから削除"
            case .permissionAnswerConflict: "承認リクエストの状態が変わり、回答を確認できませんでした。セッションで最新の状態を確認してください。"
            case .cannotAnswer: "このアプリからはこのリクエストに回答できません"
            case .working: "作業中"
            case .thinking: "思考中"
            case .expanded: "展開済み"
            case .collapsed: "折りたたみ済み"
            case .hideRunMessages: "現在の実行のメッセージを隠す"
            case .showRunMessages: "現在の実行のメッセージを表示"
            case .reviewInstructions: "ブラウザで差分を確認し、Finish Review を選択して再開してください。"
            case .openReview: "レビューを開く"
            case .reviewInstructionsNoURL: "ブラウザで Finish Review を選択して再開してください。レビューの URL が必要な場合は、ターミナルで crit status を実行してください。"
            case .currentRunMessages: "現在の実行のメッセージ"
            case .waitingMessages: "このターンのメッセージを待機中です。"
            case .thought: "思考"
            case .messageTitle: "メッセージ"
            case .olderMessages: "古いメッセージ"
            case .newerMessages: "新しいメッセージ"
            case .missingFromList: "一覧にありません"
            case .subsessionStartFailed: "サブセッションを開始できませんでした"
            case .openSubsession: "サブセッションを開く"
            case .deleteThreadQuestion: "セッション「%@」を削除しますか？"
            case .unregisterQuestion: "プロジェクト「%@」の登録を解除しますか？"
            case .switchProviderQuestion: "プロバイダーを %@ から %@ に切り替えますか？"
            case .projectReorder: "ピン留めしたプロジェクト %@ を並べ替え"
            case .unpinNamed: "%@ のピン留めを解除"
            case .pinNamed: "%@ をピン留め"
            case .newDraftIn: "%@ に新しい下書き"
            case .showMore: "あと %lld 件表示"
            case .archiveCount: "アーカイブ（%lld）"
            case .archiveRetention: "セッションはアーカイブから %@ 日後に Shiori から削除されます。"
            case .subsessionsFor: "%@ · %@ のサブセッション"
            case .oneSubsession: "サブセッション 1 件"
            case .subsessionCount: "サブセッション %lld 件"
            case .copySessionMenu: "セッション番号をコピー（%@）"
            case .archivePinnedQuestion: "「%@」をアーカイブしますか？"
            case .archivePinnedInfo: "アーカイブするとピン留めも解除されます。"
            case .archiveDeletes: "アーカイブ（%@ 日後に削除）"
            case .incomingDraft: "新しい下書きを受信: %@（%@）"
            case .coreNotice: "Core: %@"
            case .daysRemaining: " · あと %lld 日で削除"
            case .archivedWithExpiration: "アーカイブ済み%@"
            case .copySessionHelp: "セッション番号をコピー（%@）\n完全な ID: %@"
            case .copySessionLabel: "セッション番号 %@ をコピー"
            case .openFinderPath: "Finder で開く\n%@"
            case .moreDirectories: "ほか %lld 件"
            case .resumeOneFailed: "予期しない終了後、%@ を自動的に再開できませんでした。"
            case .resumeManyFailed: "予期しない終了後、%lld 件のセッションを自動的に再開できませんでした。"
            case .resumeAttempts: "自動再開の試行: %lld/%lld"
            case .resetsAt: "リセット時刻: %@"
            case .providerDisabled: "%@（無効）"
            case .insertSkillHelp: "スキルを挿入（%@ を入力すると候補を表示）"
            case .queuedCount: "キュー内（%lld）"
            case .attachmentCount: "添付ファイル %lld 件"
            case .historyUpdated: "履歴を更新: %@"
            case .runningTool: "%@ を実行中"
            case .waitingReview: "crit のレビューを待機中"
            case .errorUsage: "利用上限"
            case .errorAuth: "認証エラー"
            case .errorProvider: "プロバイダーエラー"
            case .errorNetwork: "ネットワークエラー"
            case .errorSandbox: "権限がありません"
            case .errorCanceled: "キャンセル済み"
            case .errorInternal: "内部エラー"
            case .errorUnknown: "不明なエラー"
            case .effortLow: "低"
            case .effortMedium: "中"
            case .effortHigh: "高"
            case .effortXHigh: "非常に高い"
            case .effortMax: "最大"
            case .statusDraft: "下書き"
            case .statusRunning: "実行中"
            case .statusAtSync: "同期時点 · %@"
            case .statusIdle: "待機中"
            case .statusCompleted: "完了"
            case .statusOutcomeUnknown: "承認結果の確認が必要"
            case .statusStopped: "停止"
            case .statusAwaiting: "承認待ち"
            case .statusNeedsPermission: "承認されずに停止"
            case .countRunning: "%lld 件実行中"
            case .oneThreadRunning: "1 件のセッションが実行中です"
            case .threadsRunning: "%lld 件のセッションが実行中です"
            case .oneAwaitingApproval: "1 件のセッションが承認待ちです。開いて回答してください。"
            case .manyAwaitingApproval: "%lld 件のセッションが承認待ちです。セッションを開いて回答してください。"
            case .approvalDeniedHelp: "必要な権限が付与されなかったため、実行が終了しました"
            case .awaitingApprovalHelp: "このセッションは承認待ちです。選択して回答してください。"
            case .continuedIn: "引き継ぎ先: %@%@"
            case .continuedFrom: "引き継ぎ元: %@"
            case .andMore: "（ほか %lld 件）"
            case .minutesAgo: "%lld 分前"
            case .hoursAgo: "%lld 時間前"
            case .daysAgo: "%lld 日前"
            case .resolvedDaemon: "daemon により解決されました。"
            case .resolvedCore: "ローカルの core により解決されました。"
            case .resolvedPath: "解決先: %@"
            case .checkingCLIs: "プロバイダー CLI を確認中…"
            case .reload: "再読み込み"
            case .providerExecutables: "プロバイダーの実行ファイル"
            case .providerPathsInfo: "CLI の絶対パスは環境変数より優先されます。空欄で保存すると環境変数または既定値に戻ります。保存時に --version を実行します。"
            case .serverName: "サーバー名"
            case .toolName: "ツール名"
            case .command: "コマンド"
            case .regularExpression: "正規表現"
            case .save: "保存"
            case .saved: "保存済み"
            case .unsaved: "未保存"
            case .saving: "保存中…"
            case .settingsSaveFailed: "変更を保存できませんでした。"
            case .approvalsInfo: "次のターンから、この Mac のすべてのプロジェクトで一致するリクエストが自動的に承認されます。"
            case .loadingRules: "承認ルールを読み込み中…"
            case .loadingModes: "デフォルトの権限モードを読み込み中…"
            case .defaultModes: "プロバイダーごとのデフォルト権限モード"
            case .defaultModesInfo: "これらのデフォルトは新しいセッションと、異なるプロバイダーを使うサブセッションや引き継ぎに適用されます。親が読み取り専用またはプランモードの場合、子は読み取り専用モードを継承します。サンドボックスを無効にするモードはデフォルトに設定できません。"
            case .newAPIKey: "新しい API キー"
            case .delete: "削除"
            case .openCodeKey: "OpenCodeGo API キー"
            case .quotaConfigured: "OpenCodeGo の利用枠を確認するために設定されています。"
            case .quotaCredentials: "キーが未設定の場合は OpenCode CLI の認証情報ファイル（~/.local/share/opencode/auth.json）を使います。"
            case .pairInstructions: "iPhone を同じ Tailscale ネットワークに接続してください。iPhone の Shiori で設定を開き、「QR コードをスキャン」を選択してください。"
            case .showPairQR: "ペアリング用 QR コードを表示"
            case .showNewQR: "新しい QR コードを表示"
            case .creatingQR: "QR コードを作成中…"
            case .pairQRLabel: "Shiori ペアリング用 QR コード"
            case .scanInstructions: "スキャン後、iPhone で「ペアリング」をタップし、この Mac で承認してください。QR コードは一度だけ使用でき、5 分後に期限切れになります。"
            case .pairing: "ペアリング"
            case .pairingEnableInfo: "初めて QR コードを表示すると、Tailscale 経由の iPhone 接続が有効になります。"
            case .loadingDevices: "デバイスを読み込み中…"
            case .enablePhone: "QR コードを表示すると iPhone 接続が有効になります。"
            case .noPairedDevices: "ペアリング済みのデバイスはありません。"
            case .unnamedDevice: "名前のないデバイス"
            case .revoke: "アクセスを取り消す"
            case .reloadDevices: "デバイスを再読み込み"
            case .pairedDevices: "ペアリング済みデバイス"
            case .revokeInfo: "デバイスのアクセスを取り消すと、直ちに切断されます。再接続するには、この Mac で新しい QR コードを表示して再度ペアリングしてください。"
            case .remoteInfo: "承認済みプロジェクトのリモートメッセージには、この Mac のプロバイダー設定が使われます。リモート実行では制限のない権限モードは使えません。"
            case .remotePermissions: "権限を継承したリモート送信"
            case .sendNtfy: "ntfy でモバイル通知を送信"
            case .ntfyEndpoint: "ntfy エンドポイント URL"
            case .includeProject: "通知にプロジェクト名を含める"
            case .iphoneNotifications: "iPhone 通知（ntfy）"
            case .notifySettingsInfo: "設定は local/config.json に保存され、次回 Shiori daemon を起動したときに反映されます。"
            case .revokeQuestion: "このデバイスのアクセスを取り消しますか？"
            case .revokeDeviceInfo: "%@ は直ちに切断されます。再接続するには、新しい QR コードで再度ペアリングしてください。"
            case .lastConnectedPaired: "最終接続: %@ · ペアリング: %@"
            case .pairedAt: "ペアリング: %@"
            case .qrDisplayError: "QR コードを表示できませんでした。もう一度お試しください。"
            case .qrExpired: "QR コードの期限が切れました。新しいコードを表示してください。"
            case .pairingUnsupported: "実行中の Shiori daemon は設定からのペアリング有効化に対応していません。新しい daemon を起動してもう一度お試しください。"
            case .daemonConnectError: "Shiori daemon に接続できませんでした。daemon を起動してもう一度お試しください。"
            case .qrCreateError: "QR コードを作成できませんでした。もう一度お試しください。"
            case .preview: "プレビュー"
            case .openDefault: "デフォルトのアプリで開く"
            case .showFinder: "Finder で表示"
            case .openBrowser: "ブラウザで開く"
            case .copyLink: "リンクをコピー"
            case .fileNotFound: "ファイルが見つかりません"
            case .rendered: "表示"
            case .source: "ソース"
            case .copied: "コピーしました"
            case .copyText: "テキストをコピー"
            case .closePreview: "プレビューを閉じる"
            case .firstMB: "先頭の 1 MB を表示中"
            case .imageUnreadable: "画像を読み込めませんでした"
            case .previewUnsupported: "このファイルはプレビューできません"
            case .fileUnreadable: "ファイルを読み込めませんでした"
            case .previewFailed: "プレビューを読み込めませんでした"
            case .previewLoading: "プレビューを読み込み中…"
            case .peerCredentials: "socket の peer credentials を取得できませんでした（errno=%lld）"
            case .peerUID: "socket の peer UID が一致しません"
            case .invalidConfig: "local/config.json が不正です"
            case .invalidDaemonConfig: "daemon の設定が不正です"
            case .daemonBoolean: "daemon.enabled は真偽値で指定してください"
            case .uiSocketPair: "UI の socket pair を作成できませんでした（errno=%lld）"
            case .socketCloexec: "socket pair に FD_CLOEXEC を設定できませんでした（errno=%lld）"
            case .startCore: "Shiori core を起動できませんでした: %@\nバイナリ: %@"
            case .coreExited: "Shiori core が予期せず終了しました（終了コード %lld）。%@"
            case .legacyState: "以前の agent-desk の状態が見つかりました。shiori migrate を実行してください。"
            case .coreVersion: "同梱された core のバージョンを取得できませんでした"
            case .daemonStart: "shiori daemon start が失敗しました（終了コード %lld）\n%@"
            case .socketPathLong: "daemon の socket パスが長すぎます: %@"
            case .createSocket: "socket を作成できませんでした: %lld"
            case .connectDaemon: "daemon（%@）に接続できませんでした（errno=%lld）。shiori daemon status を実行してください。%@"
            case .specifiedBinary: "指定された Shiori バイナリが見つかりません: %@"
            case .binaryInDir: "%@ に Shiori バイナリが見つかりません"
            case .bundledBinary: "同梱された Shiori バイナリが見つかりません"
            case .socketClosed: "socket 接続が閉じられました"
            case .coreDisconnected: "Shiori core に接続されていません"
            case .invalidRequest: "RPC リクエストが不正です"
            case .pendingRequest: "この ID の RPC リクエストは既に処理待ちです"
            case .duplicateSocket: "socket を複製できませんでした"
            case .invalidFrame: "フレーム長が不正です: %lld"
            case .invalidResponse: "RPC レスポンスが不正です"
            case .socketWrite: "socket に書き込めませんでした（errno=%lld）"
            case .connectionLost: "Shiori core との接続が切れました"
            case .socketRead: "socket から読み込めませんでした（errno=%lld）"
            case .modeAsk: "毎回確認"
            case .modeReads: "読み取りと許可済みの操作を自動承認"
            case .modeSandbox: "サンドボックス内で自動承認"
            case .modeDefaultPi: "デフォルト（pi のツール設定）"
            case .modeDefaultClaude: "デフォルト（Claude の設定）"
            case .modeDefaultCursor: "デフォルト（Grok Build の設定）"
            case .modeDefaultAgy: "デフォルト（Antigravity の設定）"
            case .modeDefaultCodex: "デフォルト（Codex の設定）"
            case .modePlan: "プランのみ（plan）"
            case .modeEdits: "編集を自動承認"
            case .modeAuto: "自動（auto）"
            case .modeTurbo: "Turbo（サンドボックスなし、危険）"
            case .modeReadOnly: "読み取り専用"
            case .modeWorkspace: "ワークスペース内で書き込み可能"
            case .modeFull: "サンドボックスなしでフルアクセス（危険）"
            case .modeClaudePlan: "読み取り専用（plan）"
            case .modeDontAsk: "承認済みの操作のみ（確認なし）"
            case .modeBypass: "すべての承認確認を省略（危険）"
            case .modeCursorAsk: "読み取り専用（ask）"
            case .modeForce: "すべて自動承認（危険）"
            case .searchPlaceholder: "プロジェクト名、タイトル、または #:ID"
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
            case .focusSessionList: "セッション一覧に移動"
            case .focusMessages: "メッセージに移動"
            case .nextUnread: "次の未読セッションへ"
            case .language: "言語"
            case .system: "システム設定に従う"
            case .english: "英語"
            case .japanese: "日本語"
            case .settings: "設定"
            case .close: "閉じる"
            case .display: "表示"
            case .autoArchive: "自動アーカイブ"
            case .archiveKeep: "作業ディレクトリごとに残す最新件数"
            case .archiveHours: "最終更新からの経過時間（時間）"
            case .archiveInfo: "残す件数を超え、指定時間以上更新されていないセッションを次回の判定でアーカイブします。ピン留め中、実行中、送信待ち、読み取り専用のセッションは対象外です。"
            case .archiveLoadError: "自動アーカイブ設定を読み込めませんでした。"
            case .editorColors: "配色"
            case .themeMovePanel: "パネルを移動"
            case .themeAutomatic: "macOSに合わせる"
            case .themeFixed: "固定"
            case .themeEditing: "設定対象"
            case .themeLight: "ライト"
            case .themeDark: "ダーク"
            case .themeSearch: "配色を検索"
            case .themeAppearance: "外観"
            case .themeAll: "すべて"
            case .themeShow: "表示範囲"
            case .themeFavorites: "お気に入り"
            case .themeRecent: "最近使った配色"
            case .themeRemoveFavorite: "お気に入りから削除"
            case .themeAddFavorite: "お気に入りに追加"
            case .loadPalette: "Base16 YAML を読み込む…"
            case .invalidPalette: "base00 から base0F までの16色が必要です。"
            case .keyboard: "キーボード"
            case .notifications: "通知"
            case .computers: "コンピュータ"
            case .peerReceive: "受信"
            case .peerTargets: "接続先"
            case .peerAccess: "プロジェクト権限"
            case .peerPhone: "iPhone 通知"
            case .peerLocal: "アプリはローカルモードです。この設定では Shiori daemon に接続します。shiori daemon start で起動し、再読み込みしてください。通常のセッションでも使うには local/config.json の daemon.enabled を true にしてアプリを開き直してください。"
            case .peerIssue: "ペアリングコードを発行"
            case .peerReplace: "現在のコードを無効にし、承認待ちのペアリング申請を取り消します。"
            case .peerIssueInfo: "接続先のコンピュータには URI を安全な方法で渡し、iPhone では QR コードを読み取ってください。心当たりのある申請だけを承認してください。"
            case .peerEnable: "受信を有効にして発行"
            case .peerEnableInfo: "受信は無効です。Tailscale アドレスでの接続を有効にして設定を保存しますか？ コードを隠しても受信は有効なままです。"
            case .peerHide: "コードを隠す"
            case .peerCodeInfo: "コードは1回限り、5分間有効です。隠しても失効しません。再発行すると以前のコードは無効になります。"
            case .peerURI: "ペアリング URI"
            case .peerCopyURI: "URIをコピー"
            case .peerPending: "ペアリング申請"
            case .peerNoPending: "承認待ちの申請はありません。"
            case .peerExpires: "有効期限"
            case .peerApprove: "ペアリングを承認"
            case .peerDeny: "拒否"
            case .peerScope: "アクセス権"
            case .peerExecute: "実行"
            case .peerFull: "フル"
            case .peerScopeInfo: "読み取り専用でも履歴を閲覧・複製できます。実行では許可済みプロジェクトで、他の端末が開始したセッションを含め、実行・キュー追加・停止・アーカイブ・ファイルプレビューが可能です。フルでは承認要求にも回答できます。アクセスを取り消しても複製済みの履歴は消せません。"
            case .peerChangeScope: "アクセス権を変更"
            case .peerExecution: "リモート実行を許可"
            case .peerExecutionInfo: "実行またはフルの端末に、このプロジェクトでの実行・キュー追加・停止・アーカイブ・ファイルプレビューを許可します。他の端末が開始したセッションも対象です。"
            case .peerInherit: "権限の継承を許可"
            case .peerInheritInfo: "権限を継承すると、この Mac のプロバイダー設定が使われます。この設定だけでは実行は許可されません。"
            case .peerNoProjects: "利用できるプロジェクトがありません。"
            case .peerDiscardDraft: "未送信のプロンプトとハンドオフの指示を破棄して、ペアリング画面を開きますか？"
            case .peerAddFromURI: "ペアリング URI から追加"
            case .peerAdd: "コンピュータを追加"
            case .peerAlias: "接続先の別名"
            case .peerDeviceName: "この Mac の表示名"
            case .peerPairHelp: "別名は半角英数字で始め、半角英数字と . _ - の1〜64文字で入力します。表示名は UTF-8 で1〜128バイトです。相手の URI を貼り付け、5分以内に相手側で承認してください。"
            case .peerPairFailed: "ペアリングに失敗しました。両方の端末で登録を確認し、未確認の登録を失効させてから再度ペアリングしてください。"
            case .peerWaiting: "相手側での承認を待っています…"
            case .peerTarget: "コンピュータ"
            case .peerSelect: "選択…"
            case .peerAtPair: "ペアリング時の権限"
            case .peerCheck: "接続を確認"
            case .peerMismatch: "接続先の識別情報が変わりました。登録を確認してください。"
            case .peerRemove: "接続先を削除"
            case .peerRemoveInfo: "この Mac の登録を削除します。相手側のデバイス登録と取り込み済み履歴は残ります。アクセスの取り消しは相手側で行ってください。"
            case .peerRun: "コンピュータで実行"
            case .peerProject: "プロジェクト"
            case .peerReadOnlyInfo: "実行には実行またはフルの権限が必要です。"
            case .peerRunInherit: "継承には相手側でこのプロジェクトへの個別の許可が必要です。"
            case .peerSessions: "接続先が所有するセッション"
            case .peerEmptySessions: "接続先にセッションはありません。"
            case .peerResult: "最新の回答"
            case .peerShortened: "このターンの一部を省略しています。全文は実行先で確認してください。"
            case .peerNoResult: "まだ回答がありません。"
            case .peerProblem: "セッションを作成しました。送信を確認できません。再送前にこのセッションを確認してください。"
            case .peerUnknown: "結果は不明です。再試行する前に再読み込みしてセッションを確認してください。自動再送はしていません。"
            case .peerAnswer: "回答を送信"
            case .peerAnswerInfo: "フル権限があり、セッションが回答を受け付けている場合のみ回答できます。"
            case .peerSync: "履歴同期"
            case .peerAuto: "自動同期"
            case .peerPull: "今すぐ履歴を取得"
            case .peerSyncInfo: "他の所有者のセッションを含む全履歴をこの Mac に取り込みます。複製は撤回できません。双方向に同期するには双方でペアリングし、同期を有効にしてください。"
            case .peerRepair: "アクセス失効時は接続先を削除して再登録してください。shiori doctor で履歴を修復した後は、自動同期を再度有効にするか手動で取得してください。"
            case .peerLast: "最終成功"
            case .peerNever: "未実行"
            case .peerImported: "取り込み件数"
            case .peerBusy: "同期中…"
            case .peerEnableSync: "自動同期を有効化"
            case .peerTimeout: "タイムアウトしました。再読み込みして結果を確認してください。"
            case .peerCancelInfo: "キャンセルすると待機を終了します。再操作の前に結果を確認してください。"
            case .peerRuns: "実行"
            case .peerSessionList: "セッション"
            case .peerSyncTab: "同期"
            case .peerPickTarget: "コンピュータを選択して、最新の権限の確認、セッションの実行、履歴の同期ができます。"
            case .peerNoSync: "同期状態を取得できません。再読み込みして登録を確認してください。"
            case .peerOption: "選択した回答"
            case .peerCheckInfo: "接続確認で最新の権限、プロジェクト、セッションを取得します。"
            case .peerCurrent: "現在の権限"
            case .peerRecheck: "セッションを確認"
            case .peerSyncFailed: "前回のエラー"
            case .peerHandoff: "引き継ぎ"
            case .peerSource: "元のセッション"
            case .peerRecent: "直近のターン数"
            case .peerNext: "次の指示"
            case .peerReviewHandoff: "転送内容を確認"
            case .peerAcceptHandoff: "相手に下書きを作成"
            case .peerSendHandoff: "相手のセッションで送信"
            case .peerSavedHandoffs: "保存した引き継ぎ"
            case .peerCheckHandoff: "受付結果を確認"
            case .peerSnapshot: "最後に同期した履歴を使う（最新でない場合があります）"
            case .peerOmitted: "古いターン、添付、生成済みの指示など一部の情報を省略しました。"
            case .peerHandoffHint: "完了または停止したセッションを選びます。確認用の本文はこのコンピュータに保存されます。"
            case .peerHandoffWarning: "秘密情報が含まれていないことを確認してください。作業ディレクトリは同期されません。両方のセッションで同時に作業すると変更が競合する場合があります。"
            case .peerHandoffRecovery: "結果を確認してから次の操作に進んでください。自動では再送しません。"
            case .peerEnableWrites: "全端末を更新済み・受け取りを有効にする"
            case .peerDisableWrites: "新しい引き継ぎの受け取りを停止"
            case .peerWrites: "このコンピュータで引き継ぎを受け取る"
            case .peerWriterNote: "全端末の CLI、daemon、デスクトップアプリ、iPhone アプリを先に更新し、バックアップを確認してください。親子リンクを書き込んだ後は旧版に戻せません。受け取りを停止してもリンクは残ります。"
            case .peerPreviewStatus: "未転送"
            case .peerMissingStatus: "未受付"
            case .peerPendingStatus: "受付未完了"
            case .peerAcceptedStatus: "下書き作成済み"
            case .peerSentStatus: "送信済み"
            case .peerChangedStatus: "変更済み。相手のコンピュータで確認してください。"
            case .peerDeletedStatus: "削除済み"
            case .peerNewPreview: "別の内容を確認"
            case .peerLoadHandoffs: "保存した引き継ぎを読み込む"
            case .peerEmptyHandoffs: "この接続先の保存記録はありません。"
            case .peerChild: "子セッション"
            case .peerCheckout: "作業ディレクトリ"
            case .peerReady: "有効"
            case .peerOff: "無効"
            case .peerSyncWait: "手動同期には最大30分かかります。"
            case .deliveryInfo: "履歴はこのコンピュータから取得を要求した端末への一方向に流れます。双方向に同期するには双方でペアリングし、同期を有効にしてください。デーモン起動後の累計には再送と途中まで送信した容量を含みます。総数は不明、相手の取り込みは未確認です。"
            case .deliveryActive: "履歴を配信中"
            case .deliveryIdle: "履歴の通信なし"
            case .deliveryNone: "履歴の配信データがありません"
            case .deliveryStats: "このコンピュータ → 端末 · %@\n最終履歴アクセス %@\n送信済み %llu バッチ · %llu B · 中断 %llu 件 · 失敗 %llu 件"
            case .peerCopyLimit: "取り消すとデバイスは切断されます。複製済みの履歴は端末に残ります。再接続には新しいコードでのペアリングが必要です。"
            case .iphoneConnection: "iPhone 接続"
            case .permissionsApprovals: "権限"
            case .aiQuotas: "AI 利用枠"
            case .providerCLIs: "プロバイダー CLI"
            case .sessionProviders: "セッションで使うプロバイダー"
            case .visibleQuotas: "表示する利用枠"
            case .settingsCategories: "設定カテゴリ"
            case .fontFamily: "フォント"
            case .textSize: "文字サイズ"
            case .shortcutPrefix: "ショートカットのプレフィックス"
            case .prefixKey: "プレフィックスキー"
            case .notifyApproval: "承認が必要なときに通知"
            case .notifyCompletion: "タスクの完了または失敗を通知"
            case .notifyDraft: "新しい下書きを通知"
            case .newDraft: "新しい下書き"
            case .thread: "セッション"
            case .searchThreads: "セッションを検索"
            case .rename: "名前を変更…"
            case .stopRun: "実行を停止"
            case .archive: "アーカイブ"
            case .runningThreads: "実行中のセッションがあります"
            case .quitConfirmation: "Shiori を終了すると、実行中のプロバイダーが停止します。終了しますか？"
            case .quit: "終了"
            case .cancel: "キャンセル"
            }
        } else {
            return switch self {
            case .autoApproval: "Auto-approval"
            case .approvalRules: "Global allow rules (one regex per line)"
            case .approvalProjectRules: "Additional allow rules for this project (one regex per line)"
            case .approvalRuleHelp: "Rule syntax and examples"
            case .approvalRulesInfo: "Start each allow rule with shell, mcp or tool, a space and a Go RE2 pattern. Shell argument quoting and spacing are normalized. Every operation must match in full. Exclusions take priority."
            case .approvalHistory: "Recent approvals across all sessions"
            case .approvalHistoryEmpty: "No approval history."
            case .approvalSuggestion: "Suggested allow rules (editable)"
            case .approvalAddPatterns: "Add to allow rules"
            case .organizeRules: "Organize with AI"
            case .organizeInfo: "Sends eligible generated shell patterns across sessions, including paths, to %@. Git add groups allow new file combinations and ordering. Review before adding."
            case .organizeSetup: "To organize with AI, enable and save a session review model with provider consent."
            case .organizeFailure: "Could not get a valid grouping without new denied matches. The draft is unchanged."
            case .organizeSame: "No related suggestions were grouped."
            case .organizeDiff: "Review changes (%d → %d rules)"
            case .organizeRestore: "Restore original suggestions"
            case .approvalPreviewInfo: "Preview includes global rules, additions for the selected project and the suggestion being edited. Exclusions are not applied."
            case .approvalMatchCounts: "%d matches, including %d previously denied"
            case .approvalLines: "Rule lines %@"
            case .approvalSelect: "Edit suggestion"
            case .approvalSelectUnmatched: "Suggest rules for %d unmatched manual approvals"
            case .approvalDeniedMatch: "Match · previously denied"
            case .approvalMatch: "Match"
            case .approvalDenied: "Denied"
            case .approvalPending: "Pending"
            case .approvalSecret: "Potential secret"
            case .judgeLimits: "Advanced"
            case .judgeSession: "Session provider"
            case .judgePrompt: "Additional instructions"
            case .judgeAppend: "Append to global instructions"
            case .judgeConsented: "Consent granted"
            case .judgeConfirm: "Allow sending"
            case .judgeConfirmTitle: "Send data for approval decisions?"
            case .judgeTest: "Test decision"
            case .judgeTestInfo: "Test the current settings without running the command."
            case .judgeAllow: "Auto-approve"
            case .judgeAsk: "Manual approval required"
            case .judgeProject: "Project"
            case .judgeGlobalSettings: "Global settings"
            case .judgeEffectiveProject: "Effective settings for the selected project"
            case .judgeEnable: "Enable model-assisted approval"
            case .judgeEnabled: "Enabled"
            case .judgePreset: "Destination preset"
            case .judgeBaseURL: "Base URL"
            case .judgeModel: "Model"
            case .judgeModelID: "Model ID"
            case .judgeTimeout: "Timeout (seconds)"
            case .judgeDangerThreshold: "Auto-approve below"
            case .judgeExclusions: "Exclusion regexes (one per line)"
            case .judgeEffectiveDestination: "Effective destination"
            case .judgeNoInheritedKey: "This destination does not inherit the global key."
            case .judgeConsent: "Eligible commands, MCP and CLI tool names and arguments, and policy notes will be sent to the destinations below. The model may approve operations without asking you."
            case .judgeTitle: "Model-assisted approval"
            case .judgeKeyConfigured: "Global key configured"
            case .judgeKeyMissing: "Global key not configured"
            case .judgeNewKey: "New key"
            case .judgeReplaceKey: "Replace key"
            case .judgeClearKey: "Clear key"
            case .judgeKeyInfo: "Keys apply only to the saved global destination. Save destination changes before managing the key. Clearing may restore a preset credential fallback."
            case .judgeCredential: "Global credential"
            case .judgeNotSet: "not set"
            case .judgeOverride: "Override"
            case .judgeSettingsError: "Invalid judge settings; correct them before editing."
            case .judgeCustom: "Custom"
            case .tailLastSeen: "Last seen %@"
            case .tailBotChecked: "Bot checked %@"
            case .tailStaleBotChecked: "Stale · Bot checked %@"
            case .tailInDaysHours: "in %lldd %lldh"
            case .tailInDays: "in %lldd"
            case .tailInHoursMinutes: "in %lldh %lldm"
            case .tailInHours: "in %lldh"
            case .tailInMinutes: "in %lldm"
            case .tailCharactersLimit: "%lld / %lld characters (only the first %lld will be saved)"
            case .tailCharacters: "%lld / %lld characters"
            case .contentSubsessionResponse: "Subsession Response"
            case .contentSubsessionError: "Subsession Error"
            case .contentSubsessionStopped: "Subsession Stopped"
            case .contentResponseOmitted: "Part of the response was omitted."
            case .contentShowFullMessage: "Show Full Message"
            case .contentCollapse: "Collapse"
            case .contentCopyInstruction: "Copy Instruction"
            case .contentThinking: "Thinking"
            case .contentActivity: "Activity"
            case .contentResponse: "Response"
            case .contentOneTool: "1 tool"
            case .contentCopied: "Copied"
            case .rewindToHere: "Rewind to here"
            case .undoRewind: "Undo rewind"
            case .forkFromHere: "Fork from here"
            case .forkLatestReply: "Fork from latest reply"
            case .noReplyToFork: "There is no completed reply to fork from."
            case .forkLabel: "Fork"
            case .forkDivider: "Forked here"
            case .forkSharing: "Send shares the conversation above the fork line with %@. Long histories may be read from a local file. Both sessions use the same files."
            case .childThreadsFor: "%@ subsessions for %@"
            case .childThreadCount: "Subsessions · %lld"
            case .unreadChildThreads: "Has unread subsessions"
            case .contentCopyResponse: "Copy Response"
            case .contentCopyFullResponse: "Copy the full response to the clipboard"
            case .contentRunError: "An error occurred during the run"
            case .contentFollowup: "Follow-up Instruction"
            case .contentFileNotFound: "File not found"
            case .contentFileUnreadable: "Unable to read the file"
            case .contentPreview: "Preview"
            case .contentImageUnreadable: "Unable to read the image"
            case .contentShowFinder: "Show in Finder"
            case .contentOpen: "Open"
            case .contentFileOpenError: "Unable to open the file"
            case .contentAllowlist: "Allowlist"
            case .contentApprovedTurn: "Approved for this turn"
            case .contentModelApproval: "Model"
            case .approvalOutcomeUnknown: "An approved operation has an unknown outcome. Check the actual result before resolving each request."
            case .approvalSendBlocked: "Cannot send because an approved operation has an unknown outcome. Open “Review outcomes” at the top of the session. Verify each result before choosing “Confirm and resolve”, then send your message again."
            case .approvalReview: "Review outcomes"
            case .approvalConfirmTitle: "Have you checked the operation outcome?"
            case .approvalConfirmMessage: "Resolve this request only after checking the actual outcome. The session will not restart automatically."
            case .approvalConfirmAction: "Confirm and resolve"
            case .approvalAuditModel: "Model"
            case .approvalAuditLatency: "Latency"
            case .approvalAuditOutcome: "State"
            case .approvalAuditCommand: "Command"
            case .approvalAuditTime: "Time"
            case .approvalAuditReason: "Reason"
            case .approvalReasonAllowed: "Allowed"
            case .approvalOutcomeRecorded: "Decision recorded"
            case .approvalOutcomeSent: "Response sent"
            case .approvalOutcomeCompleted: "Completed"
            case .approvalOutcomeManual: "Manual review"
            case .approvalOutcomeJudging: "Judging"
            case .approvalOutcomeResolving: "Sending response"
            case .contentReadOnly: "Read-only"
            case .contentApprovalRequired: "Approval Required"
            case .contentPermissionRequest: "Permission Request"
            case .contentApprovalTimedOut: "Approval timed out"
            case .contentApprovalClosed: "Approval request closed"
            case .contentSendingResponse: "Sending response…"
            case .contentUnanswered: "Unanswered"
            case .contentCode: "code"
            case .contentCopy: "Copy"
            case .contentCopyCode: "Copy code to the clipboard"
            case .contentPlan: "Plan"
            case .contentShowFewer: "Show Fewer"
            case .contentCommand: "Command"
            case .contentTarget: "Target"
            case .contentReplacement: "Replacement"
            case .contentContents: "Contents"
            case .contentOutput: "Output"
            case .contentCopyOutput: "Copy Output"
            case .contentRawData: "Raw Data"
            case .contentInput: "Input"
            case .contentWorking: "Working"
            case .contentAwaitingApproval: "Awaiting Approval"
            case .contentNeedPermission: "The run ended because required permission wasn’t granted"
            case .contentWaitingHelp: "This session is awaiting approval. Select it to respond."
            case .contentApprovalRequest: "Approval Request"
            case .contentDismissPopup: "Dismiss this pop-up"
            case .contentCurrentlyOpen: "Currently open session"
            case .contentOpenSession: "Open this session"
            case .contentApprove: "Allow once"
            case .allowThisTurn: "Allow for this turn"
            case .allowAlways: "Always allow"
            case .contentDeny: "Deny once"
            case .contentAddAllowlist: "Add to Allowlist"
            case .contentClose: "Close"
            case .contentFullApproval: "Full approval request"
            case .contentCommandsAllow: "Commands to Allow"
            case .contentExactMatches: "From the next turn, all projects on this machine allow exact matches after normalizing argument quotes and spacing. Commands with substitutions or redirects still require individual approval."
            case .contentAdded: "Added"
            case .contentCancel: "Cancel"
            case .contentAdding: "Adding…"
            case .contentAdd: "Add"
            case .contentCoreStatus: "Core Status"
            case .contentRefresh: "Refresh"
            case .contentStateDirectory: "State directory"
            case .contentMachineID: "Machine ID"
            case .contentVersion: "Version"
            case .contentThreads: "Sessions"
            case .contentRunningThreads: "Running sessions"
            case .contentConfigured: "Configured"
            case .contentNotConfigured: "Not configured"
            case .contentHeld: "Held"
            case .contentNotHeld: "Not held"
            case .contentCoreStatusHelp: "If the GUI and CLI show different sessions, run shiori status and compare its state directory with the one above."
            case .contentCoreStatusError: "Unable to get core status"
            case .quotaLow: "Low"
            case .quotaExhausted: "Exhausted"
            case .quotaStale: "Stale"
            case .quotaUnknown: "Quota unknown"
            case .quotaPaused: "Quota exhausted for the selected model. Sending and queue processing are paused."
            case .contentSelectedModel: "the selected model"
            case .contentQuotaHelp: "Show details and refresh the quota"
            case .contentRefreshing: "Refreshing…"
            case .contentAIQuotas: "AI Quotas"
            case .contentRefreshFailed: "Refresh failed. Showing the last known values."
            case .contentNoQuotaHistory: "No quota history yet"
            case .contentAIQuotasAccessibility: "AI quotas"
            case .contentQuotaLoadError: "Couldn’t load quota data"
            case .contentIneligible: "Ineligible"
            case .contentNoQuota: "No quota"
            case .contentRemainingQuota: "Remaining quota"
            case .contentWeekly: "Weekly"
            case .contentMonthly: "Monthly"
            case .contentUnknownWindow: "Unknown window"
            case .contentElapsed: "Elapsed"
            case .contentAddProject: "Add Project"
            case .contentProjectSettings: "Project Settings"
            case .contentProjectName: "Project name"
            case .contentWorkingDirectory: "Working directory"
            case .contentChoose: "Choose…"
            case .contentAdditionalDirs: "Additional directories (passed via --add-dir to Codex, Antigravity, Claude, and Grok Build)"
            case .contentNone: "None"
            case .contentRemoveDir: "Remove from additional directories"
            case .contentChooseAdditional: "Choose Additional Directory…"
            case .contentUnregisterProject: "Unregister Project"
            case .contentSave: "Save"
            case .contentUnregisterQuestion: "Unregister this project?"
            case .contentUnregister: "Unregister"
            case .contentThreadsRemain: "Your sessions and local files will remain available."
            case .contentRenameSession: "Rename Session"
            case .contentSessionName: "Session name"
            case .contentLoadingModels: "Loading models…"
            case .contentNoModels: "No models"
            case .contentModel: "Model"
            case .contentChooseModel: "Choose a model"
            case .contentFilterModels: "Filter models…"
            case .contentClearFilter: "Clear filter"
            case .contentNoMatchingModels: "No matching models"
            case .contentRecentModels: "Recent Models"
            case .contentAllModels: "All Models"
            case .contentHandoffStandardHelp: "Add a turn to the parent session so the current provider can write a handoff note."
            case .contentQuickHandoff: "Quick Handoff"
            case .contentContinueProvider: "Continue with Another Provider"
            case .contentStop: "Stop"
            case .contentStopHandoffHelp: "Stop writing the note. You can run the handoff again to continue without it."
            case .contentPreparingHandoff: "Preparing and sending the handoff…"
            case .contentMode: "Mode"
            case .contentHandoffMode: "Handoff Mode"
            case .contentProvider: "Provider"
            case .contentRecentTurns: "Recent Turns to Include"
            case .contentEffort: "Effort"
            case .contentDestinationModel: "the destination model"
            case .contentMemoModel: "the model writing the handoff note"
            case .contentNextInstructionOptional: "Next Instruction (Optional)"
            case .contentNextInstruction: "Next Instruction"
            case .contentBlankReuse: "Leave this blank to reuse the request from the last unfinished turn."
            case .contentBlankContinue: "Leave this blank to continue with the recent conversation."
            case .contentDiscard: "Discard"
            case .contentDiscardHandoff: "Discard the handoff in progress"
            case .contentStartQuick: "Start Quick Handoff"
            case .contentContinue: "Continue"
            case .contentProject: "project"
            case .contentActivitySummary: "Activity · %@"
            case .contentTools: "%lld tools"
            case .contentResetsAt: "Resets at %@"
            case .contentAutoApproved: "Automatically approved (%@): %@"
            case .contentAnswered: "Answered · %@"
            case .contentShowMore: "Show %lld More"
            case .contentShowMoreFiles: "Show %lld More"
            case .contentFileChanges: "%lld files changed or selected for editing"
            case .contentFilesChanged: "%lld files changed"
            case .contentFilesSelected: "%lld files selected for editing"
            case .contentRunningCount: "%lld running"
            case .contentThreadsRunning: "%lld sessions are running"
            case .contentThreadsApproval: "%lld sessions are awaiting approval. Open a session to respond."
            case .contentOneRunning: "1 session is running"
            case .contentOneApproval: "1 session is awaiting approval. Open it to respond."
            case .contentCoreThreads: "This machine %lld / Other machines %lld / Archived %lld"
            case .contentCoreLog: "Core log (last %lld lines)"
            case .contentQuotaExhausted: "The quota for %@ is exhausted. You can’t run it."
            case .contentQuotaRemains: "Low · %@ of the quota for %@ remains."
            case .contentQuotaLeft: "%@ left"
            case .contentQuotaUpdated: "Updated %@"
            case .contentQuotaRowLeft: "%@ left"
            case .contentResetsDate: "Resets %@ (%@)"
            case .contentResets: "Resets %@"
            case .contentWindowRemains: "%@ of the window remains"
            case .contentModelLabel: "Model: %@"
            case .contentQuickModeHelp: "Pass the most recent %lld turns to the new provider without requesting a handoff note."
            case .contentQuickCreate: "Create a new session and automatically send up to %lld recent turns from “%@”."
            case .contentHandoffCreate: "Create a new session with context from “%@” and send the first message automatically."
            case .contentWritingHandoff: "Writing a handoff note in the parent session… (%@)"
            case .toolPending: "Pending"
            case .toolFailed: "Failed"
            case .contentFailedTools: "Failed (%lld): %@%@"
            case .contentAndMore: " and %lld more"
            case .sharedXHigh: "XHigh"
            case .sharedMax: "Max"
            case .sharedOneImage: "1 image"
            case .sharedImages: "%lld images"
            case .sharedOneTextAttachment: "1 text attachment"
            case .sharedTextAttachments: "%lld text attachments"
            case .sharedOneAttachment: "1 attachment"
            case .sharedAttachments: "%lld attachments"
            case .sharedOneCommandSearch: "1 command or search"
            case .sharedCommandSearches: "%lld commands or searches"
            case .sharedOneError: "1 error"
            case .sharedErrors: "%lld errors"
            case .sharedFilesMore: "%@ and %lld more"
            case .storePollFailure: "Couldn't reach the core after %lld consecutive attempts. The information shown may be out of date."
            case .storeNotificationError: "Error: %@ (%@)"
            case .storeTaskFailed: "Task failed (%@)"
            case .storeTaskCompleted: "Task completed (%@)"
            case .storeDaemonMismatch: "The daemon's state directory or capabilities don't match. Run shiori daemon status for details."
            case .storeDaemonVersionMismatch: "The daemon (%@) and the bundled core (%@) have different versions. Run shiori daemon status to find the executable, then run shiori daemon stop, update the binary, and run shiori daemon start."
            case .storeNotConnected: "Not connected to the server."
            case .storeHandoffDestinationQuota: "The destination model has no quota remaining for the handoff."
            case .storeHandoffParentQuota: "The parent session's model has no quota remaining and can't write a handoff note."
            case .storeHandoffNoteFailed: "Couldn't create a handoff note. The handoff continued without it."
            case .storeHandoffDraftFailed: "Couldn't send the handoff draft: %@"
            case .storeNewDraft: "New draft (%@)"
            case .storeApprovalRequired: "Approval required"
            case .storeReviewThread: "Open the session to review."
            case .storeSaveDraftSessionOpen: "Couldn't save the draft. The current session is still open."
            case .storeInspectThread: "%@\nInspect with: shiori show %@ --json"
            case .storeSaveCurrentDraft: "Couldn't save the current draft."
            case .storeModelsFailed: "Some models couldn't be loaded (%@)."
            case .storeConnectCore: "Couldn't connect to the core."
            case .storeEmptyResponse: "The response was empty."
            case .storeQuotaFailed: "Couldn't load quota information."
            case .storeConfirmDraft: "Couldn't confirm that the draft was saved."
            case .storeSaveDraftError: "Couldn't save the draft: %@"
            case .storeCheckDraftSaved: "Check whether the draft was saved: %@"
            case .storeUnsaved: "Unsaved…"
            case .storeDraftRevisionFailed: "Couldn't load the draft revision."
            case .storeSentFetchFailed: "Sent. Couldn't fetch the latest state."
            case .storeSettingsSaveFailed: "Couldn't save the settings. The message wasn't sent."
            case .storeEnterSessionName: "Enter a session name."
            case .storeSaveDraftFailed: "Couldn't save the draft."
            case .storeArchiveCanceled: "Archive canceled because the draft couldn't be saved."
            case .storeSelect: "Select"
            case .storeDaemonLost: "Lost the connection to the daemon. Check whether your changes were saved and your message was sent before reconnecting."
            case .storeNotificationTitle: "%@ (%@)"
            case .sharedAwaitingApproval: "Awaiting approval"
            case .sharedLow: "Low"
            case .sharedMedium: "Medium"
            case .sharedHigh: "High"
            case .sharedHandoffStandard: "Standard (write a handoff note)"
            case .sharedHandoffQuick: "Quick (use recent turns)"
            case .sharedHandoffAgy: "Antigravity can't generate a handoff note automatically."
            case .sharedHandoffLimit: "The parent reached its usage limit, so Quick Handoff was selected."
            case .sharedWaitingCrit: "Waiting for crit review"
            case .sharedRunningTool: "Running %@"
            case .sharedCritStopped: "The turn stopped while waiting for a crit review."
            case .sharedCritCommand: " Run crit comments --session %@ to read the comments."
            case .sharedCritFile: " The final result is in %@."
            case .sharedPermissionRequest: "Permission Request"
            case .sharedUsageFull: "Usage: %@/%@ (%lld%%)"
            case .sharedUsage: "Usage: %@"
            case .sharedContinuedIn: "Continued in: %@%@"
            case .sharedContinuedFrom: "Continued from: %@"
            case .sharedMore: " (and %lld more)"
            case .sharedChanged: "Changed"
            case .sharedEditTarget: "Edit target"
            case .sharedFiles: "%lld files"
            case .sharedSearch: "Search"
            case .sharedRead: "Read"
            case .sharedTool: "tool"
            case .sharedAdded: "Added"
            case .sharedDeleted: "Deleted"
            case .sharedMoved: "Moved"
            case .sharedCreateSummary: "Create request summary"
            case .sharedEditSummary: "Edit request summary"
            case .sharedImageInvalid: "Couldn't load the image"
            case .sharedImageTooMany: "You can attach up to four images at a time"
            case .sharedImageTooLarge: "The message and attachments exceed the 1 MiB limit"
            case .sharedUnavailable: "Unavailable"
            case .sharedNewProjectError: "Couldn't retrieve the new project"
            case .sharedUpdatedProjectError: "Couldn't retrieve the updated project"
            case .sharedRequestTooLarge: "The request exceeds the 1 MiB limit"
            case .sharedInvalidRPC: "Invalid RPC response"
            case .encounteredError: "Shiori encountered an error"
            case .tryRestarting: "Try Restarting"
            case .startingShiori: "Starting Shiori…"
            case .errorTitle: "Error"
            case .ok: "OK"
            case .cancelAction: "Cancel"
            case .deleteThread: "Delete Session"
            case .unregister: "Unregister"
            case .switchProvider: "Switch Provider"
            case .deleteThreadInfo: "This removes the session and its draft from the app. Earlier messages can remain in local history."
            case .unregisterInfo: "Your sessions and local files will remain available."
            case .switchProviderInfo: "Your next message will start a new session with up to three recent turns. Your conversation history will still appear here."
            case .searchThreadsPlain: "Search sessions"
            case .searchThreadsEllipsis: "Search sessions…"
            case .clearSearch: "Clear search"
            case .collapseAllProjects: "Collapse all projects"
            case .expandAllProjects: "Expand all projects"
            case .noMatchingThreads: "No matching sessions"
            case .noThreadsYet: "No sessions yet"
            case .addProject: "Add Project"
            case .addProjectHelp: "Add a project"
            case .newDraftTitle: "New Draft"
            case .newDraftShortcut: "New draft (%@)"
            case .hasUnreadThreads: "Has unread sessions"
            case .expand: "Expand"
            case .collapse: "Collapse"
            case .reorderPinnedProjects: "Drag to reorder pinned projects"
            case .unpin: "Unpin"
            case .pin: "Pin"
            case .projectSettings: "Project settings"
            case .registerProject: "Register as a project"
            case .openFinder: "Open in Finder"
            case .projectSettingsMenu: "Project Settings…"
            case .unregisterProjectMenu: "Unregister Project…"
            case .registerProjectMenu: "Register as Project…"
            case .noThreads: "No sessions"
            case .showFewer: "Show Fewer"
            case .collapseArchive: "Collapse archive"
            case .expandArchive: "Expand archive"
            case .pinned: "Pinned"
            case .reorderPinnedThreads: "Drag to reorder pinned sessions"
            case .unread: "Unread"
            case .waitingManualResume: "Waiting for manual resumption"
            case .interruptedShutdown: "Interrupted by an unexpected shutdown"
            case .hasUnreadSubsessions: "Has unread subsessions"
            case .unresolvedHandoff: "Unresolved"
            case .handedOffTo: "Handed off to another provider"
            case .handedOffFrom: "Session handed off from another provider"
            case .renameEllipsis: "Rename…"
            case .openWorkingFinder: "Open Working Directory in Finder"
            case .restoreArchive: "Restore from Archive"
            case .deleteThreadEllipsis: "Delete Session…"
            case .resizePreview: "Drag to resize the preview"
            case .previewWidth: "Preview width"
            case .openAction: "Open"
            case .dismissBanner: "Dismiss banner"
            case .dismissNotification: "Dismiss notification"
            case .checkStatus: "Check Status"
            case .dismissCoreWarning: "Dismiss core warning"
            case .retry: "Retry"
            case .couldNotOpenThread: "Couldn’t open the session"
            case .loadingThread: "Loading session…"
            case .startConversationShiori: "Start a conversation in Shiori"
            case .selectThread: "Select a session"
            case .chooseFolderInstruction: "Choose a working folder and send an instruction to an agent."
            case .openConversationInstruction: "Open a conversation from the sidebar or start a new one."
            case .status: "Status"
            case .showCoreStatus: "Show the state directory, machine ID, and core warnings"
            case .aiQuotasTitle: "AI Quotas"
            case .showQuotas: "Show remaining quotas for AI services"
            case .settingsTitle: "Settings"
            case .openSettings: "Open settings (%@)"
            case .shortcuts: "Shortcuts"
            case .showShortcuts: "Show keyboard shortcuts"
            case .startConversation: "Start a conversation"
            case .sendFirstMessage: "Send your first message using the field below."
            case .openDestination: "Open the destination session"
            case .openSource: "Open the source session"
            case .loadEarlierTurns: "Load earlier turns"
            case .previousPrompt: "Previous prompt"
            case .nextPrompt: "Next prompt"
            case .retentionExpired: " · Retention period expired"
            case .oneDayRemaining: " · Deletes in 1 day"
            case .remoteReadOnly: "Session from another machine · Read-only"
            case .restore: "Restore"
            case .fast: "Fast"
            case .renameSessionHelp: "Rename session (%@)"
            case .renameSession: "Rename session"
            case .readOnly: "Read-only"
            case .handOff: "Hand Off"
            case .handoffHelp: "Continue this conversation with another provider"
            case .archiveTitle: "Archive"
            case .threadActions: "Session Actions"
            case .threadActionsHelp: "Session actions"
            case .resume: "Resume"
            case .showSessions: "Show Sessions"
            case .sessionsManualResume: "Sessions to resume manually"
            case .dismissThisNotification: "Dismiss this notification"
            case .resumeAll: "Resume All"
            case .resumeFailed: "Automatic resumption failed. You can resume this session manually."
            case .dismissResume: "Dismiss resume banner"
            case .permissionEnded: "The run ended because required permission wasn’t granted."
            case .permissionContinue: "To continue, send an instruction in this session and answer the next approval request."
            case .quickHandoff: "Quick Handoff"
            case .quickHandoffHelp: "Pass the recent conversation to another provider without requesting a handoff note from the parent session"
            case .warningSandbox: "Run commands without sandboxing."
            case .warningSandboxApproval: "Run commands and perform file operations without sandboxing or approval."
            case .warningApproval: "Run commands and perform file operations without approval."
            case .workingDirectory: "Working directory"
            case .chooseWorkingFolder: "Choose Working Folder"
            case .chooseWorkingFolderHelp: "Choose a working folder"
            case .provider: "Provider"
            case .chooseProvider: "Choose a provider"
            case .switchProviderHelp: "Switch providers and continue with a fresh session context"
            case .reloadModels: "Reload Models"
            case .reloadModelsHelp: "Reload the model list"
            case .reasoningEffort: "Reasoning Effort"
            case .reasoningEffortHelp: "Reasoning effort"
            case .defaultValue: "Default"
            case .fastHelp: "Enable Fast mode for Codex (service_tier=fast)"
            case .enterMessage: "Enter a message…"
            case .queueWithAction: "Queue a follow-up, then choose “%@” to send it now…"
            case .queueFollowUp: "Queue a follow-up…"
            case .enterFollowUp: "Enter a follow-up instruction…"
            case .attachImage: "Attach Image"
            case .attachImageHelp: "Attach or paste an image"
            case .insertSkill: "Insert Skill"
            case .permissionMode: "Permission Mode"
            case .permissionNextMessage: "Changes apply to your next message and keep the conversation context."
            case .permissionLocked: "Permission mode is locked during a run"
            case .stop: "Stop"
            case .stopFromCLI: "Stop this run from the CLI that started it"
            case .stopShortcut: "Stop the run (%@)"
            case .draftSaved: "Draft Kept"
            case .saveDraft: "Save Draft"
            case .keepDraft: "Keep Draft"
            case .saveDraftHelp: "Keep this draft in the sidebar. Use New Draft (%@) to start another session."
            case .sending: "Sending…"
            case .queue: "Queue"
            case .send: "Send"
            case .queueSteerHelp: "Press %1$@ to queue for automatic delivery when the run finishes. Choose “%3$@” in the queue to send sooner. Press %2$@ for a new line."
            case .queueHelp: "Press %1$@ to queue for automatic delivery when the run finishes. Press %2$@ for a new line."
            case .sendHelp: "Press %1$@ to send or %2$@ for a new line."
            case .messageTooLarge: "Your message and attachments exceed the 1 MiB limit."
            case .now: "Now"
            case .sendingPaused: "Automatic sending paused"
            case .sendNext: "Send Next"
            case .oneAttachment: "1 attachment"
            case .applying: "Applying…"
            case .addToRun: "Add to Current Run"
            case .interruptAndSend: "Interrupt and Send"
            case .applyWhileRunning: "Add this instruction without interrupting the current run"
            case .interruptAndApply: "Interrupt the current run and send this instruction now"
            case .returnComposer: "Return to Composer"
            case .returnComposerHelp: "Return to the composer to edit"
            case .removeQueue: "Remove from Queue"
            case .removeQueueHelp: "Remove from the queue"
            case .permissionAnswerConflict: "The approval request changed. Check the session to see whether your answer was recorded."
            case .cannotAnswer: "You can’t answer this request from this app"
            case .working: "Working"
            case .thinking: "Thinking"
            case .expanded: "Expanded"
            case .collapsed: "Collapsed"
            case .hideRunMessages: "Hide messages from the current run"
            case .showRunMessages: "Show messages from the current run"
            case .reviewInstructions: "Review the diff in your browser and select Finish Review to resume."
            case .openReview: "Open Review"
            case .reviewInstructionsNoURL: "Select Finish Review in your browser to resume. If you need the review URL, run crit status in your terminal."
            case .currentRunMessages: "Current Run Messages"
            case .waitingMessages: "Waiting for messages from this turn."
            case .thought: "Thought"
            case .messageTitle: "Message"
            case .olderMessages: "Older Messages"
            case .newerMessages: "Newer Messages"
            case .missingFromList: "Missing from the list"
            case .subsessionStartFailed: "Couldn’t start the subsession"
            case .openSubsession: "Open subsession"
            case .deleteThreadQuestion: "Delete the session “%@”?"
            case .unregisterQuestion: "Unregister the project “%@”?"
            case .switchProviderQuestion: "Switch the provider from %@ to %@?"
            case .projectReorder: "Reorder pinned project %@"
            case .unpinNamed: "Unpin %@"
            case .pinNamed: "Pin %@"
            case .newDraftIn: "New draft in %@"
            case .showMore: "Show %lld More"
            case .archiveCount: "Archive (%lld)"
            case .archiveRetention: "Sessions are removed from Shiori %@ days after archiving."
            case .subsessionsFor: "%@ subsessions for %@"
            case .oneSubsession: "1 subsession"
            case .subsessionCount: "%lld subsessions"
            case .copySessionMenu: "Copy Session Number (%@)"
            case .archivePinnedQuestion: "Archive “%@”?"
            case .archivePinnedInfo: "Archiving this session will also unpin it."
            case .archiveDeletes: "Archive (deletes after %@ days)"
            case .incomingDraft: "New draft received: %@ (%@)"
            case .coreNotice: "Core: %@"
            case .daysRemaining: " · Deletes in %lld days"
            case .archivedWithExpiration: "Archived%@"
            case .copySessionHelp: "Copy session number (%@)\nFull ID: %@"
            case .copySessionLabel: "Copy session number %@"
            case .openFinderPath: "Open in Finder\n%@"
            case .moreDirectories: "%lld more"
            case .resumeOneFailed: "Couldn’t automatically resume %@ after an unexpected shutdown."
            case .resumeManyFailed: "Couldn’t automatically resume %lld sessions after an unexpected shutdown."
            case .resumeAttempts: "Auto-resume attempts: %lld/%lld"
            case .resetsAt: "Resets at %@"
            case .providerDisabled: "%@ (Disabled)"
            case .insertSkillHelp: "Insert a skill (type %@ for suggestions)"
            case .queuedCount: "Queued (%lld)"
            case .attachmentCount: "%lld attachments"
            case .historyUpdated: "History updated %@"
            case .runningTool: "Running %@"
            case .waitingReview: "Waiting for crit review"
            case .errorUsage: "Usage limit"
            case .errorAuth: "Authentication error"
            case .errorProvider: "Provider error"
            case .errorNetwork: "Network error"
            case .errorSandbox: "Permission denied"
            case .errorCanceled: "Canceled"
            case .errorInternal: "Internal error"
            case .errorUnknown: "Unknown error"
            case .effortLow: "Low"
            case .effortMedium: "Medium"
            case .effortHigh: "High"
            case .effortXHigh: "XHigh"
            case .effortMax: "Max"
            case .statusDraft: "Draft"
            case .statusRunning: "Running"
            case .statusAtSync: "At last sync · %@"
            case .statusIdle: "Idle"
            case .statusCompleted: "Completed"
            case .statusOutcomeUnknown: "Review approval outcome"
            case .statusStopped: "Stopped"
            case .statusAwaiting: "Awaiting Approval"
            case .statusNeedsPermission: "Stopped without approval"
            case .countRunning: "%lld running"
            case .oneThreadRunning: "1 session is running"
            case .threadsRunning: "%lld sessions are running"
            case .oneAwaitingApproval: "1 session is awaiting approval. Open it to respond."
            case .manyAwaitingApproval: "%lld sessions are awaiting approval. Open a session to respond."
            case .approvalDeniedHelp: "The run ended because required permission wasn’t granted"
            case .awaitingApprovalHelp: "This session is awaiting approval. Select it to respond."
            case .continuedIn: "Continued in: %@%@"
            case .continuedFrom: "Continued from: %@"
            case .andMore: " (and %lld more)"
            case .minutesAgo: "%lldm"
            case .hoursAgo: "%lldh"
            case .daysAgo: "%lldd"
            case .resolvedDaemon: "Resolved by the daemon."
            case .resolvedCore: "Resolved by the local core."
            case .resolvedPath: "Resolved: %@"
            case .checkingCLIs: "Checking provider CLIs…"
            case .reload: "Reload"
            case .providerExecutables: "Provider Executables"
            case .providerPathsInfo: "Enter an absolute CLI path to override the environment. Clear the field and save to restore the environment or default. Saving runs --version."
            case .serverName: "Server Name"
            case .toolName: "Tool Name"
            case .command: "Command"
            case .regularExpression: "Regular Expression"
            case .save: "Save"
            case .saved: "Saved"
            case .unsaved: "Unsaved"
            case .saving: "Saving…"
            case .settingsSaveFailed: "Could not save changes."
            case .approvalsInfo: "Starting with the next turn, matching requests will be approved automatically in every project on this Mac."
            case .loadingRules: "Loading approval rules…"
            case .loadingModes: "Loading default permission modes…"
            case .defaultModes: "Default Permission Modes by Provider"
            case .defaultModesInfo: "These defaults apply to new sessions and to subsessions or handoffs that use a different provider. If a parent uses read-only or plan mode, its child inherits read-only mode. Modes that bypass the sandbox are unavailable as defaults."
            case .newAPIKey: "New API Key"
            case .delete: "Delete"
            case .openCodeKey: "OpenCodeGo API Key"
            case .quotaConfigured: "Configured for checking OpenCodeGo quota."
            case .quotaCredentials: "The OpenCode CLI credentials file (~/.local/share/opencode/auth.json) is used when no key is configured."
            case .pairInstructions: "Connect your iPhone to the same Tailscale network. In Shiori on your iPhone, open Settings and select Scan QR Code."
            case .showPairQR: "Show Pairing QR Code"
            case .showNewQR: "Show New QR Code"
            case .creatingQR: "Creating QR code…"
            case .pairQRLabel: "Shiori Pairing QR Code"
            case .scanInstructions: "After scanning, tap Pair on your iPhone and approve the request on this Mac. The single-use code expires after 5 minutes."
            case .pairing: "Pairing"
            case .pairingEnableInfo: "Showing a QR code for the first time enables iPhone connections over Tailscale."
            case .loadingDevices: "Loading devices…"
            case .enablePhone: "Show a QR code to enable iPhone connections."
            case .noPairedDevices: "No paired devices."
            case .unnamedDevice: "Unnamed Device"
            case .revoke: "Revoke"
            case .reloadDevices: "Reload Devices"
            case .pairedDevices: "Paired Devices"
            case .revokeInfo: "Revoking a device immediately disconnects it. To reconnect, pair it again by scanning a new QR code from this Mac."
            case .remoteInfo: "Remote messages in approved projects use the Mac's provider settings. Remote runs exclude unrestricted permission modes."
            case .remotePermissions: "Remote Sending with Inherited Permissions"
            case .sendNtfy: "Send mobile notifications via ntfy"
            case .ntfyEndpoint: "ntfy Endpoint URL"
            case .includeProject: "Include project names in notifications"
            case .iphoneNotifications: "iPhone Notifications (ntfy)"
            case .notifySettingsInfo: "Settings are saved to local/config.json and take effect the next time the Shiori daemon starts."
            case .revokeQuestion: "Revoke this device's access?"
            case .revokeDeviceInfo: "%@ will be disconnected immediately. To reconnect, pair it again with a new QR code."
            case .lastConnectedPaired: "Last connected: %@ · Paired: %@"
            case .pairedAt: "Paired: %@"
            case .qrDisplayError: "Couldn't display the QR code. Try again."
            case .qrExpired: "The QR code has expired. Show a new code."
            case .pairingUnsupported: "The running Shiori daemon doesn't support enabling pairing from Settings. Start a newer daemon and try again."
            case .daemonConnectError: "Couldn't connect to the Shiori daemon. Start the daemon and try again."
            case .qrCreateError: "Couldn't create the QR code. Try again."
            case .preview: "Preview"
            case .openDefault: "Open in Default App"
            case .showFinder: "Show in Finder"
            case .openBrowser: "Open in Browser"
            case .copyLink: "Copy Link"
            case .fileNotFound: "File not found"
            case .rendered: "Rendered"
            case .source: "Source"
            case .copied: "Copied"
            case .copyText: "Copy Text"
            case .closePreview: "Close Preview"
            case .firstMB: "Showing the first 1 MB"
            case .imageUnreadable: "Couldn't read the image"
            case .previewUnsupported: "This file can't be previewed"
            case .fileUnreadable: "Couldn't read the file"
            case .previewFailed: "Couldn't load preview"
            case .previewLoading: "Loading preview…"
            case .peerCredentials: "Couldn't get socket peer credentials (errno=%lld)"
            case .peerUID: "The socket peer UID doesn't match"
            case .invalidConfig: "Invalid local/config.json"
            case .invalidDaemonConfig: "Invalid daemon configuration"
            case .daemonBoolean: "daemon.enabled must be a boolean"
            case .uiSocketPair: "Couldn't create the UI socket pair (errno=%lld)"
            case .socketCloexec: "Couldn't set FD_CLOEXEC on the socket pair (errno=%lld)"
            case .startCore: "Couldn't start the Shiori core: %@\nBinary: %@"
            case .coreExited: "The Shiori core exited unexpectedly (exit code %lld).%@"
            case .legacyState: "Found legacy agent-desk state. Run shiori migrate."
            case .coreVersion: "Couldn't determine the bundled core version"
            case .daemonStart: "shiori daemon start failed (exit code %lld)\n%@"
            case .socketPathLong: "Daemon socket path is too long: %@"
            case .createSocket: "Couldn't create a socket: %lld"
            case .connectDaemon: "Couldn't connect to the daemon at %@ (errno=%lld). Run shiori daemon status.%@"
            case .specifiedBinary: "Couldn't find the specified Shiori binary: %@"
            case .binaryInDir: "Couldn't find a Shiori binary in %@"
            case .bundledBinary: "Couldn't find the bundled Shiori binary"
            case .socketClosed: "The socket connection was closed"
            case .coreDisconnected: "The Shiori core isn't connected"
            case .invalidRequest: "Invalid RPC request"
            case .pendingRequest: "An RPC request with this ID is already pending"
            case .duplicateSocket: "Couldn't duplicate the socket"
            case .invalidFrame: "Invalid frame length: %lld"
            case .invalidResponse: "Invalid RPC response"
            case .socketWrite: "Couldn't write to the socket (errno=%lld)"
            case .connectionLost: "Lost the connection to the Shiori core"
            case .socketRead: "Couldn't read from the socket (errno=%lld)"
            case .modeAsk: "Ask every time"
            case .modeReads: "Auto-approve reads and previously allowed actions"
            case .modeSandbox: "Auto-approve within sandbox"
            case .modeDefaultPi: "Default (pi tool settings)"
            case .modeDefaultClaude: "Default (Claude settings)"
            case .modeDefaultCursor: "Default (Grok Build settings)"
            case .modeDefaultAgy: "Default (Antigravity settings)"
            case .modeDefaultCodex: "Default (Codex settings)"
            case .modePlan: "Plan only (plan)"
            case .modeEdits: "Auto-approve edits"
            case .modeAuto: "Automatic (auto)"
            case .modeTurbo: "Turbo (no sandbox, dangerous)"
            case .modeReadOnly: "Read only"
            case .modeWorkspace: "Write access within the workspace"
            case .modeFull: "Full access without sandbox (dangerous)"
            case .modeClaudePlan: "Read only (plan)"
            case .modeDontAsk: "Previously approved actions only (no prompts)"
            case .modeBypass: "Skip all approval prompts (dangerous)"
            case .modeCursorAsk: "Read only (ask)"
            case .modeForce: "Auto-approve everything (dangerous)"
            case .searchPlaceholder: "Project name, title, or #:ID"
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
            case .focusSessionList: "Focus Session List"
            case .focusMessages: "Focus Messages"
            case .nextUnread: "Go to Next Unread Session"
            case .language: "Language"
            case .system: "System"
            case .english: "English"
            case .japanese: "Japanese"
            case .settings: "Settings"
            case .close: "Close"
            case .display: "Display"
            case .autoArchive: "Auto-archive"
            case .archiveKeep: "Newest sessions to keep per directory"
            case .archiveHours: "Hours since last update"
            case .archiveInfo: "At the next check, Shiori archives sessions outside the newest group if they have been inactive for at least this long. Pinned, running, queued and read-only sessions are excluded."
            case .archiveLoadError: "Could not load auto-archive settings."
            case .editorColors: "Color themes"
            case .themeMovePanel: "Move panel"
            case .themeAutomatic: "Follow macOS"
            case .themeFixed: "Fixed"
            case .themeEditing: "Editing"
            case .themeLight: "Light"
            case .themeDark: "Dark"
            case .themeSearch: "Search themes"
            case .themeAppearance: "Appearance"
            case .themeAll: "All"
            case .themeShow: "Show"
            case .themeFavorites: "Favorites"
            case .themeRecent: "Recent"
            case .themeRemoveFavorite: "Remove from favorites"
            case .themeAddFavorite: "Add to favorites"
            case .loadPalette: "Load Base16 YAML…"
            case .invalidPalette: "Expected sixteen colors from base00 through base0F."
            case .keyboard: "Keyboard"
            case .notifications: "Notifications"
            case .computers: "Computers"
            case .peerReceive: "Receive"
            case .peerTargets: "Connections"
            case .peerAccess: "Projects"
            case .peerPhone: "iPhone Notifications"
            case .peerLocal: "This app is in local mode. These settings use the Shiori daemon. Start it with shiori daemon start, then reload. To use it for sessions too, enable daemon.enabled in local/config.json and reopen Shiori."
            case .peerIssue: "Issue Pairing Code"
            case .peerReplace: "This replaces the current code and cancels any pending pairing request."
            case .peerIssueInfo: "Share the URI privately with the other computer or scan the QR code on iPhone. Approve only requests you recognize."
            case .peerEnable: "Enable and Issue Code"
            case .peerEnableInfo: "Receiving is off. Enable connections on the Tailscale address and save this setting? Hiding the code does not disable receiving."
            case .peerHide: "Hide Code"
            case .peerCodeInfo: "Single use, valid for five minutes. Hiding the code does not invalidate it. A new code replaces it."
            case .peerURI: "Pairing URI"
            case .peerCopyURI: "Copy URI"
            case .peerPending: "Pairing Requests"
            case .peerNoPending: "No pending requests."
            case .peerExpires: "Expires"
            case .peerApprove: "Approve Pairing"
            case .peerDeny: "Decline"
            case .peerScope: "Access"
            case .peerExecute: "Execute"
            case .peerFull: "Full"
            case .peerScopeInfo: "Read only allows reading and copying history. Execute also allows running, queueing, stopping, archiving and previewing files in allowed projects, including sessions started elsewhere. Full also allows answering approval requests. Revoking access cannot erase copies."
            case .peerChangeScope: "Change Access"
            case .peerExecution: "Allow Remote Runs"
            case .peerExecutionInfo: "Devices with Execute or Full access can run, queue, stop, archive and preview files in allowed projects, including sessions started elsewhere."
            case .peerInherit: "Allow Inherited Permissions"
            case .peerInheritInfo: "Use this Mac’s provider settings for inherited permissions. This does not grant permission to start runs."
            case .peerNoProjects: "No projects available."
            case .peerDiscardDraft: "Discard the unsent prompt and handoff instructions to open the pairing form?"
            case .peerAddFromURI: "Add from Pairing URI"
            case .peerAdd: "Pair a Computer"
            case .peerAlias: "Local alias"
            case .peerDeviceName: "This Mac’s display name"
            case .peerPairHelp: "Enter a 1–64 character alias starting with an ASCII letter or digit, using letters, digits, dots, underscores or hyphens. The display name must be 1–128 UTF-8 bytes. Paste the other computer’s URI and approve there within five minutes."
            case .peerPairFailed: "Pairing failed. Check both computers and revoke any unconfirmed registration before pairing again."
            case .peerWaiting: "Waiting for approval on the other computer…"
            case .peerTarget: "Computer"
            case .peerSelect: "Select…"
            case .peerAtPair: "Access at pairing"
            case .peerCheck: "Check Connection"
            case .peerMismatch: "The remote identity changed. Check the registration before continuing."
            case .peerRemove: "Remove Connection"
            case .peerRemoveInfo: "Remove the local registration. This does not revoke the device on the other computer or erase imported history. Revoke access on the other computer separately."
            case .peerRun: "Run on Computer"
            case .peerProject: "Project"
            case .peerReadOnlyInfo: "Running requires Execute or Full access."
            case .peerRunInherit: "Inherit requires separate permission for this project on the other computer."
            case .peerSessions: "Sessions Owned by This Computer"
            case .peerEmptySessions: "No sessions on this computer."
            case .peerResult: "Latest Response"
            case .peerShortened: "This turn is shortened. Open it on the other computer for full details."
            case .peerNoResult: "No response yet."
            case .peerProblem: "Session created. Sending was not confirmed. Check this session before sending again."
            case .peerUnknown: "The outcome is unknown. Reload and check the session before trying again. Nothing was retried."
            case .peerAnswer: "Send Answer"
            case .peerAnswerInfo: "Only Full access can answer requests the session currently accepts."
            case .peerSync: "History Sync"
            case .peerAuto: "Automatic sync"
            case .peerPull: "Pull History Now"
            case .peerSyncInfo: "This Mac pulls all history, including other owners’ sessions. Copies cannot be recalled. For two-way sync, pair and enable sync on both computers."
            case .peerRepair: "If access was revoked, remove the connection and pair again. After repairing history with shiori doctor, re-enable sync or pull again."
            case .peerLast: "Last success"
            case .peerNever: "Never"
            case .peerImported: "Imported"
            case .peerBusy: "Syncing…"
            case .peerEnableSync: "Enable Automatic Sync"
            case .peerTimeout: "The request timed out. Reload to check its outcome."
            case .peerCancelInfo: "Canceling stops waiting. Check the result before repeating the operation."
            case .peerRuns: "Run"
            case .peerSessionList: "Sessions"
            case .peerSyncTab: "Sync"
            case .peerPickTarget: "Select a computer to check its current access, run a session or sync history."
            case .peerNoSync: "Sync status is unavailable. Reload to check the registration."
            case .peerOption: "Selected answer"
            case .peerCheckInfo: "Check the connection to refresh current access, projects and sessions."
            case .peerCurrent: "Current access"
            case .peerRecheck: "Check Session"
            case .peerSyncFailed: "Last error"
            case .peerHandoff: "Handoff"
            case .peerSource: "Source session"
            case .peerRecent: "Recent turns"
            case .peerNext: "Next instruction"
            case .peerReviewHandoff: "Preview handoff"
            case .peerAcceptHandoff: "Create draft on target"
            case .peerSendHandoff: "Send on target"
            case .peerSavedHandoffs: "Saved handoffs"
            case .peerCheckHandoff: "Check receipt"
            case .peerSnapshot: "Use the last synced copy, which may be out of date"
            case .peerOmitted: "Some content, such as older turns, attachments or generated instructions, was omitted."
            case .peerHandoffHint: "Choose a completed or stopped session. The preview is saved on this computer."
            case .peerHandoffWarning: "Check for sensitive text. Checkouts are not synced. Working in both sessions at once can cause conflicts."
            case .peerHandoffRecovery: "Check the receipt before continuing. Shiori won’t resend automatically."
            case .peerEnableWrites: "I updated all readers — enable receipt"
            case .peerDisableWrites: "Stop receiving handoffs"
            case .peerWrites: "Receive handoffs on this computer"
            case .peerWriterNote: "Update every CLI, daemon, desktop and iPhone app and verify your backups first. You cannot downgrade after the first shared link is written. Disabling receipt preserves existing links."
            case .peerPreviewStatus: "Preview only"
            case .peerMissingStatus: "Not received"
            case .peerPendingStatus: "Incomplete receipt"
            case .peerAcceptedStatus: "Draft created"
            case .peerSentStatus: "Sent"
            case .peerChangedStatus: "Changed. Review on the target computer."
            case .peerDeletedStatus: "Deleted"
            case .peerNewPreview: "Prepare another preview"
            case .peerLoadHandoffs: "Load saved handoffs"
            case .peerEmptyHandoffs: "No saved handoffs for this registration."
            case .peerChild: "Child session"
            case .peerCheckout: "Working directories"
            case .peerReady: "Enabled"
            case .peerOff: "Disabled"
            case .peerSyncWait: "A manual pull can take up to 30 minutes."
            case .deliveryInfo: "History flows one way from this computer to the device that pulls it. For two-way sync, pair and enable sync on both computers. Counts since daemon startup include retries and partial bytes. Total unknown. Import unconfirmed."
            case .deliveryActive: "Serving history"
            case .deliveryIdle: "No active history request"
            case .deliveryNone: "No history delivery data available"
            case .deliveryStats: "This computer → device · %@\nLast history access %@\nSent %llu batches · %llu B · Interrupted requests %llu · Failed requests %llu"
            case .peerCopyLimit: "Revoking disconnects the device. Previously copied history remains on the device. To reconnect, pair again with a new code."
            case .iphoneConnection: "iPhone Connection"
            case .permissionsApprovals: "Permissions"
            case .aiQuotas: "AI Quotas"
            case .providerCLIs: "Provider CLIs"
            case .sessionProviders: "Session providers"
            case .visibleQuotas: "Visible quotas"
            case .settingsCategories: "Settings Categories"
            case .fontFamily: "Font"
            case .textSize: "Text Size"
            case .shortcutPrefix: "Shortcut Prefix"
            case .prefixKey: "Prefix Key"
            case .notifyApproval: "Notify when approval is required"
            case .notifyCompletion: "Notify when tasks complete or fail"
            case .notifyDraft: "Notify about new drafts"
            case .newDraft: "New Draft"
            case .thread: "Session"
            case .searchThreads: "Search Sessions"
            case .rename: "Rename…"
            case .stopRun: "Stop Run"
            case .archive: "Archive"
            case .runningThreads: "Sessions are still running"
            case .quitConfirmation: "Quitting Shiori stops the providers that are currently running. Quit now?"
            case .quit: "Quit"
            case .cancel: "Cancel"
            }
        }
    }
}

extension UILanguage {
    public func liveProblem(_ reason: String) -> String {
        let ja = resolved() == .japanese
        switch reason {
        case "unpaired":
            return ja ? "未登録。所有者の端末をペアリングしてください。" : "Not paired. Pair the owner's machine."
        case "ambiguous":
            return ja ? "登録が複数あります。重複する接続を削除してください。" : "Multiple matches. Remove duplicate connections."
        case "offline":
            return ja ? "オフライン。所有者の端末とネットワークを確認してください。" : "Offline. Check the owner's machine and network."
        case "unauthorized":
            return ja ? "認証できません。所有者に接続許可を確認し、再ペアリングしてください。" : "Unauthorized. Check access with the owner and pair again."
        case "unsupported":
            return ja ? "未対応。両端末の Shiori を更新してください。" : "Unsupported. Update Shiori on both machines."
        case "mismatch":
            return ja ? "所有者または登録が一致しません。接続先を確認してください。" : "Owner or registration mismatch. Verify the target."
        case "archived":
            return ja ? "アーカイブ済み。所有者の端末で復元してください。" : "Archived. Restore the session on the owner's machine."
        case "scope":
            return ja ? "所有マシンで「実行」または「フル」を許可してください。承認への回答には「フル」が必要です。" : "Grant Execute or Full on the owning computer. Answers require Full."
        case "project":
            return ja ? "所有マシンの「コンピュータ」で、このプロジェクトのリモート実行を許可してください。" : "Allow remote execution for this project in Computers on the owner."
        case "mode":
            return ja ? "所有マシンで送信可能な権限モードを選ぶか、プロジェクトの権限継承を確認してください。" : "Choose a remote-compatible mode on the owner or check permission inheritance for this project."
        case "provider":
            return ja ? "プロバイダを利用できません。所有者の端末で設定を確認してください。" : "Provider unavailable. Check provider settings on the owner's machine."
        case "rewind":
            return ja ? "巻き戻し中。所有者の端末で巻き戻しを解消してください。" : "Rewind pending. Resolve it on the owner's machine."
        case "recovery":
            return ja ? "復旧が必要です。所有者の端末でセッションを確認してください。" : "Recovery required. Review the session on the owner's machine."
        case "worker":
            return ja ? "実行ワーカーを操作できません。所有者の端末で実行状況を確認してください。" : "Worker unavailable. Check the run on the owner's machine."
        case "no_turn":
            return ja ? "対象のターンがありません。最新の実行状況を確認してください。" : "No matching turn. Check the latest run."
        case "changed":
            return ja ? "状態が変わりました。最新のターンと操作内容を確認してください。" : "State changed. Review the latest turn and intended action."
        case "quota_exhausted":
            return ja ? "利用枠を使い切りました。所有マシンで残りの利用枠を確認してください。" : "Quota exhausted. Check the provider quota on the owner."
        case "capacity":
            return ja ? "同時実行の上限に達しました。実行中の処理が終わってから再度お試しください。" : "At capacity. Wait for a running operation to finish."
        case "request_too_large":
            return ja ? "指示が長すぎます。短くしてから送信してください。" : "Request too large. Shorten the prompt before sending."
        case "invalid":
            return ja ? "無効な操作です。入力と対象を確認してください。" : "Invalid operation. Check the input and target."
        default:
            return ja ? "結果を確認できません。再操作の前に所有者の端末で確認してください。" : "Unknown result. Check the owner's machine before acting again."
        }
    }

    public func liveAction(_ action: LiveOperation.Action) -> String {
        switch action {
        case .send: return UIString.send.text(self)
        case .enqueue: return resolved() == .japanese ? "キューに追加" : "Enqueue"
        case .stop: return UIString.stop.text(self)
        case .answer: return resolved() == .japanese ? "承認への回答" : "Approval response"
        }
    }
}
