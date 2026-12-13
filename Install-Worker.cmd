@echo off
setlocal
set "worker_arch="
set "platform_arch=%PROCESSOR_ARCHITECTURE%"
if defined PROCESSOR_ARCHITEW6432 set "platform_arch=%PROCESSOR_ARCHITEW6432%"
if /i "%platform_arch%"=="AMD64" set "worker_arch=amd64"
if /i "%platform_arch%"=="ARM64" set "worker_arch=arm64"
if not defined worker_arch (
  echo Worker installation supports Windows x64 and arm64.
  pause
  exit /b 1
)
set "worker=%~dp0workers\agenttether-worker-windows-%worker_arch%.exe"
if not exist "%worker%" (
  echo The Worker binary is missing. Extract the full AgentTether setup ZIP.
  pause
  exit /b 1
)
"%worker%" setup
set "installer_status=%ERRORLEVEL%"
pause
exit /b %installer_status%
