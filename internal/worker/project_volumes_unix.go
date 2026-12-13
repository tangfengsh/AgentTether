//go:build !windows

package worker

import "agenttether/internal/protocol"

func computerVolumes() []protocol.ProjectFolderRoot {
	return []protocol.ProjectFolderRoot{{ID: protocol.ComputerDiskFolder, Name: "系统磁盘", Location: "/"}}
}
