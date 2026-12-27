# AgentTether

[English](README.md) · **简体中文** · [繁體中文](README.zh-TW.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · [Español](README.es.md) · [Português (Brasil)](README.pt-BR.md)

AgentTether 把自建 Hub 和 Windows、macOS 或 Ubuntu 桌面版上的 Worker 连起来。你可以从网页或手机查看会话、派活、处理审批和看实时进度。任务由对应电脑上的 Worker 执行。支持浏览器、iOS、Android 和 HarmonyOS NEXT。

[快速安装](#local-start) · [从源码安装](#从源码快速开始) · [如何升级](#如何升级) · [部署方式](#选哪种部署) · [连接设备](#手机和-worker) · [鸿蒙更新](#鸿蒙-app-更新) · [开发测试](README.md#verification) · [MIT 许可证](LICENSE)

<a id="local-start"></a>

## 在本机启动 Hub 和 Worker

新配对的 Worker 默认同步本机已有和新增的 Agent 会话，默认仅 Hub 所有者可查看。在「共享与用户」中可分别授权查看、操作和审批电脑本机任务。操作或审批需同时授权查看。只授权指定项目时，不显示未关联该项目 ID 的会话。如需关闭，在「设备 → 添加电脑」取消勾选同步选项，或在 `install` 或 `pair` 命令中指定 `-observe-agents=false`。

**Windows 一键启动 Hub + Worker**　打开[测试版下载页](https://github.com/tangfengsh/AgentTether/releases/tag/v0.1.0-beta)，下载并核对同一构建号的 `AgentTether-Start-构建号.cmd`，用普通用户双击。它会自动选择 x64 或 ARM64，下载并校验安装包，打开本机管理页，无需 Git、Docker 或 WSL。

首次登录使用窗口提示的 `hub.env` 中的管理员令牌，本机 CA 在同目录的 `admin-tls/root.crt`。在「设备 → 添加电脑」复制一次性安装命令，粘贴到启动器完成绑定。请保留 Hub 窗口。下次双击同一启动器即可复用 `%LOCALAPPDATA%\AgentTetherQuickStart\data`。此模式仅监听本机 19443 端口。已有 Hub 时只需在其「设备」页添加 Worker。

**macOS 本机 Hub + Worker**　使用含 `AgentTether-Start-macOS-构建号.zip` 的测试版，核对校验值并完整解压，双击 `Start.command`。支持 Apple 芯片和 Intel，无需 Docker。首次启动会将本机 Worker 配对到 `https://localhost:19443`，macOS 可能要求确认钥匙串访问。浏览器登录用终端提示的 `hub.env` 中的管理员令牌，本机 CA 为 `data/admin-tls/root.crt`。仅本机可用，不会设置开机启动。按 Ctrl+C 停止，重启复用 `~/Library/Application Support/AgentTetherQuickStart`。测试包未经 Apple 公证，系统可能阻止打开。已有 Hub 时用下方客户端连接即可。

**Ubuntu 桌面本机 Hub + Worker**　若测试版提供 Ubuntu 启动包，请在下载目录核对 SHA-256，把下方 `构建号` 换成实际数字。支持 amd64 和 arm64。

```bash
sudo apt install "./AgentTether-Start-Ubuntu-$(dpkg --print-architecture)-构建号.deb"
```

从应用菜单打开 **AgentTether Local**。用普通用户登录桌面并解锁 GNOME 钥匙环，Worker 会与本机 Hub 自动配对。管理地址为 `https://localhost:19443`，终端会显示管理员令牌和本机 CA 的文件路径。按 Ctrl+C 停止，数据默认保留在 `~/.local/share/AgentTetherQuickStart`。此包不安装系统服务。无桌面的服务器可使用下方原生 Hub 安装方式。

## 下载客户端

[打开测试版下载页](https://github.com/tangfengsh/AgentTether/releases/tag/v0.1.0-beta)，按平台选择附件，并核对同一构建号的 SHA-256 校验值。已有 Hub 只需下载客户端。首次部署 Hub 请用下方的安装包。

| 平台 | 下载文件 | 使用方式 |
| --- | --- | --- |
| Windows | Windows ZIP | 解压后在 `hub-url.txt` 填入 Hub 的 HTTPS 地址，按架构打开 x64 或 ARM64 程序。需要 WebView2，程序未做 Authenticode 签名。 |
| macOS 13 及以上 | macOS ZIP | 解压得到 Intel 与 Apple 芯片通用的 App。仅有临时签名，未经 Apple 公证，系统可能阻止打开。 |
| Linux | Linux DEB | 在提供 WebKitGTK 4.1 的 Debian 或 Ubuntu 上执行 `sudo apt install ./AgentTether-Linux-构建号.deb`，替换成实际文件名，然后在应用菜单启动。 |
| Android ARM64 | Android APK | 使用项目测试密钥签名，下载后打开并确认安装。覆盖升级需保持签名一致。 |
| iPhone | iPhone IPA | 真机版未签名，需要 Apple 开发者账号签名并配置描述文件。 |
| 鸿蒙 NEXT | Harmony HAP 或工程 ZIP | 为设备签名后安装，或用 DevEco Studio 打开工程并配置自己的签名。 |

macOS 和 Linux 客户端用独立的 WebKit 窗口打开控制台。可填入系统信任的 HTTPS 地址或粘贴一次性桌面配对链接。当前不含 Windows 版专有的通知与升级功能。没有手机签名条件时可直接配对手机浏览器。

## 从源码快速开始

[下载测试版安装包](https://github.com/tangfengsh/AgentTether/releases/download/v0.1.0-beta/AgentTether-Setup.zip) · [查看各平台客户端及 SHA-256 校验值](https://github.com/tangfengsh/AgentTether/releases/tag/v0.1.0-beta)

测试版安装包内含 Hub 和 Worker 原生程序。macOS 或 Linux 用户可以解压后在安装目录执行 `bash ./install.sh hub native`，保持终端开启即可，无需 Docker。以下 Docker 启动方式同时适用于测试版安装包和源码 ZIP。

先启动 Docker，准备好 Docker Compose v2.24.4 或更高版本、Bash、OpenSSL 和 curl。Windows 用户请为默认 WSL 发行版开启 Docker Desktop 集成。首次运行会下载依赖并在本机构建 Hub。

**双击安装**　[下载源码 ZIP](https://github.com/tangfengsh/AgentTether/archive/refs/heads/master.zip)，解压到准备长期保留的目录，按系统选择启动方式。

| 系统 | 启动本机 Hub |
| --- | --- |
| macOS | 双击 `Install-Local-Hub.command` |
| Windows + WSL | 双击 `Install-Local-Hub.cmd` |
| Linux 或终端 | 在解压目录运行 `bash ./Install-Local-Hub.command` |

**一条命令安装**　已安装 Git 的用户也可以在 macOS、Linux 或 Windows 的 WSL 中打开 Bash，首次安装运行以下命令。

```bash
git clone --depth 1 https://github.com/tangfengsh/AgentTether.git && bash AgentTether/Install-Local-Hub.command
```

两种方法默认仅允许本机访问。请保留安装目录和隐藏的 `.agenttether/` 目录。已有局域网、公网或双 Hub 部署请沿用原来的部署命令。

1. 在 Hub 所在电脑打开 `https://localhost:8443`。安装脚本会打印管理地址、本地 CA 和管理员令牌文件的位置。
2. 在「设备 → 添加电脑」生成一次性安装命令。在运行 Agent 的用户账号下安装 Worker，授权要操作的项目。
3. 打开会话查看进度，或派发任务。要从手机或另一台电脑访问，先[配置可访问的 Hub 地址](#单-hub-快速安装)。手机可直接扫码使用网页版。

管理入口应保留在私有网络。请勿在 Issue、日志或截图中分享 `.agenttether/` 的内容、安装邀请、配对二维码或签名密钥。

## 如何升级

| 组件 | 升级方法 |
| --- | --- |
| Git 安装的本机 Hub | 在原 `AgentTether` 目录执行 `git pull --ff-only && bash ./Install-Local-Hub.command`。重新构建和启动会短暂中断访问。 |
| 源码 ZIP 安装的本机 Hub | 先备份部署，再将新版源码解压到原目录，保留 `.agenttether/`，重新运行启动器。 |
| 手机浏览器及主屏幕网页 | Hub 更新后重新打开网页即可。 |
| [鸿蒙自编译版](#使用-github-releases-更新自编译版) | App 直接检查 GitHub Releases，发现新版后提示下载 HAP。能否安装取决于签名和设备条件。 |
| Android、iPhone、macOS 和 Linux 测试版 | 从滚动测试版页面手动下载新构建。 |
| Worker 和 [Windows 桌面版](#windows-桌面版) | 从连接的 Hub 获取由部署者提供的签名更新包。 |

Hub 目前不会预下载 GitHub 上的鸿蒙安装包。发布者需要在 Releases 上传符合命名规则的鸿蒙包，单独推送源码不会触发升级提示。只需从手机访问的用户可直接使用网页版。

## 项目结构

| 组件 | 用途 |
| --- | --- |
| [Hub](cmd/agenttether-hub) | 提供控制台、协调任务并保存会话历史。 |
| [Worker](cmd/agenttether-worker) | 在已授权的电脑上使用本地项目和工具运行 Agent。 |
| [网页、iOS 和 Android](frontend) | 通过 Expo 控制台查看会话、派活和处理审批。 |
| [HarmonyOS NEXT](harmony) | 用 ArkWeb 加载控制台，提供扫码、语音输入和通知。 |
| [Windows 桌面端](cmd/agenttether-desktop) | 通过独立的 WebView2 窗口连接 Hub。 |

### 连接诊断

打开「设置 → 测试 Hub 延迟」，可以查看此设备到 Hub 的请求耗时。双 Hub 可以在同一处比较两个入口。从终端排查时，将下面的地址替换为实际 Hub 地址。

```bash
curl -fsS --max-time 6 -w '\nHTTP %{http_code} TLS %{time_appconnect}s 首字节 %{time_starttransfer}s 总耗时 %{time_total}s\n' https://hub.example.com/v1/app/ping
```

## 多 Hub 与成员共享

在「连接手机」或「配对桌面版」中选择 Hub 所有者或已有成员。所有者码授予全部权限，仅供本人使用。新成员码会替换该成员尚未使用的邀请。确认登录前请核对姓名。在「登录会话」中可查看每台设备的登录用户，单独断开某一台设备。

所有者和共享成员都可在「设置 → 切换到其他 Hub」切换连接。Windows 桌面版可在「管理 Hub 列表」添加或改名。同一账号的主备线路确认配对后合并显示，所有者和共享成员的登录入口分开保留。浏览器请为独立 Hub 使用不同主机名。升级主备和 Worker 后，在主 Hub 的「设置 → 共享与用户」邀请可信成员使用整个 Hub 或指定 Worker，按项目配置任务、Git 和 Skills 权限。邀请十分钟内有效且只能用一次。成员只需客户端，原有登录和配对保留。

主备配对后，在「当前 Hub」里点「切换到备用线路」或「切回主线路」，只会更换同一 Hub 的连接地址。「切换到其他 Hub」会打开另一组电脑和会话。

共享成员与所有者使用同一个「给电脑派活」窗口。系统自动选择可用电脑，按授权显示项目、Agent、模型和 Git 选项。有多个项目时，可按名称搜索。

Hub 所有者可以查看本 Hub 的全部会话，在「成员任务」查看统计并按创建者筛选。成员默认只能看当前授权项目里自己的任务。查看、操作、审批他人任务需分别授权。个人空间和归档只改变自己的视图，所有者仍可查看。成员可搜索历史、查看任务副本的代码改动。升级 Hub 和 Worker 后，成员追问会在原目录恢复原 Codex 或 Claude Code 会话，保留暂存、未暂存和未跟踪文件，不自动拉取、提交、推送或创建 PR。旧任务若未保存原生会话，首次追问可在原目录使用历史摘录继续。原目录缺失时会停止执行。

任务使用独立 Git 副本，默认使用 Worker 本机认证，提交姓名和邮箱由所有者按成员确认。升级 Hub 和 Worker 后，为可信成员勾选「复用本机 Agent」，即可使用电脑上已登录的 Codex，消耗该账号额度，无需另配 API 密钥。Worker 在登录和续期前核对这台电脑和当前回合的授权。登录文件和刷新令牌不会复制到任务目录或 Hub。需要支持外部登录的 Codex 版本。已有 Codex API 密钥时优先沿用，Claude Code 仍使用原服务配置。备节点无法核实主节点授权时会拒绝成员访问。同一系统账号下的独立目录无法隔离不可信代码，请为此类任务使用受限账号或独立 Worker。[完整说明](README.md#hub-sharing)

## 手机会话工具

请一起更新 Hub、Worker 和客户端。在最近会话长按一行，或进会话点「⋯ → 整理会话」，可在本机置顶、收藏、改别名、隐藏或标为未读。「历史记录」可搜索标题和历史消息，「查找消息」可定位原文。可以引用一段话加入草稿，输入 `/` 选取当前项目或全局快捷指令，也可以选用电脑上报的 Skill。

可以回复的本机会话支持「⋯ → 待发队列」。最多保存 30 条文字指令，可调整顺序、编辑和合并。点「开始逐条发送」并保持此 Hub 在前台，上一轮确认完成才会继续。修改队列、上轮失败或回执不明确时会暂停，核对发送记录后可恢复。附件用原发送按钮提交。草稿、快捷指令和待发内容保存在本机，请使用可信设备。

点「设置 → 跨 Hub 会话」汇总 iOS 和 Android 已登录 Hub 的近期会话与待处理事项，同一账号的主备线路只显示一次。浏览器按站点分别登录。在「设置 → 通知分类」可开启本机会话结果通知，也可对单个会话静音。「额度快照」仅显示该 Codex 会话上次上报的可用数据。

Hub 所有者可在已登记且允许派活的项目中，通过「⋯ → 项目文件」浏览会话目录、按文件名搜索、查看或下载不超过 1 MiB 的文本和支持的图片，输入 `@` 可引用路径。隐藏路径、敏感路径和符号链接会被过滤。请只登记允许所有者读取的项目。

「独立终端」默认关闭。开启后，Hub 所有者可以用 Worker 所在系统账号的权限启动新 Shell，能访问项目以外的资源。关闭面板会请求结束终端，十分钟无输入自动结束。「网页预览」需要电脑安装 Chromium 或 Chrome，只通过 GET 读取明确共享的本地路径。请只共享可信的只读服务。可切换手机和电脑尺寸、点击、滚动、输入和截图标注。标注图以新的 PNG 附件加入草稿，确认后再发送。

按需在 Worker 电脑执行对应命令，替换项目 ID `repo` 和本地服务地址。Windows 使用 `agenttether-worker.exe`。第一条命令去掉 `-enable` 可关闭终端权限，第二条加 `-disable` 可撤销网页共享。

```sh
agenttether-worker project-terminal -id repo -enable
agenttether-worker report-share -url http://127.0.0.1:8790/
```

## Windows 桌面版

在 Windows 桌面版点左上角 AgentTether 旁的 Hub 名称，或按 **Ctrl+Shift+H**，可按名称、身份和完整地址切换。重启后恢复上次使用的 Hub，保留 `hub-url.txt` 中的启动地址。可在「设置 → 管理 Hub 列表」添加或改名。如果页面打不开，按 **Alt+空格**，选择「切换到其他 Hub」。

桌面版在应用窗口内使用 Microsoft WebView2 Runtime 打开已有 Hub。Hub 登录保存在桌面版自己的应用数据目录里。

所有者和共享成员都可以在「设置 → 桌面版」查看当前版本和 Hub 提供的最新签名版本。桌面版启动时自动检查。有新版时，点「安装并重启桌面版」，应用会自动下载、校验、安装并重启，并显示各阶段的进度。

如果提示未配置更新渠道，点「下载桌面版安装包」。退出桌面版，解压后只替换对应架构的程序，保留 `hub-url.txt` 和证书。之后可在应用内升级。升级只影响当前 Windows 客户端。

如果安装或重启失败，在「设置 → 桌面版」下载修复工具。关闭所有桌面版窗口，运行 `AgentTether-Upgrade.exe`，选择原来的桌面程序。若工具不可用，下载桌面版安装包，解压后只替换对应架构的程序，保留原有的 `hub-url.txt` 和证书（如有）。

v0.1.1 需要修复一次自动更新。点「修复自动更新」后，退出旧版、打开下载的修复工具并选择原来的程序文件。工具会识别原程序的架构，验证签名后原地安装并启动新版，保留 Hub 配置和登录。

1. 将 `AgentTether-Windows-Desktop.zip` 解压到你选的目录，例如 `D:\soft\AgentTether-Desktop`。让 `hub-url.txt` 和程序放在一起。
2. **Intel 或 AMD 的 x64 电脑双击 `AgentTether.exe`**。Windows ARM64 电脑双击 `AgentTether-arm64.exe`。
3. 在已登录的 Hub 管理网页中打开「设置 → 配对桌面版」，生成并复制一次性链接。把链接粘贴到桌面版并确认登录。桌面版启动时默认最大化，会记住登录和上次选择的空间。点击当前空间名称即可切换、新建空间或管理空间里的电脑。

在 `hub-url.txt` 中填写 Hub 的 HTTPS 地址。在「设置 → 配对桌面版」选择与 Windows 显示一致的连接地址，再生成一次性链接。已配置公网地址时默认选中公网地址。密码登录仅限管理地址。自定义端口也要写在地址里，保存后重新双击启动。解压新版更新时，先关闭桌面窗口，再替换程序文件并保留原来的 `hub-url.txt`。

从源码打包时，在仓库根目录用 Bash 运行以下命令。需要 Go 1.26+ 和 `zip`，把示例地址换成自己的 Hub 地址。生成的压缩包在 `dist/AgentTether-Windows-Desktop.zip`。

```bash
./scripts/package-windows-desktop.sh https://hub.example.com:8443
```

滚动预发布会将桌面更新包放入 Hub 安装包，并自动刷新发布机的更新目录。[签名密钥与目录挂载](README.md#rolling-beta)

自建更新源可用 Hub CLI 的 `desktop-release keygen` 和 `desktop-release publish`。为桌面版使用独立的签名密钥，打包时通过 `AGENTTETHER_DESKTOP_RELEASE_PUBLIC_KEY` 传入公钥，并用 `AGENTTETHER_DESKTOP_VERSION` 指定版本。将生成的清单、二进制文件和打包产生的 `AgentTether-Upgrade.exe` 放到 Hub 网页目录的 `desktop-releases/` 下。双 Hub 使用同一份文件，私钥只保留在发布机器上。

内网 Hub 使用自签名证书时，打包命令的第二个参数可以传入该 Hub 的公开服务器证书。桌面版连接指定 Hub 地址时会核对该证书。把包里的 `hub-cert.pem` 和 `hub-url.txt` 一起保留。Hub 续签证书后，用新的公开证书替换这份文件。

## 安装 Hub 或 Worker

使用预构建包时，从 [Releases](https://github.com/tangfengsh/AgentTether/releases) 选择带有 **AgentTether-Setup.zip** 的 Hub 版本，下载并解压，进入含 `install.sh` 的目录。如果还没有预构建包，请使用上面的[源码安装](#从源码快速开始)。正式安装包使用固定的 Docker 镜像地址，测试版安装包在本机构建镜像。源码 ZIP 不含原生程序。

### 单 Hub 快速安装

| 使用场景 | 执行位置 | 一条启动命令 |
| --- | --- | --- |
| 宿主机原生、本机访问 | macOS / Linux，解压目录 | `./install.sh hub native` |
| 宿主机原生、指定数据盘 | Windows x64，PowerShell | `.\hub-native\agenttether-hub-windows-amd64.exe local -dir "D:\AgentTetherData" -port 19443` |
| Docker，本机访问 | Hub 宿主机 | `./install.sh hub local` |
| Docker，局域网访问 | Hub 宿主机，把示例 IP 换成本机内网 IP | `AGENTTETHER_SETUP_PRIVATE_IP=192.168.1.20 ./install.sh hub local` |
| Docker + Tailscale，手机和 Worker 都在同一 tailnet | 已登录 Tailscale 的 Hub 宿主机 | `./install.sh hub tailscale` |
| 公网 VPS 直接运行 Hub，手机和 Worker 共用一个域名 | VPS，域名指向这台机器，开放 TCP 80/443 | `./install.sh hub public hub.example.com hub.example.com` |
| DDNS 或 VPS 上已有宝塔 / Nginx，公网 HTTPS 用 9001 | 与反代同机的 Hub | `AGENTTETHER_SETUP_EXTERNAL_PROXY=1 AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=9001 ./install.sh hub public hub.example.com hub.example.com` |
| VPS 只做手机网页中继，Hub 数据留在内网 | 先在 VPS 启动，再私下复制生成的 `.agenttether/relay/relay.invite` 到内网机器 | VPS 运行 `./install.sh hub relay relay.example.com`，内网 Hub 运行 `./install.sh hub connect ./relay.invite` |

原生单 Hub 在前台运行。Docker 安装完成后会打印管理台地址、CA 证书和管理员令牌文件的位置。Tailscale 快速安装需要宿主机提供 `tailscale`、Python 3，tailnet 开启 MagicDNS 和 HTTPS，并为本服务预留 Serve 的 443。手机和 Worker 走节点 HTTPS 地址，管理员从本机登录后生成配对码。已有 Serve/Funnel 部署请沿用原入口。[Tailscale Serve 官方说明](https://tailscale.com/docs/reference/tailscale-cli/serve)

DDNS 需要公网入站和端口映射。使用 9001 的命令前，先把反代的 HTTPS 站点转到 `http://127.0.0.1:18081`，保留含端口的 Host 并开启 WebSocket。运营商 CGNAT 下可选 Tailscale 或 VPS 中继。中继只转发手机网页，Worker 还需能通过局域网或 tailnet 访问 Hub。

### 双 Hub 快速安装

主 Hub 已经配置过备用机地址时，在主 Hub 私有管理台打开 **设置 → 主备配对**，开启 10 分钟配对窗口。在 Docker 备用机运行 `./install.sh dual-hub join https://hub.example.com PROJECT`，在主 Hub 核对两边显示的六位短码并批准。备用机通过 HTTPS 取得加密配置、启动同步并核对双 Hub 角色。Windows 主 Hub 可以用新版安装器的 `-UpgradeOnly` 在原路径升级。下面的文件方式还可用于为全新主 Hub 准备地址。 手动维护 Compose 的部署以后重建时，继续加载配对环境文件和 `compose.cluster.yaml`。

适用于 **Tailscale 备用 Hub + 公网 VPS 主 Hub**，或 **Tailscale 备用 Hub + DDNS 主 Hub**。准备两台机器，各自保存数据库。从已有 Docker Hub 开始；全新部署可先按上表运行 `./install.sh hub tailscale`。备用容器需要能访问主 Hub 的公网 HTTPS 地址。

| 顺序 | 在哪台机器 | 命令或文件 |
| --- | --- | --- |
| 1. 导出现有地址 | 现有 Docker Hub，即未来的备用机 | `./install.sh dual-hub prepare`，将生成的 `.agenttether/Existing-Hub.env` 私下复制到新主机的安装包根目录 |
| 2A. VPS 或 DDNS，直接提供公网 HTTPS | 新的 Docker 主机，域名和 TCP 80/443 已配置 | `./install.sh dual-hub install --hub-only ./Existing-Hub.env hub.example.com` |
| 2B. DDNS / VPS，已有反代，公网端口 9001 | 新的 Docker 主机 | `AGENTTETHER_SETUP_EXTERNAL_PROXY=1 AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=9001 ./install.sh dual-hub install --hub-only ./Existing-Hub.env hub.example.com` |
| 2C. DDNS / VPS，Windows 原生 + 宝塔，开机运行 | 新的 Windows 主机，PowerShell | `.\Install-Primary-Hub.cmd -Domain hub.example.com -PublicPort 9001 -InstallDir "D:\AgentTether"` |
| 3. 激活备用 | 从第 2 步的主机取回 `dist/Dual-Hub-Activation.env`，私下放到原备用机的安装目录 | 在**备用机**运行 `./install.sh dual-hub activate ./Dual-Hub-Activation.env` |

第 2 步三选一。同机有多个 Compose 项目时，在 `prepare` 和 `activate` 命令最后加现有项目名。备用机主动连接主 Hub，每次交换双向同步。若备用机使用 Funnel 443 提供手机网页、Serve 8443 提供 Worker，只在 tailnet 内测试 Worker 域名的 8443，在备用机局域网测试 LAN 地址。公网手机入口的 `/v1/app/me` 返回 401 仅表明需要登录。保留导出的各入口及其端口。若激活时报 Docker 无法启动检查进程，先查看备用容器的健康记录。旧容器可能积累已退出的 HTTPS 探测子进程；在维护窗口用原 Compose 项目、环境文件、卷和镜像重建 Hub 服务，以便应用 `init: true`。

激活后分别访问两个**手机入口**的 `/v1/app/hub-pair/status`，确认 `id` 相同、`node` 分别为 `home`（主）和 `office`（备）。再从一端新建测试空间，在另一端改名并回到第一端核对，即可验证双向数据同步。已有 Worker 自动沿用配对；新增 Worker 时在 Hub 的「设备 → 添加电脑」生成邀请，在目标电脑运行 `Install-Worker.cmd`（Windows）或 `./install.sh worker`（macOS）。

### 原生单 Hub

从通用发布包启动。Windows Arm64 将上表程序名中的 `amd64` 换成 `arm64`。macOS / Linux 也支持 `./install.sh hub native -dir "/path/to/hub-data" -port 19443`。首次启动会在数据目录创建 `hub.env`。信任 `admin-tls/root.crt` 后，用 `hub.env` 中的 `AGENTTETHER_ADMIN_TOKEN` 登录 `https://localhost:19443`。省略 `-dir` 时数据位于解压目录的 `.agenttether/native`。升级或重启时指向原数据目录，沿用原端口。需要手工管理启动时可继续使用 `--env-file`。

从源码直接运行时，用 Go 1.26+ 执行 `go build -o agenttether-hub ./cmd/agenttether-hub`（Windows 输出名加 `.exe`）。在 `frontend` 目录用 Node.js 24 执行 `npm ci` 和 `npm run build:web`，将上例网页目录改为 `frontend/dist`。如果没有制作 Windows Worker 下载包，省略 `AGENTTETHER_WINDOWS_WORKER_ZIP`。回到仓库根目录，用构建好的程序加载同一配置文件，令牌也可用该程序的 `token` 子命令生成。

### 选择本机服务端口

先选本机端口。原生程序直接监听指定端口。Docker 安装脚本把指定的宿主机端口转发给容器，宝塔或 Nginx 连接宿主机的环回地址。Worker 主动连接 Hub。

| 用途 | Windows 原生主 Hub | Docker 安装脚本 |
| --- | --- | --- |
| 私有管理台 HTTPS | `-AdminPort`，默认 `18443` | `AGENTTETHER_SETUP_ADMIN_PORT`，默认 `8443`，外部反代模式为 `18443` |
| 同机反代目标 HTTP | `-ProxyPort`，默认 `18081` | `AGENTTETHER_SETUP_PROXY_PORT`，默认 `18081` |
| 选用独立 Worker 域名时的反代目标 | 共用主 Hub 域名 | `AGENTTETHER_SETUP_WORKER_PROXY_PORT`，默认 `18082` |

手动使用仓库的基础 `compose.yaml` 时，在项目的 `.env` 中设置 `AGENTTETHER_PORT=19081` 并运行 `docker compose up -d`。这样宿主机监听 `127.0.0.1:19081`，容器内继续监听 `8080`。使用 `install.sh` 的外部反代模式时，改用表中的 `AGENTTETHER_SETUP_PROXY_PORT`。

外部反代模式下，`-PublicPort`（Windows 原生主 Hub）和 `AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT`（Docker）只告诉 Hub 在邀请和同步地址中使用哪个公网端口。路由器配置端口映射，宝塔或 Nginx 配置 HTTPS 监听与转发。同一台机器上的服务需要各自可用的监听地址和端口。

**一个域名、已有宝塔或 Nginx。** 下面两条命令是两种安装选择，都使用公网 `9001`、本机反代 `19081`、私有管理 `19443`。Windows 原生主 Hub 的公网端口默认就是 `9001`，只指定两个**本机端口**即可。在已准备好现有 Hub 配置的安装包目录运行

```powershell
.\Install-Primary-Hub.cmd -Domain hub.example.com -ProxyPort 19081 -AdminPort 19443
```

单 Hub 使用 Docker 时，在 Bash 运行

```sh
AGENTTETHER_SETUP_EXTERNAL_PROXY=1 \
AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=9001 \
AGENTTETHER_SETUP_PROXY_PORT=19081 \
AGENTTETHER_SETUP_ADMIN_PORT=19443 \
./install.sh hub public hub.example.com hub.example.com
```

把 `hub.example.com` 换成自己的域名。单 Hub 的 Docker 命令传两次同一个域名，供手机和 Worker 共用。反代监听 `https://hub.example.com:9001`，用该域名的证书，把整站转到 `http://127.0.0.1:19081`，保留含端口的 Host（`$http_host`），启用 WebSocket 并设置 `client_max_body_size 32m`。公网只需转发 TCP `9001`。管理台在 `https://localhost:19443`。已有配对的部署应沿用原公网地址。只改本机反代端口时，同步修改宝塔的上游地址即可。Docker 安装脚本会保留首次配对的私有管理地址。

## 选哪种部署

| 方式 | 适合什么情况 | 数据存在哪 |
| --- | --- | --- |
| 本机或局域网 Hub | 手机和电脑能通过内网访问 Hub | 这台 Hub |
| Tailscale Serve | 客户端和 Worker 都在同一个 tailnet | 原来的 Hub |
| Tailscale Funnel | 想给内网 Hub 开一个公网手机浏览器入口 | 原来的 Hub |
| [公网直连 Hub](#公网直连-hub) | 有公网机可以运行 Hub 并存放会话和附件 | 公网机器上的 Hub |
| [自建中继](#自建中继) | Hub 和数据需要放在内网，同时要由自己的公网机提供手机网页入口 | 内网 Hub |
| 自定义 HTTPS 反代 | 已经有自己的 TLS 证书和反向代理 | 反代后面的 Hub |
| [双 Hub 高可用](#双-hub-高可用) | 公网 Hub 较快但可能下线，需要另一处接管在线 Worker | 两台各有 SQLite，后台同步全量历史和增量变更 |

**高可用**说的是故障发生后还能提供哪些服务。**集群**说的是多台节点如何协作。一个 Hub 可以有多个入口，这能抵抗入口掉线。双 Hub 高可用还涉及状态复制和接管。公网机器自己运行 Hub 叫**自建 Hub**。公网机器只把连接转给另一台 Hub 叫**自建中继**。

### 本机或局域网

```sh
./install.sh hub
```

默认管理地址是 `https://localhost:8443`。打开前，在自己的管理设备上信任脚本生成的 CA 证书。用管理员令牌文件里的值登录，然后进入 **设备 → 添加电脑** 配对 Worker。在新环境里用下面的命令开放到 Hub 的局域网地址：

```sh
AGENTTETHER_SETUP_PRIVATE_IP=192.168.1.20 AGENTTETHER_SETUP_ADMIN_PORT=19443 ./install.sh hub
```

保持 Worker 的原始配对地址。脚本重复运行时会复用持久化的数据、令牌和证书。从 Release 升级时，把新版解压到原安装目录，保留 `.agenttether/` 和原 Compose 项目，再运行原来的安装命令。

### 公网直连 Hub

公网机可以承载 Hub 和数据时，直接部署 Hub。Worker 通过 HTTPS 接入，任务在 Worker 所在的电脑上执行。

使用 Docker 内置的 Caddy 自动签发证书时，把域名的 DNS A 记录指向 Hub 主机的公网 IPv4，让外部 TCP 80 和 443 能到达这台主机。主机位于路由器 NAT 后时，把端口转发给实际跑 Hub 的电脑。使用仅 DNS 解析记录可以让手机直连。Caddy 会申请并续签公网证书。

```sh
./install.sh hub public phone.example.com
```

上面的单参数命令开放手机入口。外地 Worker 也要直连时，两个参数可以填同一域名。如果希望单独设置 Worker 域名，两个域名都指向这台机器。

```sh
./install.sh hub public phone.example.com worker.example.com
```

管理端仍在私有地址。通过 **设置 → 连接手机 → 外网手机浏览器** 生成二维码，用手机扫码登录。Worker 使用设备邀请配对。公网手机接口和公网 Worker 接口分别鉴权。域名和证书就绪后，用蜂窝数据打开手机地址验证。

手机 App 登录时，在 **设置 → 连接手机 → 手机 App** 生成二维码，再用 App 内的「扫码登录」扫描。配置公网手机入口后，App 二维码优先使用公网 HTTPS 地址和端口。仅配置内网时，手机需要能直接访问 Hub 的 HTTPS 地址。`https://localhost:18443` 只供 Hub 所在电脑使用。

### 自建中继

例如已有办公网 Hub，需要把它的数据库和附件保存在办公室，又想用自己的公网机和域名给手机提供入口。这时可在公网机运行 Caddy 和 `frps`，把请求转给办公室的 Hub。

将 `phone.example.com` 指向公网机的 IP，开放 TCP 80 和 443，在公网机运行下列命令。

```sh
./install.sh hub relay phone.example.com
```

把打印路径里的 `relay.invite` 私下传给内网 Hub 主机。文件含有中继令牌。下面的命令适用于新建内网 Hub，或在原安装目录为 `./install.sh hub` 创建的内网 Hub 接入中继。

```sh
./install.sh hub connect /path/to/relay.invite
```

内网连接器 `frpc` 主动走 WSS 443 连公网中继。中继只转发手机网页和实时连接。打开内网管理端的 **设置 → 连接手机 → 外网手机浏览器**，为中继域名生成登录二维码。

已有手动 Compose 部署（例如已配置 Tailscale Funnel 和 Worker 入口）时，在原项目中添加 `relay-client`，并把手机入口切换到中继域名。[已有 Compose Hub 的中继配置](README.md#attach-a-relay-to-a-manual-compose-hub)

## Tailscale 和自定义 HTTPS

- **Serve 私网访问**。按[手动 Hub 配置](README.md#start-the-hub)启动 Hub，把 `AGENTTETHER_PUBLIC_URL` 设为节点的 `https://<节点>.<tailnet>.ts.net`。在主机启用 tailnet HTTPS 后运行 `tailscale serve --bg http://127.0.0.1:8080`。[官方文档](https://tailscale.com/docs/features/tailscale-serve)
- **Funnel 公网手机入口**。按[部署步骤](README.md#publish-the-phone-browser-entrance-with-tailscale-funnel)加入 tailnet，为公网手机入口配置独立的 `.ts.net` 地址，把 Funnel 指向手机 Web socket。私有管理端生成二维码，Worker 继续连原 Hub。
- **自定义 HTTPS**。用[手动 Hub 配置](README.md#start-the-hub)保留环回 HTTP 后端，让代理在配置的 HTTPS 域名接入，保留 WebSocket 升级连接。可信证书同样适用于 Worker。

## 手机和 Worker

- 网页和 HarmonyOS NEXT 可使用配置好的公网手机 Web。iOS 和 Android 原生客户端通过私有 Hub 入口配对。使用[手机连接指南](README.md#open-the-control-console)生成一次性二维码。
- 电脑端按[Worker 配对指南](README.md#pair-and-authorize-a-computer)安装。Worker 使用自己的本机账号和项目权限。管理权限通过私有控制台配置。
- [Worker 更新](README.md#manage-signed-worker-updates)支持从 Hub 发布签名包。[完整英文文档](README.md)也包含手动部署、项目授权、原会话、通知和验证。

### 回答 Codex 的问题

在手机或桌面打开 **待审批**，也可以在原会话点 **查看问题**。选择选项或输入自定义回答，然后点 **提交回答**。每道问题单独提交。Worker 会检查原会话是否允许远程回复、问题是否仍在等待回答。回答只发给原回合，不会开启新回合或批准命令。

也可以直接在原会话的问题卡片上回答。Codex 确认收到后，卡片会显示 **已回答**。

如果无法连接原回合，且已确认回答没有发出，可以点 **排队到下一回合**，核对内容后确认。系统最多等待 15 分钟，等原回合结束后在同一会话发送普通消息。如果原回合已经结束，可以点 **填入回复框**，再自行发送。已有草稿不会被覆盖。

### 回答 Claude Code 的问题

更新 Hub 和 Worker 后，在手机点 **查看问题**。通过 **派活** 启动的任务可以直接作答。手动启动的终端可按[原生问答配置](README.md#answer-claude-code-questions)启用 `claude-hooks`，在原回合接收回答。

如果已打开的问题显示 **需接管**，选好答案后点 **核对回答**。只有点 **确认接管并发送** 才会结束本机 Claude Code 进程，并在原会话把答案作为新消息发出。接管支持可核实的 macOS 交互终端和 Claude 后台会话。显示 **仅供查看** 时，请在原终端作答。

### 同步 Worker 的 Codex Skills

手机和桌面都从 **设置 → 技能中心 → Worker 管理** 进入。先升级主备 Hub 和所有 Worker。所有空间共用一个技能库，每台 Worker 可指定不同目录。主 Hub 发布版本，备 Hub 同步内容和分配并代转修改。主 Hub 暂时不可用时，备 Hub 可提供最近同步的版本。已有目录和分配继续生效。

1. 在目标电脑点 **设置目录**，已启用的点 **对比与设置**。填写这台 Worker 上的路径，例如 `D:\project\skill` 或 `~/AgentTetherSkills/Shared`。每个 Skill 占一个子目录，内含 `SKILL.md`。点 **对比目录** 只读取该目录的 Skill 名称和文件摘要，不创建目录、上传内容或安装软链接。未配置的 Worker 不会主动扫描本机 Skill。
2. 选择 Agent，勾选本机独有项上传、Hub 独有项下载，内容一致的可复用。同名不同内容默认保留本机。**另存 Hub** 使用独立副本，**替换 Hub** 会把本机完整版本发布到所有空间，上传前请检查隐私和凭证。点 **下一步** 核对清单再确认。核对期间文件或技能库有变动时需重新对比。
3. 新分配默认双向同步。也可先只保存目录，稍后在 **共享技能库** 新建、编辑、上传 Markdown 或单个 Skill 的 ZIP。点 **分配** 或 **批量分配** 选择目标、改为仅接收或固定版本。**版本历史** 可比较及恢复单个 Skill 的版本。

也可以用运行 Worker 的账号执行下方命令预填路径，之后在 **Worker 管理** 对比并确认。

Windows（PowerShell）

```powershell
& "$env:APPDATA\AgentTether\bin\agenttether-worker.exe" skills-sync -path 'D:\project\skill'
```

macOS

```sh
"$HOME/Library/Application Support/AgentTether/bin/agenttether-worker" skills-sync -path "$HOME/project/skills"
```

例如，编辑已分配的双向同步副本 `D:\project\skill\my-skill\SKILL.md`。Worker 每三秒检查一次，离线后重连会继续同步。本机删除整个 Skill 不会删除 Hub 版本。同一文件发生冲突时，本机副本保存在 Worker 配置目录的 `skill-sync` 下，可在 **管理安装** 中核对后再上传。在 Worker 卡片上可以暂停或恢复同步，切换目录保留旧文件。

Codex 使用 `~/.agents/skills/agenttether` 目录软链接，Claude Code 在 `~/.claude/skills` 下按 Skill 建立软链接。保留本机已有目录和软链接，同名同内容时复用，内容不同时本机优先。已有同名 Agent 入口时，可选择 **使用 Hub 版本** 另建 `-hub` 别名。取消分配仅撤下托管入口。若旧版 Codex 链接直接指向原目录，切换后可用独立的 `agenttether-shared` 入口提供新增项，原链接不变。Windows 可能需要开发者模式或创建软链接的权限。

原有 Skill 文件会保留。明确选择上传或复用的已有目录，在原件与同步副本版本一致时，编辑原件可以自动回传。Hub 更新写入独立副本，路径见 **管理安装**。两个版本分开后，请编辑该副本继续双向同步。要主动发布保留的原件，可点 **上传本机版本**。

技能库上限为单文件 4 MiB、总计 16 MiB 和 1024 个文件。Worker 跳过未跟踪的软链接、`.git`、`.env`、`.env.*` 和 `node_modules`。

### 鸿蒙 App 更新

任何用户都可以在手机浏览器中使用自建 Hub。在私有管理端打开「设置 → 连接手机 → 外网手机浏览器」，用手机扫描二维码。支持添加到主屏幕的浏览器还可以创建快捷入口。网页界面随 Hub 部署更新，重新打开即可加载。部署者无需准备鸿蒙发布证书或登记用户设备。

从 v0.1.8 起，原生 App 按安装包的签名类型选择更新来源。更换 Hub 不会改变公开版的更新来源。

| 安装方式 | 更新方式 |
| --- | --- |
| 华为应用市场公开版（`app_gallery`） | 由应用市场提供更新。首次打开、回到前台或持续前台运行时自动检查，两次成功检查至少间隔 10 分钟，手动检查除外。发现新版后调用系统升级弹窗。无需先连接 Hub。 |
| 自行编译、调试包或其他分发渠道 | 从 v0.1.9 起可通过 GitHub Releases 查新和下载 HAP，安装时仍需满足签名和设备要求。 |
| 指定设备内测版（`internaltesting`） | 仅此渠道使用下方的 Hub 发布目录和签名描述文件。 |

未配对时可直接打开「应用设置」。已连接后，「设置 → 切换到其他 Hub」列出本手机保存的个人和共享 Hub 地址，切换后可能需要重新登录。「设置 → App 版本与更新」分别显示 App 版本（从 1.0.0 起）和当前 Hub 的界面版本（从 OTA 1 起）。启动、回到前台和检查更新时会检测界面版本，空闲时自动更新。若有未发送的草稿或正在录音，会等你处理完再更新。原生 HAP 仍按安装渠道更新。系统返回手势会关闭最上层弹窗或返回会话列表，在首页则退到后台。自动安装由[华为应用市场设置](https://consumer.huawei.com/cn/support/content/zh-cn16010280/)控制。调试版更换为发行版时，先确认能够重新配对并保存未发送内容，参阅[华为覆盖安装校验](https://developer.huawei.com/consumer/cn/doc/harmonyos-faqs-V5/faqs-app-debugging-32-V5)。

#### 使用 GitHub Releases 更新自编译版

在原生「应用设置」中输入可信的公开仓库名 `owner/repo` 或仓库首页 HTTPS 地址，点「保存并检查」。清空后点「停用」即可关闭。发布者可在构建前修改 [DEFAULT_GITHUB_REPOSITORY](harmony/entry/src/main/ets/shared/AppUpdates.ets)，让首次启动就能查新。本仓库默认使用 `tangfengsh/AgentTether`。Hub 无权修改此设置。

App 直接访问 [GitHub Releases API](https://docs.github.com/en/rest/releases/releases)，无需令牌或配对。启动时检查，持续前台运行时每 6 小时检查一次，失败后 30 分钟重试，也可手动检查。只检查最近 30 条发布，跳过草稿、其他预发布和 Hub 包。若 Hub 发版频繁，建议使用专门的公开仓库保存鸿蒙版本。

从构建 **#110** 起，自编译版识别固定的 `v0.1.0-beta` 测试标签。同版本下只要构建号更高就会提示更新。首次安装或旧客户端请先从测试版下载带构建号的鸿蒙工程 ZIP，使用 DevEco Studio 和自己的签名构建。公开 HAP 未签名，无法直接安装。覆盖升级要保留原签名身份。

正式发布时，版本码应高于所有测试构建。发布者递增 `harmony/AppScope/app.json5` 的 `versionCode` 并更新 `versionName`。创建正式 GitHub Release，标签为 `harmony-v<versionName>`，上传名为 `AgentTether-harmony-<versionName>-<versionCode>.hap` 的可分发签名包。例如 `harmony-v0.1.10` 对应 `AgentTether-harmony-0.1.10-200.hap`。同仓库发布 Hub 时，避免将鸿蒙版本设为整个仓库的 Latest。不要公开包含设备信息的调试包、密钥或签名配置。

App 按文件名中的版本号筛选，发现更高的版本码后提示用户，点击「下载 HAP」才会打开 GitHub 链接。下载不代表获得安装权限。调试安装需使用匹配的签名和设备，可用 [DevEco Studio 或 hdc](https://developer.huawei.com/consumer/cn/doc/HarmonyOS-Guides/hdc/) 安装。无法满足条件时可从源码构建或使用手机网页。

#### 公开发布与开源分支

发布者在 AppGallery Connect 中注册应用，配置对应包名和应用市场发行签名，在 DevEco Studio 中构建签名 Release APP 并提交审核。后续版本保持应用身份、递增 `harmony/AppScope/app.json5` 的 `versionCode`。独立发布的分支请使用自己的应用身份和签名，密钥留在发布环境。应用通过[华为应用内更新接口](https://developer.huawei.com/consumer/cn/doc/harmonyos-references/store-updatemanager/)检查当前应用，不依赖固定仓库或服务器。GitHub 上发布源码或调试 HAP 不会触发商店更新。

#### 可选的指定设备内测

仅在组织内测时使用以下流程。用企业开发者账号申请发布证书和指定设备发布 Profile，构建 Release HAP，并按华为文档签署描述文件。首次可通过华为浏览器点击安装链接。[华为指定设备发布](https://developer.huawei.com/consumer/cn/doc/App/agc-help-internal-test-guide-0000002295325149/) · [签署安装描述文件](https://developer.huawei.com/consumer/cn/doc/App/agc-help-internal-test-release-app-0000002260691994/)

将发布文件放入 `AGENTTETHER_HARMONY_RELEASES` 对应的主机目录，默认 `dist/harmony-releases`。单独运行 Hub 可用 `AGENTTETHER_HARMONY_RELEASE_DIR` 指定目录。

1. 用 `agenttether-hub token` 生成发布目录名。在该目录中放置 `entry.hap`、`icon.png`、`icon-large.png` 和签过名的 `manifest.json5`。描述文件使用 JSON 语法，包名为 `com.agenttether.harmony`。
2. 描述文件使用手机所绑定的 HTTPS 域名。安装包和两个图标的 URL 为 `https://你的Hub/v1/app/harmony-releases/<发布目录名>/<文件名>`。`packageHash` 填 `entry.hap` 的 SHA-256。每次发布递增 `versionCode`，然后生成新的描述文件签名。
3. 文件齐备后，将目录名以纯文本写入发布目录根下的 `latest` 文件。通过同目录临时文件重命名替换 `latest`，让在途的手机仍能按旧地址完成安装。保留正在使用的版本目录。

只有已登录客户端能查询最新版本。系统安装器用发布目录名组成的链接下载文件，请仅向授权人提供该链接。空目录表示尚未发布 App 更新。

需要用华为浏览器下载安装时，将发布描述文件地址末尾的 `manifest.json5` 改成 `install`，得到该版本的安装页。打开后点「下载安装」，在系统界面确认。

#### 从 GitHub Actions 发布内测包到主备 Hub

「Publish HarmonyOS update to Hubs」工作流在带有 `agenttether-harmony-release` 标签的专用 macOS runner 上运行。给受信任的仓库和默认分支开放该 runner，并为 GitHub 的 `harmony-release` Environment 配置以下变量和密钥。工作流使用 runner 上安装的 DevEco Command Line Tools、JDK 和华为描述文件签名工具。[GitHub runner 文档](https://docs.github.com/en/actions/reference/runners/self-hosted-runners) · [华为安装描述文件与签名](https://developer.huawei.com/consumer/cn/doc/app/agc-help-internal-test-release-app-0000002260691994/)

- 变量 `HARMONY_RELEASE_CONFIG` 指向 runner 上的 JSON 文件，文件里使用绝对路径。
- Secrets `HARMONY_STORE_PASSWORD` 和 `HARMONY_KEY_PASSWORD` 分别对应发布密钥库和私钥密码。密钥库、证书和 Profile 放在 runner 的受保护目录。

```json
{
  "toolchain": "/opt/harmony/command-line-tools",
  "java_home": "/opt/harmony/jdk/Contents/Home",
  "keystore": "/secure/agenttether/release.p12",
  "certificate_chain": "/secure/agenttether/release.cer",
  "profile": "/secure/agenttether/internaltesting.p7b",
  "key_alias": "agenttether-release",
  "manifest_sign_tool": "/opt/harmony/manifest-sign-tool-1.0.0.jar",
  "hubs": [
    {"origin": "https://primary.example.com:9001", "directory": "/Volumes/AgentTether-Primary/harmony-releases"},
    {"origin": "https://standby.example.com", "directory": "/srv/agenttether/harmony-releases"}
  ]
}
```

先为两台 Hub 配置各自的发布目录，并在 runner 上挂载为可写目录。容器 Hub 通过 `AGENTTETHER_HARMONY_RELEASES` 选择宿主机目录。Windows 原生主 Hub 在现有 `hub.env` 中用 `AGENTTETHER_HARMONY_RELEASE_DIR` 指定 Windows 本机目录。首次配置需让运行中的 Hub 加载该设置，后续更新只切换发布目录里的 `latest` 文件。

递增 `AppScope/app.json5` 的 `versionCode`，从默认分支运行工作流，输入相同的 `versionName`。它会构建并验签一个 HAP，为两台 Hub 分别签署描述文件，并通过手机使用的 HTTPS 入口核对每份文件的 HEAD、分片和完整下载。两端验证通过后才更新 `latest`，旧版本的下载地址仍可用。

真机验收时先记下当前 App 版本、登录、已配对的 Hub 和所选空间。打开应用设置，点「安装更新」并在系统中确认安装，重开后核对版本和上述状态，再切换到另一台 Hub 检查更新结果。覆盖升级取决于鸿蒙对当前安装包与新包的兼容性校验。[鸿蒙覆盖安装校验](https://developer.huawei.com/consumer/cn/doc/harmonyos-faqs-V5/faqs-app-debugging-32-V5)

### 查看执行电脑上的本机报告

打开会话，点 **改动** 可查看在线 Worker 上工作区的 Git Diff。点行号选择代码并写批注，可把文件路径、行号和代码片段加到原会话回复草稿。**报告** 集中列出本会话已共享的报告链接、Codex 可视化和报告文件。

Agent 回复里的 `localhost` 链接、本机文件路径和 Codex 可视化报告会自动变成可点击的链接。手机和网页通过 Hub 向原会话的 Worker 只读获取文件。Markdown 直接预览，里面的图片和文件链接也经 Hub 打开。文件需保存在该会话已共享的工作区。HTTP 报告需要本机服务仍在运行，Codex 可视化需要文件仍保存在 Worker 的 `visualizations` 目录。

需要从其他消息打开本机链接时，也可以在执行电脑上显式登记端口或路径前缀。以下命令在 Windows Worker 安装目录运行。

```powershell
.\agenttether-worker.exe report-share -url http://127.0.0.1:8790/
.\agenttether-worker.exe report-share -url http://127.0.0.1:8787/
```

加 `-disable` 可以移除显式登记，Worker 下次读取时会重新加载设置。手机可以只读查看报告正文、截图和日志。入口 20 分钟后失效，从会话重新点开即可。

回复草稿中的文字、模型和附件按登录及会话保存在设备本地。在同一浏览器站点或 App 里刷新、退出会话再回来都能恢复。点发送后，草稿进入原有发送队列。清除网站数据会清掉该站点的草稿。

### 空间和界面语言

手机和网页默认显示「全部」，可以查看所有空间的会话、项目、待审批和设备。切换到某个空间后，会按该空间筛选。普通派活使用目标电脑所在的空间。已有及新配对的电脑初始归到默认空间。移动电脑后，它的会话历史、项目和待审批记录随之显示在目标空间。每个浏览器或 App 会记住上次选择。

在「管理空间」中可以改名、移动电脑，并为当前登录设置空间通知。删除自定义空间时，电脑和会话会移到所选空间。各空间共用 Hub 登录和访问权限。两台 Hub 都支持空间后，会同步空间、电脑归属和通知偏好。

界面默认跟随系统。可在「设置 → 语言」选择英语、简体中文、繁体中文、日语或韩语。系统语言未收录时使用英语。

### 查看登录设备

手机和网页登录后，从「设置 → 登录会话」可直接查看其它登录设备和最近活动。在手机上断开其他设备时，在确认表单里输入 Hub 密码。修改密码可直接在「设置 → Hub 密码」填写当前密码和新密码。首次设置前使用部署时的管理员令牌。

## 从会话派活

在「派活」或「从本会话派活」中，先选电脑和执行 Agent，再点「模型」旁的「Agent 默认」，选择该电脑上可用的模型。Codex 还可选择支持的思考级别。点「应用设置」后仅对本次任务生效，切换电脑或 Agent 会恢复默认。使用此功能需同时更新 Hub 和 Worker。

打开 AgentTether 中的原会话，选择「从本会话派活」。原会话下方显示目标电脑、发起方和任务状态。任务完成后可在卡片里展开结果，或打开任务详情查看完整过程。执行过程需要你确认时，仍可从「待审批」处理。

在 Codex 里通过命令派活，可以把现有任务请求 JSON 传给 `agenttether-hub dispatch -hub https://你的管理地址 < task.json`。命令从环境读取 `AGENTTETHER_ADMIN_TOKEN`，并将 `CODEX_THREAD_ID` 作为 `originThreadId` 提交。直接调用管理 API 的脚本也可在 `POST /v1/admin/tasks` 的 JSON 中带上 `originThreadId` 或 AgentTether 的 `originSessionId`。来源会话需已同步，且与接收任务的电脑位于同一空间。

## 多 Bot 工作流

在 **设置 → 管理 Bot** 或 **派活 → 管理 Bot** 里选电脑和 Agent，添加或复制 Bot，设置角色、指令、记忆和必需的本机 Skill 目录名。每次使用 Bot 都会带上手填的记忆，请勿填写密钥。成员获得「使用 Bot」后可手选或匹配 Bot，同时获得「编排任务」后才能让电脑交接子任务。成员任务按账号和电脑权限加载本机 Skill。必需的 Skill 缺失或未授权时，Bot 不会启动。普通派活、Bot 交接和追问都按该电脑的「复用本机 Agent」权限执行，Bot 无需单独配置 API 密钥。

在 **自动匹配** 中按角色设置电脑默认值，也可只覆盖某个项目的个别角色。每个角色可选「自动交给」「先问我」「当前 Agent」。派活时选好项目、输入任务就能看到匹配结果。比如输入「需求评审」或单独粘贴 PR 链接，可命中对应的角色。手选 Bot 只影响本次。未匹配时由当前 Agent 处理，明确选择「当前 Agent」则本次不调用 Bot。

电脑上的 Agent 和 Skill 决定何时协作。在启用交接的任务中，可执行 `"$AGENTTETHER_WORKER" bot-request --role review --prompt "检查当前改动"`，在同一授权工作目录中等待结果并继续处理。交接需要确认时，手机可以临时改选其他已绑定的 Bot 或交由当前 Agent 继续。已配置管理端授权的外部脚本也能用 `agenttether-hub dispatch -role review` 配合原有任务 JSON 派活。请勿把 Hub 管理令牌传入 Bot 任务。

### 多机工作流

手机和桌面打开 **设置 → 多机工作流**，选择项目所在电脑和 Git 项目。为其他参与电脑指定同一仓库的本地项目，各自填写仓库相对目录。所有电脑都需要有初始基线提交。首次使用时确认同名项目，Hub 会记住参与电脑的对应关系。可在 **新建项目 → 添加文件夹** 登记已有仓库。

点 **选择 Bot**，选择模板或按顺序组合角色。每个阶段可多选 Bot。首个阶段及开发阶段要包含项目所在电脑的 Bot。不同电脑可并行，同一台电脑依次执行。多人开发需分别写明分工，Worker 在独立工作树中整合结果，冲突时停止。评审和测试使用同一个候选提交。返工后，两者都在新提交上重新验证。报告通过或确认缺陷时，如果缺少完整的 HEAD 哈希或与本轮候选提交不符，Worker 会停止工作流。

在 **管理 Bot** 中选择电脑、Agent、模型和可用的思考级别，可修改角色默认指令及补充 Skill 名称。Skill 名称随任务发送，请在对应电脑上提前安装。**项目默认与模板** 可保存团队、模板、指令和各 Agent 的默认模型。模型优先级从高到低为本次选择、Bot、项目、Agent 上报的默认值。预览时核对每个 Bot 的模型，缺失或不可用时须重新选择。

先更新 Hub 和 Worker。发起工作流的 Hub 根据上游结果推进阶段。评审或测试明确报告代码缺陷且有开发阶段时，可自动返工 0–3 次，默认最多 3 次。环境故障或缺少验证结果会停止流程。打开工作流查看每步结果和修订记录，最后在 **待审批** 中验收或提出修改意见。工作流不会自动推送代码或部署。

双 Hub 都升级并完成首次同步后，可以从任一入口选择当前空间里各台电脑的项目。手机连公网 Hub 时，也能给连着另一台 Hub 的 Worker 派活。切换入口后，在会话列表打开同一个工作流即可查看进度。两台 Hub 断联期间各自显示已收到的进度，恢复连接后补齐步骤和候选提交。重试原请求会沿用同一工作流和步骤 ID，Worker 根据本地回执去重。

## 双 Hub 高可用

两台 Hub 各自保存 SQLite。现有 Hub 作为备用 Hub，主动通过 HTTPS 连接主 Hub，双向同步会话、附件、任务和回执。Worker 优先连接主 Hub，主 Hub 掉线时切换到可访问的备用 Hub。

### 准备安装包

两台使用同一版本的 AgentTether。已有 GitHub Release 时，在主 Hub 电脑下载 `AgentTether-Setup.zip` 并解压。在现有 Hub 的机器上运行下面的命令导出地址。

```sh
./install.sh dual-hub prepare
```

把打印的 `Existing-Hub.env` 复制到主 Hub 电脑的解压目录，和 `install.sh` 放在一起。

GitHub 发布前，在现有 Hub 机器的源码目录生成私有安装包。打包机需要 Go、zip 和支持构建 Linux x64、arm64 镜像的 Docker Buildx。

```sh
./install.sh dual-hub package
```

把 `dist/AgentTether-Dual-Hub.zip` 私下复制到主 Hub 电脑。包内带现有 Hub 的地址、Windows 原生 Hub、预构建 Hub 镜像和预编译 Worker。Docker 安装时会按架构导入 Hub 镜像，并按需下载 Caddy 镜像。有多个 Hub 项目时，在 `prepare` 或 `package` 后加现有 Hub 的 Compose 项目名。

### Windows 原生安装主 Hub

宝塔 Nginx 与 Hub 在同一台 Windows x64 或 Arm64 电脑运行时，解压私有双 Hub 安装包（或在通用安装包中放入现有 Hub 的 `Existing-Hub.env`），双击 **Install-Primary-Hub.cmd**，确认 Windows 管理员提示，按提示填主 Hub 域名。计划任务 **AgentTether Primary Hub** 以 **SYSTEM** 身份在开机时启动，登录前即可提供服务。Hub 运行在系统会话 0，桌面没有运行窗口，异常退出后每分钟重试一次，最多 999 次。程序、配置、SQLite 数据和 Hub 自己写的 `hub.log` 默认位于 `%ProgramFiles%\AgentTether Primary Hub\Hub`，SYSTEM 和本机管理员可访问。若本机还需要新增 Worker，单独运行 **Install-Worker.cmd** 并使用 Worker 邀请。

双击安装器可以选目录。`-InstallDir "D:\AgentTether"` 选择安装目录，把程序、数据库、CA、令牌和日志放在 `D:\AgentTether\Hub`。目标需位于本机固定 NTFS 或 ReFS 卷，并允许 SYSTEM 和管理员管理私有数据。目标目录缺失时，安装器使用上级目录的继承规则创建空目录，通过权限检查后再迁移数据。数据盘根目录上的普通 `Modify` 可与安全的专用子目录共存。安装器只检查现有 ACL，目录和新增文件使用已有继承规则，原地升级保留现有目录及文件 ACL。安装位置记录和安装锁保存在 Program Files 中。以后升级时可省略位置参数。迁移或采用手工安装的 Hub 时，用 `-LegacyStateDirectory` 指定现有含 `hub.env` 的目录。升级时使用同一份备用 Hub 配置。

如果原生 Hub 已装在固定 NTFS 数据盘的公用目录下，可指定原路径并加 `-UpgradeOnly -KeepExistingPath` 原地升级。SYSTEM 开机任务先从 Program Files 下受保护的副本启动，再核对原目录身份并读取同一份 Hub 配置，程序安装位置和运行数据仍在原目录。安装器只检查 Hub 本身现有权限。运行时会持有路径上的目录句柄，如需重命名父目录本身，应先停止 Hub。

**只迁移主 Hub 数据库。** 已安装 Windows 原生主 Hub 时，在解压的双 Hub 安装包目录中以管理员身份运行 `.\Install-Primary-Hub.cmd -UpgradeOnly -DatabaseOnSystemDrive`。Program Files 必须位于本机 NTFS 系统盘。安装器会短暂停止主 Hub，将 SQLite 数据库复制到 `%ProgramFiles%\AgentTether Primary Hub\database-*` 并校验，保留原库供回滚。程序、配置文件和日志位置不变。后续升级以 `hub.env` 中 `AGENTTETHER_DB` 指向的当前库为准，每次保留上一份副本，请预留磁盘空间。

使用默认端口时，在宝塔给这一个域名配置 HTTPS `9001` 和证书，把整个站点反代到 `http://127.0.0.1:18081`。启用 WebSocket，保留原始 Host（`$http_host`），并设置 `client_max_body_size 32m;`。本机管理台是 `https://localhost:18443`。用生成的激活文件按下文激活备用 Hub。

**已有主 Hub。** 先记录现有设备 ID、历史会话和 `/v1/app/hub-pair/status` 的 `id`。暂时将该域名设为维护状态。已有 Windows 原生安装时，在维护窗口从新解压的目录运行 **Install-Primary-Hub.cmd**。安装器会识别旧版直接启动 exe 的任务和通过 `start-hub.cmd` 启动的任务，停稳后迁移数据库及 SQLite 恢复文件、管理 CA、令牌和集群密钥，沿用域名与原端口。原用户目录保留，已有机器级安装则冷备份到 `previous-*`。安装器会核对原 Worker 身份、主 Hub 角色、系统会话和两个回环监听端口。新版启动失败时会恢复原安装和计划任务，并打印失败目录。已配对的 Worker 可直接重连。

**从备用 Hub 发起升级。** 在 Windows 主 Hub 用包含升级组件的安装包完成一次管理员安装。升级组件以系统计划任务运行，定期通过现有主备配对向备用 Hub 报告版本。备用 Hub 的「设置 → 升级主 Hub」显示主 Hub 是否已就绪、有无新版及升级结果。主 Hub 主动领取请求，校验签名、压缩包摘要和版本，再调用原安装器升级。新版启动校验失败时，安装器恢复冷备份和原计划任务。

发布端生成独立的签名密钥，构建备用镜像及 Windows 安装包时通过 `AGENTTETHER_PRIMARY_RELEASE_PUBLIC_KEY` 固定公钥。签名包的顶层目录为 `AgentTether-Windows-Primary-Hub`，包含完整的 `scripts` 和 `hub-native`。升级组件会传入本机保存的备用 Hub 配置。以下命令生成签名清单和按摘要命名的 ZIP。将发布目录只读挂载到备用 Hub，并在备用机设置 `AGENTTETHER_PRIMARY_RELEASE_DIR=/primary-releases`。签名私钥保存在发布机。

```sh
go run ./cmd/agenttether-hub primary-release keygen -key /secure/primary-release.key
go run ./cmd/agenttether-hub primary-release publish -key /secure/primary-release.key \
  -package AgentTether-Windows-Primary-Hub.zip -version 0.3.48 -dir dist/primary-releases
```

旧主 Hub 使用安装包的 Docker + 宝塔单域名模式时，在 PowerShell 将 `$c` 设为实际的旧主 Hub 容器名。执行 `docker stop $c` 后，备份完整的容器 `/data`、旧部署配置目录和宝塔站点设置。在新解压目录运行以下命令。

```powershell
.\Install-Primary-Hub.cmd -FromDockerContainer $c -PublicPort 9001
```

导入器核对原主备身份和公网地址，将 SQLite 及其日志、管理 CA、原管理令牌和配对密钥迁入全新的 Windows 数据目录。原容器和数据卷保留。若目标目录已有数据，先确认哪份在使用。核对本机的集群 ID、设备和会话后恢复公网入口。恢复流量前若需回退，停止并禁用新任务，再启动原容器。恢复流量后须保留并核对两台 Hub 的最新数据及同步进度，再决定回退方案。

### 安装主 Hub 和 Worker

以下步骤适用于 Docker 部署。

1. 准备一个域名，指向主 Hub 的公网 IPv4。标准端口按[公网直连 Hub](#公网直连-hub)配置。高端口可以使用[自带证书](#使用自定义公网-https-端口)或[现有宝塔反代](#复用宝塔或-nginx)。
2. 解压安装包，启动 Docker。在解压目录运行 `./install.sh dual-hub`。Windows 双击 **Install-Dual-Hub.cmd**，提前启动 Docker Desktop 并开启 WSL 集成。macOS 也可以双击 **Install-Dual-Hub.command**。
3. 按提示填主 Hub 的域名。新 Worker 在想接入的那台 Hub 的「设备 → 添加电脑」生成安装命令，粘贴到 Worker 电脑的安装窗口。已有配对时，在邀请提示处按回车沿用。

主 Hub 的公网 HTTPS 地址供手机、Worker 和备用 Hub 同步共用。新版安装包支持从两台 Hub 中任选一台完成首次配对，设备登记会同步到另一台。

若 Worker 在局域网无法通过公网域名访问主 Hub，可将这个域名在本地解析到内网地址，连接时继续使用 HTTPS 域名。

#### 使用自定义公网 HTTPS 端口

以公网 `9001` 为例，把路由器的 TCP `9001` 转发到主 Hub 电脑的 TCP `9001`。准备 Hub 域名的公网 TLS 证书链和对应的私钥。有现成证书就复用，也可以用 DNS-01 验证签发。[DNS-01 说明](https://letsencrypt.org/docs/challenge-types/#dns-01-challenge)

```sh
AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=9001 \
AGENTTETHER_SETUP_PUBLIC_CERT=/path/to/fullchain.pem \
AGENTTETHER_SETUP_PUBLIC_KEY=/path/to/privkey.pem \
bash ./install.sh dual-hub
```

安装窗口里的域名填纯主机名。脚本会给公网 HTTPS 地址加上 `:9001`。安装包在公网只发布 `9001`，在主 Hub 电脑使用本机管理 HTTPS 地址。证书续签后，用更新的证书链和私钥重跑同一命令。

#### 复用宝塔或 Nginx

已有宝塔 Nginx 在主 Hub 电脑运行时，把公网 TCP `9001` 转发到这台电脑的 TCP `9001`。证书由宝塔管理。在新安装包的解压目录运行下面的命令。

```sh
AGENTTETHER_SETUP_EXTERNAL_PROXY=1 \
AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=9001 \
bash ./install.sh dual-hub install --hub-only
```

如果同一台 Windows 或 macOS 电脑还需要安装 Worker，使用 `bash ./install.sh dual-hub` 并按提示配对。

在宝塔的「网站 → 反向代理」建一个站点，使用 `listen 9001 ssl;`，所有路径都转给 `http://127.0.0.1:18081`。启用 WebSocket，保留原始 Host（`$http_host`），并将 `client_max_body_size` 设为 `32m`，以容纳附件和双 Hub 同步请求。[宝塔反向代理配置](https://docs.bt.cn/user-guide/site/reverse-proxy)

上面的本机地址适用于运行在 Hub 宿主机上的 Nginx。此模式新装的管理台默认使用 `https://localhost:18443`，安装器打印供本机浏览器信任的私有 CA 路径。激活双 Hub 前，从外网验证该域名的 `/v1/workers/identity` 能返回 Hub 标识。

### 激活双 Hub

把安装生成的 `dist/Dual-Hub-Activation.env` 私下复制到备用 Hub 主机。这份文件包含配对密钥。在备用 Hub 的部署仓库运行。

```sh
./install.sh dual-hub activate /path/to/Dual-Hub-Activation.env
```

命令会先检查主 Hub 的公网 HTTPS 入口，再用现有 Compose 项目、覆盖文件和数据卷重启备用 Hub。源码部署会在需要时从更新后的仓库构建兼容镜像。使用发布镜像部署时，先换成支持当前主备配置的 Hub 镜像。首次同步会把原有会话和附件复制到主 Hub。Worker 重连后会获知主 Hub 地址。

`AGENTTETHER_CLUSTER_ROLE` 表示本机角色，取值为 `primary` 或 `standby`。`AGENTTETHER_CLUSTER_PRIMARY_HUB_URL` 和 `AGENTTETHER_CLUSTER_STANDBY_HUB_URL` 分别是主 Hub 和备用 Hub 的连接地址。网页与 Hub 使用同一个地址时会复用该地址。`AGENTTETHER_CLUSTER_HUB_IDENTITY` 保留原有配对使用的 Hub 身份。新版脚本可以读取旧激活文件，重跑安装时会更新字段名。

### 手机接入和接管验证

两边在线时，在已登录的手机网页点 **设置 → 配对另一台 Hub**，并在同一浏览器各打开一次。鸿蒙浏览器支持自动切换，鸿蒙 HAP 可手动切换。

验证时保持电脑和 Worker 运行，只停主 Hub 容器。打开备用 Hub，确认 Worker 重连并能接到测试任务。恢复主 Hub 后，用同一任务 ID 检查两边的同步结果。两台 Hub 都能查看自己已同步的历史。

## 发布到 GitHub

### 滚动测试版

在装有 Swift 6 和 macOS SDK 的 Mac 上，从已推送的 `master` 干净工作区运行。需要 Python 3.9+、Git、具备仓库写权限的 GitHub CLI、Go 1.26+、Docker、Bash、tar、zip 和鸿蒙命令行工具。设置 `JAVA_HOME` 与 `DEVECO_SDK_HOME`，将 JDK 和 `hvigorw` 加入 PATH。还需要 Android SDK Build Tools 的 `aapt` 和 `apksigner`，以及能触发 Actions 并返回运行链接的新版 GitHub CLI。设置 `AGENTTETHER_ANDROID_KEYSTORE` 和 `AGENTTETHER_ANDROID_PASSWORD_FILE`，分别指向固定的测试密钥库（别名 `agenttether`）和存放密钥与密钥库共用密码的文件。使用仓库外的绝对路径，分别妥善备份。同一时间只运行一个发布任务。

```sh
python3 scripts/publish-beta.py --publish
```

脚本通过 GitHub Actions 构建 Android 和 iPhone 包，在本机签署 APK，并构建三种桌面客户端。可传入 `--mobile-run ID` 复用同一提交、同一构建号的成功任务。去掉 `--publish` 只构建到 `dist/beta-<构建号>/`。首次从 110 开始，以后根据已发布的最高构建号递增。脚本将构建号写入 APK、IPA、鸿蒙工程和 HAP，Hub 与 Worker 使用 `0.3.<构建号>`。测试期始终复用同一条预发布及 `v0.1.0-beta` 标签，标签指向本次源码，校验上传文件后清理旧附件。下载时请核对构建号和校验值。

### Hub 正式版

推送 `v0.3.40` 这样的版本标签后，GitHub Actions 会构建 Linux x64 和 arm64 的 Hub 镜像并推到 GHCR，同时把 `AgentTether-Setup.zip` 附到 GitHub Release。安装包使用这次构建的镜像摘要。[发布工作流](.github/workflows/release.yml)

首次发布后，在 GitHub Packages 把镜像设为 **Public**，用户就能直接拉取。[GitHub Packages 可见性设置](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility)

工作流目前生成的 Worker 未做平台发布签名。对外分发时，给 Windows Worker 签名，并给 macOS Worker 签名和公证。需要内置 Worker 更新验签公钥时，设置 GitHub Actions 仓库变量 `AGENTTETHER_WORKER_RELEASE_PUBLIC_KEY`。
