# shiori iOS リモート操作・常駐デーモン設計書

PC（macOS）上の shiori がログイン済みユーザーで起動している前提で、iPhone（SwiftUI ネイティブアプリ）からスレッドの確認・承認・指示・停止を安全に行うための設計。

## 1. 背景・目標・前提

### 目標

- **プライバシーと認証境界の維持**: プロンプト・回答本文・コード断片を第三者クラウドや自前中継サーバーへ流さない。通信は Tailnet（WireGuard）上で、さらに shiori 本体による TLS 1.3 直接終端 + サーバー公開鍵ピン留めで保護する。
- **常駐コアによる状態共有**: Go コアを常駐デーモン（`shiori daemon`）として動かし、macOS アプリと iOS アプリが同じ実行状態（実行中ターン・承認待ち・ACP 再利用）を共有する。
- **既存資産の活用**:
  - Go コアの既存 JSON-RPC 契約（`{v, id, method, params}`）をリモート通信へ流用する。
  - `macos/Sources/ShioriCore` のモデル層（`Models.swift` 等）と RPC 層（`APIClient.swift`）を `ShioriShared` として切り出し、macOS / iOS で共有する。
- **段階的導入**: Apple Developer 契約前（Personal Team・7 日署名・外部 Push 代替通知）から実機検証を始め、契約後に APNs 直送と TestFlight / 1 年署名へ移行できる構成にする。

### 運用前提

- 対象 macOS ユーザーが GUI ログイン済み（`gui/<uid>` ドメイン）であり、Mac がスリープしていないこと。
- Mac と iPhone が同一の Tailnet に参加しており、Tailnet ACL / grants で通信元・宛先ポートを絞り、Tailscale Funnel は無効であること。

### 非目標（初期スコープ外）

- インターネット直接公開（ポート開放・Funnel・クラウド中継サーバー）。
- Mac スリープ中の自動起床（Wake-on-LAN）。
- CLI 起動ターン（`shiori run` / 独立ワーカー）のリモート停止および ACP 枠のプロセス間共有（所有権を分離し、必要なら後段で拡張）。
- リモートからの権限モード変更、プロジェクト設定変更、スレッド削除・アーカイブ、予約済み項目の変更・即時実行、ハンドオフ、スキル・利用枠の取得。
- macOS アプリからのデーモン自動インストール・ワンクリック再起動・ログローテーション内製。
- Linux デーモン・systemd ユニットの同時整備（構造は Linux 互換とし、実装・実機検証は macOS 先行）。

---

## 2. 全体アーキテクチャ

```mermaid
flowchart LR
  subgraph iPhone["iPhone (Shiori iOS / SwiftUI)"]
    IOSUI["iOS Views (Inbox / Detail / Composer)"]
    SHARED_I["ShioriShared (Models + APIClient)"]
    HTTP_T["HTTPTransport (URLSession + TLS Pin + Bearer)"]
    IOSUI --> SHARED_I --> HTTP_T
  end

  subgraph Mac["Mac (gui/<uid> ログイン済み)"]
    subgraph Daemon["shiori daemon (launchd 常駐 / serve.lock 保持)"]
      RGW["Remote HTTPS Gateway (Tailscale IP 限定 / TLS 1.3 直終端)"]
      UISOCK["local/run/ui.sock (0600 / LOCAL_PEERCRED)"]
      ROSOCK["local/run/shiori.sock (0600 / 読み取り専用 + ui.notify)"]
      CORE["app.UI + state.Store + Generation Broadcaster"]
      NOTIFY["Mobile Notification Dispatcher (非同期)"]
      RGW --> CORE
      UISOCK --> CORE
      ROSOCK --> CORE
      CORE --> NOTIFY
    end
    MACAPP["macOS shiori.app (ShioriShared + SocketTransport)"]
    CLI["shiori CLI (list / show / run / draft / answer)"]
    MACAPP --> UISOCK
    CLI --> ROSOCK
  end

  HTTP_T -- "HTTPS (TLS 1.3 + CA Pin) over Tailscale" --> RGW
  NOTIFY -- "契約前: 外部 Push (最小本文)" --> ExtPush["ntfy / Pushover"]
  NOTIFY -- "契約後: HTTP/2 + ES256 JWT" --> AppleAPNs["api.push.apple.com"]
```

### 3 つの接続境界（最小権限の分離）

[docs/go-rewrite-design.md](./go-rewrite-design.md) §4 の「接続種別ごとに独立したメソッド表を持ち、要求本文のフラグで権限を変えない」原則を継承する。

| 接続経路 | アドレス / 種別 | 認証・境界 | 許可メソッド |
| --- | --- | --- | --- |
| 読み取り専用ソケット（既存互換） | `local/run/shiori.sock`（`0600`） | `LOCAL_PEERCRED` / `SO_PEERCRED`（同一 UID） | 既存 `readMethods` + `ui.notify` のみ |
| ローカル UI ソケット（新規） | `local/run/ui.sock`（`0600`） | `LOCAL_PEERCRED` / `SO_PEERCRED`（同一 UID） | 全 `uiMethods` + ローカル管理メソッド（`remote.*`） |
| リモート HTTPS ゲートウェイ（明示有効化時のみ） | Tailscale IP 限定 `<ts-ip>:<port>` | shiori 独自 CA の TLS 1.3 + **端末 Bearer トークン（必須）** + Tailnet grants | リモート許可ホワイトリストのみ（§4.4） |

### `ui.sock` 導入に伴う脅威モデルの明文化

- 旧設計（[docs/go-rewrite-design.md](./go-rewrite-design.md) §4）では、同一 UID の悪意あるプロセスを脅威の対象外としつつも、変更操作をネイティブ UI の継承 `socketpair` に限定していた。
- デーモン化により `local/run/ui.sock`（本人所有 `0700` ディレクトリ上の `0600` ソケット、`LOCAL_PEERCRED` / `SO_PEERCRED` 照合）へ変更操作とローカル管理メソッド（`remote.pair` / `remote.devices` / `remote.revoke`）を配置する。
- これにより、**同一 UID で動作するローカルプロセスを信頼する**ことが明示的な前提となる（`shiori.sock` は引き続き読み取り専用を維持）。もし将来プロバイダ子プロセス等からの一律到達を遮断したくなった場合は、`ui.sock` に起動時シークレット認証を追加する拡張余地を残す。
- 既存の UI 起動 `agy`（`executeACP`）に承認ソケット（`StartPermissionSocket`）を追加する変更は、デーモン化により `UI.Answer` が UI 実行（内部チャネル）と CLI 実行（個別ソケット）の両方を処理できるため、本設計の必須スコープには含めない。

---

## 3. Go コア常駐デーモン化（`shiori daemon`）

### 3.1 ライフサイクル・同時接続・所有権

- `shiori daemon` は `local/locks/serve.lock` を保持し、`app.UI`（実行中ターン・アイドル ACP 最大 4 枠・承認・停止）を管理する。
- **複数クライアント同時接続**:
  - `ui.sock` およびリモートゲートウェイでは、クライアント切断でデーモンを終了しない。
  - `ui.waitChanges` の待機枠・大きな読み取り枠・短命な制御操作（`threads.stop` / `threads.answerPermission` / `threads.send`）の同時実行枠を分離し、待機接続や詳細取得が停止・承認を詰まらせないようにする。
- **共有ストアと実行所有権の分離**:
  - `shiori run`（前景 CLI および独立ワーカー）の既存契約（stdout、終了コード、`--on-done`、独立ワーカー寿命）は維持する。
  - デーモンが直接停止・ACP 再利用を制御できるのは **デーモン自身が起動したターン** に限る。CLI 起動ターンはストア経由で閲覧でき、対応する保留権限には `UI.Answer`（承認ソケット経由）で回答できるが、`threads.stop` の対象外とする。
  - API 応答（`threads.list` およびモバイル詳細）に `executionOwner`（`"daemon" | "cli" | "none"`）、`canStop`（bool）、`canAnswerPermission`（bool）を明示し、UI が実行元に応じた操作可否を正確に表示できるようにする。

### 3.2 `launchd` 常駐・環境固定・終了手順

- macOS では `gui/<uid>` のユーザー LaunchAgent（`~/Library/LaunchAgents/com.u1tnk.shiori.daemon.plist`）として配置する。
- 初期は CLI（`shiori daemon install` / `uninstall` / `restart` / `status`）で明示セットアップ・明示更新する。
- **実行環境の固定**:
  - バイナリは安定した絶対パス（例: `/Applications/shiori.app/Contents/Resources/bin/shiori` または明示指定パス）を plist に記載する。
  - `PATH` だけでなく、`HOME`、状態ルート（`SHIORI_STATE_DIR` / `XDG_STATE_HOME`）、必要なプロバイダバイナリ環境変数を plist（または `local/config.json` の `daemon.env`）で明示固定し、`WorkingDirectory` をホームディレクトリに設定する。
  - `KeepAlive` は `{"SuccessfulExit": false}`（異常終了時のみ再起動）とし、正常停止で再起動ループに入らないようにする。
- **終了シーケンスと猶予**:
  - `SIGINT` / `SIGTERM` 受信時は、① 新規変更 RPC の受理停止 → ② リスナー閉鎖と待機中 `ui.waitChanges` の即時キャンセル → ③ 既存プロセスグループ回収（[docs/go-rewrite-design.md](./go-rewrite-design.md) §5 の最大 8 秒猶予）→ ④ `serve.lock` 解放 → ⑤ 正常終了、の順で行う。
  - LaunchAgent の `ExitTimeOut` は回収猶予より十分大きい値（例: 20 秒）を設定する。
  - バイナリ更新は「停止・子回収・ロック解放 → バイナリ入替 → 再起動」の順で行う。

#### Phase 1 のローカル操作

`shiori daemon install --binary /絶対パス/shiori` は、そのバイナリ、現在の PATH・HOME・状態ルートと指定済みプロバイダパスを LaunchAgent に固定して起動する。既存の plist は上書きしない。`shiori daemon status` で接続先と設定を確認し、更新時は `shiori daemon stop`、バイナリの入替、`shiori daemon start` の順に実行する。`restart` は停止後に同じ設定を再読み込みし、`uninstall` は実行中のサービスを停止して plist を削除する。

デーモンの診断は状態ルートの `local/daemon.log` に時刻付きで記録する。1 MiB に達すると直前のログを `local/daemon.log.1` に移す。ターンの終了処理に失敗した場合はスレッド ID、ターン ID、プロバイダ名から該当行を探せる。

macOS アプリで使うには、状態ルートの `local/config.json` に `"daemon": {"enabled": true}` を追加する。起動時にデーモンのソケットがないか接続が拒否された場合は、既存の LaunchAgent を `shiori daemon start` で起動してから接続を待つ。設定を削除するか `false` にすると従来の socketpair 起動に戻る。

### 3.3 macOS アプリの接続モデルと互換判定

- **明示設定による切替（暗黙フォールバック禁止）**:
  - デーモン利用は設定（例: `local/config.json` の `daemon.enabled: true`）で明示する。
  - デーモン有効時、macOS アプリは自身の絶対状態ルート（`state.DefaultRoot()` と一致）上の `local/run/ui.sock` へ接続する。自動起動コマンドが成功したら、ソケットが接続を受け付けるまで最大15秒待つ。接続不能時に勝手に `_serve-ui` へフォールバックしない（デーモン起動中・再起動中・ロック競合・状態ルート不一致による二重起動や紛らわしいエラーを防ぐ）。
  - デーモン無効時は従来通り `_serve-ui`（`socketpair`）を起動する。
- **互換確認**:
  - 既存プロトコルの `v`（`unsupported_version`）を基本の互換チェックとし、`app.status` に `stateRoot`（既存）・`version`（既存）・`daemonInstanceId`・`capabilities: []string` を追加して機能有無を判定する。
  - macOS アプリ側では接続先 `stateRoot` の一致を照合し、バイナリバージョン差異がある場合は警告バナーと CLI 再起動コマンドを表示する。

### 3.4 変更通知（`generation`）の発火元と再同期

- 現行の `generation` カウンタは `ui.notify` のみで進むため、デーモン内部のイベントでは更新されない。デーモン化に合わせて、**状態ストアへ確定した変更箇所**から共通の `bumpGeneration()` を呼ぶ:
  - スレッド作成、下書き保存、ターン開始、権限要求の永続化、ターン完了／エラー／停止、アーカイブ変更、および外部からの `ui.notify`。
  - 出力テキストの細かいチャンクごとには発火せず、最小間隔（例: 1 秒）でまとめる。
- CLI ワーカーの途中経過や他マシン同期の取りこぼしは、前景クライアントの低頻度再取得（例: 15〜30 秒）で補う。
- クライアントは接続開始・フォアグラウンド復帰・`daemonInstanceId` 変化（または `generation` 巻き戻り）を検知したら必ずスナップショットを取り直す。

---

## 4. リモート通信プロトコルとセキュリティ

### 4.1 ネットワークと TLS 1.3 直接終端（サーバー身元検証）

`tailscale serve` の平文ループバック TCP 転送は、デーモン停止時のポート乗っ取り（iPhone のペアリングコード／Bearer 横取り）やローカル別プロセスによる `Tailscale-User-Login` 偽装を防げないため採用しない。代わりに **shiori デーモン自身が TLS 1.3 を直接終端し、ペアリング時にサーバー CA をピン留めする**。

1. **独自 CA とサーバー証明書の生成**:
   - 初回リモート有効化時に、`local/remote/`（`0700`）配下へ ECDSA P-256 のローカルルート CA（`ca.key` `0600`、`ca.crt`）と、その CA で署名したサーバー leaf 証明書（`server.key` `0600`、`server.crt`、SAN に Tailscale IP と MagicDNS ホスト名、有効期限 365 日、残 30 日で自動再発行）を生成する。
   - Go 標準ライブラリ（`crypto/tls`, `crypto/ecdsa`, `crypto/x509`）のみで実装し、外部依存を追加しない。
2. **Tailscale インタフェース限定 bind**:
   - リモートリスナーは既定で無効。有効時は `local/config.json` に指定された Tailscale インタフェース IP（`100.64.0.0/10` または `fd7a:115c:a1e0::/48` に属し、実在するローカル IF に割り当てられたアドレス）のみに bind する。`0.0.0.0`、`::`、LAN IP、ループバック単独への bind は拒否する。
   - TLS は `MinVersion: tls.VersionTLS13` を強制する。
   - Tailnet の ACL / grants で「自分の iPhone → 自分の Mac の該当ポート」のみ許可し、Funnel は無効にする。
3. **iPhone 側のサーバー検証（ピン留め）**:
   - ペアリング QR にローカルルート CA の SPKI SHA-256 フィンガープリント（`pin`）を含める。
   - iOS の `URLSessionDelegate` は `NSURLAuthenticationMethodServerTrust` で証明書チェーンのルート CA の SPKI が `pin` と一致することを検証したうえで、`SecTrustSetAnchorCertificates(trust, [pinnedCA])` + `SecTrustSetAnchorCertificatesOnly(trust, true)` + `SecTrustEvaluateWithError` を実行する。
   - システム CA は一切信頼せず、leaf 証明書が自動更新されても同一 CA 署名であれば再ペアリング不要。デーモン停止中に別プロセスが同じポートを奪っても `server.key` / `ca.key` を持たないためハンドシェイクで即遮断され、ペアリングコードも Bearer トークンも送出されない。
   - クライアントは登録済み HTTPS origin に固定し、HTTP リダイレクト（3xx）を拒否する。

### 4.2 HTTP エンドポイントと更新方式

新規 REST API は作らず、既存 JSON-RPC 契約（`{v: 1, id, method, params}` / `{v: 1, id, result | error}`）を運ぶ。

| エンドポイント | 用途 | 認証・ヘッダ制約 |
| --- | --- | --- |
| `POST /pair` | ワンタイムコードと端末トークンの交換 | `Content-Type: application/json` 必須。ワンタイムコード照合 |
| `POST /rpc` | 既存 JSON-RPC 呼び出し | `Content-Type: application/json` + `Authorization: Bearer <token>` 必須 |
| `GET /health` | 死活確認（`{ok: true, daemonInstanceId}` のみ。スレッド情報なし） | `Authorization: Bearer <token>` 必須 |

- **共通 HTTP 制約**:
  - Cookie 認証は実装しない。CORS 許可ヘッダ（`Access-Control-Allow-Origin` 等）は一切返さない。
  - すべての応答に `Cache-Control: no-store` を付与する。
  - iOS クライアントは URL キャッシュ無効（`URLCache = nil`）で通信し、Bearer トークンを URL・クエリ・ログへ絶対に出さない。
- **前景のリアルタイム更新**:
  - 前景時のみ、端末あたり最大 1 本の `POST /rpc`（`ui.waitChanges`）でロングポーリングする。
  - サーバー側待機上限 25 秒（タイムアウト時は現 `generation` を返す）、iOS クライアント側タイムアウト 40 秒。切断時はキャンセル＋ジッタ付き指数バックオフで再接続する。
  - iOS バックグラウンドでの常時待機は行わない（通知で起こす）。
- **圧縮とモバイル軽量詳細形式（Phase 2 で必須実装）**:
  - `Accept-Encoding: gzip` に対応する。
  - 現行 `threads.get` は全履歴と添付生データ（`raw` イベント含む）を丸ごと返すため、モバイル向けに軽量詳細メソッド（`threads.getMobile` または `threads.get` の `view: "mobile"` 指定）を最初から設ける。
  - モバイル詳細の契約:
    - 返す内容: スレッドメタデータ、`executionOwner` / `canStop` / `canAnswerPermission`、`draft`、`draftGeneration`、保留中の権限要求（完全な `requestId` と選択肢）、直近 N ターン（既定 3）、添付メタデータのみ（画像・長文バイナリ本体は除外）。
    - 単一ターンおよび応答全体にマーシャリング前のバイト上限（例: 1 ターン 256 KiB、応答全体 4 MiB）を設け、超過時は末尾/長大ツール出力を省略して `truncated: true` を返す。
    - 過去ターンは `threads.getMobileTurns` で追加取得する。添付は件数と種別を表示する。macOS 側は全履歴を `threads.get` で取得する。

### 4.3 端末ペアリング・失効・監査

1. **ペアリング開始（ローカル管理経路のみ）**:
   - PC で `shiori remote pair`（`ui.sock` の `remote.pair` を呼び出す）を実行。
   - 32 バイト乱数のワンタイムコード（メモリ上のみ保持、有効期限 3 分、1 回限り）を生成し、`shiori-pair://v1?url=https://<host>:<port>&pin=<ca-spki-sha256-b64url>&code=<code-b64url>` を QR 表示する。
2. **交換の原子性とレート制限**:
   - `POST /pair` は単一ミューテックス内で「コード検証 → コード消費 → 端末トークン生成 → `local/devices.json`（`0600`）へ一時ファイル + `fsync` + rename で永続化」を原子的に行い、並行要求でも発行を厳密に 1 回に限る。
   - 試行制限と QR 失効を分離する: 失敗時は段階的クールダウン（指数遅延）を課すが、無関係な失敗試行で即座に現在のコードを破棄して DoS にならないようにする（一定の上限回数超過時のみ再発行を案内）。
   - `local/devices.json` には Bearer トークンの **SHA-256 ハッシュのみ** 保存する（平文は `/pair` 応答で 1 回返すだけ）。iOS 側は Keychain（`kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly`）に保存する。
3. **検証・失効・監査**:
   - 毎リクエストで `Authorization: Bearer` をハッシュ化し `subtle.ConstantTimeCompare` で照合する。
   - `shiori remote devices`（一覧・最終接続時刻）と `shiori remote revoke <deviceId>`（`ui.sock` 経由）を提供する。
   - **失効時の挙動**: 端末レコードを削除し、その端末が張っている未完了の `ui.waitChanges` 待機を即座にキャンセル、以降の要求を `401` で拒否する。なお失効前に受理・確定済みの実行ターンは自動停止しない（必要なら PC から明示停止する）。
   - リモートからの状態変更 RPC は `events/remote-audit.jsonl` に `{at, deviceId, method, threadId, turnId, resultCode}` を記録する（プロンプト本文やトークンは記録しない）。

### 4.4 リモート許可メソッド表と実行時検証（初期最小セット）

| 区分 | メソッド | 契約・追加検証 |
| --- | --- | --- |
| 読み取り | `app.status`, `threads.list`, `threads.getMobile`, `projects.list`, `ui.waitChanges`, `models.list` | モデルの強制再取得はローカルのみ |
| 過去ターン | `threads.getMobileTurns` | `beforeTurnId` より前のターンを時系列で返す |
| ファイル | `threads.previewFile` | 登録済みプロジェクトの作業先と、スレッドで使用中の登録済み追加ディレクトリ内の通常ファイルを最大 1 MiB まで取得 |
| 下書き | `threads.createDraft` | **`projectId` 指定のみ許可**（任意の `cwd` / `additionalDirs` は拒否） |
| 下書き | `threads.saveDraft` | **`expectedDraftGeneration` 必須**。トランザクション内で現在世代と照合し不一致は `conflict` |
| 送信 | `threads.send` | 保存応答の `draftGeneration` 固定必須。**実行確定トランザクション内で下記「リモート実行時再検証」を実施** |
| 予約 | `threads.enqueue` | デーモン所有の実行と `turnId` を照合し、登録時と実行時にリモート実行の許可を再確認 |
| 停止 | `threads.stop` | **`turnId` 必須**。実行選択と同じロック内でデーモン所有ターンの `turnId` と照合（不一致・CLI 所有は `conflict`） |
| 承認 | `threads.answerPermission` | `(threadId, turnId, requestId, optionId)` を保留要求と照合 |
| アーカイブ | `threads.archive` | `id` のみ。接続先 Mac が所有する実行中でないスレッドを対象とし、Mac と同じ保存期間を適用 |
| 端末 | `devices.registerPushToken`, `devices.unregister` | 引数で `deviceId` を取らず、認証済み Bearer に紐づく端末自身のみ操作 |
| 拒否（`forbidden`） | `threads.setPermissionMode`, `threads.delete`, `threads.unarchive`, `threads.dequeue`, `threads.sendQueued`, `threads.steerQueued`, `threads.handoff`, `projects.add/update/remove`, `skills.list`, `quota.get` | ローカルのみ |

#### リモート実行時再検証（`threads.send` の状態トランザクション内）

メソッド名や作成時の入力チェックだけに頼らず、実行を確定するトランザクション内で必ず以下を再検証する（CLI 作成スレッドや Mac 側で編集済みスレッドの継続実行にも適用）。

1. **実パスの厳密検証**: スレッドの `cwd` と全 `additionalDirs` を `filepath.EvalSymlinks` で実パス解決し、現在登録されているいずれかのプロジェクトの `cwd` / `additionalDirs`（同じく実パス解決済み）と一致すること。未登録ディレクトリやシンボリックリンク経由の脱出は拒否する。
2. **プロバイダ有効性**: `domain.ProviderDisabled(provider)` が偽であること。
3. **権限モードの明示許可判定**:
   - 危険な実効モード（`allow_all`, `agy_turbo`, `sandbox_danger_full_access`, `claude_bypass`, `cursor_force`）は一律拒否。agy の `allow_all` は `--sandbox --dangerously-skip-permissions` を渡す。
   - 実効モードが `inherit` のときは、`local/config.json` にプロジェクト単位の `remoteAllowInherit: true` が必要。互換値の変換は `domain.EffectivePermissionMode` に従う。たとえば `ask` / `read_only` や agy 以外の `allow_all` は実効 `inherit` になる。明示的な実効モードでは `sandbox_workspace_write`, `sandbox_read_only`, `agy_plan`, `agy_accept_edits`, `agy_auto`, `claude_plan`, `claude_accept_edits`, `claude_auto`, `cursor_ask`, `cursor_plan`, `cursor_sandbox`, `tools_read_only` を許可する。
   - プロバイダ自体のサンドボックス強度は作業パス検証とは独立の運用前提として扱う。

#### 同時操作・応答喪失時の契約

- `saveDraft` / `send` / `stop` / `answerPermission` / `archive` の成否は小さな `MutationResult`（`id`, `draftGeneration`, `turnId`, `status`）で確定し、変更直後の詳細再取得に失敗しても変更自体を失敗扱いしない。
- ネットワーク切断やタイムアウトで応答を失った変更要求は **自動再送しない**。必ず最新状態を読み直してユーザーへ提示する。
- リモート予約から新しいターンを開始するときは、未送信の下書きを保持する。権限の再検証に失敗した予約はキューに残し、後続のローカル項目を処理できるようにする。

---

## 5. モバイル通知設計（契約前 → 契約後）

### 既存 Webhook との分離とプライバシー原則

- 既存の [internal/webhook/webhook.go](../internal/webhook/webhook.go) は `cwd`・ホスト名・エラー本文を含む互換ペイロードであり、外部 Push サービスへ流用するとプライバシー要件を破る。既存 Webhook と `--on-done` フックはそのまま維持し、**モバイル通知専用のディスパッチャ（`internal/notify`）とペイロードを分離**する。
- モバイル通知ペイロードの既定内容は最小情報のみ:
  - 状態種別（許可待ち／作業完了／エラー／要承認で終了）
  - プロバイダ名、プロジェクト名（任意設定で省略可）、`threadId`
  - `cwd`・ホスト名・プロンプト・回答本文・ツール出力・エラー詳細本文は一切含めない。
- **状態区別と重複抑止**:
  - `waiting_permission`（今すぐ回答できる保留要求）と `needs_permission`（無応答・拒否で終了したターン）を区別して通知文言とカテゴリを分ける。
  - 承認待ち通知は永続化済みの `(threadId, turnId, requestId)` を冪等キーとして送信済み記録（メモリ＋軽量永続キャッシュ）を持ち、再起動・同期・履歴再生で二重送信しない。
- **非同期隔離**: 通知送信はターン完了・承認待ち遷移のクリティカルパスから切り離した非同期ワーカー（有限キュー・短タイムアウト）で行い、失敗してもエージェント実行状態に影響させない。

### Apple Developer 契約前（Personal Team 検証期）

- Personal Team では APNs エンタイトルメントが使えないため、外部 Push サービス 1 経路（初期は **ntfy** 固有フォーマットに絞る）へ上記最小ペイロードを送信する。
- クリックアクションに `shiori://thread/<id>` を設定し、通知タップで iOS アプリの該当スレッド選択画面を開く（URL スキームでは選択のみ行い、送信・承認・接続先変更は絶対に実行しない）。

### Apple Developer 契約後（本番運用・APNs 直送）

- **自前中継サーバー不要**: Go コア（`internal/apns`）から Apple の APNs へ直接送信する。
- **通信と署名仕様**:
  - `net/http`（TLS 上で `ForceAttemptHTTP2: true`、接続プール再利用）を使用。
  - JWT（ES256）の署名は ASN.1 DER ではなく **RFC 7518 §3.4 の固定長 64 バイト `R‖S`**（各 32 バイト big-endian ゼロ埋め）を base64url エンコードして生成する。
  - JWT は毎回生成せずメモリキャッシュし、45 分間隔（Apple の 20 分〜60 分未満の制限内）で更新する。`.p8` 鍵ローテーション時は `keyId` 変更を検知して即座に再生成する。
  - `.p8` 秘密鍵は macOS Keychain（`shiori-apns-key`）または画面ロック中アクセス制約に備え `0600` ファイル（`local/remote/apns.p8`）のどちらでも設定可能にする。
- **環境・登録世代・失効管理**:
  - 開発署名（`aps-environment: development`）は `api.sandbox.push.apple.com`、TestFlight / App Store（`aps-environment: production`）は `api.push.apple.com` へ送信。
  - `devices.registerPushToken` は認証済み端末に `{token, topic, environment, registeredAt, registrationGeneration}` を保存し、iOS アプリは起動ごとにトークンを再登録する。
  - `410 Unregistered` 受信時は、APNs 応答の `timestamp` と送信時点の `registrationGeneration` / `registeredAt` を照合し、**既に新しい登録へ更新済みなら削除しない**。
  - `400 BadDeviceToken` 受信時は `topic`（Bundle ID）や `environment` の設定不整合を含めて診断ログへ記録する。
  - ヘッダ: 可視通知は `apns-push-type: alert`、`apns-topic: <bundleId>`、`apns-expiration`（承認待ち 1 時間、完了 24 時間）を設定する。
  - 将来通知アクション（ロック画面からの承認／拒否）を追加する場合は、`UNNotificationActionOptions.authenticationRequired`（端末のロック解除を要求）を必須とする。

---

## 6. Swift コード共有と iOS アプリ設計

### 6.1 SwiftPM 共有境界と Swift 6 並行性

現行の [macos/Package.swift](../macos/Package.swift) をマルチプラットフォーム対応へ拡張し、`ruby macos/build_app.rb` と `npm run test:macos` の互換性を維持する。

```text
macos/Package.swift（platforms: [.macOS(.v14), .iOS(.v17)]）
  products:
    - .library(name: "ShioriShared", targets: ["ShioriShared"])   ← iOS はこの product のみ依存
    - .executable(name: "shiori", targets: ["ShioriApp"])
  targets:
    - ShioriShared（macOS + iOS 共通 / Foundation のみ）
        ├─ Models.swift（既存モデル + モバイル軽量詳細モデル）
        ├─ SidebarProjectExpansion.swift
        ├─ APIClient.swift（RPCTransport・JSON-RPC の検証・高レベル API）
        ├─ MobileThreadDetails.swift（モバイル向け軽量詳細モデル）
        └─ MessageFormatting.swift（モデルが参照する表示整形）
    - ShioriCore（macOS 専用 / ShioriShared を @_exported import）
        ├─ SocketTransport.swift（FD・4 バイト長フレーム・読み取りループ・pending 継続管理・ui.sock 接続）
        ├─ ServerProcess.swift
        └─ PopoverSearchField.swift
    - ShioriApp（macOS アプリ）
    - ShioriTests

ios/（Xcode プロジェクト / XcodeGen project.yml 管理）
  ├─ Package 依存: ../macos (product: ShioriShared のみ)
  ├─ Transport/HTTPTransport.swift（URLSession + CA ピン検証 + リダイレクト拒否 + Bearer + gzip）
  ├─ Auth/DeviceKeychain.swift & PairingScannerView.swift
  ├─ Store/IOSAppStore.swift
  └─ Views/（InboxView / ThreadDetailView / ComposerSheet / PermissionCard / SettingsView）
```

- **責務分離と Swift 6 契約**:
  - 現行 `APIClient` が持つ FD・フレーム読み書き・`pending` 継続マップは macOS の `SocketTransport` 側へ移す。
  - `RPCTransport` の境界は `Sendable` な `Data` に固定する:
    ```swift
    public protocol RPCTransport: Sendable {
        func send(requestBody: Data) async throws -> Data
        func close() async
    }
    ```
  - キャンセル・`close()`・EOF のいずれが起きても、各待機要求が **必ず 1 回だけ** 完了（正常応答またはエラー）することを `SocketTransport` / `HTTPTransport` 双方の単体テストで保証する。
  - `APIClient.saveDraft` は保存応答の `MutationResult.draftGeneration` を正として保持し、詳細再取得の結果で世代を上書きしない。
  - macOS のビルド確認に加え、iOS シミュレータ向けビルドで `ShioriShared` に AppKit / macOS 専用 API が混入していないことを検証する。

### 6.2 iOS アプリ画面設計（MVP）

macOS 画面の縮小コピーにせず、片手での確認・承認・指示・停止に特化する。

1. **Inbox（メイン画面）**
   - 優先度順の 3 セクション: **要対応**（`waiting_permission` / `needs_permission` / `error`）、**実行中**（`running`）、**最近の更新**（`idle` / `draft` / `stopped`）。
   - 上部に接続状態（接続中 / オフライン / 再認証が必要）とプロジェクトフィルタ。
2. **スレッド詳細**
   - `waiting_permission` 時は画面最下部に固定承認カード（対象操作・パス・選択肢ボタン）を表示。
   - モバイル軽量詳細で最新ターン本文を Markdown 表示、ツール実行は折りたたみ、`truncated: true` 時は省略注記を表示。
   - `canStop == true` の実行中スレッドは `turnId` 指定の停止ボタンを表示（CLI 所有ターンは「PC の CLI で実行中のため停止不可」と明示）。
   - 待機中は下部入力バーから続き送信（iOS 音声入力対応）。
3. **新規スレッド作成シート**
   - 登録済みプロジェクト選択（`projectId` 必須）→ プロンプト入力 → 下書き保存＆送信（または下書きのみ保存）。
4. **設定・診断**
   - QR コードペアリング、接続先 URL・PC バージョン表示、Push 通知登録状態の確認、ペアリング解除。
- Bundle ID: `com.u1tnk.shiori.ios`、URL スキーム: `shiori://thread/<id>`（選択表示のみ）。
- 署名と移行: Personal Team のプロビジョニング有効期限は 7 日、TestFlight はビルドごとに最大 90 日。Personal Team から有料 Team へ移行する際は Keychain 継承を前提にせず、再ペアリングで移行する。

---

## 7. 段階的実装計画

| Phase | 内容 | 完了条件 |
| --- | --- | --- |
| **Phase 0: 実機事前検証** | `gui/<uid>` LaunchAgent からの起動・画面ロック中 Keychain/TCC・プロバイダ実行・Tailscale IP 直接 TLS 1.3 + iOS `URLSession` ピン留め疎通を確認 | §8 の「Mac の起動・回収」基礎項目と TLS ピン疎通が確認できていること |
| **Phase 1: Go コア常駐デーモン化** | `shiori daemon`（`install/uninstall/restart/status`）、`local/run/ui.sock`、`executionOwner`/`canStop`/`canAnswerPermission`、確定変更からの `generation` 発火、同時実行枠分離、`saveDraft` の `expectedDraftGeneration`、`stop` の `turnId` 照合、macOS アプリの明示デーモン接続＋互換診断 | `go test ./...` 通過。macOS アプリ終了後もデーモン所有ターンが継続し、正常終了・強制終了後の回収とロック解放が仕様通り動くこと |
| **Phase 2: リモート HTTPS ゲートウェイ + 認証 + 軽量詳細** | ローカル CA/leaf TLS 1.3 直終端（Tailscale IP 限定）、`/pair`・`/rpc`・`/health`、原子的ペアリング・トークンハッシュ管理・即時失効・監査ログ、リモート許可ホワイトリスト、実行確定時の実パス・権限モード再検証、モバイル軽量詳細形式、`internal/notify`（契約前外部 Push・冪等キー） | ユニット・結合テストで認証拒否・禁止メソッド拒否・未登録パス拒否・`inherit`/危険モード拒否・同時編集/停止競合・失効即遮断・巨大スレッド省略をすべて検証 |
| **Phase 3: Swift 共有層分離** | `ShioriShared` library product 公開、`RPCTransport` 抽出、`SocketTransport` 分離、`saveDraft` 世代固定、macOS 既存ビルド・テスト互換維持 | `npm run test:macos`、`ruby macos/build_app.rb`、および iOS シミュレータ向け `ShioriShared` ビルドがすべて通ること |
| **Phase 4: iOS アプリ MVP（契約前・Personal Team）** | `ios/` プロジェクト、`HTTPTransport`（CA ピン留め・リダイレクト拒否）、QR ペアリング、Inbox / 詳細 / 承認 / 返信 / 新規 / 停止、外部 Push + `shiori://thread/<id>` 遷移 | 実機 iPhone（Tailscale 経由）で閲覧・承認・返信・新規実行・停止・競合回復が通ること |
| **Phase 5: APNs 直送と配布（契約後・Apple Developer）** | Go コア `internal/apns`（HTTP/2 + RFC 7518 ES256 JWT + 登録世代照合 `410` 処理）、`devices.registerPushToken`、開発署名 & TestFlight 配布 | 中継サーバーなしでロック中 iPhone へ承認待ち・完了通知が届き、タップで該当スレッドが開くこと |

---

## 8. 実装前・各フェーズの実機検証チェックリスト

1. **Mac の起動・回収（Phase 0 / Phase 1）**
   - 実 `gui/<uid>` LaunchAgent から、ログイン直後・画面ロック中・ログアウト後・スリープ復帰後の動作を確認する。
   - 各プロバイダ（`codex` / `pi` / `agy` / `claude` / `cursor`）の認証、Keychain、TCC、バイナリパス、状態ルートが揃うことを確認する。
   - 実行中ターンおよびアイドル ACP 保持中に正常終了（`SIGTERM`）と強制終了（`SIGKILL`）をそれぞれ試し、再起動後のソケット・子プロセス・実行記録（`local/runs/`）を照合する。
2. **接続境界・セキュリティ（Phase 0 / Phase 2）**
   - 検証用 Mac とダミー資格情報で、デーモン停止・更新中、未許可の Tailnet 端末、別のローカル UID、並行 `/pair` 交換、端末失効、外部 `Origin`、3xx リダイレクトを検証する。
   - **合格条件**: デーモン停止中に別プロセスが同じポートを奪っても、TLS ピン検証で遮断され iPhone からペアリングコード・Bearer が一切送信されないこと。
3. **複数クライアント・競合制御（Phase 1 / Phase 2 / Phase 4）**
   - Mac・iPhone・CLI で、下書き同時編集（`expectedDraftGeneration` 衝突）、送信直後の応答喪失（非自動再送＋再読込）、ターン切替直後の停止（`turnId` 不一致拒否）、同一承認への同時回答を検証する。
   - CLI 起動ターンの承認可・停止不可が UI 表示と一致し、旧 Mac アプリ／旧デーモンの組み合わせで別状態ルート起動が起きないことを確認する。
4. **iPhone の通信と負荷（Phase 4）**
   - Wi-Fi ↔ モバイル回線切替、Tailnet 再接続、画面ロック、アプリ強制終了、Mac 再起動からの復帰を確認する。
   - 長い単一ターンと添付画像の多い履歴で、承認カード表示までの時間、転送量、ピークメモリ、アイドル時の通信回数を計測する。
5. **通知と配布（Phase 4 / Phase 5）**
   - 契約前: Personal Team 実機で ntfy 通知から `shiori://thread/<id>` で対象スレッド表示まで開けること（選択のみ行い操作しないこと）。
   - 契約後: 開発署名（sandbox）と TestFlight（production）の両方で、ロック中の可視通知、通知許可拒否時の挙動、再インストール後のトークン再登録、`410` 応答と再登録の競合、期限切れ通知を開いた場合を確認する。

## 9. Phase 0 の検証

Mac 側の検証は `mise exec -- ruby scripts/phase0/launchd_probe.rb tls-e2e` で実行する。TLS 1.3 で接続でき、リダイレクトと別 CA のサーバーが拒否されることを確認する。

Mac で `go run ./scripts/phase0/tlsprobe --mode serve --port 14318` を実行し、起動時の JSON から `url` と `caSpkiPin` を控える。一時フォルダに `scripts/phase0` をコピーし、その中で `SHIORI_PHASE0_ATS_HOST=<MacのTailscale IP> xcodegen generate` を実行する。生成した検証アプリを開発署名し、同じ Tailnet に接続した iPhone に入れる。

iOS では検証先 IP だけに ATS 例外を設け、独自 CA を `URLSession` で検証する。プローブは HTTPS と TLS 1.3 を必須とし、接続先と CA の SPKI を照合したうえで、その CA のみを信頼アンカーとして証明書を検証する。

iPhone の検証アプリに以下の起動引数を渡す。

| 起動引数 | 期待結果 |
| --- | --- |
| `--url <url>/health --pin <caSpkiPin> --expect ok` | `PASS ok: status=200` |
| `--url <url>/redirect --pin <caSpkiPin> --expect reject-redirect` | `PASS reject-redirect: status=302` |
| `--url <url>/health --pin <caSpkiPin> --expect reject-tls` | `PASS reject-tls: CA SPKI pin mismatch` |

最後のケースは正規サーバーを停止し、同じポートで `--mode impostor` を起動してから、正規サーバーのピンで実行する。終了時に `PHASE0_HITS=0` を確認する。

## 10. Phase 2 の HTTPS と端末管理

HTTPS は初期状態では無効。Mac 版の「ペアリング QR コードを表示」を初めて押すと、その場で有効になり設定が保存される。接続先の指定がない場合は Mac の Tailscale IPv4 アドレスとポート `4318` を使う。手動で指定する場合は、デーモン起動前に `local/config.json` の `remote` に設定する。`dnsName` は証明書に追加する MagicDNS 名で、省略可能。以下のプレースホルダーは接続先 Mac の値に置き換える。

```json
{"remote": {"enabled": true, "bind": "<TAILSCALE_IPV4>:4318", "dnsName": "<MAGICDNS_HOSTNAME>"}}
```

`shiori remote pair` は端末上に QR を表示し、パイプでは短期のペアリング URI を返す。`shiori remote devices` は端末一覧を表示し、`shiori remote revoke <deviceId>` は端末を失効する。QR と URI はペアリングコードを含む。`POST /pair` の JSON は `code` と `name` を受け、`device` と `token` を返す。`GET /health` と `POST /rpc` には Bearer トークンが必要。

`/rpc` の許可メソッドは [リモート許可メソッド表](#44-リモート許可メソッド表と実行時検証初期最小セット) を参照。変更結果は `events/remote-audit.jsonl` に記録する。APNs トークンの登録は Phase 5 で扱う。稼働中は1時間ごとに leaf 証明書の期限を確認し、更新後も起動時の CA ピンを維持する。

送信時は、登録済みプロジェクトの作業ディレクトリと追加ディレクトリの設定に照合する。実効権限 `inherit` で送信するプロジェクトは、Mac の「設定 → iPhone 接続 → 権限を継承するリモート送信」で許可する。同じ画面でペアリング済み端末を確認・失効できる。

ntfy 通知は Mac の「設定 → iPhone 接続 → iPhone 通知（ntfy）」で設定し、次回のデーモン起動時に反映する。デーモン所有ターンの承認待ち・完了・エラー・要承認終了を通知し、設定によりプロジェクト名を含める。

## 11. iPhone アプリのビルドとペアリング

`SHIORI_IOS_ATS_HOST=<Mac の Tailscale IP> xcodegen generate --spec ios/project.yml` で Xcode プロジェクトを生成する。ホストはペアリング URI の HTTPS 接続先と揃え、ポートは含めない。生成した `ios/ShioriIOS.xcodeproj` の `ShioriIOS` ターゲットを開発署名する。

Mac と iPhone を同じ Tailnet に接続する。Mac 版 Shiori の「設定 → iPhone 接続 → ペアリング QR コードを表示」を押す。初回はこの操作でリモート接続が有効になる。iPhone 版 Shiori の「設定 → QR コードを読み取る」で読み取り、接続先を確認する。カメラを使えない場合は、Mac のターミナルで `shiori remote pair | cat` を実行し、表示された URI を iPhone 版 Shiori の設定画面へ入力する。ペアリング後は一覧からスレッドを選ぶか、登録済みプロジェクトを選んで下書きを作る。

ntfy を有効にした環境では、通知から `shiori://thread/<id>` を開くと対応するスレッドを表示する。
