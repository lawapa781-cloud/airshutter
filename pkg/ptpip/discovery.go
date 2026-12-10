package ptpip

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const ptpMDNSService = "_ptp._tcp.local."

// CameraEndpoint represents a discovered or manually configured PTP/IP camera endpoint.
type CameraEndpoint struct {
	IP   string `json:"ip"`
	Port int    `json:"port"`
	Name string `json:"name"`
}

// Discoverer defines the interface for automatic camera discovery.
type Discoverer interface {
	Discover(ctx context.Context) ([]CameraEndpoint, error)
}

// MDNSDiscoverer discovers PTP/IP cameras on the local network via mDNS (_ptp._tcp.local.).
type MDNSDiscoverer struct{}

// Discover sends an mDNS PTR query (with QU unicast-response bit) across all active IPv4 interfaces.
func (MDNSDiscoverer) Discover(ctx context.Context) ([]CameraEndpoint, error) {
	localIPs := activeIPv4Addresses()
	if len(localIPs) == 0 {
		localIPs = []net.IP{net.IPv4zero}
	}

	mcastAddr := &net.UDPAddr{IP: net.ParseIP("224.0.0.251"), Port: 5353}
	query := buildMDNSQuery(ptpMDNSService)

	deadline := time.Now().Add(2500 * time.Millisecond)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}

	var mu sync.Mutex
	seen := make(map[string]CameraEndpoint)
	var wg sync.WaitGroup

	for _, localIP := range localIPs {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: localIP, Port: 0})
		if err != nil {
			continue
		}
		if _, err := conn.WriteToUDP(query, mcastAddr); err != nil {
			_ = conn.Close()
			continue
		}
		_ = conn.SetReadDeadline(deadline)

		wg.Add(1)
		go func(c *net.UDPConn) {
			defer wg.Done()
			defer c.Close()
			buf := make([]byte, 4096)
			for {
				if ctx.Err() != nil {
					return
				}
				n, _, err := c.ReadFromUDP(buf)
				if err != nil {
					return
				}
				eps := parseMDNSResponse(buf[:n])
				mu.Lock()
				for _, ep := range eps {
					key := fmt.Sprintf("%s:%d", ep.IP, ep.Port)
					if existing, ok := seen[key]; !ok || (existing.Name == "" && ep.Name != "") {
						seen[key] = ep
					}
				}
				mu.Unlock()
			}
		}(conn)
	}

	wg.Wait()

	// Fast parallel TCP :15740 probe on local /24 subnets as a rock-solid fallback
	// when routers or cameras do not forward mDNS multicast replies to ephemeral ports.
	var tcpWg sync.WaitGroup
	for _, localIP := range localIPs {
		for _, targetIP := range subnetHosts24(localIP) {
			if ctx.Err() != nil {
				break
			}
			tcpWg.Add(1)
			go func(ip string) {
				defer tcpWg.Done()
				addr := net.JoinHostPort(ip, fmt.Sprintf("%d", DefaultPort))
				d := net.Dialer{Timeout: 600 * time.Millisecond}
				c, err := d.DialContext(ctx, "tcp", addr)
				if err != nil {
					return
				}
				_ = c.Close()
				key := fmt.Sprintf("%s:%d", ip, DefaultPort)
				mu.Lock()
				if _, exists := seen[key]; !exists {
					seen[key] = CameraEndpoint{
						IP:   ip,
						Port: DefaultPort,
						Name: "PTP/IP Camera",
					}
				}
				mu.Unlock()
			}(targetIP)
		}
	}
	tcpWg.Wait()

	out := make([]CameraEndpoint, 0, len(seen))
	for _, ep := range seen {
		out = append(out, ep)
	}
	return out, nil
}

func subnetHosts24(localIP net.IP) []string {
	v4 := localIP.To4()
	if v4 == nil {
		return nil
	}
	self := v4.String()
	hosts := make([]string, 0, 253)
	for last := 1; last <= 254; last++ {
		ip := net.IPv4(v4[0], v4[1], v4[2], byte(last)).String()
		if ip == self {
			continue
		}
		hosts = append(hosts, ip)
	}
	return hosts
}

func activeIPv4Addresses() []net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var ips []net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			if v4 := ipNet.IP.To4(); v4 != nil && !v4.IsLoopback() {
				ips = append(ips, v4)
			}
		}
	}
	return ips
}

func buildMDNSQuery(service string) []byte {
	var pkt []byte
	// Header: ID=0, Flags=0, QDCOUNT=1, ANCOUNT=0, NSCOUNT=0, ARCOUNT=0
	pkt = append(pkt, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0)
	for _, label := range strings.Split(strings.TrimSuffix(service, "."), ".") {
		pkt = append(pkt, byte(len(label)))
		pkt = append(pkt, label...)
	}
	// Root label (0), QTYPE=PTR (12), QCLASS=IN with QU unicast-response bit (0x8001)
	pkt = append(pkt, 0, 0, 12, 0x80, 0x01)
	return pkt
}

func parseMDNSResponse(msg []byte) []CameraEndpoint {
	if len(msg) < 12 {
		return nil
	}
	qdCount := int(binary.BigEndian.Uint16(msg[4:6]))
	anCount := int(binary.BigEndian.Uint16(msg[6:8]))
	nsCount := int(binary.BigEndian.Uint16(msg[8:10]))
	arCount := int(binary.BigEndian.Uint16(msg[10:12]))

	offset := 12
	for i := 0; i < qdCount; i++ {
		_, next, ok := readDNSName(msg, offset)
		if !ok || next+4 > len(msg) {
			return nil
		}
		offset = next + 4
	}

	type srvInfo struct {
		target string
		port   int
	}
	aRecords := make(map[string]string)
	srvRecords := make(map[string]srvInfo)
	txtNames := make(map[string]string)
	var ptrTargets []string

	totalRR := anCount + nsCount + arCount
	for i := 0; i < totalRR; i++ {
		name, next, ok := readDNSName(msg, offset)
		if !ok || next+10 > len(msg) {
			break
		}
		rrType := binary.BigEndian.Uint16(msg[next : next+2])
		rdLen := int(binary.BigEndian.Uint16(msg[next+8 : next+10]))
		rdataStart := next + 10
		rdataEnd := rdataStart + rdLen
		if rdataEnd > len(msg) {
			break
		}

		switch rrType {
		case 1: // A record
			if rdLen == 4 {
				ip := net.IPv4(msg[rdataStart], msg[rdataStart+1], msg[rdataStart+2], msg[rdataStart+3]).String()
				aRecords[strings.ToLower(name)] = ip
			}
		case 12: // PTR
			if target, _, ok := readDNSName(msg, rdataStart); ok && strings.Contains(strings.ToLower(name), "_ptp._tcp") {
				ptrTargets = append(ptrTargets, target)
			}
		case 16: // TXT
			for _, kv := range parseTXTRecords(msg[rdataStart:rdataEnd]) {
				if strings.HasPrefix(kv, "mn.canon.com=") {
					txtNames[strings.ToLower(name)] = strings.TrimPrefix(kv, "mn.canon.com=")
				} else if strings.HasPrefix(kv, "nicname.canon.com=") && txtNames[strings.ToLower(name)] == "" {
					txtNames[strings.ToLower(name)] = strings.TrimPrefix(kv, "nicname.canon.com=")
				}
			}
		case 33: // SRV
			if rdLen >= 6 {
				port := int(binary.BigEndian.Uint16(msg[rdataStart+4 : rdataStart+6]))
				if target, _, ok := readDNSName(msg, rdataStart+6); ok {
					srvRecords[strings.ToLower(name)] = srvInfo{target: target, port: port}
				}
			}
		}
		offset = rdataEnd
	}

	var endpoints []CameraEndpoint
	for _, instance := range ptrTargets {
		key := strings.ToLower(instance)
		srv, hasSRV := srvRecords[key]
		if !hasSRV {
			continue
		}
		ip, hasIP := aRecords[strings.ToLower(srv.target)]
		if !hasIP {
			continue
		}
		port := srv.port
		if port == 0 {
			port = DefaultPort
		}
		displayName := txtNames[key]
		if displayName == "" {
			displayName = strings.TrimSuffix(instance, "."+ptpMDNSService)
		}
		endpoints = append(endpoints, CameraEndpoint{
			IP:   ip,
			Port: port,
			Name: displayName,
		})
	}
	return endpoints
}

func parseTXTRecords(rdata []byte) []string {
	var out []string
	i := 0
	for i < len(rdata) {
		l := int(rdata[i])
		i++
		if l == 0 || i+l > len(rdata) {
			break
		}
		out = append(out, string(rdata[i:i+l]))
		i += l
	}
	return out
}

func readDNSName(msg []byte, offset int) (string, int, bool) {
	var labels []string
	cur := offset
	jumped := false
	endOffset := 0

	for steps := 0; steps < 64 && cur < len(msg); steps++ {
		length := int(msg[cur])
		if length == 0 {
			if !jumped {
				endOffset = cur + 1
			}
			return strings.Join(labels, "."), endOffset, true
		}
		if length&0xC0 == 0xC0 {
			if cur+1 >= len(msg) {
				return "", 0, false
			}
			ptr := int(binary.BigEndian.Uint16(msg[cur:cur+2]) & 0x3FFF)
			if !jumped {
				endOffset = cur + 2
				jumped = true
			}
			cur = ptr
			continue
		}
		cur++
		if cur+length > len(msg) {
			return "", 0, false
		}
		labels = append(labels, string(msg[cur:cur+length]))
		cur += length
	}
	return "", 0, false
}
