//go:build windows

package lmu

import (
	"errors"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestConnectReadsNamedMapping creates a named mapping the way LMU does and checks that Connect
// maps it read-only and decodes telemetry from it. It runs on Windows and under Wine.
func TestConnectReadsNamedMapping(t *testing.T) {
	size := uint32(slotBase(MaxVehicles))
	name, err := windows.UTF16PtrFromString(MappingNames[0])
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFileMapping(windows.InvalidHandle, nil, windows.PAGE_READWRITE, 0, size, name)
	if err != nil {
		t.Fatalf("CreateFileMapping: %v", err)
	}
	defer windows.CloseHandle(handle)

	addr, err := windows.MapViewOfFile(handle, windows.FILE_MAP_WRITE, 0, 0, 0)
	if err != nil {
		t.Fatalf("MapViewOfFile: %v", err)
	}
	defer windows.UnmapViewOfFile(addr)

	writer := unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&addr))), size)
	writer[TelemetryOffset] = 1
	writer[TelemetryOffset+1] = 0
	putF64(writer, slotBase(0)+EngineRPMOffset, 7250)
	putF64(writer, slotBase(0)+EngineMaxRPMOffset, 9000)

	shared, err := Connect()
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer shared.Close()

	rpm, maxRPM, ok := shared.ReadPlayerRPM()
	if !ok || rpm != 7250 || maxRPM != 9000 {
		t.Errorf("ReadPlayerRPM = (%v, %v, %v), want (7250, 9000, true)", rpm, maxRPM, ok)
	}
}

func TestConnectReportsNotFound(t *testing.T) {
	if _, err := Connect(); err == nil {
		t.Skip("an LMU mapping exists on this machine")
	} else if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}
