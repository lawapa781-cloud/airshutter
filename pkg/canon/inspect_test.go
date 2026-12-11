package canon

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"airshutter/pkg/ptpip"
)

func TestParseEOSEventProps(t *testing.T) {
	var stream bytes.Buffer
	writeProp := func(code uint32, val []byte) {
		recLen := uint32(12 + len(val))
		_ = binary.Write(&stream, binary.LittleEndian, recLen)
		_ = binary.Write(&stream, binary.LittleEndian, EventCanonPropValueChanged)
		_ = binary.Write(&stream, binary.LittleEndian, code)
		stream.Write(val)
	}

	writeProp(PropLensName, append([]byte("EF-S18-135mm f/3.5-5.6 IS USM"), 0))
	var bat [4]byte
	binary.LittleEndian.PutUint32(bat[:], 4)
	writeProp(PropBatteryPower, bat[:])
	// End terminator (len=8, type=0)
	_ = binary.Write(&stream, binary.LittleEndian, uint32(8))
	_ = binary.Write(&stream, binary.LittleEndian, uint32(0))

	props := ParseEOSEventProps(stream.Bytes())
	if len(props) != 2 {
		t.Fatalf("expected 2 props, got %d", len(props))
	}
	if got := cleanASCII(props[PropLensName]); got != "EF-S18-135mm f/3.5-5.6 IS USM" {
		t.Fatalf("unexpected lens name: %q", got)
	}
	if binary.LittleEndian.Uint32(props[PropBatteryPower]) != 4 {
		t.Fatalf("unexpected battery level")
	}
}

func TestParseStorageInfo(t *testing.T) {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(4)) // RemovableRAM
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2)) // GenericHierarchical
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // ReadWrite
	_ = binary.Write(&buf, binary.LittleEndian, uint64(64*1024*1024*1024))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(32*1024*1024*1024))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1200))
	buf.WriteByte(0) // empty desc
	buf.WriteByte(0) // empty label

	st, err := ParseStorageInfo(0x00020001, buf.Bytes())
	if err != nil {
		t.Fatalf("ParseStorageInfo failed: %v", err)
	}
	if st.MaxCapacity != 64*1024*1024*1024 {
		t.Fatalf("unexpected capacity: %d", st.MaxCapacity)
	}

	rep := FormatInspectReport(&InspectReport{
		DeviceInfo: &ptpip.DeviceInfo{Model: "Canon EOS 77D", SerialNumber: "1600000000c1"},
		Storages:   []StorageInfo{st},
		EOSProps:   map[uint32][]byte{PropLensName: []byte("EF50mm f/1.8 STM\x00")},
	})
	if !strings.Contains(rep, "EF50mm f/1.8 STM") || !strings.Contains(rep, "64.00 GB") {
		t.Fatalf("inspect report missing expected fields:\n%s", rep)
	}
}

func TestDecodeErrorLogCountsAndRatio(t *testing.T) {
	// Real Canon EOS 77D 0x1198 32-byte trace: 10268 x6, 10241, 6398
	raw := []byte{
		0x00, 0x00, 0x28, 0x1c,
		0x00, 0x00, 0x28, 0x1c,
		0x00, 0x00, 0x28, 0x1c,
		0x00, 0x00, 0x28, 0x1c,
		0x00, 0x00, 0x28, 0x1c,
		0x00, 0x00, 0x28, 0x1c,
		0x00, 0x00, 0x28, 0x01,
		0x00, 0x00, 0x18, 0xfe,
	}
	counts := DecodeErrorLogCounts(raw)
	if len(counts) != 8 || counts[0] != 10268 || counts[6] != 10241 || counts[7] != 6398 {
		t.Fatalf("unexpected error log counts: %v", counts)
	}

	rep := &InspectReport{
		ShutterCount: 10283,
		MirrorCount:  7257,
		HasMirror:    true,
	}
	pct, ok := rep.LiveViewPercent()
	if !ok || pct < 29.0 || pct > 30.0 {
		t.Fatalf("unexpected live view ratio: %.2f (ok=%v)", pct, ok)
	}

	// Mirrorless body with MirrorCount == 0 must NOT report 100% live view ratio
	mirrorless := &InspectReport{
		ShutterCount: 5000,
		MirrorCount:  0,
		HasMirror:    true,
	}
	if _, ok := mirrorless.LiveViewPercent(); ok {
		t.Fatalf("mirrorless with MirrorCount=0 should not report live view ratio")
	}

	// Legacy DIGIC 5+ (e.g. 6D / 70D) 0xD1AC fallback from GetEvent
	var d1ac [4]byte
	binary.LittleEndian.PutUint32(d1ac[:], 42195)
	legacy := &InspectReport{
		EOSProps: map[uint32][]byte{PropShutterCounter: d1ac[:]},
	}
	ApplyLegacyShutterFallback(legacy, nil, nil)
	if !legacy.HasShutter || legacy.ShutterCount != 42195 || legacy.ShutterSource != "legacy-0xD1AC" {
		t.Fatalf("unexpected legacy 0xD1AC result: %+v", legacy)
	}
}
