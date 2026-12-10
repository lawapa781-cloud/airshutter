package ptpip

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"
)

// encodePTPString encodes a Go string into ISO-15740 length-prefixed UTF-16LE for mock DeviceInfo payloads.
func encodePTPString(s string) []byte {
	if s == "" {
		return []byte{0}
	}
	utf16Bytes := EncodeUTF16LE(s)
	numChars := byte(len(utf16Bytes) / 2)
	out := make([]byte, 1+len(utf16Bytes))
	out[0] = numChars
	copy(out[1:], utf16Bytes)
	return out
}

func buildMockDeviceInfoDataset() []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(100))         // StandardVersion
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0x0000000B))  // VendorExtensionID (Canon)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(100))         // VendorExtensionVer
	buf.Write(encodePTPString("Canon Inc."))                         // VendorExtensionDesc
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))           // FunctionalMode

	writeU16Arr := func(vals []uint16) {
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(vals)))
		_ = binary.Write(&buf, binary.LittleEndian, vals)
	}
	writeU16Arr([]uint16{OpGetDeviceInfo, OpOpenSession, OpCloseSession, 0x9052, 0x9053}) // OperationsSupported
	writeU16Arr([]uint16{0x4001, 0x4002})                                                   // EventsSupported
	writeU16Arr([]uint16{0xD402})                                                           // DevicePropsSupported
	writeU16Arr([]uint16{0x3801})                                                           // CaptureFormats
	writeU16Arr([]uint16{0x3801, 0xB101})                                                   // ImageFormats

	buf.Write(encodePTPString("Canon Inc."))
	buf.Write(encodePTPString("Canon EOS 77D"))
	buf.Write(encodePTPString("3-1.0.2"))
	buf.Write(encodePTPString("0123456789AB"))
	return buf.Bytes()
}

func TestPacketEncodingLittleEndian(t *testing.T) {
	startPkt := BuildStartData(0x00000005, 8)
	raw := startPkt.Marshal()
	if len(raw) != 20 {
		t.Fatalf("Start_Data_Packet must be 20 bytes, got %d", len(raw))
	}
	if binary.LittleEndian.Uint32(raw[0:4]) != 20 {
		t.Fatalf("unexpected length field: %d", binary.LittleEndian.Uint32(raw[0:4]))
	}
	if binary.LittleEndian.Uint32(raw[4:8]) != PacketStartData {
		t.Fatalf("unexpected type field: 0x%08x", binary.LittleEndian.Uint32(raw[4:8]))
	}
	if binary.LittleEndian.Uint32(raw[8:12]) != 5 {
		t.Fatalf("unexpected txID: %d", binary.LittleEndian.Uint32(raw[8:12]))
	}
	if binary.LittleEndian.Uint64(raw[12:20]) != 8 {
		t.Fatalf("unexpected totalLen: %d", binary.LittleEndian.Uint64(raw[12:20]))
	}
	t.Logf("Start_Data_Packet hex: %s", FormatHexPacket("TEST", startPkt))
}

func TestHandshakeAndGetDeviceInfoMock(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	const expectedConnNum uint32 = 0x12345678
	mockDeviceInfo := buildMockDeviceInfoDataset()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		// 1. Accept Command Channel
		cmdConn, err := ln.Accept()
		if err != nil {
			return
		}
		defer cmdConn.Close()

		pkt, err := ReadPacket(cmdConn)
		if err != nil || pkt.Type != PacketInitCommandRequest {
			t.Errorf("expected InitCommandRequest, got %v (err=%v)", pkt.Type, err)
			return
		}

		// Build InitCommandAck
		var ackPayload bytes.Buffer
		_ = binary.Write(&ackPayload, binary.LittleEndian, expectedConnNum)
		ackPayload.Write(make([]byte, 16)) // CameraGUID
		ackPayload.Write(EncodeUTF16LE("Canon EOS 77D"))
		_ = binary.Write(&ackPayload, binary.LittleEndian, DefaultProtocolVersion)
		_, _ = cmdConn.Write(Packet{Type: PacketInitCommandAck, Payload: ackPayload.Bytes()}.Marshal())

		// 2. Accept Event Channel
		evtConn, err := ln.Accept()
		if err != nil {
			return
		}
		defer evtConn.Close()

		evtPkt, err := ReadPacket(evtConn)
		if err != nil || evtPkt.Type != PacketInitEventRequest {
			t.Errorf("expected InitEventRequest, got %v (err=%v)", evtPkt.Type, err)
			return
		}
		if len(evtPkt.Payload) != 4 || binary.LittleEndian.Uint32(evtPkt.Payload) != expectedConnNum {
			t.Errorf("InitEventRequest connection number mismatch")
			return
		}
		_, _ = evtConn.Write(Packet{Type: PacketInitEventAck}.Marshal())

		// 3. Command Loop
		for {
			reqPkt, err := ReadPacket(cmdConn)
			if err != nil {
				return
			}
			if reqPkt.Type != PacketCmdRequest || len(reqPkt.Payload) < 10 {
				t.Errorf("expected CmdRequest, got type=0x%08x", reqPkt.Type)
				return
			}
			dataPhase := binary.LittleEndian.Uint32(reqPkt.Payload[0:4])
			opcode := binary.LittleEndian.Uint16(reqPkt.Payload[4:6])
			txID := binary.LittleEndian.Uint32(reqPkt.Payload[6:10])

			switch opcode {
			case OpOpenSession, OpCloseSession:
				var resp bytes.Buffer
				_ = binary.Write(&resp, binary.LittleEndian, RespOK)
				_ = binary.Write(&resp, binary.LittleEndian, txID)
				_, _ = cmdConn.Write(Packet{Type: PacketCmdResponse, Payload: resp.Bytes()}.Marshal())

			case OpGetDeviceInfo:
				_, _ = cmdConn.Write(BuildStartData(txID, uint64(len(mockDeviceInfo))).Marshal())
				mid := len(mockDeviceInfo) / 2
				_, _ = cmdConn.Write(BuildDataPacket(txID, mockDeviceInfo[:mid]).Marshal())
				_, _ = cmdConn.Write(BuildEndData(txID, mockDeviceInfo[mid:]).Marshal())

				var resp bytes.Buffer
				_ = binary.Write(&resp, binary.LittleEndian, RespOK)
				_ = binary.Write(&resp, binary.LittleEndian, txID)
				_, _ = cmdConn.Write(Packet{Type: PacketCmdResponse, Payload: resp.Bytes()}.Marshal())

			case 0x9052:
				if dataPhase != DataPhaseOut {
					t.Errorf("0x9052 must use DataPhaseOut (2), got %d", dataPhase)
					return
				}
				startPkt, err := ReadPacket(cmdConn)
				if err != nil || startPkt.Type != PacketStartData {
					t.Errorf("expected StartData for 0x9052, got %v (err=%v)", startPkt.Type, err)
					return
				}
				endPkt, err := ReadPacket(cmdConn)
				if err != nil || endPkt.Type != PacketEndData {
					t.Errorf("expected EndData for 0x9052, got %v (err=%v)", endPkt.Type, err)
					return
				}
				var resp bytes.Buffer
				_ = binary.Write(&resp, binary.LittleEndian, RespOK)
				_ = binary.Write(&resp, binary.LittleEndian, txID)
				_, _ = cmdConn.Write(Packet{Type: PacketCmdResponse, Payload: resp.Bytes()}.Marshal())
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	client := NewClient(Config{
		IP:      host,
		Port:    port,
		Timeout: 2 * time.Second,
		HexLogger: func(dir string, pkt Packet) {
			t.Log(FormatHexPacket(dir, pkt))
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := client.Connect(ctx); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer client.Close()

	if err := client.OpenSession(1); err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}

	info, err := client.GetDeviceInfo()
	if err != nil {
		t.Fatalf("GetDeviceInfo failed: %v", err)
	}

	if info.Model != "Canon EOS 77D" {
		t.Fatalf("unexpected model: %q", info.Model)
	}
	if !info.SupportsOperation(0x9052) || !info.SupportsOperation(0x9053) {
		t.Fatalf("expected 0x9052 and 0x9053 in OperationsSupported")
	}

	// Verify Data-Out framing works cleanly
	code, _, err := client.SendOperation(0x9052, []byte("MonOpen\x00"))
	if err != nil || code != RespOK {
		t.Fatalf("Data-Out mock failed: code=0x%04x err=%v", code, err)
	}

	if err := client.CloseSession(); err != nil {
		t.Fatalf("CloseSession failed: %v", err)
	}

	_ = client.Close()
	wg.Wait()
}
