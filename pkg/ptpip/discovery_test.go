package ptpip

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
)

func encodeDNSName(name string) []byte {
	var b bytes.Buffer
	for _, label := range bytes.Split(bytes.TrimSuffix([]byte(name), []byte(".")), []byte(".")) {
		b.WriteByte(byte(len(label)))
		b.Write(label)
	}
	b.WriteByte(0)
	return b.Bytes()
}

func writeRR(buf *bytes.Buffer, name string, rrType uint16, rdata []byte) {
	buf.Write(encodeDNSName(name))
	_ = binary.Write(buf, binary.BigEndian, rrType)
	_ = binary.Write(buf, binary.BigEndian, uint16(1)) // IN
	_ = binary.Write(buf, binary.BigEndian, uint32(120))
	_ = binary.Write(buf, binary.BigEndian, uint16(len(rdata)))
	buf.Write(rdata)
}

func TestParseMDNSResponse(t *testing.T) {
	var msg bytes.Buffer
	// Header: 0 questions, 4 answers
	msg.Write([]byte{0, 0, 0x84, 0, 0, 0, 0, 4, 0, 0, 0, 0})

	instance := "ICPO-WFTEOSSystemService610029._ptp._tcp.local."
	host := "CWC610029.local."

	// 1. PTR
	writeRR(&msg, "_ptp._tcp.local.", 12, encodeDNSName(instance))

	// 2. SRV
	var srv bytes.Buffer
	_ = binary.Write(&srv, binary.BigEndian, uint16(0))
	_ = binary.Write(&srv, binary.BigEndian, uint16(0))
	_ = binary.Write(&srv, binary.BigEndian, uint16(15740))
	srv.Write(encodeDNSName(host))
	writeRR(&msg, instance, 33, srv.Bytes())

	// 3. TXT
	txtEntry := "mn.canon.com=Canon EOS 77D"
	var txt bytes.Buffer
	txt.WriteByte(byte(len(txtEntry)))
	txt.WriteString(txtEntry)
	writeRR(&msg, instance, 16, txt.Bytes())

	// 4. A
	writeRR(&msg, host, 1, []byte{192, 168, 31, 7})

	eps := parseMDNSResponse(msg.Bytes())
	if len(eps) != 1 {
		t.Fatalf("expected 1 endpoint, got %d", len(eps))
	}
	if eps[0].IP != "192.168.31.7" || eps[0].Port != 15740 || eps[0].Name != "Canon EOS 77D" {
		t.Fatalf("unexpected endpoint: %+v", eps[0])
	}
}

func TestSubnetHosts24(t *testing.T) {
	hosts := subnetHosts24(net.ParseIP("192.168.31.147"))
	if len(hosts) != 253 {
		t.Fatalf("expected 253 hosts, got %d", len(hosts))
	}
	for _, h := range hosts {
		if h == "192.168.31.147" {
			t.Fatalf("self IP should be excluded")
		}
	}
}
