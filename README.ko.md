# AgentTether

[English](README.md) · [简体中文](README.zh-CN.md) · [繁體中文](README.zh-TW.md) · [日本語](README.ja.md) · **한국어** · [Español](README.es.md) · [Português (Brasil)](README.pt-BR.md) · [MIT](LICENSE)

AgentTether는 직접 운영하는 Hub와 Windows, macOS, Ubuntu 데스크톱의 Worker를 연결합니다. 웹이나 휴대전화에서 세션을 열고, 작업을 보내고, 승인 요청을 처리하고, 실시간 진행 상황을 확인할 수 있습니다. 작업은 대상 컴퓨터에서 실행됩니다. 웹, iOS, Android, HarmonyOS NEXT를 지원합니다.

[빠른 설치](#local-start) · [소스에서 설치](README.md#quick-start-from-source) · [업데이트 방법](README.md#how-updates-work) · [배포 구성별 설치 명령어 (영어)](README.md#install-the-hub-or-worker)

<a id="local-start"></a>

## 로컬 Hub와 Worker 시작하기

새로 페어링한 Worker는 기본적으로 기존 및 새 로컬 Agent 세션을 동기화합니다. 기본적으로 Hub 소유자만 볼 수 있습니다. 공유 설정에서 로컬 작업의 조회, 조작, 승인 권한을 따로 부여합니다. 조작과 승인에는 조회 권한도 필요합니다. 프로젝트를 지정하면 ID가 일치하는 세션만 표시됩니다. 끄려면 기기 → 컴퓨터 추가에서 동기화를 해제하거나 `install` 또는 `pair`에 `-observe-agents=false`를 지정하세요.

[베타 다운로드 페이지](https://github.com/tangfengsh/AgentTether/releases/tag/v0.1.0-beta)에서 운영체제에 맞는 시작 패키지를 선택하세요. `BUILD`를 빌드 번호로 바꾸고 같은 빌드의 `SHA256SUMS-BUILD.txt`로 파일을 검증하세요. 기존 Hub에 연결하려면 클라이언트를 사용하세요. Worker만 추가하려면 ‘기기 → 컴퓨터 추가’를 여세요.

**Windows**　일반 사용자로 `AgentTether-Start-BUILD.cmd`를 두 번 클릭하세요. 실행기가 x64 또는 ARM64를 자동으로 선택하고 패키지를 다운로드해 검증한 뒤 관리 화면을 엽니다. 로그인 후 ‘기기 → 컴퓨터 추가’의 일회용 명령을 실행기에 붙여 넣어 페어링하세요. Hub 창은 열어 두세요. 데이터는 `%LOCALAPPDATA%\AgentTetherQuickStart\data`에 저장됩니다. Git, Docker, WSL은 필요 없습니다.

**macOS**　`AgentTether-Start-macOS-BUILD.zip`의 압축을 모두 풀고 `Start.command`를 두 번 클릭하세요. Apple Silicon과 Intel을 지원하며 Docker가 필요 없습니다. Worker가 자동으로 페어링되며 키체인 접근 권한을 요청할 수 있습니다. 베타 패키지는 Apple 공증을 받지 않아 실행이 차단될 수 있습니다. 저장 위치는 `~/Library/Application Support/AgentTetherQuickStart`입니다.

**Ubuntu 데스크톱**　아키텍처에 맞는 DEB(amd64 또는 arm64)를 다운로드한 후 다운로드 폴더에서 다음 명령을 실행하세요.

```bash
sudo apt install "./AgentTether-Start-Ubuntu-$(dpkg --print-architecture)-BUILD.deb"
```

일반 사용자로 데스크톱에 로그인하고 GNOME 키 모음의 잠금을 해제한 뒤 앱 메뉴에서 **AgentTether Local**을 여세요. Worker는 자동으로 페어링됩니다. 데이터는 `~/.local/share/AgentTetherQuickStart`에 저장됩니다. 시스템 서비스는 설치되지 않습니다. 데스크톱 환경이 없는 서버는 [네이티브 Hub](README.md#native-single-hub)를 사용하세요.

관리 화면 `https://localhost:19443`은 이 컴퓨터에서만 열 수 있습니다. 터미널에 표시된 경로의 `hub.env`에 있는 관리자 토큰으로 로그인하세요. 로컬 CA 파일은 `admin-tls/root.crt`입니다. macOS와 Ubuntu에서는 터미널을 열어 두세요. Ctrl+C로 두 프로세스를 모두 중지할 수 있습니다. 다시 시작해도 기존 데이터가 유지됩니다.

## Codex 질문에 답하기

휴대폰이나 데스크톱에서 **승인 대기** 를 열거나 원래 대화에서 **질문 보기** 를 선택하세요. 선택지를 고르거나 답변을 직접 입력한 다음 질문마다 **답변 제출** 을 누르세요. Worker는 원격 답변 권한과 미응답 여부를 확인하고 원래 턴에만 답변을 보냅니다. 새 턴을 시작하거나 명령을 승인하지 않습니다.

원래 대화의 질문 카드에서도 바로 답할 수 있습니다. Codex가 수신을 확인하면 카드에 답변 완료로 표시됩니다.

원래 턴에 연결할 수 없고 답변이 전송되지 않았음이 확인되면 내용을 검토한 후 전송을 예약할 수 있습니다. 최대 15분 동안 기다렸다가 턴이 끝나면 같은 대화에 일반 메시지로 보냅니다. 이미 끝난 경우 카드에서 빈 답장란을 채운 뒤 직접 보낼 수 있습니다.

## Claude Code 질문에 답하기

Hub와 Worker를 업데이트한 뒤 휴대폰에서 **질문 보기** 를 선택하세요. AgentTether에서 시작한 작업에는 바로 답할 수 있습니다. 직접 여는 터미널에서는 [설정 안내](README.md#answer-claude-code-questions)에 따라 `claude-hooks` 를 활성화하면 원래 턴으로 답변이 전달됩니다.

**인계 필요** 가 표시되면 답을 선택하고 **답변 검토** 를 누르세요. **인계를 확인하고 보내기** 를 누르면 로컬 Claude Code 프로세스가 종료되고 답변이 원래 세션에 새 메시지로 전송됩니다. 인계는 Worker가 확인할 수 있는 macOS 대화형 터미널과 Claude 백그라운드 세션에서 지원됩니다. **보기 전용** 이면 원래 터미널에서 답하세요.

## Codex Skills

두 Hub와 모든 Worker를 업데이트하세요. 휴대폰 또는 데스크톱의 **设置 → 技能中心 → Worker 管理** 에서 컴퓨터별로 **设置目录** 또는 **对比与设置** 를 선택하고 해당 컴퓨터의 절대 경로를 입력하세요. **对比目录** 는 이름과 파일 지문만 읽습니다. 미설정 Worker는 로컬 Skill을 자동으로 검색하지 않습니다.

Agent와 업로드, 다운로드 또는 재사용할 Skill을 선택하세요. 이름이 같고 내용이 다르면 기본으로 로컬 버전을 유지합니다. 개인 정보를 확인하고 확정하면 새 할당의 양방향 동기화가 시작됩니다. 기존 파일과 심볼릭 링크는 보존하며 별도 복사본 경로는 **管理安装** 에 표시합니다. **共享技能库** 에서 할당과 동기화 방식을 변경하고 **版本历史** 에서 복원하세요. [자세한 안내](README.md#sync-codex-skills-across-workers)

## 여러 Hub 및 멤버 공유

휴대폰이나 데스크톱을 페어링할 때 Hub 소유자 또는 기존 멤버를 선택하세요. 소유자 코드는 모든 권한을 부여하므로 본인 기기에서만 사용하세요. 새 멤버 코드는 해당 멤버의 미사용 초대를 대체합니다. 로그인 전에 이름을 확인하세요. 로그인 세션 목록에서 각 기기의 사용자를 확인하고 개별 기기의 연결을 끊을 수 있습니다.

소유자와 공유 멤버 모두 **설정 → 다른 Hub로 전환**에서 연결을 바꿀 수 있습니다. Windows에서는 **저장한 Hub 관리**에서 연결을 추가하거나 이름을 변경하세요. 페어링이 확인된 주 노드와 대기 노드는 같은 계정일 때 한 항목으로 표시됩니다. 소유자와 공유 멤버의 로그인은 따로 선택할 수 있습니다. 브라우저에서는 Hub마다 다른 호스트 이름을 사용하세요. 두 노드와 Worker를 업데이트한 뒤 주 Hub의 공유 설정에서 신뢰하는 멤버를 전체 Hub 또는 지정한 Worker에 초대하고 프로젝트, 작업, Git, Skills 권한을 설정하세요. 초대는 10분 동안 한 번만 사용할 수 있습니다. 멤버에게는 클라이언트만 필요하며 기존 로그인과 페어링은 유지됩니다.

페어링한 Hub에서 ‘예비 연결로 전환’과 ‘기본 연결로 복귀’는 같은 Hub의 연결 주소만 변경합니다. ‘다른 Hub로 전환’을 선택하면 다른 컴퓨터와 세션이 열립니다.

공유 멤버와 소유자는 같은 화면에서 작업을 할당합니다. 사용 가능한 컴퓨터가 자동으로 선택되고 권한에 따라 프로젝트, Agent, 모델 및 Git 옵션이 표시됩니다. 프로젝트는 이름으로 검색할 수 있습니다.

Hub 소유자는 해당 Hub의 모든 대화를 보고 멤버별 작업 통계를 확인하거나 작성자로 필터링할 수 있습니다. 기본적으로 멤버는 현재 허용된 프로젝트에서 자신의 작업만 볼 수 있습니다. 다른 사람의 작업 조회, 제어, 승인에는 각각 권한이 필요합니다. 개인 공간과 보관은 본인의 화면에만 적용됩니다. 기록 검색과 작업 사본의 변경 사항 확인도 가능합니다. Hub와 Worker를 업데이트하면 후속 질문은 원래 디렉터리에서 기존 Codex 또는 Claude Code 세션을 재개합니다. 스테이징 여부와 관계없이 변경 사항과 추적되지 않은 파일을 유지하며 자동으로 풀, 커밋, 푸시 또는 PR 생성을 하지 않습니다. 네이티브 기록이 없는 이전 작업은 첫 후속 질문에 대화 발췌를 사용할 수 있습니다. 원래 디렉터리가 없으면 중지합니다.

작업마다 Git 복사본을 만들고 기본적으로 Worker의 인증과 소유자가 확인한 멤버 이름 및 이메일을 사용합니다. Hub와 Worker를 업데이트한 후 신뢰하는 멤버에게 ‘이 컴퓨터의 Agent 재사용’을 허용하면 별도 API 키 없이 이 컴퓨터에 로그인된 Codex를 사용할 수 있습니다. 해당 계정의 사용량에 반영됩니다. Worker는 로그인 및 갱신 전에 컴퓨터와 현재 턴의 권한을 확인합니다. 로그인 파일과 갱신 토큰은 작업 폴더나 Hub에 복사되지 않습니다. 외부 로그인을 지원하는 Codex가 필요합니다. 기존 Codex API 키가 있으면 우선 사용하고 Claude Code는 기존 서비스 설정을 유지합니다. 대기 노드는 주 노드에서 권한을 확인할 수 없으면 멤버 접근을 거부합니다. 같은 OS 계정의 별도 폴더만으로는 신뢰할 수 없는 코드를 격리할 수 없습니다. 제한된 계정이나 전용 Worker를 사용하세요. [자세히](README.md#hub-sharing)

## 휴대폰 세션 도구

Hub, Worker, 클라이언트를 함께 업데이트하세요. 최근 세션을 길게 누르거나 ‘⋯ → 세션 정리’에서 이 기기의 상단 고정, 즐겨찾기, 별칭, 숨김, 읽지 않음 표시를 설정할 수 있습니다. 이전 메시지를 검색하고 일부를 인용하거나 `/`로 프로젝트별 또는 공통 명령과 컴퓨터가 보고한 Skill을 선택하세요. 전송 대기열에서 텍스트 명령을 최대 30개까지 정렬, 편집, 병합할 수 있습니다. 시작한 후 이 Hub를 화면에 열어 두세요. 이전 턴이 성공하면 다음 명령을 보냅니다. 편집하거나 실패하거나 결과가 불확실하면 일시 정지됩니다. 첨부 파일은 직접 전송하세요.

iOS와 Android에서 ‘설정 → 모든 Hub’를 누르면 로그인한 여러 Hub의 최근 세션과 승인 대기를 함께 표시합니다. 같은 계정의 주 서버와 대기 서버는 한 번만 표시됩니다. 브라우저에서는 사이트별로 로그인합니다. 설정에서 알림 유형을 정하거나 세션 알림을 끌 수 있으며 Codex가 마지막으로 보고한 사용 한도도 볼 수 있습니다.

Hub 소유자는 작업 실행이 허용된 등록 프로젝트에서 파일 이름을 검색하고 1 MiB 이하의 텍스트와 지원 이미지를 보거나 다운로드할 수 있습니다. `@`로 경로를 참조하세요. 별도 터미널은 기본적으로 꺼져 있습니다. 켜면 소유자가 Worker의 OS 계정 권한으로 프로젝트 외부에도 접근할 수 있습니다. 웹 미리보기에는 Chromium 또는 Chrome이 필요하며 명시적으로 공유한 로컬 경로에서 GET 요청만 사용합니다. 페이지를 조작하고 스크린샷에 주석을 달아 PNG로 초안에 추가할 수 있습니다.

Worker 컴퓨터에서 `repo`와 URL을 바꾸고 필요한 명령만 실행하세요. Windows에서는 `agenttether-worker.exe`를 사용합니다. 첫 명령에서 `-enable`을 빼면 터미널 권한이 꺼지고 두 번째 명령에 `-disable`을 더하면 공유가 해제됩니다.

```sh
agenttether-worker project-terminal -id repo -enable
agenttether-worker report-share -url http://127.0.0.1:8790/
```

[기술 참조](README.md#phone-session-tools)

## Windows 데스크톱 버전

Windows에서 왼쪽 상단 AgentTether 옆의 Hub 이름을 클릭하거나 **Ctrl+Shift+H** 를 누르세요. 이름, 계정, 전체 주소를 보고 전환할 수 있습니다. 다시 시작하면 마지막 Hub가 열리며 `hub-url.txt`의 주소도 유지됩니다. **설정 → 저장한 Hub 관리** 에서 추가하거나 이름을 바꾸세요. 페이지가 열리지 않으면 **Alt+Space** 를 누르고 **切换到其他 Hub** 를 선택하세요.

`AgentTether-Windows-BUILD.zip`의 압축을 원하는 폴더에 풉니다. Intel 또는 AMD x64 PC에서는 `AgentTether.exe`, ARM64 PC에서는 `AgentTether-arm64.exe`를 실행합니다. 실행 파일 옆의 `hub-url.txt`에 Hub의 HTTPS 주소를 입력합니다. 로그인 후 오른쪽 위의 공간 이름에서 공간을 전환하거나 관리할 수 있습니다. 업데이트할 때는 기존 `hub-url.txt`를 유지하세요. [빌드 방법 (영어)](README.md#windows-desktop-console)

소유자와 공유 멤버 모두 설정 → 데스크톱 앱에서 Windows 클라이언트를 업데이트할 수 있습니다. 업데이트 채널이 설정되지 않은 경우 Hub에서 패키지를 다운로드하고 앱을 종료한 뒤 실행 파일만 교체하세요. `hub-url.txt`와 인증서는 유지하세요. [Hub에 자동 게시](README.md#rolling-beta)

설치 또는 재시작에 실패하면 설정 → 데스크톱 앱에서 복구 도구를 다운로드하세요. 데스크톱 창을 모두 닫고 `AgentTether-Upgrade.exe`를 실행한 다음 기존 프로그램을 선택하세요. 도구를 사용할 수 없으면 ZIP을 풀고 해당 실행 파일만 교체하세요. 기존 `hub-url.txt`와 인증서는 유지하세요.

설정 → 데스크톱 앱 페어링에서 Windows 앱에 표시된 주소를 선택하고 일회용 링크를 생성해 복사하세요. 공개 주소가 설정된 경우 기본으로 선택됩니다. 비밀번호 로그인은 관리 주소에서만 가능합니다.

## 연결 방식 선택

| 방식 | 적합한 경우 | 데이터 저장 위치 |
| --- | --- | --- |
| 로컬 또는 LAN Hub | 기기에서 사설 네트워크로 Hub에 접근할 수 있음 | 해당 Hub |
| Tailscale Serve | 클라이언트와 Worker가 같은 tailnet에 속함 | 기존 Hub |
| Tailscale Funnel | 사설 Hub의 모바일 웹을 인터넷에 공개하고 싶음 | 기존 Hub |
| 공인 IP로 HTTPS 직접 접속 | 공인 IP가 있는 컴퓨터에서 Hub를 직접 운영 | 공개 컴퓨터의 Hub |
| 자체 호스팅 릴레이 | 공개 컴퓨터를 통해 기존 사설 Hub에 연결 | 사설 Hub |
| 사용자 지정 HTTPS 리버스 프록시 | TLS 및 WebSocket 프록시를 이미 운영 중 | 프록시 뒤의 Hub |
| 이중 Hub 고가용성 | 한 사이트에 장애가 나도 연결 가능한 Worker를 계속 사용 | 각 Hub의 SQLite에 동기화된 전체 기록 저장 |

**고가용성**은 장애 상황에서 어떤 서비스를 유지할 수 있는지 설명합니다. **클러스터**는 함께 동작하는 여러 노드의 구성입니다. 한 Hub로 연결되는 여러 입구를 두면 접속 경로를 이중화할 수 있습니다. 두 Hub의 장애 조치에는 상태 복제와 인계가 필요합니다. 공개 컴퓨터에서 Hub를 실행하면 **자체 호스팅 Hub**, 다른 Hub로 연결을 전달하면 **자체 호스팅 릴레이**입니다.

## 설치 방식과 로컬 포트

일반 설치 ZIP에는 Windows, Linux, macOS용 [네이티브 Hub](README.md#native-single-hub)가 들어 있습니다. `AGENTTETHER_LISTEN`으로 로컬 수신 주소와 포트를 지정합니다. Windows 네이티브 주 Hub에서는 `-ProxyPort`로 로컬 HTTP 포트를, `-AdminPort`로 관리 포트를 지정합니다. [Docker 로컬 포트 및 리버스 프록시 설정 예시](README.md#choose-local-service-ports)

아래는 Docker 설치 절차입니다.

저장소 루트에서 실행합니다. Bash, OpenSSL, curl, Docker, Docker Compose v2.24.4 이상이 필요합니다. Windows 호스트에서는 Docker Desktop 연동을 켠 WSL의 Bash를 사용할 수 있습니다. 스크립트가 별도 Compose 프로젝트를 만들고 사설 관리 URL, CA 인증서, 관리자 토큰 파일 경로를 출력합니다.

### 로컬 또는 LAN Hub

```sh
./scripts/self-host.sh local
```

기본 관리 URL은 `https://localhost:8443`입니다. 관리할 기기에서 생성된 CA 인증서를 신뢰하도록 설정한 뒤, 관리자 토큰 파일의 값으로 로그인합니다. **设备 → 添加电脑**에서 Worker를 페어링합니다. 새로 설치할 때 LAN에서 접속할 수 있게 하려면 Hub 호스트의 사설 IPv4 주소를 지정합니다.

```sh
AGENTTETHER_SETUP_PRIVATE_IP=192.168.1.20 ./scripts/self-host.sh local
```

페어링할 때 사용한 사설 주소를 유지하세요. 같은 명령을 다시 실행하면 데이터, 토큰, 인증서를 재사용합니다.

### 공인 IP로 HTTPS 직접 접속

휴대전화용 도메인이 Hub 호스트의 공인 IP를 가리키도록 설정하고 외부의 TCP 80, 443 접속을 허용합니다. 공유기 NAT 뒤에 있다면 Hub 컴퓨터로 두 포트를 포워딩합니다. DNS 전용 레코드를 사용하면 휴대전화에서 직접 접속합니다. Caddy가 공개 인증서를 발급하고 갱신합니다.

```sh
./scripts/self-host.sh public phone.example.com
```

다른 네트워크의 Worker도 직접 접속해야 하면 같은 공인 IP를 가리키는 Worker 전용 도메인을 추가합니다.

```sh
./scripts/self-host.sh public phone.example.com worker.example.com
```

사설 관리 화면의 **设置 → 连接手机 → 外网手机浏览器**에서 QR 코드를 만든 뒤 휴대전화로 스캔합니다. Worker는 기기 초대로 페어링합니다. 모바일 웹, Worker, 사설 관리 인터페이스는 각각 전용 주소를 사용합니다. DNS와 인증서가 준비되면 외부 네트워크에서 모바일 URL을 확인하세요.

### 자체 호스팅 릴레이

`phone.example.com`을 공개 게이트웨이의 IP로 설정하고 TCP 80, 443을 열어 둡니다. 게이트웨이에서 실행합니다.

```sh
./scripts/self-host.sh relay phone.example.com
```

릴레이 토큰이 있는 `relay.invite` 파일을 사설 Hub로 비공개 전송한 뒤 그 컴퓨터에서 실행합니다.

```sh
./scripts/self-host.sh connect /path/to/relay.invite
```

사설 Hub의 커넥터가 WSS 443으로 공개 게이트웨이에 연결합니다. 게이트웨이는 모바일 웹과 실시간 연결을 전달합니다. 관리자와 Worker 인터페이스는 사설 Hub에서 제공됩니다. 기존 Hub는 원래 Compose 프로젝트와 데이터 볼륨을 유지하면서 [릴레이 연결 절차](README.md#relay-phone-traffic-to-a-private-hub)를 따르세요.

## Tailscale 및 사용자 지정 HTTPS

- **Serve**. [수동 Hub 설치](README.md#start-the-hub)에서 `AGENTTETHER_PUBLIC_URL`을 노드의 `https://<node>.<tailnet>.ts.net`으로 설정합니다. tailnet HTTPS를 활성화한 뒤 Hub 호스트에서 `tailscale serve --bg http://127.0.0.1:8080`을 실행합니다. [공식 문서](https://tailscale.com/docs/features/tailscale-serve)
- **Funnel**. [공개 절차](README.md#publish-the-phone-browser-entrance-with-tailscale-funnel)에 따라 tailnet에 노드를 등록한 뒤 전용 `.ts.net` 주소를 모바일 Web 소켓에 연결합니다. 사설 관리 콘솔에서 QR 코드를 생성합니다.
- **사용자 지정 HTTPS**. [수동 Hub 설치](README.md#start-the-hub)의 루프백 HTTP 서비스 앞에 HTTPS 프록시를 두고 WebSocket 업그레이드를 전달합니다.

## 휴대전화와 Worker

- 브라우저와 HarmonyOS NEXT에서는 공개 모바일 웹을 사용할 수 있습니다. iOS와 Android 네이티브 앱은 사설 Hub에서 페어링합니다. [휴대전화 연결](README.md#open-the-control-console)
- HarmonyOS NEXT 앱 설정에서 휴대폰에 저장한 개인 및 공유 Hub를 전환하고 앱 버전(1.0.0부터)과 현재 Hub의 화면 버전(OTA 1부터)을 확인할 수 있습니다. 앱을 시작하거나 포그라운드로 돌아올 때, 업데이트를 확인할 때 화면 버전을 검사합니다. 보내지 않은 초안이 있거나 녹음 중이면 기다렸다가 작업이 끝나면 자동으로 업데이트합니다. HAP는 기존 설치 경로로 업데이트합니다. Hub를 전환한 뒤 다시 로그인해야 할 수 있습니다. 홈 화면에서 뒤로 가면 앱이 백그라운드로 전환됩니다.
- [Worker 페어링 안내](README.md#pair-and-authorize-a-computer)에 따라 작업 디렉터리 권한이 있는 사용자 계정으로 설치하고 실행합니다.
- Hub에서 [서명된 Worker 업데이트](README.md#manage-signed-worker-updates)를 배포할 수 있습니다. [영어 전체 문서](README.md)에는 세션, 승인, 알림 및 검증 절차가 있습니다.

**작업별 모델 선택**　Hub와 Worker를 업데이트한 뒤 ‘새 작업’ 또는 ‘이 대화에서 작업 보내기’에서 컴퓨터와 에이전트를 선택합니다. ‘모델’ 옆의 ‘에이전트 기본값’을 눌러 사용 가능한 모델을 선택하세요. Codex는 추론 수준도 선택할 수 있습니다. ‘설정 적용’을 누르면 이번 작업에만 적용되며 컴퓨터나 에이전트를 바꾸면 기본값으로 돌아갑니다. [작업 보내기 안내](README.md#dispatch-an-agent-task)

## 여러 봇을 사용하는 워크플로

Hub 소유자는 **설정 → 봇 관리** 또는 **새 작업 → 봇 관리**에서 봇을 추가하거나 복제하고 컴퓨터, 에이전트, 역할, 지침, 메모리, 필수 스킬 폴더 이름을 지정합니다. **봇 사용**은 수동 및 자동 선택을 허용합니다. 하위 작업을 위임하려면 **작업 오케스트레이션**도 허용하세요. 멤버는 계정과 컴퓨터에서 허용한 로컬 스킬을 사용합니다. 필수 스킬이 없거나 권한이 없으면 봇이 시작되지 않습니다. 일반 작업, Bot 인계, 추가 질문에는 동일한 컴퓨터별 Agent 재사용 권한이 적용됩니다. Bot마다 API 키를 따로 설정할 필요가 없습니다.

**자동 선택**에서 역할별 컴퓨터 기본값을 정하고 프로젝트별로 재정의하세요. 자동 할당, 먼저 묻기, 현재 에이전트 중 선택할 수 있습니다. 요구사항 검토를 요청하거나 PR 링크를 붙여 넣으면 담당을 확인하고 이번에만 변경할 수 있습니다. 컴퓨터의 에이전트와 스킬이 위임 시점을 정하고 결과는 원래 작업으로 돌아갑니다.

Hub와 Worker를 업데이트한 후 휴대전화나 데스크톱에서 **설정 → 여러 컴퓨터 워크플로**를 열고 같은 기준 커밋이 있는 Git 프로젝트를 연결합니다. 템플릿을 선택하고 각 단계에 여러 봇을 지정할 수 있습니다. 서로 다른 컴퓨터에서는 병렬로, 같은 컴퓨터에서는 순서대로 실행합니다. 팀, 역할 지침, 프로젝트 기본값을 저장할 수 있습니다. 모델은 이번 작업, 봇, 프로젝트, 에이전트 기본값 순으로 결정됩니다. 계획을 확인한 후 시작하세요. 코드 결함이 확인되면 0~3회 자동 수정하고 마지막에 직접 승인합니다. 수정 후 새 커밋에서 검토와 테스트를 다시 진행합니다. 통과 또는 결함 보고에 전체 HEAD 해시가 없거나 이번 커밋과 다르면 Worker가 워크플로를 중단합니다. [상세 가이드](README.md#multi-bot-workflows)를 참고하세요.

## 이중 Hub 고가용성

각 Hub는 별도의 SQLite 데이터베이스를 사용하며 세션, 첨부 파일, 작업 및 수신 확인을 동기화합니다. 새 Hub가 오프라인이면 기존 Hub가 연결할 수 있는 Worker를 인계받습니다.

Windows 네이티브 기본 Hub가 이미 설치되어 있다면 압축을 푼 듀얼 Hub 패키지 폴더에서 관리자 권한으로 `.\Install-Primary-Hub.cmd -UpgradeOnly -DatabaseOnSystemDrive` 명령을 실행하세요. 기본 Hub가 잠시 중지되고 SQLite 데이터베이스만 로컬 NTFS 시스템 드라이브의 Program Files로 이동합니다. 프로그램, 설정 파일과 로그의 위치는 그대로 유지됩니다. 이후 업데이트는 `hub.env`의 `AGENTTETHER_DB`가 가리키는 데이터베이스를 사용하며 복구를 위해 이전 사본을 보관합니다.

기존 Worker 등록 정보는 동기화됩니다. 새 Worker는 페어링하려는 Hub에서 초대를 생성합니다. [설치 방법](README.md#dual-hub-high-availability)
