package worker

import (
	"agenttether/internal/protocol"
	"golang.org/x/sys/windows"
)

func computerVolumes() []protocol.ProjectFolderRoot {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var volumes []protocol.ProjectFolderRoot
	for letter := 'A'; letter <= 'Z'; letter++ {
		if mask&(1<<(letter-'A')) == 0 {
			continue
		}
		name := string(letter) + ":"
		location := name + "\\"
		path, err := windows.UTF16PtrFromString(location)
		if err != nil {
			continue
		}
		switch windows.GetDriveType(path) {
		case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_CDROM, windows.DRIVE_RAMDISK:
			volumes = append(volumes, protocol.ProjectFolderRoot{ID: protocol.ComputerDrivePrefix + string(letter), Name: name, Location: location})
		}
	}
	return volumes
}
