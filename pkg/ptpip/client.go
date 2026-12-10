package ptpip

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultClientGUID is a stable 16-byte GUID so Canon cameras do not re-prompt pairing on every run.
var DefaultClientGUID = [16]byte{
	0x41, 0x69, 0x72, 0x53, 0x68, 0x75, 0x74, 0x74,
	0x65, 0x72, 0x2d, 0x76, 0x30, 0x2e, 0x31, 0x00,
}

// Config configures a PTP/IP Client.
type Config struct {
	IP           string
	Port         int
	FriendlyName string
	GUID         [16]byte
	Timeout      time.Duration
	HexLogger    func(direction string, pkt Packet)
}

// Client manages the PTP/IP Command and Event TCP connections to a camera.
type Client struct {
	cfg     Config
	cmdConn net.Conn
	evtConn net.Conn
	mu      sync.Mutex
	txID    uint32
	ack     InitCommandAck
}

// NewClient creates a new PTP/IP client with sensible defaults.
func NewClient(cfg Config) *Client {
	if cfg.Port == 0 {
		cfg.Port = DefaultPort
	}
	if cfg.FriendlyName == "" {
		cfg.FriendlyName = "AirShutter"
	}
	if cfg.GUID == ([16]byte{}) {
		cfg.GUID = DefaultClientGUID
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	return &Client{cfg: cfg}
}

// Connect establishes the Command and Event TCP channels and completes the PTP/IP handshake.
func (c *Client) Connect(ctx context.Context) error {
	addr := net.JoinHostPort(c.cfg.IP, fmt.Sprintf("%d", c.cfg.Port))
	dialer := net.Dialer{Timeout: c.cfg.Timeout}

	cmdConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("connect command channel (%s): %w", addr, err)
	}
	c.cmdConn = cmdConn

	// 1. Init Command Request -> Init Command Ack
	initCmd := BuildInitCommandRequest(c.cfg.GUID, c.cfg.FriendlyName, DefaultProtocolVersion)
	if err := c.writePacket(c.cmdConn, initCmd); err != nil {
		_ = c.Close()
		return fmt.Errorf("send Init_Command_Request: %w", err)
	}

	ackPkt, err := c.readPacket(c.cmdConn)
	if err != nil {
		_ = c.Close()
		return fmt.Errorf("read Init_Command_Ack: %w", err)
	}
	if ackPkt.Type == PacketInitFail {
		_ = c.Close()
		return fmt.Errorf("camera rejected Init_Command_Request (Init_Fail): %s", hex.EncodeToString(ackPkt.Payload))
	}
	if ackPkt.Type != PacketInitCommandAck {
		_ = c.Close()
		return fmt.Errorf("expected Init_Command_Ack (0x02), got 0x%08x", ackPkt.Type)
	}
	ack, err := ParseInitCommandAck(ackPkt.Payload)
	if err != nil {
		_ = c.Close()
		return fmt.Errorf("parse Init_Command_Ack: %w", err)
	}
	c.ack = ack

	// 2. Dial Event channel -> Init Event Request -> Init Event Ack
	evtConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		_ = c.Close()
		return fmt.Errorf("connect event channel (%s): %w", addr, err)
	}
	c.evtConn = evtConn

	initEvt := BuildInitEventRequest(ack.ConnectionNumber)
	if err := c.writePacket(c.evtConn, initEvt); err != nil {
		_ = c.Close()
		return fmt.Errorf("send Init_Event_Request: %w", err)
	}

	evtAckPkt, err := c.readPacket(c.evtConn)
	if err != nil {
		_ = c.Close()
		return fmt.Errorf("read Init_Event_Ack: %w", err)
	}
	if evtAckPkt.Type == PacketInitFail {
		_ = c.Close()
		return fmt.Errorf("camera rejected Init_Event_Request (Init_Fail): %s", hex.EncodeToString(evtAckPkt.Payload))
	}
	if evtAckPkt.Type != PacketInitEventAck {
		_ = c.Close()
		return fmt.Errorf("expected Init_Event_Ack (0x04), got 0x%08x", evtAckPkt.Type)
	}

	return nil
}

// CameraHandshakeInfo returns the InitCommandAck received during Connect.
func (c *Client) CameraHandshakeInfo() InitCommandAck {
	return c.ack
}

// Close closes both Event and Command TCP connections.
func (c *Client) Close() error {
	var firstErr error
	if c.evtConn != nil {
		if err := c.evtConn.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		c.evtConn = nil
	}
	if c.cmdConn != nil {
		if err := c.cmdConn.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		c.cmdConn = nil
	}
	return firstErr
}

// SendOperation executes a PTP operation over the Command/Data channel.
// If dataOut is non-empty, it sends a Data-Out phase (Start_Data + Data/End_Data).
// Any Data-In phase returned by the camera is collected and returned.
func (c *Client) SendOperation(opcode uint16, dataOut []byte, params ...uint32) (uint16, []byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.cmdConn == nil {
		return 0, nil, fmt.Errorf("ptpip client is not connected")
	}

	txID := atomic.AddUint32(&c.txID, 1)
	dataPhase := DataPhaseNoneOrIn
	if len(dataOut) > 0 {
		dataPhase = DataPhaseOut
	}

	req := BuildCmdRequest(dataPhase, opcode, txID, params...)
	if err := c.writePacket(c.cmdConn, req); err != nil {
		return 0, nil, fmt.Errorf("send Cmd_Request (0x%04x): %w", opcode, err)
	}

	if len(dataOut) > 0 {
		if err := c.sendDataOut(txID, dataOut); err != nil {
			return 0, nil, fmt.Errorf("send Data-Out (0x%04x): %w", opcode, err)
		}
	}

	return c.readOperationResponse(txID, opcode)
}

func (c *Client) sendDataOut(txID uint32, data []byte) error {
	startPkt := BuildStartData(txID, uint64(len(data)))
	if err := c.writePacket(c.cmdConn, startPkt); err != nil {
		return err
	}

	const maxChunk = 64 * 1024
	offset := 0
	for len(data)-offset > maxChunk {
		pkt := BuildDataPacket(txID, data[offset:offset+maxChunk])
		if err := c.writePacket(c.cmdConn, pkt); err != nil {
			return err
		}
		offset += maxChunk
	}

	endPkt := BuildEndData(txID, data[offset:])
	return c.writePacket(c.cmdConn, endPkt)
}

func (c *Client) readOperationResponse(txID uint32, opcode uint16) (uint16, []byte, error) {
	var dataBuf []byte

	for {
		pkt, err := c.readPacket(c.cmdConn)
		if err != nil {
			return 0, nil, fmt.Errorf("read response (0x%04x): %w", opcode, err)
		}

		switch pkt.Type {
		case PacketStartData:
			rxTxID, totalLen, err := ParseStartData(pkt.Payload)
			if err != nil {
				return 0, nil, err
			}
			if rxTxID != txID {
				return 0, nil, fmt.Errorf("mismatched Start_Data txID: got %d, want %d", rxTxID, txID)
			}
			if totalLen > 0 && totalLen < MaxPacketSize {
				dataBuf = make([]byte, 0, totalLen)
			}
		case PacketData, PacketEndData:
			rxTxID, chunk, err := ParseDataPayload(pkt.Payload)
			if err != nil {
				return 0, nil, err
			}
			if rxTxID != txID {
				return 0, nil, fmt.Errorf("mismatched Data txID: got %d, want %d", rxTxID, txID)
			}
			dataBuf = append(dataBuf, chunk...)
		case PacketPing:
			_ = c.writePacket(c.cmdConn, Packet{Type: PacketPong})
		case PacketCmdResponse:
			resp, err := ParseCmdResponse(pkt.Payload)
			if err != nil {
				return 0, nil, err
			}
			if resp.TransactionID != txID {
				return 0, nil, fmt.Errorf("mismatched Cmd_Response txID: got %d, want %d", resp.TransactionID, txID)
			}
			return resp.ResponseCode, dataBuf, nil
		default:
			return 0, nil, fmt.Errorf("unexpected packet type 0x%08x during operation 0x%04x", pkt.Type, opcode)
		}
	}
}

func (c *Client) writePacket(conn net.Conn, pkt Packet) error {
	if err := conn.SetWriteDeadline(time.Now().Add(c.cfg.Timeout)); err != nil {
		return err
	}
	if c.cfg.HexLogger != nil {
		c.cfg.HexLogger("TX", pkt)
	}
	_, err := conn.Write(pkt.Marshal())
	return err
}

func (c *Client) readPacket(conn net.Conn) (Packet, error) {
	if err := conn.SetReadDeadline(time.Now().Add(c.cfg.Timeout)); err != nil {
		return Packet{}, err
	}
	pkt, err := ReadPacket(conn)
	if err != nil {
		return Packet{}, err
	}
	if c.cfg.HexLogger != nil {
		c.cfg.HexLogger("RX", pkt)
	}
	return pkt, nil
}

// FormatHexPacket formats a PTP/IP packet as a readable hex line for debugging.
func FormatHexPacket(dir string, pkt Packet) string {
	raw := pkt.Marshal()
	var b strings.Builder
	for i, v := range raw {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%02x", v)
	}
	return fmt.Sprintf("[%s] type=0x%08x len=%d bytes=%s", dir, pkt.Type, len(raw), b.String())
}

// FormatResponseCode returns a human-readable description for common PTP response codes.
func FormatResponseCode(code uint16) string {
	switch code {
	case RespOK:
		return "OK (0x2001)"
	case RespGeneralError:
		return "GeneralError (0x2002)"
	case RespSessionNotOpen:
		return "SessionNotOpen (0x2003)"
	case RespInvalidTransactionID:
		return "InvalidTransactionID (0x2004)"
	case RespOperationNotSupported:
		return "OperationNotSupported (0x2005)"
	case RespParameterNotSupported:
		return "ParameterNotSupported (0x2006)"
	case RespDeviceBusy:
		return "DeviceBusy (0x2019)"
	case RespSessionAlreadyOpen:
		return "SessionAlreadyOpen (0x201E)"
	default:
		return fmt.Sprintf("0x%04x", code)
	}
}

// ensure binary import is used if needed
var _ = binary.LittleEndian
