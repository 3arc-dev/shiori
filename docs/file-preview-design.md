# ファイル・リンクプレビューの設計

macOS アプリの会話内リンク操作と右ペインのプレビュー、およびコード表示のシンタックスハイライトを整理する。既存の AppKit（`NSTextView`）+ SwiftUI 基盤を維持して外部依存を追加せず、`QLPreviewView`（Quick Look）への丸投げを廃止する。UTF-8 テキストと画像は右ペインで自前表示し、それ以外のファイルと Web リンクは OS に委譲する。 [右ペイン分割](../macos/Sources/ShioriApp/ContentView.swift#L939) · [リンクとプレビュー実装](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L986)

## リンク操作と振り分け

| 操作 | 対象 | 挙動 |
| --- | --- | --- |
| ホバー（約 0.5 秒） | ファイルリンク | 存在し読み取れる通常ファイルに限り、フルパス（最大 2 行・中間省略）の小ポップオーバーを表示する。 |
| ホバー（約 0.5 秒） | Web リンク（`http` / `https`） | `LPMetadataProvider` で取得したリンクカード（`LPLinkView`）のポップオーバーを表示する。 |
| 左クリック | UTF-8 テキスト・画像 | 右ペインを開いて表示する。テキストに行番号指定があれば該当行へスクロールし強調する。 |
| 左クリック | 上記以外の通常ファイル | 右ペインは開かず `NSWorkspace.shared.open` で既定アプリに渡す。ただし実行系（`.app`・`UTType.executable`・`.pkg`・`.mpkg`・`.dmg`・`.command`）は誤実行防止のため `Finderで表示` にフォールバックする。 |
| 左クリック | 存在しない・読めないファイル | エラー理由（「ファイルが見つかりません」等）の小ポップオーバーを表示する。 |
| 左クリック | Web リンク（`http` / `https`） | 中間メニューを出さず、`NSWorkspace.shared.open` で即座に既定ブラウザを開く。 |
| `⌘+クリック` | ファイルリンク | 右ペイン対象であっても直接既定アプリで開く（実行系は `Finderで表示`）。 |
| 右クリック | ファイルリンク | 右ペイン対象は `プレビュー` / `既定のアプリで開く` / `Finderで表示` / `リンクをコピー`。非対象ファイルは `プレビュー` を除いた項目（実行系は `既定のアプリで開く` も除く）を出す。 |
| 右クリック | Web リンク | `ブラウザで開く` / `リンクをコピー` を出す（小ポップオーバーの `プレビュー` 項目は置かない）。 |

## ファイル種別の判定

シンボリックリンク解決後の実体パスが通常ファイル（`isRegularFile`）かつ読み取り可能（`isReadableFile`）であることを確認した上で、次の優先順で判定する。

1. **画像**: `UTType.image` または主要画像拡張子（`png`, `jpg`, `jpeg`, `gif`, `webp`, `heic`, `tiff`, `tif`, `bmp`, `ico`）に該当し、`NSImage` として読み込めるもの。`.svg` は `NSImage` で描画できれば画像、できなければテキスト判定へ進める。
2. **UTF-8 テキスト**: 先頭最大 8 KiB に NUL バイト（`0x00`）を含まず、読み取り末尾のマルチバイト文字途切れを除いた範囲が有効な UTF-8 としてデコードできるファイル（0 バイトの空ファイルを含む）。macOS の UTType 登録に依存しないため、`.go`・`go.mod`・`.rb`・`.toml`・`.tsx`・`.jsonl`・`Makefile`・`Dockerfile`・拡張子なしスクリプトもすべて対象になる。
3. **OS 委譲**: 画像でも UTF-8 テキストでもない通常ファイル（PDF・Office・音声・動画・アーカイブ・バイナリ等）。実行系のみ `activateFileViewerSelecting`（Finder 選択表示）、それ以外は `NSWorkspace.shared.open` を使う。

右ペインで一度に読み込むテキスト量は先頭 **1 MiB**（UTF-8 文字境界まで）を上限とし、超える場合は切り詰め表示である旨の案内と「既定のアプリで開く」導線を出す。

## 行番号の解決とスクロール連動

リンク文字列からファイルパスと 1 始まりの行範囲（`ClosedRange<Int>`）を分離して解決する。 [現行のリンク解決](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L7)

| 記法 | 例 | 解釈 |
| --- | --- | --- |
| フラグメント | `file:///a/b.go#L42`、`src/b.go#L42-L58`、`#L42-58`、`#L42C3-L58C1` | `L` / `l` に続く開始行・終了行を取り出す（列指定 `C...` は無視）。 |
| コロン接尾辞 | `/a/b.go:42`、`src/b.go:42:10`、`src/b.go:42-58`、`README.md:12` | パーセントエンコードされていない生 `:` の末尾行指定を取り出す。`file:///tmp/literal%3A12` のようなエンコード済み `%3A` はファイル名の一部として保持する。 |

- フラグメントとコロン接尾辞の両方がある場合はフラグメントを優先し、`endLine < startLine` は単一行 `startLine...startLine` に正規化する。
- `NSAttributedString` の `.link` 属性および「リンクをコピー」で得る URL は行番号を含まないクリーンなファイル `URL` を保ち、行範囲は別のカスタム属性として保持する。
- 右ペインの状態は要求ごとの一意識別子を含む `FilePreviewTarget(id, url, lineRange)` で持つ。同じファイルの別行リンクや同一リンクの再クリックでも `id` が更新され、毎回対象行へスクロールし直す。
- 表示時は行範囲を `1...総行数` にクランプし、`startLine` がペイン上部（数行分の余白を残した位置）に入るようスクロールした上で、`startLine...endLine` の行背景を強調する。

## 右ペインと描画構成

[FileLinkPreviewPane](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L1099) のヘッダと本文を次の構成に置き換える。

- **ヘッダ**: ファイル名（行範囲がある場合は `agy.go:42` / `agy.go:42-58` 表記、ホバーでフルパス表示）、Markdown（`.md` / `.markdown`）時の `表示` / `ソース` 切替、全文コピー（テキスト時）、既定のアプリで開く、Finderで表示、閉じる。
- **Markdown の初期モード**: 通常は既存の [MarkdownTextView](../macos/Sources/ShioriApp/ContentView.swift#L3079) を再利用した `表示`（リッチ表示）で開き、**行番号指定付きで開いた場合のみ該当行へ移動するため `ソース` で開く**。右ペイン内のリンククリックも同じ振り分け規則を通す。
- **テキスト／コードビュー**: `NSScrollView` 内の読み取り専用 `NSTextView` 1 つで描画し、複数行ドラッグ選択・`⌘C`・`⌘A` をネイティブのまま通す。左ガターの行番号と指定行範囲の背景ハイライトは [LinkTextView の背景描画](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L721) と同様に `drawBackground(in:)` で描き、選択・コピー文字列に行番号が混入しないようにする。文字サイズは設定の `fontSize` に連動する。
- **画像ビュー**: 右ペイン内に `scaledToFit` で中央表示する。

## シンタックスハイライト

外部パッケージは追加せず、`ShioriCore` に前進スキャン方式の軽量レキサ（言語判定＋トークン範囲列の純関数）を置き、`ShioriApp` でライト／ダーク外観に応じた色を付与する。右ペインのコード／ソース表示と、会話本文の [CodeBlockCard](../macos/Sources/ShioriApp/ContentView.swift#L3380) で共通利用する。

- **対象言語と判定**: 拡張子、ファイル名（`Makefile`, `Dockerfile`, `Gemfile`, `Rakefile`, `go.mod` 等）、先頭行の shebang、コードフェンス言語名から判定する。初期対象は Go、Ruby、Swift、TypeScript / JavaScript、Python、Shell、Rust、C / C++ / Java / Kotlin、JSON / JSONL、YAML、TOML、SQL、HTML / XML / CSS、Markdown とし、`diff` / `patch` は既存の [classifyDiffLines](../macos/Sources/ShioriCore/MessageFormatting.swift#L30) をそのまま使う。
- **トークン種別と上限**: トークンは `keyword`・`type`・`string`・`number`・`comment`・`function`・`property` の最小構成に絞る。256 KiB を超えるテキストや未対応形式はハイライトを省き、無着色の等幅テキストとして表示する。

## 対象外

- 画像のアプリ内ズーム・パン UI（拡大は既定アプリのプレビュー.app に委ねる）
- 右ペイン内でのファイル編集・保存
- Web ページのアプリ内レンダリング（`WKWebView`）
- ツール「生データ」折りたたみ内の [ToolFileView](../macos/Sources/ShioriApp/ContentView.swift#L2928) の変更

## 変更箇所と受け入れ確認

| 領域 | 変更箇所と確認内容 |
| --- | --- |
| リンク解決・種別判定・ハイライト（`ShioriCore`） | リンクからのパス＋行範囲抽出（`#L`・`:line`・`%3A` 保護）、UTF-8 テキスト／画像／OS 委譲／実行系フォールバックの判定（`.go`・拡張子なしスクリプト・NUL 含むバイナリ・1 MiB 超過）、主要言語（Go・Ruby 等）のトークン分割を単体テストで確認する。 |
| リンク操作・右ペイン・コードブロック（`ShioriApp`） | `MarkdownLinkText.swift` から `QLPreviewView` を除去し、左クリック／`⌘+クリック`／右クリック／ホバーの振り分け、右ペインの行番号ガター・行スクロール・対象行ハイライト・Markdown `表示`/`ソース` 切替、`CodeBlockCard` のハイライト適用を実装する。 |
| 結合テスト・実機確認 | `swift test --package-path macos` で右ペイン開閉、エディタ幅維持、同一ファイル別行への再スクロール、選択コピーに行番号が混ざらないことを確認し、`ruby macos/build_app.rb` でビルドを通す。 |
