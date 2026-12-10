package ptpip

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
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

// MDNSDiscoverer discovers PTP/IP cameras passively via mDNS (_ptp._tcp.local.)
// without opening premature TCP connections to port 15740 (which can trigger Err 11 on Canon bodies).
type MDNSDiscoverer struct{}

// Discover queries mDNS (_ptp._tcp.local.) without touching TCP port 15740.
func (MDNSDiscoverer) Discover(ctx context.Context) ([]CameraEndpoint, error) {
	if runtime.GOOS == "darwin" {
		if eps, err := discoverDarwinDNSSD(ctx); err == nil && len(eps) > 0 {
			return eps, nil
		}
	}
	return discoverPureGoMDNS(ctx)
}

func discoverPureGoMDNS(ctx context.Context) ([]CameraEndpoint, error) {
	ifaces := activeMulticastInterfaces()
	mcastAddr := &net.UDPAddr{IP: net.ParseIP("224.0.0.251"), Port: 5353}
	query := buildMDNSQuery(ptpMDNSService)

	deadline := time.Now().Add(2200 * time.Millisecond)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}

	var mu sync.Mutex
	seen := make(map[string]CameraEndpoint)
	var wg sync.WaitGroup

	startListener := func(c *net.UDPConn) {
		_ = c.SetReadDeadline(deadline)
		wg.Add(1)
		go func() {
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
		}()
	}

	// Listen on multicast 224.0.0.251:5353 so standard mDNS multicast replies are received.
	for i := range ifaces {
		iface := ifaces[i]
		if mc, err := net.ListenMulticastUDP("udp4", &iface, mcastAddr); err == nil {
			startListener(mc)
		}
	}

	// Send PTR query on each active IPv4 address.
	for _, localIP := range activeIPv4Addresses() {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: localIP, Port: 0})
		if err != nil {
			continue
		}
		_, _ = conn.WriteToUDP(query, mcastAddr)
		startListener(conn)
	}

	wg.Wait()

	out := make([]CameraEndpoint, 0, len(seen))
	for _, ep := range seen {
		out = append(out, ep)
	}
	return out, nil
}

// discoverDarwinDNSSD uses macOS's built-in dns-sd mDNSResponder to resolve _ptp._tcp.local.
// without sending raw TCP SYN packets to port 15740.
func discoverDarwinDNSSD(ctx context.Context) ([]CameraEndpoint, error) {
	browseCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(browseCtx, "dns-sd", "-B", "_ptp._tcp", "local.")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	instances := make(map[string]bool)
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.Contains(line, "_ptp._tcp.") && strings.Contains(line, "Add") {
			fields := strings.Fields(line)
			if len(fields) >= 7 {
				instances[fields[len(fields)-1]] = true
			}
		}
	}
	_ = cmd.Wait()

	var endpoints []CameraEndpoint
	seen := make(map[string]bool)
	for inst := range instances {
		ep, ok := lookupDarwinInstance(ctx, inst)
		if !ok {
			continue
		}
		key := fmt.Sprintf("%s:%d", ep.IP, ep.Port)
		if !seen[key] {
			seen[key] = true
			endpoints = append(endpoints, ep)
		}
	}
	return endpoints, nil
}

var darwinReachableRe = regexp.MustCompile(`can be reached at ([^:\s]+):(\d+)`)

func lookupDarwinInstance(ctx context.Context, instance string) (CameraEndpoint, bool) {
	lookupCtx, cancel := context.WithTimeout(ctx, 1000*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(lookupCtx, "dns-sd", "-L", instance, "_ptp._tcp", "local.")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return CameraEndpoint{}, false
	}
	if err := cmd.Start(); err != nil {
		return CameraEndpoint{}, false
	}

	var host string
	port := DefaultPort
	name := instance

	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := scanner.Text()
		if m := darwinReachableRe.FindStringSubmatch(line); len(m) == 3 {
			host = m[1]
			if p, err := strconv.Atoi(m[2]); err == nil && p > 0 {
				port = p
			}
		}
		if idx := strings.Index(line, "mn.canon.com="); idx >= 0 {
			rest := line[idx+len("mn.canon.com="):]
			if end := strings.Index(rest, " tid.canon.com="); end >= 0 {
				rest = rest[:end]
			}
			name = strings.ReplaceAll(strings.TrimSpace(rest), `\ `, " ")
			cancel()
			break
		}
	}
	_ = cmd.Wait()

	if host == "" {
		return CameraEndpoint{}, false
	}

	ip := resolveDarwinIPv4(ctx, host)
	if ip == "" {
		return CameraEndpoint{}, false
	}
	return CameraEndpoint{IP: ip, Port: port, Name: name}, true
}

func resolveDarwinIPv4(ctx context.Context, host string) string {
	resCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()

	// Try standard Go resolver first (uses mDNSResponder on macOS)
	if addrs, err := (&net.Resolver{}).LookupIP(resCtx, "ip4", host); err == nil {
		for _, a := range addrs {
			if v4 := a.To4(); v4 != nil {
				return v4.String()
			}
		}
	}

	// Fallback to dns-sd -G v4
	cmd := exec.CommandContext(resCtx, "dns-sd", "-G", "v4", host)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return ""
	}
	if err := cmd.Start(); err != nil {
		return ""
	}
	var found string
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		for _, f := range fields {
			if ip := net.ParseIP(f); ip != nil && ip.To4() != nil && !ip.IsLoopback() {
				found = ip.To4().String()
				cancel()
				break
			}
		}
		if found != "" {
			break
		}
	}
	_ = cmd.Wait()
	return found
}

func activeMulticastInterfaces() []net.Interface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.Interface
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		out = append(out, iface)
	}
	return out
}

func activeIPv4Addresses() []net.IP {
	var ips []net.IP
	for _, iface := range activeMulticastInterfaces() {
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
