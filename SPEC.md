# shiori 仕様 (SPEC)

ローカル専用の小さな Web アプリ。T3 Code の代わりに、3 つのコーディングエージェント
(codex / pi / agy) のスレッドを一括管理する。

## 最重要ルール (このアプリが存在する理由)

**agy の実行開始・継続は、UI の「送信」ボタン、または CLI の `run` / `handoff` から起こる。**
どちらの経路も UI と同じ ACP セッションで公式の agy バイナリを起動するだけで、認証ファイルの
直接利用や runtime の改造は行わない。

- `shiori draft` は全プロバイダーで下書きを保存する。
- `shiori run` は codex / pi / claude / cursor をパススルー実行し、ターンとセッション ID を UI と同じ状態ファイルに保存する。
  agy を指定した場合は UI と同じ ACP セッション (`agy acp --disable-telemetry`) で実行し、権限要求は
  スレッド単位の承認ソケット経由で `shiori answer` と UI から回答できる。GUI の起動有無に依存しない。
- サーバの送信 API (`POST /api/threads/:id/send`) は UI からのリクエストだけを受け付ける:
  - `GET /` とすべての `/api/*` は有効なセッション Cookie を要求する。Cookie が無ければ
    `/` は 403 の説明ページ、API は 401 を返す（HTML に CSRF トークンは含めない）。
  - サーバ起動時に 32 バイトの起動シークレットを用意する。スタンドアロン起動では stdout に
    `shiori: http://127.0.0.1:<port>/` と `open: http://127.0.0.1:<port>/launch?s=<secret>` を出す。
    デスクトップアプリは生成したシークレットを子プロセスの stdin 1 行目へ渡す
    (`serve --launch-secret-stdin`)。argv・環境変数・ファイルには載せない。
  - `GET /launch?s=<secret>` は `timingSafeEqual` で照合し、一度だけ使える。成功時は
    `shiori_<port>=<random>; HttpOnly; SameSite=Strict; Path=/` を発行し `/` へ 303 する。
  - サーバ起動ごとにランダム生成する CSRF トークン (crypto.randomBytes(32)) を
    `X-Agent-Desk-Token` ヘッダで要求。トークンは有効なセッションへの HTML にだけ埋め込む
    (API や JavaScript ファイルでトークンを返さない。ファイルにも書かない)。不一致・欠落は 403。
  - `Origin` ヘッダ (なければ `Referer`) がサーバ自身のオリジン (`http://127.0.0.1:<port>`) と
    一致しないと 403。どちらのヘッダも無ければ 403。Host も `127.0.0.1:<port>` のみ許可する。
  - 状態を変える他の POST/PUT/DELETE (停止、下書き編集、権限リクエストへの回答) も同じチェック。
- agy の許可モードの選択は認証済み UI で行う。個別の権限リクエストへの回答は UI に加え
  `shiori answer`（同一 OS ユーザー限定のスレッド単位ソケット）からも行える。
- codex でも `--dangerously-bypass-approvals-and-sandbox` は使わない。

## 構成

- TypeScript + Node (v26 あり)。依存は最小限 (理想はランタイム依存ゼロ。node:http, node:child_process,
  node:test を使う。TypeScript は devDependency の `typescript` か、Node の型ストリップ
  `node --experimental-strip-types` / 拡張子 .ts の直接実行で良い。ビルド不要が望ましい)。
- `npm start` でサーバ起動。`npm test` でテスト。
- CLI エントリ: `bin/shiori` (package.json の `bin`)。サブコマンド:
  - `shiori serve [--port 4317] [--exit-on-stdin-close] [--launch-secret-stdin]` : サーバ起動 (`npm start` と同じ)。
  - `shiori draft --provider codex|pi|agy [--model M] [--cwd DIR] [--thread ID] "prompt"`
    prompt 引数が無い、または `-` なら stdin から読む。`--cwd` 省略時はカレントディレクトリ。
    `--thread ID` を付けると既存スレッドへの後続下書きになる。
    保存後、`http://127.0.0.1:<port>/#/thread/<id>` を表示する。この URL はアプリ内で開く。
  - `shiori list` はスレッド一覧を表示する。その他のサブコマンドとオプションは README を参照。
- サーバは **127.0.0.1 にのみ bind**。0.0.0.0 や :: には bind しない。
- 状態ディレクトリ: `$SHIORI_STATE_DIR` (無ければ `${XDG_STATE_HOME:-~/.local/state}/shiori/`)。
  スレッドごとに JSON ファイル (`threads/<id>.json`)。書き込みは一時ファイル→rename でアトミックに。
  スレッド更新・削除は `O_EXCL` の `.lock` で直列化する。送信はロック内で状態を再確認して
  実行元の PID とターンを記録する。実行中・許可待ちのスレッドは送信と後続下書きの作成を拒否する。
  ポートは `$SHIORI_PORT` か既定 4317。
- テレメトリ・解析は行わない。明示的に通知指定されたターンの完了を設定された Webhook に送るほか、プロバイダ CLI が通信する。外部 CDN は使わない。
- 他ツールの認証ファイル (~/.codex/auth.json, ~/.claude.json, ~/.pi 以下の認証, agy の認証など) を
  絶対に読まない。

## データモデル

Thread:
- id, title (最初のプロンプトの先頭)、provider (`codex`|`pi`|`agy`)、model (任意)、cwd、
  createdAt, updatedAt
- status: `draft` | `running` | `idle` | `error` | `stopped` | `waiting_permission`
- providerSessionId: codex のセッション ID / pi のセッション ID かファイル / agy の sessionId
- turns: [{ id, prompt, sentAt, events: [...], status }]
- draft: { prompt, provider, model } | null   (未送信の下書き。送信すると turns に移る)
- 送信前は provider/model/prompt を UI で編集可。スレッドが一度走ったら provider は固定 (model は可変で良い)。

Event (UI 表示用に正規化):
- `{type:"text", text}` アシスタントの本文 (ストリーム断片は連結)
- `{type:"tool", name, input, output, status}` ツール呼び出し (UI では折りたたみ)
- `{type:"permission", requestId, title, options, decision?}` 権限リクエスト
- `{type:"status", status}`, `{type:"error", message}`, `{type:"raw", line}` (解釈できない行)

## プロバイダアダプタ

各アダプタは「どんなコマンドで起動するか」を返す純粋関数 (テストしやすく) と、プロセスを
走らせて出力を Event に変換する部分に分ける。バイナリのパスは環境変数で差し替え可能にする
(`SHIORI_CODEX_BIN`, `SHIORI_PI_BIN`, `SHIORI_AGY_BIN`)。既定は `codex`, `pi`,
`/opt/homebrew/bin/agy` (PATH から探す)。子プロセスの cwd はスレッドの cwd。
model / providerSessionId は API・CLI・保存済み JSON・コマンド組み立ての全入口で検証する。
`-` 始まりのオプション値を拒否し、pi のセッション ID は UUID 形式を要求する。
プロンプトを argv で渡す場合は必ず `--` の後にする。

### codex
- `codex app-server` と JSON-RPC で通信し、`thread/start` または `thread/resume` の後に `turn/start` を送る。
- 通知からセッション ID、テキスト、ツール、使用量とエラーを保存する。Computer Use のアプリ許可要求は GUI または CLI で回答し、拒否・無応答は `needs_permission` として終了する。
- `SHIORI_CODEX_COMPUTER_USE=1` の run は `code_mode_only_strict_3p_tools` を有効にする。Codex 0.169 では対象が Computer Use に限られず、有効な第三者 MCP 全体の公開方法に作用するため、既定では設定を上書きしない。
- 承認したサーバーと bundle ID の組は同一ターン内に限り自動許可して履歴に記録する。機密操作の個別確認と拒否は記憶しない。
- 停止ボタン: SIGINT → 数秒後に SIGTERM → SIGKILL。サーバ終了時も子プロセスグループを回収する。

### pi
- 初回: `pi --mode json -p [--model MODEL] --session-id <新しいUUID> "<prompt>"` 相当
  (pi のヘルプ: `--mode json`, `-p`, `--session-id <id>` は cwd の既存セッションを使い、無ければ作る)。
  プロンプトは argv で渡すなら `--` の後に置く。
- 後続: 同じ `--session-id <id>` で再度実行。
- JSON 出力の行をパースし、アシスタントのテキスト差分 → text、ツール実行 → tool に変換。
- 停止: SIGINT → SIGTERM。

### agy (Antigravity, ACP)
- `agy acp --disable-telemetry` を起動し、stdio で JSON-RPC 2.0 (改行区切り) を話す
  (Agent Client Protocol: https://agentclientprotocol.com )。
- `initialize` (protocolVersion: 1, clientCapabilities は fs 読み書きなし・terminal なしで最小)
  → `session/new` ({cwd, mcpServers: []}) → `session/prompt` ({sessionId, prompt:[{type:"text", text}]})。
- `session/update` 通知を Event に変換 (agent_message_chunk → text, tool_call / tool_call_update → tool)。
- agy のスレッドに適用する許可モードは他プロバイダと同様に `inherit` を既定とし、厳格 → 緩い → 危険の 6 種類を提供する（旧保存値 `ask` / `read_only` は互換維持しつつ `inherit` 扱い）。
  - 既定（`inherit`）: `session/set_mode` なし（ACP の `default` / Antigravity の設定に従う）。`session/request_permission` はそのまま UI / 承認ソケットへ出す。
  - 計画のみ（`agy_plan`） / 編集を自動許可（`agy_accept_edits`） / 自動（`agy_auto`）: 同一 ACP プロセス上で `session/set_mode`（`plan` / `accept-edits` / `auto`）を送る。`inherit` へ戻したときは既定モードへ戻す。
  - サンドボックス内で自動許可（`allow_all`）: 送信時に agy を `--sandbox --dangerously-skip-permissions` 付きで起動する（通常扱い）。
  - Turbo（`agy_turbo`）: 送信時に agy を `--dangerously-skip-permissions`（サンドボックスなし）で起動する。UI に赤い警告を表示し、他プロバイダへのハンドオフでは継承しない。
- 個別の確認が必要なスレッドは `waiting_permission` にして、人が回答するまで待機する。UI の回答は `POST /api/threads/:id/permission` (CSRF 付き) で
  `{requestId, outcome:{outcome:"selected", optionId}}` を返す。requestId は必須で、未解決の
  リクエストと optionId を照合する。不一致・不正な選択肢は 400。停止時は `{outcome:{outcome:"cancelled"}}`。
- client が未対応のリクエスト (fs/*, terminal/*) にはエラー応答 (-32601) を返す。
- 停止ボタン: `session/cancel` 通知を送る。
- プロセスはスレッドごとに保持して後続は同じ sessionId で `session/prompt`。プロセスが無ければ
  起動し直して `session/load` を試す。未対応またはセッション不明の場合は新規セッションを作って UI に注記し、
  通信失敗やその他のエラーは UI に表示する。
  stderr は末尾だけ保持してエラー時に表示し、非 JSON 行は raw Event にする。send 失敗時は
  プロセスを回収する。常駐プロセスは上限 4、アイドル 5 分で回収する。
- `--model` は ACP では `session/set_model` などがあれば使い、無ければ無視して UI に表示。

## HTTP API (すべて 127.0.0.1)
- `GET /` : UI (HTML + `/app.js`。フレームワーク不要)。有効なセッション必須。CSRF トークンを HTML に埋め込む。
- `GET /launch?s=<secret>` : 一度だけの起動シークレット照合とセッション Cookie 発行。
- `GET /api/threads` : 一覧 (cwd ごとにグループ化できる情報付き)
- `GET /api/threads/:id` : 詳細
- `GET /api/threads/:id/events` : SSE でイベントをストリーム
- `POST /api/drafts` : 下書き作成 (CSRF 必須。UI の「新規下書き」用)
- `PUT /api/threads/:id/draft` : 下書き編集 (CSRF 必須)
- `POST /api/threads/:id/send` : 送信 = 実行開始/継続 (CSRF + Origin 必須)。agy の実行は UI からの送信、
  または CLI の `run` / `handoff`（ACP セッション経由）で開始する。
- `POST /api/threads/:id/stop` : 停止 (CSRF 必須)
- `POST /api/threads/:id/permission` : agy 権限回答 (CSRF 必須)
- `DELETE /api/threads/:id` : 削除 (CSRF 必須。実行中は不可)
- サーバは状態ディレクトリを定期的に (または fs.watch で) 読み直し、CLI が作った下書きを拾う。
- サーバ起動時や CLI から対象スレッドを操作する際、実行元の PID が終了済みの
  `running` / `waiting_permission` を `stopped` に戻し、未回答の権限をキャンセルする。
- RunnerManager の非同期状態保存はすべて catch し、スレッドを `error` にしてログへ残す。
- SSE の更新・keepAlive タイマーは接続終了とサーバ終了の両方で解除する。

## UI
- 左: プロジェクト (cwd) ごとのスレッド一覧。ステータスバッジ (下書き/実行中/待機/エラー/許可待ち)。
- 右: スレッド詳細。過去ターンの出力 (本文はそのまま、ツール呼び出しは <details> で折りたたみ)。
- 下書きエディタ: provider/model/cwd/プロンプトを編集、「送信」ボタン。
- 実行中は「停止」ボタンとストリーム表示。
- 後続入力欄: 入力すると下書きとして保存され、「送信」で実行。
- agy の権限リクエストは目立つカードで表示し、選択肢ボタンで回答。
- 日本語ラベルで良い。シンプルで読みやすく。

## テスト (node:test、実際のモデルは呼ばない)
1. `shiori draft` を実行しても、プロバイダが起動しないこと
   (SHIORI_*_BIN を「起動されたらマーカーファイルを作る」偽バイナリにして、マーカーが無いことを確認)。
   下書きファイルが状態ディレクトリにできていること。
2. `shiori run --provider agy` は偽 ACP バイナリで initialize → session/new → session/prompt → session/update
   の流れと、権限要求 (`shiori answer` による回答・waiting_permission) を検証する。codex / pi / claude / cursor の
   実行は偽バイナリで検証する。
3. 送信 API: トークン無し → 403、トークン違い → 403、Origin 違い (`http://evil.example`) → 403、
   Origin/Referer 両方無し → 403、正しい Origin + トークン → 偽バイナリが起動されること。
4. サーバが 127.0.0.1 にのみ bind していること (address() の確認)。
5. 各アダプタのコマンド組み立て: codex 初回/後続、pi 初回/後続、agy の起動引数
   （`acp --disable-telemetry` に加え、`allow_all` 時は `--sandbox --dangerously-skip-permissions`、`agy_turbo` 時は `--dangerously-skip-permissions` を追加）。
6. 偽 ACP サーバ (テスト用スクリプト) を使い、initialize → session/new → session/set_mode → session/prompt →
   session/update → session/request_permission が許可モードに応じて動作すること。
7. 偽 codex / 偽 pi の JSONL 出力が Event に正しく変換されること。

## サーバーの起動と発見

- macOS アプリは `serve --port 0 --exit-on-stdin-close --launch-secret-stdin` でサーバーを起動する。
- サーバーは起動時に状態ディレクトリへ `server.json` (`{pid, port, startedAt}`) を書き、終了時に自分の PID の記録を消す。シークレットは記録しない。
- `shiori draft` は稼働中サーバーのポートを使い、なければ既定ポートの URL を表示する。
- Linux デスクトップ版は初回リリース後に開発する。 [Linux 版の予定](linux/README.md)
