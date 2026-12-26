# AgentTether

[English](README.md) · [简体中文](README.zh-CN.md) · [繁體中文](README.zh-TW.md) · **日本語** · [한국어](README.ko.md) · [Español](README.es.md) · [Português (Brasil)](README.pt-BR.md) · [MIT](LICENSE)

AgentTether は、自分で運用する Hub と Windows・macOS・Ubuntu デスクトップ上の Worker を接続します。ブラウザーやスマートフォンからセッションを確認し、タスクを割り当て、承認に対応し、進捗をリアルタイムで追跡できます。タスクは対象のコンピューターで実行されます。Web、iOS、Android、HarmonyOS NEXT に対応しています。

[クイックインストール](#local-start) · [ソースからインストール](README.md#quick-start-from-source) · [更新方法](README.md#how-updates-work) · [構成別のインストールコマンド（英語）](README.md#install-the-hub-or-worker)

<a id="local-start"></a>

## ローカルで Hub と Worker を起動する

新しくペアリングした Worker は、既存および新規のローカル Agent セッションを既定で同期します。既定では Hub 所有者だけが閲覧できます。共有設定でローカルタスクの閲覧、操作、承認を個別に許可できます。操作と承認には閲覧権限も必要です。プロジェクトを指定した場合、ID が一致するセッションだけが表示されます。無効にするには「デバイス → コンピューターを追加」で同期をオフにするか、`install` または `pair` に `-observe-agents=false` を指定します。

[ベータ版のダウンロードページ](https://github.com/tangfengsh/AgentTether/releases/tag/v0.1.0-beta)で環境に合う起動用パッケージを選びます。`BUILD` をビルド番号に置き換え、同じビルドの `SHA256SUMS-BUILD.txt` でファイルを検証してください。既存の Hub に接続する場合はクライアントを使います。Worker だけを追加するには「デバイス → コンピューターを追加」を開きます。

**Windows**　一般ユーザーで `AgentTether-Start-BUILD.cmd` をダブルクリックします。ランチャーが x64 または ARM64 を自動で選び、パッケージをダウンロードして検証し、管理画面を開きます。ログイン後、「デバイス → コンピューターを追加」の使い切りコマンドをランチャーに貼り付けてペアリングします。Hub のウィンドウは開いたままにしてください。データは `%LOCALAPPDATA%\AgentTetherQuickStart\data` に保存されます。Git、Docker、WSL は不要です。

**macOS**　`AgentTether-Start-macOS-BUILD.zip` をすべて展開し、`Start.command` をダブルクリックします。Apple シリコンと Intel に対応し、Docker は不要です。Worker は自動でペアリングされます。キーチェーンへのアクセス許可を求められる場合があります。ベータ版は Apple の公証を受けていないため、起動がブロックされる場合があります。保存先は `~/Library/Application Support/AgentTetherQuickStart` です。

**Ubuntu デスクトップ**　環境に合う DEB（amd64 または arm64）をダウンロードし、保存先で次のコマンドを実行します。

```bash
sudo apt install "./AgentTether-Start-Ubuntu-$(dpkg --print-architecture)-BUILD.deb"
```

一般ユーザーでデスクトップにログインし、GNOME キーリングのロックを解除して、アプリ一覧から **AgentTether Local** を開きます。Worker は自動でペアリングされます。保存先は `~/.local/share/AgentTetherQuickStart` です。システムサービスはインストールされません。GUI のないサーバーには[ネイティブ Hub](README.md#native-single-hub) を使います。

管理画面 `https://localhost:19443` にはこのコンピューターからのみアクセスできます。端末に表示されたパスの `hub.env` にある管理者トークンでログインします。ローカル CA は `admin-tls/root.crt` です。macOS と Ubuntu では端末を開いたままにしてください。Ctrl+C で両方を停止できます。再起動時もデータは保持されます。

## Codex の質問に回答する

スマートフォンまたはデスクトップで **承認待ち** を開くか、元の会話で **質問を表示** を選びます。選択肢を選ぶか回答を入力し、質問ごとに **回答を送信** を押します。Worker はリモート返信の許可と質問が未回答であることを確認し、元のターンにだけ回答を送ります。新しいターンの開始やコマンドの承認は行いません。

元の会話の質問カードからも直接回答できます。Codex が受信を確認すると、カードに回答済みと表示されます。

元のターンに接続できず、回答が未送信と確認された場合は、内容を確認して送信を予約できます。最大 15 分間待ち、ターン終了後に同じ会話へ通常のメッセージとして送信します。すでに終了している場合は、カードから空の返信欄に入力して自分で送信できます。

## Claude Code の質問に回答する

Hub と Worker を更新し、スマートフォンで **質問を表示** を選びます。AgentTether から開始したタスクはそのまま回答できます。手動で開く端末では、[設定手順](README.md#answer-claude-code-questions)に従って `claude-hooks` を有効にすると、元のターンに回答が届きます。

**引き継ぎが必要** と表示されたら、回答を選び **回答を確認** を押します。**引き継ぎを確定して送信** を押すと、ローカルの Claude Code プロセスが終了し、元のセッションに新しいメッセージとして回答が送られます。対象は Worker が確認できる macOS の対話型端末と Claude のバックグラウンドセッションです。**閲覧のみ** の場合は元の端末で回答してください。

## Codex Skills

両方の Hub とすべての Worker を更新します。スマートフォンまたはデスクトップで **设置 → 技能中心 → Worker 管理** を開き、各端末の **设置目录** または **对比与设置** でその端末の絶対パスを指定します。**对比目录** では名前とファイルの要約のみを読み取ります。未設定の端末はローカルの Skill を自動検索しません。

Agent と、アップロード、ダウンロード、再利用する Skill を選びます。同名で内容が違う場合はローカル版が優先されます。個人情報を確認してから確定すると、新しい割り当ての双方向同期が始まります。既存のファイルとシンボリックリンクは維持され、別の同期用コピーの場所は **管理安装** に表示されます。**共享技能库** で割り当てと同期方法を変更し、**版本历史** で復元できます。[詳細手順](README.md#sync-codex-skills-across-workers)

## 複数の Hub とメンバー共有

スマートフォンやデスクトップをペアリングするときは、Hub 所有者または登録済みのメンバーを選びます。所有者用のコードはすべての権限を付与するため、自分の端末でのみ使用してください。新しいメンバー用コードを発行すると、その人の未使用の招待は無効になります。ログインの確定前に名前を確認してください。ログインセッションの一覧で各端末の利用者を確認し、端末ごとに接続を解除できます。

所有者も共有メンバーも「設定 → Hub を切り替え」から接続先を変更できます。Windows では「マイ Hub」で接続先を追加したり名前を変更したりできます。主系と待機系は 1 件として扱います。ブラウザーでは Hub ごとに別のホスト名を使います。両ノードと Worker を更新し、主系の共有設定で信頼できるメンバーを Hub 全体または指定の Worker に招待し、プロジェクト、タスク、Git、Skills の権限を設定します。招待は 10 分間有効で 1 回限りです。メンバーにはクライアントだけが必要です。既存のログインとペアリングは維持されます。

共有メンバーも所有者と同じ画面でタスクを割り当てます。利用可能なコンピューターが自動的に選択され、権限に応じてプロジェクト、Agent、モデル、Git のオプションが表示されます。プロジェクトは名前で検索できます。

Hub の所有者はその Hub の全会話を閲覧でき、メンバー別のタスク集計と作成者による絞り込みを利用できます。メンバーには既定で現在許可されたプロジェクト内の自分のタスクだけが表示されます。他のメンバーのタスクの閲覧、操作、承認にはそれぞれ許可が必要です。個人用スペースとアーカイブは本人の表示だけに影響します。履歴検索とタスク用コピーの差分確認も可能です。Hub と Worker の更新後は、追加質問で元の作業ディレクトリと Codex または Claude Code のセッションを再開します。ステージ済み、未ステージ、未追跡の変更は保持し、プル、コミット、プッシュ、PR 作成は自動実行しません。ネイティブ履歴のない旧タスクでは初回のみ会話の抜粋を使えます。元のディレクトリがない場合は停止します。

タスクは個別の Git コピーで実行し、既定では Worker の認証と所有者が確認したメンバーの氏名・メールアドレスを使います。Agent の API 設定は選択して再利用できます。個人の OAuth セッションはコピーしません。待機系は主系で権限を確認できない場合にアクセスを拒否します。同じ OS アカウントの別フォルダーだけでは信頼できないコードを隔離できません。制限付きアカウントまたは専用 Worker を使ってください。[詳細](README.md#hub-sharing)

## スマートフォンのセッションツール

Hub、Worker、クライアントを一緒に更新してください。最近のセッションを長押しするか「⋯ → セッションを整理」で固定、お気に入り、別名、非表示、未読を端末ごとに設定できます。過去のメッセージを検索し、一部を引用できます。`/` からプロジェクト別・共通の指示やコンピューターの Skill を選べます。送信キューでは最大 30 件のテキストを並べ替え、編集、結合できます。開始後はこの Hub を前面に表示してください。前のターンが成功すると次へ進みます。編集、失敗、結果が不明な場合は一時停止します。添付ファイルは直接送信してください。

iOS と Android の「⇄」でログイン済みの Hub の最近のセッションと承認待ちをまとめて表示します。主系と待機系は 1 件です。ブラウザーではサイトごとにログインします。設定で通知の種類を選び、個別のセッションをミュートできます。Codex が報告した最新の利用枠も確認できます。

Hub 所有者はタスク実行可能な登録済みプロジェクトでファイル名を検索し、1 MiB 以内のテキストや対応画像を表示・保存できます。`@` でパスを参照できます。独立したターミナルは既定で無効です。有効にすると所有者は Worker の OS アカウント権限でプロジェクト外にもアクセスできます。Web プレビューには Chromium または Chrome が必要です。許可したローカルパス内で GET のみを使用し、操作やスクリーンショットの注釈が可能です。PNG が下書きに追加されます。

必要なコマンドだけを Worker 側で実行し、`repo` と URL を置き換えてください。Windows では `agenttether-worker.exe` を使います。`-enable` を外すとターミナルが無効になり、2 番目に `-disable` を付けると共有が解除されます。

```sh
agenttether-worker project-terminal -id repo -enable
agenttether-worker report-share -url http://127.0.0.1:8790/
```

[技術リファレンス](README.md#phone-session-tools)

## Windows デスクトップ版

Windows では左上の AgentTether の横にある Hub 名をクリックするか、**Ctrl+Shift+H** を押します。名前、アカウント、完全なアドレスを確認して切り替えられます。再起動時は前回の Hub に戻り、`hub-url.txt` の接続先も残ります。追加や名前の変更は「設定 → マイ Hub」で行います。 開けない場合は **Alt+Space** で「切换 Hub」を選びます。

`AgentTether-Windows-BUILD.zip` を任意のフォルダーに展開します。Intel または AMD の x64 PC では `AgentTether.exe`、ARM64 PC では `AgentTether-arm64.exe` を開きます。実行ファイルと同じフォルダーの `hub-url.txt` に Hub の HTTPS アドレスを設定します。ログイン後、右上のスペース名から切り替えや管理ができます。更新時は既存の `hub-url.txt` を残してください。[ビルド方法（英語）](README.md#windows-desktop-console)

所有者も共有メンバーも「設定 → デスクトップ版」から Windows アプリを更新できます。更新チャネルが未設定の場合は Hub からパッケージをダウンロードし、アプリを終了して実行ファイルだけを置き換えます。`hub-url.txt` と証明書は残してください。[Hub への自動配信](README.md#rolling-beta)

「設定 → デスクトップアプリをペアリング」で Windows と同じ接続先を選び、ワンタイムリンクを作成してコピーします。公開アドレスが設定されていれば初期選択されます。パスワードは管理用アドレスでのみ使えます。

## 接続方式を選ぶ

| 方式 | 適した用途 | データの保存先 |
| --- | --- | --- |
| ローカルまたは LAN の Hub | 端末からプライベートネットワークで Hub に到達できる | その Hub |
| Tailscale Serve | クライアントと Worker が同じ tailnet に参加している | 同じ Hub |
| Tailscale Funnel | プライベートな Hub のスマートフォン用 Web 画面を公開する | 同じ Hub |
| 公開 IP での HTTPS 直結 | 公開マシンを Hub として動かし、セッションを管理する | 公開マシン上の Hub |
| 自前リレー | 公開マシンを経由してプライベートな Hub に接続する | プライベートな Hub |
| 独自の HTTPS リバースプロキシ | TLS と WebSocket の転送を用意済み | プロキシの奥にある Hub |
| 2 台の Hub による高可用性 | 一方の拠点停止後も、接続可能な Worker を利用する | 各 Hub の SQLite に同期済みの履歴を保存 |

**高可用性**は障害時にも提供できる機能を示し、**クラスター**は連携するノードの構成を指します。1 台の Hub に複数の入口を用意すると、入口を冗長化できます。2 台の Hub による高可用性には、状態のレプリケーションと引き継ぎが必要です。公開マシンが Hub を実行する構成は**セルフホスト Hub**、別の Hub に通信を転送する構成は**自前リレー**です。

## インストール方法とローカルポート

汎用のセットアップ ZIP には Windows、Linux、macOS 用の[ネイティブ Hub](README.md#native-single-hub) が含まれます。`AGENTTETHER_LISTEN` でローカルの待受アドレスとポートを指定します。Windows のネイティブプライマリでは `-ProxyPort` がローカル HTTP、`-AdminPort` が管理画面のポートです。 [Docker のローカルポートとリバースプロキシの設定例](README.md#choose-local-service-ports)

以下は Docker を使う場合の手順です。

リポジトリのルートで実行します。Bash、OpenSSL、curl、Docker、Docker Compose v2.24.4 以降が必要です。Windows ホストでは Docker Desktop と WSL の連携を有効にし、WSL の Bash を使えます。専用の Compose プロジェクトが作成され、管理 URL、プライベート CA 証明書と管理者トークンファイルの場所が表示されます。

### ローカルまたは LAN の Hub

```sh
./scripts/self-host.sh local
```

既定の管理 URL は `https://localhost:8443` です。自分の管理端末で出力された CA 証明書を信頼し、トークンファイルの値でログインします。**设备 → 添加电脑** から Worker をペアリングします。新規セットアップで LAN に公開する場合は、Hub ホストのプライベート IPv4 アドレスを指定します。

```sh
AGENTTETHER_SETUP_PRIVATE_IP=192.168.1.20 ./scripts/self-host.sh local
```

ペアリングに使ったプライベート URL を維持してください。同じコマンドを再実行するとデータ、トークン、証明書が再利用されます。

### 公開 IP での HTTPS 直結

スマートフォン用ドメインを Hub ホストの公開 IP に向け、外部から TCP 80 と 443 が到達できるようにします。家庭用ルーターの NAT 配下ではポートを Hub ホストへ転送します。DNS のみを使うレコードなら直接接続できます。Caddy が公開証明書を取得、更新します。

```sh
./scripts/self-host.sh public phone.example.com
```

別のネットワーク上の Worker にも公開 HTTPS 接続を用意するには、同じ公開 IP を指す専用ドメインを追加します。

```sh
./scripts/self-host.sh public phone.example.com worker.example.com
```

プライベートな管理画面の **设置 → 连接手机 → 外网手机浏览器** で QR コードを発行します。Worker は招待でペアリングします。ブラウザー用、Worker 用、管理用の入口は個別に提供されます。DNS と公開証明書の準備後、外部ネットワークからスマートフォン用 URL を確認します。

### 自前リレー

`phone.example.com` を公開ゲートウェイの IP に向け、TCP 80 と 443 を公開した上で、ゲートウェイで実行します。

```sh
./scripts/self-host.sh relay phone.example.com
```

表示された `relay.invite` は認証トークンを含みます。安全な経路でプライベート側の Hub ホストへ転送して実行します。

```sh
./scripts/self-host.sh connect /path/to/relay.invite
```

プライベート側からリレーへ WSS 443 で発信し、スマートフォン用 Web とリアルタイム通信を転送します。管理と Worker の接続はプライベート Hub が提供します。既存環境には [リレー接続の手順](README.md#relay-phone-traffic-to-a-private-hub) に従い、同じ Compose プロジェクトとデータボリュームのまま接続を追加できます。

## Tailscale と独自 HTTPS

- **Serve**。[手動 Hub セットアップ](README.md#start-the-hub)で `AGENTTETHER_PUBLIC_URL` をノードの `https://<node>.<tailnet>.ts.net` に設定します。tailnet で HTTPS を有効にし、Hub ホストで `tailscale serve --bg http://127.0.0.1:8080` を実行します。[公式ドキュメント](https://tailscale.com/docs/features/tailscale-serve)
- **Funnel**。[公開手順](README.md#publish-the-phone-browser-entrance-with-tailscale-funnel)に従ってノードを tailnet に登録し、専用の公開 `.ts.net` アドレスをスマートフォン用 Web ソケットに接続します。プライベート側でログイン QR コードを発行します。
- **独自 HTTPS**。[手動 Hub セットアップ](README.md#start-the-hub)のループバック HTTP に対して、指定の HTTPS オリジンと WebSocket アップグレードを扱うプロキシを用意します。

## スマートフォンと Worker

- ブラウザーと HarmonyOS NEXT は公開モバイル Web を利用できます。iOS と Android のネイティブクライアントはプライベート Hub でペアリングします。[スマートフォン接続](README.md#open-the-control-console)
- HarmonyOS NEXT アプリの設定で、端末に保存した個人用・共有 Hub の切り替えと、HAP と画面の OTA バージョンの確認ができます。再ログインが必要な場合があります。再読み込み前に下書きを保存してください。ホーム画面で戻るとアプリはバックグラウンドに移ります。
- [Worker のペアリング](README.md#pair-and-authorize-a-computer)に従い、プロジェクトにアクセスできるユーザーで実行します。
- Hub から[署名付きの Worker 更新](README.md#manage-signed-worker-updates)を配信できます。[英語の完全版](README.md)には、セッション、承認、通知、検証手順も記載しています。

**タスクのモデル指定**　Hub と Worker を更新し、「新しいタスク」または「この会話からタスクを送信」でコンピューターとエージェントを選びます。「モデル」の「エージェントの既定値」を開き、利用可能なモデルを選択します。Codex では推論レベルも選べます。「設定を適用」は今回のタスクにのみ有効です。コンピューターやエージェントを切り替えると既定値に戻ります。[タスク送信ガイド](README.md#dispatch-an-agent-task)

## 複数の Bot によるワークフロー

Hub と Worker を更新し、スマートフォンまたはデスクトップのタスク編成で同じ基準コミットを持つ Git プロジェクトを対応付けます。テンプレートを選び、各段階に複数の Bot を割り当てられます。別の PC では並列、同じ PC では順番に実行します。チーム、役割の指示、プロジェクトの既定値を保存できます。モデルは今回の指定、Bot、プロジェクト、エージェントの既定値の順で決まります。計画を確認して開始します。コードの不具合が確認された場合の自動修正は 0～3 回で、最終確認は手動です。修正後は新しいコミットでレビューとテストをやり直します。合格または不具合を報告する際に HEAD の完全なハッシュがない場合や、今回のコミットと一致しない場合、Worker は処理を停止します。[詳細](README.md#multi-bot-workflows)をご覧ください。

## 2 台の Hub による高可用性

各 Hub は独自の SQLite データベースを持ち、セッション、添付ファイル、タスクと受領状況を同期します。新しい Hub に障害が起きた場合、既存の Hub が接続可能な Worker を引き継ぎます。

Windows にネイティブ版のプライマリ Hub をインストール済みの場合は、展開したデュアル Hub パッケージのフォルダーで管理者として `.\Install-Primary-Hub.cmd -UpgradeOnly -DatabaseOnSystemDrive` を実行できます。プライマリ Hub を一時停止し、SQLite データベースだけをローカルの NTFS システムドライブ上の Program Files に移します。プログラム、設定ファイル、ログの場所は変わりません。以降の更新では `hub.env` の `AGENTTETHER_DB` が指すデータベースを使い、復元用に前のコピーを残します。

登録済みの Worker は同期されます。新しい Worker の招待は、ペアリングする Hub で発行します。 [インストール手順](README.md#dual-hub-high-availability)
