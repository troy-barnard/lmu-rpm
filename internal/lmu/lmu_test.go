package lmu

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestNormalizeBrakePercentCandidate(t *testing.T) {
	tests := []struct {
		in     float64
		want   float64
		wantOK bool
	}{
		{0.0, 0.0, true},
		{0.032, 0, false}, // below the 8% dead zone
		{0.08, 8.0, true}, // at the dead zone threshold
		{0.5, 50.0, true},
		{12.5, 12.5, true},
		{250.0, 0, false},
		{math.NaN(), 0, false},
		{math.Inf(1), 0, false},
	}
	for _, tt := range tests {
		got, ok := normalizeBrakePercentCandidate(tt.in)
		if ok != tt.wantOK || (ok && math.Abs(got-tt.want) > 1e-9) {
			t.Errorf("normalizeBrakePercentCandidate(%v) = (%v, %v), want (%v, %v)", tt.in, got, ok, tt.want, tt.wantOK)
		}
	}
}

func TestBrakeCandidateScorePrefersRealisticValues(t *testing.T) {
	if brakeCandidateScore(0.5) <= brakeCandidateScore(999.0) {
		t.Error("0.5 should outscore 999")
	}
	if brakeCandidateScore(12.5) <= brakeCandidateScore(999.0) {
		t.Error("12.5 should outscore 999")
	}
}

func TestBrakeCandidateOffsetsCoverDriverInputWindow(t *testing.T) {
	contains := func(want int) bool {
		for _, o := range BrakeCandidateOffsets {
			if o == want {
				return true
			}
		}
		return false
	}
	if !contains(BrakePercentOffset) || !contains(BrakePercentFallbackOffset) {
		t.Error("candidates must include the primary and fallback brake offsets")
	}
	for _, o := range BrakeCandidateOffsets {
		if o > 0x2f0 {
			t.Errorf("offset 0x%x outside the known record window", o)
		}
	}
}

func TestNormalizeSimetryBrakePercent(t *testing.T) {
	tests := []struct {
		in     float64
		want   uint8
		wantOK bool
	}{
		{0.0, 0, true},
		{0.032, 0, true},
		{0.5, 50, true},
		{0.25, 25, true},
		{72.0, 72, true},
		{1.5, 0, true}, // 1.5% is below the 5% release threshold
		{-0.1, 0, false},
		{101.0, 0, false},
		{math.NaN(), 0, false},
	}
	for _, tt := range tests {
		got, ok := NormalizeSimetryBrakePercent(tt.in)
		if got != tt.want || ok != tt.wantOK {
			t.Errorf("NormalizeSimetryBrakePercent(%v) = (%v, %v), want (%v, %v)", tt.in, got, ok, tt.want, tt.wantOK)
		}
	}
}

// buildView returns a fake shared-memory block with the given vehicle count and player slot.
func buildView(active, player byte) []byte {
	view := make([]byte, slotBase(MaxVehicles))
	view[TelemetryOffset] = active
	view[TelemetryOffset+1] = player
	return view
}

func putF64(view []byte, offset int, v float64) {
	binary.LittleEndian.PutUint64(view[offset:], math.Float64bits(v))
}

func putRPM(view []byte, slot int, rpm, maxRPM float64) {
	putF64(view, slotBase(slot)+EngineRPMOffset, rpm)
	putF64(view, slotBase(slot)+EngineMaxRPMOffset, maxRPM)
}

func TestReadPlayerRPMUsesPlayerSlot(t *testing.T) {
	view := buildView(3, 1)
	putRPM(view, 0, 1000, 8000)
	putRPM(view, 1, 6500, 9000)

	rpm, maxRPM, ok := NewFromBytes(view).ReadPlayerRPM()
	if !ok || rpm != 6500 || maxRPM != 9000 {
		t.Errorf("got (%v, %v, %v), want (6500, 9000, true)", rpm, maxRPM, ok)
	}
}

func TestReadPlayerRPMFallsBackToValidSlot(t *testing.T) {
	view := buildView(3, 0)
	putRPM(view, 2, 4200, 8500) // player slot 0 is empty (max RPM below 500)

	s := NewFromBytes(view)
	rpm, maxRPM, ok := s.ReadPlayerRPM()
	if !ok || rpm != 4200 || maxRPM != 8500 {
		t.Fatalf("got (%v, %v, %v), want (4200, 8500, true)", rpm, maxRPM, ok)
	}
	if s.preferred != 2 {
		t.Errorf("preferred slot = %d, want 2", s.preferred)
	}

	// The sticky slot is reused when the player slot goes invalid again.
	putRPM(view, 2, 5000, 8500)
	if rpm, _, ok := s.ReadPlayerRPM(); !ok || rpm != 5000 {
		t.Errorf("sticky slot read = (%v, %v)", rpm, ok)
	}
}

func TestReadPlayerRPMRejectsEmptySession(t *testing.T) {
	view := buildView(0, 0)
	putRPM(view, 0, 6000, 9000)
	if _, _, ok := NewFromBytes(view).ReadPlayerRPM(); ok {
		t.Error("expected no reading when no vehicles are active")
	}

	if _, _, ok := NewFromBytes(nil).ReadPlayerRPM(); ok {
		t.Error("expected no reading from an empty view")
	}
}

func TestReadPlayerBrakePercentPrefersPrimaryOffset(t *testing.T) {
	view := buildView(1, 0)
	putF64(view, slotBase(0)+BrakePercentOffset, 0.5)
	putF64(view, slotBase(0)+BrakePercentFallbackOffset, 0.9)

	got, ok := NewFromBytes(view).ReadPlayerBrakePercent()
	if !ok || got != 50.0 {
		t.Errorf("got (%v, %v), want (50, true)", got, ok)
	}
}

func TestReadPlayerBrakePercentFallsBackToFilteredOffset(t *testing.T) {
	view := buildView(1, 0)
	putF64(view, slotBase(0)+BrakePercentOffset, 0.03) // inside the dead zone
	putF64(view, slotBase(0)+BrakePercentFallbackOffset, 0.25)

	got, ok := NewFromBytes(view).ReadPlayerBrakePercent()
	if !ok || got != 25.0 {
		t.Errorf("got (%v, %v), want (25, true)", got, ok)
	}
}

func TestReadF64OutOfRangeIsNaN(t *testing.T) {
	s := NewFromBytes(make([]byte, 16))
	if !math.IsNaN(s.ReadF64(12)) || !math.IsNaN(s.ReadF64(-1)) {
		t.Error("out-of-range ReadF64 should be NaN")
	}
	if !math.IsNaN(float64(s.ReadF32(14))) {
		t.Error("out-of-range ReadF32 should be NaN")
	}
}
