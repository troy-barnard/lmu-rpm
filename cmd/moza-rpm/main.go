// Command moza-rpm bridges Le Mans Ultimate telemetry (engine RPM and brake pedal data) from
// LMU's Windows shared memory over serial to a Moza R9 steering wheel base, controlling the
// RPM display LEDs and button colors.
//
// # How it works
//
//  1. Initialization: load runtime configuration, open the serial connection to the Moza wheel.
//
//  2. Brake telemetry (goroutine): connect to LMU shared memory (a Windows memory-mapped file
//     via Wine/Proton), poll the brake value and log samples.
//
//  3. Serial control (goroutine): wait for RPM updates, apply runtime configuration (RPM scale,
//     brightness, fill range), build serial packets according to Moza's protocol and send them
//     to the wheel. Also refreshes button colors while the game is idle in menus.
//
//  4. RPM telemetry (main goroutine): poll LMU shared memory for RPM, watch the runtime control
//     file for changes (written by the Python status GUI), and publish the LED percentage.
//
// # Environment variables
//
// See docs/README.md for a complete list. Key ones:
//   - MOZA_RPM_DEBUG=1: verbose debug logging to logs/moza-rpm-debug.log
//   - MOZA_RPM_SCALE=1.0: multiply RPM % by this factor (0.6 to 1.4)
//   - MOZA_RPM_BRIGHTNESS=1.0: LED brightness (0.1 to 1.0)
//   - MOZA_RPM_FILL_START=65.0: RPM % at which LEDs start filling (40 to 80)
//   - MOZA_RPM_FILL_END=93.0: RPM % at which all LEDs are on (85 to 95)
//
// # Log files
//
//   - logs/moza-rpm-status.log: status updates (vehicle connected, RPM samples, ...)
//   - logs/moza-rpm-launch.log: full stderr output from startup/shutdown
//   - logs/moza-rpm-debug.log: detailed debug trace (when MOZA_RPM_DEBUG=1)
//
// # Configuration files
//
//   - config/secrets.json: Steam library paths, Proton installation, wheel serial device
//   - config/moza-rpm-control.env: runtime state (updated by the status GUI)
package main

import (
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/troy-barnard/lmu-rpm/internal/lmu"
	"github.com/troy-barnard/lmu-rpm/internal/moza"
	"github.com/troy-barnard/lmu-rpm/internal/runtimecfg"
	"github.com/troy-barnard/lmu-rpm/internal/telemetry"
	"github.com/troy-barnard/lmu-rpm/internal/watch"
)

// debugLog appends lines to a file. A nil *debugLog discards everything, which is how logging
// is disabled when MOZA_RPM_DEBUG is not set.
type debugLog struct {
	mu   sync.Mutex
	file *os.File
}

func openDebugLog(enabled bool, path string) *debugLog {
	if !enabled {
		return nil
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil
	}
	return &debugLog{file: file}
}

func (l *debugLog) logf(format string, args ...any) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(l.file, format+"\n", args...)
}

// fatal logs the error to the debug log and stderr, then exits.
func fatal(log *debugLog, msg string, err error) {
	log.logf("fatal: %s: %v", msg, err)
	fmt.Fprintf(os.Stderr, "%s: %v\n", msg, err)
	os.Exit(1)
}

func main() {
	gameName := os.Getenv("MOZA_GAME")
	if len(os.Args) > 1 {
		gameName = os.Args[1]
	}
	game, err := telemetry.ParseGame(gameName)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	debug := runtimecfg.EnvFlag("MOZA_RPM_DEBUG")
	sampleLogInterval := time.Duration(runtimecfg.ReadEnvU64Ms("MOZA_RPM_SAMPLE_LOG_INTERVAL_MS", 2000)) * time.Millisecond
	defaultControl := runtimecfg.FromEnvDefaults().Sanitize()

	controlFilePath := "config/moza-rpm-control.env"
	if path, ok := os.LookupEnv("MOZA_CONTROL_FILE"); ok {
		controlFilePath = path
	}
	controlFile := runtimecfg.NewControlFile(controlFilePath)
	control := defaultControl
	if fromFile, ok := controlFile.Poll(defaultControl); ok {
		control = fromFile
	}

	// Optional debug log keeps a trace of the bridge lifecycle and telemetry values for
	// diagnosing why LMU has not exposed a valid shared-memory sample.
	debugLogger := openDebugLog(debug, "logs/moza-rpm-debug.log")
	brakeLogger := openDebugLog(debug, "moza-rpm-debug.log")
	debugLogger.logf("debug logging enabled")

	// Latest-value cells let the LMU reader publish without blocking on the serial writer.
	rpmPercent := watch.New(uint8(0))
	controlWatch := watch.New(control)

	go runBrakeTelemetry(game, brakeLogger, sampleLogInterval)

	wheel, err := moza.Open()
	if err != nil {
		fatal(debugLogger, "Failed to open port", err)
	}
	if err := wheel.Initialize(control.OverrideRPMColors, control.ForceButtonColors, control.Brightness); err != nil {
		fatal(debugLogger, "Failed to initialize", err)
	}

	go runWheel(wheel, rpmPercent, controlWatch, debugLogger)

	runRPMTelemetry(game, debug, debugLogger, sampleLogInterval, controlFile, defaultControl, control, controlWatch, rpmPercent)
}

// runBrakeTelemetry polls the brake pedal and logs samples. The value is not forwarded to the
// wheel; it feeds the brake overlay through the status log.
func runBrakeTelemetry(game telemetry.Game, log *debugLog, sampleLogInterval time.Duration) {
	var lastLogged *uint8
	lastSampleLog := time.Now().Add(-sampleLogInterval)
	name := game.DisplayName()

	fmt.Printf("Brake telemetry task started (%s shared memory path)\n", name)
	log.logf("Brake telemetry task started (%s shared memory path)", name)

	for {
		shared, err := telemetry.Connect(game)
		if err != nil {
			log.logf("Brake telemetry: %s shared memory not found", name)
			time.Sleep(time.Second)
			continue
		}

		fmt.Printf("Brake telemetry: connected to %s shared memory\n", name)
		log.logf("Brake telemetry: connected to %s shared memory", name)
		for {
			if brakeRaw, ok := shared.ReadBrakePercent(); ok {
				log.logf("[RAW] brake value: %v", brakeRaw)

				// Out-of-range values are treated as zero.
				percent, _ := lmu.NormalizeSimetryBrakePercent(brakeRaw)
				if runtimecfg.ShouldLogBrakeSample(percent, lastLogged, lastSampleLog, sampleLogInterval) {
					fmt.Printf("Brake telemetry sample: brake_percent=%d\n", percent)
					log.logf("Brake telemetry sample: brake_percent=%d", percent)
					lastSampleLog = time.Now()
					lastLogged = &percent
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// runWheel owns the serial port and performs all wheel updates. It also keeps button LEDs
// refreshed while the game is in menus or waiting for telemetry to arrive.
func runWheel(wheel *moza.Serial, rpmPercent *watch.Watch[uint8], controlWatch *watch.Watch[runtimecfg.Control], log *debugLog) {
	lastButtonRefresh := time.Now().Add(-runtimecfg.MenuButtonRefreshInterval)
	telemetrySeen := false
	active := controlWatch.Get()
	menuRefreshEnabled := !telemetrySeen && active.EnableButtonOverrides && active.MenuForceButtonColors

	check := func(msg string, err error) {
		if err != nil {
			fatal(log, msg, err)
		}
	}

	for {
		if controlWatch.HasChanged() {
			active = controlWatch.Take()
			menuRefreshEnabled = !telemetrySeen && active.EnableButtonOverrides && active.MenuForceButtonColors

			if active.OverrideRPMColors {
				check("Failed to apply RPM brightness", wheel.SendRPMColorConfiguration(active.Brightness))
			}

			if active.EnableButtonOverrides && active.ForceButtonColors {
				check("Failed to refresh button colors", wheel.RefreshButtonColors())
			}
		}

		select {
		case <-time.After(100 * time.Millisecond):
			if active.IdleLEDWrites {
				check("Failed to send telemetry", wheel.SendRPMTelemetryCommand(0x03, active.FillStartPercent, active.FillEndPercent))
			}
			if menuRefreshEnabled && time.Since(lastButtonRefresh) >= runtimecfg.MenuButtonRefreshInterval {
				check("Failed to refresh button colors", wheel.RefreshButtonColors())
				lastButtonRefresh = time.Now()
			}
			// Poll for button input.
			_ = wheel.TryReadButtonInput()

		case <-rpmPercent.Notify():
			telemetrySeen = true
			check("Failed to send telemetry", wheel.UpdateRPMTelemetry(rpmPercent.Take(), active.FillStartPercent, active.FillEndPercent))

			menuRefreshEnabled = false
			// Poll for button input.
			_ = wheel.TryReadButtonInput()
		}
	}
}

// runRPMTelemetry reads RPM from LMU shared memory, converts it to an LED fill percentage and
// publishes it for the wheel goroutine. It never returns.
func runRPMTelemetry(
	game telemetry.Game,
	debug bool,
	log *debugLog,
	sampleLogInterval time.Duration,
	controlFile *runtimecfg.ControlFile,
	defaultControl, control runtimecfg.Control,
	controlWatch *watch.Watch[runtimecfg.Control],
	rpmPercent *watch.Watch[uint8],
) {
	sawRPMSample := false
	lastSampleLog := time.Now().Add(-sampleLogInterval)
	var lastLogged *uint8

	name := game.DisplayName()

	for {
		fmt.Printf("Starting connection to %s native shared memory...\n", name)
		log.logf("Starting connection to %s native shared memory...", name)

		shared, err := telemetry.Connect(game)
		if err != nil {
			log.logf("%s native shared memory not found: %v", name, err)
			log.logf("Tip: ensure %s is running and you are in-session/on-track.", name)
			time.Sleep(time.Second)
			continue
		}

		fmt.Println("Connected!")
		log.logf("Connected to %s native shared memory!", name)
		for {
			if rpm, maxRPM, ok := shared.ReadRPM(); ok {
				if updated, ok := controlFile.Poll(defaultControl); ok {
					control = updated
					controlWatch.Send(control)
				}

				var percent uint8
				if maxRPM > 0.0 {
					rawPercent := 100.0 * rpm / maxRPM
					percent = uint8(runtimecfg.ClampF32(float32(rawPercent)*control.RPMScale, 0.0, 100.0))
				}

				if !sawRPMSample {
					fmt.Println("RPM telemetry active.")
					log.logf("RPM telemetry active.")
					sawRPMSample = true
				}
				if runtimecfg.ShouldLogSample(percent, lastLogged, lastSampleLog, sampleLogInterval) {
					fmt.Printf("RPM telemetry sample: rpm=%.0f max_rpm=%.0f percent=%d\n", rpm, maxRPM, percent)
					log.logf("RPM telemetry sample: rpm=%.0f max_rpm=%.0f percent=%d", rpm, maxRPM, percent)
					lastSampleLog = time.Now()
					lastLogged = &percent
				}
				if debug {
					log.logf("telemetry rpm=%.0f max_rpm=%.0f percent=%d", rpm, maxRPM, percent)
				}
				rpmPercent.Send(percent)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}
