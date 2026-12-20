# Moza RPM Bridge - Architecture Guide

This document explains how the Moza RPM bridge is organized and how the pieces fit together. It is written for developers new to Go or this codebase.

## Table of Contents

1. [Project Overview](#project-overview)
2. [Package Structure](#package-structure)
3. [Data Flow](#data-flow)
4. [Concurrency Model](#concurrency-model)
5. [Building and Testing](#building-and-testing)
6. [Common Tasks](#common-tasks)

## Project Overview

The bridge connects three systems:

```
Le Mans Ultimate (Game)
        ↓ (shared memory)
   Moza RPM Bridge (this project)
        ↓ (serial port)
   Moza R9 Wheel Base
```

**What the bridge does:**
1. Reads engine RPM and brake pedal data from LMU's shared memory (running under Wine/Proton)
2. Calculates how many of the 15 RPM indicator LEDs should light up
3. Sends serial commands to the Moza wheel to update the LED display
4. Allows real-time configuration changes via a GUI without restarting

The bridge is written in Go and cross-compiled to a Windows executable (`GOOS=windows`), which then runs inside the same Proton prefix as the game so it can open the game's named shared-memory mapping and the Wine `COM1` serial port.

## Package Structure

```
cmd/
  moza-rpm/        main bridge executable
  lmu-dump/        debug tool: watch raw float32 offsets in LMU shared memory
  brake-monitor/   debug tool: scan candidate offsets for brake pedal activity
internal/
  lmu/             LMU shared-memory reader (offsets, decoding, normalization)
  moza/            Moza serial protocol (packets, checksums, LED masks)
  runtimecfg/      runtime configuration, env parsing, control-file polling
  watch/           latest-value cell with change notification
```

### `cmd/moza-rpm` - Bridge Entry Point
The executable that runs the bridge:
- Initialization: set up logging, load config, open the serial port
- Brake goroutine: reads and logs brake samples
- Wheel goroutine: owns the serial port, reacts to RPM and control updates
- Main goroutine: reads RPM from shared memory and publishes the LED percentage

### `internal/lmu` - LMU Shared Memory Reader
- `config.go`: the magic numbers - where RPM and brake data live in LMU's memory block
  - `EngineRPMOffset = 0x164`, `EngineMaxRPMOffset = 0x214`
  - `BrakePercentOffset = 0x18c` (primary), `BrakePercentFallbackOffset = 0x1a4`
  - `TelemInfoSize = 1888`: size of one vehicle's record
- `lmu.go`: `SharedMemory` decodes values from a byte slice laid out like the LMU block
  - `ReadPlayerRPM()`, `ReadPlayerBrakePercent()`
  - `NormalizeSimetryBrakePercent(value)`: converts a raw brake float to 0-100
  - slot selection tries the reported player slot, then a sticky preferred slot, then every active slot, because player metadata is transient while sessions start
- `connect_windows.go`: `Connect()` opens `LMU_Data` / `Global\LMU_Data` with `OpenFileMappingW` and `MapViewOfFile`
- `connect_other.go`: a stub so the package builds and its decoding logic is testable on Linux

Reads are bounds-checked: a read outside the mapped region returns NaN rather than faulting.

### `internal/moza` - Moza Serial Communication
- `Serial`: wraps the open port (`Open()` uses `COM1` at 115200 baud)
  - `SendRPMTelemetryCommand()`: builds the LED bitmask packet
  - `UpdateRPMTelemetry()`: same, plus the flashing effect above 95%
  - `SendRPMColorConfiguration()`, `RefreshButtonColors()`, `Initialize()`
- `RPMMaskTemplate`, `RPMColorPayload*`, `BtnColorPayload*`: packet templates (copied before use, never mutated)
- `Port` is a small interface, so tests drive `Serial` with a fake port instead of hardware

### `internal/runtimecfg` - Configuration & Control
- `Control`: current settings (`RPMScale`, `Brightness`, `FillStartPercent`, `FillEndPercent`, and the color/idle switches)
- `ControlFile`: polls `config/moza-rpm-control.env` for changes
- `MinXxx` / `MaxXxx` / `DefaultXxx` constants keep values in a safe range
- `ReadEnvF32`, `ReadEnvU64Ms`, `EnvFlag`, `ClampF32`: environment helpers

### `internal/watch` - Latest-Value Cell
`watch.Watch[T]` holds the most recent value. `Send` never blocks; the consumer either selects on `Notify()` or checks `HasChanged()` and calls `Take()`.

## Data Flow

```
┌─────────────────────────────────────────────────────────────┐
│ 1. Startup (cmd/moza-rpm)                                   │
│   - Load config from environment / control file             │
│   - Start brake goroutine                                   │
│   - Open serial port to Moza wheel, initialize LEDs         │
│   - Start wheel goroutine                                   │
└─────────────────────────────────────────────────────────────┘
                              ↓
┌─────────────────────────────────────────────────────────────┐
│ 2. RPM loop (main goroutine)                                │
│   - Connect to LMU shared memory (internal/lmu)             │
│   - Every 10ms: read RPM / max RPM                          │
│   - Poll the control file; publish changed Control values   │
│   - percent = clamp(100 * rpm / maxRPM * RPMScale)          │
│   - Publish percent to the wheel goroutine                  │
└─────────────────────────────────────────────────────────────┘
                              ↓
┌─────────────────────────────────────────────────────────────┐
│ 3. Wheel goroutine                                          │
│   - Wake on a new RPM percentage or after 100ms of silence  │
│   - Apply Control changes (colors, button refresh)          │
│   - Menu/idle: optional button color refresh                │
└─────────────────────────────────────────────────────────────┘
                              ↓
┌─────────────────────────────────────────────────────────────┐
│ 4. Build and send packet (internal/moza)                    │
│   - Copy RPMMaskTemplate, set a bit per lit LED             │
│   - Compute checksum, write to the serial port              │
│   - The wheel updates its LEDs                              │
└─────────────────────────────────────────────────────────────┘
```

## Concurrency Model

The bridge uses plain goroutines and `internal/watch` cells instead of an async runtime.

```
  main goroutine (RPM loop) ──Send──▶ rpmPercent  ──Notify/Take──┐
                            ──Send──▶ controlWatch ──Take────────┤
                                                                  ▼
  brake goroutine (independent; logs samples)              wheel goroutine
                                                           (owns serial port)
```

- Each goroutine that reads shared memory calls `lmu.Connect()` itself. A `SharedMemory` keeps sticky-slot state and must not be shared between goroutines.
- Only the wheel goroutine touches the serial port, so no locking is needed around it.
- Serial write failures are fatal: the error is logged and the process exits, so the launcher's health check notices.

## Building and Testing

```bash
go test ./...                                   # unit tests, run natively on Linux
go vet ./... && GOOS=windows go vet ./...       # vet both platforms
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o build/moza-rpm.exe ./cmd/moza-rpm
```

No C toolchain is needed: the Windows build is pure Go (`golang.org/x/sys/windows` for shared memory and `go.bug.st/serial` for the port).

`internal/lmu/connect_windows_test.go` creates a named mapping the way LMU does and checks `Connect()` against it. It only runs on Windows builds; run it under Wine with:

```bash
GOOS=windows GOARCH=amd64 go test -c -o lmu.test.exe ./internal/lmu
wine lmu.test.exe -test.v
```

## Common Tasks

### Adding a New Telemetry Value

Say you want throttle percentage:

1. **Define the offset** (`internal/lmu/config.go`):
   ```go
   const ThrottleOffset = 0x184
   ```

2. **Add a read method** (`internal/lmu/lmu.go`), reusing `readPlayerSlot` so slot selection behaves like RPM and brake:
   ```go
   func (s *SharedMemory) ReadPlayerThrottle() (float64, bool) {
       return readPlayerSlot(s, func(base int) (float64, bool) {
           v := s.ReadF64(base + ThrottleOffset)
           return v, !math.IsNaN(v) && !math.IsInf(v, 0)
       })
   }
   ```

3. **Add a unit test** in `internal/lmu/lmu_test.go` using `NewFromBytes` and a fake block.

4. **Publish it** from `cmd/moza-rpm/main.go`: create a `watch.New(...)`, start a goroutine that calls `lmu.Connect()` and `Send`s values, and select on its `Notify()` in the wheel goroutine.

### Debugging with Logs

```bash
MOZA_RPM_DEBUG=1 ./scripts/run-moza-rpm.sh
tail -f logs/moza-rpm-debug.log
```

The debug log includes connection events, raw telemetry values, and fatal errors.

## Next Steps

- Read `README.md` for setup and usage
- Run `go doc ./internal/lmu` (or any package) for API documentation
- See `cmd/lmu-dump` and `cmd/brake-monitor` for examples of using `internal/lmu` directly
- Check `DEVELOPING.md` for the development workflow
