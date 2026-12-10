package canon

import (
	"fmt"
	"strings"
	"time"

	"airshutter/pkg/ptpip"
)

const (
	OpCanonFactorySend uint16 = 0x9052
	OpCanonFactoryRecv uint16 = 0x9053
)

// MaskSerialNumber redacts the middle of a camera serial number for safe public issue reporting.
func MaskSerialNumber(serial string) string {
	s := strings.TrimSpace(serial)
	if len(s) <= 4 {
		return "****"
	}
	return s[:2] + strings.Repeat("*", len(s)-4) + s[len(s)-2:]
}

// FormatDiagnosticReport generates a sanitized diagnostic report suitable for GitHub issues.
func FormatDiagnosticReport(info *ptpip.DeviceInfo, handshake ptpip.InitCommandAck) string {
	var b strings.Builder
	b.WriteString("=== AirShutter Diagnostic Report (Sanitized) ===\n")
	fmt.Fprintf(&b, "Timestamp:          %s\n", time.Now().Format(time.RFC3339))
	fmt.Fprintf(&b, "Handshake Name:     %s\n", handshake.CameraName)
	fmt.Fprintf(&b, "Manufacturer:       %s\n", info.Manufacturer)
	fmt.Fprintf(&b, "Model:              %s\n", info.Model)
	fmt.Fprintf(&b, "Firmware Version:   %s\n", info.DeviceVersion)
	fmt.Fprintf(&b, "Serial (Masked):    %s\n", MaskSerialNumber(info.SerialNumber))
	fmt.Fprintf(&b, "Vendor Ext ID:      0x%08x (ver %d)\n", info.VendorExtensionID, info.VendorExtensionVer)
	fmt.Fprintf(&b, "Vendor Ext Desc:    %s\n", info.VendorExtensionDesc)
	fmt.Fprintf(&b, "Factory Send 0x9052:%v\n", info.SupportsOperation(OpCanonFactorySend))
	fmt.Fprintf(&b, "Factory Recv 0x9053:%v\n", info.SupportsOperation(OpCanonFactoryRecv))
	fmt.Fprintf(&b, "Operations (%d):\n", len(info.OperationsSupported))

	for i, op := range info.OperationsSupported {
		if i%8 == 0 {
			b.WriteString("  ")
		}
		fmt.Fprintf(&b, "0x%04X", op)
		if i < len(info.OperationsSupported)-1 {
			if (i+1)%8 == 0 {
				b.WriteString("\n")
			} else {
				b.WriteString(", ")
			}
		}
	}
	b.WriteString("\n=================================================\n")
	return b.String()
}
