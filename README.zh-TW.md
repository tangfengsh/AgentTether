# AgentTether

[English](README.md) · [简体中文](README.zh-CN.md) · **繁體中文** · [日本語](README.ja.md) · [한국어](README.ko.md) · [Español](README.es.md) · [Português (Brasil)](README.pt-BR.md) · [MIT](LICENSE)

AgentTether 將自架 Hub 與 Windows、macOS 上的 Worker 連線。你可以從網頁或手機查看對話、派送任務、處理核准並追蹤即時進度。任務由對應電腦上的 Worker 執行。支援瀏覽器、iOS、Android 與 HarmonyOS NEXT。

[快速安裝](README.zh-CN.md#从源码快速开始) · [更新方式](README.zh-CN.md#如何升级) · [單 Hub 與雙 Hub 安裝指令](README.zh-CN.md#安装-hub-或-worker)

## Windows 桌面版

將 `AgentTether-Windows-Desktop.zip` 解壓縮到自選資料夾。Intel 或 AMD x64 電腦開啟 `AgentTether.exe`，ARM64 電腦開啟 `AgentTether-arm64.exe`。將 `hub-url.txt` 放在程式旁邊，並填入可連線的 Hub HTTPS 位址。登入後，點選右上角的空間名稱即可切換或管理空間。更新時保留原有的 `hub-url.txt`。[打包方式](README.md#windows-desktop-console)

## 選擇部署方式

| 方式 | 適用情況 | 資料位置 |
| --- | --- | --- |
| 本機或區域網路 Hub | 手機和電腦可透過私有網路存取 Hub | 該 Hub |
| Tailscale Serve | 用戶端和 Worker 位於同一個 tailnet | 原有 Hub |
| Tailscale Funnel | 為內網 Hub 提供公開的手機瀏覽器入口 | 原有 Hub |
| 公網 HTTPS 直連 | 公開主機自己執行 Hub，管理對話和任務 | 公開主機上的 Hub |
| 自架中繼 | 用公開主機替內網 Hub 轉送手機連線 | 內網 Hub |
| 自訂 HTTPS 反向代理 | 已有自己的 TLS 憑證與反向代理 | 代理後方的 Hub |
| 雙 Hub 高可用性 | 任一站點故障後，另一站仍可服務連得上的 Worker | 兩台各自保存完整的已同步歷史 |

**高可用性**描述部署能承受哪些故障。**叢集**是一組協同運作的節點。多個入口可以連到同一台 Hub，提供入口備援。雙 Hub 高可用性還需要狀態同步與接管。對外主機本身執行 Hub 時，是**自架 Hub**。對外主機把連線轉送至另一台 Hub 時，是**自架中繼**。

## 安裝方式與本機連接埠

解壓通用安裝包後，Windows、Linux 和 macOS 都能直接執行 [原生 Hub](README.md#native-single-hub)。`AGENTTETHER_LISTEN` 指定本機監聽位址及連接埠。Windows 原生雙 Hub 主節點用 `-ProxyPort` 設定本機 HTTP 服務，用 `-AdminPort` 設定管理台。 [Docker 本機連接埠與反代範例](README.md#choose-local-service-ports)

以下是 Docker 安裝方式。

在專案目錄執行下列指令。需要 Bash、OpenSSL、curl、Docker 和 Docker Compose v2.24.4 以上版本。Windows 主機可用已啟用 Docker Desktop 整合的 WSL。指令會建立專用的 Compose 專案，並顯示私有管理網址、CA 憑證以及管理員權杖檔案路徑。

### 本機或區域網路

```sh
./scripts/self-host.sh local
```

預設管理網址為 `https://localhost:8443`。請在自己的管理裝置上信任產生的 CA 憑證，使用權杖檔案中的值登入。前往 **设备 → 添加电脑** 配對 Worker。若要在全新部署中開放區域網路存取，請指定 Hub 主機的私有 IPv4 位址：

```sh
AGENTTETHER_SETUP_PRIVATE_IP=192.168.1.20 ./scripts/self-host.sh local
```

保留原本的 Worker 配對網址。重跑相同指令會沿用資料卷、權杖與憑證。

### 公網 HTTPS 直連

將手機入口網域指向 Hub 主機的公開 IP，確保外部 TCP 80 和 443 可到達。家用路由器若有 NAT，請將這兩個連接埠轉送至 Hub 主機。僅使用 DNS 解析可讓手機直接連線。Caddy 會申請並更新公開憑證。

```sh
./scripts/self-host.sh public phone.example.com
```

若外地 Worker 也需要直連，為受驗證的 Worker 入口加上自己的網域，並指向同一個公開 IP：

```sh
./scripts/self-host.sh public phone.example.com worker.example.com
```

私有管理端的 **设置 → 连接手机 → 外网手机浏览器** 可產生手機登入 QR 碼。Worker 使用裝置邀請配對。公開手機入口、Worker 入口與私有管理端各有自己的介面。DNS 和公開憑證就緒後，請換到外部網路驗證手機入口。

### 自架中繼

將 `phone.example.com` 指向公開閘道的 IP，開放 TCP 80 和 443，然後在閘道執行：

```sh
./scripts/self-host.sh relay phone.example.com
```

以私密方式將產生的 `relay.invite` 檔案傳到內網 Hub 主機。檔案包含中繼權杖。在內網主機執行：

```sh
./scripts/self-host.sh connect /path/to/relay.invite
```

內網連接器主動經由 WSS 443 連到中繼。中繼轉送手機頁面與即時連線。管理及 Worker 配對仍由內網 Hub 提供。已有部署時，可以沿用原有 Compose 專案與資料卷，依照[中繼接入指南](README.md#relay-phone-traffic-to-a-private-hub)加入連接器。

## Tailscale 與自訂 HTTPS

- **Serve 私有存取**。按[手動 Hub 安裝](README.md#start-the-hub)啟動 Hub，將 `AGENTTETHER_PUBLIC_URL` 設為節點的 `https://<node>.<tailnet>.ts.net`。在 Hub 主機啟用 tailnet HTTPS 後，執行 `tailscale serve --bg http://127.0.0.1:8080`。[官方文件](https://tailscale.com/docs/features/tailscale-serve)
- **Funnel 公開手機入口**。按[部署步驟](README.md#publish-the-phone-browser-entrance-with-tailscale-funnel)讓節點加入 tailnet，為手機使用獨立的 `.ts.net` 位址，將 Funnel 連至手機 Web socket。在管理端產生配對 QR 碼。
- **自訂 HTTPS**。使用[手動 Hub 安裝](README.md#start-the-hub)，由 HTTPS 代理連至環回 HTTP 服務，並轉送 WebSocket 升級請求。

## 手機與 Worker

- 瀏覽器和 HarmonyOS NEXT 可使用公開手機頁面。iOS、Android 原生用戶端透過私有 Hub 入口配對。請查看[手機連線指南](README.md#open-the-control-console)。
- 在工作電腦上依[Worker 配對指南](README.md#pair-and-authorize-a-computer)安裝，以持有專案權限的使用者帳戶執行。
- [Worker 更新](README.md#manage-signed-worker-updates)由 Hub 發布簽章套件。[完整英文文件](README.md)涵蓋專案授權、既有對話、通知與驗證。

## 雙 Hub 高可用性

兩台 Hub 各自保存 SQLite，並同步工作階段、附件、任務和回執。新 Hub 離線時，原有 Hub 可繼續服務連得上的 Worker。

已有 Hub 會同步已配對的 Worker。新 Worker 可在想加入的那台 Hub 產生邀請。 [雙 Hub 安裝步驟](README.md#dual-hub-high-availability)
