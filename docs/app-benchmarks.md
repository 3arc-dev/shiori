# ベンチマークアプリの仕様調査

Shiori の仕様を見直すときは、T3 Code、Orca、Claude、ChatGPT の macOS アプリで同じ操作を比較する。会話を読み返す、指示を足す、承認待ちに気づく、作業に戻るといった操作にかかる手間を優先して確認する。

## 対象と公式情報源

| 製品 | 比較する画面 | 使い方・利用条件 | 変更履歴 | 実装・不具合の調査先 |
| --- | --- | --- | --- | --- |
| T3 Code | デスクトップのスレッドと入力欄 | [公式ガイド](https://t3.codes/docs)、[スレッド](https://t3.codes/docs/thread-sidebar)、[入力とコンテキスト](https://t3.codes/docs/composer) | [GitHub Releases](https://github.com/pingdotgg/t3code/releases) | [公開ソース](https://github.com/pingdotgg/t3code)、[Issues](https://github.com/pingdotgg/t3code/issues) |
| Orca（orca.dev） | デスクトップのチャット UI とセッション。端末での操作を調べる場合は別々に記録する | [公式ガイド](https://orca.dev/docs)、[チャット UI](https://orca.dev/docs/agents/native-chat)、[セッション復元](https://orca.dev/docs/model/session-restore) | [GitHub Releases](https://github.com/stablyai/orca/releases) | [公開ソース](https://github.com/stablyai/orca)、[Issues](https://github.com/stablyai/orca/issues) |
| Claude | Claude Desktop の **Code** を開発タスクの比較に使う。会話や成果物の操作は **Chat / Cowork** も参照する | [Claude Code デスクトップ版](https://code.claude.com/docs/en/desktop)、[Cowork ヘルプ](https://support.claude.com/en/articles/13345190-get-started-with-claude-cowork) | [Claude Changelog（Desktop）](https://claude.com/changelog?surface=desktop) | デスクトップ固有の挙動は公式ガイドと実機で確認 |
| ChatGPT | ChatGPT デスクトップの **Codex** を開発タスクの比較に使う。会話や成果物の操作は **Chat / Work** も参照する | [デスクトップ版](https://learn.chatgpt.com/docs/app)、[Chat・Work・Codex の使い分け](https://learn.chatgpt.com/docs/use-chatgpt)、[Codex の実行環境](https://learn.chatgpt.com/docs/environments/modes) | [ChatGPT & Codex Changelog](https://learn.chatgpt.com/docs/changelog) | デスクトップ固有の挙動は公式ガイドと実機で確認 |

## 共通の確認順序

1. **公式ガイド・ヘルプ**で、対象の画面、既定の操作、利用条件を調べる。プラン、管理者設定、実験機能など、比較結果に影響する条件を拾う。
2. **リリースノート**で、機能の追加・変更時期と対象のバージョンや配布段階を確認する。紹介記事や公式デモは、機能名と画面の入口を探すのに使う。
3. **macOS 実機**で、同じ初期状態と操作を再現する。既定設定から始め、変えた設定だけ記録する。開発操作には同じ小さな検証用リポジトリを使い、プロバイダやモデルが揃わない場合はその差を添える。クリックやキー操作の順序、画面の変化、操作後に残る状態を控える。
4. **公開ソース・テスト・Issue / PR** は、必要な場合に挙動の理由や既知の制約を確かめるために使う。ソースは検証したリリースのタグやコミットに固定する。Issue は再現条件、PR はマージとリリースへの収録まで確認する。CLI や API の資料は、その層の根拠として記録する。

公式資料と実機結果が食い違ったら、両方を残し、バージョン・モード・設定の違いを確認する。結果は「実機で再現」「公式資料で確認」「未確認」「比較対象外」で記録する。実機で入口が見つからなかった場合は、試した条件と探した場所も残す。

## 同じ条件で試す操作

仕様変更に関係する行を選び、Shiori にも同じ操作を行う。

| 観点 | 試す操作と見る点 |
| --- | --- |
| セッションを探して戻る | 二つのスレッドを作り、片方へ切り替えてから検索やショートカットで戻る。復帰までの操作数と、元のスクロール位置・下書きが戻るかを確認する。 |
| 実行中に指示を足す | 作業中に短い追加指示を入力する。すぐ反映されるか、次のターンに予約されるか、停止後に入力が残るかを見る。 |
| 進行状況と承認 | 実行中・承認待ち・完了・エラーを見分けられる場所と、別スレッドから対象の承認画面へ戻る手順を確認する。承認を拒否した場合の表示も見る。 |
| 回答と成果物を読む | コードブロック、ファイル参照、差分を含む回答を開く。目的の行へ移動し、会話に戻ったときに読んでいた位置を保てるかを見る。 |
| 並行実行と引き継ぎ | 独立した二つの作業を切り替える。作業ディレクトリや権限の境界と、委任・再開時に引き継がれる指示、結果の戻り先を確認する。 |

## 調査結果の残し方

関連する設計書や Issue に、製品とモードごとに以下を残す。対応する Shiori の仕様も先に確認する。 [キーボード操作](keyboard-navigation-design.md)・[メッセージ表示](message-visibility-design.md)・[ファイルプレビュー](file-preview-design.md)・[サブセッション](subsession-design.md)

```markdown
- 調査する操作と、Shiori で困っている点
- 製品、モード、確認日、アプリのバージョン、OS、結果に関係する設定・プラン・実行環境
- 初期状態と再現手順
- 確認結果（表示、次に取れる操作、操作後の状態）と確認状況
- 根拠（公式資料の該当箇所、必要に応じてリリース・ソース・画面記録）
- Shiori に取り入れる挙動と、その挙動を確かめる受け入れ条件
```
