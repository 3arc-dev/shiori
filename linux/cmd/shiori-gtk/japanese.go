package main

// English labels double as keys. Keep messages from the core and approvals
// in separate tables so free-form text is never translated as a control.
var japaneseUI = map[string]string{
	"Attachments":              "添付ファイル",
	"  ·  %dh %dm left":        "  ·  あと%d時間%d分",
	"Stale":                    "期限切れ",
	"Unknown":                  "不明",
	"No quota data available.": "利用枠の情報を取得できませんでした。",
	"Low  ·  %s":               "残りわずか  ·  %s",
	"Exhausted":                "残りなし",
	"Quota exhausted. Sending and queue processing are paused.": "利用枠がないため送信とキュー処理を停止中です。",
	"Input":                                    "入力",
	"Output":                                   "出力",
	"Waiting for crit review":                  "crit のレビュー待ち",
	"Finish the review in crit to continue.":   "crit でレビューを完了すると続行します。",
	"Failed tools  ·  %d":                      "ツールの失敗  ·  %d件",
	"Edit targets  ·  %d":                      "編集対象  ·  %d件",
	"Fork from latest reply":                   "最新の返信から分岐",
	"No completed reply is available to fork.": "分岐できる完了済みの返信がありません。",
	"Font":            "フォント",
	"Favorite":        "お気に入り",
	"All themes":      "すべてのテーマ",
	"Favorites":       "お気に入り",
	"Recent":          "最近使用",
	"Search themes":   "テーマを検索",
	"All appearances": "全外観",
	"Low contrast. Body text adjusted for readability.": "コントラストが低いため本文の色を調整しました。",
	"Select a fixed theme or edit the light and dark themes to follow your desktop. Preview with the arrow keys. Save to keep your choices.": "テーマを固定するか、ライトとダークのテーマを設定してデスクトップに合わせます。矢印キーでプレビューし、保存して反映してください。",

	"Rule syntax and examples":                         "ルールの書式と例",
	"Review the latest 100 approvals across sessions…": "全セッションの直近100件の承認を確認…",
	"Timeout must be 1–30 whole seconds. Minimum confidence must be 0.90–1.00. Risk is advisory.":         "タイムアウトは1〜30秒の整数、確信度の下限は0.90〜1.00で指定してください。リスクは参考情報です。",
	"HTTP reviewers use fixed messages. Policy notes are omitted.":                                        "HTTP の判定では固定メッセージを使います。ポリシーメモは送信しません。",
	"Global notes come first, followed by project notes. The reviewer receives the operation separately.": "全体のメモ、プロジェクトのメモの順に追加します。判定対象の操作は別の項目に入ります。",
	"Default prompt": "標準プロンプト",
	"The model changed elsewhere. Reopen the model picker.":                                                                            "別のクライアントでモデルが変更されました。モデル選択を開き直してください。",
	"Project exclusions changed. Reopen Settings and review the exclusions.":                                                           "プロジェクトの除外設定が変更されました。設定を開き直して除外内容を確認してください。",
	"Update the local daemon before saving reviewer settings.":                                                                         "判定の設定を保存するには、ローカルのデーモンを更新してください。",
	"Review destination changed. Reopen Settings and confirm the destination.":                                                         "判定先が変更されました。設定を開き直し、判定先を確認してください。",
	"Recent approvals across sessions":                                                                                                 "全セッションの最近の承認",
	"With these rules, %d displayed requests match.":                                                                                   "表示中のリクエストのうち %d 件がこのルールに一致します。",
	"Save an enabled session reviewer to organize suggested rules with AI.":                                                            "AI でルール候補を整理するには、セッションプロバイダによる判定を有効にして保存してください。",
	"Organizing sends eligible generated shell patterns to the saved reviewer %s. Review the changes and matches before adding rules.": "整理すると、条件を満たすシェルルール候補を保存済みの判定先 %s に送信します。変更内容と一致する履歴を確認してから追加してください。",
	"Restore original":                     "整理前に戻す",
	"Organize with AI":                     "AI で整理",
	"Choose at least two suggested rules.": "ルール候補を2件以上選んでください。",
	"No eligible changes.":                 "整理できる候補はありませんでした。",
	"Before":                               "変更前",
	"After":                                "変更後",
	"Review the changes, then check matches. Nothing has been saved.": "変更内容を確認し、一致する履歴を調べてください。まだ保存されていません。",

	"Low risk":                 "低リスク",
	"Medium risk":              "中リスク",
	"High risk":                "高リスク",
	"Confidence %.0f%%":        "確信度 %.0f%%",
	"Deny once":                "今回のみ拒否",
	"Always deny":              "常に拒否",
	"Pending approvals  ·  %d": "承認待ち  ·  %d 件",
	"Answer this request on the computer running the session.":                                                                                          "セッションを実行中のコンピュータで回答してください。",
	"The approval changed. Check the session before answering again.":                                                                                   "承認の状態が変わりました。もう一度回答する前にセッションを確認してください。",
	"Choose Review unresolved approvals, check for side effects, then Mark reviewed. Check the conversation and queue before sending your draft again.": "「未解決の承認を確認」で操作の影響を確認し、「確認済みにする」を選んでください。下書きの再送前に会話とキューを確認してください。",
	"The approval outcome was reviewed. Check the workspace before resuming.":                                                                           "承認した操作の結果は確認済みです。作業の状況を確認してから再開してください。",
	"The approval outcome is unknown. Check the workspace and provider for side effects.":                                                               "承認した操作の結果が不明です。作業環境とプロバイダで実際の処理結果を確認してください。",
	"Automatic resume was paused because Shiori exited while waiting for approval.":                                                                     "承認待ちの間に Shiori が終了したため、自動再開を一時停止しました。",
	"Automatic resume stopped after reaching the limit of %d attempts.":                                                                                 "自動再開の上限（%d回）に達したため、再試行を停止しました。",
	"The automatically resumed turn ended with an error.":                                                                                               "自動再開したターンでエラーが発生しました。",

	"Keyboard":                              "キーボード",
	"Restore defaults":                      "初期設定に戻す",
	"Next session":                          "次のセッション",
	"Previous session":                      "前のセッション",
	"Create project":                        "プロジェクトを作成",
	"New line":                              "改行",
	"Focus messages":                        "会話にフォーカス",
	"Focus session list":                    "セッション一覧にフォーカス",
	"Missing key":                           "キーを指定してください",
	"Repeated action":                       "操作が重複しています",
	"Unknown action":                        "不明な操作です",
	"Choose a prompt to review the rewind.": "巻き戻すプロンプトを選んでください。",
	"Use one key":                           "キーは1つだけ指定してください",
	"Invalid key %s":                        "キー %s は無効です",
	"%s is already assigned to %s":          "%s はすでに %s に割り当てられています",
	"Line %d (%s) — %s":                     "%d 行目（%s）— %s",
	"Using default shortcuts. ":             "初期設定のショートカットを使用します。",
	"One action per line. Combine ctrl, alt, super or shift with a key. Separate alternatives with spaces. Use none to disable a binding. Session actions follow the prefix.": "1行に1つの操作を指定します。ctrl、alt、super、shift とキーを組み合わせられます。複数の候補はスペースで区切り、無効にする場合は none を指定します。session の操作はプレフィックスの後に押します。",

	"Draft":                             "下書き",
	"Idle":                              "待機中",
	"Approval outcome unknown":          "承認結果が不明",
	"Ended without approval":            "承認されず終了",
	"Expand or collapse child sessions": "子セッションを展開・折りたたみ",
	"Show %d more":                      "あと %d 件表示",
	"Show fewer":                        "表示を減らす",
	"The run ended without approval. Send another instruction to continue.": "承認されずに実行が終了しました。続行するには次の指示を送信してください。",

	"Could not update the approval language. ": "承認の表示言語を更新できませんでした。",
	"%s quota remaining":                       "利用枠の残り %s",
	"%s left":                                  "残り %s",
	"Updated ":                                 "更新日時 ",
	"Retry":                                    "再試行",
	"Auto-archive":                             "自動アーカイブ",
	"Check local/auto-archive.json and reopen Settings.": "local/auto-archive.json を確認し、設定を開き直してください。",
	"Choose 1–1,000 sessions and 1–8,760 hours.":         "セッション数は 1〜1,000 件、時間は 1〜8,760 時間で指定してください。",
	"Keep the newest eligible sessions in each working directory. Older sessions must also be inactive for the minimum time. Pinned, running, queued, archived and read-only sessions are excluded.": "作業ディレクトリごとに新しいセッションを指定件数残します。それより古く、最終更新から指定時間を過ぎたものが対象です。ピン留め、実行中、キューあり、アーカイブ済み、読み取り専用のセッションは除きます。",
	"Sessions to keep": "残すセッション数",
	"Inactive hours":   "最終更新からの時間",
	"Applies at the next startup or hourly check. Lower limits can archive existing sessions sooner. By default, eligible archives are permanently deleted after 30 days.": "次回の起動時または毎時のチェックで反映します。値を下げると既存のセッションが早くアーカイブされることがあります。初期設定では、条件を満たすアーカイブは30日後に完全に削除されます。",
	"Check local/provider-paths.json and reopen Settings.": "local/provider-paths.json を確認し、設定を開き直してください。",
	"%s needs an absolute path to an executable file.":     "%s の実行ファイルを絶対パスで指定してください。",
	"Executable path":      "実行ファイルのパス",
	"Provider executables": "プロバイダの実行ファイル",
	"Use a trusted executable's absolute path without quotes or arguments. Saving runs --version. Clear a field to restore automatic lookup. Running processes keep their executable.": "信頼できる実行ファイルの絶対パスを、引用符や引数なしで指定してください。保存時に --version を実行します。空欄に戻すと自動検出されます。実行中のプロセスには影響しません。",
	"Automatic":         "自動検出",
	"Choose executable": "実行ファイルを選択",

	"\n\nWarning: %d previously denied requests also match. Narrow the rules to avoid allowing them.": "\n\n注意　過去に拒否したリクエストも %d 件一致します。許可しないようにルールを絞り込んでください。",

	"\nAccess at pairing: ":          "\nペアリング時の権限: ",
	"\nAccess: ":                     "\nアクセス権: ",
	"\nAdditional directories:\n":    "\n追加のディレクトリ:\n",
	"\nAnswer: ":                     "\n回答: ",
	"\nChange access from %s to %s.": "\nアクセス権を「%s」から「%s」に変更します。",

	"\nCheck the conversation and queue before sending again.": "\n再送信する前に会話とキューを確認してください。",

	"\nCommand:\n":  "\nコマンド:\n",
	"\nDevice ID: ": "\nデバイス ID: ",
	"\nDigest: ":    "\nダイジェスト: ",

	"\nDisconnect this device and remove its access. Copies of history cannot be recalled.": "\nこのデバイスを切断し、アクセス権を取り消します。複製済みの履歴は取り消せません。",

	"\nExpires ":                          "\n有効期限: ",
	"\nGrant %s access to this computer?": "\nこのコンピュータへの「%s」のアクセス権を付与しますか？",
	"\nHandoff: ":                         "\n引き継ぎ: ",
	"\nLast failure: ":                    "\n前回のエラー: ",
	"\nMachine ID: ":                      "\nマシン ID: ",
	"\nOwner: ":                           "\n所有コンピュータ: ",
	"\nPermissions: ":                     "\n権限: ",
	"\nProject ID: ":                      "\nプロジェクト ID: ",
	"\nProject: ":                         "\nプロジェクト: ",
	"\nPrompt:\n":                         "\nプロンプト:\n",
	"\nProvider: ":                        "\nプロバイダー: ",
	"\nRefresh to check sync status.":     "\n再読み込みして同期状態を確認してください。",

	"\nRemove this local registration and stop syncing. This does not revoke access on the other computer or erase copied history.": "\nこのコンピュータの登録を削除し、同期を停止します。相手側のアクセス権と複製済みの履歴は残ります。",

	"\nRequest ID: ": "\nリクエスト ID: ",
	"\nResets ":      "\nリセット日時：",
	"\nRevision: ":   "\nリビジョン: ",
	"\nSession ID: ": "\nセッション ID: ",
	"\nSource: ":     "\n引き継ぎ元: ",
	"\nSync in progress. Refresh to check progress.": "\n同期中です。再読み込みして進捗を確認してください。",
	"\nThis applies to all eligible paired devices.": "\n条件を満たすすべてのペアリング済みデバイスに適用されます。",
	"\nTurn ID: ": "\nターン ID: ",

	"\nUse Check in Saved handoffs to verify the result. Nothing is sent or retried automatically.": "\n「保存した引き継ぎ」で「確認」を押して結果を確認してください。自動で送信や再試行は行いません。",

	"\nUse Check to verify the result before continuing.": "\n続行する前に「確認」を押して結果を確認してください。",
	"\nWorking directory: ":                               "\n作業ディレクトリ: ",
	"\nWorktree: ":                                        "\nWorktree: ",
	"  (unresolved)":                                      "  （未解決）",
	"  ·  Approval":                                       "  ·  承認待ち",
	"  ·  Draft":                                          "  ·  下書き",
	"  ·  Failed":                                         "  ·  失敗",
	"  ·  Fork":                                           "  ·  フォーク",
	"  ·  Last seen ":                                     "  ·  最終接続: ",
	"Matches current rules":                               "現在のルールに一致",
	"Review selected (%d)…":                               "選択した%d件を確認…",
	"Previously denied, now matches these rules":          "以前に拒否した操作が現在のルールに一致します",
	"Select":          "選択",
	"  ·  Paired ":    "  ·  ペアリング日時: ",
	"  ·  Read only":  "  ·  読み取り専用",
	"  ·  Recovery":   "  ·  復旧",
	"  ·  Running":    "  ·  実行中",
	"  ·  Stopped":    "  ·  停止",
	"  ·  Subsession": "  ·  サブセッション",
	" Check the destination before trying again.": " 再試行する前に引き継ぎ先を確認してください。",

	" This will also stop runs started by the standalone core.": "単独起動したコアで実行中の処理も停止します。",

	"%.1f%% left":            "残り %.1f%%",
	"%.1f%% quota remaining": "利用枠の残り %.1f%%",

	"%d approvals  ·  %d matches  ·  %d previously denied matches": "承認履歴 %d 件  ·  一致 %d 件  ·  過去の拒否に一致 %d 件",

	"%d related sessions": "関連セッション %d 件",
	"%d tool events":      "ツールのイベント %d 件",

	"%s can bypass approvals or sandbox restrictions. Only continue in a trusted workspace.": "%s は承認やサンドボックスの制限を省略できます。信頼できる作業環境でのみ許可してください。",

	"%v / %v tokens":                    "%v / %v トークン",
	"%v tokens":                         "%v トークン",
	"0.90 to 1":                         "0.90 ～ 1",
	"1 to 30":                           "1 ～ 30",
	"1 tool event":                      "ツールのイベント 1 件",
	"2006-01-02 15:04:05":               "2006年1月2日 15:04:05",
	"A draft needs review. ":            "下書きの確認が必要です。 ",
	"A handoff is already in progress.": "すでに引き継ぎ中です。",

	"A pairing request is already pending. Finish it on the other computer first.": "承認待ちのペアリング申請があります。先に相手のコンピュータで手続きを完了してください。",

	"AI quotas":                  "AI 利用枠",
	"API base URL":               "API ベース URL",
	"About":                      "情報",
	"Absolute path":              "絶対パス",
	"Absolute working directory": "作業ディレクトリの絶対パス",
	"Access at pairing: ":        "ペアリング時の権限: ",
	"Access denied":              "アクセスが拒否されました",
	"Access the network":         "ネットワーク通信",
	"Access to this computer":    "このコンピュータへのアクセス",
	"Actions":                    "実行内容",
	"Actions (static analysis)":  "処理（静的解析）",
	"Activity":                   "アクティビティ",
	"Add a project":              "プロジェクトを追加",
	"Add computer":               "コンピュータを追加",
	"Add computer…":              "コンピュータを追加…",
	"Add directory":              "ディレクトリを追加",
	"Add rules to draft?":        "下書きにルールを追加しますか？",
	"Add to allowlist":           "許可リストに追加",
	"Add to current run":         "実行中の処理に追加",
	"Add to draft":               "下書きに追加",
	"Added to run":               "実行中に追加",
	"Additional directories  ·  one per line": "追加ディレクトリ（1行に1件）",

	"After the prefix, press Space to search, N for a new session, Shift+N for a project, B or F for navigation, or U for the next unread session.": "プレフィックスを離してから、Space で検索、N で新規セッション、Shift+N で新規プロジェクト、B / F で前後に移動、U で次の未読セッションに移動します。",

	"All projects":                 "すべてのプロジェクト",
	"Allow":                        "許可",
	"Allow exact commands":         "コマンドの完全一致で許可",
	"Allow external model review?": "外部モデルでの判定を許可しますか？",
	"Allow for this session":       "このセッションで許可",
	"Allow once":                   "今回のみ許可",
	"Allow project access?":        "プロジェクトへのアクセスを許可しますか？",
	"Allow review":                 "判定を許可",

	"Allow selected commands in all projects for future requests. This will not answer the current request.": "今後、選択したコマンドをすべてのプロジェクトで許可します。現在のリクエストには別途回答が必要です。",

	"Allow unrestricted defaults?":  "制限のない権限をデフォルトにしますか？",
	"Allow unrestricted execution?": "制限なしの実行を許可しますか？",
	"Allowed":                       "許可",
	"Allowed · Disable":             "許可済み · 無効にする",
	"Allowlist":                     "許可リスト",
	"Always allow":                  "常に許可",

	"An approved operation has an unknown outcome. Check the actual result before resolving each request.": "承認した操作の結果が不明です。実際の結果を確認してから個別に解決してください。",

	"Answer not confirmed. Check the refreshed request before retrying.\n": "回答の送信を確認できませんでした。再試行する前に再読み込み後の要求を確認してください。\n",

	"Answer sent.":                "回答を送信しました。",
	"Append to a file":            "ファイルに追記",
	"Apply":                       "適用",
	"Apply…":                      "適用…",
	"Approval  ·  ":               "承認  ·  ",
	"Approval history  ·  ":       "承認履歴  ·  ",
	"Approval history and rules…": "承認履歴とルール…",
	"Approval required":           "承認が必要です",
	"Approve":                     "承認",
	"Approve pairing?":            "ペアリングを承認しますか？",
	"Approve…":                    "承認…",
	"Archive":                     "アーカイブ",
	"Archive pinned session?":     "ピン留めしたセッションをアーカイブしますか？",
	"Archived session":            "アーカイブ済みのセッション",
	"Archiving this session also removes its pin.": "このセッションをアーカイブすると、ピン留めも解除されます。",
	"Ask every time":                              "毎回確認",
	"Attach images or text files":                 "画像またはテキストファイルを添付",
	"Attachment":                                  "添付ファイル",
	"Author’s comment":                            "作者のコメント",
	"Auto-approval":                               "自動承認",
	"Auto-approve edits":                          "編集を自動承認",
	"Auto-approve everything (dangerous)":         "すべて自動承認（危険）",
	"Automatic (auto)":                            "自動（auto）",
	"Automatic approval settings are invalid: %s": "自動承認の設定に誤りがあります（%s）。",
	"Automatic sync: %s  ·  %s\nLast success: %s": "自動同期: %s  ·  %s\n最終成功: %s",
	"Awaiting approval":                           "承認待ち",
	"Back":                                        "戻る",
	"Batches imported last pull: %d":              "前回の同期で取り込んだバッチ数: %d",
	"Batches imported so far: %d":                 "今回の同期で取り込んだバッチ数: %d",
	"Batch size %d exceeds %d bytes":              "バッチのサイズ（%d バイト）が上限の %d バイトを超えています。",
	"Browse":                                      "参照",
	"Browse skills":                               "スキルを表示",
	"Build":                                       "ビルド",
	"Busy":                                        "処理中です",
	"Cancel":                                      "キャンセル",
	"Cancel handoff":                              "引き継ぎをキャンセル",
	"Cancel pending handoff?":                     "保留中の引き継ぎをキャンセルしますか？",
	"Cancel pending handoff…":                     "保留中の引き継ぎをキャンセル…",
	"Cancelled":                                   "キャンセル済み",
	"Cannot identify this computer.":              "このコンピュータを識別できません。",
	"Change device access?":                       "デバイスのアクセス権を変更しますか？",
	"Check":                                       "確認",
	"Check Git status":                            "Git の状態を確認",
	"Check again":                                 "再確認",
	"Check connection…":                           "接続を確認…",

	"Check handoff %s before taking any further action. %s": "次の操作の前に引き継ぎ %s の状態を確認してください。%s",

	"Check matches…":     "一致を確認…",
	"Check status":       "状態を確認",
	"Check test results": "テスト結果の確認",

	"Check the child session before sending. No draft was acknowledged.": "下書きの保存を確認できませんでした。送信する前に子セッションを確認してください。",

	"Check the workspace and provider for side effects before marking a request reviewed. This will not restart the run.": "確認済みにする前に、作業環境とプロバイダで実際の処理結果を確認してください。実行は再開しません。",

	"Checking approval history…": "承認履歴を確認中…",
	"Checking connection…":       "接続を確認中…",
	"Checking handoff writes…":   "引き継ぎの書き込み設定を確認中…",
	"Checking…":                  "確認中…",

	"Checkouts are not synchronized. The two computers may edit files concurrently on different branches. Review the full prompt for secrets. A copy is saved locally.": "チェックアウトした内容は同期されません。両方のコンピュータで異なるブランチのファイルを同時に編集する場合があります。プロンプト全文に秘密情報が含まれていないことを確認してください。コピーはローカルに保存されます。",

	"Child session: ": "子セッション: ",

	"Child session: %s\nDraft generation: %d\nThis starts execution on the destination computer.": "子セッション: %s\n下書きの世代: %d\n引き継ぎ先のコンピュータで実行を開始します。",

	"Choose a directory": "ディレクトリを選択",
	"Choose a model":     "モデルを選択",

	"Choose a model or enter a valid model ID and select 1 to 50 turns.": "モデルを選ぶか有効なモデル ID を入力し、ターン数を 1～50 で指定してください。",

	"Choose a prompt with ↑ or ↓. Press Enter to review the rewind or Escape to cancel.": "↑ または ↓ で指示を選び、Enter で巻き戻しの内容を確認するか、Escape でキャンセルしてください。",

	"Choose an absolute directory.":             "絶対パスでディレクトリを選択してください。",
	"Choose an image or text file up to 32 MiB": "32 MiB 以下の画像またはテキストファイルを選んでください",
	"Choose local files to attach.":             "添付するファイルはローカルから選んでください。",
	"Choose model":                              "モデルを選択",

	"Choose the providers available for new sessions and handoffs. Existing sessions keep their provider.": "新規セッションや引き継ぎに使うプロバイダを選択します。既存のセッションのプロバイダは変わりません。",

	"Choose up to four files at a time.": "一度に選べるファイルは 4 件までです。",
	"Choose…":                            "選択…",
	"Clear":                              "クリア",
	"Click the diagram to enlarge":       "図をクリックして拡大",
	"Close":                              "閉じる",
	"Close preview":                      "プレビューを閉じる",

	"Closing a standalone window stops runs started by its core.": "単独起動のウィンドウを閉じると、このコアで実行中の処理は停止します。",

	"Color themes":                       "カラーテーマ",
	"Commit changes":                     "変更をコミット",
	"Completed":                          "完了",
	"Computer":                           "コンピュータ",
	"Computer details":                   "コンピュータの詳細",
	"Computer: ":                         "コンピュータ: ",
	"Computers":                          "コンピュータ",
	"Configure providers and appearance": "プロバイダと外観を設定",

	"Confirm that the last synced history may be out of date.": "最後に同期した履歴が最新でない可能性があることを確認してください。",

	"Connect to other computers":     "他のコンピュータに接続",
	"Connected  ·  Current access: ": "接続済み  ·  現在の権限: ",
	"Connecting…":                    "接続中…",
	"Contents unverified":            "内容未確認",

	"Continue %s in a child session. The next provider receives recent turns and your instruction, and runs in the same workspace.": "%s を子セッションで続けます。次のプロバイダは直近のターンと指示を受け取り、同じワークスペースで実行します。",

	"Continue your draft":    "下書きを続ける",
	"Copy":                   "コピー",
	"Copy draft text":        "下書きの本文をコピー",
	"Copy file path":         "ファイルパスをコピー",
	"Copy image":             "画像をコピー",
	"Copy prompt":            "指示をコピー",
	"Copy reply":             "回答をコピー",
	"Copy session link":      "セッションのリンクをコピー",
	"Copy session reference": "セッション参照をコピー",
	"Copy source":            "ソースをコピー",
	"Code":                   "コード",
	"Show source":            "ソースを表示",
	"Copy working directory": "作業ディレクトリをコピー",

	"Core %s\n%d sessions, %d on other machines\n\nState directory\n%s\n\nMachine ID\n%s": "コア %s\nセッション %d 件（他のマシン %d 件）\n\n状態ディレクトリ\n%s\n\nマシン ID\n%s",

	"Could not check the current rules. ":         "現在のルールを確認できませんでした。",
	"Could not compress the image to 160 KiB":     "画像を 160 KiB 以下に圧縮できませんでした",
	"Could not display the image.":                "画像を表示できませんでした。",
	"Could not generate a pairing code.":          "ペアリングコードを生成できませんでした。",
	"Could not reach the Shiori core. ":           "Shiori コアに接続できませんでした。",
	"Could not read pinned sessions. ":            "ピン留めしたセッションを読み込めませんでした。",
	"Could not render the pairing code.":          "ペアリングコードを表示できませんでした。",
	"Could not save desktop settings. ":           "デスクトップ設定を保存できませんでした。",
	"Could not update pinned sessions. ":          "ピン留めしたセッションを更新できませんでした。",
	"Create a draft on the destination computer?": "引き継ぎ先のコンピュータに下書きを作成しますか？",

	"Create a pairing URI in Computers on the other computer. Paste it here and approve the request there within five minutes.": "相手のコンピュータの「コンピュータ」でペアリング URI を発行してください。ここに貼り付け、5分以内に相手側で申請を承認してください。",

	"Create a pairing code?":                  "ペアリングコードを発行しますか？",
	"Create a pull request":                   "PR を作成",
	"Create code":                             "コードを発行",
	"Create draft":                            "下書きを作成",
	"Create pairing URI…":                     "ペアリング URI を発行…",
	"Create project  ·  Ctrl+Shift+N":         "新規プロジェクト  ·  Ctrl+Shift+N",
	"Credential configured for this endpoint": "この送信先の認証情報は設定済みです",
	"Credential updated.":                     "認証情報を更新しました。",

	"Ctrl+Q quits Shiori unless you choose it as the session prefix.": "Ctrl+Q は終了のショートカットです。セッションのプレフィックスに Ctrl+Q を選ぶと、プレフィックスとして使えます。",

	"Custom HTTPS":      "カスタム HTTPS",
	"Dark":              "ダーク",
	"Decision  ·  ":     "判定  ·  ",
	"Decision recorded": "判定を記録",
	"Default":           "デフォルト",

	"Default permission modes for new sessions. Existing sessions keep their current permissions.": "新規セッションのデフォルト権限です。既存のセッションの権限は変わりません。",

	"Default permissions":                  "デフォルトの権限",
	"Defaults saved.":                      "デフォルトを保存しました。",
	"Delete":                               "削除",
	"Delete session?":                      "セッションを削除しますか？",
	"Delete…":                              "削除…",
	"Denied":                               "拒否",
	"Deny":                                 "拒否",
	"Desktop notifications":                "デスクトップ通知",
	"Destination: ":                        "引き継ぎ先: ",
	"Diagram unavailable. Showing source.": "図を描画できないため、ソースを表示しています。",
	"Digest: %s\nFull prompt  ·  %d protobuf bytes": "ダイジェスト: %s\nプロンプト全文  ·  protobuf で %d バイト",
	"Directory":                             "ディレクトリ",
	"Disable":                               "無効にする",
	"Disable automatic sync":                "自動同期を無効にする",
	"Disabled":                              "無効",
	"Disabled by SHIORI_DISABLED_PROVIDERS": "SHIORI_DISABLED_PROVIDERS で無効化されています",
	"Discard and close":                     "破棄して閉じる",
	"Discard edits":                         "編集を破棄",

	"Discard edits to the rewound prompt and restore the previous conversation and draft.": "巻き戻した指示への編集を破棄し、以前の会話と下書きを復元します。",

	"Discard the pending handoff for this session.": "このセッションで保留中の引き継ぎを破棄します。",

	"Discard this queued prompt and its attachments. To keep editing it, choose Edit instead.": "キューの指示と添付ファイルを破棄します。内容を編集する場合は「編集」を選んでください。",

	"Discard unsaved changes?":      "未保存の変更を破棄しますか？",
	"Disconnected":                  "切断",
	"Dismiss":                       "閉じる",
	"Dismiss new draft":             "新規下書きの通知を閉じる",
	"Display":                       "表示",
	"Done":                          "完了",
	"Draft held until the run ends": "実行終了まで下書きを保持します",
	"Draft saved":                   "下書きを保存しました",
	"Edit":                          "編集",
	"Edit project":                  "プロジェクトを編集",
	"Edit rules for":                "編集するルールの対象",
	"Effort":                        "思考の深さ",

	"Eligible commands, tool names, arguments and policy notes may be sent to %s. Model approval can lift sandbox restrictions. Use only for trusted projects.": "対象のコマンド、ツール名、引数、判定方針の補足を %s に送信することがあります。モデルの承認によりサンドボックスの制限が解除されることがあります。信頼できるプロジェクトでのみ使ってください。",

	"Enable":          "有効にする",
	"Enable and pair": "有効にしてペアリング",
	"Enable another provider in Settings first.":        "先に設定で別のプロバイダを有効にしてください。",
	"Enable automatic sync?":                            "自動同期を有効にしますか？",
	"Enable automatic sync…":                            "自動同期を有効にする…",
	"Enable model review for unmatched operations":      "ルールに一致しなかった操作をモデルで判定",
	"Enable remote connections?":                        "リモート接続を有効にしますか？",
	"Enabled":                                           "有効",
	"Enable…":                                           "有効にする…",
	"Enlarge diagram":                                   "図を拡大",
	"Enter a prompt.":                                   "プロンプトを入力してください。",
	"Enter at least one rule.":                          "ルールを1つ以上入力してください。",
	"Enter the instruction for the receiving provider.": "引き継ぎ先のプロバイダへの指示を入力してください。",
	"Enter the next instruction.":                       "次の指示を入力してください。",

	"Enter to send  ·  Shift+Enter for a new line  ·  / for skills": "Enter で送信  ·  Shift+Enter で改行  ·  / でスキルを表示",

	"Exact commands added. Review the current approval separately.": "コマンドを完全一致ルールに追加しました。現在の承認リクエストは別途確認してください。",

	"Example command or tool operation":                    "テストするコマンドまたはツール操作",
	"Exclusions  ·  one regular expression per line":       "除外条件（1行に1つの正規表現）",
	"Execute or Full access is required to run a session.": "セッションの実行には「実行」または「フル」の権限が必要です。",

	"Execution lets devices with Execute or Full start sessions. Inheritance separately permits the provider’s inherited permissions. It does not grant execution access.": "リモート実行を許可すると、「実行」または「フル」のデバイスでセッションを開始できます。権限の継承を別途許可すると、プロバイダーの権限を引き継げます。継承だけでは実行は許可されません。",

	"Expected one shiori://session/<id> link.": "shiori://session/<id> のリンクを1つ指定してください。",

	"Expected six-digit RGB values for base00 through base0F": "base00 から base0F には6桁の RGB 値を指定してください",

	"Fast":      "高速",
	"Fast mode": "高速モード",

	"File previews require a local session in a registered project.": "ファイルのプレビューには、登録済みプロジェクトのローカルセッションが必要です。",

	"Finish saving or reviewing this draft first.": "先にこの下書きの保存または確認を完了してください。",

	"Finish saving the current draft before creating another session.": "現在の下書きを保存してから新しいセッションを作成してください。",

	"Finish the current run, queue or rewind first.": "先に現在の実行、キューの処理、巻き戻しを完了してください。",
	"Fit width":            "幅に合わせる",
	"Fixed theme":          "テーマを固定",
	"Follow desktop":       "デスクトップに従う",
	"Font size":            "文字サイズ",
	"Fork":                 "分岐先",
	"Fork from this reply": "この回答から分岐",
	"Forked conversation  ·  New messages start here": "分岐した会話  ·  ここから新しいメッセージが始まります",
	"Forked from": "分岐元",
	"Forward":     "進む",
	"Full access without sandbox (dangerous)": "サンドボックスなしでフルアクセス（危険）",
	"Hand off a session":                      "セッションを引き継ぐ",
	"Hand off and send":                       "引き継いで送信",
	"Hand off session":                        "セッションを引き継ぐ",
	"Hand off to another provider…":           "別のプロバイダに引き継ぐ…",
	"Hand off…":                               "引き継ぐ…",
	"Handed off from":                         "引き継ぎ元",
	"Handed off to":                           "引き継ぎ先",
	"Handoff: ":                               "引き継ぎ: ",
	"Have you updated all readers?":           "履歴を読み取るすべてのソフトウェアを更新しましたか？",

	"Hidden quotas are still refreshed and checked before sending. The last available values stay visible during a refresh.": "非表示の利用枠も更新し、送信前に確認します。更新中は前回取得した値を表示します。",

	"Hide code":                         "コードを隠す",
	"History %s: %s":                    "履歴 %s　%s",
	"History writes stopped for %s: %s": "履歴 %s の書き込みを停止しました。%s",
	"History: conflict":                 "履歴が競合しています。",
	"History: gap":                      "履歴に欠番があります。",
	"History: invalid":                  "履歴が正しくありません。",
	"I updated all readers — enable":    "すべて更新済み · 有効にする",

	"If access was revoked, remove the registration and pair again. After repairing history with shiori doctor, refresh and pull again. Re-enable automatic sync if it stopped.": "アクセス権が取り消された場合は、登録を削除して再度ペアリングしてください。shiori doctor で履歴を修復した後は、再読み込みして履歴を再取得してください。自動同期が停止している場合は再度有効にしてください。",

	"Image attachment":                                "添付画像",
	"Image exceeds 32 MiB or 64 megapixels":           "画像が 32 MiB または 6,400 万画素を超えています",
	"Image unavailable":                               "画像を表示できません",
	"Include the project name":                        "プロジェクト名を含める",
	"Inherit":                                         "継承",
	"Inherit project permissions remotely":            "リモートでプロジェクト権限を継承",
	"Install":                                         "インストール",
	"Install shiori beside shiori-gtk or on PATH: %w": "shiori を shiori-gtk と同じディレクトリか PATH の通った場所にインストールしてください（%w）。",
	"Interrupt and send":                              "中断して送信",
	"Interrupt and send…":                             "中断して送信…",
	"Interrupt this run?":                             "実行中の処理を中断しますか？",
	"Interrupted run":                                 "中断した実行",
	"Invalid Shiori session link":                     "Shiori のセッションリンクが正しくありません",
	"Invalid draft acknowledgement":                   "下書きの保存確認応答が不正です",
	"Invalid model ID.":                               "モデル ID が正しくありません。",
	"Invalid pairing response.":                       "ペアリングの応答が無効です。",
	"Invalid project approval rule on line %s":        "プロジェクトの許可ルールの %s 行目が正しくありません。",
	"Invalid queue acknowledgement":                   "キューの応答が正しくありません",
	"Invalid request":                                 "リクエストが正しくありません",
	"Invalid session reference":                       "セッション参照が正しくありません",
	"Jan 2":                                           "1月2日",
	"Jan 2, 15:04":                                    "1月2日 15:04",
	"Keep draft":                                      "下書きを保持",
	"Keep my edits":                                   "自分の編集内容を保持",

	"Keep the directory and all sessions. Remove the project from Shiori.": "Shiori からプロジェクトを削除します。ディレクトリとセッションはすべて残ります。",

	"Keep this single-use code private. It expires in five minutes.": "このコードは1回限り、5分間有効です。第三者に知られないようにしてください。",

	"Keyboard shortcuts":             "キーボードショートカット",
	"Language":                       "言語",
	"Latest reply":                   "最新の回答",
	"Light":                          "ライト",
	"Line %d not found  ·  %d lines": "%d 行目が見つかりません  ·  全 %d 行",
	"Load Base16 YAML…":              "Base16 YAML を読み込む…",
	"Loading computers…":             "コンピュータを読み込み中…",
	"Loading session…":               "セッションを読み込み中…",
	"Loading…":                       "読み込み中…",
	"Local alias":                    "接続先の別名",
	"Local core":                     "ローカルコア",
	"Local daemon":                   "ローカルデーモン",
	"Local script":                   "ローカルスクリプト",
	"Manual review":                  "手動確認",
	"Mark reviewed":                  "確認済みにする",
	"Mermaid diagram":                "Mermaid 図",
	"Mermaid source":                 "Mermaid のソース",
	"Message queued. Could not start the run. ": "メッセージをキューに入れましたが、実行を開始できませんでした。 ",
	"Min confidence":                     "確信度の下限",
	"Missing %s acknowledgement":         "%s の確認応答がありません",
	"Mobile notifications":               "モバイル通知",
	"Model":                              "モデル判定",
	"Model ID":                           "モデル ID",
	"Model review":                       "モデル判定",
	"Models":                             "モデル",
	"More than one session matches #:%s": "#:%s に一致するセッションが複数あります",
	"Move":                               "移動",
	"Name":                               "名前",
	"Name shown to the other computer":   "相手のコンピュータに表示する名前",
	"Never":                              "未実行",
	"New draft":                          "新規下書き",
	"New draft  ·  ":                     "新規下書き  ·  ",
	"New project":                        "新規プロジェクト",
	"New session":                        "新規セッション",
	"New session in %s":                  "%s で新規セッションを開始",
	"Next instruction":                   "次の指示",
	"Next instruction (required)":        "次の指示（必須）",
	"Next instruction. If blank: ":       "次の指示。空欄の場合：",
	"Next prompt":                        "次の指示",
	"Next prompt  ·  Alt+Down":           "次の自分の発言へ移動  ·  Alt+Down",
	"Next session  ·  Alt+Right":         "次のセッション  ·  Alt+Right",
	"Next unread":                        "次の未読",
	"Next unread session":                "次の未読セッション",
	"No active sessions":                 "アクティブなセッションはありません",

	"No completed or stopped sessions are available. Sessions owned by the destination cannot be handed off to it.": "完了または停止したセッションがありません。引き継ぎ先が所有するセッションは、そのコンピュータには引き継げません。",

	"No credential configured":                          "認証情報は未設定です",
	"No matching sessions":                              "一致するセッションはありません",
	"No matching skills or commands in this workspace.": "このワークスペースに一致するスキルやコマンドはありません。",

	"No model list available. You can enter a model ID manually.": "モデル一覧を取得できません。モデル ID を手入力できます。",

	"No paired devices":                    "ペアリング済みのデバイスはありません。",
	"No pending approvals.":                "承認待ちの要求はありません。",
	"No projects available.":               "利用できるプロジェクトがありません。",
	"No registered computers.":             "登録済みのコンピュータはありません。",
	"No registered projects":               "登録済みのプロジェクトはありません。",
	"No reply yet.":                        "まだ回答がありません。",
	"No saved handoffs for this computer.": "このコンピュータへの引き継ぎは保存されていません。",
	"No session matches #:%s":              "#:%s に一致するセッションはありません",
	"No sessions available.":               "利用できるセッションがありません。",
	"No unread sessions in this view.":     "この表示に未読セッションはありません。",
	"No visible quotas":                    "表示する利用枠はありません",
	"Not found":                            "見つかりません",
	"Notify about new drafts":              "新しい下書きを通知",
	"Notify when approval is required":     "承認が必要なときに通知",
	"Notify when tasks complete or fail":   "タスクの完了または失敗を通知",
	"Off":                                  "オフ",
	"Off · Allow…":                         "オフ · 許可…",
	"On":                                   "オン",

	"One rule per line. Start with shell, mcp or tool and a space. A regex must match the entire operation. Project rules extend the global list.": "1行に1つ、shell・mcp・tool のいずれかと半角スペースで始めてください。正規表現は操作全体に一致させます。プロジェクトのルールは共通ルールに追加されます。",

	"Only devices with Full access can answer an active request. Refresh the connection after changing access.": "受付中の要求に回答できるのは「フル」のアクセス権があるデバイスだけです。アクセス権の変更後は接続を再読み込みしてください。",

	"Only partially analyzed": "一部のみ解析",
	"Open":                    "開く",
	"OpenCode Go quota key":   "OpenCode Go 利用枠のキー",
	"Operation failed":        "操作に失敗しました",
	"Operation not supported": "対応していない操作です",
	"Optional model ID":       "モデル ID（任意）",
	"Other":                   "その他",
	"Other machines":          "他のマシン",
	"Pair again":              "もう一度ペアリングしてください",
	"Pair iPhone…":            "iPhone をペアリング…",
	"Paired devices":          "ペアリング済みのデバイス",
	"Pairing URI":             "ペアリング URI",

	"Pairing failed or the result is unknown. Check both computers and revoke any unconfirmed registration before pairing again.\n": "ペアリングに失敗したか、結果が不明です。両方のコンピュータを確認し、未確認の登録を取り消してから再度ペアリングしてください。\n",

	"Parent":                            "親セッション",
	"Paste a valid Shiori pairing URI.": "有効な Shiori のペアリング URI を貼り付けてください。",

	"Paste this URI into Add computer on the other computer, then approve the request here.": "相手のコンピュータの「コンピュータを追加」にこの URI を貼り付け、こちらで申請を承認してください。",

	"Pending":           "承認待ち",
	"Pending approvals": "承認待ちの要求",
	"Permanently delete %s “%s” and its pending messages?": "%s「%s」と保留中のメッセージを完全に削除しますか？",
	"Permissions":                 "権限",
	"Pin or unpin project":        "プロジェクトのピン留めを切り替える",
	"Pin session":                 "セッションをピン留め",
	"Pinned":                      "ピン留め",
	"Plan only (plan)":            "プランのみ（plan）",
	"Policy notes":                "判定方針の補足",
	"Potential secret":            "秘密情報の検出",
	"Prepare dependencies":        "依存関係の準備",
	"Prepare preview":             "プレビューを準備",
	"Preparing a handoff for %s…": "%s の引き継ぎを準備中…",

	"Preparing saves the full prompt on this computer for review. Nothing is transferred yet.": "プレビューを準備すると、確認用のプロンプト全文をこのコンピュータに保存します。この時点では転送しません。",

	"Preview image": "画像をプレビュー",

	"Preview requires a JPEG, GIF or PNG up to 64 megapixels.": "プレビューできるのは 6,400 万画素以下の JPEG、GIF、PNG 画像です。",

	"Preview unavailable":                           "プレビューを表示できません",
	"Previous prompt":                               "前の指示",
	"Previous prompt  ·  Alt+Up":                    "前の自分の発言へ移動  ·  Alt+Up",
	"Previous session  ·  Alt+Left":                 "前のセッション  ·  Alt+Left",
	"Previously approved actions only (no prompts)": "承認済みの操作のみ（確認なし）",
	"Project ID: ":                                  "プロジェクト ID: ",
	"Project access":                                "プロジェクト権限",
	"Project name":                                  "プロジェクト名",

	"Project notes follow global notes. Editing exclusions here replaces the global exclusions for this project.": "プロジェクトの補足は共通の補足に続けて適用されます。ここで除外条件を編集すると、このプロジェクトでは共通の除外条件を置き換えます。",

	"Project: ": "プロジェクト: ",
	"Projects":  "プロジェクト",
	"Prompt":    "プロンプト",
	"Prompt history  ·  Edit or send to use this prompt": "入力履歴  ·  この指示を使うには編集または送信してください",
	"Provider":                        "プロバイダ",
	"Provider CLIs":                   "プロバイダ CLI",
	"Provider default":                "プロバイダのデフォルト",
	"Provider model lists refreshed.": "プロバイダのモデル一覧を更新しました。",
	"Provider selection saved.":       "プロバイダの選択を保存しました。",
	"Provider, model and effort\n":    "プロバイダ、モデル、推論の強度\n",
	"Pull":                            "取得",

	"Pull copies all history from the other computer, including history owned by others. Copies cannot be recalled. For two-way sync, pair and enable sync on both computers.": "他の所有者の履歴を含む全履歴を相手のコンピュータから取り込みます。複製は取り消せません。双方向に同期するには双方でペアリングし、同期を有効にしてください。",

	"Pull history?":      "履歴を取得しますか？",
	"Pull now…":          "今すぐ履歴を取得…",
	"Pulling history…":   "履歴を取得中…",
	"Purpose":            "目的",
	"Push to the remote": "リモートに push",
	"Queue":              "キューに入れる",

	"Queue edit could not be confirmed. Check the queue before sending again. ": "キューの編集結果を確認できませんでした。再送信する前にキューを確認してください。 ",

	"Queued":             "キュー待ち",
	"Queued  ·  %d":      "キュー  ·  %d 件",
	"Quit":               "終了",
	"Quit Shiori?":       "Shiori を終了しますか？",
	"Quota key updated.": "利用枠のキーを更新しました。",
	"Read files":         "ファイルを読み込み",
	"Read only":          "読み取り専用",
	"Read only  ·  ":     "読み取り専用  ·  ",
	"Read only (ask)":    "読み取り専用（ask）",
	"Read only (plan)":   "読み取り専用（plan）",

	"Read-only allows reading and copying history. Execute also allows running, queueing, stopping, archiving and previewing files in permitted projects, including sessions started elsewhere. Full also allows answering approval requests. Only approve devices you recognize.": "「読み取り専用」では履歴を閲覧・複製できます。「実行」では許可済みのプロジェクトで、他の端末が開始したセッションを含め、実行・キュー追加・停止・アーカイブ・ファイルのプレビューもできます。「フル」では承認要求にも回答できます。心当たりのあるデバイスだけを承認してください。",

	"Receive handoffs on this computer": "このコンピュータで引き継ぎを受け取る",
	"Recent turns":                      "直近のターン数",
	"Reconnect":                         "再接続",
	"Reconnect to the local daemon and reopen Settings.": "ローカルの daemon に再接続し、設定を開き直してください。",
	"Record changes":                  "変更の記録",
	"Recover draft  ·  #:":            "下書きを復元  ·  #:",
	"Refresh":                         "再読み込み",
	"Refresh  ·  Ctrl+R":              "更新  ·  Ctrl+R",
	"Refresh connection and sessions": "接続とセッションを再読み込み",
	"Refresh models":                  "モデルを更新",
	"Refresh quotas":                  "利用枠を更新",
	"Refresh session":                 "セッションを再読み込み",
	"Refreshing…":                     "更新中…",
	"Registered ":                     "登録済み: ",
	"Related sessions":                "関連セッション",

	"Remote connections and mobile notifications require the daemon. Finish active runs and quit Shiori. If the user service is not installed, run shiori daemon install. Set daemon.enabled to true in local/config.json under the same state directory, keeping your other settings. Reopen Shiori.": "リモート接続とモバイル通知には daemon が必要です。実行中の処理を終えて Shiori を終了してください。ユーザーサービスが未導入なら shiori daemon install を実行します。同じ状態ディレクトリの local/config.json で他の設定を残したまま daemon.enabled を true にし、Shiori を開き直してください。",

	"Remote execution":       "リモート実行",
	"Remote session":         "リモートセッション",
	"Remove":                 "削除",
	"Remove attachment":      "添付を削除",
	"Remove computer?":       "コンピュータを削除しますか？",
	"Remove project?":        "プロジェクトを削除しますか？",
	"Remove queued message?": "キューのメッセージを削除しますか？",
	"Remove…":                "削除…",
	"Rename":                 "名前を変更",
	"Rename session":         "セッション名を変更",
	"Rename…":                "名前を変更…",
	"Rendering diagram…":     "図を描画中…",
	"Reply ready":            "返信が届きました",
	"Request pairing":        "ペアリングを申請",
	"Request too large":      "リクエストが大きすぎます",
	"Required model ID":      "モデル ID（必須）",
	"Reset themes":           "テーマをリセット",
	"Resets ":                "リセット ",
	"Response sent":          "応答を送信",

	"Response too large. Check the result before retrying.": "応答が大きすぎます。再試行の前に結果を確認してください。",

	"Restart the daemon after saving to apply notification settings.": "通知設定を反映するには、保存後に daemon を再起動してください。",

	"Restore session": "セッションを復元",

	"Restore this prompt as a draft. Sending it replaces subsequent turns. Files in the working directory will remain unchanged.": "この指示を下書きに戻します。送信すると、それ以降のターンが置き換わります。作業ディレクトリ内のファイルは変更されません。",

	"Resume":                     "再開",
	"Retry computer use":         "コンピュータ操作を再試行",
	"Return the saved exit code": "保存した終了コードを返す",
	"Review":                     "確認",
	"Review %s approval history and suggested rules…": "%s の承認履歴とルール候補を確認…",
	"Review all unmatched suggestions…":               "未一致の候補をすべて確認…",
	"Review and run…":                                 "確認して実行…",
	"Review changes":                                  "変更内容の確認",
	"Review draft":                                    "下書きを確認",
	"Review exact commands…":                          "コマンドの完全一致ルールを確認…",
	"Review suggested rules":                          "ルール候補を確認",
	"Review suggestion…":                              "候補を確認…",
	"Review unresolved approvals":                     "未解決の承認を確認",
	"Review your rules and save to apply them.":       "ルールを確認し、保存して適用してください。",
	"Reviewer":                         "判定先",
	"Revoke":                           "アクセスを取り消す",
	"Revoke device?":                   "このデバイスのアクセスを取り消しますか？",
	"Revoke…":                          "アクセスを取り消す…",
	"Rewind":                           "巻き戻す",
	"Rewind session?":                  "セッションを巻き戻しますか？",
	"Rewind to a prompt":               "指示まで巻き戻す",
	"Rewind to this prompt…":           "この指示まで巻き戻す…",
	"Rewind…":                          "巻き戻す…",
	"Rewound to an earlier prompt.":    "以前の指示まで巻き戻しました。",
	"Rule lines %v":                    "ルール行 %v",
	"Rules and review settings saved.": "ルールと判定設定を保存しました。",
	"Run":                              "実行",
	"Run %s":                           "%s を実行",
	"Run XCTest":                       "XCTest を実行",
	"Run a remote session":             "リモートセッションを実行",
	"Run a script":                     "スクリプトを実行",
	"Run failed":                       "実行に失敗しました",
	"Run tests":                        "テストを実行",
	"Run the current provider to prepare a handoff note": "現在のプロバイダを実行して引き継ぎメモを作成",
	"Running": "実行中",
	"Running  ·  Next prompt will be queued": "実行中  ·  次の指示はキューに入ります",
	"Run…":                       "実行…",
	"Sample text":                "表示サンプル",
	"Sandbox":                    "サンドボックス",
	"Save":                       "保存",
	"Save defaults":              "デフォルトを保存",
	"Save notification settings": "通知設定を保存",
	"Save output to a file":      "出力をファイルに保存",
	"Save rules and reviewer":    "ルールと判定設定を保存",
	"Save the destination before adding a key.":         "キーを追加する前に送信先を保存してください。",
	"Save the destination before storing a credential.": "認証情報を保存する前に、送信先を保存してください。",
	"Saved draft":     "保存済みの下書き",
	"Saved handoffs":  "保存した引き継ぎ",
	"Saved handoffs…": "保存した引き継ぎ…",

	"Saved. Restart the daemon to apply notification settings.": "保存しました。通知設定を反映するには daemon を再起動してください。",

	"Saving…": "保存中…",

	"Scan with Shiori on a trusted iPhone, then approve the request below.": "信頼できる iPhone の Shiori で読み取り、下の申請を承認してください。",

	"Search":                     "検索",
	"Search sessions":            "セッションを検索",
	"Search skills and commands": "スキルとコマンドを検索",

	"Select a JPEG, PNG, GIF or UTF-8 text file that fits in the 1 MiB request limit": "リクエスト上限の 1 MiB に収まる JPEG、PNG、GIF または UTF-8 テキストファイルを選んでください",

	"Select an absolute path.":        "絶対パスを指定してください。",
	"Select at least one provider.":   "プロバイダを1つ以上選択してください。",
	"Send":                            "送信",
	"Send answer":                     "回答を送信",
	"Send next":                       "次を送信",
	"Send notifications through ntfy": "ntfy 経由で通知を送信",
	"Send the unchanged draft and start the session?": "下書きを変更せずに送信してセッションを開始しますか？",
	"Send this answer?": "この回答を送信しますか？",
	"Sending answer…":   "回答を送信中…",
	"Sending…":          "送信中…",

	"Sensitive operation\nPotential secret detected. Arguments are hidden. Review this operation manually.": "機密情報を含む可能性のある操作\n秘密情報の可能性がある文字列を検出したため、引数を非表示にしました。手動で確認してください。",

	"Sensitive operation  ·  arguments hidden": "機密情報を含む可能性のある操作  ·  引数は非表示",
	"Service unavailable":                      "サービスを利用できません",
	"Session actions":                          "セッションの操作",

	"Session changed. Attach the file again in the intended session.": "セッションが切り替わりました。目的のセッションでファイルを添付し直してください。",

	"Session created. Prompt delivery was not confirmed. Check the session before retrying.\n": "セッションを作成しました。プロンプトの送信を確認できませんでした。再試行する前にセッションを確認してください。\n",

	"Session model":                         "セッションのモデル",
	"Session permissions":                   "セッションの権限",
	"Session prefix":                        "セッションのプレフィックス",
	"Session provider":                      "セッションのプロバイダ",
	"Session unavailable":                   "セッションを利用できません",
	"Sessions on this computer":             "このコンピュータのセッション",
	"Set key":                               "キーを設定",
	"Settings":                              "設定",
	"Settings  ·  Ctrl+,":                   "設定  ·  Ctrl+,",
	"Shift+Enter for a new line":            "Shift+Enter で改行",
	"Shiori Settings":                       "Shiori 設定",
	"Shiori is disconnected":                "Shiori は接続されていません",
	"Show Git diff":                         "Git の差分を表示",
	"Show earlier turns  ·  %d":             "以前のターンを表示  ·  %d 件",
	"Show the last %s lines":                "末尾 %s 行を表示",
	"Skills and commands":                   "スキルとコマンド",
	"Skip all approval prompts (dangerous)": "すべての承認確認を省略（危険）",

	"Snapshot from the last sync. Newer changes on the source computer are not included.": "最後に同期した時点のスナップショットです。引き継ぎ元でのそれ以降の変更は含まれません。",

	"Some drafts could not be saved. Closing will discard your unsaved edits.": "保存できなかった下書きがあります。閉じると未保存の変更は失われます。",

	"Some earlier turns, attachments or generated prompts were omitted.": "過去のターン、添付ファイル、生成されたプロンプトの一部を省略しました。",

	"Source session": "元のセッション",
	"Source: %s\nOwner: %s\nSequence: %d  ·  Last turn: %s": "引き継ぎ元: %s\n所有コンピュータ: %s\nシーケンス番号: %d  ·  最終ターン: %s",
	"Start a remote session?":                               "リモートセッションを開始しますか？",
	"Start a subprocess":                                    "別のプロセスを起動",
	"Start another child even if already handed off":        "引き継ぎ済みでも別の子セッションを開始",

	"Start the HTTPS gateway on this computer’s Tailscale address and save the configuration.": "このコンピュータの Tailscale アドレスで HTTPS ゲートウェイを起動し、設定を保存します。",

	"Starting session…": "セッションを開始中…",
	"Starting…":         "起動中…",
	"State changed":     "状態が変わりました",
	"State: ":           "状態: ",
	"Stop current run":  "実行を停止",

	"Stop the current run and start the selected queued message.": "実行中の処理を停止し、選択したキューのメッセージを開始します。",

	"Stopped":                   "停止済み",
	"Submit changes for review": "変更をレビューに提出",
	"Subsession":                "サブセッション",
	"Subsession result":         "サブセッションの結果",
	"Switch provider":           "プロバイダを切り替え",
	"Switch provider?":          "プロバイダを切り替えますか？",
	"Sync status: ":             "同期状態: ",
	"System":                    "システム設定に従う",
	"Test":                      "テスト",

	"Test uses the current rules and may contact the configured reviewer. The command is never executed.": "現在のルールでテストします。設定によっては判定先に送信します。コマンドは実行しません。",

	"Text  ·  %d characters": "テキスト  ·  %d 文字",
	"Text  ·  %d lines":      "テキスト  ·  %d 行",
	"Text attachment":        "添付テキスト",

	"The computer identity changed. Refresh the registration list.": "接続先の識別情報が変わりました。登録一覧を再読み込みしてください。",

	"The current provider has no quota for a handoff note. Uncheck that option for a quick handoff.": "現在のプロバイダには引き継ぎメモを作成する利用枠が残っていません。メモ作成のチェックを外すと簡易引き継ぎができます。",

	"The daemon connection changed. Reopen Computers and use Check in Saved handoffs.": "daemon への接続が変わりました。「コンピュータ」を開き直し、「保存した引き継ぎ」で「確認」を押してください。",

	"The destination model has no remaining quota.": "引き継ぎ先のモデルには利用枠が残っていません。",

	"The draft changed elsewhere. Review it before replacing either version.": "別の場所で下書きが変更されました。上書きする前に両方の内容を確認してください。",

	"The draft changed elsewhere. Review it before saving.": "別の場所で下書きが変更されました。保存する前に内容を確認してください。",

	"The draft changed. Review it on the destination computer.": "下書きが変更されました。引き継ぎ先のコンピュータで確認してください。",

	"Save and restart Shiori to change the display language.": "表示言語の変更は、保存して Shiori を再起動すると反映されます。",
	"Saved. Restart Shiori to apply the new language.":        "保存しました。表示言語を切り替えるには Shiori を再起動してください。",
	"Save key": "キーを保存",
	"Saved.":   "保存しました。",

	"The memo failed. Continuing with recent turns.": "引き継ぎメモを作成できませんでした。直近のターンで引き継ぎを続けます。",

	"The new provider will receive recent conversation context and start a new provider session. This resets provider permissions.": "直近の会話を新しいプロバイダに渡し、新規セッションを開始します。プロバイダの権限はリセットされます。",

	"The pairing request changed or expired.": "ペアリング申請が変更されたか、有効期限が切れました。",

	"The project must allow remote execution. Inherit requires separate permission on the other computer.": "プロジェクトでリモート実行を許可する必要があります。権限の継承には相手側で別途許可が必要です。",

	"The prompt and attachments exceed the local request budget. Shorten the text or attach fewer files": "指示と添付ファイルの合計がローカルのリクエスト上限を超えています。本文を短くするか、添付ファイルを減らしてください",

	"The result is unknown. Refresh sessions on the computer before trying again. Nothing will be resent automatically.": "結果が不明です。再試行する前に、接続先のセッション一覧を再読み込みしてください。自動では再送しません。",

	"The result is unknown. Use Check before taking further action.": "結果が不明です。次の操作に進む前に「確認」を押してください。",

	"The session is no longer available for sending": "このセッションにはもう送信できません",
	"There are no user prompts to rewind to.":        "巻き戻せる指示がありません。",

	"These defaults can bypass sandbox restrictions or approvals for new sessions. Use them only in trusted workspaces.": "新規セッションでサンドボックスの制限や承認を省略できる設定です。信頼できる作業環境でのみ使用してください。",

	"These permissions apply to subsequent runs in this session.": "このセッションで次に実行する処理から適用されます。",

	"These regular expressions apply to %s. Review the variable arguments before adding them to your unsaved rules.": "この正規表現の適用対象は %s です。保存前のルールに追加する前に可変の引数を確認してください。",

	"This device": "このデバイス",
	"This draft already has a working directory.": "この下書きにはすでに作業ディレクトリが設定されています。",

	"This replaces the current code and cancels any pending pairing request.": "現在のコードを無効にし、承認待ちのペアリング申請を取り消します。",

	"This session is no longer available for handoff.": "このセッションはもう引き継げません。",

	"This session is no longer available. Copy your unsaved draft before closing.": "このセッションはもう利用できません。閉じる前に未保存の下書きをコピーしてください。",

	"This turn is shortened. Open it on the other computer for full details.": "このターンの一部を省略しています。全文は相手のコンピュータで確認してください。",

	"Timeout (s)":    "タイムアウト（秒）",
	"Toggle sidebar": "サイドバーの表示を切り替え",

	"Transfer the reviewed prompt and permissions as a draft only. A separate Send action is required to start the session.": "確認したプロンプトと権限を下書きとしてのみ転送します。セッションを開始するには、別途「送信」を押してください。",

	"Turbo (no sandbox, dangerous)": "Turbo（サンドボックスなし、危険）",
	"Turn actions":                  "ターンの操作",
	"Turns":                         "ターン数",
	"Type / for skills":             "/ を入力してスキルを表示",
	"Unassigned":                    "未割り当て",
	"Undo rewind":                   "巻き戻しを取り消す",
	"Undo rewind?":                  "巻き戻しを取り消しますか？",
	"Unexpected handoff details. Check Saved handoffs.\n": "引き継ぎ内容が想定と異なります。「保存した引き継ぎ」を確認してください。\n",

	"Unexpected handoff result. Reopen Saved handoffs and check again.\n": "引き継ぎ結果が想定と異なります。「保存した引き継ぎ」を開き直し、もう一度確認してください。\n",

	"Unexpected session ID. Refresh the session list.": "セッション ID が想定と異なります。セッション一覧を再読み込みしてください。",
	"Unpin session":        "セッションのピン留めを解除",
	"Unresolved approvals": "未解決の承認",
	"Unsaved changes":      "未保存の変更",
	"Unsaved draft":        "未保存の下書き",
	"Untitled session":     "無題のセッション",

	"Update every history reader on all devices, including the CLI, daemon, desktop and iPhone apps, before enabling writes. Downgrades are unsupported after the first write. Disabling writes preserves existing events.": "書き込みを有効にする前に、すべての端末で CLI、daemon、デスクトップアプリ、iPhone アプリなど、履歴を読み取るすべてのソフトウェアを更新してください。初回の書き込み後はダウングレードに対応していません。書き込みを無効にしても既存のイベントは残ります。",

	"Update the remote":   "リモートへの変更の反映",
	"Usage limit reached": "利用枠の上限に達しました",

	"Use 1–64 ASCII letters, digits, dots, underscores or hyphens. Start with a letter or digit.": "半角英数字で始め、半角英数字と . _ - の1〜64文字で入力してください。",

	"Use a device name of 1–128 UTF-8 bytes without surrounding whitespace or control characters.": "デバイス名は UTF-8 で1〜128バイトとし、前後の空白や制御文字を含めないでください。",

	"Use folder":                      "このフォルダを使用",
	"Use global":                      "共通設定を使う",
	"Use global exclusions":           "共通の除外条件を使う",
	"Use history as of the last sync": "最後に同期した履歴を使う",

	"Use the OpenCode CLI login or store an API key in local config.": "OpenCode CLI のログイン情報を使うか、ローカル設定に API キーを保存してください。",

	"Use up to four images per prompt": "1 回の指示に添付できる画像は 4 枚までです",
	"Verify the build":                 "ビルドの確認",
	"View result":                      "結果を表示",
	"View session…":                    "セッションを表示…",
	"View…":                            "表示…",

	"Wait for the draft to finish saving or review any unsaved changes.": "下書きの保存が終わるまで待つか、未保存の変更を確認してください。",

	"Waiting for approval on the other computer. Closing this window does not cancel the request.": "相手のコンピュータでの承認を待っています。このウィンドウを閉じても申請は取り消されません。",

	"What would you like to work on?":                      "何に取り組みますか？",
	"Why needed (provider)":                                "必要性（依頼元）",
	"With these rules, %d requests in this session match.": "このルールに一致するリクエストは、このセッションで %d 件あります。",
	"Working directory":                                    "作業ディレクトリ",
	"Working…":                                             "処理中…",
	"Workspace write":                                      "ワークスペース書き込み",
	"Write a prompt below or choose a starting point.":     "下に指示を入力するか、次の操作を選んでください。",
	"Write to a file":                                      "ファイルに書き込み",
	"Writes disabled":                                      "書き込みは無効です",
	"Writes enabled":                                       "書き込みは有効です",
	"You":                                                  "自分",
	"Your edits":                                           "自分の編集内容",
	"Zoom in":                                              "拡大",
	"Zoom out":                                             "縮小",
	"all projects":                                         "すべてのプロジェクト",
	"execute":                                              "実行",
	"full":                                                 "フル",
	"ntfy topic URL":                                       "ntfy トピック URL",
	"read-only":                                            "読み取り専用",
}

var japaneseStates = map[string]string{
	"accepted":           "受付済み",
	"archived":           "アーカイブ済み",
	"cancelled":          "キャンセル済み",
	"changed":            "変更済み",
	"clean":              "変更なし",
	"completed":          "完了",
	"deleted":            "削除済み",
	"dirty":              "変更あり",
	"draft":              "下書き",
	"error":              "エラー",
	"failed":             "失敗",
	"idle":               "待機中",
	"in_progress":        "処理中",
	"missing":            "未受付",
	"needs_permission":   "承認が必要",
	"pending":            "保留中",
	"preview":            "プレビュー",
	"running":            "実行中",
	"sent":               "送信済み",
	"stopped":            "停止",
	"success":            "成功",
	"unknown":            "不明",
	"waiting_permission": "承認待ち",
}

var japaneseProblems = map[string]string{

	"A unique registered project must match the working and additional directories": "作業ディレクトリと追加ディレクトリが一致する登録済みプロジェクトが1件必要です。",

	"Allow remote operations for this project first": "このプロジェクトのリモート操作を先に許可してください。",

	"Allow this project to inherit permissions in remote settings": "リモート設定で、このプロジェクトの権限継承を許可してください。",

	"CA pin mismatch":                          "CA のピンが一致しません。",
	"Check the target identity and pair again": "接続先を確認し、もう一度ペアリングしてください。",

	"Choose a project, provider and remote permission mode, and enter a prompt": "プロジェクト、プロバイダ、リモート権限を選んで指示を入力してください。",

	"Codex completed the turn, but Shiori could not confirm that the Codex process exited.": "Codex のターンは完了しましたが、プロセスの終了を確認できませんでした。",

	"Could not confirm that state was saved":   "状態を保存できたか確認できませんでした。",
	"Could not verify an additional directory": "追加ディレクトリを確認できませんでした。",
	"Could not verify the working directory":   "作業ディレクトリを確認できませんでした。",
	"Device pairing was revoked or expired":    "端末のペアリングが失効したか、期限が切れています。",

	"Draft creation failed or the reply was lost. Check the target's sessions before trying again.": "下書きの作成に失敗したか、応答が届きませんでした。再試行の前に接続先のセッションを確認してください。",

	"Finish or stop the source session, resolve any rewind and clear its queue first": "元のセッションを完了または停止し、巻き戻しを解消してキューを空にしてください。",

	"History sync is running": "履歴を同期中です。",

	"History transfer failed. Check connectivity and retry": "履歴の転送に失敗しました。接続を確認し、再試行してください。",

	"History writes are suspended. Run shiori doctor and resolve the local identity conflict before resuming": "履歴の書き込みを停止しています。shiori doctor を実行し、マシン ID の競合を解消してから再開してください。",

	"Incompatible Shiori daemon or mismatched state root": "Shiori デーモンに互換性がないか、状態ディレクトリが一致しません。",
	"Invalid daemon configuration":                        "デーモンの設定が正しくありません。",

	"Invalid draft reply. Check the target's sessions before trying again": "下書きの応答が正しくありません。再試行の前に、接続先のセッションを確認してください。",

	"Invalid input":                                       "入力が正しくありません",
	"Invalid local/config.json":                           "local/config.json が正しくありません。",
	"Invalid or expired code":                             "コードが正しくないか、期限が切れています。",
	"Invalid or inconsistent history manifest":            "履歴のマニフェストが無効か、整合していません。",
	"Invalid pairing request":                             "ペアリング要求が正しくありません。",
	"Invalid session ID":                                  "セッション ID が正しくありません。",
	"Missing Shiori version":                              "Shiori のバージョンがありません。",
	"Missing local history or duplicate machine identity": "このマシンの履歴が欠損しているか、マシン ID が重複しています。",
	"Missing, changed or conflicting history":             "履歴の欠損、変更、または競合を検出しました。",
	"Paired machine has the same machine ID":              "ペアリングした端末のマシン ID がこのマシンと同じです。",
	"Pairing declined on the receiving machine":           "受信側でペアリングが拒否されました。",

	"Pairing expired, revoked or target changed. Pair again": "ペアリングの期限切れ、失効、または接続先の変更を検出しました。もう一度ペアリングしてください。",

	"Pairing failed":                                "ペアリングに失敗しました。",
	"Peer is busy. Try again later":                 "接続先が処理中です。しばらくしてからやり直してください。",
	"Permission denied":                             "許可されませんでした。",
	"Reached the limit for concurrent agy sessions": "agy の同時実行セッション数が上限に達しました。",
	"Remote connections are disabled":               "リモート接続は無効です。",

	"Send failed or the reply was lost. Inspect this session on the target before trying again.": "送信に失敗したか、応答が届きませんでした。再試行の前に接続先でこのセッションを確認してください。",

	"Sending prompts remotely is not allowed":    "リモートからの送信は許可されていません。",
	"Session not found":                          "セッションが見つかりません",
	"Sessions from other machines are read-only": "他のマシンのセッションは読み取り専用です",

	"Shiori could not confirm that the Codex process exited.": "Codex プロセスの終了を確認できませんでした。",

	"Shiori ran out of disk space while saving this turn.": "このターンの保存中にディスクの空き容量が不足しました。",
	"Stopped writing history for this machine":             "このマシンの履歴の書き込みを停止しました。",

	"The last source turn must be complete or explicitly stopped": "元のセッションの最終ターンを完了または停止してください。",

	"The reviewed draft is no longer available for this send. Check the session on the receiving computer.": "確認した下書きは送信できなくなりました。受信側でセッションを確認してください。",

	"The source changed. Review a new preview": "元のセッションが更新されました。新しいプレビューを確認してください。",

	"The state changed before the operation could complete": "操作の完了前に状態が変わりました。再読み込みして内容を確認してください。",

	"This permission mode does not allow sending prompts remotely": "この権限モードではリモートから送信できません。",

	"This provider is unavailable": "このプロバイダは利用できません。",
	"auth":                         "認証エラー",
	"canceled":                     "キャンセルされました。",
	"conflicting batch arrived during transfer": "転送中に別の内容のバッチが届きました。",
	"context canceled":                          "処理をキャンセルしました。",
	"context deadline exceeded":                 "時間内に応答がありませんでした。",
	"could not get usage from ai-quota":         "ai-quota から利用状況を取得できませんでした。",
	"daemon.enabled must be a boolean":          "daemon.enabled には真偽値を指定してください。",
	"duplicate judge evidence":                  "判定の検証記録が重複しています。",
	"enabled judge requires endpoint and model": "判定用の接続先とモデルを指定してください。",

	"enabled session judge requires provider, model and provider consent": "判定用のプロバイダとモデルを選択し、プロバイダへの送信に同意してください。",

	"gateway method forbidden":                            "この操作はゲートウェイで禁止されています。",
	"internal":                                            "内部エラー",
	"invalid judge candidate":                             "判定候補が正しくありません。",
	"invalid judge condition":                             "判定条件が正しくありません。",
	"invalid judge endpoint":                              "判定用の接続先が正しくありません。",
	"invalid judge evidence":                              "判定の検証記録が正しくありません。",
	"invalid judge exclusion":                             "除外条件の正規表現または長さが正しくありません。",
	"invalid judge limits":                                "タイムアウトは 1〜30 秒、最低信頼度は 0.90〜1.00 の範囲で指定してください。",
	"invalid judge model":                                 "判定用のモデルが正しくありません。",
	"invalid judge model or effort":                       "判定用のモデルまたは推論の強度が正しくありません。",
	"invalid judge preset":                                "判定のプリセットが正しくありません。",
	"invalid judge project ID":                            "判定設定のプロジェクト ID が正しくありません。",
	"invalid judge project override":                      "プロジェクト別の判定設定が正しくありません。",
	"invalid judge provider":                              "判定用のプロバイダが正しくありません。",
	"invalid judge settings":                              "自動承認の判定設定が正しくありません。",
	"invalid pairing URI":                                 "ペアリング用 URI が正しくありません。",
	"invalid pairing response":                            "ペアリングの応答が正しくありません。",
	"invalid target name":                                 "接続先の名前が正しくありません。",
	"invalid target record":                               "接続先の登録情報が正しくありません。",
	"judge preset endpoint mismatch":                      "判定のプリセットと接続先が一致しません。",
	"missing pinned CA":                                   "固定した CA 証明書が見つかりません。",
	"network":                                             "ネットワークエラー",
	"provider does not support tool-free approval review": "このプロバイダではツールなしの承認判定を利用できません。",
	"provider_error":                                      "プロバイダのエラー",
	"sandbox":                                             "サンドボックスのエラー",
	"session judge cannot use an endpoint":                "セッションでの判定には接続先を指定できません。",
	"unknown":                                             "不明なエラー",
	"unknown target":                                      "接続先が見つかりません。",
	"usage_limit":                                         "利用上限に達しました。",
}

var approvalLabels = map[string]string{
	"accept":            "Allowed",
	"acceptForSession":  "Allow for this session",
	"allow_always":      "Always allow",
	"allow_once":        "Allow once",
	"allowed":           "Allowed",
	"cancelled":         "Cancelled",
	"completed":         "Completed",
	"decision_recorded": "Decision recorded",
	"decline":           "Denied",
	"denied":            "Denied",
	"manual":            "Manual review",
	"model":             "Model",
	"outcome_unknown":   "An approved operation has an unknown outcome. Check the actual result before resolving each request.",
	"pending":           "Pending",
	"reject_once":       "Denied",
	"response_sent":     "Response sent",
	"rule":              "Allowlist",
	"secret":            "Potential secret",
}

var japaneseApprovals = map[string]string{

	"A potential secret was detected. Manual approval is required.": "秘密情報の可能性がある文字列を検出しました。手動承認が必要です。",

	"Allow":                                  "許可",
	"Allow always":                           "常に許可",
	"Allow for this session":                 "このセッションで許可",
	"Allow for this turn":                    "このターンのみ許可",
	"Allow once":                             "今回のみ許可",
	"An exclusion requires manual approval.": "除外対象には手動承認が必要です。",
	"Approve":                                "承認",

	"Automatic approval did not run because this command has no verified rule or evidence for the configured HTTP reviewer.": "このコマンドには HTTP 判定用の検証済みルールや検証記録がないため、自動承認を実行しませんでした。",

	"Automatic approval did not run for this request.": "このリクエストでは自動承認を実行しませんでした。",

	"Automatic approval is incomplete: configure a review model and provider consent in Settings.": "設定で判定モデルを選び、プロバイダへの送信に同意してください。",

	"Automatic approval settings could not be loaded or are invalid.": "自動承認の設定を読み込めないか、設定に誤りがあります。",

	"Automatic model review only evaluates shell commands; this request requires manual approval.": "モデルによる自動判定はシェルコマンドのみが対象です。このリクエストは手動で確認してください。",

	"Cancel": "キャンセル",

	"Changing the working directory requires manual approval.": "作業ディレクトリの変更には手動承認が必要です。",

	"Codex replaced a command while its approval was under review.": "自動判定中に Codex がコマンドの承認リクエストを差し替えました。",

	"Commands running outside the sandbox require manual approval.": "サンドボックス外で実行するコマンドには手動承認が必要です。",

	"Could not verify an open PR by the signed-in GitHub user for this branch in the same repository.": "同じリポジトリ内で、ログイン中の GitHub ユーザーがこのブランチから作成したオープン中の PR を確認できませんでした。",

	"Deny":        "拒否",
	"Deny always": "常に拒否",
	"Deny once":   "今回のみ拒否",

	"Dynamic arguments, redirection or unsupported shell syntax require manual review.": "動的な引数、リダイレクト、または未対応のシェル構文を含むため、手動で確認してください。",

	"Matched a static command rule.":                       "固定のコマンドルールに一致しました。",
	"Matched an allow rule.":                               "許可ルールに一致しました。",
	"Merges a pull request.":                               "プルリクエストをマージします。",
	"Merging requires manual approval.":                    "マージには手動承認が必要です。",
	"Model confidence was below the configured threshold.": "モデルの確信度が設定したしきい値を下回りました。",
	"Model decision":                                       "モデル判定",
	"No applicable allow rule. Model review is disabled.":  "適用できる許可ルールがなく、モデル判定は無効です。",
	"No matching rule or enabled session reviewer.":        "一致するルールがなく、セッションによる自動判定も無効です。",
	"Not sent to the review provider.":                     "判定用プロバイダには送信していません。",

	"Only a single explicit push from the current branch to the same non-default branch on the registered origin is eligible.": "自動承認の対象は、現在のブランチから登録済みの origin の同名ブランチへ、送信元と送信先を明示した単独の push のみです。デフォルトブランチは対象外です。",

	"Only an explicit, same-name push to this session's new PR branch on origin can be approved automatically.": "自動承認できるのは、このセッションで作成した PR 用ブランチから origin の同名ブランチへ送信元と送信先を明示した push のみです。",

	"Privilege changes and nested execution need manual review.": "権限の変更やコマンドの入れ子実行には手動確認が必要です。",

	"Reject":              "拒否",
	"Sensitive operation": "機密情報を含む可能性のある操作",

	"The Codex approval request contains unsupported metadata.": "Codex の承認リクエストに未対応の項目または不正な値が含まれています。",

	"The approval review timed out before starting.": "自動判定を開始する前に時間切れになりました。",
	"The approval settings changed.":                 "承認設定が変更されました。",

	"The command directory is outside the session's approved worktrees.": "コマンドの作業ディレクトリが、このセッションで許可された worktree と一致しません。",

	"The command may reference confidential data.": "機密情報を参照する可能性があります。",

	"The command or its working directory matches an exclusion.": "コマンドまたは作業ディレクトリが除外条件に一致しました。",

	"The command targets an unverified Codex environment.": "Codex の実行環境がローカルであることを確認できませんでした。",

	"The configured review provider does not support tool-free automatic approval.": "選択したプロバイダは、ツールを使わない自動判定に対応していません。",

	"The configured review provider is disabled.": "判定用プロバイダが無効です。",
	"The model returned an invalid decision.":     "モデルの判定結果を読み取れませんでした。",
	"The model review timed out.":                 "モデルの判定が時間切れになりました。",

	"The operation changed or the approval expired before it could be sent.": "承認を送信する前に操作内容が変わったか、承認の期限が切れました。",

	"The operation or review settings changed.": "操作内容または判定設定が変更されました。",

	"The review could not start because approval settings could not be verified.": "承認設定を確認できなかったため、自動判定を開始できませんでした。",

	"The review provider failed. Check sign-in, quota and model availability.": "判定に失敗しました。ログイン状態、利用枠、モデルの利用可否を確認してください。",

	"The review queue is full.":                         "判定待ちの件数が上限に達しました。",
	"The review was cancelled or the settings changed.": "判定がキャンセルされたか、設定が変更されました。",
	"The review was cancelled or timed out.":            "判定がキャンセルされたか、時間切れになりました。",

	"The reviewer approved a verified push to the current PR branch.": "現在の PR ブランチへの push であることを確認し、モデルが許可しました。",

	"The reviewer approved this operation at or above the confidence threshold.": "モデルが許可と判定し、信頼度が設定した基準を満たしました。",

	"The reviewer classified this as a local commit.": "モデルがローカルのコミットと判定しました。",

	"The reviewer classified this as a read-only inspection.": "モデルが読み取りのみの確認と判定しました。",

	"The reviewer classified this as a routine build.": "モデルが通常のビルドと判定しました。",
	"The reviewer classified this as a routine test.":  "モデルが通常のテストと判定しました。",

	"The reviewer classified this as opening a pull request.": "モデルが PR の作成と判定しました。",

	"The reviewer was unavailable.": "自動判定を利用できませんでした。",

	"The working directory or additional directories do not match a registered project.": "作業ディレクトリまたは追加ディレクトリが登録済みのプロジェクトと一致しません。",

	"This operation may publish Git changes.": "Git の変更をリモートに公開する可能性があります。",

	"This request cannot be safely associated with a single shell approval.": "承認対象のシェルコマンドを1件に特定できないため、手動で確認してください。",

	"This shell approval request does not offer a single allow-once option for automatic review.": "「今回のみ許可」に該当する選択肢を1つに特定できないため、自動判定できません。",

	"This shell approval request has unsupported options or parameters for automatic review.": "この承認リクエストには自動判定に対応していない選択肢や引数が含まれます。",

	"This tool request requires manual review.": "このツールの実行には手動承認が必要です。",
	"allowed":  "許可",
	"excluded": "除外条件に一致しました。",
	"manual":   "手動確認",
	"redacted": "非公開",
}
