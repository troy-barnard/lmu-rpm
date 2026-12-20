package ac

import (
	"encoding/binary"
	"math"
	"testing"
)

func fakePages(layout Layout, rpm, maxRPM int32, brake float32) (physics, static []byte) {
	physics = make([]byte, 800)
	static = make([]byte, 800)
	binary.LittleEndian.PutUint32(physics[layout.RPMOffset:], uint32(rpm))
	binary.LittleEndian.PutUint32(physics[layout.BrakeOffset:], math.Float32bits(brake))
	if layout.MaxRPMInPhysics {
		binary.LittleEndian.PutUint32(physics[layout.MaxRPMOffset:], uint32(maxRPM))
	} else {
		binary.LittleEndian.PutUint32(static[layout.MaxRPMOffset:], uint32(maxRPM))
	}
	return physics, static
}

func TestReadRPMEvo(t *testing.T) {
	p, s := fakePages(Evo, 7200, 8500, 0)
	rpm, maxRPM, ok := NewFromBytes(Evo, p, nil).ReadRPM()
	if !ok || rpm != 7200 || maxRPM != 8500 {
		t.Fatalf("got rpm=%v max=%v ok=%v", rpm, maxRPM, ok)
	}
	_ = s
}

func TestReadRPM(t *testing.T) {
	p, s := fakePages(AC1, 6500, 8000, 0)
	rpm, maxRPM, ok := NewFromBytes(AC1, p, s).ReadRPM()
	if !ok || rpm != 6500 || maxRPM != 8000 {
		t.Fatalf("got rpm=%v max=%v ok=%v", rpm, maxRPM, ok)
	}
}

func TestReadRPMRejectsMissingMaxRPM(t *testing.T) {
	p, s := fakePages(AC1, 6500, 0, 0)
	if _, _, ok := NewFromBytes(AC1, p, s).ReadRPM(); ok {
		t.Fatal("expected not ok when static max RPM is unset")
	}
}

func TestReadRPMShortBuffer(t *testing.T) {
	if _, _, ok := NewFromBytes(AC1, make([]byte, 8), make([]byte, 8)).ReadRPM(); ok {
		t.Fatal("expected not ok for undersized pages")
	}
}

func TestReadBrakePercent(t *testing.T) {
	cases := []struct {
		in   float32
		want float64
		ok   bool
	}{
		{0, 0, true},
		{0.5, 50, true},
		{1, 100, true},
		{1.2, 100, true},
		{-0.1, 0, false},
		{float32(math.NaN()), 0, false},
	}
	for _, c := range cases {
		p, s := fakePages(AC1, 1000, 8000, c.in)
		got, ok := NewFromBytes(AC1, p, s).ReadBrakePercent()
		if ok != c.ok || (ok && math.Abs(got-c.want) > 0.01) {
			t.Errorf("brake %v: got %v ok=%v, want %v ok=%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestWithEnv(t *testing.T) {
	t.Setenv("MOZA_AC_PHYSICS_MAPPING", `Local\custom_physics`)
	t.Setenv("MOZA_AC_RPM_OFFSET", "0x20")
	t.Setenv("MOZA_AC_BRAKE_OFFSET", "bogus")
	l := Evo.WithEnv()
	if l.PhysicsNames[0] != `Local\custom_physics` || l.RPMOffset != 0x20 || l.BrakeOffset != Evo.BrakeOffset {
		t.Fatalf("unexpected layout: %+v", l)
	}
	if Evo.RPMOffset != 20 {
		t.Fatal("WithEnv must not mutate the preset")
	}
}
