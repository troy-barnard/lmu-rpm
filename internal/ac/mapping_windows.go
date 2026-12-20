//go:build windows

package ac

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procOpenFileMappingW = windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenFileMappingW")

func openFileMapping(access uint32, name *uint16) (windows.Handle, error) {
	h, _, err := procOpenFileMappingW.Call(uintptr(access), 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return 0, err
	}
	return windows.Handle(h), nil
}

// openMapping opens the first existing named mapping read-only and returns its view and a
// function that releases it.
func openMapping(names []string) ([]byte, func() error, error) {
	var (
		handle  windows.Handle
		lastErr error
	)
	for _, name := range names {
		namePtr, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return nil, nil, err
		}
		h, err := openFileMapping(windows.FILE_MAP_READ, namePtr)
		if err == nil {
			handle = h
			break
		}
		lastErr = err
	}
	if handle == 0 {
		return nil, nil, lastErr
	}

	addr, err := windows.MapViewOfFile(handle, windows.FILE_MAP_READ, 0, 0, 0)
	if err != nil {
		_ = windows.CloseHandle(handle)
		return nil, nil, fmt.Errorf("MapViewOfFile failed: %w", err)
	}

	var info windows.MemoryBasicInformation
	if err := windows.VirtualQuery(addr, &info, unsafe.Sizeof(info)); err != nil || info.RegionSize == 0 {
		_ = windows.UnmapViewOfFile(addr)
		_ = windows.CloseHandle(handle)
		return nil, nil, fmt.Errorf("VirtualQuery failed: %v", err)
	}

	base := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
	view := unsafe.Slice((*byte)(base), info.RegionSize)

	closeFn := func() error {
		unmapErr := windows.UnmapViewOfFile(addr)
		closeErr := windows.CloseHandle(handle)
		if unmapErr != nil {
			return unmapErr
		}
		return closeErr
	}
	return view, closeFn, nil
}
