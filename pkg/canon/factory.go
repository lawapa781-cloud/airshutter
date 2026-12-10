package canon

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"

	"airshutter/pkg/ptpip"
)

// Strict read-only allowlist of Canon MPU factory commands.
// Any other command (especially MonWrite, FA_SetProperty, FA_SetCalendar, etc.)
// is strictly forbidden and blocked before any packet is constructed or sent.
const (
	CmdMonOpen           = "MonOpen"
	CmdMonReadAndGetData = "MonReadAndGetData"
	CmdMonClose          = "MonClose"
)

const factoryArgTypeInt uint32 = 2

// ErrForbiddenFactoryCommand is returned whenever a non-whitelisted factory command is requested.
var ErrForbiddenFactoryCommand = errors.New("forbidden canon factory command: only MonOpen, MonReadAndGetData, and MonClose are allowed")

var allowedFactoryCommands = map[string]bool{
	CmdMonOpen:           true,
	CmdMonReadAndGetData: true,
	CmdMonClose:          true,
}

// IsAllowedFactoryCommand reports whether cmd is in the strict read-only allowlist.
func IsAllowedFactoryCommand(cmd string) bool {
	return allowedFactoryCommands[cmd]
}

// BuildFactoryPayload constructs the 0x9052 Data-OUT payload for a whitelisted command.
// Wire format:
//   - NUL-terminated ASCII command name
//   - uint32 argc (little-endian)
//   - argc * 20-byte argument records: <u32 tag=2><u32 value><12 bytes 0x00>
func BuildFactoryPayload(cmd string, args ...uint32) ([]byte, error) {
	if !IsAllowedFactoryCommand(cmd) {
		return nil, fmt.Errorf("%w: %q", ErrForbiddenFactoryCommand, cmd)
	}
	if cmd != CmdMonReadAndGetData && len(args) != 0 {
		return nil, fmt.Errorf("factory command %q must not take arguments, got %d", cmd, len(args))
	}

	var buf bytes.Buffer
	buf.WriteString(cmd)
	buf.WriteByte(0x00)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(args)))

	var zeros [12]byte
	for _, arg := range args {
		_ = binary.Write(&buf, binary.LittleEndian, factoryArgTypeInt)
		_ = binary.Write(&buf, binary.LittleEndian, arg)
		buf.Write(zeros[:])
	}
	if len(args) == 0 {
		// Canon MPU protocol requires 24 zero bytes when argc == 0.
		var trailer [24]byte
		buf.Write(trailer[:])
	} else {
		// Canon MPU protocol requires 4 extra zero bytes after the final 20-byte record (16 total).
		var trailer [4]byte
		buf.Write(trailer[:])
	}
	return buf.Bytes(), nil
}

// SendFactoryCommand validates cmd against the strict read-only allowlist and sends it via 0x9052.
func SendFactoryCommand(client *ptpip.Client, cmd string, args ...uint32) error {
	payload, err := BuildFactoryPayload(cmd, args...)
	if err != nil {
		return err
	}
	// Per Canon 0x9052 spec: (0, 1) if a reply follows via 0x9053, (0, 0) if no reply follows.
	expectReply := uint32(0)
	if cmd == CmdMonReadAndGetData {
		expectReply = 1
	}
	code, _, err := client.SendOperation(OpCanonFactorySend, payload, 0, expectReply)
	if err != nil {
		return fmt.Errorf("send factory command %s: %w", cmd, err)
	}
	if code != ptpip.RespOK {
		return fmt.Errorf("factory command %s failed: %s", cmd, ptpip.FormatResponseCode(code))
	}
	return nil
}

// RecvFactoryReply reads the response payload from the Canon factory channel via 0x9053.
func RecvFactoryReply(client *ptpip.Client) ([]byte, error) {
	code, data, err := client.SendOperation(OpCanonFactoryRecv, nil, 0, 0, 1)
	if err != nil {
		return nil, fmt.Errorf("recv factory reply: %w", err)
	}
	if code != ptpip.RespOK {
		return nil, fmt.Errorf("factory reply 0x9053 failed: %s", ptpip.FormatResponseCode(code))
	}
	return data, nil
}
