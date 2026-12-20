// Command ac-dump prints the raw Assetto Corsa / AC Evo shared-memory pages so the offsets of
// RPM, max RPM and brake can be identified. Run it while driving: the first snapshot prints
// every non-zero 4-byte slot (as int32 and float32); later snapshots print only the slots that
// changed, so rev the engine and press the brake to see which offsets move.
//
// Environment:
//
//	MOZA_GAME            ac or acevo (default acevo)
//	AC_DUMP_FILE         output file as well as stdout (default logs/ac-dump.txt)
//	AC_DUMP_PHYSICS_LEN  bytes of the physics page to dump (default 1024)
//	AC_DUMP_STATIC_LEN   bytes of the static page to dump (default 2048)
//	AC_DUMP_SNAPSHOTS    number of snapshots (default 20), one every 2 seconds
//
// The usual MOZA_AC_* overrides for mapping names are honored.
package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"time"

	"github.com/troy-barnard/lmu-rpm/internal/ac"
)

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v > 0 {
		return v
	}
	return def
}

func slot(b []byte, off int) (uint32, bool) {
	if off+4 > len(b) {
		return 0, false
	}
	return binary.LittleEndian.Uint32(b[off:]), true
}

func dump(w io.Writer, name string, cur, prev []byte, limit int) {
	for off := 0; off+4 <= limit && off+4 <= len(cur); off += 4 {
		v, _ := slot(cur, off)
		if prev == nil {
			if v == 0 {
				continue
			}
		} else if p, _ := slot(prev, off); p == v {
			continue
		}
		fmt.Fprintf(w, "%s +%#04x (%4d)  i32=%-12d f32=%g\n", name, off, off, int32(v), math.Float32frombits(v))
	}
}

func main() {
	game := os.Getenv("MOZA_GAME")
	layout := ac.Evo
	if game == "ac" {
		layout = ac.AC1
	}
	layout = layout.WithEnv()

	path := os.Getenv("AC_DUMP_FILE")
	if path == "" {
		path = "logs/ac-dump.txt"
	}
	var w io.Writer = os.Stdout
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644); err == nil {
		defer f.Close()
		w = io.MultiWriter(os.Stdout, f)
	}

	var shared *ac.SharedMemory
	for {
		var err error
		shared, err = ac.Connect(layout)
		if err == nil {
			break
		}
		fmt.Fprintf(os.Stderr, "waiting for %s shared memory: %v\n", layout.Name, err)
		time.Sleep(time.Second)
	}
	defer shared.Close()

	physLen := envInt("AC_DUMP_PHYSICS_LEN", 1024)
	staticLen := envInt("AC_DUMP_STATIC_LEN", 2048)
	snapshots := envInt("AC_DUMP_SNAPSHOTS", 20)

	var prevPhys, prevStatic []byte
	for i := 0; i < snapshots; i++ {
		phys, static := shared.Pages()
		fmt.Fprintf(w, "=== snapshot %d (%s) physics=%d bytes static=%d bytes ===\n", i, layout.Name, len(phys), len(static))
		dump(w, "physics", phys, prevPhys, physLen)
		dump(w, "static ", static, prevStatic, staticLen)
		prevPhys = append(prevPhys[:0], phys...)
		prevStatic = append(prevStatic[:0], static...)
		time.Sleep(2 * time.Second)
	}
}
