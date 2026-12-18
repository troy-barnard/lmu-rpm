//go:build windows

package lmu

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procOpenFileMappingW = windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenFileMappingW")

// openFileMapping wraps kernel32's OpenFileMappingW, which x/sys/windows does not expose.
func openFileMapping(access uint32, name *uint16) (windows.Handle, error) {
	h, _, err := procOpenFileMappingW.Call(uintptr(access), 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return 0, err
	}
	return windows.Handle(h), nil
}

// Connect opens and maps LMU shared memory in read-only mode.
//
// The game exposes the telemetry block under either LMU_Data or Global\LMU_Data depending on
// the Proton/Wine environment. Both names are probed and the first successful mapping is kept
// so the bridge survives version and prefix differences.
//
// It returns an error wrapping [ErrNotFound] if no mapping exists.
func Connect() (*SharedMemory, error) {
	var (
		handle  windows.Handle
		lastErr error
	)
	for _, name := range MappingNames {
		namePtr, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return nil, err
		}
		h, err := openFileMapping(windows.FILE_MAP_READ, namePtr)
		if err == nil {
			handle = h
			break
		}
		lastErr = err
	}
	if handle == 0 {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, lastErr)
	}

	addr, err := windows.MapViewOfFile(handle, windows.FILE_MAP_READ, 0, 0, 0)
	if err != nil {
		_ = windows.CloseHandle(handle)
		return nil, fmt.Errorf("MapViewOfFile failed: %w", err)
	}

	// The view length is not known up front (the whole mapping was requested), so ask the OS
	// how large the region is. Reads past it are then reported as NaN instead of faulting.
	size := uintptr(TelemetryOffset + TelemInfoOffset + MaxVehicles*TelemInfoSize)
	var info windows.MemoryBasicInformation
	if err := windows.VirtualQuery(addr, &info, unsafe.Sizeof(info)); err == nil && info.RegionSize > 0 {
		size = info.RegionSize
	}

	// Converting the uintptr through a pointer-to-pointer keeps go vet satisfied: the memory
	// is owned by the OS mapping, not the Go heap.
	base := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
	view := unsafe.Slice((*byte)(base), size)

	s := NewFromBytes(view)
	s.closeFn = func() error {
		unmapErr := windows.UnmapViewOfFile(addr)
		closeErr := windows.CloseHandle(handle)
		if unmapErr != nil {
			return unmapErr
		}
		return closeErr
	}
	return s, nil
}
