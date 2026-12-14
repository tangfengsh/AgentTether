@echo off
setlocal
title AgentTether - Local Hub and Worker
set "AT_SETUP_SHA=__SETUP_SHA256__"
set "AT_ROOT=%LOCALAPPDATA%\AgentTetherQuickStart"
set "AT_BUILD=%AT_ROOT%\%AT_SETUP_SHA%\AgentTether-Setup"
set "AT_ARCH=%PROCESSOR_ARCHITECTURE%"
if defined PROCESSOR_ARCHITEW6432 set "AT_ARCH=%PROCESSOR_ARCHITEW6432%"
if /i "%AT_ARCH%"=="AMD64" goto install
if /i "%AT_ARCH%"=="ARM64" goto install
echo This installer requires Windows x64 or ARM64.
goto fail

:install
if exist "%AT_BUILD%\hub-native\web\index.html" goto launch
echo Downloading and verifying AgentTether...
powershell.exe -NoProfile -Command ^
 "$ErrorActionPreference='Stop'; [Net.ServicePointManager]::SecurityProtocol=[Net.SecurityProtocolType]::Tls12;" ^
 "$tmp=Join-Path $env:AT_ROOT ([guid]::NewGuid().ToString()); New-Item -ItemType Directory -Path $tmp -Force | Out-Null;" ^
 "try { $zip=Join-Path $tmp 'setup.zip'; $out=Join-Path $tmp 'out';" ^
 "Invoke-WebRequest -UseBasicParsing 'https://github.com/tangfengsh/AgentTether/releases/download/v0.1.0-beta/AgentTether-Setup.zip' -OutFile $zip;" ^
 "if ((Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash -ne $env:AT_SETUP_SHA) { throw 'Checksum mismatch. Download the current launcher from GitHub Releases.' };" ^
 "Expand-Archive -LiteralPath $zip -DestinationPath $out; [IO.Directory]::Move($out,(Split-Path -Parent $env:AT_BUILD))" ^
 "} finally { Remove-Item -Recurse -Force -LiteralPath $tmp }"
if errorlevel 1 goto fail

:launch
cd /d "%AT_BUILD%" || goto fail
set "AT_HUB=hub-native\agenttether-hub-windows-%AT_ARCH%.exe"
set "AT_WORKER=workers\agenttether-worker-windows-%AT_ARCH%.exe"
if not exist "%AT_HUB%" goto fail
if not exist "%AT_WORKER%" goto fail
echo Starting a private Hub on https://localhost:19443 ...
powershell.exe -NoProfile -Command ^
 "$ErrorActionPreference='Stop'; $state=Join-Path $env:AT_ROOT 'data';" ^
 "if (Get-NetTCPConnection -State Listen -LocalPort 19443 -ErrorAction SilentlyContinue) { throw 'Port 19443 in use. Close the previous local Hub before restarting.' };" ^
 "$hub=Start-Process -FilePath $env:AT_HUB -ArgumentList ('local -port 19443 -dir '+[char]34+$state+[char]34) -PassThru;" ^
 "for ($i=0; $i -lt 60; $i++) { Start-Sleep -Milliseconds 500; if ($hub.HasExited) {throw 'Hub failed to start'};" ^
 "if (Get-NetTCPConnection -State Listen -LocalAddress 127.0.0.1 -LocalPort 19443 -OwningProcess $hub.Id -ErrorAction SilentlyContinue) { Start-Process 'https://localhost:19443'; exit 0 } }; throw 'Hub startup timed out'"
if errorlevel 1 goto fail
echo Keep the Hub window open. Administrator token and local CA:
echo "%AT_ROOT%\data\hub.env"
echo "%AT_ROOT%\data\admin-tls\root.crt"
echo In Devices - Add computer, copy the one-time Worker command and paste it below.
"%AT_WORKER%" setup -expect-hub https://localhost:19443
if errorlevel 1 goto fail
pause
exit /b 0
:fail
echo AgentTether setup did not complete.
pause
exit /b 1
