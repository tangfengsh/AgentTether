package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"agenttether/internal/hub"
	"golang.org/x/sys/windows"
)

func nativeBootCommand(args []string) func() error {
	if len(args) == 3 && args[0] == "--copy-primary-database" {
		return func() error {
			id, err := hub.CopyPrimaryDatabase(args[1], args[2])
			if err == nil {
				fmt.Println(id)
			}
			return err
		}
	}
	if len(args) == 2 && args[0] == "--pin-native-hub" {
		return func() error {
			pin, err := lockNativeHub(args[1])
			if err != nil {
				return err
			}
			defer pin.close()
			fmt.Println(pin.identity)
			var wait [1]byte
			_, err = os.Stdin.Read(wait[:])
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
	if len(args) == 3 && args[0] == "--boot-native-hub" {
		return func() error {
			pin, err := lockNativeHub(args[1])
			if err != nil {
				return err
			}
			defer pin.close()
			if pin.identity != args[2] {
				return errors.New("Hub directory changed since the SYSTEM task was installed")
			}
			return runConfiguredHub(filepath.Join(args[1], "hub.env"))
		}
	}
	return nil
}

// A missing or replaced managed directory must never turn into an empty Hub.
// Hold the same NTFS directory locks as for the pinned program directory.
func guardPrimaryDatabase(path, identity string) (func(), error) {
	pin, err := lockNativeHub(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if pin.identity != identity || filepath.Base(path) != "agenttether.db" ||
		err != nil || !info.Mode().IsRegular() || info.Size() < 100 {
		pin.close()
		return nil, errors.New("managed primary Hub database missing or directory identity changed")
	}
	return pin.close, nil
}

type nativeHubPin struct {
	dirs     []windows.Handle
	identity string
}

func (p *nativeHubPin) close() {
	for i := len(p.dirs) - 1; i >= 0; i-- {
		_ = windows.CloseHandle(p.dirs[i])
	}
}

func lockNativeHub(directory string) (*nativeHubPin, error) {
	volume := filepath.VolumeName(directory)
	if len(volume) != 2 || volume[1] != ':' || !filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
		return nil, errors.New("in-place SYSTEM startup needs an absolute drive path")
	}
	base := volume + `\`
	remaining := strings.TrimPrefix(directory, base)
	parts := strings.Split(remaining, `\`)
	for _, part := range parts {
		if part == "" || strings.ContainsAny(part, `/:*?"<>|`) || strings.TrimRight(part, " .") != part {
			return nil, errors.New("invalid Hub directory")
		}
	}
	root, err := windows.UTF16PtrFromString(base)
	if err != nil {
		return nil, err
	}
	fsName := make([]uint16, 16)
	if windows.GetDriveType(root) != windows.DRIVE_FIXED ||
		windows.GetVolumeInformation(root, nil, 0, nil, nil, nil, &fsName[0], uint32(len(fsName))) != nil ||
		windows.UTF16ToString(fsName) != "NTFS" {
		return nil, errors.New("in-place SYSTEM startup needs a local fixed NTFS volume")
	}

	pin := new(nativeHubPin)
	path := base
	for _, part := range parts {
		path = filepath.Join(path, part)
		handle, info, err := openNativePath(path, true, false)
		if err != nil {
			pin.close()
			return nil, err
		}
		pin.dirs = append(pin.dirs, handle)
		pin.identity = fmt.Sprintf("%08x-%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
	}
	if err := checkNativeACL(directory, pin.dirs[len(pin.dirs)-1], true); err != nil {
		pin.close()
		return nil, err
	}
	err = filepath.WalkDir(directory, func(path string, item fs.DirEntry, err error) error {
		if err != nil || path == directory {
			return err
		}
		handle, _, err := openNativePath(path, item.IsDir(), true)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(handle)
		return checkNativeACL(path, handle, item.IsDir())
	})
	if err != nil {
		pin.close()
		return nil, err
	}
	return pin, nil
}

func openNativePath(path string, dir, shareDelete bool) (windows.Handle, windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, info, err
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE)
	access := uint32(windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES)
	if shareDelete {
		share |= windows.FILE_SHARE_DELETE
	} else {
		// Request list access so the share mode excludes rename/delete until
		// shutdown. This only holds the directory objects on the Hub's path.
		access |= windows.FILE_LIST_DIRECTORY
	}
	handle, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, info, fmt.Errorf("open Hub path %s: %w", path, err)
	}
	err = windows.GetFileInformationByHandle(handle, &info)
	if err == nil && (info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		dir != (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0)) {
		err = errors.New("unexpected path type or reparse point")
	}
	if err != nil {
		windows.CloseHandle(handle)
		return 0, info, fmt.Errorf("validate Hub path %s: %w", path, err)
	}
	return handle, info, nil
}

func checkNativeACL(path string, handle windows.Handle, directory bool) error {
	const fileDeleteChild = 0x0040 // FILE_DELETE_CHILD in winnt.h
	const privateAccess = windows.FILE_READ_DATA | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA |
		windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES | fileDeleteChild |
		windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER |
		windows.GENERIC_READ | windows.GENERIC_WRITE | windows.GENERIC_ALL
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read Hub permissions at %s: %w", path, err)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !trustedNativeSID(owner.String()) {
		return fmt.Errorf("Hub must own a private directory or file at %s", path)
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return fmt.Errorf("missing private Hub ACL at %s", path)
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return fmt.Errorf("read Hub ACL at %s: %w", path, err)
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
			inheritOnly := ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0
			if (directory || !inheritOnly) && !(inheritOnly && sid == "S-1-3-0") &&
				!trustedNativeSID(sid) && ace.Mask&privateAccess != 0 {
				return fmt.Errorf("Hub files at %s need read/write permissions limited to trusted administrators and SYSTEM", path)
			}
		default:
			return fmt.Errorf("unsupported permission entry on Hub path %s", path)
		}
	}
	return nil
}

func trustedNativeSID(sid string) bool {
	switch sid {
	case "S-1-5-18", "S-1-5-32-544",
		"S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464":
		return true
	default:
		return false
	}
}
