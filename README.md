# AgentTether

**English** · [简体中文](README.zh-CN.md) · [繁體中文](README.zh-TW.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · [Español](README.es.md) · [Português (Brasil)](README.pt-BR.md)

Run coding agents on your Windows, macOS or Ubuntu Desktop machines and follow their work
from a browser or phone. AgentTether lets you read live sessions, send tasks,
answer questions and review approval requests through a self-hosted Hub.

[Install](#local-start) · [From source](#quick-start-from-source) · [Updates](#how-updates-work) · [Deployment options](#choose-a-connection) · [Pair a computer](#pair-and-authorize-a-computer) · [Mobile clients](#web-ios-android-and-harmonyos-next) · [Tests](#verification) · [MIT license](LICENSE)

<a id="local-start"></a>

## Start a local Hub and Worker

New Workers sync past and new local Agent sessions by default. Only the owner can see them by default. Under **Sharing and users**, grant local session viewing, control and approval separately. Control and approval require viewing. Project-specific grants exclude sessions without a matching project ID. To opt out, deselect session sync in **Devices → Add computer** or use `-observe-agents=false` with `install` or `pair`.

**Windows quick start** — Download `AgentTether-Start-<build>.cmd` from the [rolling beta](https://github.com/tangfengsh/AgentTether/releases/tag/v0.1.0-beta), verify its checksum and double-click as a regular user. It checks the Setup ZIP, starts a loopback-only Hub on port 19443 and opens the console. Use the admin token from the displayed hub.env and the local CA under admin-tls/root.crt. Paste the one-time command from Devices → Add computer into the launcher. Keep the Hub window open. Reopening the same launcher reuses data in `%LOCALAPPDATA%\AgentTetherQuickStart\data`. Already have a Hub? Use Devices to add just the Worker.

**macOS local Hub + Worker** — For builds with `AgentTether-Start-macOS-<build>.zip`, verify the checksum, extract the entire ZIP and double-click `Start.command`. It runs on Apple silicon and Intel without Docker. The Worker pairs with `https://localhost:19443` and may prompt for Keychain access. Use the admin token in the indicated `hub.env` to sign in. The local CA is under `data/admin-tls/root.crt`. This loopback-only setup does not start at login. Ctrl+C stops both processes. Restarting reuses `~/Library/Application Support/AgentTetherQuickStart`. macOS may block the unnotarized beta. For an existing Hub, use the client below.

**Ubuntu desktop local Hub + Worker** — For builds offering Ubuntu startup packages, verify the matching checksum and replace `BUILD` with the build number. Supported architectures are amd64 and arm64.

```bash
sudo apt install "./AgentTether-Start-Ubuntu-$(dpkg --print-architecture)-BUILD.deb"
```

Open **AgentTether Local** from Applications as a regular user with an unlocked GNOME keyring. The Worker pairs with `https://localhost:19443`. Terminal shows the locations of the admin token and local CA. Ctrl+C stops both processes. The default data directory is `~/.local/share/AgentTetherQuickStart`. This package runs in the foreground. On headless servers use the native Hub instructions below.

## Download a client

[Open the rolling beta downloads](https://github.com/tangfengsh/AgentTether/releases/tag/v0.1.0-beta) and match the build number to the SHA-256 list.
If you already have a Hub, choose a client below. To host a new Hub, use the [setup ZIP](#quick-start-from-source).

| Platform | Download | How to start |
| --- | --- | --- |
| Windows | Windows ZIP | Extract everything, set the HTTPS address in `hub-url.txt` and launch the x64 or ARM64 EXE. Requires WebView2. No Authenticode signature. |
| macOS 13+ | macOS ZIP | Extract the universal app for Intel and Apple silicon. It has an ad hoc signature and no notarization. Gatekeeper may block it. |
| Linux | Linux DEB | On Debian or Ubuntu with WebKitGTK 4.1, run `sudo apt install ./AgentTether-Linux-<build>.deb` with the actual filename. Launch AgentTether from Applications. |
| Android ARM64 | Android APK | Open the beta-signed APK and confirm installation. Keep the same signing key for upgrades. |
| iPhone | iPhone IPA | Unsigned device build. Requires signing and provisioning with your Apple developer account. |
| HarmonyOS NEXT | Harmony HAP or project ZIP | Sign the HAP for your device or open the project in DevEco Studio and build with your own signing profile. |

The macOS and Linux apps open the web console in a dedicated WebKit window.
Enter a trusted HTTPS Hub address or paste the one-time desktop pairing link.
The Hub certificate must be trusted by your system. These clients do not include
the Windows notification and updater integrations. For immediate access on
a phone without a signing profile, pair a browser.

## Quick start from source

[Download the beta installer](https://github.com/tangfengsh/AgentTether/releases/download/v0.1.0-beta/AgentTether-Setup.zip) · [Client downloads and SHA-256 checksums](https://github.com/tangfengsh/AgentTether/releases/tag/v0.1.0-beta)

The beta ZIP includes native Hub and Worker binaries. For a local Hub without
Docker on macOS or Linux, extract the ZIP and run `bash ./install.sh hub native`
from the setup folder. Keep the terminal open. For the Docker launchers below
you can use either the beta ZIP or the source ZIP.

Start Docker with Compose v2.24.4 or newer. The installer uses Bash, OpenSSL
and curl. On Windows, enable Docker Desktop integration for your default WSL
distribution. The first run downloads dependencies and builds the Hub locally.

**Double-click install** — [Download the source ZIP](https://github.com/tangfengsh/AgentTether/archive/refs/heads/master.zip),
extract it to a folder you plan to keep, then run the launcher for your computer.

| Platform | Local Hub launcher |
| --- | --- |
| macOS | Double-click `Install-Local-Hub.command`. |
| Windows with WSL | Double-click `Install-Local-Hub.cmd`. |
| Linux or a terminal | Run `bash ./Install-Local-Hub.command` from the extracted folder. |

**One command with Git** — Run this in Bash for a new installation on macOS,
Linux or Windows with WSL.

```bash
git clone --depth 1 https://github.com/tangfengsh/AgentTether.git && bash AgentTether/Install-Local-Hub.command
```

Both methods bind the console to this computer only. Keep the installation folder
and its hidden `.agenttether/` directory. Use the original deployment command for
an existing LAN, public or dual Hub.

1. Open the private console at `https://localhost:8443` on the Hub host.
   The installer prints the address and the paths to the local CA and admin token.
2. In **Devices → Add computer**, generate a one-time invitation. Install the
   Worker under the account that will run the agent and authorize a project.
3. Open a session to follow progress or dispatch a task. For a phone or a
   Worker on another machine, first choose a [reachable Hub address](#single-hub-quick-start).
   A phone can use the browser client without installing an app.

Keep the admin console private. Never share the contents of `.agenttether/`,
installation invitations, pairing QR codes or signing keys in issues or logs.

## How updates work

| Component | Where updates come from |
| --- | --- |
| Local Hub built from Git | In the original `AgentTether` folder, run `git pull --ff-only && bash ./Install-Local-Hub.command`. This rebuilds the Hub and briefly interrupts access. |
| Local Hub from the source ZIP | Back up the deployment. Extract the new source over the original folder, keep `.agenttether/` and rerun the launcher. |
| Browser and home screen shortcut | Reopen the console after updating the Hub to load the new web client. |
| [HarmonyOS local build](#github-releases-for-local-builds) | The app checks GitHub Releases directly. On an update prompt, choose whether to download the HAP. Installation depends on signing and device eligibility. |
| Android, iPhone, macOS and Linux beta clients | Download each new build manually from the rolling beta release. |
| [Worker](#manage-signed-worker-updates) and [Windows desktop](#windows-desktop-console) | The connected Hub serves signed releases configured by the operator. |

The Hub does not download GitHub HAPs in advance. Publishing source changes
alone does not trigger an app update. A maintainer must publish a matching
HarmonyOS release asset. If you only need mobile access, use a phone browser.

## Project layout

| Component | Role |
| --- | --- |
| [Hub](cmd/agenttether-hub) | Serves the console, coordinates tasks and stores session history. |
| [Worker](cmd/agenttether-worker) | Runs agents on authorized computers using local projects and tools. |
| [Web, iOS and Android](frontend) | Provides the Expo console for sessions, tasks and approvals. |
| [HarmonyOS NEXT](harmony) | Opens the console in ArkWeb and adds scanning, dictation and notifications. |
| [Windows desktop](cmd/agenttether-desktop) | Connects to a Hub through a dedicated WebView2 window. |
| [macOS and Linux desktop](desktop) | Opens the console with WKWebView or WebKitGTK. |

## Hub sharing

In **Connect a phone** or **Pair the desktop app**, choose the Hub owner or an existing member. Owner codes grant full access and are for your own devices only. A new member code replaces that member’s unused invitation. Check the name before confirming. In **Sign-ins**, you can see who signed in and disconnect a single device.

Owners and shared members can use **Settings → Switch to another Hub**. On Windows, use **Manage saved Hubs** to add or rename connections. The native app keeps the most recent connection as the startup default in secure storage. The primary and standby appear together when they are paired and use the same account. An owner login and a shared member login stay separate. Browser bookmarks and cookies stay on each origin. Use different hostnames for independent Hubs because cookies are shared between ports on the same host. Removing a bookmark does not revoke the remote login.

On a paired Hub, **Use standby connection** and **Return to primary connection** change the address for the same Hub. **Switch to another Hub** opens a separate set of computers and sessions.

Under **Settings → Sharing and users**, invite a trusted member to the whole Hub (including future Workers) or selected Workers. Choose registered projects, Agent permissions, Git operations and Skills. Per-Worker restrictions can narrow these permissions. Invitations expire after ten minutes and work once. The member needs only the client. Existing owner sessions and Worker pairing stay in place.

Shared members use the same dispatch form as owners. It selects an available computer and shows authorized projects, Agents, models and Git options. When several projects are available, search for one by name.

- Upgrade the Worker and both nodes of a pair before enabling sharing. Manage members and submit tasks on the primary. The standby checks the primary before serving member data and refuses access if it cannot verify the grant. Owner failover continues independently. Editing permissions invalidates existing assignments and requests that unfinished jobs stop. Workers recheck every 15 seconds during execution and before managed Git operations. Completed external actions cannot be undone by revocation.
- The Hub owner can read all sessions on that Hub. Open **Member tasks** to see task counts across the Hub and filter conversations by creator. Members see their own tasks in currently authorized projects by default. Viewing, controlling and approving other members’ tasks require separate grants. Personal spaces and archives change only the member’s view. They do not hide work from the owner.
- Members can search history and review changes in a completed task’s checkout. Older tasks without a recorded checkout may have no diff. After upgrading the Hub and Worker, member follow-ups resume the same Codex or Claude Code session in its original checkout. Staged, unstaged and untracked changes stay in place. Follow-ups do not repeat pulls, commits, pushes or PR creation. For legacy tasks without native history, the first follow-up can use conversation excerpts in the existing checkout. If the checkout is missing, the Worker stops.
- Each task clones committed Git content into a separate directory under `shared-tasks` next to the Worker configuration. Select remote fetch to start from the default branch of origin. Changes remain on the Worker. The owner confirms the member’s author and committer name and email. Local Git authentication is the default. Personal HTTPS tokens are held in primary memory for up to eight hours for a matching origin, with no fallback. Only new task branches can be pushed. Draft PRs require GitHub and `gh`.
- Grant **Reuse this computer’s agent** only to trusted members. After updating both Hub and Worker, a member can use the computer’s ChatGPT sign-in for Codex without a separate API key. These tasks count toward that account’s usage limits. The Worker checks the grant for this computer and turn before each login or refresh. It uses a private, in-memory connection to Codex and keeps the login file and refresh token out of the task profile and Hub. This requires a Codex version that supports externally managed ChatGPT sign-in. An existing Codex API key still takes precedence. Claude Code continues to use its configured provider settings.
- Allow named local Skills, installed Hub Skills or member Markdown Skills separately. Member Skills and task history are stored on the Hub and replicated to its peer. Hub and Worker administrators are trusted.
- An independent checkout and task home do not sandbox processes running under the same OS account. Project code, Agent tools and Skills may access resources available to that account. For untrusted workloads use a dedicated restricted account or isolated Worker. Avoid granting reusable credentials to untrusted code.

## Phone session tools

Update the Hub, Worker and client together. In Recent sessions, hold a row or open **⋯ → Organize session** to pin, star, rename, hide or mark it unread on this device. Search titles and older messages in History. **Find messages** jumps to a particular result. Quote a passage into a draft, or type `/` to pick a saved prompt or a Skill reported by that computer. Shortcuts can cover one project or all projects under this login.

In a replyable local session, open **⋯ → Message queue** to add, reorder, edit or merge up to 30 text prompts. Press **Start sending in order** and keep this Hub in the foreground. Each next prompt waits for a successful turn. Editing, a failed turn or an uncertain receipt pauses the queue. Review the send history before resuming. Use **Send** for attachments. Drafts, shortcuts and queued prompts can contain private data. Use a trusted device.

**Settings → Sessions across Hubs** combines recent sessions and pending decisions from saved iOS and Android logins. Each account on a paired Hub appears once. Browsers keep logins separate by site. Use **Settings → Notification categories** to opt into local results, or mute one session. **Usage snapshot** shows the last limits reported by that Codex session, when available.

For Hub owners, **⋯ → Project files** lists files under the session directory of a registered project that accepts tasks. Search by name, open or download a text file or supported image up to 1 MiB, or type `@` to reference a path. Hidden and sensitive paths and symbolic links are excluded. Use only projects whose contents you trust the owner to read.

**Separate terminal** is off by default. Enabling it gives Hub owners a new shell with the Worker's OS account privileges, including access outside the project. Closing the panel requests shutdown. Ten minutes without input ends the session. **Web preview** needs Chromium or Chrome on the Worker. It renders a shared loopback page in a separate browser using GET within the shared path. Share only trusted read-only endpoints. Switch between mobile and desktop, tap, scroll, type, or annotate a screenshot. A marked image is added to the reply as a new PNG for review before sending.

Run only the commands for the features you want on the Worker. Replace `repo` and the URL with your project ID and local service. On Windows use `agenttether-worker.exe`. Omit `-enable` to disable the terminal. Append `-disable` to the second command to revoke the page share.

```sh
agenttether-worker project-terminal -id repo -enable
agenttether-worker report-share -url http://127.0.0.1:8790/
```

## Windows desktop console

On Windows, click the Hub name next to AgentTether or press **Ctrl+Shift+H**. The list shows names, accounts and full addresses. The app remembers the last Hub and keeps the address from `hub-url.txt` available. Add or rename entries in **Settings → Manage saved Hubs**. If the page fails to load, press **Alt+Space** and select **切换到其他 Hub**.

The portable desktop app embeds the Hub console using Microsoft WebView2
Runtime. It stores its Hub login in the app's own WebView2 data directory.
Owners and shared members can open **Settings → Desktop app** to check for
updates from their Hub. Choose **Install and restart** to install a verified
update. This affects only your Windows client. If the app has no update channel,
choose **Download desktop package**, exit the app and replace only the executable
for your architecture. Keep `hub-url.txt` and your certificate. Subsequent updates
can be installed in the app.

If installation or restart fails, download the repair tool from **Settings → Desktop app**. Close all desktop windows, run `AgentTether-Upgrade.exe` and select the original app. If the tool is unavailable, use the desktop ZIP and replace only the matching executable. Keep `hub-url.txt` and `hub-cert.pem` if present.

**Settings → Desktop notifications** is off by default. Enable it to receive
Windows notifications while the app is in the background or minimized.
Notifications respect space preferences and cover pending approvals, questions,
and results from tasks dispatched in this desktop window. Click a notification
to open its conversation.

1. Extract `AgentTether-Windows-Desktop.zip` to a folder of your choice, such as
   `D:\soft\AgentTether-Desktop`. Keep `hub-url.txt` beside the executable.
2. Double-click **`AgentTether.exe`** on Intel or AMD x64 Windows. Use
   **`AgentTether-arm64.exe`** on ARM64 Windows.
3. In a signed-in Hub management page, go to **Settings → Pair the desktop app**.
   Generate and copy the one-time link, then paste it into the desktop app and
   confirm. The app opens maximized and remembers its login. Click the current
   space name to switch spaces, create a space, or manage its Workers.

Set the Hub HTTPS address in `hub-url.txt`. In **Settings → Pair the desktop app**,
select the address shown in Windows before generating the link. The public
address is selected by default when configured. Only the management address
supports password login. Include the
port if needed and reopen the launcher after changing the file. To update from
a new ZIP, close the launcher window and retain your existing `hub-url.txt`.

To build the portable ZIP from source, run this from the repository root with
Bash, Go 1.26+ and `zip`. Replace the example with your Hub address.

```bash
./scripts/package-windows-desktop.sh https://hub.example.com:8443
```

Self-hosted releases can use `desktop-release keygen` and `desktop-release
publish` on the Hub CLI. Use a dedicated desktop signing key. Build with the
public key in `AGENTTETHER_DESKTOP_RELEASE_PUBLIC_KEY` and publish the Windows
executables with their `AGENTTETHER_DESKTOP_VERSION`. Serve the resulting JSON
files and content-addressed binaries under `desktop-releases/` in the Hub web
directory. In a Hub pair, serve the same files on both nodes. Keep the private
signing key on the release machine.

The script writes `dist/AgentTether-Windows-Desktop.zip`.

For a private Hub with a self-signed server certificate, pass the Hub's public
server certificate as a second argument. The launcher checks that certificate
when WebView2 connects to the configured origin. Keep the resulting `hub-cert.pem`
with `hub-url.txt`. When the Hub renews its certificate, replace this copy with
the renewed public certificate from the Hub.

## Install the Hub or Worker

For a prebuilt installation, choose a Hub release with **AgentTether-Setup.zip**
on the [Releases page](https://github.com/tangfengsh/AgentTether/releases).
Extract it and open the folder containing `install.sh`. If no setup ZIP is
available, use the [source install](#quick-start-from-source) above. Stable setup ZIPs pin the Docker image. The beta ZIP includes native binaries
and builds the Docker image locally. The source ZIP omits the native binaries.

### Single Hub quick start

| Deployment | Where to run it | Start command |
| --- | --- | --- |
| Native foreground Hub | macOS or Linux, extracted package | `./install.sh hub native` |
| Native foreground Hub with a custom data drive | Windows x64, PowerShell | `.\hub-native\agenttether-hub-windows-amd64.exe local -dir "D:\AgentTetherData" -port 19443` |
| Docker, local access | Hub host | `./install.sh hub local` |
| Docker, LAN access | Hub host, substitute its LAN IPv4 | `AGENTTETHER_SETUP_PRIVATE_IP=192.168.1.20 ./install.sh hub local` |
| Docker + private Tailscale for phones and Workers | Hub host joined to the tailnet | `./install.sh hub tailscale` |
| Public VPS hosting the Hub | VPS with DNS and inbound TCP 80/443 | `./install.sh hub public hub.example.com hub.example.com` |
| DDNS or VPS behind an existing HTTPS reverse proxy on 9001 | Hub host running the proxy | `AGENTTETHER_SETUP_EXTERNAL_PROXY=1 AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=9001 ./install.sh hub public hub.example.com hub.example.com` |
| VPS relaying phone traffic to a private Hub | VPS first, then private Hub | On the VPS run `./install.sh hub relay relay.example.com`. Privately copy the generated `.agenttether/relay/relay.invite` to the Hub and run `./install.sh hub connect ./relay.invite`. |

Docker setup prints the administrator URL, CA and token file locations. The Tailscale recipe needs the host's `tailscale` CLI, Python 3, MagicDNS, tailnet HTTPS and an available Serve endpoint on port 443. Pair phones and Workers at the node's HTTPS address after signing in at the private admin console. Keep the current addresses of existing Serve/Funnel installations. [Tailscale Serve](https://tailscale.com/docs/reference/tailscale-cli/serve)

DDNS needs inbound connectivity and router port forwarding. For port 9001, configure the existing HTTPS proxy to forward to `http://127.0.0.1:18081`, preserve the Host header including the port, and enable WebSockets. Behind carrier-grade NAT, use Tailscale or a public VPS relay. A phone relay still requires Workers to have their own LAN or tailnet route to the Hub.

### Dual Hub quick start

For an existing primary that already lists the standby's addresses, **Settings → Pair primary and standby** opens a ten-minute pairing window. Run `./install.sh dual-hub join https://hub.example.com PROJECT` on the Docker standby. Compare the six-digit code in the primary's private management console and approve it. The standby retrieves the encrypted settings over HTTPS, starts synchronization, and verifies both Hub roles. The current Windows primary installer supports an in-place `-UpgradeOnly` upgrade. The file-based commands below also cover preparing a new primary. For a manually managed Compose installation, keep using the generated pair environment file and `compose.cluster.yaml` on subsequent deployments.

Use a **Tailscale standby with a VPS primary**, or a **Tailscale standby with a DDNS primary**. Each machine keeps its own database. Start on the existing Docker Hub. For a new standby, use the single Hub Tailscale command above first. The standby container must be able to reach the primary's public HTTPS address.

| Step | Machine | Command or file |
| --- | --- | --- |
| 1. Export current endpoints | Existing Docker Hub, the future standby | Run `./install.sh dual-hub prepare`. Copy `.agenttether/Existing-Hub.env` privately to the root of the new primary's setup package. |
| 2A. VPS or DDNS with direct HTTPS | New Docker primary with DNS and inbound TCP 80/443 | `./install.sh dual-hub install --hub-only ./Existing-Hub.env hub.example.com` |
| 2B. DDNS or VPS with an existing proxy on 9001 | New Docker primary | `AGENTTETHER_SETUP_EXTERNAL_PROXY=1 AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=9001 ./install.sh dual-hub install --hub-only ./Existing-Hub.env hub.example.com` |
| 2C. Native Windows at boot, with an existing HTTPS proxy | New Windows primary, PowerShell | `.\Install-Primary-Hub.cmd -Domain hub.example.com -PublicPort 9001 -InstallDir "D:\AgentTether"` |
| 3. Activate | Copy `dist/Dual-Hub-Activation.env` privately from the primary to the standby setup directory | On the **standby**, run `./install.sh dual-hub activate ./Dual-Hub-Activation.env`. |

Pick one option in step 2. If multiple Compose projects run on the standby, append its project name to both `prepare` and `activate`. The standby initiates each synchronization exchange and transfers changes in both directions. For a standby with a public phone Funnel on 443 and a private Worker Serve endpoint on 8443, test the latter from the tailnet and test its LAN address on the standby LAN. An unauthenticated 401 from `/v1/app/me` confirms that the phone endpoint requires login. Preserve the exported URLs and ports. If Docker cannot start the activation check, inspect the standby container health log. Older containers can accumulate orphaned HTTPS probe processes. Recreate the Hub service during maintenance using the original Compose project, environment, volumes and image to apply `init: true`.

After activation open `/v1/app/hub-pair/status` on both **phone** endpoints. Compare the pair `id` and check that `node` is `home` (primary) and `office` (standby). Create a test space on one Hub, rename it on the other and check the first Hub for the change to confirm two-way synchronization. Existing Workers retain their pairing. For a new Worker, generate an invitation in **Devices → Add computer**, then run `Install-Worker.cmd` on Windows or `./install.sh worker` on macOS.

### Native single Hub

Use the general release ZIP. On Windows Arm64 replace `amd64` with `arm64` in the executable name above. macOS and Linux also accept `./install.sh hub native -dir "/path/to/hub-data" -port 19443`. The foreground Hub creates `hub.env` on first start. Trust `admin-tls/root.crt` and sign in at `https://localhost:19443` with `AGENTTETHER_ADMIN_TOKEN` from that file. The default data path is `.agenttether/native` inside the extracted directory. Point upgrades and restarts at the original data directory and retain the original port. Existing manually configured services can continue to use `--env-file`.

To run from source, build with Go 1.26+ using `go build -o agenttether-hub ./cmd/agenttether-hub` (add `.exe` on Windows). Run `npm ci` and `npm run build:web` in `frontend` with Node.js 24. Set the web directory to `frontend/dist`. Omit `AGENTTETHER_WINDOWS_WORKER_ZIP` if you have no Worker download archive. From the repository root, use the built binary to generate a token and load the same settings file.

### Choose local service ports

Choose the local ports first. The native Hub binds them directly. The Docker installer publishes the selected host ports to the container. A local reverse proxy forwards requests to the host loopback address. Workers initiate connections to the Hub.

| Purpose | Native Windows primary | Docker setup scripts |
| --- | --- | --- |
| Private admin HTTPS | `-AdminPort`, default `18443` | `AGENTTETHER_SETUP_ADMIN_PORT`, default `8443` or `18443` with an external proxy |
| Local HTTP proxy target | `-ProxyPort`, default `18081` | `AGENTTETHER_SETUP_PROXY_PORT`, default `18081` |
| Proxy target for an optional separate Worker hostname | Workers share the primary hostname | `AGENTTETHER_SETUP_WORKER_PROXY_PORT`, default `18082` |

For a manual deployment using the base `compose.yaml`, set `AGENTTETHER_PORT=19081` in the project’s `.env` and run `docker compose up -d`. The host listens on `127.0.0.1:19081` and forwards to port `8080` inside the container. With the external-proxy installer, use `AGENTTETHER_SETUP_PROXY_PORT` from the table.

With an external proxy, `-PublicPort` (native Windows primary) and `AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT` (Docker) advertise the external port in invitations and synchronization URLs. Configure public port forwarding on the router and the HTTPS listener on your proxy. Each service on the same machine needs an available local address and port.

**One domain with an existing reverse proxy.** Both examples use public HTTPS on `9001`, loopback HTTP on `19081`, and private admin HTTPS on `19443`. For a native Windows primary, the public port already defaults to `9001`. Set the two **local** ports in the extracted ZIP with the existing Hub settings.

```powershell
.\Install-Primary-Hub.cmd -Domain hub.example.com -ProxyPort 19081 -AdminPort 19443
```

For a single Docker Hub, run the following in Bash.

```sh
AGENTTETHER_SETUP_EXTERNAL_PROXY=1 \
AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=9001 \
AGENTTETHER_SETUP_PROXY_PORT=19081 \
AGENTTETHER_SETUP_ADMIN_PORT=19443 \
./install.sh hub public hub.example.com hub.example.com
```

Replace `hub.example.com` with your domain. Passing the same name twice gives phones and Workers one public address in the Docker example. Configure your proxy and certificate for `https://hub.example.com:9001`. Forward all paths to `http://127.0.0.1:19081`, preserve the original Host including its port (`$http_host` in Nginx), enable WebSocket upgrades and set `client_max_body_size 32m`. Only TCP `9001` needs public forwarding. Open the private console at `https://localhost:19443`. Keep a paired deployment’s public URL on upgrades. When changing just the local proxy port, update the upstream in your proxy. The Docker setup scripts retain the private admin address used for pairing.

## Choose a connection

| Mode | Choose it when | Where tasks and sessions live |
| --- | --- | --- |
| [Private Hub on localhost or a LAN](#start-a-private-hub) | Your devices can reach the Hub privately. | The local Hub. |
| [Tailscale Serve](#use-tailscale-serve-for-private-access) | Your clients and Workers are members of the same tailnet. | The same Hub, reached over a private VPN. |
| [Tailscale Funnel](#publish-the-phone-browser-entrance-with-tailscale-funnel) | You want a public phone browser URL for a Hub with an outbound internet connection. | The same Hub, with a managed public ingress. |
| [Direct public HTTPS](#publish-a-hub-on-a-public-ip) | Your public server can run the Hub and store its sessions and attachments. | The Hub on your public server. |
| [Self-hosted relay](#relay-phone-traffic-to-a-private-hub) | The Hub and its data need to stay on a private network, and you want your own public gateway for phones. | The private Hub. |
| [Custom HTTPS proxy](#start-the-hub) | You already manage TLS and WebSocket forwarding. | The same Hub behind your proxy. |
| [Dual-Hub high availability](#dual-hub-high-availability) | A faster public Hub can go offline, and a second site needs to serve reachable Workers. | Separate local SQLite databases with asynchronous replication of full synchronized history. |

**High availability** describes the failures a deployment can tolerate.
A **cluster** is a group of coordinated nodes. Several addresses reaching one
Hub provide access redundancy. A dual-Hub cluster needs a separate Hub at each
site, synchronized state and a way to confirm which Worker received each task.

A public computer that runs the Hub is a **self-hosted Hub**. A public
machine that forwards connections to a Hub elsewhere is a **self-hosted relay**.
For a single Hub, use private access when all devices can reach it privately.
If your public server can host the Hub and its data, deploy the Hub there.
Workers connect over HTTPS and execute tasks on their own computers. Use Funnel
or your own relay to provide a public phone URL for a private Hub.

### Start a private Hub

```sh
./install.sh hub
```

Open the printed `https://localhost:8443` address and sign in with the token
from `.agenttether/hub/admin-token`. For other computers on the LAN, set the
Hub host's private IPv4 address before the first setup:

```sh
AGENTTETHER_SETUP_PRIVATE_IP=192.168.1.20 AGENTTETHER_SETUP_ADMIN_PORT=19443 ./install.sh hub
```

Use the resulting private HTTPS URL for the administration browser. A Worker
invitation includes the CA for the private URL. Browsers use the operating
system or browser certificate store. Keep the original private URL for paired
Workers. The startup output also gives the CA and token paths for a custom
deployment directory.

For a host you administer over SSH, you can open the default loopback console
through a local port forward. Run this on your computer and keep the SSH
connection open while using `https://localhost:8443`:

```sh
ssh -N -L 8443:127.0.0.1:8443 user@hub-host
```

### Publish a Hub on a public IP

Point the phone hostname's DNS A record at the Hub host's public IPv4 address.
For the bundled Caddy automatic certificate setup, allow inbound TCP 80 and 443 to reach the host. Behind a router, forward
those ports to the computer if it is behind NAT. Use DNS-only records for a
direct connection. Caddy will obtain and renew public certificates once that
host is reachable.
[Caddy automatic HTTPS](https://caddyserver.com/docs/automatic-https)

```sh
./install.sh hub public phone.example.com
```

In the private console, open **Settings → Connect a phone → Public mobile browser**.
Generate a sign-in QR code and scan it with your phone.
The phone connects over public HTTPS and WSS. Pair local Workers with the
private console. When Workers on other networks need to dial in without a VPN,
pass the phone hostname as the second argument to share one domain. To use a separate Worker hostname, point it at the same IP and run the following.

```sh
./install.sh hub public phone.example.com worker.example.com
```

Generate Worker invitations after the second name is ready. Workers use the
advertised `worker.example.com` route and their original Hub identity. With separate hostnames the phone and Worker routes use separate proxy targets.

### Relay phone traffic to a private Hub

For example, an existing office Hub might need to keep its SQLite database and
attachments on an office machine. A public server with your own domain can run
Caddy and `frps` to forward phone browser traffic to that Hub.

Point `phone.example.com` at the public gateway's IPv4 address and make TCP 80
and 443 reachable. Start the gateway:

```sh
./install.sh hub relay phone.example.com
```

Transfer the printed `relay.invite` file privately to the private Hub host.
The file contains the gateway hostname and the relay token. Run the following
command to set up a fresh private Hub or from the original directory of a
private Hub created with `./install.sh hub`.

```sh
./install.sh hub connect /path/to/relay.invite
```

The connector dials the public gateway over authenticated WSS on 443. The
gateway serves HTTPS to the phone and forwards the mobile Web interface,
including live updates, through the outbound connection. The administrator
and Worker interfaces stay on the private Hub. Pair the phone there using
**Settings → Connect a phone → Public mobile browser**. The public gateway stays online for
remote phone access. [frp reverse proxy](https://gofrp.org/en/docs/overview/)

Production startup requires DNS and public TLS to finish provisioning. Use the
printed phone URL from a different network to verify the complete path.
Re-run the same command to start or refresh an installation. The script reuses
the administrator token, relay invite, certificates and Compose volumes. For a
release upgrade, extract the newer setup ZIP over the same installation
directory, keeping `.agenttether/` and the same Compose project.
The default projects are `agenttether-selfhost-hub` and
`agenttether-selfhost-relay`. Run `./install.sh hub --help` to see
how to select other ports, addresses, directories or project names. Back up
the setup directory and the project's data and TLS volumes together.

#### Attach a relay to a manual Compose Hub

For an existing manual Compose deployment, keep its project name, private
Worker origin and data volume. Set `AGENTTETHER_MOBILE_WEB_URL` to the relay's
public phone URL and add [the relay client overlay](compose.relay-client.yaml)
to the deployment. Set `AGENTTETHER_SETUP_DIR` to a private directory
containing this `frpc.toml`. Read the hostname and token from the two lines
of the relay invitation.

```toml
serverAddr = "phone.example.com"
serverPort = 443
auth.method = "token"
auth.token = "REPLACE_WITH_THE_RELAY_TOKEN"
transport.protocol = "wss"
transport.tls.enable = true
transport.tls.useSystemCa = true
loginFailExit = false

[[proxies]]
name = "agenttether-mobile"
type = "tcp"
remotePort = 7080
[proxies.plugin]
type = "unix_domain_socket"
unixPath = "/run/agenttether-mobile/web.sock"
```

Add the relay overlay after the existing Compose files. This example keeps the
Funnel overlay for an installation that also uses its private Worker socket:

```sh
AGENTTETHER_SETUP_DIR=/path/to/private-relay-config docker compose \
  --project-name agenttether --env-file .env \
  -f compose.yaml -f compose.funnel.yaml -f compose.relay-client.yaml \
  up -d hub relay-client
```

Use the project name, environment file, and Compose files from your deployment.
A Hub has one configured public phone origin. After switching it to the relay
URL, generate a new phone login QR for that origin.

## Spaces and languages

Use the space switcher in the web console or on your phone to create named
spaces and assign computers. Already paired and newly paired computers start
in Default space. Moving a Worker moves its session history, projects, and
pending approvals into the destination view. Task dispatch uses the computers
in the selected space. Each browser or app remembers its last selection.

Manage spaces to rename them, move computers, and set notification preferences
for the current login. Deleting a custom space moves its computers and history
to the destination you choose. All spaces use the same Hub account and access
permissions. A Hub pair synchronizes the space definitions and preferences
once both Hubs run a version that supports spaces.

The interface follows your device language. Choose English, Simplified Chinese,
Traditional Chinese, Japanese, or Korean under Settings → Language. English is
the fallback when the device language is unavailable.

## Multi-bot workflows

Open **Settings → Manage bots** or **New task → Manage bots**. Create a role on a computer and agent. You can duplicate an existing bot, edit its instructions and memory, and list required local skill folder names. Every task using that bot receives the saved notes. Keep credentials out of them. **Use a bot** allows members to choose or match a bot. Grant **Orchestrate task** as well to allow handoffs. Member tasks load local skills under the current account and computer grants. Required skills must be installed and allowed. Ordinary tasks, bot handoffs and follow-ups use the same per-computer agent reuse permission. A bot needs no separate API key.

In **Auto-match**, bind each role to a bot for the computer. Override individual roles for a project. Choose automatic assignment, confirmation or the current agent. In **New task**, select a project and enter a request. An explicit requirements review or a PR link on its own can match a configured role. You can override the selection for one task. Unmatched requests stay with the current agent. Selecting **Current agent** disables bot calls for the task.

The local agent and skills decide when to request another role. In an enabled task they can run `"$AGENTTETHER_WORKER" bot-request --role review --prompt "Review the current changes"`. The helper waits for the result in the same authorized checkout. A handoff requiring approval also lets you choose another bound bot or stay with the caller. An existing signed-in dispatch script can use `agenttether-hub dispatch -role review` with the usual task JSON and Hub authorization. Keep the Hub admin token out of bot tasks.

### Multi-computer workflows

On a phone or desktop, open **Settings → Multi-computer workflows**. Choose the source computer and a Git project. Map the same repository on each participating computer, entering relative repository paths if needed. Each checkout must have the initial base commit. Use **New project → Add folder** to register an existing checkout. Confirm matching names the first time. The Hub remembers the mappings used for this repository.

Select **Choose bots** and pick a template or build a sequence of roles. Each stage supports multiple bots. Include a bot on the source computer in the first stage and in development, if present. Computers can work in parallel. Each Worker runs one task at a time. Give each developer a separate assignment. The Worker integrates their changes in an isolated worktree and stops on conflicts. Review and QA check the same candidate. After rework, both rerun on the new candidate. The Worker stops the workflow if a pass or defect report omits the full HEAD hash or names a different commit.

In **Manage bots**, select a computer, agent, model and available reasoning effort. Edit the built-in role instructions or reference skills by name. Install referenced skills on the relevant computers separately. **Project defaults and templates** saves the team, template, instructions and per-agent defaults. A run override takes precedence over the bot, then the project, then the default reported by the agent. Verify the resolved models in the preview. Missing or unsupported selections block launch.

Update the Hubs and Workers first. The originating Hub advances stages and passes summaries to downstream bots. A confirmed code defect from review or QA can trigger up to three revisions when development is included. Set the limit to zero to disable automatic revisions. Environment errors and inconclusive checks stop the run. Open the workflow for results and revision history, then accept or request changes in the approvals inbox. The workflow does not push or deploy changes automatically.

With paired Hubs, upgrade both Hubs and let them synchronize once. Open either address and select Worker projects in the current space, including computers connected to the other Hub. Both addresses show the same workflow and step sessions. During an interruption each Hub shows the progress it has received. New changes and Git bundles catch up after reconnection. Retrying the original submission uses the same run and step IDs. A Worker that already started a step uses its saved receipt.

## Dual-Hub high availability

Each Hub keeps its own SQLite database. The existing Hub becomes the standby
and opens an outbound HTTPS connection to the primary Hub. They synchronize
session history, attachments, tasks and receipts. Workers prefer the primary
when reachable and can switch to the standby when needed.

### Prepare the installer

Use the same AgentTether version on both machines. With a GitHub Release,
download `AgentTether-Setup.zip` onto the new computer. On the existing Docker
Compose Hub host, export the current Hub addresses.

```sh
./install.sh dual-hub prepare
```

Copy the printed `Existing-Hub.env` file into the new computer's extracted
`AgentTether-Setup` directory, next to `install.sh`.

Before publishing a release, build a private ZIP on the existing Hub host from
the source checkout. The packaging machine needs Go, zip and Docker Buildx
with support for building Linux x64 and arm64 images.

```sh
./install.sh dual-hub package
```

Transfer `dist/AgentTether-Dual-Hub.zip` to the new host. It includes the
existing Hub addresses, prebuilt Hub images, a native Windows Hub and native Workers. The Docker installer
imports the image matching the Docker engine's architecture and pulls the Caddy
image when needed. If multiple Hub projects are running, specify the existing
Compose project name after `prepare` or `package`.

### Run the primary Hub natively on Windows

On Windows x64 or Arm64 with an HTTPS reverse proxy on the same host, extract
the private dual-Hub ZIP (or add the existing Hub’s `Existing-Hub.env` to the general setup ZIP) and run **Install-Primary-Hub.cmd**. Enter the primary
Hub domain and approve the Windows administrator prompt. Task Scheduler runs **AgentTether Primary Hub** as **SYSTEM** at boot, including before anyone signs in. It runs in session 0 and retries a failed start after one minute, up to 999 times. The Hub writes its own `hub.log`. The machine installation, settings and SQLite database default to `%ProgramFiles%\AgentTether Primary Hub\Hub`, accessible to SYSTEM and local administrators. This installer configures the Hub only. Install a new Worker separately with **Install-Worker.cmd** and a Worker invitation.

Double-click the installer to choose a directory, or pass `-InstallDir "D:\AgentTether"` to choose the installation location. The executable, database, token, CA and logs are stored under `D:\AgentTether\Hub`. Choose a private directory on a fixed NTFS or ReFS volume that SYSTEM and local administrators can manage. For a missing directory, the installer uses Windows ACL inheritance and validates the resulting ACL before transferring any data. Modify permissions on the NTFS volume root can coexist with a protected child. The installer reads existing ACLs and uses the directory's inheritance policy for new files. In-place upgrades retain the existing directories and file ACLs. Program Files retains a small location record and installation lock. Omit the location on future upgrades to reuse it. Use `-LegacyStateDirectory` to identify the active settings directory when upgrading a manually moved installation or migrating to a different directory. Use the same standby metadata when upgrading.

For an existing native Hub on NTFS under a shared parent, pass `-UpgradeOnly -KeepExistingPath` with its existing installation path. The SYSTEM task uses an executable stored in Program Files and checks the original Hub directory identity before loading its settings. Runtime files stay at the original location. This mode checks the Hub directory and files and preserves existing ACLs. The parent directories stay open while the Hub runs, so stop the Hub before renaming the parent directory itself.

**Move only the primary database.** For an existing native Windows primary, run `.\Install-Primary-Hub.cmd -UpgradeOnly -DatabaseOnSystemDrive` as administrator from the extracted dual-Hub package. Program Files must be on the local NTFS system drive. The installer briefly stops the primary, verifies the SQLite copy under `%ProgramFiles%\AgentTether Primary Hub\database-*` and keeps the previous database for rollback. The program, settings file and logs stay in place. Later upgrades use the active database identified by `AGENTTETHER_DB` in `hub.env` and retain the previous copy. Allow space for these copies.

With the default ports, configure the reverse proxy on HTTPS `9001` with the Hub's certificate and
forward all paths to `http://127.0.0.1:18081`. Forward WebSocket upgrades,
preserve the `Host` header, and set `client_max_body_size 32m` in Nginx.
The private console is `https://localhost:18443`. Use the generated activation
file for the same standby activation command below.

For an existing native primary, run the new installer from a freshly extracted package during a maintenance window. It recognizes the original executable task and the `start-hub.cmd` task, stops the old Hub, and copies the database, SQLite recovery files, admin CA, token and pair key together. It keeps the old per-user installation in place or saves the previous machine installation under `previous-*`. Saved local ports and the public domain carry forward. Startup checks cover the original Worker identity, primary role, system session and both loopback listeners. On startup failure it restores the previous task and installation and reports the location of the failed files. Existing Workers reconnect with their existing identities.
For an existing Docker primary using the single-domain external proxy, put
the site into maintenance, stop the old Hub container, and back up its full
`/data` volume, deployment settings and proxy configuration. Set `$c` to the
actual primary container name and run the following in the new package.

```powershell
.\Install-Primary-Hub.cmd -FromDockerContainer $c -PublicPort 9001
```

The import requires a fresh native state directory and preserves the SQLite
database, local admin CA, admin token and Hub pair key. Compare the pair ID
from `/v1/app/hub-pair/status`, device registrations and an existing session
before restoring traffic. Keep the stopped container and its volume.

### Install the primary Hub and Worker

Use this path for a Docker deployment.

1. Point a public DNS name at the new machine.
   Use the [standard public setup](#publish-a-hub-on-a-public-ip),
   [a custom public HTTPS port](#use-a-custom-public-https-port) or
   [an existing HTTPS reverse proxy](#reuse-an-existing-https-reverse-proxy).
2. Extract the ZIP and start Docker. Run `./install.sh dual-hub` in the
   extracted directory. On Windows, open **Install-Dual-Hub.cmd** with Docker
   Desktop and WSL integration running. On macOS, you can open
   **Install-Dual-Hub.command**.
3. Enter the public DNS name when prompted. On the Hub you want to enroll a new
   Worker with, open its private console and copy the command under
   **Devices → Add computer**. Paste it into the installer on the Worker computer.
   Press Enter at the invitation prompt to reuse an existing pairing.

The primary Hub's public HTTPS address serves the phone UI, Worker connections
and synchronization with the standby Hub. A new Worker can enroll at either Hub
using the current setup ZIP. The Hub pair synchronizes the device registration,
and the Worker prefers the primary Hub when reachable. Failover requires the Worker
to be able to reach the other Hub.

If the new machine cannot reach its public Hub hostname from its own LAN,
resolve that name to the machine's LAN address locally and keep the HTTPS hostname.

#### Use a custom public HTTPS port

Forward a single TCP port such as `9001` to the same port on the primary Hub host.
Supply a publicly trusted PEM certificate chain for the Hub hostname and its
matching private key. Obtain the
certificate over DNS if only this port is reachable. [DNS-01 challenge](https://letsencrypt.org/docs/challenge-types/#dns-01-challenge)

```sh
AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=9001 \
AGENTTETHER_SETUP_PUBLIC_CERT=/path/to/fullchain.pem \
AGENTTETHER_SETUP_PUBLIC_KEY=/path/to/privkey.pem \
bash ./install.sh dual-hub
```

Enter the hostname at the prompt. The installer appends `:9001` to the
public URL and to the activation settings. The console uses its private
HTTPS listener. Run the same command with the renewed certificate chain and
key to replace the public certificate.

#### Reuse an existing HTTPS reverse proxy

If Nginx already runs on the Hub's host, let it listen on the public HTTPS
port and manage the public certificates. From a fresh setup directory, run:

```sh
AGENTTETHER_SETUP_EXTERNAL_PROXY=1 \
AGENTTETHER_SETUP_PUBLIC_HTTPS_PORT=9001 \
bash ./install.sh dual-hub install --hub-only
```

To install a Worker on the same Windows or macOS computer, use
`bash ./install.sh dual-hub` and follow the pairing prompt.

Create a TLS virtual host on `9001` for your Hub domain and proxy all paths to
`http://127.0.0.1:18081`. Preserve the original `Host` header, forward
WebSocket upgrades and set `client_max_body_size 32m`
to allow attachment and replication requests. [Nginx WebSocket proxying](https://nginx.org/en/docs/http/websocket.html)

New installations in this mode use `https://localhost:18443` for the private admin console.
The setup prints the local CA path. Verify the public Hub's
`/v1/workers/identity` from outside your network before activating the pair.

### Activate the pair

Transfer `dist/Dual-Hub-Activation.env` privately to the standby Hub host.
It contains the shared pair key. Activate from the standby Hub's source checkout.

```sh
./install.sh dual-hub activate /path/to/Dual-Hub-Activation.env
```

The command checks the primary Hub's HTTPS address and restarts the standby
using its current Compose project, overlays and data volume. It builds a
compatible Hub image from the updated source checkout when needed. Image-only
deployments can activate with a compatible Hub image. The first sync copies
existing sessions and attachments to the primary Hub. Workers learn the primary
address on reconnect.

`AGENTTETHER_CLUSTER_ROLE` identifies the local node as `primary` or `standby`.
`AGENTTETHER_CLUSTER_PRIMARY_HUB_URL` and `AGENTTETHER_CLUSTER_STANDBY_HUB_URL`
are the two Hub connection addresses. A separate browser address is listed
only when it differs from its Hub address. `AGENTTETHER_CLUSTER_HUB_IDENTITY`
keeps the original Worker registrations valid. The installer can read older
activation files and updates the field names when you rerun setup.

### Connect phones and verify failover

- In the paired mobile browser, open **Settings → Pair another Hub** when
  both Hubs are online. Open both URLs once in the same browser. On HarmonyOS
  NEXT the browser supports automatic failover and the HAP offers manual
  Hub selection.
- Stop the primary Hub container while leaving its computer and Worker running.
  Open the standby Hub and verify that the Worker reconnects. Check that
  the test task keeps the same request ID when both Hubs are online again.
- A Worker needs a route to the surviving Hub for new work. Previously
  synchronized history remains readable. Drafts and uploads held only in
  browser storage stay with that browser origin until they are sent.

## Publish a GitHub release

### Rolling beta

On macOS with Swift 6 and the macOS SDK, use a clean checkout of the published `master` with Python 3.9+, Git, GitHub CLI
with repository write access, Go 1.26+, Docker, Bash, tar, zip and the HarmonyOS
command-line tools. Set `JAVA_HOME` and `DEVECO_SDK_HOME` and put the JDK and
`hvigorw`, Android SDK Build Tools (`aapt` and `apksigner`) on PATH.
Use a current GitHub CLI with Actions access and workflow run URL output.
Set `AGENTTETHER_ANDROID_KEYSTORE` to an absolute path to the persistent beta
keystore (alias `agenttether`) and `AGENTTETHER_ANDROID_PASSWORD_FILE` to
the private file containing its key and store password. Keep both outside the
repository and back them up separately. Run one publisher at a time.

The publisher uses a persistent Windows desktop signing key at
`~/Library/Application Support/AgentTetherHub/release-signing/desktop-release.key`
or `AGENTTETHER_DESKTOP_RELEASE_KEY`. For a new channel, create the key once with
`go run ./cmd/agenttether-hub desktop-release keygen -key /private/path/desktop-release.key`.
Keep the key outside the repository and web directory. Reuse it for all subsequent
builds so previously installed clients can verify the updates.

The Windows ZIP and the Hub packages include the same x64 and ARM64 executables.
After a successful publication the script also refreshes
`~/Library/Application Support/AgentTetherHub/desktop-releases` or
`AGENTTETHER_DESKTOP_RELEASES`. Mount this directory read-only at
`/usr/share/agenttether/web/desktop-releases` in a running Docker Hub on the
publisher host to serve updates without restarting. Remote Hubs receive the files
when deployed from the new Setup package.

```sh
python3 scripts/publish-beta.py --publish
```

The publisher starts [mobile builds](.github/workflows/mobile.yml) on GitHub Actions,
checks the artifacts, signs Android locally, and packages all three desktop clients.
To reuse a successful run of the same revision and build, pass `--mobile-run ID`.
Omit `--publish` to build in `dist/beta-<code>/` without uploading. The publisher
reuses the prerelease and tag `v0.1.0-beta`. It starts at build 110, increments
the highest published build, writes the code into the APK, IPA, HarmonyOS project
and HAP, and gives the Hub and Worker version `0.3.<code>`. It verifies uploaded
digests and removes superseded beta files. Use the build number and checksums
to identify a download. The tag moves with each test release.

### Stable Hub release

Push a version tag such as `v0.3.40`. The release workflow publishes the Hub
to GHCR for Linux x64 and arm64 and attaches `AgentTether-Setup.zip` to the
GitHub Release. The installer uses the exact Hub image digest from that build.
[Release workflow](.github/workflows/release.yml)

For anonymous installs, set the container package visibility to **Public**
after its first publication. [GitHub Packages access and visibility](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility)

The workflow currently builds Workers without platform distribution signing.
Sign Windows Workers and sign and notarize macOS Workers for public distribution.
To embed your own signed-update verification key, set the GitHub Actions
repository variable `AGENTTETHER_WORKER_RELEASE_PUBLIC_KEY`.

## Start the Hub

Copy `.env.example` to `.env`, restrict access to that file, and set
`AGENTTETHER_PUBLIC_URL` to the HTTPS origin that your Workers will use. Use a
different random token for every deployment. You can generate one with:

```sh
go run ./cmd/agenttether-hub token
```

Save the output as `AGENTTETHER_ADMIN_TOKEN` in `.env`, then start the Hub:

```sh
docker compose up -d --build
curl --fail http://127.0.0.1:8080/healthz
```

Compose publishes the HTTP backend on loopback. Put a trusted HTTPS reverse
proxy such as Tailscale Serve in front of that port. Its HTTPS origin must
match `AGENTTETHER_PUBLIC_URL`. Forward WebSocket upgrades and give the tunnel
enough idle time for 15-second heartbeats. The private `/healthz` endpoint
reports Hub readiness and version. Keep `.env` and the SQLite volume private
and backed up.

The native Hub also supports direct HTTPS via `AGENTTETHER_TLS_CERT` and
`AGENTTETHER_TLS_KEY`. Workers always require a trusted HTTPS origin and verify
its certificate.

## Use Tailscale Serve for private access

Use [the manual setup](#start-the-hub) with
`AGENTTETHER_PUBLIC_URL=https://<node>.<tailnet>.ts.net`. On the Hub host,
join your tailnet, enable its HTTPS support and publish the loopback HTTP port:

```sh
tailscale serve --bg http://127.0.0.1:8080
```

Open that HTTPS address from devices in the tailnet. This mode provides the
private console and Worker connection through Tailscale. To offer a public
phone browser URL alongside a private Hub at a different hostname, use the
Funnel or relay mode below. [Tailscale Serve](https://tailscale.com/docs/features/tailscale-serve)

## Publish the phone browser entrance with Tailscale Funnel

Start the opt-in Compose overlay alongside your existing private Hub settings.
Use the same project name and environment file as the private deployment.

```sh
docker compose -f compose.yaml -f compose.funnel.yaml up -d --build
docker compose -f compose.yaml -f compose.funnel.yaml exec tailscale tailscale status
```

Open the sign-in link shown by `tailscale status` to add the node to your
Tailscale account. Use its full `*.ts.net` name from the machine list to set
`AGENTTETHER_MOBILE_WEB_URL=https://<node>.<tailnet>.ts.net` in your Hub
environment file. Keep the existing Worker origin in `AGENTTETHER_PUBLIC_URL`.

```sh
docker compose -f compose.yaml -f compose.funnel.yaml up -d
docker compose -f compose.yaml -f compose.funnel.yaml exec tailscale \
  tailscale funnel --bg unix:/run/agenttether-mobile/web.sock
```

Complete any Funnel or HTTPS approval prompted by Tailscale and run the
Funnel command again if needed. The `tailscale-state` volume preserves the
node identity and Funnel configuration across container restarts. The public
listener shares only a Unix socket with the Tailscale container. It accepts
the phone Web session and its authorized task operations. The private TLS
endpoint serves administrators and Workers.

In the private console, open **Settings → Connect a phone → Public mobile browser**.
Generate a QR code, scan it with your phone camera and confirm in the browser
within two minutes. You can then reopen the same address in that browser.

## Pair and authorize a computer

In the private Web console, open **Devices → Add computer**. Download the Worker
for the target OS, generate the installation command, and run it as that
computer's normal user. The five-minute, single-use invitation includes the
Hub address, the configured connection alternatives, and the public PEM trust
anchor when the Hub uses private HTTPS. The command includes your session sync choice. Keep the invitation private until the target computer uses it.

### Worker connection alternatives

Every Worker still uses the same Hub identity and its existing device key when
changing networks. On reconnect it tries the normal HTTPS address, then the
optional LAN IP, then the optional Worker tunnel. It saves the route list from
the authenticated Hub connection and reports buffered events when a route is
available again.

Keep `AGENTTETHER_PUBLIC_URL` fixed for existing Workers. If a name such as
`hub.local` does not resolve on some LAN clients, set
`AGENTTETHER_WORKER_LAN_URL=https://192.168.1.20:8443` to reach the
same TLS listener by IP. The Worker still verifies the original Hub's TLS name.
For private HTTPS terminated by an external proxy, mount the proxy's public
trust anchor and set `AGENTTETHER_WORKER_INVITE_CERT` to its path in the Hub.

For computers on the same Tailscale network as the Hub sidecar, set
`AGENTTETHER_WORKER_TUNNEL_URL=https://<node>.<tailnet>.ts.net:8443`,
recreate the Hub with the existing Funnel Compose overlay, then run:

```sh
docker compose -f compose.yaml -f compose.funnel.yaml exec tailscale \
  tailscale serve --bg --https=8443 unix:/run/agenttether-mobile/worker.sock
```

Use the same Compose project name, environment file, and any private TLS
overlay as the initial deployment. Serve uses a private port separate from
the Funnel phone entrance. The Worker socket exposes only Worker endpoints
and still requires the AgentTether invitation or device key. A user-managed
HTTPS proxy can connect to the same socket in deployments without Tailscale.
An existing Worker learns the alternate addresses on its next successful
connection. The **Devices** page shows whether it is connected through the tunnel.

### CLI pairing

Build local Worker binaries with Go 1.26 or later:

```sh
./scripts/build-workers.sh
```

This produces development binaries for macOS and Windows on arm64 and amd64
under `dist/`. Use binaries built from a trusted checkout for development.
Platform signing and notarization are required before distributing release
binaries to other users.

Create a single-use five-minute pairing code using the admin API. In a shell
with the token and URL already in its environment:

```sh
printf 'Authorization: Bearer %s\n' "$AGENTTETHER_ADMIN_TOKEN" |
  curl --fail --silent --show-error -H @- -X POST "$AGENTTETHER_PUBLIC_URL/v1/admin/pairing-codes"
```

Run the appropriate trusted Worker binary on the target machine. The command
prompts for the pairing code without echoing it. Each example also authorizes one
existing project directory on that computer.

macOS:

```sh
./agenttether-worker-darwin-arm64 install -hub https://your-hub.example.com -name mac -project-id demo -project "$HOME/Work/demo"
```

Windows PowerShell:

```powershell
.\agenttether-worker-windows-amd64.exe install -hub https://your-hub.example.com -name windows -project-id demo -project 'C:\Work\demo'
```

For a private HTTPS Hub, check its certificate through a trusted channel,
then add `-tls-cert /absolute/path/to/hub.crt` to the installation command.
The Worker saves one PEM trust anchor in its configuration and uses it only
for requests to that Hub, including TLS hostname verification. Browser trust
must be configured separately.

The installer registers a LaunchAgent on macOS or a current-user logon task on
Windows. On Windows, the task runs without a visible console after the user
signs in. Its log is in `%APPDATA%\AgentTether\logs\worker.log`. Run the
installer in the account that owns the workspace. If the platform rejects
registration, the pairing remains available. Use `pair` in place of `install`
and then run `run` to test foreground operation with a fresh configuration.
For an already paired device, run `run` directly. The installed binary's
`install-service` command retries background registration.

Additional project grants are managed on the device:

```sh
./agenttether-worker-darwin-arm64 project-add -id repo -name Repository -path "$HOME/Work/repo"
./agenttether-worker-darwin-arm64 project-remove -id repo
```

The Hub receives project IDs and display names. Absolute paths stay in the
local config. The Worker refreshes its published projects on heartbeat and
revalidates the configured path before advertising a project.
Each paired Worker creates a default workspace beside its local configuration.
In the app, choose a computer and enter the task to use that workspace.
Registered projects are optional workspace choices for tasks that use those
locations.

### See all local Agent sessions

To enable sync on a previously paired Worker, run `observe-agents` on the account that runs the agents.
On an already paired Windows x64 computer, the Hub's **Devices** page provides an
update package. Extract it and run `Enable-Agent-Sessions.cmd` from that account.
The update reuses the existing device registration.

This enables history and new session activity for local Codex, Claude Code, and
WorkBuddy transcripts. Claude Code uses its configured directory or
`~/.claude/projects`. WorkBuddy uses `~/.workbuddy/projects` or
`$AGENTTETHER_WORKBUDDY_HOME/projects`. The Hub stores the projected messages and
activity and shows sessions from all paired devices in recent activity order.
Use `observe-agents -disable` on the Worker to stop publishing local sessions.
Replies to Codex go through its local desktop daemon. On a Worker with Claude
Code CLI installed, idle Claude Code sessions can receive text replies.
The Worker resumes their original session ID in the original workspace
with interactive permission prompts denied by the CLI. The Hub shows reply
controls based on the capabilities advertised by the Worker.

### Answer Codex questions

On your phone or desktop, open **Approvals** or choose **View question** in the original conversation. Select an option or type a custom answer, then choose **Submit answer**. Each question is sent separately to the active Codex turn. The Worker checks that remote replies are enabled and the question is still open. An answer never starts a new turn or grants command approval.

You can also answer directly on the question card in the original conversation. It shows **Answered** once Codex confirms receipt.

If Codex cannot reach the original turn and confirms nothing was sent, you can review and queue the answer as a regular message in the same conversation. It waits up to 15 minutes for the turn to finish. If the turn has already ended, fill the empty reply box from the card and send it yourself.

### Answer Claude Code questions

Update the Hub and Worker, then choose **View question** on your phone or desktop. For a task started from **New task**, select the options or enter custom answers and choose **Submit answer**.

For a terminal you start yourself, enable `observe-agents` and run the installed Worker with `claude-hooks` under the same account. Add the generated `hooks.PermissionRequest` entry to your Claude Code `settings.json` (normally `~/.claude/settings.json`), preserving existing hooks. Start a new Claude Code session. The [Claude Code hook](https://code.claude.com/docs/en/hooks#permissionrequest) listens only for `AskUserQuestion`. You can answer locally or use **Submit answer** to send the response to that same prompt. This does not grant command approval.

For a question already waiting without the hook, **Takeover required** is available when the Worker can verify a single pending question in an interactive macOS terminal or a Claude background session. Choose **Review answer** to check your choices. **Confirm takeover and send** stops the local Claude Code process and sends the answer as a new message in the original conversation. If the question is **View only**, answer it in the original terminal.

## Sync Codex Skills across Workers

On desktop or mobile, open **设置 → 技能中心 → Worker 管理**. Upgrade the primary Hub, standby Hub and Workers first. All spaces share one library. The primary publishes versions, and the standby mirrors content and assignments and forwards edits to the primary. The standby can serve the last replicated version during an outage. Each Worker chooses its own path. Existing assignments and paths carry over.

1. Choose **设置目录** for a new Worker or **对比与设置** for an existing one. Enter an absolute directory on that Worker, for example `D:\project\skill` or `~/AgentTetherSkills/Shared`. Each child folder should contain `SKILL.md`. Choose **对比目录** to read names and file fingerprints only. No folders or links are created during the comparison. An unconfigured Worker never scans local Skills on its own.
2. Select the Agents and Skills. Check local-only Skills to upload, Hub-only Skills to download, and review identical entries for reuse. Different versions with the same name default to keeping the local original. **另存 Hub** keeps a separate copy. **替换 Hub** publishes the local version to all spaces. Review files for private data first. Choose **下一步** and confirm the summary. If the folder or library changed, compare again.
3. Newly assigned Skills sync both ways. A Worker can also save just the directory. In **共享技能库** create, edit or upload Markdown or a single-Skill ZIP. Use **分配** or **批量分配** to change targets, select **仅接收** or pin a version. **版本历史** compares and restores individual versions.

The optional local command below suggests a path. Run it as the Worker user, then compare and confirm in **Worker 管理**.

Windows PowerShell

```powershell
& "$env:APPDATA\AgentTether\bin\agenttether-worker.exe" skills-sync -path 'D:\project\skill'
```

macOS

```sh
"$HOME/Library/Application Support/AgentTether/bin/agenttether-worker" skills-sync -path "$HOME/project/skills"
```

For example, edit `D:\project\skill\my-skill\SKILL.md` in the assigned writable checkout. Workers check every three seconds and retry after reconnecting. Removing a local Skill does not delete it from the library. Concurrent edits to the same file are backed up under `skill-sync` in the Worker configuration directory. Check **管理安装** before publishing a conflict copy. Pause or resume from the Worker card. Changing folders keeps the old files.

New managed Codex entries use the directory symlink `~/.agents/skills/agenttether`. Claude Code receives individual links under `~/.claude/skills`. Existing local directories and symlinks are preserved. Identical entries are reused and different local copies take priority. **使用 Hub 版本** can add a separate `-hub` alias when the Agent already has a same-named entry. Removing an assignment withdraws managed entries only. When a legacy Codex link points directly at the old folder, a separate `agenttether-shared` view can serve new names without replacing that link. Windows may require Developer Mode or symbolic-link privileges.

Existing local Skill files stay intact. For a pre-existing directory explicitly selected for upload or reuse, edits to the original can publish while it shares a common version with the managed copy. Incoming changes go to the independent copy shown in **管理安装**. Edit that copy to continue syncing after the versions diverge. Use **上传本机版本** to publish a retained local version deliberately.

The library allows 4 MiB per file, 16 MiB total and 1,024 files. Workers skip untracked symlinks and local metadata including `.git`, `.env`, `.env.*` and `node_modules`.

## Check and revoke devices

```sh
printf 'Authorization: Bearer %s\n' "$AGENTTETHER_ADMIN_TOKEN" |
  curl --fail --silent --show-error -H @- "$AGENTTETHER_PUBLIC_URL/v1/admin/devices"
```

Use `DELETE /v1/admin/devices/{id}` with the same admin header to revoke one
device. The Hub immediately invalidates its session and refuses subsequent
connections. Each Worker uses an Ed25519 identity stored in the OS credential
store. A new random challenge is required on every connection.

## Update a development Worker

An existing phase-one Worker can keep its device registration and projects.
Stop its background service before replacing the executable with a trusted
build for the same platform. Run `install-service` from the installed binary
after copying.

- macOS: stop `com.agenttether.worker` in your GUI domain with `launchctl`.
  The installed binary is in `~/Library/Application Support/AgentTether/bin/`.
- Windows: stop the `AgentTether Worker <user SID>` scheduled task.
  The installed executable is in `%APPDATA%\AgentTether\bin\`.

Update the Hub with `docker compose up -d --build` and keep the data volume.

### Manage signed Worker updates

In the private Hub console, open **Settings → Worker updates** to set the
update policy for all computers. By default, Workers check for updates at
startup, on reconnect and periodically. In either mode, you can select
**Update now** next to a computer with an available update. In manual mode,
you must do this for each update. Installation waits for active tasks and replies to
finish. A failed startup restores the previous Worker and requires a manual
retry for that release. The same device registration and state database are
used after a restart. Windows provides **AgentTether Worker** in the Start menu
for an on-demand check. Run `agenttether-worker update-check` to check from a shell.

Generate a publisher key once on the release-building machine. The command
prints the public key and writes the private signing key to the specified file.

```sh
mkdir -p secrets dist/worker-releases
go run ./cmd/agenttether-hub worker-release keygen -key secrets/worker-release.key
```

Set the public value as `AGENTTETHER_WORKER_RELEASE_PUBLIC_KEY` in the Hub's Compose
environment and in the shell that builds Workers. The Compose image embeds it
in the Windows x64 bootstrap package. The Hub reads signed packages from
`./dist/worker-releases` by default, or the host directory specified in
`AGENTTETHER_WORKER_RELEASES`. Keep the private signing key on the publishing
machine. Both the Hub and the installed Worker use the public key to verify
release manifests.

Deploy the new Hub image and use the new trusted bootstrap once on each existing
Worker. On Windows, run `Enable-Agent-Sessions.cmd` in the new x64 package. For a
development macOS installation, update the installed binary as above and run
`install-service` with the same public key compiled into it. To publish a later
release, build and sign each target with matching version numbers. The example
below publishes Windows x64. Repeat the signing command for the other binaries
you want to make available.

```sh
export AGENTTETHER_WORKER_RELEASE_PUBLIC_KEY='your-public-key'
AGENTTETHER_BUILD_VERSION=0.3.3 ./scripts/build-workers.sh
go run ./cmd/agenttether-hub worker-release publish -key secrets/worker-release.key \
  -version 0.3.3 -binary dist/agenttether-worker-windows-amd64.exe -dir dist/worker-releases
```

Workers pull packages over their paired HTTPS connection. Publishing a newer
signed release to this directory is picked up on the next check.

## Dispatch an Agent task

In **New task** or **Dispatch from this conversation**, select a computer and agent. Under **Model**, choose **Agent default** to see the models reported by that computer. Pick a model and, for Codex, an available reasoning effort. Choose **Apply settings** to use the selection for this task only. Switching computers or agents resets the selection. Update the Hub and Worker together to enable model selection.

Select **New task**, then choose a computer, an installed agent and a working directory. Each
Worker reports its Codex and Claude Code CLI availability. Search the project
picker by name or directory to find dispatch-enabled projects and eligible recent
working directories from local session sync. Choose **New project → Add folder**
to browse these directories on the selected computer. With Worker 0.3.11 or
later and `AGENTTETHER_COMPUTER_FOLDERS=1` on the Hub, the picker opens the
Worker account's home folder and **This computer** lists its local volumes. Signed-in
clients can add a visible folder as a project. A project created without a source
uses an empty directory under the Worker's project area. The new project is
selected automatically in the dispatch form. The Worker checks the source
permission again before running tasks in a linked project.

Use a native Codex CLI installation with App Server support and sign in to Codex
on the Worker computer. The Worker checks the executable search path and common
macOS installation directories. On Windows it also checks the standard native
CLI, desktop runtime, and npm installation directories for `codex.exe`.
If the background Worker's environment differs from your terminal, select the
absolute executable path on that computer:

```sh
./agenttether-worker-darwin-arm64 codex-path -path "$HOME/.local/bin/codex"
```

```powershell
.\agenttether-worker-windows-amd64.exe codex-path -path 'C:\Tools\Codex\codex.exe'
```

For Claude Code, install a native CLI that supports stream JSON and host
permission prompts and sign in on the Worker computer. The Worker checks its
executable search path and `~/.local/bin` for `claude` or `claude.exe`.

Run the following on a trusted admin machine. Export the Hub URL and admin
token, then substitute a paired device ID and a project ID. An omitted `agent`
selects Codex for API compatibility. Set it to `claude-code` for Claude Code.
An omitted `projectId` selects the target Worker's default workspace.

```sh
at_api() {
  printf 'Authorization: Bearer %s\n' "$AGENTTETHER_ADMIN_TOKEN" |
    curl --fail-with-body --silent --show-error -H @- "$@"
}

at_api --json '{"id":"task-001","deviceId":"DEVICE_ID","agent":"codex","projectId":"demo","prompt":"List the tests in this project without modifying files."}' \
  "$AGENTTETHER_PUBLIC_URL/v1/admin/tasks"
```

Watch the task and its events. The event endpoint supports JSON snapshots with
`?after=SEQ` and streaming with the `text/event-stream` Accept header. Reconnect
with `Last-Event-ID` or `?after=SEQ` to resume the persisted stream.

```sh
task="$AGENTTETHER_PUBLIC_URL/v1/admin/tasks/task-001"
at_api "$task"
at_api -N -H 'Accept: text/event-stream' "$task/events"
```

Send controls from another terminal with the same API helper and export the same
Hub URL and admin token:

```sh
task="$AGENTTETHER_PUBLIC_URL/v1/admin/tasks/task-001"
at_api --json '{"id":"steer-001","kind":"steer","text":"Only list unit tests."}' "$task/controls"

at_api --json '{"id":"decision-001","kind":"approve","approvalId":"APPROVAL_ID","decision":"accept"}' \
  "$task/controls"

at_api --json '{"id":"stop-001","kind":"stop"}' "$task/controls"
```

Use `decline` for denial. Review the full approval event before deciding and
only send `accept` when the event has `canApprove: true`. Command approval
requires a displayed command in the authorized workspace. File approvals
without a complete, in-workspace preview remain denial-only. Decisions expire
after two minutes. A `control_result` event reports confirmation from Codex or
the Worker. Task and control IDs are caller-generated idempotency keys. Reuse
the same ID on retries of the same request.

Each Worker runs one managed task at a time. Codex runs over local stdio with
workspace-write sandboxing, network disabled in the requested sandbox policy,
and on-request approvals. Additional instructions steer the active Codex turn.
Claude Code uses local CLI permissions and forwards native tool requests to the
Hub. Additional instructions queue for the next Claude Code turn in the same
task.
The Hub persists prompts and streamed task events. Treat that SQLite volume
as private. During a transport outage, the Worker keeps the managed process
and queues events locally. If the Worker process itself has stopped and can
no longer confirm execution, the Hub marks the task `unknown` after replay
and reconciliation. Recheck the task before deciding whether to submit a new
one.

## Monitor manually opened Codex sessions

Update the Hub and Workers together for protocol v2. Existing device
registrations and the Hub SQLite data are reused.

For project-only monitoring, first turn off full session sync with
`observe-agents -disable` if it is enabled. Then run the command for your platform:

```sh
./agenttether-worker-darwin-arm64 observe-codex
```

```powershell
.\agenttether-worker-windows-amd64.exe observe-codex
```

The Worker uses the local `CODEX_HOME` or the user profile's `.codex` directory.
Pass `-home` with an absolute path if the background service and your terminal
have different Codex settings. Use `observe-codex -disable` to stop sharing
manual events. The Worker reads local JSONL and compressed `.jsonl.zst` history.
In project-only mode it monitors only
locally authorized project directories and emits events created after opt-in.
It sends turn status, user messages, attached images, completed assistant output
segments, and tool summaries. Raw transcripts and internal reasoning stay local.
Visibility depends on the records the installed Codex version writes.

To include sessions that already exist in a specific workspace, authorize it
for observation and include its history:

```sh
./agenttether-worker-darwin-arm64 project-add -id workspace -name Workspace \
  -path "$HOME/Work/workspace" -observe-only -include-existing
```

The console displays each local Codex session by its title when one is
available in the local Codex index. Existing user messages, images, turn states, and tool summaries
are included. Assistant output follows the observation start time.
The local project authorization also enables replies in its observed Codex
sessions as they appear in the Hub. Projects added with `-observe-only` accept
replies in those sessions. New task dispatch requires the regular project grant.

The owner can block remote replies for one thread on the Worker:

```sh
./agenttether-worker-darwin-arm64 codex-reply -project workspace -thread CODEX_THREAD_ID -disable
```

Run the command without `-disable` to restore replies for that thread. In a
session's detail view, a reply starts the next turn in the original thread or
steers its current active turn. The local Codex daemon executes it with the
thread's permission settings.
On Windows, if the shared control socket is unavailable, the Worker can run the
installed Codex CLI's App Server on authenticated loopback for the same Codex
home. When Desktop holds the original thread, the Windows Worker can forward a
queued next-turn reply to the live owner through Codex's same-user desktop IPC.
When the live owner is reachable through Codex's native queue, the Worker can
also submit a next-turn reply that uses the thread's current model. The owner
runs queued input in the same thread. Replies with a selected model wait for
a connection that can apply that selection.
The composer accepts images and files, including pasted screenshots on Web.
Each reply can carry up to six files of 10 MiB each and 24 MiB combined. The
Hub stores attachments alongside the conversation. The Worker saves files in
its local data directory and gives Codex visual input for images and readable
paths for other files, subject to the thread's permissions. Browser access
uses the existing signed-in session.

The model picker uses the local daemon's model list. A selection applies
when starting the next turn. Follow-ups to an active turn use its current model.

### Local approval notifications

When local session observation is enabled, the Worker checks the local Codex
desktop daemon for sessions waiting on approval. The Hub shows a reminder,
then clears it when the original Codex session finishes handling the request.
This works with a reachable desktop daemon that exposes loaded thread status.
For command requests replayed by that daemon, the Hub displays the command,
working directory and reason, and can submit a one-time decision against the
same live request. Acceptance requires a complete preview and a working
directory within the original workspace. Client-owned dialogs such as
worktree authorization are handled by the Codex desktop client.

For Codex sessions outside that daemon, generate a hook snippet from the
installed Worker binary using `codex-hooks`.
Merge its `hooks` entries into `$CODEX_HOME/hooks.json`, preserving existing
entries. Open Codex and use `/hooks` to review and trust the new hooks. The
worker never edits the user's Codex configuration. The hook records observed
requests and returns no approval decision. Handle manual requests in the
original Codex window. The inbox clears the observation when a corresponding
tool or turn finishes, or after two minutes. AgentTether-managed requests
retain their remote controls.

### Unified timeline and inbox

With the admin API helper above:

```sh
at_api "$AGENTTETHER_PUBLIC_URL/v1/admin/sessions"
at_api "$AGENTTETHER_PUBLIC_URL/v1/admin/approvals"
at_api -N -H 'Accept: text/event-stream' \
  "$AGENTTETHER_PUBLIC_URL/v1/admin/sessions/SESSION_ID/events"
```

Sessions report `source: manual` or `source: managed`, their device, project,
status and connectivity. Approvals report `remoteDecision`. The timeline
endpoint accepts the same cursor as the managed task endpoint. Workers keep
unacknowledged events and file offsets in their local SQLite state database.
The Hub commits events and their receipt IDs together before acknowledging.
On connection restore the Worker replays in order, and the Hub ignores
already committed IDs. Authentication rejection stops local managed execution.

### View an Agent's local report remotely

In a session, **Changes** shows the workspace Git diff from its connected
Worker. Select line numbers and write a comment to add the path, line range and
code excerpt to the existing reply draft. **Reports** brings together report
links, Codex visualizations and report files already shared in the session.

Agent output containing a localhost report URL, a report URL on the Worker's
own LAN address, or a local file path becomes a link on mobile and the web.
The Hub reads files from the session's shared workspace
through the original Worker. Markdown previews include images and linked files.
Codex visualization files become links
with their report titles. The Hub reads each report through the Worker for its
original session. HTTP reports require the local service to be running. Codex
visualizations require the HTML file to remain under the Worker's Codex
`visualizations` directory.

To explicitly share a source for links outside Agent output, register a port or
path prefix on the computer running the report server. On Windows, use
`agenttether-worker.exe`.

```sh
agenttether-worker report-share -url http://127.0.0.1:8790/
agenttether-worker report-share -url http://127.0.0.1:8787/
```

Append `-disable` to remove the explicit share. A connected Worker reloads the
settings on the next read. The viewer serves pages, images and evidence through
the current login using read-only requests. It converts the report center's screenshot
buttons into links. PDFs and other documents can be downloaded. Each viewing
link expires after 20 minutes. Reopen it from the session to continue.

Unsent replies, selected models and attachments are saved locally per login
and session. Reopen the same browser site or app to recover the draft. Sending
promotes the draft to the existing durable send queue. Browser drafts belong
to the site's storage, and clearing it removes the drafts.

## Web, iOS, Android, and HarmonyOS NEXT

### Open the control console

The Compose image builds and serves the Expo Web bundle at the Hub root. Open
the configured **private HTTPS** origin and sign in with the administrator
token. Web stores an HttpOnly, Secure cookie. Mobile pairing issues a separate
app session using a two-minute, single-use QR code with no administrator token
inside it. The Hub remembers browser registrations until logout or revocation.
Opening the console renews the local cookie for up to 400 days, subject to the
browser's cookie policy. The live timeline uses a short-lived one-use WebSocket ticket and
resumes at the last displayed cursor. On the web or a paired phone, open
**Settings → Sign-ins** to see active browser and app logins, with the current
login first. **Disconnect session** revokes a selected login and closes its live
connections. A paired phone asks for the Hub password in the confirmation form
and remembers that verification for ten minutes. Use the deployment administrator
token before a password is configured. The current login has a **Sign out** button.
Browser name, versions, device type,
and model are displayed when supplied by the browser. Older login records fill
in when their browser next visits the Hub. Administrators can also use
`GET /v1/admin/app-sessions` and `DELETE /v1/admin/app-sessions/{id}`.

Use **Settings → Hub password** from the Hub console or a paired phone to set or change
the console password. The first setup verifies the deployment administrator
token. Subsequent changes from a phone verify the current password. The Hub
stores a salted Argon2id verifier in its data volume and expires all mobile
management grants when the password changes. The deployment token continues to
authenticate the private administrator API and lets a private console recover
the password. Regular login sessions can be revoked individually.

- **Web console**. Open **Settings → Connect a phone**. Choose **Mobile app**
  to generate a one-time sign-in QR code. The code uses the public phone
  address if configured and the private HTTPS address otherwise. An address
  such as `https://localhost:18443` only works on the Hub computer. To sign
  in from a phone browser, choose **Private mobile browser** or
  **Public mobile browser** to generate the appropriate code.
- **iOS and Android**. Tap **Scan to sign in**, scan the QR code and confirm
  the Hub address. You can also paste an AgentTether pairing link on this screen.
- **HarmonyOS NEXT**. Use the built-in scanner to scan the **Mobile app** or
  **Public mobile browser** QR code. Confirm the Hub, then confirm pairing in
  the console. **Settings → Switch to another Hub** lists personal and shared Hub addresses
  saved on this phone. A saved address may still require sign-in. Use **Settings →
  App version and updates** to see the installed HAP and the current Hub’s web
  UI (OTA) version. App versions start at 1.0.0 and the UI at OTA 1. The UI
  checks on launch, on return to the foreground and when you check for updates.
  It refreshes automatically when idle, waiting for you to finish drafts or
  recording. Native HAP updates still use the app’s distribution channel.
  Back closes the top
  dialog or returns from a session. At the root it backgrounds the app.

All clients offer **Sessions**, **Devices**, **Approvals** and **New task**.
For manual sessions, handle approvals in the original Codex window. For managed
sessions, use the approval card, add instructions to the active turn or stop it.
Apps and browsers can connect using the public phone address if configured.

In **Sessions**, choose **Recent** to see the ten latest sessions per computer
or **By project** to group sessions by project in order of recent activity.
Expand a group to see its latest sessions. Select **View project history** to
browse older ones. Under **Devices**, select **View projects** for a specific
computer. On desktop, select **Collapse session list** to give the open
conversation the full width.

### Build the Expo clients

```sh
cd frontend
npm ci
npm run build:web   # dist/ is included in the Hub Docker image
npm run build:js    # dist-native/ contains iOS and Android JS bundles
npm run prebuild    # generates ios/ and android/ projects
```

Use `npx expo run:ios` with Xcode on a Mac and `npx expo run:android` with a JDK
and the Android SDK for local native builds. `eas.json` provides an internal
distribution profile. To run EAS builds, link your Expo project, supply its
project ID as `EXPO_PUBLIC_AGENTTETHER_PROJECT_ID`, configure Apple and Android
signing, and use `npx eas-cli build --profile preview --platform ios` or
`--platform android`. The bundle and package IDs are set in `app.config.ts`.

For HarmonyOS NEXT, open [harmony](harmony) in **DevEco Studio** with the
HarmonyOS SDK installed. Set your bundle ID and signing profile in the
project, build the `entry` HAP, and run it on a HarmonyOS NEXT device.
The shell uses the system scanner and Web page safe area, and keeps navigation
and its Push Kit bridge on the confirmed HTTPS origin.

### HarmonyOS distribution and updates

Anyone hosting a Hub can offer the mobile web client. In the private console
open **Settings → Connect a phone → Public mobile browser** and scan the QR code.
Users can add the site to their home screen where supported. Reopening loads the web UI deployed
with the Hub. This path requires no developer account or device enrollment.

Starting with v0.1.8 the native app selects its update source from the installed
package. Public builds signed for `app_gallery` use
[AppGallery in-app updates](https://developer.huawei.com/consumer/en/doc/harmonyos-references/store-updatemanager/)
even before pairing. The app checks on launch and in the foreground with a
ten-minute interval between successful automatic checks. The store handles
the upgrade dialog and automatic installation settings. Only `internaltesting` builds use the optional Hub release feed.

#### GitHub Releases for local builds

Starting with v0.1.9, open the native app settings and enter a trusted public
GitHub repository as `owner/repo` or a full repository URL. Tap the button
beside the field to save the source and check for updates. To disable checks,
clear the field and tap the same button. Maintainers
can change [DEFAULT_GITHUB_REPOSITORY](harmony/entry/src/main/ets/shared/AppUpdates.ets)
before building. The default is `tangfengsh/AgentTether`. The app contacts GitHub directly
without a token or paired Hub on startup, every six hours in the foreground,
on manual checks and after a 30-minute retry delay on failure.

Local builds starting at **#110** also check the rolling beta. The app compares
`versionCode` even when the displayed version is unchanged. Other previews and
drafts are ignored. For the first installation or an older client, download the
numbered HarmonyOS project ZIP from the beta release and sign it in DevEco Studio.
The public beta HAP is unsigned. Use your original signing identity to upgrade.

For stable distribution, choose a code higher than all previous betas.
Publish a stable release tagged `harmony-v<versionName>` with a distributable
signed asset named `AgentTether-harmony-<versionName>-<versionCode>.hap`.
For example, use `harmony-v0.1.10` and `AgentTether-harmony-0.1.10-200.hap`
for version 0.1.10, code 200. Match the metadata in `harmony/AppScope/app.json5`.
The highest eligible code among the 30 most recent releases wins. A dedicated
repository avoids crowding out app versions with frequent Hub releases.
Keep private keys and device-specific debug packages out of public releases.

The user chooses whether to open the HAP download link. HarmonyOS enforces
signing and device eligibility. Debug builds require developer tools such
as DevEco Studio or hdc. The mobile web client works without installing a HAP.

Public maintainers register the app in AppGallery Connect, sign a Release APP
for store distribution, and submit it for review. Keep the application identity
stable and increment `versionCode` for each update. Forks publishing independently
use their own bundle ID and signing credentials. Keep keys outside the repository.
The GitHub workflow for Hub releases is for internal tests only.

### Enable notification delivery

The console always shows pending approvals. Lock-screen notifications require
the provider for that build to be configured on the Hub. After configuration,
open **Settings → Enable notifications** on the receiving device. Notifications contain generic
status text and a session/approval ID. Tapping one opens that session and
highlights its approval when it is still pending.

- **iOS and Android**. Set `AGENTTETHER_EXPO_PUSH=1` on the Hub. Configure APNs
  and FCM credentials for your Expo project and use its project ID in the app.
  For Android, give the build the matching Firebase file using
  `AGENTTETHER_GOOGLE_SERVICES_FILE`. If Expo push access-token protection is
  enabled, set `AGENTTETHER_EXPO_PUSH_ACCESS_TOKEN` on the Hub.
  [Expo Push setup](https://docs.expo.dev/push-notifications/push-notifications-setup/)
- **Web**. Run `go run ./cmd/agenttether-hub webpush-keys`, store the returned
  VAPID pair in the Hub environment, and set
  `AGENTTETHER_WEB_PUSH_CONTACT=mailto:your-address@example.com`. For Web Push
  on iPhone, add the Web app to the Home Screen and request permission there.
  [WebKit Web Push](https://webkit.org/blog/13966/webkit-features-in-safari-16-4/#web-push-on-ios-and-ipados)
- **HarmonyOS NEXT**. Enable Push Kit for the signed HAP in AppGallery
  Connect, get a Push Kit service-account key, and make it readable by the
  Hub process. Set `AGENTTETHER_HARMONY_PROJECT`, the granted
  `AGENTTETHER_HARMONY_CATEGORY`, and
  `AGENTTETHER_HARMONY_ACCOUNT_FILE` to the read-only key path inside the
  container. For example, mount the key at
  `/run/secrets/harmony-service-account.json` and grant container UID 65532
  read access. Use `AGENTTETHER_HARMONY_TEST=1` with registered test devices.
  [HarmonyOS Push Kit notifications](https://developer.huawei.com/consumer/en/doc/harmonyos-guides/push-send-alert/)

The server queue and routes can be tested locally. End-to-end provider delivery
and notch/keyboard behavior on physical phones require signed apps and devices.

## Verification

Run the frontend checks with Node.js 24 and npm from the repository root.

```sh
npm ci --prefix frontend
npm run typecheck --prefix frontend
npm test --prefix frontend
node --test scripts/tests/harmony-updates.test.mjs
npm run build:web --prefix frontend
```

Run the Go checks with Go 1.26 or newer.

```sh
go test ./...
go test -race ./...
./scripts/build-workers.sh
```

The tests cover expired and concurrently redeemed codes, reused codes,
untrusted certificates, replay of a signed connection challenge, local
project authorization, online presence, and persisted device revocation.
On macOS or Windows, set `AGENTTETHER_TEST_SYSTEM_KEYRING=1` to run the pairing
integration against the actual per-user credential store.


The task suite runs a deterministic local Codex protocol fixture through the
real Hub, Worker, and event stream. To verify against an installed and signed-in
Codex CLI, run these opt-in tests. The approval test approves only its exact
harmless printf command.

```sh
AGENTTETHER_TEST_CODEX_BINARY="$(command -v codex)" \
  AGENTTETHER_TEST_CODEX_APPROVAL=1 \
  go test ./internal/worker -run '^TestRealCodex' -count=1 -v
```


To verify an observed native session and offline replay on a machine with
Codex installed:

```sh
AGENTTETHER_TEST_CODEX_BINARY="$(command -v codex)" \
  go test ./internal/worker -run 'TestNativeManualCodexRollout|TestManualAndManagedReplay' -count=1 -v
```


To run the isolated browser workflow against the generated Web bundle:

```sh
(cd frontend && npm ci && npm run typecheck && npm test && npm run build:web)
(cd frontend && npx playwright install chromium)
AGENTTETHER_UI_E2E=1 AGENTTETHER_UI_OUTPUT_DIR="$PWD/dist/stage4-evidence" \
  go test ./internal/worker -run '^TestBrowserUI$' -count=1 -v
```

The fixture starts a temporary TLS Hub and a deterministic Codex process.
It exercises login, QR redemption, dispatch, timeline reconnects, approvals,
and the service-worker click handler. The browser resize check covers a short
mobile viewport. Real APNs, FCM, and HarmonyOS Push Kit deliveries are separate
device tests.
