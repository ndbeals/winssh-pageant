package pageant

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// memoryBasicInformation is MEMORY_BASIC_INFORMATION. windows.MemoryBasicInformation in x/sys
// v0.1.0 has an extra field which puts RegionSize in the wrong place on 386.
type memoryBasicInformation struct {
	BaseAddress       uintptr
	AllocationBase    uintptr
	AllocationProtect uint32
	RegionSize        uintptr
	State             uint32
	Protect           uint32
	Type              uint32
}

// viewSize returns how many bytes of the file mapping view at addr can be accessed. The client
// creates the mapping and picks its size: PuTTY uses 256 KiB, old versions 8 KiB.
func viewSize(addr uintptr) (int, error) {
	var info memoryBasicInformation
	err := windows.VirtualQuery(addr, (*windows.MemoryBasicInformation)(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if err != nil {
		return 0, err
	}
	return int(info.RegionSize), nil
}
