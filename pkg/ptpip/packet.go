package ptpip

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf16"
)

const (
	DefaultPort            = 15740
	DefaultProtocolVersion = uint32(0x00010000)
	MaxPacketSize          = 64 * 1024 * 1024 // 64 MiB sanity cap
)

// PTP/IP Packet Types (CIPA DC-005-2005), little-endian uint32.
const (
	PacketInitCommandRequest uint32 = 0x00000001
	PacketInitCommandAck     uint32 = 0x00000002
	PacketInitEventRequest   uint32 = 0x00000003
	PacketInitEventAck       uint32 = 0x00000004
	PacketInitFail           uint32 = 0x00000005
	PacketCmdRequest         uint32 = 0x00000006
	PacketCmdResponse        uint32 = 0x00000007
	PacketEvent              uint32 = 0x00000008
	PacketStartData          uint32 = 0x00000009
	PacketData               uint32 = 0x0000000A
	PacketCancel             uint32 = 0x0000000B
	PacketEndData            uint32 = 0x0000000C
	PacketPing               uint32 = 0x0000000D
	PacketPong               uint32 = 0x0000000E
)

// DataPhaseInfo values in Cmd_Request.
const (
	DataPhaseUnknown  uint32 = 0x00000000
	DataPhaseNoneOrIn uint32 = 0x00000001
	DataPhaseOut      uint32 = 0x00000002
)

// Standard ISO-15740 PTP Operation Codes.
const (
	OpGetDeviceInfo uint16 = 0x1001
	OpOpenSession   uint16 = 0x1002
	OpCloseSession  uint16 = 0x1003
)

// Standard ISO-15740 PTP Response Codes.
const (
	RespOK                    uint16 = 0x2001
	RespGeneralError          uint16 = 0x2002
	RespSessionNotOpen        uint16 = 0x2003
	RespInvalidTransactionID  uint16 = 0x2004
	RespOperationNotSupported uint16 = 0x2005
	RespParameterNotSupported uint16 = 0x2006
	RespDeviceBusy            uint16 = 0x2019
	RespSessionAlreadyOpen    uint16 = 0x201E
)

// Packet represents a framed PTP/IP packet (8-byte header + payload).
type Packet struct {
	Type    uint32
	Payload []byte
}

// Marshal serializes a PTP/IP packet with its 8-byte little-endian header.
func (p Packet) Marshal() []byte {
	totalLen := uint32(8 + len(p.Payload))
	buf := make([]byte, totalLen)
	binary.LittleEndian.PutUint32(buf[0:4], totalLen)
	binary.LittleEndian.PutUint32(buf[4:8], p.Type)
	copy(buf[8:], p.Payload)
	return buf
}

// ReadPacket reads a single length-prefixed PTP/IP packet from r.
func ReadPacket(r io.Reader) (Packet, error) {
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Packet{}, err
	}
	totalLen := binary.LittleEndian.Uint32(header[0:4])
	pktType := binary.LittleEndian.Uint32(header[4:8])
	if totalLen < 8 || totalLen > MaxPacketSize {
		return Packet{}, fmt.Errorf("invalid ptpip packet length: %d", totalLen)
	}
	payload := make([]byte, totalLen-8)
	if len(payload) > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return Packet{}, err
		}
	}
	return Packet{Type: pktType, Payload: payload}, nil
}

// EncodeUTF16LE encodes a Go string into null-terminated UTF-16LE bytes (used in Init_Command_Request).
func EncodeUTF16LE(s string) []byte {
	runes := utf16.Encode([]rune(s))
	buf := make([]byte, (len(runes)+1)*2)
	for i, r := range runes {
		binary.LittleEndian.PutUint16(buf[i*2:(i+1)*2], r)
	}
	// trailing 0x0000 already zero-initialized
	return buf
}

// DecodeUTF16LE decodes null-terminated UTF-16LE bytes into a Go string.
func DecodeUTF16LE(b []byte) (string, int) {
	var runes []uint16
	consumed := 0
	for i := 0; i+1 < len(b); i += 2 {
		v := binary.LittleEndian.Uint16(b[i : i+2])
		consumed = i + 2
		if v == 0 {
			break
		}
		runes = append(runes, v)
	}
	return string(utf16.Decode(runes)), consumed
}

// BuildInitCommandRequest builds an Init_Command_Request packet (0x00000001).
func BuildInitCommandRequest(guid [16]byte, friendlyName string, protocolVersion uint32) Packet {
	nameBytes := EncodeUTF16LE(friendlyName)
	payload := make([]byte, 16+len(nameBytes)+4)
	copy(payload[0:16], guid[:])
	copy(payload[16:16+len(nameBytes)], nameBytes)
	binary.LittleEndian.PutUint32(payload[16+len(nameBytes):], protocolVersion)
	return Packet{Type: PacketInitCommandRequest, Payload: payload}
}

// InitCommandAck holds the parsed Init_Command_Ack (0x00000002) payload.
type InitCommandAck struct {
	ConnectionNumber uint32
	CameraGUID       [16]byte
	CameraName       string
	ProtocolVersion  uint32
}

// ParseInitCommandAck parses an Init_Command_Ack payload.
func ParseInitCommandAck(payload []byte) (InitCommandAck, error) {
	if len(payload) < 24 {
		return InitCommandAck{}, fmt.Errorf("init command ack too short: %d bytes", len(payload))
	}
	var ack InitCommandAck
	ack.ConnectionNumber = binary.LittleEndian.Uint32(payload[0:4])
	copy(ack.CameraGUID[:], payload[4:20])
	name, consumed := DecodeUTF16LE(payload[20:])
	ack.CameraName = name
	offset := 20 + consumed
	if offset+4 <= len(payload) {
		ack.ProtocolVersion = binary.LittleEndian.Uint32(payload[offset : offset+4])
	}
	return ack, nil
}

// BuildInitEventRequest builds an Init_Event_Request packet (0x00000003).
func BuildInitEventRequest(connectionNumber uint32) Packet {
	payload := make([]byte, 4)
	binary.LittleEndian.PutUint32(payload, connectionNumber)
	return Packet{Type: PacketInitEventRequest, Payload: payload}
}

// BuildCmdRequest builds a Cmd_Request packet (0x00000006).
func BuildCmdRequest(dataPhase uint32, opcode uint16, txID uint32, params ...uint32) Packet {
	payload := make([]byte, 4+2+4+len(params)*4)
	binary.LittleEndian.PutUint32(payload[0:4], dataPhase)
	binary.LittleEndian.PutUint16(payload[4:6], opcode)
	binary.LittleEndian.PutUint32(payload[6:10], txID)
	for i, p := range params {
		binary.LittleEndian.PutUint32(payload[10+i*4:14+i*4], p)
	}
	return Packet{Type: PacketCmdRequest, Payload: payload}
}

// CmdResponse holds the parsed Cmd_Response (0x00000007) payload.
type CmdResponse struct {
	ResponseCode  uint16
	TransactionID uint32
	Params        []uint32
}

// ParseCmdResponse parses a Cmd_Response payload.
func ParseCmdResponse(payload []byte) (CmdResponse, error) {
	if len(payload) < 6 {
		return CmdResponse{}, fmt.Errorf("cmd response too short: %d bytes", len(payload))
	}
	resp := CmdResponse{
		ResponseCode:  binary.LittleEndian.Uint16(payload[0:2]),
		TransactionID: binary.LittleEndian.Uint32(payload[2:6]),
	}
	for offset := 6; offset+4 <= len(payload); offset += 4 {
		resp.Params = append(resp.Params, binary.LittleEndian.Uint32(payload[offset:offset+4]))
	}
	return resp, nil
}

// BuildStartData builds a Start_Data_Packet (0x00000009) with 8-byte TotalDataLength.
func BuildStartData(txID uint32, totalLen uint64) Packet {
	payload := make([]byte, 12)
	binary.LittleEndian.PutUint32(payload[0:4], txID)
	binary.LittleEndian.PutUint64(payload[4:12], totalLen)
	return Packet{Type: PacketStartData, Payload: payload}
}

// BuildDataPacket builds a Data_Packet (0x0000000A).
func BuildDataPacket(txID uint32, chunk []byte) Packet {
	payload := make([]byte, 4+len(chunk))
	binary.LittleEndian.PutUint32(payload[0:4], txID)
	copy(payload[4:], chunk)
	return Packet{Type: PacketData, Payload: payload}
}

// BuildEndData builds an End_Data_Packet (0x0000000C).
func BuildEndData(txID uint32, finalChunk []byte) Packet {
	payload := make([]byte, 4+len(finalChunk))
	binary.LittleEndian.PutUint32(payload[0:4], txID)
	copy(payload[4:], finalChunk)
	return Packet{Type: PacketEndData, Payload: payload}
}

// ParseStartData parses a Start_Data_Packet payload.
func ParseStartData(payload []byte) (txID uint32, totalLen uint64, err error) {
	if len(payload) < 12 {
		return 0, 0, fmt.Errorf("start data packet too short: %d bytes", len(payload))
	}
	return binary.LittleEndian.Uint32(payload[0:4]), binary.LittleEndian.Uint64(payload[4:12]), nil
}

// ParseDataPayload extracts TransactionID and raw chunk from Data_Packet or End_Data_Packet.
func ParseDataPayload(payload []byte) (txID uint32, chunk []byte, err error) {
	if len(payload) < 4 {
		return 0, nil, errors.New("data packet payload shorter than 4 bytes")
	}
	return binary.LittleEndian.Uint32(payload[0:4]), payload[4:], nil
}

// ReadPTPString reads a standard ISO-15740 PTP length-prefixed UTF-16LE string from r.
func ReadPTPString(r *bytes.Reader) (string, error) {
	numChars, err := r.ReadByte()
	if err != nil {
		return "", err
	}
	if numChars == 0 {
		return "", nil
	}
	raw := make([]byte, int(numChars)*2)
	if _, err := io.ReadFull(r, raw); err != nil {
		return "", err
	}
	s, _ := DecodeUTF16LE(raw)
	return s, nil
}

// ReadUint16Array reads a standard ISO-15740 PTP uint32-count-prefixed uint16 slice from r.
func ReadUint16Array(r *bytes.Reader) ([]uint16, error) {
	var count uint32
	if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
		return nil, err
	}
	if count > 65535 {
		return nil, fmt.Errorf("ptp uint16 array too large: %d", count)
	}
	out := make([]uint16, count)
	if err := binary.Read(r, binary.LittleEndian, &out); err != nil {
		return nil, err
	}
	return out, nil
}
