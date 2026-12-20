// Command brake-monitor is a real-time brake telemetry monitor for validating LMU shared
// memory offsets.
//
// It scans all candidate brake offsets in the first vehicle record and shows which ones change
// when you press/release the brake pedal. This helps identify the correct offset without
// restarting LMU.
//
// Run with: scripts/run-brake-monitor.sh
package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"time"

	"github.com/troy-barnard/lmu-rpm/internal/lmu"
)

// candidateOffsets are the offsets scanned, focusing on driver input fields in TelemInfoV01.
// Based on the official header: mUnfilteredThrottle should be around 0x190, mUnfilteredBrake
// around 0x198.
var candidateOffsets = []int{
	// Low offsets
	0x0, 0x4, 0x8, 0x10, 0x18, 0x20, 0x28, 0x30, 0x38, 0x40, 0x48, 0x50, 0x58, 0x60,
	0x68, 0x70, 0x78, 0x80, 0x90, 0xa0, 0xb0, 0xc0, 0xd0, 0xe0, 0xf0, 0x100, 0x120,
	0x140, 0x160,
	// Driver input area (0x190-0x1c0)
	0x188, 0x190, 0x198, 0x1a0, 0x1a8, 0x1b0, 0x1b8, 0x1c0,
	// Old guessed offsets (for reference)
	0x264, 0x26c, 0x274, 0x27c,
}

func main() {
	fmt.Println("=== LMU Brake Monitor (Multi-Offset Scanner) ===")
	fmt.Printf("Scanning %d candidate offsets for brake signal...\n", len(candidateOffsets))
	fmt.Print("Press/release brake repeatedly to see which offsets change.\n\n")

	shared, err := lmu.Connect()
	if err != nil {
		if errors.Is(err, lmu.ErrNotFound) {
			fmt.Fprintln(os.Stderr, "✗ ERROR: Could not open LMU shared memory mapping")
			fmt.Fprintln(os.Stderr, "  Make sure LMU is running and this program runs with Proton/Wine")
		} else {
			fmt.Fprintf(os.Stderr, "✗ ERROR: Could not map view of file: %v\n", err)
		}
		return
	}
	defer shared.Close()

	fmt.Print("✓ Memory mapped successfully. Starting scan...\n\n")

	lastValues := make(map[int]float64)
	activityCount := make(map[int]int)

	// Read from the first vehicle's telemetry record (player is usually index 0).
	recordBase := lmu.TelemetryOffset + lmu.TelemInfoOffset

	for {
		for _, offset := range candidateOffsets {
			value := shared.ReadF64(recordBase + offset)

			// Check if the value changed significantly.
			if last, seen := lastValues[offset]; seen && math.Abs(value-last) > 0.001 {
				activityCount[offset]++
				count := activityCount[offset]

				// Print with an activity indicator.
				if count%5 == 1 {
					fmt.Printf("ACTIVE: Offset 0x%03x → %.6f (activity level: %d)\n", offset, value, count)
				}
			}

			lastValues[offset] = value
		}

		time.Sleep(50 * time.Millisecond)
	}
}
