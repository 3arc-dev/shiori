# Go 移行時に引き継ぐ UI 操作の基準

段階1では旧 HTTP API の業務上の期待値を既存テストで固定する。下表のソケットメソッドは設計書の対応先であり、Go 実装はまだ存在しない。HTTP 固有の認証・SSE は移行対象ではない。Go のテストでは同じ操作の結果と状態を検証し、所有者・下書き世代・UI 専用接続の制約も設計書に従って追加する。

| ソケット操作 | 引き継ぐ成功・拒否・状態遷移 | 現行の基準 |
| --- | --- | --- |
| `threads.createDraft/saveDraft/get` | 空の下書きを作成・編集でき、初回タイトルを設定する。入力不正や継続時のプロバイダー・cwd 変更は拒否し、タイトルを維持する。 | [下書き作成・編集](../test/server.test.ts#L455)、[入力エラーと継続](../test/server.test.ts#L492) |
| `threads.send` | 空入力・アーカイブ済みを拒否する。同時送信は一方だけ成功し、プロバイダーは一度だけ起動する。 | [空入力](../test/server.test.ts#L810)、[二重送信](../test/server.test.ts#L642)、[アーカイブ](../test/server.test.ts#L1065) |
| `threads.send/answerPermission/stop` | 偽 ACP の権限要求は回答を待ち、複数の要求は ID ごとに回答する。停止時は未回答をキャンセルする。ハンドオフ後の子スレッドもこの送信アクションだけで開始する。 | [権限要求](../test/agy.test.ts#L41)、[複数要求](../test/agy.test.ts#L128)、[停止](../test/agy.test.ts#L350) |
| `threads.handoff` | UI 専用。実行済みスレッドを別プロバイダの子スレッド（下書き）へ引き継ぐ。**親のメモ作成ターンは codex/pi に限りこのメソッドが自動実行する**。同期ハンドラでメモ完了を待ち、中断（`threads.stop`）は conflict で返り再実行で回復する。進行中の破棄は `cancel: true`。子は下書きで返り、GUI がこの直後に `threads.send` で自動送信する（子の開始は `threads.send` だけ）。 | Go 側 `TestHandoffSocketSyncCancelStopAndConcurrency`、`TestHandoffCodexToPiWithMemo` |
| `threads.setPermissionMode` | 既定は agy なら `read_only`、codex / pi は `inherit`。不正値は拒否し、有効な変更を保存する。 | [権限モード](../test/server.test.ts#L832) |
| `threads.archive/unarchive/delete` | アーカイブ・復元を保存し、実行中の削除を拒否する。 | [アーカイブ](../test/server.test.ts#L1065)、[削除拒否](../test/server.test.ts#L619) |
| `projects.list/add/update/remove` | プロジェクト設定と追加ディレクトリを検証し、下書きへ引き継ぐ。 | [プロジェクト](../test/server.test.ts#L949)、[追加ディレクトリ](../test/server.test.ts#L1124) |
| `models.list/quota.get` | モデルとクォータの取得結果を返す。 | [一覧 API](../test/server.test.ts#L949) |

完了時の Webhook の本文・鍵の隔離と失敗時の実行結果は [Webhook テスト](../test/webhook.test.ts) を基準とする。同期・所有権・agy の人手送信限定など Go で新たに設ける条件は、設計書の段階2以降で検証する。

将来の Linux GTK UI が「別のプロバイダで続ける」を提供するときも、この契約（`threads.handoff` の意味論と子の開始は `threads.send` だけ）に従う。
