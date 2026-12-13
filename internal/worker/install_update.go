package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"agenttether/internal/protocol"
)

func UpdateWindowsService(ctx context.Context) error {
	if runtime.GOOS != "windows" {
		return errors.New("the service update command is for a Windows Worker")
	}
	config, err := ConfigPath()
	if err != nil {
		return err
	}
	cfg, err := Load(config)
	if err != nil {
		return err
	}
	source, err := os.Executable()
	if err != nil {
		return err
	}
	target := filepath.Join(filepath.Dir(config), "bin", workerBinaryName())
	since := time.Now()
	if err := installWindowsUpdate(ctx, source, target); err != nil {
		return err
	}
	wait, stop := context.WithTimeout(ctx, 18*time.Second)
	defer stop()
	if err := waitForServiceConnection(wait, config, cfg.DeviceID, protocol.ReleaseVersion, since); err != nil {
		return fmt.Errorf("Worker v%s was installed but has not confirmed a Hub connection: %w\n%s\nLog: %s",
			protocol.ReleaseVersion, err, windowsWorkerTaskStatus(ctx), filepath.Join(filepath.Dir(config), "logs", "worker.log"))
	}
	fmt.Printf("Worker v%s connected to the Hub using the existing pairing.\n", protocol.ReleaseVersion)
	return nil
}

func installWindowsUpdate(ctx context.Context, source, target string) error {
	existing, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return Install(ctx)
	}
	if err != nil {
		return err
	}
	if !existing.Mode().IsRegular() {
		return errors.New("the existing Worker is not a regular executable")
	}
	sourceInfo, err := os.Stat(source)
	if err != nil {
		return err
	}
	if os.SameFile(sourceInfo, existing) {
		return registerService(ctx, target)
	}
	stage, err := os.MkdirTemp(filepath.Dir(target), ".worker-update-")
	if err != nil {
		return err
	}
	keepBackup := false
	defer func() {
		if !keepBackup {
			_ = os.RemoveAll(stage)
		}
	}()
	next := filepath.Join(stage, "worker-next.exe")
	previous := filepath.Join(stage, "worker-previous.exe")
	if err := copyExecutable(source, next); err != nil {
		return err
	}
	if err := copyExecutable(target, previous); err != nil {
		return err
	}
	if err := stopWindowsWorker(ctx, target); err != nil {
		return errors.Join(err, restartWindowsWorker())
	}
	if err := os.Rename(next, target); err != nil {
		return errors.Join(err, restartWindowsWorker())
	}
	if err := registerService(ctx, target); err != nil {
		recovery, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if stopErr := stopWindowsWorker(recovery, target); stopErr != nil {
			keepBackup = true
			return errors.Join(err, stopErr, fmt.Errorf("previous Worker saved at %s", previous))
		}
		if replaceErr := os.Rename(previous, target); replaceErr != nil {
			keepBackup = true
			return errors.Join(err, replaceErr, fmt.Errorf("previous Worker saved at %s", previous))
		}
		return errors.Join(err, registerWindowsTask(recovery, target, "run -background"))
	}
	return nil
}

func restartWindowsWorker() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := runWindowsWorkerTaskScript(ctx, "Start-ScheduledTask -TaskName $taskName")
	return err
}

func stopWindowsWorker(ctx context.Context, binary string) error {
	const script = `
$task = Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
if ($task -and $task.State -eq 'Running') {
    Stop-ScheduledTask -InputObject $task
}
$supervisor = Join-Path (Split-Path -LiteralPath $env:AGENTTETHER_UPDATE_TARGET) 'agenttether-worker-service.exe'
$workers = @(Get-Process -Name 'agenttether-worker','agenttether-worker-service' -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and ($_.Path -eq $env:AGENTTETHER_UPDATE_TARGET -or $_.Path -eq $supervisor) })
if ($workers.Count -gt 0) {
    Stop-Process -InputObject $workers
    $workers | Wait-Process -Timeout 8
}
`
	if output, err := runWindowsWorkerTaskScript(ctx, script, "AGENTTETHER_UPDATE_TARGET="+binary); err != nil {
		return fmt.Errorf("stop the existing Windows Worker: %w (%s)", err, output)
	}
	return nil
}

func registerWindowsTask(ctx context.Context, executable, arguments string) error {
	const script = `
$exe = $env:AGENTTETHER_INSTALL_EXE
$directory = Split-Path -LiteralPath $exe
$action = New-ScheduledTaskAction -Execute $exe -Argument $env:AGENTTETHER_INSTALL_ARGUMENTS -WorkingDirectory $directory
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $user.Name
$principal = New-ScheduledTaskPrincipal -UserId $user.Name -LogonType Interactive -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Force | Out-Null
Start-ScheduledTask -TaskName $taskName
$programs = [Environment]::GetFolderPath([Environment+SpecialFolder]::Programs)
if ($programs -and $env:AGENTTETHER_INSTALL_ARGUMENTS -like 'run-service*') {
    $check = @'
@echo off
"%APPDATA%\AgentTether\bin\agenttether-worker.exe" update-check
pause
'@
    try {
        $checkFile = Join-Path $directory 'check-worker-update.cmd'
        [IO.File]::WriteAllText($checkFile, $check)
        $shortcut = (New-Object -ComObject WScript.Shell).CreateShortcut((Join-Path $programs 'AgentTether Worker.lnk'))
        $shortcut.TargetPath = Join-Path $env:SystemRoot 'System32\cmd.exe'
        $shortcut.Arguments = '/d /c ""' + $checkFile + '""'
        $shortcut.Save()
    } catch {
        Write-Warning 'AgentTether Worker update-check shortcut could not be created.'
    }
}
`
	output, err := runWindowsWorkerTaskScript(ctx, script, "AGENTTETHER_INSTALL_EXE="+executable, "AGENTTETHER_INSTALL_ARGUMENTS="+arguments)
	if err != nil {
		return fmt.Errorf("register Windows user scheduled task: %w (%s)", err, output)
	}
	return nil
}

func windowsWorkerTaskStatus(ctx context.Context) string {
	request, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	output, err := runWindowsWorkerTaskScript(request, `
$task = Get-ScheduledTask -TaskName $taskName
$last = Get-ScheduledTaskInfo -TaskName $taskName
'Scheduled task: {0}, last result: 0x{1:X8}' -f $task.State, $last.LastTaskResult
`)
	if err != nil {
		return "Could not read the Worker scheduled task status."
	}
	return string(bytes.TrimSpace(output))
}

func runWindowsWorkerTaskScript(ctx context.Context, script string, environment ...string) ([]byte, error) {
	host := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	const header = `
$ErrorActionPreference = 'Stop'
$user = [Security.Principal.WindowsIdentity]::GetCurrent()
$taskName = 'AgentTether Worker ' + $user.User.Value
`
	cmd := exec.CommandContext(ctx, host, "-NoProfile", "-NonInteractive", "-Command", header+script)
	cmd.Env = append(os.Environ(), environment...)
	return cmd.CombinedOutput()
}
