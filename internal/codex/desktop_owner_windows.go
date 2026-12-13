package codex

import (
	"errors"
	"os"
	"regexp"

	"golang.org/x/sys/windows"
)

var dialDesktopOwner = openDesktopOwnerPipe

func openDesktopOwnerPipe() (desktopOwnerPipe, error) {
	return openWindowsCodexPipe(`\\.\pipe\codex-ipc`, false)
}

func openWindowsCodexPipe(name string, requireDesktop bool) (desktopOwnerPipe, error) {
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		return nil, err
	}
	if err := verifyDesktopPipePeer(handle, requireDesktop); err != nil {
		_ = windows.CloseHandle(handle)
		return nil, err
	}
	return os.NewFile(uintptr(handle), name), nil
}

var codexDesktopImage = regexp.MustCompile(`(?i)\\WindowsApps\\OpenAI\.(?:Codex|ChatGPT)_[^\\]+_2p2nqsd0c76g0\\`)

func verifyDesktopPipePeer(pipe windows.Handle, requireDesktop bool) error {
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(pipe, &pid); err != nil {
		return err
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	remoteUser, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	localUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if !localUser.User.Sid.Equals(remoteUser.User.Sid) {
		return errors.New("Codex IPC belongs to a different Windows user")
	}
	if requireDesktop {
		var image [4096]uint16
		size := uint32(len(image))
		if err := windows.QueryFullProcessImageName(process, 0, &image[0], &size); err != nil {
			return err
		}
		if !codexDesktopImage.MatchString(windows.UTF16ToString(image[:size])) {
			return errors.New("Codex app-tools pipe is not owned by the installed desktop package")
		}
	}
	return nil
}
