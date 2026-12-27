package main

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func repairDesktop() error {
	const ok = 1
	if repairMessage(repairText(
		"Close the old AgentTether window, then continue and select its original program file. The tool will verify and install the update.",
		"请先退出旧版 AgentTether，再继续并选择原来的程序文件。修复工具会验证并安装签名更新。",
	), windows.MB_OKCANCEL|windows.MB_ICONINFORMATION) != ok {
		return nil
	}
	target, err := selectDesktopExecutable()
	if err != nil || target == "" {
		return err
	}
	original, err := os.Lstat(target)
	if err != nil {
		return err
	}
	// Resolve the file ID now. On Windows FileInfo may otherwise look up the
	// ID by name only after the download, when the file may have changed.
	if !original.Mode().IsRegular() || !os.SameFile(original, original) {
		return errors.New(repairText("Select a regular AgentTether program file.", "请选择 AgentTether 的原始程序文件。"))
	}
	arch, current, err := desktopTarget(target)
	if err != nil {
		return err
	}
	fmt.Printf("AgentTether %s · %s\n", current, arch)
	origin, pinned, err := desktopConnection(filepath.Dir(target), nil)
	if err != nil {
		return err
	}
	var pair desktopPair
	if data, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil {
		pair = readDesktopPair(filepath.Join(data, "AgentTether", "desktop-pair.json"), origin)
	}
	fmt.Println(repairText("Checking for a signed update…", "正在检查签名更新…"))
	lastStep := ""
	result := fetchDesktopUpdate(desktopUpdateRequest{
		origins: []string{pair.Home, pair.Office, origin}, management: origin, pinned: pinned,
		current: current, expected: desktopVersion, arch: arch, target: target, install: true, original: original,
		report: func(update desktopUpdate) {
			if update.Step == "download" && update.Total > 0 {
				fmt.Printf("\r%s %3d%%", repairText("Downloading update", "正在下载更新"), update.Received*100/update.Total)
			} else if update.Step != lastStep {
				fmt.Println("\n" + repairStep(update.Step))
			}
			lastStep = update.Step
		},
	})
	if result.Status == "current" {
		repairMessage(repairText("This desktop app is already up to date.", "所选桌面程序已是最新版本。"), windows.MB_OK|windows.MB_ICONINFORMATION)
		return nil
	}
	if result.Status != "restarting" {
		hint := repairStep(result.Step)
		switch result.Reason {
		case "denied":
			hint = repairText("Windows denied access. Check that you can write to the program folder.", "Windows 拒绝了访问。请检查程序目录是否可写。")
		case "locked", "busy":
			hint = repairText("Close all AgentTether desktop windows and retry.", "请退出所有 AgentTether 桌面窗口后重试。")
		case "changed":
			hint = repairText("The program file changed. Select it again.", "程序文件已变更，请重新选择。")
		case "disk":
			hint = repairText("Free up disk space and retry.", "请清理磁盘空间后重试。")
		case "restore":
			hint = repairText("Keep the .previous backup and restore the app from the desktop ZIP.", "请保留 .previous 备份，用桌面版安装包恢复程序。")
		}
		if result.Code != 0 {
			hint += fmt.Sprintf(" (Windows %d)", result.Code)
		}
		return fmt.Errorf("%s\n%s", repairText("The desktop update could not be installed.", "桌面版更新未完成。"), hint)
	}
	return nil
}

func repairStep(step string) string {
	switch step {
	case "download":
		return repairText("Download update", "下载更新")
	case "verify":
		return repairText("Verify update", "校验更新")
	case "replace":
		return repairText("Replace desktop program", "替换桌面程序")
	case "restart":
		return repairText("Start the updated app", "启动新版桌面程序")
	default:
		return repairText("Check the Hub connection and try again.", "请检查 Hub 连接后重试。")
	}
}

func repairText(en, zh string) string {
	language, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage").Call()
	if language&0x3ff == 4 {
		return zh
	}
	return en
}

func repairMessage(message string, flags uint32) int32 {
	body, _ := windows.UTF16PtrFromString(message)
	title, _ := windows.UTF16PtrFromString(repairText("AgentTether automatic update repair", "AgentTether 自动更新修复"))
	result, _ := windows.MessageBox(0, body, title, flags)
	return result
}

type fileDialog struct {
	size                         uint32
	owner, instance              uintptr
	filter, customFilter         *uint16
	maxCustomFilter, filterIndex uint32
	file                         *uint16
	maxFile                      uint32
	fileTitle                    *uint16
	maxFileTitle                 uint32
	initialDir, title            *uint16
	flags                        uint32
	fileOffset, extensionOffset  uint16
	defaultExtension             *uint16
	param, hook                  uintptr
	template                     *uint16
	reserved                     uintptr
	reservedFlags, extendedFlags uint32
}

func selectDesktopExecutable() (string, error) {
	dialog := windows.NewLazySystemDLL("comdlg32.dll")
	file := make([]uint16, 32768)
	filter := []uint16{'A', 'g', 'e', 'n', 't', 'T', 'e', 't', 'h', 'e', 'r', 0, '*', '.', 'e', 'x', 'e', 0, 0}
	title, _ := windows.UTF16PtrFromString(repairText("Select the old AgentTether executable", "选择原来的 AgentTether 程序"))
	const fileMustExist, pathMustExist, noChangeDir, explorer, noDereferenceLinks = 0x1000, 0x800, 8, 0x80000, 0x100000
	options := fileDialog{size: uint32(unsafe.Sizeof(fileDialog{})), file: &file[0], maxFile: uint32(len(file)),
		filter: &filter[0], title: title, flags: fileMustExist | pathMustExist | noChangeDir | explorer | noDereferenceLinks}
	ok, _, _ := dialog.NewProc("GetOpenFileNameW").Call(uintptr(unsafe.Pointer(&options)))
	if ok != 0 {
		return windows.UTF16ToString(file), nil
	}
	if code, _, _ := dialog.NewProc("CommDlgExtendedError").Call(); code != 0 {
		return "", fmt.Errorf("Open the program selector: 0x%08x", code)
	}
	return "", nil
}

func desktopTarget(path string) (arch, current string, err error) {
	invalid := errors.New(repairText("Select the installed AgentTether desktop executable.", "请选择已安装的 AgentTether 桌面程序。"))
	info, err := buildinfo.ReadFile(path)
	if err != nil || !(info.Path == "agenttether/cmd/agenttether-desktop" ||
		strings.HasPrefix(info.Path, "agenttether/dist/.windows-desktop.") && strings.HasSuffix(info.Path, "/launcher")) {
		return "", "", invalid
	}
	var handle windows.Handle
	size, err := windows.GetFileVersionInfoSize(path, &handle)
	if err != nil || size < 52 || size > 1024*1024 {
		return "", "", invalid
	}
	version := make([]byte, size)
	buffer := unsafe.Pointer(&version[0])
	if err := windows.GetFileVersionInfo(path, 0, size, buffer); err != nil {
		return "", "", invalid
	}
	var data *[13]uint32
	var length uint32
	if err := windows.VerQueryValue(buffer, `\`, unsafe.Pointer(&data), &length); err != nil || length < 52 ||
		data == nil || data[0] != 0xFEEF04BD || data[3]&0xffff != 0 {
		return "", "", invalid
	}
	// The package script writes major.minor.patch.0 into VS_FIXEDFILEINFO.
	// Use the actual version, so a newer client can never be downgraded.
	current = fmt.Sprintf("%d.%d.%d", data[2]>>16, data[2]&0xffff, data[3]>>16)
	for _, setting := range info.Settings {
		if setting.Key == "GOARCH" && (setting.Value == "amd64" || setting.Value == "arm64") {
			return setting.Value, current, nil
		}
	}
	return "", "", invalid
}
