// Command lmu-dump watches one or more float32 offsets in LMU's shared memory and prints them
// as they change. It is used to discover which offset moves when you press the brake pedal.
//
// Offsets come from (first match wins):
//   - LMU_OFFSETS: comma-separated list, e.g. "0x1f960,0x1f964"
//   - LMU_OFFSET: a single offset
//   - .lmu_offset_watch.txt: a single offset
//   - default 0x01f960
//
// Set LMU_OFFSET_LOG to also append each line to a file.
package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/troy-barnard/lmu-rpm/internal/lmu"
)

// parseOffset parses a hex value (with or without a 0x prefix), falling back to decimal.
func parseOffset(value string) (int, bool) {
	trimmed := strings.TrimSpace(value)
	hex := strings.TrimPrefix(strings.TrimPrefix(trimmed, "0x"), "0X")
	if parsed, err := strconv.ParseUint(hex, 16, 63); err == nil {
		return int(parsed), true
	}
	if parsed, err := strconv.ParseUint(trimmed, 10, 63); err == nil {
		return int(parsed), true
	}
	return 0, false
}

func parseOffsetList() []int {
	if value, ok := os.LookupEnv("LMU_OFFSETS"); ok {
		var offsets []int
		for _, part := range strings.Split(value, ",") {
			if parsed, ok := parseOffset(part); ok {
				offsets = append(offsets, parsed)
			}
		}
		if len(offsets) > 0 {
			return offsets
		}
	}

	if value, ok := os.LookupEnv("LMU_OFFSET"); ok {
		if parsed, ok := parseOffset(value); ok {
			return []int{parsed}
		}
	}

	if contents, err := os.ReadFile(".lmu_offset_watch.txt"); err == nil {
		if parsed, ok := parseOffset(string(contents)); ok {
			return []int{parsed}
		}
	}

	return []int{0x01f960}
}

func maybeLogLine(line string) {
	logPath, ok := os.LookupEnv("LMU_OFFSET_LOG")
	if !ok {
		return
	}
	file, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	fmt.Fprintln(file, line)
}

func main() {
	shared, err := lmu.Connect()
	if err != nil {
		if errors.Is(err, lmu.ErrNotFound) {
			fmt.Fprintln(os.Stderr, "LMU shared memory not found. Start LMU and try again.")
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	defer shared.Close()

	offsets := parseOffsetList()
	names := make([]string, len(offsets))
	for i, o := range offsets {
		names[i] = fmt.Sprintf("0x%06x", o)
	}
	fmt.Printf("LMU mapping opened; watching offsets: %s\n", strings.Join(names, ", "))
	fmt.Println("Press and hold the brake pedal, then release it. Watch for a clean 0 -> high -> 0 transition.")
	fmt.Println("timestamp       offset        value")

	start := time.Now()
	lastValues := make([]float32, len(offsets))

	for {
		elapsedMs := time.Since(start).Milliseconds()
		for idx, offset := range offsets {
			value := shared.ReadF32(offset)
			if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
				continue
			}
			delta := math.Abs(float64(value - lastValues[idx]))
			if delta > 0.01 || elapsedMs%500 == 0 {
				line := fmt.Sprintf("%08dms  0x%06x  %.6f", elapsedMs, offset, value)
				fmt.Println(line)
				maybeLogLine(line)
				lastValues[idx] = value
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}
