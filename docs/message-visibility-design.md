# メッセージ表示の視認性改善設計

## 1. 目的と方針

shiori（macOS アプリ）の会話メッセージ領域について、Codex（Codex Remote / デスクトップアプリ）および Antigravity（Antigravity App / `agy`）の画面と比較して不足している視認性機能を整理し、段階的な改善設計を定める。

### 設計原則

- **読む負担を減らす改善を優先する**: 主要ハーネスに共通し、長文回答・コード・変更ファイル・進行停止理由のスキャン負荷を下げる機能を優先する（[LEARNING.md](../LEARNING.md)）。
- **履歴・同期の後方互換と容量予算を守る**: [internal/state/history.go](../internal/state/history.go#L446-L480) の `validEvent` が許容する `type`・必須フィールド、および [docs/go-rewrite-design.md](go-rewrite-design.md#L59-L73) の同期規約（不変バッチ追記・構造化パス項目に絶対パスを保存しない・ソケット詳細応答 64 MiB 上限 [protocol.go](../internal/socketapi/protocol.go#L73-L90)）を厳守する。初回は履歴スキーマを拡張せず、既存データからの派生表示を優先する。
- **依存と複雑さを最小限に保つ**: レンダリング基盤は既存の AppKit（`NSTextView`）+ SwiftUI を維持し、SwiftPM 外部依存を追加しない。純関数ロジックは `ShioriCore` に切り出してテスト可能にする。
- **既存の強みを壊さない**: 複数段落・リスト項目をまたぐテキスト選択（commit `a0493b9`）、リンクホバーの QuickLook / Web プレビュー（[MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift)）、フォントサイズ設定連動（[ShioriApp.swift](../macos/Sources/ShioriApp/ShioriApp.swift)）、インデント付きコードブロックと 15 秒フラッシュ境界で分断されたフェンスの結合（commit `703ff9a`, `b2f9457`）、承認待ち・`crit` レビュー待ち導線を維持する。

### 対象外（Non-Goals）

- `WKWebView` への全面置き換え（表・コード・本文をまたぐ選択や検索が必須になり、ネイティブ試作で満たせない場合にのみ再評価する）。
- チャット内からの行単位 Diff Accept / Reject 編集機能（shiori はスレッド管理・承認ハブであり IDE ではない）。
- 多言語シンタックスハイライト（初回はコード背景と `diff` / `patch` の行装飾まで。必要になった時点で頻出言語とコード量を見て再選定する）。
- Mermaid 図の描画、Markdown 内インライン画像レンダリング、Linux GTK UI・旧 Web UI（[src/ui.ts](../src/ui.ts)）への同時反映。

---

## 2. 現行実装の課題（Codex / Antigravity との差分）

比較対象: **Codex**（Codex Remote / macOS アプリの会話・変更レビュー画面）および **Antigravity**（Antigravity App のチャット・Review Pane）。

| 領域 | Codex / Antigravity | 現行 shiori の状態 | 該当箇所 |
| --- | --- | --- | --- |
| 見出し・引用・リストの階層 | 見出し前余白・引用左バー・詰まったリスト間隔 | 見出し前余白 0・引用は色と字下げのみ・リストも段落と同じ 12pt 間隔 | [MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L51-L76) |
| インラインコード | 背景ピルで本文から分離 | 等幅フォント切替のみで背景なし | [MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L117-L120) |
| コードブロック | 会話面と別背景・diff 赤緑装飾 | 単色等幅・会話面と同色 (`textBackgroundColor`) | [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift#L2427-L2485) |
| GFM テーブル・水平線 (`---`) | 罫線付き表・区切り線を描画 | `markdownParagraphs` の `default: return nil` で**同ブロック内の見出し・箇条書き等のブロック書式を失う**（`.inlineOnlyPreservingWhitespace` に落ちる） | [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift#L2314-L2357), [MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L43-L48) |
| 変更ファイル要約 & ツール詳細 | 完了ターンの変更ファイル一覧から詳細へ進める・コマンド/ファイル要約・patch 差分 | 全種別 `name [status]` + 生 JSON ダンプ（出力高さ上限なし）。ACP の部分 `tool_call_update` で完了時に `title`/`rawInput` が消える | [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift#L2201-L2222), [acp.go](../internal/app/acp.go#L673-L705) |
| 進行停止理由 & 思考 (Thought) | 人が対応すべき状態を最前面に出し、思考は独立折りたたみ・Markdown 解釈 | 承認待ち・`crit` 待ちの導線はあるが、思考は「アクティビティ」内に素の等幅テキストで埋没 | [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift#L1715-L1854), [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift#L2052-L2060) |
| 回答操作・探索 | 末尾コピーボタン・使用量/変更概要・会話内検索 | コピーは回答先頭のみ、`⌘F` はサイドバー検索専用 | [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift#L1949-L1971), [ShioriApp.swift](../macos/Sources/ShioriApp/ShioriApp.swift#L116-L122) |
| 実行中の再描画と選択維持 | 展開状態と選択範囲を維持 | 約 1 秒間隔の詳細ポーリングで `.id(turnRenderIdentity)` が変わるたび `TurnCardView` 全体を再生成。同一 `NSTextView` への `setAttributedString` でも選択が末尾カーソルへ外れる | [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift#L872-L873), [AppStore.swift](../macos/Sources/ShioriApp/AppStore.swift#L1936-L1948), [MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L153-L158) |

---

## 3. 段階実装計画（改訂版）

変更リスクを切り分け、既存描画と既存履歴で即効性の高い改善を先行する。`.id(turnRenderIdentity)` の撤去は独立ステップとして検証する。

- **フェーズ 1（先行・安全・即効性高）**:
  1. 単一 `LinkTextView` を維持したままのタイポグラフィ/余白改善（見出し前余白、リスト間隔、引用左バー、インラインコード背景ピル、水平線の区切り段落描画）。表を含む断片は現行の全体フォールバックを維持する。
  2. `CodeBlockCard` の背景コントラスト分離 + `diff` / `patch` 行装飾。
  3. 回答末尾のコピーボタン（既定は現行と同じ全回答テキストの生 Markdown）・ターン要約（取得できた変更/編集対象ファイル一覧［テキスト表示］・失敗ツール・使用量）・フォントサイズ統一。
  4. 既存データからのツール要約表示（アイコン・コマンド/対象ファイル名・出力高さ制限・patch 差分表示）＋前提となる ACP `tool_call_update` 部分更新マージ修正（イミュータブルなイベント組み立て・構造化パス相対化・保存量計測を含む）。
- **フェーズ 2（独立ステップ: 実行中 UI 安定化 + 思考・進行表示）**:
  1. `.id(turnRenderIdentity)` の撤去と `LinkTextView` の選択範囲維持・ホバー再評価（実 `ScrollView` + `LazyVStack` + `AppStore` 経路で独立検証）。
  2. 思考（Thought）の独立折りたたみ＋Markdown 解釈、進行停止理由を最優先にした実行中バナー拡張、既存 agy `plan` raw 通知からの最新チェックリスト表示。
- **フェーズ 3（仕様化してから着手する後続機能）**:
  1. 独立ブロック（GFM テーブル・水平線・Alert）の描画（共有参照リンク定義の解決と選択可能範囲の仕様を前提とする）。
  2. 初出順アクティビティのグループ化（連続 read/search 集約）および、プロバイダが明示区分を持つ場合の最終回答・挿入表示。
  3. 会話内検索（会話表示中は `⌘F` を会話内検索、`⇧⌘F` をスレッド検索）。
  4. バッククォート内ファイルパスの自動リンク（作業ルート境界・シンボリックリンク検証付き）。

---

## 4. フェーズ 1 詳細設計: 既存描画と既存データで即効性を上げる

### 4.1 タイポグラフィ階層と水平線の区切り段落（単一 `LinkTextView` 維持）

フェンスコードブロック以外の本文は現行どおり非コード断片ごとに一括パースして単一の `LinkTextView`（`NSTextView`）に渡し、**複数段落をまたぐドラッグ選択と参照リンク解決（`[label][ref]` + `[ref]: url`）を一切壊さない**。

- **見出し（H1〜H6）**:
  - サイズを 3 段階（H1: `title2` bold、H2: `title3` semibold、H3+: `headline` semibold）に整理する。
  - 先頭段落以外の見出しに `paragraphSpacingBefore`（H1/H2: 18pt、H3+: 14pt、フォントサイズ連動）を入れ、見出し直後の `paragraphSpacing` は 6pt にして後続本文とのまとまりを作る。
- **リスト**:
  - 連続するリスト項目間の `paragraphSpacing` を 4pt（フォントサイズ連動）に詰め、リスト末尾のみ 12pt とする。
  - タスクリスト（`- [ ]` / `- [x]`）はマーカーを `☐` / `☑` として描画する。
- **引用（Blockquote）**:
  - `LinkTextView` の背景描画フック（`drawBackground(in:)`）で、引用段落の左端に 3pt の縦アクセントバーを描画し、左インデントを 14pt とする。
- **インラインコード（`` `code` ``）**:
  - 等幅フォントを本文比 0.92 倍にし、カスタム属性キー（例: `.shioriInlineCode`）を付与して `drawBackground(in:)` で角丸の薄い背景ピル（ライト: 黒 6%、ダーク: 白 10% 相当）をテキスト選択の下に描く。
- **水平線と表の扱い（フェーズ 1 の保証範囲）**:
  - 現行 `markdownParagraphs`（[ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift#L2314-L2357)）は `table` や `thematicBreak` が 1 箇所あるだけで `return nil` し、`.inlineOnlyPreservingWhitespace` へ落ちて同じ断片内の見出し・箇条書き等のブロック書式を失う。
  - Foundation の実測では、原文位置属性を有効にしても表の区切り行と空セルのみの行は `PresentationIntent` run に現れず、水平線には原文位置が付かない（`⸻` のみ）。
  - そのためフェーズ 1 では、**水平線（`thematicBreak`）を同じ `LinkTextView` 内の区切り段落として描画する**ところまで対応し、既知の段落は一括パース済みのリンク属性をそのまま引き継ぐ。**表を含む断片は当面、現行の全体フォールバック（`.inlineOnlyPreservingWhitespace`）を維持**し、表の局所原文復元・ネイティブ描画は §6.1 へ移す。

### 4.2 コードブロックの背景分離と `diff` / `patch` 装飾（`CodeBlockCard`）

- **背景コントラスト**: カード本文の背景を会話面（`.textBackgroundColor`）から分離する（ライト/ダーク両対応の微妙な面差、例: `Color.primary.opacity(0.035)`）。
- **`diff` / `patch` 言語専用装飾**:
  - 言語が `diff` / `patch` のとき、`+` 行（`+++` 除外）を薄い緑背景＋緑文字、`-` 行（`---` 除外）を薄い赤背景＋赤文字、`@@ ... @@` をアクセント色で描画する。
  - 一般言語の多言語シンタックスハイライトはフェーズ 1 では導入しない（依存ゼロ・低保守負荷を維持）。

### 4.3 回答末尾コピー・ターン単位の変更ファイル要約・メタ情報

- **回答末尾のコピーボタン**:
  - 回答末尾にコピーボタンを配置する（長文で先頭まで戻る手間をなくす）。
  - 既定のコピー対象は現行と同じ **ターン内の全回答テキスト（生 Markdown）** とし、途中発言を取りこぼさない。
- **ターン単位の変更/編集対象ファイル一覧と失敗の可視化**:
  - 個々のツールを展開せずに全体像を把握できるよう、ターン単位で「取得できた変更/編集対象ファイル一覧」と「失敗ツール」のコンパクトなサマリを表示する。
  - **抽出元と成功条件**:
    - **Codex**: 完了（`status == "completed"`）した `file_change` の構造化 `path`（App Server の `input` 配列直下と旧 JSONL の `input.changes` 配列の両経路に対応）。
    - **ACP（agy）**: 完了したツールのうち、`input.Path`（大文字キー含む）に加えて `Target` / `Replacement` / `Content` などの編集根拠があるもののみを「**編集対象**」として抽出する（`Path` 単独は読取ツールにも出るため対象外。既存の `toolFileURLs` は大文字 `Path` 非対応かつ絶対パス直開きのため流用しない）。
    - 失敗・処理中のツールは成功済み変更（編集対象）の件数から外し、失敗は別途失敗バッジで示す。既存履歴で入力が欠ける場合は取得できた分だけ表示する。
  - **重複排除とリンク有無**:
    - パスで重複排除してから表示名に変換する。
    - **フェーズ 1 の一覧は全件テキスト表示とする**（誤って作業ルート外や同期元の同名別ファイルを開くリスクを防ぐ）。後続でファイルを開く導線を追加する場合は、空の `cwd`・同期元の絶対パス・`..`・シンボリックリンクによるルート外解決・同期先の別チェックアウトを §6.4 と同じ基準で検証する。
- **メタ情報の正確な表記**:
  - `Turn` には確定終了時刻がないため、所要時間は計測値が存在する場合にのみ表示する。
  - `usage` はプロバイダによってコンテキスト使用量も表すため、一律に「ターン消費トークン」とは表記せず、既存の `UsageSummary.displayText`（「使用量 ...」）の意味を保つ。
- **フォントサイズ統一**:
  - `turnDateDividerLabel`、`handoffLinkRows`、`ToolFileView` 等で `.font(...)` 直指定になっている箇所を `.shioriFont(...)` へ統一する。

### 4.4 ACP 部分更新マージ修正とツール呼び出し要約表示

#### 前提修正: ACP `tool_call_update` の部分更新マージ（Go コア）

- [internal/app/acp.go](../internal/app/acp.go#L673-L705) は `tool_call` / `tool_call_update` の通知ごとに `domain.Event` を丸ごと作り直しているため、`status` だけの完了通知で `title` や `rawInput` が消える。
- また `eventBuffer.clear()`（[run.go](../internal/app/run.go#L345-L348)）は `pending` を消しつつ ID と `startedAt` を維持する一方、`uiRun.publish`（[ui.go](../internal/app/ui.go#L651-L659)）はイベント配列のみコピーして `Value` map を共有する。マージ用の map をそのまま公開して後続通知で書き換えると、UI が参照中のスナップショットやメモリ上の履歴が破壊される。
- 以下のマージ契約で実装する:
  1. **ターン内状態とイミュータブル公開**: `acpTurn` に `toolCallId` ごとの内部状態マップを持ち、通知ごとに**新しい `domain.Event`（および入出力のディープコピー/不変値）を組み立てて** `t.add("agy:"+id, ...)` へ渡す。公開済みの `domain.Event` とネスト済み入出力は以後に変更しない。
  2. **フィールド別マージ規則**:
     - `title`: キー省略・`null`・空文字は前値保持（未設定時は `"tool"`）。非空文字列で置換。
     - `status`: キー省略・`null`・空文字は前値保持（初回未設定時は `tool_call` が `"pending"`、`tool_call_update` が `"running"`）。
     - `rawInput`: キー省略・`null` は前値保持。オブジェクト受信時はフィールド単位で上書きマージ（非オブジェクト受信時は値ごと置換）。
     - `rawOutput` と `content`: **別々の内部フィールドとして保持**する。`rawOutput` はキー省略で前値保持・明示 `null` でクリア。`content` はキー省略で前値保持・明示 `null` または空配列 `[]` で置換クリア。最終的に公開する `output` は「`rawOutput` が非 nil なら `rawOutput`、そうでなければ保持中の `content` からテキスト抽出」の優先順で固定する。
  3. **構造化パスの正規化（絶対パス規約）**: マージにより完了通知にも `rawInput.Path` 等が残るようになるため、§1 の規約に従い ACP の既知の構造化パス項目（`Path` / `path` / `file_path` 等）は保存時に作業ルート内を相対パス化し、作業ルート外は構造化パスから除いて表示名のみにする。
  4. **保存量の計測**: 形式互換は維持されるが、flush をまたぐと大きな出力が複数バッチに残るため、フェーズ 1 のテストで flush またぎ時のバッチ保存量と詳細応答サイズを実測する。

#### 既存データからのツール要約表示（`ShioriCore` 純関数）

`summarizeToolEvent(_ event: AgentEventItem, cwd: String) -> ToolPresentation` を `ShioriCore` に追加する。履歴スキーマは変更せず、既存の `name`・`status`・`input`・`output` で判定できる範囲に絞って派生表示する（ACP の `kind` は現行イベントから Swift へ届かないため、フェーズ 1 では前提にしない）。

- **行見出し（折りたたみ時）**:
  - 種別アイコン（コマンド / 編集 / 読取 / 検索 / MCP / その他）＋ 1 行要約（コマンド文字列または対象ファイル名）＋ 成否アイコン（実行中スピナー / チェック / エラー）。
- **展開時コンテンツ**:
  - **コマンド**: コマンド行表示＋出力領域に最大高さ（例: 320pt）の縦横スクロールとコピーボタン。
  - **patch がある編集（例: Codex `file_change` の unified diff）**: `kind` と実際の patch 形式（ハンクヘッダ等）を確認のうえ、unified diff の場合のみ赤/緑の差分行表示＋取得できた `+N / -M`（最大高さ 360pt スクロール）。追加・削除時にファイル全文が入るケースは差分行と混同しない。
  - **patch が無い編集要求（例: agy の `Target` / `Replacement` / `Content`）**: 「編集要求の要約」として置換前/置換後または作成内容を見やすく表示し、確定変更行数や適用済み結果と誤認させない。
  - **生 JSON**: 必要なときだけ確認できるよう下部のサブ折りたたみへ退避。

---

## 5. フェーズ 2 詳細設計: 実行中 UI 安定化・思考・進行状態

### 5.1 `.id(turnRenderIdentity)` 撤去の独立検証（案 A）

#### 現行の挙動と落とし穴

- macOS アプリは実行中の詳細を約 1 秒間隔でポーリングし（[AppStore.swift](../macos/Sources/ShioriApp/AppStore.swift#L1936-L1948)）、描画用 ID が変わるたびに `.id(turnRenderIdentity(turn))` により `TurnCardView` 全体を再生成している。
- 一方、[MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L153-L158) の `updateNSView` はすでに `invalidateIntrinsicContentSize()` を呼んでおり、イベント行の `ForEach` もすでに `\.offset` をキーに、`AgentEventItem.==` も UUID を除外している（[Models.swift](../macos/Sources/ShioriCore/Models.swift#L736-L760)）。
- ただし AppKit の実測で、**同じ `NSTextView` に `setAttributedString` で追記差し替えを行うと、テキスト選択範囲が末尾カーソルへ外れる** ことが判明している。また `updateNSView` がホバーを無条件キャンセルするため、更新後にリンク上へカーソルが残る場合の再評価も必要になる。

#### 修正方針

- `.id(turnRenderIdentity)` 撤去は他の見た目変更と混ぜず、独立した変更として実施する。
- `LinkTextRepresentable.updateNSView` を強化する:
  1. 差し替え前に `selectedRange` と選択中文字列を取得し、新しい `NSAttributedString` の同一位置に同一文字列が存在すれば `setSelectedRange` で選択を復元する。
  2. 更新後にウィンドウ内の現在マウス位置でリンクホバーを再評価する。
- 展開状態の親リフト（案 B）は、画面外スクロール後に戻ったときの展開保持が必要になった場合に絞る。再描画漏れが局所的に再現した場合は、`TurnCardView` 全体ではなく問題のビューのみ再生成対象を絞る。

### 5.2 進行停止理由の優先表示と、思考・Plan の可視化

- **進行停止理由を最優先に表示**:
  - 承認待ち（`PermissionRequestsView`）および `crit` レビュー待ち（`RunningStatusBanner`）など、**次に人が対応すべき状態**を最優先の導線として維持・強調する。
  - `RunningStatusBanner` はすでに実行中コマンドと経過時間を表示しているため、その経路を活かし、ツール実行がない思考中フェーズに限って最新の思考要約（見出しまたは末尾 1 行）を補助表示する。
- **思考（Thought）の独立表示**:
  - 「アクティビティ」から分離し、独立した折りたたみブロックにする。中身は控えめなセカンダリ色の `MarkdownTextView` で描画し、見出し・箇条書きを読めるようにする。
- **既存 agy `plan` 通知からのチェックリスト表示**:
  - agy ACP の `sessionUpdate: "plan"` は現在も [acp.go](../internal/app/acp.go#L705-L707) の `default` 経由で `raw` 履歴に保存されている。履歴スキーマを変えず、UI 側で既存の `raw` イベント（`line` ルート直下に `sessionUpdate` がある形に加え、実際に保存される JSON-RPC の `params.update` 形式）から最新の `plan` エントリを抽出してチェックリスト表示し、`otherRaw` から除外する。

---

## 6. フェーズ 3 詳細設計: 後続機能と仕様化が必要な領域

### 6.1 独立 Markdown ブロック（GFM テーブル・水平線・Alert）

フェーズ 1（単一 `LinkTextView`＋水平線の区切り段落・表の全体フォールバック維持）から、表の局所原文復元またはネイティブ表（`Grid`）・区切り線（`Divider`）・Alert カードへ発展させる際は、以下の事前仕様化を必須とする:

1. **参照リンク定義の共有**: 分割パース前に文書全体から `[id]: url` 定義を抽出・引き継ぐか、全文パース後の AST から各描画ブロックへ投影し、水平線や表をまたぐ `[結果][ref]` のリンク属性が消えないこと。表の局所原文復元を採る場合も、区切り行・空セルのみの行を含む原文範囲の取得方法とセル内参照リンクのクリック可否を先に定めること。
2. **境界構文の正確な扱い**: Setext 見出し、リスト内インデント付きフェンス、エスケープされたパイプ（`\|`）を誤判定しないこと。
3. **選択可能範囲の明文化**: ブロックをまたぐ選択が切れる境界（コードブロック・表・Alert）を利用者にとって自然な単位に限定し、既存のインデント付きフェンス・段落またぎ選択・ファイル/Web リンクテストをすべて通すこと。

### 6.2 初出順アクティビティの整理と、条件付きの時系列表示

- `eventBuffer`（[run.go](../internal/app/run.go#L289-L343)）および履歴再生（[history.go](../internal/state/history.go#L286-L315)）は同一イベント ID を初出位置で上書きするため、`turn.Events` が保持するのは「初出順」であり、ツール完了時点と途中本文の厳密な時系列は復元できない。
- したがって既存履歴の活動表示は **「初出順の活動」** と定義し、連続する完了済み読取/検索ツールのみコンパクトな 1 行へ集約する。
- 本文結合は現行の `steer` 区間単位を基本とする。将来的に途中挿入表示や「最終回答のみコピー」を導入する場合も:
  - 開いたフェンスコードブロックをツール・思考境界で分断しないこと。
  - 最終回答の区別はプロバイダ側が明示的な属性（例: Codex `phase` 等）を提供する場合に限り、旧履歴や ACP の末尾断片から推定しないこと。

### 6.3 会話内検索とショートカット割り当て

- 会話内検索を実装した時点で、以下のショートカット割り当てへ整理する（[ShioriApp.swift](../macos/Sources/ShioriApp/ShioriApp.swift#L116-L122)）:
  - 会話を開いているとき: `⌘F` = 会話内検索、`⇧⌘F` = スレッド検索（サイドバー）
  - 会話を開いていないとき: `⌘F` でもスレッド検索を開く
- 初回の検索対象は利用者の指示と回答本文に絞り、マッチ箇所へ直接スクロール・ハイライトできるようにする。

### 6.4 バッククォート内ファイルパス自動リンク（安全要件付き後続項目）

- 既存の `markdownLinkTarget` は絶対パスも解決し、Quick Look はシンボリックリンクをたどる（[MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L6-L30), [L348-L352](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L348-L352)）。同期先マシンでは元の `cwd` に対応するローカルプロジェクトが未登録の場合もある。
- 自動リンクを導入する場合は、**対応付け済みのローカル作業ルートが存在するときのみ有効**とし、`..` およびシンボリックリンクを解決した実体パスが作業ルート配下に収まるファイルだけをリンク対象とする。

### 6.5 Go コア履歴スキーマ拡張の再検討条件

フェーズ 1〜2 は既存データからの派生表示で完結させる。将来、Codex の `plan` スナップショットや構造化 `diff` / `toolKind` を履歴へ保存する場合は、以下すべてを満たすことを前提ゲートとする:

1. **旧コア再生検証**: 新規バッチと後続連番レコードを旧コアの `validEvent` で再生し、停止しないこと（未知 `type`・同一 ID の型変更を禁止）。
2. **同期量と 64 MiB 応答上限の実測**: 15 秒ごとの不変バッチ確定で各版が `history/` に残る前提で、JSON 化後の増分バイト数と詳細応答サイズ（64 MiB 上限）を計測し、二重保存を避けること。
3. **構造化パス規約の徹底**: `diff.path`・`locations`・パッチヘッダを含め、新規の構造化パスは作業ルート内の相対パスに限定し、範囲外はリンクなしの純粋な表示名にすること。

---

## 7. 確定方針（レビュー合意事項）

| 論点 | 確定方針 |
| --- | --- |
| 1. レンダリング基盤 | **AppKit + SwiftUI を維持**。表・コード・本文またぎの選択や検索が必須になり、ネイティブ試作で満たせない場合にのみ `WKWebView` を再評価する |
| 2. シンタックスハイライト | **初回はコード背景分離＋`diff`/`patch` の行装飾まで**。多言語ハイライト・外部パッケージは保留 |
| 3. 回答末尾コピーの対象 | **既定は現行と同じターン内の全回答テキスト（生 Markdown）**。プロバイダが最終回答を明示できる場合のみ将来的に個別コピーを追加 |
| 4. `.id(turnRenderIdentity)` 撤去 | **案 A を独立変更として検証**。案 B（展開状態の親リフト）は画面外から戻ったときの展開保持が必要な場合に限定 |
| 5. Diff / Plan のデータ源 | **既存データからの派生表示を優先**（Diff は既存 patch から表示時派生、agy の Plan は既存 raw 通知から抽出）。履歴への新規保存は §6.5 のゲートを満たす場合のみ再検討 |
| 6. 検索ショートカット | 会話内検索の実装時点で、**会話表示中の `⌘F` を会話内検索、`⇧⌘F` をスレッド検索**（会話未表示時は `⌘F` もスレッド検索） |

---

## 8. 検証計画

### フェーズ 1 検証

- **Go テスト（`go test ./...`）**:
  - `internal/app`: ACP で `tool_call → status のみ → flush → rawOutput または content のみ → 完了` を通し、ライブ詳細と履歴再生で同一 ID・初出順・`startedAt`・入出力・完了状態が一致すること。
  - 公開済み `domain.Event` の map・入出力ネストが後続通知で破壊されないこと、`content: []` や `null` のマージ規則どおりに動くこと。
  - 初回の空入力からコマンドが到着するケース、同一 ID 更新で `commandLoopGuard`（[loop_guard.go](../internal/app/loop_guard.go#L44)）が二重計上しないこと。
  - 構造化パス項目の作業ルート内相対化（ルート外は構造化パス除外・表示名のみ）と、flush またぎ時のバッチ保存量計測。
- **Swift テスト（`swift test --package-path macos`）**:
  - `markdownAttributedText` / `markdownParagraphs`: 見出し前余白、リスト間隔、タスクリスト、インラインコード属性、水平線の区切り段落。同一非コード断片の区切り前後で参照リンクの `.link` 属性と段落またぎ選択が維持されること、表を含む断片が既存どおりフォールバックすること。Setext 見出し・インデント付きフェンス・既存ファイル/Web リンクテストの回帰なし。
  - `CodeBlockCard`: `diff` / `patch` 行の装飾分類（ハンク内の `+++` / `---` 始まり実データ行の扱いを含む）。
  - `summarizeToolEvent`: ツール分類、Codex `file_change`（App Server / 旧 JSONL 両経路、追加・削除時のファイル全文と unified diff の識別）、ACP の編集根拠判定（`Target`/`Replacement`/`Content` なし `Path` は読取扱い、`Target`/`Replacement` は編集要求要約）、ターン単位の変更/編集対象一覧（失敗・処理中除外、パス重複排除、全件テキスト表示）と失敗要約。
- **実画面検証**:
  - `mise exec -- ruby macos/build_app.rb` でビルドし、ライト/ダーク/文字サイズ 11pt・13pt・18pt で引用バー・コード背景・余白・変更一覧を確認。

### フェーズ 2 検証（`.id(turnRenderIdentity)` 撤去の合格条件）

実際の会話スクロール階層（`ScrollView` + `LazyVStack` + `AppStore` 更新経路）で以下をすべて確認する:

1. **同一ターンの状態遷移**: 本文なし → 初回表示 → 折り返す追記 → 完了 で `LinkTextView` の文字列と高さが欠けずに更新されること。
2. **選択とホバー**: 追記前後で選択箇所のテキストが変わっていなければ選択範囲が維持され、リンクホバーが更新後の位置で再評価されること。
3. **スクロール挙動**: 末尾にいる間は追記に追随し、末尾を離れて過去を読んでいる間はスクロール位置を保持すること。
4. **再レイアウトと再表示**: 画面外スクロールからの再表示、ウィンドウ幅変更、文字サイズ変更で高さ崩れや表示欠けが起きないこと。
5. **折りたたみ維持**: 追記・ポーリング更新中に展開済みのツール・思考が閉じないこと。
