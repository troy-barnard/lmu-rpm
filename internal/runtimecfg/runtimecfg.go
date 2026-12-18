// Package runtimecfg manages configuration that can be changed while the bridge is running.
//
// It provides:
//   - constants with default and boundary values for every configurable parameter
//   - [Control], the current configuration values
//   - [ControlFile], which watches config/moza-rpm-control.env for changes
//   - helpers for reading and parsing environment variables and clamping values
//
// # Configuration parameters
//
// All parameters have min/max bounds to prevent invalid configurations:
//
//   - RPMScale (0.6 to 1.4): multiplier for the RPM percentage. 1.0 fills LEDs at the actual
//     RPM %, 0.6 fills faster, 1.4 fills slower.
//   - Brightness (0.1 to 1.0): LED brightness level.
//   - FillStartPercent (40 to 80): RPM % at which the first LED lights.
//   - FillEndPercent (85 to 95): RPM % at which all LEDs are lit. Always greater than
//     FillStartPercent.
//
// # Runtime updates
//
// The status GUI writes changes to config/moza-rpm-control.env, and [ControlFile.Poll] checks
// for file updates. If the file changed, it returns the new values so the main loop can apply
// them.
package runtimecfg

import (
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// MenuButtonRefreshInterval is how often button LED colors are refreshed while idle in menus
// (when no telemetry is being received from the game).
const MenuButtonRefreshInterval = 1500 * time.Millisecond

// ControlPollInterval is how often the runtime control file is polled for changes.
const ControlPollInterval = 250 * time.Millisecond

// Default and boundary configuration values.
const (
	DefaultRPMScale         float32 = 1.0
	DefaultBrightness       float32 = 1.0
	MinRPMScale             float32 = 0.6
	MaxRPMScale             float32 = 1.4
	MinBrightness           float32 = 0.1
	MaxBrightness           float32 = 1.0
	DefaultFillStartPercent float32 = 65.0
	DefaultFillEndPercent   float32 = 93.0
	MinFillStartPercent     float32 = 40.0
	MaxFillStartPercent     float32 = 80.0
	MinFillEndPercent       float32 = 85.0
	MaxFillEndPercent       float32 = 95.0
	LEDCount                        = 15
)

// Control is the current runtime configuration for the RPM display.
//
// All fields are initialised from environment variables at startup and can be reloaded from
// the control file at runtime.
type Control struct {
	// RPMScale is the multiplier applied to the RPM percentage (0.6 to 1.4).
	RPMScale float32
	// Brightness is the LED brightness level (0.1 to 1.0).
	Brightness float32
	// FillStartPercent is the RPM % at which the first LED lights (40 to 80).
	FillStartPercent float32
	// FillEndPercent is the RPM % at which all LEDs are lit (85 to 95).
	FillEndPercent float32
	// OverrideRPMColors selects the custom RPM palette instead of the wheel's default.
	OverrideRPMColors bool
	// EnableButtonOverrides is the master gate for button color overrides.
	EnableButtonOverrides bool
	// ForceButtonColors forces button colors on boot (before the game starts).
	ForceButtonColors bool
	// MenuForceButtonColors forces button colors while idle in menus (after telemetry stops).
	MenuForceButtonColors bool
	// IdleLEDWrites enables LED updates during the idle/menu state.
	IdleLEDWrites bool
}

// FromEnvDefaults builds a Control from environment variables.
//
// The launcher injects environment variables for the bridge startup path, but direct/manual
// execution still needs sensible defaults when those values are absent.
func FromEnvDefaults() Control {
	return Control{
		RPMScale:         ReadEnvF32("MOZA_RPM_SCALE", DefaultRPMScale, MinRPMScale, MaxRPMScale),
		Brightness:       ReadEnvF32("MOZA_RPM_BRIGHTNESS", DefaultBrightness, MinBrightness, MaxBrightness),
		FillStartPercent: ReadEnvF32("MOZA_RPM_FILL_START", DefaultFillStartPercent, MinFillStartPercent, MaxFillStartPercent),
		FillEndPercent:   ReadEnvF32("MOZA_RPM_FILL_END", DefaultFillEndPercent, MinFillEndPercent, MaxFillEndPercent),

		OverrideRPMColors:     EnvFlag("MOZA_FORCE_RPM_COLORS"),
		EnableButtonOverrides: EnvFlag("MOZA_ENABLE_BUTTON_COLOR_OVERRIDES"),
		ForceButtonColors:     EnvFlag("MOZA_FORCE_BUTTON_COLORS"),
		MenuForceButtonColors: EnvFlag("MOZA_MENU_FORCE_BUTTON_COLORS"),
		IdleLEDWrites:         EnvFlag("MOZA_IDLE_LED_WRITES"),
	}
}

// Sanitize returns a copy of c with values forced into a safe window, so the bridge never
// configures an impossible or inverted fill region while the user adjusts values live.
func (c Control) Sanitize() Control {
	c.FillStartPercent = ClampF32(c.FillStartPercent, MinFillStartPercent, MaxFillStartPercent)
	c.FillEndPercent = ClampF32(c.FillEndPercent, MinFillEndPercent, MaxFillEndPercent)
	if c.FillEndPercent <= c.FillStartPercent+1.0 {
		c.FillEndPercent = min(c.FillStartPercent+1.0, MaxFillEndPercent)
	}
	if !c.EnableButtonOverrides {
		c.ForceButtonColors = false
		c.MenuForceButtonColors = false
	}
	return c
}

// ControlFile polls a control file for modifications.
type ControlFile struct {
	Path         string
	lastPoll     time.Time
	lastModified time.Time
	hasModified  bool
}

// NewControlFile creates a ControlFile that is immediately due for its first poll.
func NewControlFile(path string) *ControlFile {
	return &ControlFile{Path: path, lastPoll: time.Now().Add(-ControlPollInterval)}
}

// Poll returns the reloaded configuration if the file changed since the last successful poll.
// It returns ok=false if the poll interval has not elapsed, the file is missing, or it has not
// been modified.
func (f *ControlFile) Poll(defaults Control) (control Control, ok bool) {
	if time.Since(f.lastPoll) < ControlPollInterval {
		return Control{}, false
	}
	f.lastPoll = time.Now()

	info, err := os.Stat(f.Path)
	if err != nil {
		return Control{}, false
	}
	modified := info.ModTime()

	if f.hasModified && f.lastModified.Equal(modified) {
		return Control{}, false
	}
	f.lastModified = modified
	f.hasModified = true

	return ParseControl(f.Path, defaults), true
}

// ReadEnvU64Ms reads a positive integer environment variable, returning def if it is unset,
// unparsable, or zero.
func ReadEnvU64Ms(name string, def uint64) uint64 {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return def
	}
	value, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil || value == 0 {
		return def
	}
	return value
}

// ShouldLogSample decides whether an RPM sample is worth logging: on the fixed interval, on a
// large jump, or when the engine drops back to idle.
func ShouldLogSample(percent uint8, lastLogged *uint8, lastSampleLog time.Time, interval time.Duration) bool {
	if time.Since(lastSampleLog) >= interval {
		return true
	}

	if lastLogged != nil {
		previous := *lastLogged
		if absDiff(previous, percent) >= 14 {
			return true
		}
		if previous > 8 && percent <= 8 {
			return true
		}
	}

	return false
}

// ShouldLogBrakeSample decides whether a brake sample is worth logging.
func ShouldLogBrakeSample(percent uint8, lastLogged *uint8, lastSampleLog time.Time, interval time.Duration) bool {
	// Log immediately on significant changes (>= 5%) for responsiveness.
	if lastLogged != nil && absDiff(*lastLogged, percent) >= 5 {
		return true
	}

	// Otherwise log on a fixed interval so the overlay graph always ticks, even when the brake
	// value is steady.
	return time.Since(lastSampleLog) >= interval
}

func absDiff(a, b uint8) uint8 {
	if a > b {
		return a - b
	}
	return b - a
}

// ClampF32 limits value to [minValue, maxValue]. NaN clamps to minValue.
func ClampF32(value, minValue, maxValue float32) float32 {
	if math.IsNaN(float64(value)) {
		return minValue
	}
	return min(max(value, minValue), maxValue)
}

// ReadEnvF32 reads a float environment variable clamped to [minValue, maxValue], returning
// def if it is unset or unparsable.
func ReadEnvF32(name string, def, minValue, maxValue float32) float32 {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return def
	}
	parsed, err := strconv.ParseFloat(strings.TrimSpace(raw), 32)
	if err != nil {
		return def
	}
	return ClampF32(float32(parsed), minValue, maxValue)
}

// EnvFlag reports whether a boolean environment variable is enabled. An unset variable is
// false; a set variable is true unless it is one of 0/false/no/off.
func EnvFlag(name string) bool {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

// ParseControl loads KEY=VALUE overrides from path on top of defaults and sanitizes the
// result. Unreadable files and malformed lines are ignored.
func ParseControl(path string, defaults Control) Control {
	control := defaults

	raw, err := os.ReadFile(path)
	if err != nil {
		return control.Sanitize()
	}

	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		key, value, found := strings.Cut(trimmed, "=")
		if !found {
			continue
		}
		key = strings.ToUpper(strings.TrimSpace(key))
		value = strings.TrimSpace(value)

		switch key {
		case "RPM_SCALE":
			if parsed, ok := parseF32(value); ok {
				control.RPMScale = ClampF32(parsed, MinRPMScale, MaxRPMScale)
			}
		case "BRIGHTNESS":
			if parsed, ok := parseF32(value); ok {
				control.Brightness = ClampF32(parsed, MinBrightness, MaxBrightness)
			}
		case "FILL_START_PERCENT":
			if parsed, ok := parseF32(value); ok {
				control.FillStartPercent = ClampF32(parsed, MinFillStartPercent, MaxFillStartPercent)
			}
		case "FILL_END_PERCENT":
			if parsed, ok := parseF32(value); ok {
				control.FillEndPercent = ClampF32(parsed, MinFillEndPercent, MaxFillEndPercent)
			}
		case "OVERRIDE_RPM_COLORS":
			control.OverrideRPMColors = parseBoolLike(value, control.OverrideRPMColors)
		case "ENABLE_BUTTON_OVERRIDES":
			control.EnableButtonOverrides = parseBoolLike(value, control.EnableButtonOverrides)
		case "FORCE_BUTTON_COLORS":
			control.ForceButtonColors = parseBoolLike(value, control.ForceButtonColors)
		case "MENU_FORCE_BUTTON_COLORS":
			control.MenuForceButtonColors = parseBoolLike(value, control.MenuForceButtonColors)
		case "IDLE_LED_WRITES":
			control.IdleLEDWrites = parseBoolLike(value, control.IdleLEDWrites)
		}
	}

	return control.Sanitize()
}

func parseF32(value string) (float32, bool) {
	parsed, err := strconv.ParseFloat(value, 32)
	if err != nil {
		return 0, false
	}
	return float32(parsed), true
}

func parseBoolLike(value string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}
