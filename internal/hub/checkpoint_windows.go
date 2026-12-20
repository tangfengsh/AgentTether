package hub

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	checkpointKernel  = windows.NewLazySystemDLL("kernel32.dll")
	memoryStatusEx    = checkpointKernel.NewProc("GlobalMemoryStatusEx")
	processMemoryInfo = checkpointKernel.NewProc("K32GetProcessMemoryInfo")
	systemTimes       = checkpointKernel.NewProc("GetSystemTimes")
)

// MEMORYSTATUSEX and PROCESS_MEMORY_COUNTERS. The trailing fields are unused
// but are included so that Windows can validate each structure's size.
type memoryStatus struct {
	size, load       uint32
	total, available uint64
	_                [5]uint64
}

type processMemory struct {
	size, faults  uint32
	peak, working uintptr
	_             [6]uintptr
}

func sampleCheckpointPressure(previous *sqliteCheckpoint) *checkpointPressure {
	if memoryStatusEx.Find() != nil || processMemoryInfo.Find() != nil || systemTimes.Find() != nil {
		return nil
	}
	var mem memoryStatus
	mem.size = uint32(unsafe.Sizeof(mem))
	if ok, _, _ := memoryStatusEx.Call(uintptr(unsafe.Pointer(&mem))); ok == 0 {
		return nil
	}
	var proc processMemory
	proc.size = uint32(unsafe.Sizeof(proc))
	if ok, _, _ := processMemoryInfo.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&proc)), uintptr(proc.size)); ok == 0 {
		return nil
	}
	p := &checkpointPressure{
		AvailableMB: mem.available >> 20, MemoryPct: mem.load,
		WorkingMB: uint64(proc.working) >> 20, Faults: proc.faults,
	}
	var idle, kernel, user uint64
	// FILETIME uses 100 ns ticks. Kernel time includes idle time.
	if ok, _, _ := systemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); ok != 0 {
		p.idle, p.total = idle, kernel+user
	}
	p.cpuSince(previous)
	return p
}
