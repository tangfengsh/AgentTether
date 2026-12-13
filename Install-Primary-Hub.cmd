@echo off
setlocal
set "choose="
if "%~1"=="" set "choose=-ChooseDirectory"
powershell.exe -NoLogo -NoProfile -ExecutionPolicy Bypass -File "%~dp0scripts\install-primary-hub.ps1" %choose% %*
set "installer_status=%ERRORLEVEL%"
if not "%installer_status%"=="0" echo Primary Hub installation failed. Run this installer from an administrator PowerShell to see the detailed error.
if "%~1"=="" pause
exit /b %installer_status%
