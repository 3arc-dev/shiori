# shiori

自分のマシンで codex / pi / agy / claude / cursor のスレッドを管理する macOS アプリと CLI。

- **codex / pi / claude / cursor**: UI からの送信に加え、CLI（`shiori run`）でパススルー実行できる。実行ログとセッション ID はすべてローカル状態ディレクトリに保存され、アプリからもそのまま閲覧・継続できる。
- **agy**: CLI パススルーには非対応。代わりに UI と同じ ACP セッション経由で実行する: UI の「送信」ボタン、または CLI の `shiori run` / `handoff`（フォアグラウンド・`--background` 両方）から起動する。権限要求は UI または `shiori answer` で回答できる。`shiori draft` は他プロバイダと同じく下書き保存のみ。

## プロバイダの一時無効化（SHIORI_DISABLED_PROVIDERS）

Antigravity の追加利用規約が更新され、無改造の harness をサポートされたインターフェース経由で使うことは許可されたため、agy は通常どおり利用できます（既定の無効化なし）。運用上プロバイダを一時停止したいときは `SHIORI_DISABLED_PROVIDERS` 環境変数（カンマ区切り。空文字なら無効なし）で指定できます。指定されたプロバイダは CLI（`draft` / `run` / `handoff`）、GUI の送信・ハンドオフ先、モデル一覧取得、ACP 子プロセスのすべての経路で「<プロバイダ> は現在無効化されています」と拒否されます（既存スレッドは閲覧のみ可能）。

既定値は Go コア `internal/domain/types.go` の `DisabledProviders`。macOS UI は `macos/Sources/ShioriCore/Models.swift` の `ProviderKind.disabled`、旧 Node 実装は `src/types.ts` の `DISABLED_PROVIDERS` も同じ既定を持つ。

## 前提

- Go 1.27（ビルド時。配布後の実行バイナリ単体では Node.js 不要）
- 利用するプロバイダーの CLI がインストール済みで、ログイン済みであること
  - codex: `codex`
  - pi: `pi`
  - agy: `/opt/homebrew/bin/agy` があればそれを使い、なければ PATH の `agy`（`SHIORI_AGY_BIN` で上書き可能）
  - claude: `claude`（`SHIORI_CLAUDE_BIN` で上書き可能）
  - cursor: `cursor-agent`（なければ `~/.local/bin/cursor-agent` / `~/.local/bin/agent` / PATH の `agent`、`SHIORI_CURSOR_BIN` で上書き可能）
- agy は ACP に対応していること。許可モード（毎回確認 / 読み取り・許可済みは自動許可 / サンドボックス内で自動許可）はネイティブ UI からのみ変更できる。

エージェントの実行とモデル一覧の取得では、各 CLI が自身の認証を管理する。利用枠の取得は別経路で、OpenCodeGo の明示キーと認証ファイルの扱いは [OpenCodeGo の設定](#opencodego-の-ai-利用枠-api-キー)を参照。Cursor の認証ファイルやキーチェーンは利用枠の取得に使わない。

## CLI リファレンス

インストール済みの実行パスは `~/.local/bin/shiori`（PATH が通っていれば `shiori`）。プロンプト引数に `-` を渡すか省略すると標準入力（stdin）から読む。

### サブコマンド一覧

| コマンド | 用途 |
| --- | --- |
| `shiori projects [--json]` | 登録済みプロジェクト一覧を表示（TSV または JSON） |
| `shiori projects add [options]` | プロジェクトを登録（プロバイダは起動しない） |
| `shiori projects update <NAME\|ID> [options]` | プロジェクト設定を更新（`--clear-add-dirs` 対応） |
| `shiori projects remove <NAME\|ID> [--json]` | プロジェクトを削除 |
| `shiori run [options] "prompt"` | `codex` / `pi` / `claude` / `cursor` をパススルー実行しログを保存。`agy` は UI と同じ ACP セッション経由で実行し、権限要求は `shiori answer` で回答する |
| `shiori handoff <ID> [options] "次の指示"` | 実行済みスレッドを別プロバイダの新規スレッドへ引き継ぐ（メモ作成 → パッケージ → 子作成 → CLI は子を実行） |
| `shiori subsession spawn --parent <ID> [options] "prompt"` | 実行中の親の下で子をバックグラウンド起動する |
| `shiori subsession wait <ID>... [--timeout 秒] [--json]` | 子の初回ターンの状態を照会し、完了・承認待ちまで短時間待つ |
| `shiori wait <ID> [--timeout 秒] [--json]` | 実行中のスレッドが終わるまで待機し、`run` と同じ出力・終了コードで返す |
| `shiori draft [options] "prompt"` | どのプロバイダも起動せず下書きだけ保存（アプリに新着通知） |
| `shiori list [--project NAME\|ID] [--cwd DIR] [--archived] [--json]` | スレッド一覧を表示（TSV または `updatedAt`・`lastTurnStatus`・`project` 付き JSON）。アーカイブは既定で隠れ `--archived` でのみ表示、`--project` / `--cwd` で絞り込み |
| `shiori show <ID> [--last\|--all\|--json]` | スレッドの回答テキスト（既定は最終ターン）または JSON を出力。turnId を渡すと所属スレッドを案内する |
| `shiori rename <ID> [--json] "新しい名前"` | セッション名を変更する（最大 80 文字。短縮セッション番号にも対応） |
| `shiori answer <ID> <要求ID> <accept\|decline>` | Codex の保留中の Computer Use アプリ許可、または agy の保留中の権限要求に回答する（agy は選択肢 ID を指定） |
| `shiori status [--json]` | 解決済みの状態ルート・マシン ID・スレッド件数・webhook 設定の有無・serve.lock 保持を表示。GUI と CLI の表示ルートの照合に使う |
| `shiori --version` | 実行中のバイナリのバージョン（配布ビルドはリリース値、`go build` はコミットハッシュ）を表示。PATH 上の実体確認に使う |
| `shiori migrate --from <旧バックアップ> --to <新ルート> [--json]` | 旧 TS 形式の状態を新レイアウトへ変換・照合する |
| `shiori serve [--exit-on-stdin-close]` | 読み取り専用の Unix ソケット（`local/run/shiori.sock`）を起動（ブラウザ・HTTP・`--port` は廃止） |

### `run` / `draft` 共通オプション

- `--project <NAME|ID>`: 登録済みプロジェクトの `cwd`・追加ディレクトリ（`additionalDirs`）を自動引き継ぎ
- `--provider <codex|pi|agy|claude|cursor>`: プロバイダを指定（`--thread` 指定時は省略可）
- `--model <MODEL>`: モデル ID を指定。`pi` は `provider/model` 形式（例: `opencode-go/glm-5.3`）、`codex` / `claude` / `cursor` はモデル ID またはエイリアスをそのまま指定（例: `gpt-5.4`, `opus`, `auto`）
- codex / claude のモデル未指定時はモデルフラグを渡さず各 CLI の設定に従う。`--thread` で継続すると、そのスレッドに保存されたモデル指定を引き継ぐ。
- `--effort <low|medium|high|xhigh|max>`: 推論強度を指定（`codex` では `max` 指定時に `xhigh` として適用、`claude` は 5 段階に対応）
- `--fast` / `--no-fast`: codex の Fast モード（`service_tier=fast`）を有効/無効化
- `--cwd <DIR>`: 作業ディレクトリを指定
- `--additional-dir <DIR>` / `--add-dir <DIR>`: 追加ディレクトリを指定（複数指定可）
- `--thread <ID>`: 既存スレッドに続きのターンを追加（`--provider` 省略時はスレッドのプロバイダを引き継ぐ）
- `--background` / `-b`（`run` のみ）: プロバイダを切り離してバックグラウンド起動し、すぐ `thread: <ID>`（`--json` 時は JSON）を `stdout` に返して終了。`agy` も ACP セッションで実行され、権限要求は `shiori answer` で回答する
- `--notify`（`run` のみ）: このターンの完了を設定済み Webhook に通知
- `--notify-webhook <URL>`（`run` のみ）: このターンの通知先 URL を明示（通知も有効化）
- `--on-done <コマンド>`（`run` のみ）: 完了・失敗・中断後にシェルコマンドを実行（`SHIORI_THREAD_ID`, `SHIORI_TURN_ID`, `SHIORI_STATUS`, `SHIORI_THREAD_STATUS`, `SHIORI_EXIT_CODE`, `SHIORI_PROVIDER`, `SHIORI_EVENT_FILE`, `SHIORI_ERROR_KIND` を環境変数で渡す）
- `--json`（`run` のみ）: 完了後のスレッド JSON 全体を標準出力へ返す

### `handoff` — 別のプロバイダで続ける

実行済みスレッド（親）の内容を引き継いだ別プロバイダの新規スレッド（子）を作る。親の provider・セッションは変更しない。

- `shiori handoff <親ID> --provider <子provider> --model <MODEL> [--effort E] [--fast|--no-fast] [--no-memo] [--turns N] [--new] [--cancel] [--json] "次の指示"`
- `--provider`: 必須。親と同じ provider は拒否（継続は `run --thread`）。`--model` 必須、子が codex/pi/claude では `--effort` も必須（agy/cursor 子は省略可）。
- 既定では親スレッドに「引き継ぎメモ」作成ターンを 1 つ追加して旧プロバイダに状況をまとめさせる（`--no-memo` で省略。親が agy のときは自動作成しない）。メモが失敗してもメモなしパッケージで続行する。
- 子の最初のプロンプト（パッケージ）は「メモ + 直近ターン（既定 5 件、`--turns` 1〜50）+ 全文記録ファイルの参照 + git status / diff --stat + 次の指示」。合計 128 KiB 上限で切り詰める。
- CLI は子（agy を含む）を即時実行し `run` と同じ出力・終了コードで返す（agy 子は ACP セッション経由）。
- GUI の「別のプロバイダで続ける」では子を作った直後に全プロバイダで自動送信する（人の「送信」操作は不要）。
- 再実行は冪等: 完了済みなら「既にハンドオフ済みです」で終了 0。引数が前回と違う進行中レコードは拒否し、`--cancel` で破棄できる。`--new` で 2 つ目の子を作れる。
- 親子リンクは `local/handoffs/`（ローカル専用・同期対象外）に記録し、`show`（stderr）/ `list --json` / GUI で表示する。他マシンでは自動で繋がらない点は既知の限界。

```sh
# 8. codex で進めた作業を pi に引き継ぐ（メモ作成 → パッケージ → pi 子を実行）
shiori handoff <親ID> --provider pi --model opencode-go/glm-5.3 --effort xhigh "続きを進めて"

# 9. agy に引き継ぐ（CLI でも ACP セッションで即時実行される）
shiori handoff <親ID> --provider agy --model <agyモデル> "続きを進めて"
```

限界: 子は必ず新規セッション（親のセッション ID は引き継がない）。全文記録ファイルと進行レコードは作成マシンのローカル専用で、他マシンからは見えない。`--background` には対応しない。

### 端末からサブセッションを起動する

```bash
shiori subsession spawn --parent '#a3' --json "テストの失敗原因を調べて"
shiori subsession wait '#b7' '#c9' --timeout 20 --json
```

- `spawn` には実行中のローカルな親スレッドを指定する。親の現在のターンに子を紐づけ、作業ディレクトリを引き継ぐ。許可モードは MCP と同じ規則で継承・変換し、子の結果は親へ届く。
- `--provider`、`--model`、`--effort`、`--title` は任意。親ターンが同じ間は、同じ指示・設定・`--request-id` で再試行すると同じ子 ID が返る。親ターンが進んだ後は新規の委任になる。`--json` の出力には `threadId`、`status`、取得できた場合は `shortId` が含まれる。
- `wait` は 1〜4 件を指定でき、いずれかが承認待ちか終了状態に達した時点で返る。`--timeout` は 0〜30 秒（既定 20 秒）で、0 は即時照会。時間切れでも各子の現在の状態を返す。親の終了後も使え、子に追加指示した後も委任時の初回結果を取得できる。JSON では `subsessions` 配列を返す。
- 親子の確認には `shiori list --json`、承認への応答には `shiori answer`、子への追加指示には `shiori run --thread <子ID>` を使う。

### セッション参照・サブセッション・下書き作成（ローカル MCP）

各プロバイダの実行時にはローカル MCP サーバー `shiori` が接続され、以下のツールが使える。

- **`read_session`**: 短縮セッション番号（例: `a3` / `#a3`）またはフル ID を指定して別セッションの会話履歴を読み込む。読み取り専用やプランモードでも利用できる。
- **`spawn_subsession`**: 親スレッドの下にサブセッションを起動して作業を委任する。結果は親に非同期で届く。サブセッションからの再委任はできない。
- **`wait_subsessions`**: サブセッションをフル ID で指定し、状態を確認するか、初回ターンの完了・承認待ちを短時間待つ。各結果は `subsessions` 配列に入る。
- **`create_draft`**: 「この不具合の再現調査を別の shiori セッションに切り出して」と頼むと、呼び出し元の設定（プロバイダ・モデル・推論レベル・Fast・作業ディレクトリ・許可モード）を引き継いだ未送信の下書きを作成する。読み取り専用やプランモードでは無効。

Pi では `registerMcpServer` 対応版が必要。Cursor では通常の MCP 許可設定が適用される。

CLI の `<ID>` 引数（`show` / `run --thread` / `draft --thread` / `wait` / `handoff` / `answer`）でも短縮セッション番号（UUID 先頭の最短一意プレフィックス、最小 2 文字、`#` 付き可）を指定できる。`rename` でも指定できる。`list --json` には `shortId` とサブセッションの親子リンクが含まれる。GUI では `#` 付き番号のコピー、実行中の作業と経過時間の表示にも対応する。

### よく使う実行例

```sh
# 1. プロジェクトを登録・一覧確認（プロバイダは起動しない）
shiori projects add --name shiori --cwd "$PWD"
shiori projects

# 2. codex / pi をプロジェクト指定付きでパススルー実行
#    stdout: 最終ターンの回答テキスト / stderr: "thread: <ID>"
shiori run --project shiori --provider pi --model opencode-go/glm-5.3 --effort xhigh "テスト状況を要約して"

# 3. バックグラウンドで起動して後から結果を待つ
shiori run --background --project shiori --provider pi "調査を進めて"
shiori wait <ID> --timeout 300

# 4. 同じセッションで続きを実行（codex は resume、pi は --session-id を自動継続）
shiori run --thread <ID> "失敗箇所の修正案を出して"

# 5. 標準入力から長文プロンプトを渡す
printf '変更差分をレビューして\n' | shiori run --project shiori --provider pi -

# 6. agy をバックグラウンド実行し、権限要求に CLI から回答する
shiori run -b --json --provider agy --cwd ~/apps/my-app "仕様を確認して"
shiori show <ID>            # waiting_permission と要求 ID を確認
shiori answer <ID> <要求ID> <選択肢ID>

# 7. スレッド一覧を JSON で取得・回答テキストを後から読み取る
shiori list --json
shiori show <ID>
shiori show <ID> --all
```

Codex の Computer Use はアプリごとに承認を求める。許可した同じサーバーとアプリはそのターン内に限り自動許可され、履歴に記録される。機密操作の個別確認は自動許可しない。`shiori show <ID>` に表示される要求 ID と選択肢を使って CLI から回答できる。拒否すると実行は `needs_permission`（要承認）で終了する。5 分間の無応答では会話にタイムアウトエラーが残る。macOS アプリで「再試行」を押すと、同じセッションで操作の再試行を Codex に依頼する。CLI 回答用ソケットは同じ OS ユーザーから利用できるため、そのユーザーで動作するプロセスを信頼できる環境で使用する。

Codex の code-mode-only モデルで Computer Use を使う場合は、CLI の run に `SHIORI_CODEX_COMPUTER_USE=1` を指定する。GUI から使う場合は shiori の起動環境に同じ変数を設定する。これにより、その run で Codex の `code_mode_only_strict_3p_tools` が有効になる。Computer Use 以外の有効な第三者 MCP ツールも公開方法が変わるため、利用する MCP サーバーを確認してから opt-in する。指定がなければ shiori はこの設定を上書きしない。

### 承認を自動化する

macOS アプリの「設定（⌘,）」→「自動承認」で、ルールを追加・編集・削除できる。「保存」を押すと、次のターンから CLI と macOS アプリの両方に反映される。

ファイルで設定する場合は、Shiori を一度起動してから、状態ディレクトリの `local/config.json`（既定は `~/.local/state/shiori/local/config.json`）に `autoApprove` を追加する。

```json
{
  "autoApprove": {
    "mcp": [{ "server": "shiori", "tool": "read_session" }],
    "commands": ["cat xxxx", "grep (xxx|yyy)"]
  }
}
```

- `mcp` は Codex のローカル MCP ツールに適用する。サーバー名とツール名は完全一致で指定する。ツールへの引数にかかわらず許可されるため、任意実行などを受け付けるツールは登録範囲に注意する。Computer Use やユーザー入力を伴う要求は個別の承認経路を使う。
- `commands` は Codex と agy のシェルコマンド承認に適用する。構文で分割し、各コマンドの文字列全体を Go の正規表現と照合する。例の設定では `cat xxxx | grep xxx` と `grep xxx || grep yyy` が一致する。どれか一つでも不一致の場合や、リダイレクト・コマンド置換などの未対応構文がある場合は手動確認に回る。
- 許可ルールはスレッドの許可モードに関係なく照合する。シェルルールを設定すると、Codex がサンドボックス外での再実行を求める場合も通常のコマンド承認として扱う。ルールはマシン内の全作業ディレクトリに適用される。自動承認の結果は会話履歴に残る。

### 出力と終了コード（`run` / `wait`）

- **codex / pi 成功時**: 終了コード `0`。`stdout` に最終ターンの回答テキスト（`--json` 時はスレッド JSON）、`stderr` に `thread: <ID>` を出力。
- **codex / pi 失敗・中断・タイムアウト時**: 終了コード `1`。`stdout` には部分テキストを含め何も出力せず、`stderr` に `thread: <ID>` とエラー内容を出力。
- **実行中（`run` / `wait`）**: `stderr` に一定間隔（既定 15 秒、`SHIORI_HEARTBEAT_MS` で変更、`0` で無効）で `[shiori] running thread=<ID> elapsed=<N>s` を出力。
- **完了イベント記録**: 完了・失敗・中断ごとに `${SHIORI_STATE_DIR:-~/.local/state/shiori}/events/completions.jsonl` へ 1 行の JSON（`threadId`, `turnId`, `provider`, `status`, `threadStatus`, `exitCode`, `error` 等）を追記。
- **agy 成功時**: 終了コード `0`。`stdout` に最終ターンの回答テキスト、`stderr` に `thread: <ID>` を出力（`--json` 時はスレッド JSON）。権限要求があるとスレッドは `waiting_permission` になり、`shiori answer <ID> <要求ID> <選択肢ID>` で回答するまで待つ（`shiori wait <ID>` で完了を待てる）。許可モードの既定は UI と同じ `read_only` で、変更はネイティブ UI からのみ行う。

### Webhook 完了通知

完了を外部サービス（Grok Bot など）に知らせる場合は、対象の `run` に `--notify` を指定する。ターンごとの通知設定は完了処理までローカルに保存され、`--background` や GUI が完了処理を担当する場合も引き継がれる。完了処理で一時設定は削除される。GUI から開始したターンや指定のないターンは送信せず、サブセッションの完了では送信しない。親の指定されたターンが完了したときに送る。

```sh
~/.local/bin/shiori run --background --notify --provider codex "作業を進めて"
```

受信側のサービスから取得した送信先 URL を、状態ディレクトリの `local/config.json` に設定する。`projects` はプロジェクトの `repoKey` または旧絶対 cwd をキーとし、全体設定より優先する。`run --notify-webhook URL` は通知を有効にし、設定より優先する URL を指定する。通常は HTTPS を使う。Go 版では `tailscale status --json` で接続中の Tailnet に属すると確認できる IP アドレスを直指定した場合に限り、送信元を自分の Tailscale IP に固定して HTTP で直接接続する。

```json
{
  "webhook": {
    "url": "https://example.com/webhook",
    "keychainService": "shiori-webhook",
    "projects": { "/path/to/project": "https://example.com/project-webhook" }
  }
}
```

認証鍵は `SHIORI_WEBHOOK_SECRET` を優先し、未設定なら macOS キーチェーンの service を読む。次のコマンドは鍵を対話入力する（値を引数に書かない）。

```sh
security add-generic-password -a "$USER" -s shiori-webhook -w
```

送信は最大2回、各2秒でタイムアウトし、失敗しても実行結果は変わらない。通知本文には識別子、状態、終了コード、プロバイダー、モデル、プロジェクト、作業ディレクトリ、ホスト名、終了時刻が入る。失敗・停止時にはエラー種別、エラー本文、利用枠のリセット時刻が入ることがある。鍵は認証ヘッダーにだけ使う。

### OpenCodeGo の AI 利用枠 API キー

`ai-quota` の OpenCodeGo 利用枠は、Shiori の `local/config.json` に設定したキー、次いで `OPENCODE_API_KEY` 環境変数を使う。どちらも未設定の場合は、OpenCode CLI の `~/.local/share/opencode/auth.json` を参照する。

```json
{
  "opencodeGo": {
    "apiKey": "sk-..."
  }
}
```

設定したキーは OpenCodeGo の利用枠取得にのみ使い、モデル一覧の取得（pi 経由）や実行時の認証には使わない。macOS 版では「AI 利用枠」パネルの下部から保存・削除できる（保存時に利用枠を再取得する）。

## ブラウザ廃止とネイティブ UI への移行

Go 版ではブラウザ画面・HTTP リスナー・起動シークレット・Cookie・CSRF・SSE を廃止した。通常の `shiori serve` は本人所有 `0700` ディレクトリ上の `0600` 読み取り専用 Unix ソケット（`local/run/shiori.sock`）のみを提供する。ローカルの変更操作はネイティブ UI の `socketpair` または常駐デーモンの同一 UID 用 `ui.sock` を使う。agy の実行は UI の送信経路のほか、CLI の `run` / `handoff` が GUI の起動有無に依存せず独自の ACP 子プロセスで行い、権限要求にはスレッド単位の承認ソケット（`local/run/<スレッドID>.sock`）で回答する。

## デスクトップアプリ

UI の仕様改善で参照する製品と確認手順は [ベンチマークアプリの仕様調査](docs/app-benchmarks.md) を参照。

### macOS（ネイティブ SwiftUI アプリ・先行移行）

macOS 版は SwiftUI ネイティブアプリ（`macos/`）としてビルド・配布する。起動時に同梱の Go コア（`Contents/Resources/bin/shiori`）を `socketpair` で立ち上げ、`shiori://thread/<id>` URL スキーム・プロジェクト管理・検索付きモデル選択・`ai-quota` 表示・アーカイブ・他マシン閲覧専用表示に対応する。

ツールバーの「AI 利用枠」を開くと、ウィンドウ全体に各サービスの残り利用枠とリセット時刻が並ぶ。前回値をすぐに表示し、バックグラウンドで更新する。更新に失敗したサービスは前回値を引き続き表示する。「閉じる」か Esc で元の画面に戻る。

選択中のモデルに適用される利用枠が 10% 以下になると入力欄に警告が出る。0% の間は送信とキューの実行を停止し、下書きと予約済みのメッセージを保持する。利用枠は起動時から定期更新する。

アプリの「設定」で承認待ち・作業完了とエラー・新しい下書きの通知をそれぞれ切り替えられる（初期設定はオン）。通知の表示には macOS 側の通知許可が必要。アプリ起動中に状態の変化を検知して通知する。Webhook の設定には影響しない。

画像は貼り付けかクリップボタンで添付できる。1,000文字または12行を超えるテキストを貼り付けると、クリックで全文を開けるカードになる。画像とテキストの添付は下書きと送信済みの履歴に残る。入力欄では Enter で送信、Shift+Enter で改行する。`/`（codex では `$` も可）または入力欄のスキルボタンから、プロジェクト配下と選択中プロバイダ／`~/.agents/skills` のスキルを補完し、プロバイダ別のネイティブ記法（codex は `$name`、pi は `/skill:name`、claude・cursor・agy は `/name`）で挿入できる。

macOS アプリをソースからビルドするには、Xcode のコマンドラインツールと Go、Ruby を用意する。このリポジトリのルートでビルドすると、`macos/build/shiori.app` ができる。

```sh
mise exec -- ruby macos/build_app.rb
open macos/build/shiori.app
```

CLI だけをビルドする場合は `mise exec -- go build -o shiori ./cmd/shiori` を使う。

### Linux（予定）

Linux デスクトップ版は初回リリースの後に開発する。 [Linux 版の予定](linux/README.md)

## アーカイブと論理削除

起動時と 1 時間ごとに、各プロジェクト（cwd 単位）で「最新 5 セッション」または「24 時間以内の更新」のどちらも満たさないスレッドを自動アーカイブする（実行中・読み取り専用スレッドは対象外）。

手動削除およびアーカイブ期限切れ（既定 30 日、`SHIORI_ARCHIVE_RETENTION_DAYS` で変更可能）は履歴へ削除マーカーを追記する**論理削除**となり、通常の一覧・詳細・リンクから隠される。起動時と 1 時間ごとに自マシン所有の実行中でないアーカイブ済みスレッドのみスイープする。

## 安全性とプライバシー

- ローカルのネイティブ UI と Go コアは Unix ソケットで通信し、同一 UID を検証する。iOS リモート操作を明示的に有効にした場合は、常駐デーモンが Tailnet 上に HTTPS リスナーを開く。 [iOS リモート操作](docs/ios-remote-design.md#10-phase-2-の-https-と端末管理)
- 通常の `shiori serve` は読み取り専用メソッドのみ許可し、送信や変更要求はすべて `forbidden` で拒否する。
- shiori 自体はテレメトリ・解析を行わない。明示的に通知指定したターンの完了を Webhook に送る。プロバイダー CLI も通信する。モデル一覧取得では `agy models`、`pi --list-models`、`cursor-agent models` を 15 秒・1 MiB 上限で起動する。agy の ACP プロセスには `--disable-telemetry` を渡す。
- agy の許可モードは既定（`inherit`: Antigravity の設定に従う）・計画のみ（`agy_plan`: `session/set_mode: plan`）・編集を自動許可（`agy_accept_edits`: `accept-edits`）・自動（`agy_auto`: `auto`）・サンドボックス内で自動許可（`allow_all`: `--sandbox --dangerously-skip-permissions`）・Turbo（`agy_turbo`: `--dangerously-skip-permissions`、サンドボックスなし・危険）の 6 種類から選ぶ。旧保存値 `ask` / `read_only` は互換維持しつつ `inherit` 扱いとする。
- プロバイダ別の既定の権限モードは `local/config.json` の `defaultPermissionModes`（例: `{"agy":"allow_all"}`）または macOS アプリの「設定 → 権限・自動承認」で設定できる。新規スレッドや別プロバイダへのサブセッション・ハンドオフで既定値として使われる。親が読み取り専用・プラン系のときは既定値より優先して子の読み取り専用モードへ変換し、サンドボックスなしの危険モードは既定値に設定できない。
- 状態はローカルの `history/<machineId>/` へ連番 JSON として追記し、一時ファイルから `fsync` 後に上書きしないリンクで確定する。

状態ディレクトリは `SHIORI_STATE_DIR`、次に絶対パスの `${XDG_STATE_HOME}/shiori`、既定では `~/.local/state/shiori`。旧 TS 形式からの移行はバックアップ取得後に `shiori migrate --from <バックアップ> --to <新ルート>` で行う。

旧 TS 版を `npm link` していた場合は、移行後に `npm unlink shiori`（または `npm rm -g shiori`）でグローバルの `shiori` を解除する。解除前に `shiori --version` で PATH 上の実体がどちらかを確認できる。

```text
${SHIORI_STATE_DIR:-~/.local/state/shiori}/
  layout.json
  local/{machine.json,projects.json,config.json,threads/,runs/,children/,handoffs/,locks/,run/shiori.sock}
  events/completions.jsonl
  history/<machineId>/00000000000000000001.json
```

## プロバイダー設定

| provider | 既定バイナリ | 差し替え環境変数 |
| --- | --- | --- |
| codex | `codex` | `SHIORI_CODEX_BIN` |
| pi | `pi` | `SHIORI_PI_BIN` |
| agy | `/opt/homebrew/bin/agy` または `agy` | `SHIORI_AGY_BIN` |
| claude | `claude` | `SHIORI_CLAUDE_BIN` |
| cursor | `cursor-agent` または `agent` | `SHIORI_CURSOR_BIN` |

クォータ取得スクリプトはリポジトリに同梱し、`ruby` で実行する。macOS 版ではアプリの Go コアに組み込まれる。独自の取得処理を使う場合は `SHIORI_QUOTA_BIN` に `--json` を受け取る実行ファイルを指定する。モデル選択行からの個別更新では `--only <tool>` も渡される。対象は `codex`、`opencode`、`agy`、`grokbot` のいずれか。`grokbot` は外部の連携が保存した `$XDG_STATE_HOME/ai-quota/grokbot.json`（既定 `~/.local/state/ai-quota/grokbot.json`）の値を表示する。ファイルがなければ残量は表示されない。Cursor CLI の `/usage` は編集などの活動統計を表示する。個人プランの残量は Cursor のダッシュボードで確認できる。 [Cursor CLI の案内](https://forum.cursor.com/t/cursor-cli-jan-16-2026-cli-agent-modes-and-cloud-handoff/149171)

## テスト

```sh
npm test
npm run typecheck
npm run test:macos
```

テストは実際のモデルを呼びません。偽バイナリ・偽 ACP サーバーで CLI パススルー、下書き保存、CSRF、127.0.0.1 限定、JSON 変換、権限回答待ち、macOS クライアント E2E を検証します。

## ライセンス

[MIT License](LICENSE)
