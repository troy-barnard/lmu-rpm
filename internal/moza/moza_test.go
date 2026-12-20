package moza

import (
	"bytes"
	"testing"
	"time"

	"github.com/troy-barnard/lmu-rpm/internal/runtimecfg"
)

type fakePort struct{ written [][]byte }

func (f *fakePort) Write(p []byte) (int, error) {
	f.written = append(f.written, append([]byte(nil), p...))
	return len(p), nil
}
func (f *fakePort) Read([]byte) (int, error) { return 0, nil }
func (f *fakePort) Close() error             { return nil }

func TestChecksumIsSeededAdditiveSum(t *testing.T) {
	if got := Checksum(nil); got != 0x0d {
		t.Errorf("Checksum(nil) = 0x%02x, want 0x0d", got)
	}
	if got := Checksum([]byte{0xff, 0x02}); got != 0x0e {
		t.Errorf("Checksum wraps: got 0x%02x, want 0x0e", got)
	}
}

func TestSendRPMTelemetryCommandSetsLEDBits(t *testing.T) {
	tests := []struct {
		percent        uint8
		wantLo, wantHi byte
	}{
		{0, 0x00, 0x00},
		{65, 0x01, 0x00},  // first LED lights exactly at the start percent
		{100, 0xff, 0x7f}, // all 15 LEDs
	}
	for _, tt := range tests {
		port := &fakePort{}
		if err := New(port).SendRPMTelemetryCommand(tt.percent, 65, 93); err != nil {
			t.Fatal(err)
		}
		pkt := port.written[0]
		if len(pkt) != 11 || pkt[6] != tt.wantLo || pkt[7] != tt.wantHi {
			t.Errorf("percent %d: packet %x, want mask %02x %02x", tt.percent, pkt, tt.wantLo, tt.wantHi)
		}
		if pkt[10] != Checksum(pkt[:10]) {
			t.Errorf("percent %d: bad checksum in %x", tt.percent, pkt)
		}
	}
}

func TestSendDoesNotMutatePackageTemplates(t *testing.T) {
	template := RPMMaskTemplate
	color := RPMColorPayload1

	port := &fakePort{}
	m := New(port)
	_ = m.SendRPMTelemetryCommand(100, 65, 93)
	_ = m.SendRPMColorConfiguration(0.5)
	_ = m.RefreshButtonColors()

	if RPMMaskTemplate != template || RPMColorPayload1 != color {
		t.Error("package-level packet templates were modified")
	}
	if len(port.written) != 1+3+3 {
		t.Errorf("wrote %d packets, want 7", len(port.written))
	}
}

func TestSendRPMColorConfigurationScalesBrightness(t *testing.T) {
	port := &fakePort{}
	if err := New(port).SendRPMColorConfiguration(0.5); err != nil {
		t.Fatal(err)
	}
	pkt := port.written[0]
	// Payload 1 has 0xff at index 8; at half brightness it becomes 0x80 (127.5 rounds up).
	if pkt[8] != 0x80 {
		t.Errorf("pkt[8] = 0x%02x, want 0x80", pkt[8])
	}
	if pkt[len(pkt)-1] != Checksum(pkt[:len(pkt)-1]) {
		t.Error("bad checksum")
	}
}

func TestRefreshButtonColorsSendsThreeValidPackets(t *testing.T) {
	port := &fakePort{}
	if err := New(port).RefreshButtonColors(); err != nil {
		t.Fatal(err)
	}
	if len(port.written) != 3 {
		t.Fatalf("wrote %d packets, want 3", len(port.written))
	}
	for _, pkt := range port.written {
		if !bytes.HasPrefix(pkt, []byte{0x7e, 0x16}) || pkt[26] != Checksum(pkt[:26]) {
			t.Errorf("malformed packet %x", pkt)
		}
	}
}

func TestUpdateRPMTelemetryFlashesAboveThreshold(t *testing.T) {
	port := &fakePort{}
	m := New(port)

	// The first over-threshold update starts the flash timer and sends a blank frame.
	_ = m.UpdateRPMTelemetry(99, 65, 93)
	if got := port.written[0]; got[6] != 0 || got[7] != 0 || !m.flashing {
		t.Errorf("first flash frame = %x, flashing=%v", got, m.flashing)
	}

	// 128ms-256ms into the cycle the frame is blank; 0-128ms it is lit.
	m.flashStart = time.Now().Add(-10 * time.Millisecond)
	_ = m.UpdateRPMTelemetry(99, 65, 93)
	if got := port.written[1]; got[6] != 0xff {
		t.Errorf("lit phase frame = %x", got)
	}
	m.flashStart = time.Now().Add(-150 * time.Millisecond)
	_ = m.UpdateRPMTelemetry(99, 65, 93)
	if got := port.written[2]; got[6] != 0 {
		t.Errorf("blank phase frame = %x", got)
	}

	// Dropping back below the threshold stops flashing.
	_ = m.UpdateRPMTelemetry(50, 65, 93)
	if m.flashing {
		t.Error("flashing should stop below the threshold")
	}
}

func TestFillRangeIsClamped(t *testing.T) {
	port := &fakePort{}
	// An inverted range (end < start) must not panic or produce a negative step.
	if err := New(port).SendRPMTelemetryCommand(100, runtimecfg.MaxFillStartPercent, 10); err != nil {
		t.Fatal(err)
	}
	if len(port.written) != 1 {
		t.Fatal("expected one packet")
	}
}
