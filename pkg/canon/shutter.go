package canon

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"

	"airshutter/pkg/ptpip"
)

// Known Canon MPU counter addresses for DIGIC 6/7+ bodies (read-only).
const (
	AddrShutterCount uint32 = 0x1001
	AddrMirrorCount  uint32 = 0x100B
	DefaultReadLen   uint32 = 0x0A // 10 bytes
)

// CounterSnapshot holds a single read-only counter reading and its raw bytes for verification.
type CounterSnapshot struct {
	ShutterCount uint32
	ShutterRaw   []byte
	MirrorCount  uint32
	MirrorRaw    []byte
	HasMirror    bool
}

// ReadCounters opens the Canon MPU monitor (MonOpen), reads shutter/mirror counters
// via MonReadAndGetData, and always attempts MonClose in defer.
func ReadCounters(client *ptpip.Client) (*CounterSnapshot, error) {
	if err := SendFactoryCommand(client, CmdMonOpen); err != nil {
		return nil, err
	}
	defer func() {
		_ = SendFactoryCommand(client, CmdMonClose)
	}()

	shutterRaw, err := readMemoryAddress(client, AddrShutterCount, DefaultReadLen)
	if err != nil {
		return nil, fmt.Errorf("read shutter counter (0x%04x): %w", AddrShutterCount, err)
	}
	shutterCount, err := DecodeCounterBytes(shutterRaw)
	if err != nil {
		return nil, fmt.Errorf("decode shutter counter (raw=%s): %w", FormatRawHex(shutterRaw), err)
	}

	snap := &CounterSnapshot{
		ShutterCount: shutterCount,
		ShutterRaw:   shutterRaw,
	}

	// Best-effort mirror counter read (skip when 0 so mirrorless bodies are not misreported)
	if mirrorRaw, err := readMemoryAddress(client, AddrMirrorCount, DefaultReadLen); err == nil {
		if mirrorCount, err := DecodeCounterBytes(mirrorRaw); err == nil && mirrorCount > 0 {
			snap.MirrorCount = mirrorCount
			snap.MirrorRaw = mirrorRaw
			snap.HasMirror = true
		}
	}

	return snap, nil
}

func readMemoryAddress(client *ptpip.Client, addr, length uint32) ([]byte, error) {
	if err := SendFactoryCommand(client, CmdMonReadAndGetData, factoryArgTypeInt, addr, length); err != nil {
		return nil, err
	}
	return RecvFactoryReply(client)
}

// DecodeCounterBytes decodes the 10-byte Canon MPU counter payload returned by 0x9053.
// Bytes [0..1] store the big-endian upper 16 bits (supporting counts > 65,535),
// and the low byte is the last non-zero byte across offsets 2..9.
func DecodeCounterBytes(raw []byte) (uint32, error) {
	if len(raw) == 0 {
		return 0, fmt.Errorf("empty counter payload")
	}
	if len(raw) == 4 {
		return binary.LittleEndian.Uint32(raw), nil
	}
	if len(raw) >= 10 {
		// Standard 10-byte Canon MPU format:
		// e.g. 00 66 00 00 00 00 00 00 f2 00 -> (0x00 << 16) | (0x66 << 8) | 0xf2 = 26354
		// e.g. 01 38 00 00 00 00 00 00 80 00 -> (0x01 << 16) | (0x38 << 8) | 0x80 = 80000
		upper := (uint32(raw[0]) << 16) | (uint32(raw[1]) << 8)
		var low uint32
		for i := len(raw) - 1; i >= 2; i-- {
			if raw[i] != 0 {
				low = uint32(raw[i])
				break
			}
		}
		return upper | low, nil
	}
	return 0, fmt.Errorf("unexpected counter payload length %d", len(raw))
}

// FormatRawHex returns space-separated lowercase hex bytes for diagnostic display.
func FormatRawHex(b []byte) string {
	if len(b) == 0 {
		return "(empty)"
	}
	s := hex.EncodeToString(b)
	var out strings.Builder
	for i := 0; i < len(s); i += 2 {
		if i > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(s[i : i+2])
	}
	return out.String()
}
