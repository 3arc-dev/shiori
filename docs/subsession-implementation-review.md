# サブセッションの実装と検証

この文書では、サブセッションの親子リンク、macOS の表示と遷移、子ワーカーの停止を検証する方法をまとめる。 [サブセッション設計](subsession-design.md)

## 実装の要点

- 一覧・詳細・CLI JSON に `subagentFrom` と `subagentTo` を追加。子の ID と起動元ターン ID・要求 ID、予約の起動状態・失敗理由を `local/subagents/` から投影する。一覧ではリンクを一括走査し、破損記録は診断に残す。履歴とローカルスレッドの保存形式は維持する。
- macOS で親の下に子を折りたたみ表示。件数、実行中・承認待ち、子のプロバイダと状態を表示する。検索では一致した子と親を表示し、表示件数制限は親単位で適用する。親が一覧にいなければ子をトップレベルに出す。
- 親会話の起動元ターンに子への「開く」を表示。承認ポップアップ・親会話から子を開くと、親とプロジェクトを展開する。起動失敗は下書き扱いにせず、親会話にも理由を表示する。
- 別プロセスの子ワーカーに専用の停止ソケットを追加。UI が現在の実行 ID・ターン ID を送り、ワーカーでも照合する。agy の ACP インスタンス ID とターンの実行 ID を区別する。ソケットの所有者・モード・接続元 UID の確認は既存承認経路と共通化する。
- 承認ソケットの期限切れと context の期限切れが競合しても、処理結果不明のエラーと `context.DeadlineExceeded` を保持する。
- Codex が `spawn_subsession`・`wait_subsessions` の承認を求めた場合、現在のセッションとターンを照合し、呼び出しごとの要求を既存の承認画面に表示する。CLI からは `shiori answer` で応答できる。親会話では起動ツールの `request_id` と子リンクの `requestId` を照合し、対応する起動ツールと子を同じ行に表示する。
- Pi の読み取り専用ツール一覧に shiori の履歴参照・起動・待機を追加する。

## コアの受け入れ確認

| 条件 | 検証 |
| --- | --- |
| 初回保存後・MCP 応答前に MCP を強制終了し、親も停止しても子が完了 | `TestSubagentSurvivesMCPExitAndOtherParentReadsFirstResult`。実ワーカーと偽 Pi を使い、保存後の同期点で MCP を kill する |
| 別の親から初回結果を取得、子への追加指示後も同じ結果 | 同テストで別親の MCP から再取得 |
| 起動応答の喪失でワーカーを停止しない | 既存の閉じた応答パイプ・応答タイムアウトのテスト |
| 並行予約でも上限4件、同じ要求の並行再送で子は1件 | `TestSubagentConcurrentReservationsAreBoundAndIdempotent`、`TestSubagentConcurrentReplayReservesOneChild` |
| 予約元 MCP の終了で枠回復 | 4枠を埋め、1件の予約元プロセスを終了。5件目の成功と `failed`・理由の保存、再送結果を確認 |
| 親が開始前に終了、実行記録だけ残存、履歴保存済み・リンク未更新 | `TestSubagentStartAndRecoveryMatchReservedTurn`。履歴の先頭ターン ID 一致のみ `started` に復旧 |
| 予約中の UI・CLI 開始拒否、孫の拒否、破損記録の診断・予約拒否 | state のサブセッションテスト |
| 待機中に承認応答・出力保存が進む、指定時間で実行中の状態を返す | `TestWaitSubagentsFirstTurnAndPermission`。即時照会、1秒の期限、承認待ちへの遷移を確認 |
| 停止対象の実行・ターンの照合、古いソケットで次ターンを止めない | `TestUIStopsOnlyMatchingWorkerRun`。Pi と agy の ACP 経路を確認 |
| 履歴だけを別マシンへ同期すると独立した通常スレッドとして開ける | `TestSubagentLinksAreReadOnlyProjectionsAndMachineLocal` |

## macOS 実機確認

検証用のアプリと状態ディレクトリを用意し、偽 Pi と偽 agy で次の操作を確認する。

- 親行の選択と展開操作の分離、折りたたみ時の件数・承認待ち表示。
- 子を検索すると親と一致した子を表示する。
- 親会話の「開く」と承認ポップアップから子へ移動すると親を展開する。
- 別プロセスの子が要求した2件の承認をポップアップから回答し、完了する。
- 承認待ちの子を停止すると、承認 UI が消え、子の状態が停止になる。
- 停止した子に追加指示を送り、通常ターンで再開・完了する。
- 子のログと追加指示の回答を閲覧する。
- 既定で子を折りたたみ、親会話に起動失敗の理由を表示する。対応する起動ツールと子を同じ行にまとめ、そこから子へ移動する。

Swift のモデル・描画テストでは、親不在時の表示、親単位の件数制限、親会話を開いたままの子状態更新を検証する。

## プロバイダの確認状況

予約の自動テストは、5プロバイダ間の25組を読み取り専用と通常設定で検証する。作業ディレクトリとプロジェクトの継承、同一プロバイダのモデル・推論量・Fast の継承、明示指定、別プロバイダの既定値と権限変換を確認する。runner のテストでは Claude の許可ツール、Pi の拡張、Cursor のプラグイン設定を確認する。

実プロバイダで検証する場合は、検証用プロジェクトで子を起動し、必要な承認に応答してから、待機ツールで初回結果を取得する。読み取り専用の親でも試し、子の権限が継承または変換され、子からの再委任が無効であることを確認する。

## 検証コマンド

```sh
mise exec -- go test ./... -count=1 -timeout=180s
mise exec -- go test -race ./internal/app ./internal/state ./internal/cli ./internal/provider ./internal/runner ./cmd/shiori -run 'Codex|Subagent|DraftMCP|Worker|PermissionSocket|UIAnswers' -count=1 -timeout=90s
mise exec -- go vet ./...
swift test --disable-sandbox --package-path macos
mise exec -- ruby macos/build_app.rb
```
