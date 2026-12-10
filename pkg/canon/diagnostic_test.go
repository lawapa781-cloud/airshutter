package canon

import (
	"strings"
	"testing"

	"airshutter/pkg/ptpip"
)

func TestMaskSerialNumber(t *testing.T) {
	if got := MaskSerialNumber("0123456789AB"); got != "01********AB" {
		t.Fatalf("unexpected masked serial: %q", got)
	}
	if got := MaskSerialNumber("1234"); got != "****" {
		t.Fatalf("unexpected short masked serial: %q", got)
	}
}

func TestFormatDiagnosticReport(t *testing.T) {
	info := &ptpip.DeviceInfo{
		Manufacturer:        "Canon Inc.",
		Model:               "Canon EOS 77D",
		DeviceVersion:       "3-1.0.2",
		SerialNumber:        "0123456789AB",
		OperationsSupported: []uint16{0x1001, 0x1002, 0x9052, 0x9053},
	}
	report := FormatDiagnosticReport(info, ptpip.InitCommandAck{CameraName: "Canon EOS 77D"})
	if strings.Contains(report, "0123456789AB") {
		t.Fatalf("report leaked unmasked serial number")
	}
	if !strings.Contains(report, "01********AB") {
		t.Fatalf("report missing masked serial number")
	}
	if !strings.Contains(report, "Factory Send 0x9052:true") {
		t.Fatalf("report missing 0x9052 status")
	}
}
