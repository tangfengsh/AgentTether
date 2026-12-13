@echo off
setlocal
cd /d "%~dp0" || exit /b 1
wsl.exe --exec bash ./Install-Local-Hub.command
set "installer_status=%ERRORLEVEL%"
if not "%installer_status%"=="0" echo Check the error above. Start Docker Desktop and enable WSL integration for the default distribution.
pause
exit /b %installer_status%
