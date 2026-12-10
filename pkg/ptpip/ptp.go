package ptpip

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// DeviceInfo represents the parsed ISO-15740 GetDeviceInfo (0x1001) dataset.
type DeviceInfo struct {
	StandardVersion      uint16
	VendorExtensionID    uint32
	VendorExtensionVer   uint16
	VendorExtensionDesc  string
	FunctionalMode       uint16
	OperationsSupported  []uint16
	EventsSupported      []uint16
	DevicePropsSupported []uint16
	CaptureFormats       []uint16
	ImageFormats         []uint16
	Manufacturer         string
	Model                string
	DeviceVersion        string
	SerialNumber         string
}

// OpenSession opens a PTP session with the given sessionID (typically 1).
func (c *Client) OpenSession(sessionID uint32) error {
	code, _, err := c.SendOperation(OpOpenSession, nil, sessionID)
	if err != nil {
		return err
	}
	if code != RespOK && code != RespSessionAlreadyOpen {
		return fmt.Errorf("OpenSession failed: %s", FormatResponseCode(code))
	}
	return nil
}

// CloseSession closes the active PTP session.
func (c *Client) CloseSession() error {
	code, _, err := c.SendOperation(OpCloseSession, nil)
	if err != nil {
		return err
	}
	if code != RespOK && code != RespSessionNotOpen {
		return fmt.Errorf("CloseSession failed: %s", FormatResponseCode(code))
	}
	return nil
}

// GetDeviceInfo executes standard PTP GetDeviceInfo (0x1001) and parses the dataset.
func (c *Client) GetDeviceInfo() (*DeviceInfo, error) {
	code, data, err := c.SendOperation(OpGetDeviceInfo, nil)
	if err != nil {
		return nil, err
	}
	if code != RespOK {
		return nil, fmt.Errorf("GetDeviceInfo failed: %s", FormatResponseCode(code))
	}
	return ParseDeviceInfo(data)
}

// ParseDeviceInfo parses an ISO-15740 DeviceInfo binary dataset.
func ParseDeviceInfo(data []byte) (*DeviceInfo, error) {
	r := bytes.NewReader(data)
	info := &DeviceInfo{}

	if err := binary.Read(r, binary.LittleEndian, &info.StandardVersion); err != nil {
		return nil, fmt.Errorf("read StandardVersion: %w", err)
	}
	if err := binary.Read(r, binary.LittleEndian, &info.VendorExtensionID); err != nil {
		return nil, fmt.Errorf("read VendorExtensionID: %w", err)
	}
	if err := binary.Read(r, binary.LittleEndian, &info.VendorExtensionVer); err != nil {
		return nil, fmt.Errorf("read VendorExtensionVer: %w", err)
	}
	var err error
	if info.VendorExtensionDesc, err = ReadPTPString(r); err != nil {
		return nil, fmt.Errorf("read VendorExtensionDesc: %w", err)
	}
	if err := binary.Read(r, binary.LittleEndian, &info.FunctionalMode); err != nil {
		return nil, fmt.Errorf("read FunctionalMode: %w", err)
	}
	if info.OperationsSupported, err = ReadUint16Array(r); err != nil {
		return nil, fmt.Errorf("read OperationsSupported: %w", err)
	}
	if info.EventsSupported, err = ReadUint16Array(r); err != nil {
		return nil, fmt.Errorf("read EventsSupported: %w", err)
	}
	if info.DevicePropsSupported, err = ReadUint16Array(r); err != nil {
		return nil, fmt.Errorf("read DevicePropsSupported: %w", err)
	}
	if info.CaptureFormats, err = ReadUint16Array(r); err != nil {
		return nil, fmt.Errorf("read CaptureFormats: %w", err)
	}
	if info.ImageFormats, err = ReadUint16Array(r); err != nil {
		return nil, fmt.Errorf("read ImageFormats: %w", err)
	}
	if info.Manufacturer, err = ReadPTPString(r); err != nil {
		return nil, fmt.Errorf("read Manufacturer: %w", err)
	}
	if info.Model, err = ReadPTPString(r); err != nil {
		return nil, fmt.Errorf("read Model: %w", err)
	}
	if info.DeviceVersion, err = ReadPTPString(r); err != nil {
		return nil, fmt.Errorf("read DeviceVersion: %w", err)
	}
	if info.SerialNumber, err = ReadPTPString(r); err != nil {
		return nil, fmt.Errorf("read SerialNumber: %w", err)
	}
	return info, nil
}

// SupportsOperation returns true if op is present in OperationsSupported.
func (d *DeviceInfo) SupportsOperation(op uint16) bool {
	for _, supported := range d.OperationsSupported {
		if supported == op {
			return true
		}
	}
	return false
}
