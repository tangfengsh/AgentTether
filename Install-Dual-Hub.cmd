@echo off
setlocal
cd /d "%~dp0" || exit /b 1
wsl.exe --exec bash ./install.sh dual-hub
set "installer_status=%ERRORLEVEL%"
if not "%installer_status%"=="0" echo Check the error above. Docker Desktop and its WSL integration must be running.
pause
exit /b %installer_status%
