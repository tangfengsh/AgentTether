# AgentTether

[English](README.md) · [简体中文](README.zh-CN.md) · **繁體中文** · [日本語](README.ja.md) · [한국어](README.ko.md) · [Español](README.es.md) · [Português (Brasil)](README.pt-BR.md) · [MIT](LICENSE)

AgentTether 將自架 Hub 與 Windows、macOS 或 Ubuntu 桌面版上的 Worker 連線。你可以從網頁或手機查看對話、派送任務、處理核准並追蹤即時進度。任務由對應電腦上的 Worker 執行。支援瀏覽器、iOS、Android 與 HarmonyOS NEXT。

[快速安裝](#local-start) · [從原始碼安裝](README.zh-CN.md#从源码快速开始) · [更新方式](README.zh-CN.md#如何升级) · [單 Hub 與雙 Hub 安裝指令](README.zh-CN.md#安装-hub-或-worker)

<a id="local-start"></a>

## 在本機啟動 Hub 和 Worker

新配對的 Worker 預設同步本機既有和新增的 Agent 對話，預設只有 Hub 擁有者能查看。在「共用與使用者」中可分別授權檢視、操作及核准電腦本機任務。操作或核准須同時授權檢視。只授權指定專案時，對話須符合專案 ID。如需關閉，請在「裝置 → 新增電腦」取消勾選同步選項，或在 `install` 或 `pair` 指令中指定 `-observe-agents=false`。

從[測試版下載頁](https://github.com/tangfengsh/AgentTether/releases/tag/v0.1.0-beta)選擇適用的啟動包，將 `BUILD` 換成組建編號，並依同一版的 `SHA256SUMS-BUILD.txt` 核對檔案。已有 Hub 時，可直接使用用戶端，或在「裝置 → 新增電腦」加入 Worker。

**Windows**　以一般使用者身分按兩下 `AgentTether-Start-BUILD.cmd`。啟動器會自動選擇 x64 或 ARM64，下載並驗證安裝包，再開啟管理頁面。登入後，將「裝置 → 新增電腦」的一次性指令貼到啟動器完成配對。保留 Hub 視窗。資料存放在 `%LOCALAPPDATA%\AgentTetherQuickStart\data`。無需 Git、Docker 或 WSL。

**macOS**　完整解壓縮 `AgentTether-Start-macOS-BUILD.zip`，按兩下 `Start.command`。支援 Apple 晶片與 Intel，無需 Docker。Worker 會自動配對，系統可能要求允許存取鑰匙圈。測試包尚未通過 Apple 公證，系統可能阻擋啟動。資料存放在 `~/Library/Application Support/AgentTetherQuickStart`。

**Ubuntu 桌面版**　下載符合架構的 DEB（amd64 或 arm64），在下載目錄執行以下指令。

```bash
sudo apt install "./AgentTether-Start-Ubuntu-$(dpkg --print-architecture)-BUILD.deb"
```

以一般使用者身分登入桌面，解鎖 GNOME 鑰匙圈，從應用程式選單開啟 **AgentTether Local**。Worker 會自動配對。資料存放在 `~/.local/share/AgentTetherQuickStart`。此套件不會安裝系統服務。無桌面環境的伺服器請參閱[原生 Hub](README.md#native-single-hub)。

管理頁面僅限本機存取，網址為 `https://localhost:19443`。請使用終端機指出的 `hub.env` 內的管理員權杖登入。本機 CA 檔案為 `admin-tls/root.crt`。在 macOS 和 Ubuntu 上請保留終端機視窗，按 Ctrl+C 可停止兩個程序。重新啟動會沿用原有資料。

## 回答 Codex 的問題

在手機或桌面開啟 **待審批**，或在原對話點選 **檢視問題**。選擇選項或輸入自訂回答，再點選 **送出回答**。每個問題分開提交。Worker 會確認原對話允許遠端回覆，且問題仍待回答。回答只會傳給原回合，不會開啟新回合或核准命令。

也可以直接在原對話的問題卡片上回答。Codex 確認收到後，卡片會顯示 **已回答**。

若無法連線到原回合，且已確認回答未送出，可核對內容後確認排隊。系統最多等候 15 分鐘，原回合結束後會在同一對話送出一般訊息。若原回合已結束，可從卡片填入空白回覆欄，再自行送出。

## 回答 Claude Code 的問題

更新 Hub 和 Worker 後，在手機點選 **檢視問題**。透過派送任務啟動的 Claude Code 可直接作答。手動開啟的終端機可依[原生問答設定](README.md#answer-claude-code-questions)啟用 `claude-hooks`，在原回合接收回答。

若問題顯示 **需接管**，選好答案後點選 **核對回答**。只有點選 **確認接管並送出** 才會結束本機 Claude Code 程序，並將答案當作新訊息傳到原對話。接管支援可驗證的 macOS 互動式終端機和 Claude 背景工作階段。顯示 **僅供檢視** 時，請在原終端機作答。

## Codex Skills

先升級主備 Hub 與所有 Worker。手機和桌面開啟 **设置 → 技能中心 → Worker 管理**，在每台電腦按 **设置目录** 或 **对比与设置**，輸入該機的絕對路徑。按 **对比目录** 只讀取名稱和檔案摘要。未設定的 Worker 不會自行掃描本機 Skill。

選擇 Agent、要上傳的本機 Skill、要下載的 Hub Skill 或可重用的相同項目。遇到同名差異時預設保留本機。確認前請檢查私人資料。確認後新分配的項目會自動雙向同步。既有檔案和軟連結會保留，獨立副本路徑見 **管理安装**。使用 **共享技能库** 調整分配或同步模式，於 **版本历史** 還原版本。[完整操作說明](README.md#sync-codex-skills-across-workers)

## 多 Hub 與成員共享

在「連接手機」或「配對桌面版」選擇 Hub 擁有者或既有成員。擁有者配對碼授予完整權限，僅供本人使用。新的成員配對碼會取代該成員尚未使用的邀請。確認登入前請核對姓名。在「登入工作階段」可查看各裝置的登入者並單獨中斷連線。

擁有者和共用成員皆可在「設定 → 切換到其他 Hub」切換連線。Windows 桌面版可在「管理 Hub 清單」新增或重新命名。同一帳號的主備線路確認配對後合併顯示，擁有者和共用成員的登入入口會分開保留。瀏覽器請為各 Hub 使用不同主機名稱。升級兩個節點和 Worker 後，在主 Hub 的「共享與使用者」邀請可信任的成員使用整個 Hub 或指定 Worker，依專案設定任務、Git 和 Skills 權限。邀請限用一次，十分鐘後失效。成員只需要用戶端，原有登入和配對會保留。

完成主備配對後，在「目前的 Hub」點選「切換到備用線路」或「切回主線路」，只會更換同一 Hub 的連線位址。「切換到其他 Hub」會開啟另一組電腦和對話。

共用成員與擁有者使用相同的任務指派視窗。系統自動選取可用的電腦，依授權顯示專案、Agent、模型和 Git 選項。有多個專案時，可依名稱搜尋。

Hub 擁有者可查看此 Hub 的全部對話，在「成員任務」查看統計並依建立者篩選。成員預設只能看目前授權專案中自己的任務。查看、操作、審批他人任務需分別授權。個人空間和封存只改變自己的檢視，擁有者仍可查看。成員可搜尋歷史及檢視任務副本的程式碼變更。升級 Hub 和 Worker 後，成員追問會在原目錄恢復原 Codex 或 Claude Code 對話，保留已暫存、未暫存和未追蹤的檔案，不自動拉取、提交、推送或建立 PR。未儲存原生對話的舊任務，首次追問可在原目錄使用歷史摘錄繼續。若原目錄遺失則停止執行。

任務使用獨立 Git 副本，預設採用 Worker 本機認證，由擁有者確認成員的提交姓名與信箱。更新 Hub 與 Worker 後，為可信任的成員勾選「重用本機 Agent」，即可使用電腦上已登入的 Codex，消耗該帳號的額度，無須另設 API 金鑰。Worker 會在登入及續期前核對電腦與目前回合的授權，不會將登入檔案或更新權杖複製到任務目錄或 Hub。需要支援外部登入的 Codex 版本。已有 Codex API 金鑰時會優先沿用，Claude Code 仍使用原有服務設定。備援節點無法向主節點確認授權時會拒絕成員存取。同一系統帳號下的目錄無法隔離不可信任的程式碼，請使用受限帳號或獨立 Worker。[完整說明](README.md#hub-sharing)

## 手機對話工具

請一起更新 Hub、Worker 和用戶端。長按最近對話或選「⋯ → 整理對話」，即可在本機置頂、收藏、設定別名、隱藏或標為未讀。可搜尋歷史訊息、定位並引用段落。輸入 `/` 選擇專案或全域指令，以及電腦回報的 Skill。「待傳送佇列」支援 30 則文字指令，可排序、修改及合併。開始後請保持此 Hub 在前景，確認上一輪成功才繼續。修改、失敗或回執不明時會暫停。附件請直接傳送。

iOS 和 Android 的「設定 → 跨 Hub 對話」可合併顯示已登入 Hub 的近期對話與待處理事項，同一帳號的主備線路只列一次。瀏覽器按網站分別登入。可在設定選擇通知分類、單獨將對話靜音，並查看 Codex 最近回報的額度。

Hub 擁有者可在允許派工的已登記專案中搜尋檔名、檢視或下載 1 MiB 以內的文字及支援的圖片，輸入 `@` 引用路徑。獨立終端機預設停用，啟用後擁有者可使用 Worker 系統帳號的權限存取專案外的資源。網頁預覽需要 Chromium 或 Chrome，僅以 GET 讀取明確分享的本機路徑，支援操作及截圖標註。標註後的 PNG 會加入草稿。

按需在 Worker 電腦執行，替換 `repo` 和網址。Windows 使用 `agenttether-worker.exe`。省略 `-enable` 即可關閉終端機權限，第二個指令加上 `-disable` 可撤銷分享。

```sh
agenttether-worker project-terminal -id repo -enable
agenttether-worker report-share -url http://127.0.0.1:8790/
```

[完整技術說明](README.md#phone-session-tools)

## Windows 桌面版

在 Windows 桌面版點選左上角 AgentTether 旁的 Hub 名稱，或按 **Ctrl+Shift+H**，可依名稱、身分和完整位址切換。重新開啟時會回到上次使用的 Hub，並保留 `hub-url.txt` 的啟動位址。在「設定 → 管理 Hub 清單」新增或重新命名。 若頁面無法開啟，按 **Alt+空白鍵** 並選擇「切换到其他 Hub」。

將 `AgentTether-Windows-BUILD.zip` 解壓縮到自選資料夾。Intel 或 AMD x64 電腦開啟 `AgentTether.exe`，ARM64 電腦開啟 `AgentTether-arm64.exe`。將 `hub-url.txt` 放在程式旁邊，並填入可連線的 Hub HTTPS 位址。登入後，點選右上角的空間名稱即可切換或管理空間。更新時保留原有的 `hub-url.txt`。[打包方式](README.md#windows-desktop-console)

擁有者和共用成員都能在「設定 → 桌面版」更新 Windows 用戶端。若尚未設定更新管道，請從 Hub 下載安裝包，結束桌面版後只替換執行檔，保留 `hub-url.txt` 和憑證。[自動發佈到 Hub](README.md#rolling-beta)

若安裝或重新啟動失敗，請在「設定 → 桌面版」下載修復工具。關閉所有桌面版視窗，執行 `AgentTether-Upgrade.exe` 並選取原來的程式。若工具無法使用，請下載安裝包，只替換對應架構的執行檔，保留 `hub-url.txt` 和憑證（如有）。

在「設定 → 配對桌面版」選擇與 Windows 顯示相同的連線位址，再產生並複製一次性連結。已設定公網位址時會預設選取該位址。只有管理位址可使用密碼登入。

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
- 在 HarmonyOS NEXT 的設定中可切換本機儲存的個人與共享 Hub，並查看 App 版本（從 1.0.0 起）和目前 Hub 的介面版本（從 OTA 1 起）。啟動、回到前景及檢查更新時會檢查介面版本，待閒置且沒有未傳送的草稿或錄音時自動更新。原生 HAP 仍依安裝管道更新。切換後可能需重新登入。在首頁返回會讓應用程式進入背景。
- 在工作電腦上依[Worker 配對指南](README.md#pair-and-authorize-a-computer)安裝，以持有專案權限的使用者帳戶執行。
- [Worker 更新](README.md#manage-signed-worker-updates)由 Hub 發布簽章套件。[完整英文文件](README.md)涵蓋專案授權、既有對話、通知與驗證。

**指定任務模型**　更新 Hub 和 Worker 後，在「派送任務」或「從本會話派工」選好電腦和 Agent，點「模型」旁的「Agent 預設」選擇可用模型。Codex 也能選擇推理級別。點「套用設定」後僅對本次任務生效，切換電腦或 Agent 會恢復預設。[派送任務指南](README.md#dispatch-an-agent-task)

## 多 Bot 工作流程

Hub 擁有者可在「設定 → 管理 Bot」或「派送任務 → 管理 Bot」新增或複製角色，指定電腦、Agent、指令、記憶與必要的 Skill 目錄名。「使用 Bot」允許成員手選或自動比對，同時授予「編排任務」後才能委派子任務。成員依帳號與電腦權限載入本機 Skill，缺少必要的 Skill 或未獲授權時無法啟動 Bot。一般任務、Bot 交接與追問都依該電腦的「重用本機 Agent」權限執行，Bot 無須另設 API 金鑰。

在「自動比對」設定各角色的電腦預設值，專案可個別覆寫。選擇自動指派、先詢問或由目前的 Agent 處理。派送時輸入需求審查或貼上 PR 連結即可預覽比對結果，也能只改這一次。電腦上的 Agent 與 Skill 決定何時委派，結果會回到原任務。

更新 Hub 和 Worker 後，在手機或桌面開啟「設定 → 多機工作流程」，對應各台電腦上具有相同基準提交的 Git 專案。選擇範本，每階段可選多個 Bot。不同電腦可並行，同一台電腦依序執行。可儲存團隊、角色指令及專案預設值。模型依本次指定、Bot、專案、Agent 預設值的順序決定。預覽後啟動。已確認的程式碼缺陷可觸發 0–3 次返工，最後手動驗收。返工後，評審與測試都會在新提交上重新驗證。若通過或確認缺陷的報告缺少完整的 HEAD 雜湊或與本輪提交不符，Worker 會停止工作流程。請參閱[完整說明](README.md#multi-bot-workflows)。

## 雙 Hub 高可用性

兩台 Hub 各自保存 SQLite，並同步工作階段、附件、任務和回執。新 Hub 離線時，原有 Hub 可繼續服務連得上的 Worker。

已安裝 Windows 原生主 Hub 時，可在解壓縮的雙 Hub 安裝套件目錄中以系統管理員身分執行 `.\Install-Primary-Hub.cmd -UpgradeOnly -DatabaseOnSystemDrive`。主 Hub 會短暫停止，只將 SQLite 資料庫移至本機 NTFS 系統碟的 Program Files，程式、設定檔和記錄檔仍在原處。後續升級會沿用 `hub.env` 中 `AGENTTETHER_DB` 指定的資料庫，並保留上一份副本供還原。

已有 Hub 會同步已配對的 Worker。新 Worker 可在想加入的那台 Hub 產生邀請。 [雙 Hub 安裝步驟](README.md#dual-hub-high-availability)
