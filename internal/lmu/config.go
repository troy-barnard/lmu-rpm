package lmu

// LMU shared-memory configuration and offsets.
//
// These values describe the memory layout used to extract telemetry from Le Mans Ultimate's
// shared memory block. They are based on reverse-engineering the LMU telemetry structure.
//
// # Memory layout
//
// The block contains:
//  1. a header section (bytes 0-128,463) with metadata and game state
//  2. a telemetry section (bytes 128,464+) with per-vehicle telemetry records
//
// Each vehicle telemetry record is 1,888 bytes and contains, among other things:
//   - engine RPM (float64 at offset 0x164)
//   - engine max RPM (float64 at offset 0x214)
//   - brake input (float64 at offset 0x18c or 0x1a4)
//
// # Offsets vs addresses
//
// Unless stated otherwise, offsets below are relative within the vehicle telemetry record,
// not absolute addresses in the shared memory block:
//
//	absolute = TelemetryOffset + TelemInfoOffset + vehicleIndex*TelemInfoSize + relativeOffset

// MappingNames lists the candidate shared-memory mapping names exposed by LMU under
// Wine/Proton. Some environments expose the object in the default namespace (LMU_Data) while
// others expose it in the global namespace (Global\LMU_Data).
var MappingNames = []string{`LMU_Data`, `Global\LMU_Data`}

const (
	// TelemetryOffset is the byte offset from the start of the shared-memory block to
	// telemetry data.
	TelemetryOffset = 128_464

	// TelemInfoOffset is the offset within the telemetry block where per-vehicle telemetry
	// records begin.
	TelemInfoOffset = 4

	// TelemInfoSize is the size in bytes of a single per-vehicle telemetry record.
	TelemInfoSize = 1_888

	// EngineRPMOffset is the offset within a vehicle record of current engine RPM (float64).
	EngineRPMOffset = 356

	// EngineMaxRPMOffset is the offset within a vehicle record of engine max RPM (float64).
	EngineMaxRPMOffset = 532

	// BrakePercentOffset is the primary brake offset: mUnfilteredBrake (0x18c). It is confirmed
	// working: raw pedal input that was verified responding to pedal motion in testing.
	BrakePercentOffset = 0x18c

	// BrakePercentFallbackOffset is the fallback brake offset: mFilteredBrake (0x1a4), the
	// game-engine smoothed value with lower noise. It includes game-applied filtering that
	// reduces vibration noise from flat spots.
	BrakePercentFallbackOffset = 0x1a4

	// MaxVehicles is the upper bound for valid LMU vehicle indices in shared telemetry.
	MaxVehicles = 104
)

// BrakeCandidateOffsets are offsets within a vehicle record inspected for brake-pedal
// telemetry.
//
// The official LMU SharedMemoryInterface.hpp shows driver input fields
// (throttle/brake/steering/clutch) starting around 0x184. These are the key offsets to check,
// plus a few nearby addresses.
var BrakeCandidateOffsets = [...]int{
	// Driver input section (official offsets based on struct)
	0x184, 0x18c, 0x194, 0x19c, // unfiltered throttle, brake, steering, clutch
	0x1a4, 0x1ac, 0x1b4, 0x1bc, // filtered throttle, brake, steering, clutch
	// Generic backups
	0x0, 0x4, 0x8, 0x10, 0x18, 0x20, 0x28, 0x30, 0x38, 0x40, 0x48, 0x50, 0x58, 0x60,
	0x68, 0x70, 0x78, 0x80, 0x90, 0xa0, 0xb0, 0xc0, 0xd0, 0xe0, 0xf0, 0x100, 0x120,
	0x140, 0x160,
}
