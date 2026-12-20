// Package moza handles serial communication with a Moza R9 wheel base and its LED control.
//
// The wheel is controlled via a custom binary protocol where packets are sent to set LED
// colors, brightness levels, and which LEDs light up based on engine RPM.
//
// # Serial protocol overview
//
// Packets have a fixed structure:
//
//		[START] [LENGTH] [COMMAND] [SUBCOMMAND] [PAYLOAD...] [CHECKSUM]
//		0x7e    1 byte   2 bytes   2 bytes       variable    1 byte
//
//	  - START (0x7e) marks the beginning of a packet
//	  - LENGTH is the number of bytes from command to checksum (inclusive)
//	  - COMMAND/SUBCOMMAND identify what the packet does (e.g. 0x3f17 for LED updates)
//	  - PAYLOAD is command-specific data
//	  - CHECKSUM is an additive checksum seeded with 0x0d
//
// # LED control
//
// The wheel has 15 RPM indicator LEDs that light up based on engine speed: none at low RPM,
// left to right as RPM increases, and flashing above [LEDFlashThreshold] to warn of shift.
// [Serial.SendRPMTelemetryCommand] builds a packet with a 2-byte bitmask (15 bits used, one
// per LED).
//
// # Color configuration
//
// The wheel supports customizable LED colors via the RPMColorPayload* and BtnColorPayload*
// packets. Each payload configures colors for a range of LEDs:
//   - payload 1: LEDs 0-4 (usually green)
//   - payload 2: LEDs 5-9 (usually yellow/orange)
//   - payload 3: LEDs 10-14 (usually red)
//
// Button LEDs have their own color payloads and are controlled separately.
package moza

import (
	"fmt"
	"io"
	"math"
	"time"

	"go.bug.st/serial"

	"github.com/troy-barnard/lmu-rpm/internal/runtimecfg"
)

// RPMMaskTemplate is the base packet for Moza RPM LED bitmask updates.
//
// Bytes 6 and 7 are populated with LED on/off bits before sending, and the final byte (index
// 10) is replaced with the computed packet checksum.
//
//	[0]    0x7e   packet start marker
//	[1]    0x06   packet length
//	[2-3]  0x3f17 command/subcommand for LED bitmask
//	[4-5]  0x1a00 reserved bytes
//	[6-7]  LED bitmask
//	[8-9]  reserved
//	[10]   checksum
var RPMMaskTemplate = [11]byte{0x7e, 0x06, 0x3f, 0x17, 0x1a, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}

// Color-configuration packets for RPM LEDs.
var (
	RPMColorPayload1 = [27]byte{0x7e, 0x16, 0x3f, 0x17, 0x19, 0x00, 0x00, 0x00, 0xff, 0x00, 0x01, 0x80, 0xff, 0x00, 0x02, 0xff, 0xff, 0x00, 0x03, 0xff, 0x00, 0x00, 0x04, 0xff, 0x00, 0x00, 0x00}
	RPMColorPayload2 = [27]byte{0x7e, 0x16, 0x3f, 0x17, 0x19, 0x00, 0x05, 0xff, 0x00, 0x00, 0x06, 0xff, 0x00, 0x00, 0x07, 0xff, 0x00, 0x00, 0x08, 0xff, 0x00, 0x00, 0x09, 0xff, 0x00, 0x00, 0x00}
	RPMColorPayload3 = [27]byte{0x7e, 0x16, 0x3f, 0x17, 0x19, 0x00, 0x0a, 0xff, 0x7f, 0x00, 0x0b, 0xff, 0x7f, 0x00, 0x0c, 0xff, 0x7f, 0x00, 0x0d, 0x00, 0x00, 0xff, 0x0e, 0x00, 0x00, 0xff, 0x00}
)

// Color-configuration packets for button LEDs.
var (
	BtnColorPayload1 = [27]byte{0x7e, 0x16, 0x3f, 0x17, 0x19, 0x01, 0x00, 0xff, 0x00, 0x00, 0x01, 0xff, 0x00, 0x00, 0x02, 0xff, 0x00, 0x00, 0x03, 0xff, 0x00, 0x00, 0x04, 0xff, 0x00, 0x00, 0x00}
	BtnColorPayload2 = [27]byte{0x7e, 0x16, 0x3f, 0x17, 0x19, 0x01, 0x05, 0xff, 0x00, 0x00, 0x06, 0xff, 0x00, 0x00, 0x07, 0xff, 0x00, 0x00, 0x08, 0xff, 0x00, 0x00, 0x09, 0xff, 0x00, 0x00, 0x00}
	BtnColorPayload3 = [27]byte{0x7e, 0x16, 0x3f, 0x17, 0x19, 0x01, 0x0a, 0xff, 0x00, 0x00, 0x0b, 0xff, 0x00, 0x00, 0x0c, 0xff, 0x00, 0x00, 0x0d, 0xff, 0x00, 0x00, 0x0e, 0xff, 0x00, 0x00, 0x00}
)

// LEDFlashThreshold is the RPM percentage above which the shift lights enter flashing mode.
const LEDFlashThreshold uint8 = 95

// PortName and BaudRate identify the Moza serial device as seen from Wine/Proton.
const (
	PortName = "COM1"
	BaudRate = 115200
)

// readTimeout bounds how long a poll for button input blocks.
const readTimeout = 100 * time.Millisecond

// Port is the subset of a serial port used by [Serial].
type Port interface {
	io.ReadWriteCloser
}

// Serial is a connection to a Moza wheel/base.
//
// It holds the open serial port and the flash timing state used to toggle LEDs when RPM enters
// the flashing threshold region. It is not safe for concurrent use.
type Serial struct {
	port       Port
	flashStart time.Time
	flashing   bool
}

// New wraps an already-open port.
func New(port Port) *Serial {
	return &Serial{port: port}
}

// Open opens the Moza serial device on COM1 at 115200 baud.
func Open() (*Serial, error) {
	port, err := serial.Open(PortName, &serial.Mode{BaudRate: BaudRate})
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", PortName, err)
	}
	if err := port.SetReadTimeout(readTimeout); err != nil {
		_ = port.Close()
		return nil, fmt.Errorf("set read timeout on %s: %w", PortName, err)
	}
	return New(port), nil
}

// Close closes the serial port.
func (m *Serial) Close() error {
	return m.port.Close()
}

// Checksum computes the Moza packet checksum: an additive sum seeded with 0x0d.
func Checksum(buf []byte) byte {
	ret := byte(0x0d)
	for _, b := range buf {
		ret += b
	}
	return ret
}

// withChecksum fills the last byte of packet with the checksum of the preceding bytes.
func withChecksum(packet []byte) []byte {
	end := len(packet) - 1
	packet[end] = Checksum(packet[:end])
	return packet
}

// SendPacket writes a packet to the serial port.
func (m *Serial) SendPacket(payload []byte) error {
	_, err := m.port.Write(payload)
	return err
}

// TryReadButtonInput reads any available button input data from the serial port and logs it as
// hex for protocol discovery. A read timeout is not an error.
func (m *Serial) TryReadButtonInput() error {
	var buffer [64]byte
	n, err := m.port.Read(buffer[:])
	if n > 0 {
		fmt.Printf("Button input bytes [%d]: % x\n", n, buffer[:n])
	}
	if err != nil && err != io.EOF {
		return err
	}
	return nil
}

// SendRPMTelemetryCommand builds and sends an RPM LED bitmask update for the given percent.
func (m *Serial) SendRPMTelemetryCommand(percent uint8, fillStartPercent, fillEndPercent float32) error {
	packet := RPMMaskTemplate

	start := runtimecfg.ClampF32(fillStartPercent, runtimecfg.MinFillStartPercent, runtimecfg.MaxFillStartPercent)
	end := runtimecfg.ClampF32(max(fillEndPercent, start+1.0), runtimecfg.MinFillEndPercent, runtimecfg.MaxFillEndPercent)
	step := (end - start) / float32(runtimecfg.LEDCount-1)
	percentF := float32(percent)

	for ledIdx := 0; ledIdx < runtimecfg.LEDCount; ledIdx++ {
		threshold := start + step*float32(ledIdx)
		if percentF < threshold {
			continue
		}

		if ledIdx < 8 {
			packet[6] |= 1 << ledIdx
		} else {
			packet[7] |= 1 << (ledIdx - 8)
		}
	}

	return m.SendPacket(withChecksum(packet[:]))
}

// SendRPMColorConfiguration sends the three RPM color payloads scaled to brightness.
func (m *Serial) SendRPMColorConfiguration(brightness float32) error {
	for _, payload := range [][27]byte{RPMColorPayload1, RPMColorPayload2, RPMColorPayload3} {
		applyBrightnessToColorPayload(payload[:], brightness)
		if err := m.SendPacket(withChecksum(payload[:])); err != nil {
			return err
		}
	}
	return nil
}

// Initialize sends startup color configuration to the RPM/button LEDs when requested.
func (m *Serial) Initialize(forceRPMColors, forceButtonColors bool, brightness float32) error {
	time.Sleep(250 * time.Millisecond)

	if forceRPMColors {
		if err := m.SendRPMColorConfiguration(brightness); err != nil {
			return err
		}
	}

	if forceButtonColors {
		if err := m.RefreshButtonColors(); err != nil {
			return err
		}
	}

	time.Sleep(250 * time.Millisecond)
	return nil
}

// RefreshButtonColors re-applies the bridge button color payloads.
func (m *Serial) RefreshButtonColors() error {
	for _, payload := range [][27]byte{BtnColorPayload1, BtnColorPayload2, BtnColorPayload3} {
		if err := m.SendPacket(withChecksum(payload[:])); err != nil {
			return err
		}
	}
	return nil
}

// UpdateRPMTelemetry updates the RPM LEDs, applying a blink effect above [LEDFlashThreshold].
func (m *Serial) UpdateRPMTelemetry(actualPercent uint8, fillStartPercent, fillEndPercent float32) error {
	percent := actualPercent
	if percent > LEDFlashThreshold {
		if m.flashing {
			if (time.Since(m.flashStart).Milliseconds()>>7)&1 == 1 {
				percent = 0
			}
		} else {
			percent = 0
			m.flashStart = time.Now()
			m.flashing = true
		}
	} else if m.flashing {
		m.flashing = false
	}

	return m.SendRPMTelemetryCommand(percent, fillStartPercent, fillEndPercent)
}

func scaledRGB(value uint8, brightness float32) uint8 {
	b := runtimecfg.ClampF32(brightness, runtimecfg.MinBrightness, runtimecfg.MaxBrightness)
	scaled := math.Round(float64(float32(value) * b))
	return uint8(min(max(scaled, 0), 255))
}

func applyBrightnessToColorPayload(payload []byte, brightness float32) {
	if len(payload) < 9 {
		return
	}

	for i := 7; i+2 < len(payload)-1; i += 4 {
		payload[i] = scaledRGB(payload[i], brightness)
		payload[i+1] = scaledRGB(payload[i+1], brightness)
		payload[i+2] = scaledRGB(payload[i+2], brightness)
	}
}
