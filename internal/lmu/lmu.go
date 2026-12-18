// Package lmu reads telemetry from Le Mans Ultimate's shared memory block.
//
// LMU exposes game state (RPM, brake input, vehicle info, ...) through a Windows memory-mapped
// file that this program can open even when running under Wine/Proton on Linux.
//
// # Shared memory access
//
// LMU creates a Windows named object accessible from Wine/Proton:
//   - name: LMU_Data (or Global\LMU_Data depending on the Wine version)
//   - access: read-only memory mapping
//   - format: a binary block with a fixed structure and known offsets
//
// [Connect] (Windows only) opens the mapping and returns a [SharedMemory] that reads values at
// the offsets in config.go and normalizes them into usable percentages. [NewFromBytes] wraps
// any byte slice laid out the same way, which keeps the decoding logic testable on any OS.
//
// # Brake normalization
//
// The brake value in shared memory is a float64 (0.0 to 1.0 or 0 to 100) representing pedal
// pressure. Two readings are available:
//   - filtered (offset 0x1a4): game-smoothed, lower noise (fallback)
//   - unfiltered (offset 0x18c): raw pedal input, more responsive (primary)
//
// Values are validated and a dead zone is applied to ignore vibration noise from suspension
// and road surface imperfections (flat spots, etc.).
package lmu

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
)

// ErrNotFound is returned by Connect when no LMU shared memory mapping exists.
var ErrNotFound = errors.New("LMU shared memory not found")

// normalizeBrakePercentCandidate validates a candidate brake value from LMU shared memory and
// scales it to a 0-100 percentage. It applies dead zone filtering and range checking.
func normalizeBrakePercentCandidate(value float64) (float64, bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	// Dead zone of 8% filters out vibration noise from flat spots.
	if value > 0.0 && value < 0.08 {
		return 0, false
	}
	if value >= 0.0 && value <= 1.5 {
		return value * 100.0, true
	}
	if value >= 1.0 && value <= 100.0 {
		return value, true
	}
	return 0, false
}

// NormalizeSimetryBrakePercent converts a raw brake value from LMU shared memory into a valid
// brake percentage (0-100).
//
// The raw value can be a fraction (0.0 to 1.0), a percentage (0 to 100), or invalid (NaN,
// infinity, negative, out of range). Percentages below 5% are treated as fully released (0).
// It reports false for invalid values.
func NormalizeSimetryBrakePercent(value float64) (uint8, bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0.0 {
		return 0, false
	}

	var percent float64
	switch {
	case value <= 1.0:
		percent = value * 100.0
	case value <= 100.0:
		percent = value
	default:
		return 0, false
	}

	clamped := math.Min(math.Max(percent, 0.0), 100.0)
	if clamped < 5.0 {
		return 0, true
	}

	return uint8(math.Round(clamped)), true
}

func brakeCandidateScore(value float64) float64 {
	score := 0.0
	if value >= 0.0 && value <= 1.5 {
		score += 100.0
	}
	if value >= 0.0 && value <= 100.0 {
		score += 10.0
	}
	if value >= 0.0 && value <= 1.5 {
		score += 5.0
	}
	if value > 1.0 && value <= 100.0 {
		score += 2.0
	}
	return score
}

// SharedMemory is a reader over the LMU shared-memory block.
//
// It is not safe for concurrent use; create one per goroutine.
type SharedMemory struct {
	view      []byte
	preferred int // sticky vehicle slot, or -1 when none
	closeFn   func() error
}

// NewFromBytes wraps a byte slice laid out like the LMU shared-memory block.
func NewFromBytes(view []byte) *SharedMemory {
	return &SharedMemory{view: view, preferred: -1}
}

// Close releases the underlying mapping, if any.
func (s *SharedMemory) Close() error {
	if s.closeFn == nil {
		return nil
	}
	fn := s.closeFn
	s.closeFn = nil
	s.view = nil
	return fn()
}

// ReadF64 reads a little-endian float64 at an absolute offset in the block. It returns NaN if
// the read would fall outside the mapped region.
func (s *SharedMemory) ReadF64(offset int) float64 {
	if offset < 0 || offset+8 > len(s.view) {
		return math.NaN()
	}
	return math.Float64frombits(binary.LittleEndian.Uint64(s.view[offset:]))
}

// ReadF32 reads a little-endian float32 at an absolute offset in the block. It returns NaN if
// the read would fall outside the mapped region.
func (s *SharedMemory) ReadF32(offset int) float32 {
	if offset < 0 || offset+4 > len(s.view) {
		return float32(math.NaN())
	}
	return math.Float32frombits(binary.LittleEndian.Uint32(s.view[offset:]))
}

// header returns the active vehicle count and the player's slot index.
func (s *SharedMemory) header() (active, player int, ok bool) {
	if TelemetryOffset+1 >= len(s.view) {
		return 0, 0, false
	}
	active = int(s.view[TelemetryOffset])
	player = int(s.view[TelemetryOffset+1])
	return active, player, active != 0
}

func slotBase(idx int) int {
	return TelemetryOffset + TelemInfoOffset + idx*TelemInfoSize
}

// readPlayerSlot finds a valid reading for the local player.
//
// Slot metadata can be transient while a session starts or a driver changes, so it tries the
// reported player slot first, then the sticky preferred slot, then every active slot, instead
// of assuming the player index is stable.
func readPlayerSlot[T any](s *SharedMemory, readSlot func(base int) (T, bool)) (T, bool) {
	var zero T
	active, player, ok := s.header()
	if !ok {
		return zero, false
	}

	if player < active && player < MaxVehicles {
		if v, ok := readSlot(slotBase(player)); ok {
			s.preferred = player
			return v, true
		}
	}

	if s.preferred >= 0 && s.preferred < active && s.preferred < MaxVehicles {
		if v, ok := readSlot(slotBase(s.preferred)); ok {
			return v, true
		}
	}

	for idx := 0; idx < active; idx++ {
		if idx >= MaxVehicles {
			break
		}
		if v, ok := readSlot(slotBase(idx)); ok {
			s.preferred = idx
			return v, true
		}
	}

	s.preferred = -1
	return zero, false
}

// ReadPlayerRPM reads the local player's current and max RPM.
func (s *SharedMemory) ReadPlayerRPM() (rpm, maxRPM float64, ok bool) {
	type pair struct{ rpm, maxRPM float64 }

	v, ok := readPlayerSlot(s, func(base int) (pair, bool) {
		rpm := s.ReadF64(base + EngineRPMOffset)
		maxRPM := s.ReadF64(base + EngineMaxRPMOffset)

		if math.IsNaN(rpm) || math.IsInf(rpm, 0) || math.IsNaN(maxRPM) || math.IsInf(maxRPM, 0) {
			return pair{}, false
		}
		if maxRPM < 500.0 || rpm < 0.0 {
			return pair{}, false
		}
		return pair{rpm, maxRPM}, true
	})
	return v.rpm, v.maxRPM, ok
}

// ReadPlayerBrakePercent reads the local player's brake input as a 0-100 percentage-like
// value. It tries the primary and fallback offsets first, then scans the candidate offsets
// for the most plausible normalized value.
func (s *SharedMemory) ReadPlayerBrakePercent() (float64, bool) {
	return readPlayerSlot(s, func(base int) (float64, bool) {
		// Log raw values for debugging.
		fmt.Fprintf(os.Stderr, "[BRAKE_DEBUG] 0x190=%.6f 0x198=%.6f 0x1a0=%.6f\n",
			s.ReadF64(base+0x190), s.ReadF64(base+0x198), s.ReadF64(base+0x1a0))

		readCandidate := func(offset int) (float64, bool) {
			return normalizeBrakePercentCandidate(s.ReadF64(base + offset))
		}

		value, ok := readCandidate(BrakePercentOffset)
		if !ok {
			value, ok = readCandidate(BrakePercentFallbackOffset)
		}
		if ok {
			fmt.Fprintf(os.Stderr, "[BRAKE_DEBUG] Found via primary/fallback: %v\n", value)
			return value, true
		}

		var (
			bestValue float64
			bestOK    bool
			bestScore = math.Inf(-1)
		)
		for _, offset := range BrakeCandidateOffsets {
			value := s.ReadF64(base + offset)
			if math.IsNaN(value) || math.IsInf(value, 0) {
				continue
			}

			if score := brakeCandidateScore(value); score > bestScore {
				bestScore = score
				bestValue, bestOK = normalizeBrakePercentCandidate(value)
			}
		}

		if bestOK {
			fmt.Fprintf(os.Stderr, "[BRAKE_DEBUG] Found via candidate scan: %v\n", bestValue)
		}
		return bestValue, bestOK
	})
}

// OffsetValue pairs a record offset with the value read there.
type OffsetValue struct {
	Offset int
	Value  float64
}

// targetSlot picks the slot used by the debug probes: the player slot if valid, else the
// preferred slot, else slot 0.
func (s *SharedMemory) targetSlot() (int, bool) {
	active, player, ok := s.header()
	if !ok {
		return 0, false
	}
	switch {
	case player < active && player < MaxVehicles:
		return player, true
	case s.preferred >= 0:
		return s.preferred, true
	default:
		return 0, true
	}
}

// DebugBrakeProbe returns the most plausible brake candidate values from the current player's
// telemetry, most likely first, so a live debug stream reveals the field that moves under
// pedal input.
func (s *SharedMemory) DebugBrakeProbe(maxResults int) []OffsetValue {
	idx, ok := s.targetSlot()
	if !ok {
		return nil
	}
	base := slotBase(idx)

	type scored struct {
		OffsetValue
		score float64
	}
	var results []scored

	for _, offset := range BrakeCandidateOffsets {
		value := float64(s.ReadF32(base + offset))
		if math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		score := brakeCandidateScore(value)
		if score <= 0.0 {
			continue
		}
		if normalized, ok := normalizeBrakePercentCandidate(value); ok {
			results = append(results, scored{OffsetValue{offset, normalized}, score})
		}
	}

	sort.SliceStable(results, func(i, j int) bool { return results[i].score > results[j].score })

	out := make([]OffsetValue, 0, min(maxResults, len(results)))
	for _, r := range results {
		if len(out) >= maxResults {
			break
		}
		out = append(out, r.OffsetValue)
	}
	return out
}

// DumpPlayerFloatCandidates returns plausible float32 values from the current player's
// telemetry record, for live debugging while the game is running to narrow down the real
// brake field.
func (s *SharedMemory) DumpPlayerFloatCandidates(maxResults int) []OffsetValue {
	idx, ok := s.targetSlot()
	if !ok {
		return nil
	}
	base := slotBase(idx)

	var results []OffsetValue
	for offset := 0; offset < TelemInfoSize; offset += 4 {
		value := float64(s.ReadF32(base + offset))
		if math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		if value >= 0.0 && value <= 150.0 && (value > 0.01 || offset < 256) {
			results = append(results, OffsetValue{offset, value})
			if len(results) >= maxResults {
				break
			}
		}
	}
	return results
}
