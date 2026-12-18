package runtimecfg

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClampF32(t *testing.T) {
	if got := ClampF32(5, 0, 1); got != 1 {
		t.Errorf("got %v, want 1", got)
	}
	if got := ClampF32(-5, 0, 1); got != 0 {
		t.Errorf("got %v, want 0", got)
	}
	nan := float32(0)
	nan /= nan
	if got := ClampF32(nan, 0.6, 1.4); got != 0.6 {
		t.Errorf("NaN clamps to min, got %v", got)
	}
}

func TestEnvFlag(t *testing.T) {
	tests := map[string]bool{
		"1": true, "true": true, "YES": true, "on": true, "": true, "anything": true,
		"0": false, "false": false, "No": false, "OFF": false, " 0 ": false,
	}
	for value, want := range tests {
		t.Setenv("RUNTIMECFG_TEST_FLAG", value)
		if got := EnvFlag("RUNTIMECFG_TEST_FLAG"); got != want {
			t.Errorf("EnvFlag(%q) = %v, want %v", value, got, want)
		}
	}
	if EnvFlag("RUNTIMECFG_TEST_UNSET") {
		t.Error("unset flag should be false")
	}
}

func TestReadEnvF32(t *testing.T) {
	t.Setenv("RUNTIMECFG_TEST_F", "9")
	if got := ReadEnvF32("RUNTIMECFG_TEST_F", 1, 0, 2); got != 2 {
		t.Errorf("clamp: got %v", got)
	}
	t.Setenv("RUNTIMECFG_TEST_F", "junk")
	if got := ReadEnvF32("RUNTIMECFG_TEST_F", 1.25, 0, 2); got != 1.25 {
		t.Errorf("default: got %v", got)
	}
}

func TestReadEnvU64Ms(t *testing.T) {
	t.Setenv("RUNTIMECFG_TEST_MS", " 500 ")
	if got := ReadEnvU64Ms("RUNTIMECFG_TEST_MS", 2000); got != 500 {
		t.Errorf("got %v, want 500", got)
	}
	t.Setenv("RUNTIMECFG_TEST_MS", "0")
	if got := ReadEnvU64Ms("RUNTIMECFG_TEST_MS", 2000); got != 2000 {
		t.Errorf("zero falls back to default, got %v", got)
	}
}

func TestSanitize(t *testing.T) {
	c := Control{FillStartPercent: 80, FillEndPercent: 85}.Sanitize()
	if c.FillEndPercent != 85 || c.FillStartPercent != 80 {
		t.Errorf("got start=%v end=%v", c.FillStartPercent, c.FillEndPercent)
	}

	c = Control{FillStartPercent: 80, FillEndPercent: 85, ForceButtonColors: true, MenuForceButtonColors: true}.Sanitize()
	if c.ForceButtonColors || c.MenuForceButtonColors {
		t.Error("button forcing must be disabled without the master gate")
	}

	c = Control{FillStartPercent: 80, FillEndPercent: 85, EnableButtonOverrides: true, ForceButtonColors: true}.Sanitize()
	if !c.ForceButtonColors {
		t.Error("button forcing must be kept when the master gate is on")
	}
}

func TestParseControl(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.env")
	contents := "# comment\n" +
		"rpm_scale = 1.2\n" +
		"BRIGHTNESS=0.05\n" +
		"FILL_START_PERCENT=70\r\n" +
		"FILL_END_PERCENT=90\n" +
		"ENABLE_BUTTON_OVERRIDES=on\n" +
		"FORCE_BUTTON_COLORS=yes\n" +
		"IDLE_LED_WRITES=maybe\n" +
		"not a key value line\n"
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}

	defaults := Control{RPMScale: 1, Brightness: 1, FillStartPercent: 65, FillEndPercent: 93, IdleLEDWrites: true}
	got := ParseControl(path, defaults)

	if got.RPMScale != 1.2 || got.Brightness != MinBrightness {
		t.Errorf("scale=%v brightness=%v", got.RPMScale, got.Brightness)
	}
	if got.FillStartPercent != 70 || got.FillEndPercent != 90 {
		t.Errorf("start=%v end=%v", got.FillStartPercent, got.FillEndPercent)
	}
	if !got.EnableButtonOverrides || !got.ForceButtonColors {
		t.Error("button overrides should be on")
	}
	if !got.IdleLEDWrites {
		t.Error("unparsable bool keeps the previous value")
	}
}

func TestControlFilePoll(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.env")
	defaults := Control{RPMScale: 1, Brightness: 1, FillStartPercent: 65, FillEndPercent: 93}

	f := NewControlFile(path)
	if _, ok := f.Poll(defaults); ok {
		t.Error("missing file should not report a change")
	}

	if err := os.WriteFile(path, []byte("RPM_SCALE=1.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.lastPoll = time.Now().Add(-ControlPollInterval)
	got, ok := f.Poll(defaults)
	if !ok || got.RPMScale != 1.3 {
		t.Fatalf("got (%v, %v)", got.RPMScale, ok)
	}

	f.lastPoll = time.Now().Add(-ControlPollInterval)
	if _, ok := f.Poll(defaults); ok {
		t.Error("unchanged file should not report a change")
	}

	if _, ok := f.Poll(defaults); ok {
		t.Error("poll interval should rate limit")
	}
}

func TestShouldLogSample(t *testing.T) {
	recent := time.Now()
	interval := time.Hour
	prev := func(v uint8) *uint8 { return &v }

	if !ShouldLogSample(50, nil, time.Now().Add(-2*time.Hour), interval) {
		t.Error("interval elapsed should log")
	}
	if ShouldLogSample(50, prev(45), recent, interval) {
		t.Error("small change should not log")
	}
	if !ShouldLogSample(64, prev(50), recent, interval) {
		t.Error("jump of 14 should log")
	}
	if !ShouldLogSample(5, prev(30), recent, interval) {
		t.Error("drop to idle should log")
	}
}

func TestShouldLogBrakeSample(t *testing.T) {
	recent := time.Now()
	prev := func(v uint8) *uint8 { return &v }

	if !ShouldLogBrakeSample(55, prev(50), recent, time.Hour) {
		t.Error("5% change should log")
	}
	if ShouldLogBrakeSample(53, prev(50), recent, time.Hour) {
		t.Error("3% change should not log")
	}
	if !ShouldLogBrakeSample(50, prev(50), time.Now().Add(-2*time.Hour), time.Hour) {
		t.Error("interval elapsed should log")
	}
}
