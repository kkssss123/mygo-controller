# MyGo Controller

[한국어](README.md) | **日本語** · [Notion の開発記録](https://app.notion.com/p/story2701/JP-MyGo-Controller-b6d500aa63c883baa96001029eb74288)

> ※ 本ドキュメントは韓国語版（[README.md](README.md)）を翻訳したものです。

[MyGo](https://github.com/kkssss123/mygo) の公開デモ用コントローラーです。訪問者は会員登録や CAPTCHA なしで利用できます。ブラウザごとに隔離された一時的な MyGo 環境を Docker コンテナとして作成し、各サブドメイン宛てのリクエストを対応する環境に転送します。シングルバイナリで動作し、Docker Engine API クライアント（Moby）以外は主に Go の標準ライブラリを使用して実装しています。

## リクエストフローとアーキテクチャ

```text
Browser
    │
    ▼
Caddy (TLS, ワイルドカード DNS)
    │
    ▼
mygo-controller
    ├── エントリーページ、環境作成 (apex ホスト)
    ├── 作成制限、容量制限
    └── ホストベースの reverse proxy (<環境 ID>.<ドメイン>)
             │
             ▼
     環境ごとの内部ネットワーク
             │
             ▼
     MyGo コンテナ (読み取り専用デモコンテンツ)
```

Caddy が TLS を終端し、apex・ワイルドカードホスト宛てのリクエストをすべてコントローラーに転送します。コントローラーは Docker ソケットを介して環境を管理し、各環境のサブドメイン宛てのリクエストを内部ネットワーク上の MyGo コンテナへプロキシします。コンテナのポートは、ホストにもインターネットにも公開しません。

<details>
  <summary>実行例</summary>
  <br>

  <img width="583" height="458" alt="開始ページ" src="https://github.com/user-attachments/assets/b22df320-10c5-42bf-b5bc-f44bac2dc75b" />
  <br>
</details>

## プロジェクトの背景

MyGo は LAN・プライベートネットワークでの利用を前提としたファイルサーバーであり、試用するにはダウンロードして実行する必要があります。そこで、インストール不要でブラウザからすぐに試用できるよう、このコントローラーを開発しました。訪問者ごとに独立した環境を割り当てるため、パスワードの設定やログイン操作が他の訪問者の環境に影響することはありません。

**設計原則**

- 共通の合成デモコンテンツは、すべての環境で読み取り専用として共有します。パスワードとログの状態のみを環境ごとに分離します。
- 環境の有効期間は作成時点から 3 日間に固定しています。利用状況にかかわらず延長は行わず、リセット機能も設けていません。
- DB は使用しません。Docker コンテナおよびネットワークのラベルを永続レジストリとして利用し、再起動時にラベルをスキャンして環境を復旧します。
- 必須設定が未指定または不正な場合は起動しません（fail closed）。開発モード用の迂回経路も設けていません。
- 管理者 UI、環境ごとのトラフィック集計、環境のリセットは MVP の対象外としています。

## 環境のライフサイクル

- **エントリー:** `MCTR_ENTRY_PATH` で指定したパスでのみ開始ページを提供し、apex ホストの `/` へのリクエストには 404 を返します。このパスは認証の代わりにはならず、スキャナーによるノイズを軽減するためにのみ使用します。作成制限・容量制限は別途適用します。
- **GET:** ブラウザの Cookie に紐づく環境が存在する場合は、利用可能な状態であることを確認してから、その環境へ遷移させます。停止中の環境は遷移前に再起動し、環境が期限切れになっているか、存在しない場合は開始ページを表示します。GET リクエストではコンテナを作成しません。
- **POST:** same-origin のリクエストでのみ環境の作成を許可します。訪問者 Cookie のハッシュごとに作成リクエストを直列化し、作成成功後のリクエストに対しては、新たな環境を作成せず既存の環境へ接続します。
- **作成:** ネットワーク、状態ディレクトリ、コンテナの順に作成し、MyGo の `/healthz` が応答するまで待機します。途中で失敗した場合は、作成済みのリソースを逆順に削除します。
- **期限切れ:** 1 分ごとに、期限切れの環境のコンテナ、状態ディレクトリ（ログを含む）、ネットワークを削除します。存在しないサブドメインと期限切れのサブドメインへのリクエストには、どちらも同じ 404 を返し、`ENTRY_PATH` の漏えいを防ぎます。

## 隔離とセキュリティ

- **ネットワーク:** 環境ごとに内部専用の Docker ネットワークを作成します。環境間の通信およびインターネットへの通信はできません。各環境にアクセスできるのはコントローラーのみです。
- **コンテナ:** 読み取り専用のルートファイルシステム、`CapDrop: ALL`、`no-new-privileges` を適用し、再起動ポリシーを設定せずに実行します。デモコンテンツは読み取り専用でマウントし、書き込み可能な領域は環境ごとの状態ディレクトリ（`/state`）に限定します。初期のリソース上限はメモリ 128MiB、CPU 0.5、PID 64 個です。
- **訪問者 Cookie:** `mygo_visitor` は apex ホスト専用（`Domain` なし）、`HttpOnly`、`SameSite=Lax` で、3 日間保持されます。環境サブドメインや MyGo には送信されません。Cookie の値そのものは保存せず、Docker ラベルには `MCTR_HMAC_KEY` を用いて生成した HMAC ハッシュのみを記録します。
- **クライアント IP:** ループバック経由で受信したリクエストに限り `X-Forwarded-For` を信頼します。MyGo に転送する際は、確定した単一の IP アドレスで `X-Forwarded-For` を上書きし、`X-Real-IP` を削除します。これにより、プロキシ自身のアドレスの追記や、呼び出し側が生成したヘッダーの転送を防ぎます。

## 作成制限と容量制御

| 項目 | 既定値 | 対象 | 超過時の応答 |
|---|---|---|---|
| 環境スロット | 30 | 有効期間内のすべての環境（停止中を含む） | `503` + `Retry-After` |
| IP ごとの作成制限 | 1 時間に 3 回 | 新規環境の作成 | `429` + `Retry-After` |
| 全体の作成制限 | 1 分に 5 回 | 新規環境の作成 | `429` + `Retry-After` |

- キューは設けていません。停止中の環境も期限切れになるまでスロットを占有するため、復旧時に上限を超えることはありません。
- IP は IPv4 アドレスまたは IPv6 `/64` プレフィックスに正規化し、メモリには HMAC ハッシュのみを保持します。元のアドレスは保存せず、作成制限のためにログへ出力することもありません。
- コンテナのリソース上限（メモリ 128MiB、CPU 0.5、PID 64 個）はコード上で固定されており、環境変数で変更できるのは上表の値に限られます。

## クイックスタートと設定

Go のバージョンは `go.mod` に従います。本コントローラーは **Linux 専用**で、Docker Engine と [MyGo](https://github.com/kkssss123/mygo) のコンテナイメージが必要です。Linux ARM64 バイナリは [Releases](https://github.com/kkssss123/mygo-controller/releases) から入手できます。

```bash
git clone https://github.com/kkssss123/mygo-controller.git
cd mygo-controller
go build -o mygo-controller ./cmd/mygo-controller
```

```bash
export MCTR_BASE_DOMAIN=mygo-demo.me
export MCTR_ENTRY_PATH=/<任意のパス>
export MCTR_HMAC_KEY=<任意の文字列>
export MCTR_DOCKER_IMAGE=mygo:<タグ>
export MCTR_DATA_DIR=/abs/path/to/demo-content
export MCTR_TENANTS_DIR=/abs/path/to/tenants

./mygo-controller
```

すべての設定は `MCTR_` プレフィックスの環境変数で指定します。

| 環境変数 | 必須 | 既定値 | 説明 |
|---|---|---|---|
| `MCTR_BASE_DOMAIN` | 必須 | なし | ベースドメイン。環境には `<ID>.<ドメイン>` でアクセスします。 |
| `MCTR_ENTRY_PATH` | 必須 | なし | 開始ページのパス。`/` で始まる必要があり、`/` のみの指定はできません。 |
| `MCTR_HMAC_KEY` | 必須 | なし | Cookie・IP ハッシュ用のキー。再起動後に環境を復旧するには、同じ値を使用する必要があります。 |
| `MCTR_DOCKER_IMAGE` | 必須 | なし | 環境の作成に使用する MyGo イメージ |
| `MCTR_DATA_DIR` | 必須 | なし | デモコンテンツの絶対パス（読み取り専用でマウント） |
| `MCTR_TENANTS_DIR` | 必須 | なし | 環境ごとの状態ディレクトリを配置する親ディレクトリの絶対パス |
| `MCTR_ADDR` | 任意 | `:8080` | バインドアドレス。Caddy の背後で動作させる場合は、ループバックへのバインドを推奨します。 |
| `MCTR_DOCKER_USER` | 任意 | イメージの既定値 | コンテナの実行ユーザー（`uid:gid`） |
| `MCTR_TRUSTED_PROXIES` | 任意 | なし | MyGo が信頼するプロキシのアドレス範囲。コンテナに `MYGO_TRUSTED_PROXIES` として渡します。 |
| `MCTR_MAX_ENVIRONMENTS` | 任意 | `30` | 環境スロットの上限 |
| `MCTR_PER_IP_LIMIT`, `MCTR_PER_IP_WINDOW` | 任意 | `3`, `1h` | IP ごとの作成制限 |
| `MCTR_GLOBAL_LIMIT`, `MCTR_GLOBAL_WINDOW` | 任意 | `5`, `1m` | 全体の作成制限 |

数値および期間の設定値は正の値である必要があり、条件を満たさない場合は起動しません。起動時に既存の環境を復旧し、終了シグナルを受信した場合は `Server.Shutdown` による終了処理が完了するまで最大 30 秒間待機します。

## 構造

### ランタイムディレクトリ

```text
<ホストのランタイムディレクトリ>/
├── data/                    # MCTR_DATA_DIR [共有 - 読み取り専用] デモ用サンプルファイルのルート
│   └── ...
└── tenants/                 # MCTR_TENANTS_DIR [隔離 - 読み書き] 環境ごとの専用フォルダ
    ├── <env.ID-1>/          # コンテナ内の /state にマウント
    │   ├── .auth            # /state/.auth
    │   ├── mygo.log         # /state/mygo.log
    │   └── seen.txt         # mygotracer が生成、重複通知の防止用
    └── <env.ID-2>/
        ├── .auth
        ├── mygo.log
        └── seen.txt
```

### コード構造

```text
cmd/mygo-controller/   エントリーポイント。設定の読み込み、環境の復旧、サーバー起動、期限切れの整理、終了処理
internal/config/       環境変数のパースと検証
internal/env/          環境のライフサイクル（作成・復旧・期限切れ・再起動）と Docker アダプター
internal/server/       エントリーページ、訪問者 Cookie、作成制限、ホストルーティング、reverse proxy
```

- **外部モジュール:** `github.com/moby/moby/client`（Docker Engine API）、`github.com/containerd/errdefs`（Docker エラーの判別）
- 環境管理のロジックは `DockerClient` インターフェースを介して Docker にアクセスするため、Docker を必要とせず単体テストを実行できます。

## テストと CI

```bash
go test -race ./...
```

実際の Docker デーモンが必要な統合テストは、`integration` ビルドタグで分離しています。開発 PC で対象ホスト向けにテストバイナリをビルドし、ホストに転送して実行します。

```bash
# 開発環境でビルドし、ホストで実行
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -tags integration -o env.test ./internal/env
MYGO_IT_IMAGE=mygo:<タグ> ./env.test -test.v

# Linux ホストでビルドせずに直接実行
MYGO_IT_IMAGE=mygo:<タグ> go test -tags integration -v ./internal/env
```

> 開発過程、OCI でのデプロイ、トラブルシューティングに関する記録は [Notion の開発記録](https://app.notion.com/p/story2701/JP-MyGo-Controller-b6d500aa63c883baa96001029eb74288) にまとめています。
