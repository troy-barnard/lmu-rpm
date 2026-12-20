// Package telemetry gives the bridge one interface over the supported games' shared memory.
package telemetry

import (
	"fmt"
	"strings"

	"github.com/troy-barnard/lmu-rpm/internal/ac"
	"github.com/troy-barnard/lmu-rpm/internal/lmu"
)

// Game identifies a supported simulator.
type Game string

const (
	LMU   Game = "lmu"
	AC    Game = "ac"
	ACEvo Game = "acevo"
)

// ParseGame converts a user-supplied name (e.g. from MOZA_GAME) to a Game. An empty string
// selects LMU.
func ParseGame(s string) (Game, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "lmu":
		return LMU, nil
	case "ac", "ac1", "assettocorsa":
		return AC, nil
	case "acevo", "ac-evo", "assettocorsaevo":
		return ACEvo, nil
	}
	return "", fmt.Errorf("unknown game %q (want lmu, ac or acevo)", s)
}

// DisplayName is the human-readable game name used in logs.
func (g Game) DisplayName() string {
	switch g {
	case AC:
		return "AC"
	case ACEvo:
		return "AC Evo"
	default:
		return "LMU"
	}
}

// Source is a connected telemetry reader. It is not safe for concurrent use.
type Source interface {
	// ReadRPM returns the player's current and maximum engine RPM.
	ReadRPM() (rpm, maxRPM float64, ok bool)
	// ReadBrakePercent returns the brake pedal position as a 0-100 value.
	ReadBrakePercent() (float64, bool)
	Close() error
}

type lmuSource struct{ *lmu.SharedMemory }

func (s lmuSource) ReadRPM() (float64, float64, bool) { return s.ReadPlayerRPM() }
func (s lmuSource) ReadBrakePercent() (float64, bool) { return s.ReadPlayerBrakePercent() }

// Connect opens the shared memory for the game.
func Connect(g Game) (Source, error) {
	switch g {
	case LMU:
		shared, err := lmu.Connect()
		if err != nil {
			return nil, err
		}
		return lmuSource{shared}, nil
	case AC:
		return ac.Connect(ac.AC1.WithEnv())
	case ACEvo:
		return ac.Connect(ac.Evo.WithEnv())
	}
	return nil, fmt.Errorf("unsupported game %q", g)
}
