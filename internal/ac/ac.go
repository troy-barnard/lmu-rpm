// Package ac reads telemetry from Assetto Corsa and Assetto Corsa EVO shared memory.
//
// Both games expose Windows named file mappings (the "physics" and "static" pages) that can be
// opened from inside the game's Wine/Proton prefix. The pages are single-player records, so
// unlike LMU there is no vehicle-slot selection.
//
// # Layouts
//
// [AC1] is the original Assetto Corsa layout (SPageFilePhysics / SPageFileStatic from the
// public shared-memory reference). [Evo] uses the same physics-page RPM, gas and brake offsets
// but keeps max RPM in the physics page, as found by dumping a live EVO session. Use
// [Layout.WithEnv] to override the mapping names and offsets if a game update moves them.
package ac

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
)

// ErrNotFound is returned by Connect when no shared memory mapping exists.
var ErrNotFound = errors.New("assetto corsa shared memory not found")

// Layout describes where the values the bridge needs live in the shared-memory pages.
type Layout struct {
	Name string

	// PhysicsNames and StaticNames are the candidate mapping names for each page.
	PhysicsNames []string
	StaticNames  []string

	// RPMOffset is the offset of the current RPM (int32) in the physics page.
	RPMOffset int
	// BrakeOffset is the offset of the brake pedal (float32, 0..1) in the physics page.
	BrakeOffset int
	// MaxRPMOffset is the offset of the engine max RPM (int32), in the static page unless
	// MaxRPMInPhysics is set.
	MaxRPMOffset int
	// MaxRPMInPhysics reads max RPM from the physics page instead of the static page.
	MaxRPMInPhysics bool
}

// AC1 is the original Assetto Corsa layout.
var AC1 = Layout{
	Name:         "AC",
	PhysicsNames: []string{`Local\acpmf_physics`, `acpmf_physics`},
	StaticNames:  []string{`Local\acpmf_static`, `acpmf_static`},
	RPMOffset:    20,  // SPageFilePhysics.rpms
	BrakeOffset:  8,   // SPageFilePhysics.brake
	MaxRPMOffset: 412, // SPageFileStatic.maxRpm
}

// Evo is the Assetto Corsa EVO layout. Verified against a live session: RPM (int32 @20), gas
// (float32 @4) and brake (float32 @8) match AC1, but the static page does not hold max RPM;
// it is an int32 at 588 in the physics page (e.g. 8500 for a car peaking at ~8530 RPM).
var Evo = Layout{
	Name:            "AC Evo",
	PhysicsNames:    []string{`Local\acevo_pmf_physics`, `acevo_pmf_physics`},
	RPMOffset:       20,
	BrakeOffset:     8,
	MaxRPMOffset:    588,
	MaxRPMInPhysics: true,
}

// WithEnv returns a copy of the layout with overrides applied from the environment:
//
//	MOZA_AC_PHYSICS_MAPPING, MOZA_AC_STATIC_MAPPING            mapping names
//	MOZA_AC_RPM_OFFSET, MOZA_AC_BRAKE_OFFSET, MOZA_AC_MAXRPM_OFFSET   offsets (decimal or 0x hex)
func (l Layout) WithEnv() Layout {
	if v := os.Getenv("MOZA_AC_PHYSICS_MAPPING"); v != "" {
		l.PhysicsNames = []string{v}
	}
	if v := os.Getenv("MOZA_AC_STATIC_MAPPING"); v != "" {
		l.StaticNames = []string{v}
	}
	envInt := func(key string, dst *int) {
		if v := os.Getenv(key); v != "" {
			if n, err := strconv.ParseInt(v, 0, 32); err == nil && n >= 0 {
				*dst = int(n)
			}
		}
	}
	envInt("MOZA_AC_RPM_OFFSET", &l.RPMOffset)
	envInt("MOZA_AC_BRAKE_OFFSET", &l.BrakeOffset)
	envInt("MOZA_AC_MAXRPM_OFFSET", &l.MaxRPMOffset)
	return l
}

// SharedMemory reads the physics and static pages. It is not safe for concurrent use.
type SharedMemory struct {
	layout  Layout
	physics []byte
	static  []byte
	closeFn func() error
}

// NewFromBytes wraps byte slices laid out like the physics and static pages.
func NewFromBytes(layout Layout, physics, static []byte) *SharedMemory {
	return &SharedMemory{layout: layout, physics: physics, static: static}
}

// Close releases the underlying mappings, if any.
func (s *SharedMemory) Close() error {
	if s.closeFn == nil {
		return nil
	}
	fn := s.closeFn
	s.closeFn = nil
	s.physics, s.static = nil, nil
	return fn()
}

// Pages returns the raw physics and static page bytes, for debug tooling.
func (s *SharedMemory) Pages() (physics, static []byte) {
	return s.physics, s.static
}

func readI32(b []byte, offset int) (int32, bool) {
	if offset < 0 || offset+4 > len(b) {
		return 0, false
	}
	return int32(binary.LittleEndian.Uint32(b[offset:])), true
}

func readF32(b []byte, offset int) float32 {
	if offset < 0 || offset+4 > len(b) {
		return float32(math.NaN())
	}
	return math.Float32frombits(binary.LittleEndian.Uint32(b[offset:]))
}

// ReadRPM returns the current and maximum engine RPM. It reports false until the game has
// published a plausible max RPM (the static page is empty outside a session).
func (s *SharedMemory) ReadRPM() (rpm, maxRPM float64, ok bool) {
	r, ok1 := readI32(s.physics, s.layout.RPMOffset)
	maxPage := s.static
	if s.layout.MaxRPMInPhysics {
		maxPage = s.physics
	}
	m, ok2 := readI32(maxPage, s.layout.MaxRPMOffset)
	if !ok1 || !ok2 || m < 500 || r < 0 {
		return 0, 0, false
	}
	return float64(r), float64(m), true
}

// ReadBrakePercent returns the brake pedal position as a 0-100 value.
func (s *SharedMemory) ReadBrakePercent() (float64, bool) {
	v := float64(readF32(s.physics, s.layout.BrakeOffset))
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0.0 || v > 1.5 {
		return 0, false
	}
	return math.Min(v, 1.0) * 100.0, true
}

// Connect opens the physics and static pages for the layout. It returns an error wrapping
// [ErrNotFound] if either mapping is missing (game not running or not yet in a session).
func Connect(layout Layout) (*SharedMemory, error) {
	physics, closePhysics, err := openMapping(layout.PhysicsNames)
	if err != nil {
		return nil, fmt.Errorf("%w: %s physics page: %v", ErrNotFound, layout.Name, err)
	}
	var (
		static      []byte
		closeStatic = func() error { return nil }
	)
	if len(layout.StaticNames) > 0 {
		static, closeStatic, err = openMapping(layout.StaticNames)
		if err != nil {
			_ = closePhysics()
			return nil, fmt.Errorf("%w: %s static page: %v", ErrNotFound, layout.Name, err)
		}
	}

	s := NewFromBytes(layout, physics, static)
	s.closeFn = func() error {
		err1 := closePhysics()
		err2 := closeStatic()
		return errors.Join(err1, err2)
	}
	return s, nil
}
