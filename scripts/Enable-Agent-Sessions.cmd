@echo off
setlocal
echo AgentTether will share this Windows user's local Agent sessions with their paired Hub.
echo Worker package version:
"%~dp0agenttether-worker-windows-amd64.exe" --version
echo Installing and waiting for the Worker to connect to the Hub...
"%~dp0agenttether-worker-windows-amd64.exe" observe-agents -update-service
if errorlevel 1 (
    echo AgentTether could not confirm this Worker is online. See the details above.
    pause
    exit /b 1
)
echo Agent sessions are enabled. Open AgentTether to see the Worker online.
pause
