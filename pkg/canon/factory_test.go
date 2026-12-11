package canon

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"airshutter/pkg/ptpip"
)

func TestFactoryCommandWhitelistBlocksWrites(t *testing.T) {
	forbidden := []string{
		"MonWrite",
		"FA_SetProperty",
		"FA_SetCalendar",
		"FA_Reset",
		"monopen",
		"MonOpen ",
		"MonOpen\x00",
		"",
		"UnknownCmd",
	}

	for _, cmd := range forbidden {
		_, err := BuildFactoryPayload(cmd)
		if !errors.Is(err, ErrForbiddenFactoryCommand) {
			t.Fatalf("expected ErrForbiddenFactoryCommand for %q, got %v", cmd, err)
		}
	}

	// Whitelisted commands with invalid args
	if _, err := BuildFactoryPayload(CmdMonOpen, 1); err == nil {
		t.Fatalf("expected error when passing args to MonOpen")
	}
	if _, err := BuildFactoryPayload(CmdMonClose, 1); err == nil {
		t.Fatalf("expected error when passing args to MonClose")
	}
}

func TestBuildFactoryPayloadFormat(t *testing.T) {
	openPayload, err := BuildFactoryPayload(CmdMonOpen)
	if err != nil {
		t.Fatalf("BuildFactoryPayload(MonOpen) failed: %v", err)
	}
	// "MonOpen\x00" (8B) + argc (4B) + 24B trailer = 36 bytes
	if len(openPayload) != 36 {
		t.Fatalf("unexpected MonOpen length: got %d, want 36", len(openPayload))
	}

	payload, err := BuildFactoryPayload(CmdMonReadAndGetData, factoryArgTypeInt, AddrShutterCount, DefaultReadLen)
	if err != nil {
		t.Fatalf("BuildFactoryPayload failed: %v", err)
	}
	// "MonReadAndGetData\x00" (18B) + argc (4B) + 3 * 20B + 4B trailer = 86 bytes
	if len(payload) != 86 {
		t.Fatalf("unexpected payload length: got %d, want 86", len(payload))
	}
	if !bytes.HasPrefix(payload, []byte("MonReadAndGetData\x00")) {
		t.Fatalf("missing NUL-terminated command prefix")
	}
	argc := binary.LittleEndian.Uint32(payload[18:22])
	if argc != 3 {
		t.Fatalf("unexpected argc: got %d, want 3", argc)
	}
	// Check second argument record (AddrShutterCount = 0x1001)
	rec2 := payload[22+20 : 22+40]
	if binary.LittleEndian.Uint32(rec2[0:4]) != 2 || binary.LittleEndian.Uint32(rec2[4:8]) != 0x1001 {
		t.Fatalf("unexpected second argument record: %x", rec2)
	}
}

func TestDecodeCounterBytes(t *testing.T) {
	// Test cases from Canon DIGIC 6/7 empirical traces:
	// 26354 = 0x66F2
	c1, err := DecodeCounterBytes([]byte{0x00, 0x66, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xf2, 0x00})
	if err != nil || c1 != 26354 {
		t.Fatalf("got %d (err=%v), want 26354", c1, err)
	}
	// 26374 = 0x6706 (carry overflow to offset 9)
	c2, err := DecodeCounterBytes([]byte{0x00, 0x67, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x06})
	if err != nil || c2 != 26374 {
		t.Fatalf("got %d (err=%v), want 26374", c2, err)
	}
	// > 65,535 high-count body: 80,000 = 0x013880
	c3, err := DecodeCounterBytes([]byte{0x01, 0x38, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80, 0x00})
	if err != nil || c3 != 80000 {
		t.Fatalf("got %d (err=%v), want 80000", c3, err)
	}
	// > 150,000 high-count body: 150,000 = 0x0249F0
	c4, err := DecodeCounterBytes([]byte{0x02, 0x49, 0xf0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
	if err != nil || c4 != 150000 {
		t.Fatalf("got %d (err=%v), want 150000", c4, err)
	}
}

func TestReadCountersMockLifecycle(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var receivedCmds []string
	var mu sync.Mutex

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		cmdConn, err := ln.Accept()
		if err != nil {
			return
		}
		defer cmdConn.Close()

		// Init Command
		_, _ = ptpip.ReadPacket(cmdConn)
		var ack bytes.Buffer
		_ = binary.Write(&ack, binary.LittleEndian, uint32(1))
		ack.Write(make([]byte, 16))
		ack.Write(ptpip.EncodeUTF16LE("Canon EOS 77D"))
		_ = binary.Write(&ack, binary.LittleEndian, ptpip.DefaultProtocolVersion)
		_, _ = cmdConn.Write(ptpip.Packet{Type: ptpip.PacketInitCommandAck, Payload: ack.Bytes()}.Marshal())

		// Init Event
		evtConn, err := ln.Accept()
		if err != nil {
			return
		}
		defer evtConn.Close()
		_, _ = ptpip.ReadPacket(evtConn)
		_, _ = evtConn.Write(ptpip.Packet{Type: ptpip.PacketInitEventAck}.Marshal())

		var lastAddr uint32
		for {
			pkt, err := ptpip.ReadPacket(cmdConn)
			if err != nil {
				return
			}
			opcode := binary.LittleEndian.Uint16(pkt.Payload[4:6])
			txID := binary.LittleEndian.Uint32(pkt.Payload[6:10])

			switch opcode {
			case OpCanonFactorySend:
				_, _ = ptpip.ReadPacket(cmdConn) // StartData
				endPkt, err := ptpip.ReadPacket(cmdConn)
				if err != nil {
					return
				}
				_, dataOut, _ := ptpip.ParseDataPayload(endPkt.Payload)
				nulIdx := bytes.IndexByte(dataOut, 0)
				cmdName := string(dataOut[:nulIdx])
				mu.Lock()
				receivedCmds = append(receivedCmds, cmdName)
				mu.Unlock()

				if cmdName == CmdMonReadAndGetData && len(dataOut) >= nulIdx+1+4+40 {
					lastAddr = binary.LittleEndian.Uint32(dataOut[nulIdx+1+4+20+4 : nulIdx+1+4+20+8])
				}

				var resp bytes.Buffer
				_ = binary.Write(&resp, binary.LittleEndian, ptpip.RespOK)
				_ = binary.Write(&resp, binary.LittleEndian, txID)
				_, _ = cmdConn.Write(ptpip.Packet{Type: ptpip.PacketCmdResponse, Payload: resp.Bytes()}.Marshal())

			case OpCanonFactoryRecv:
				reply := []byte{0x00, 0x66, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xf2, 0x00}
				if lastAddr == AddrMirrorCount {
					reply = []byte{0x00, 0x66, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xf0, 0x00}
				}
				_, _ = cmdConn.Write(ptpip.BuildStartData(txID, uint64(len(reply))).Marshal())
				_, _ = cmdConn.Write(ptpip.BuildEndData(txID, reply).Marshal())

				var resp bytes.Buffer
				_ = binary.Write(&resp, binary.LittleEndian, ptpip.RespOK)
				_ = binary.Write(&resp, binary.LittleEndian, txID)
				_, _ = cmdConn.Write(ptpip.Packet{Type: ptpip.PacketCmdResponse, Payload: resp.Bytes()}.Marshal())
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	client := ptpip.NewClient(ptpip.Config{IP: host, Port: port, Timeout: 2 * time.Second})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := client.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close()

	snap, err := ReadCounters(client)
	if err != nil {
		t.Fatalf("ReadCounters: %v", err)
	}
	if snap.ShutterCount != 26354 {
		t.Fatalf("unexpected shutter count: got %d, want 26354", snap.ShutterCount)
	}
	if !snap.HasMirror || snap.MirrorCount != 26352 {
		t.Fatalf("unexpected mirror count: got %d (has=%v), want 26352", snap.MirrorCount, snap.HasMirror)
	}

	_ = client.Close()
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(receivedCmds) != 4 || receivedCmds[0] != CmdMonOpen || receivedCmds[3] != CmdMonClose {
		t.Fatalf("expected [MonOpen MonReadAndGetData MonReadAndGetData MonClose], got %v", receivedCmds)
	}
}
