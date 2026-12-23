package mdns

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"mdns-gateway/internal/sites"
)

const (
	multicastAddr = "224.0.0.251:5353"
	multicastPort = 5353
	recordTTL     = 120
	// legacyTTL 遵循 RFC 6762 §6.7：传统查询方不跟踪组播更新，缓存时间须不超过 10 秒。
	legacyTTL = 10

	typeA    = 1
	typeAAAA = 28
	typeNSEC = 47
	typeANY  = 255
	classIN  = 1
	classANY = 255
	// topBit 在问题中表示希望单播应答（QU），在记录中表示独占记录（cache-flush）。
	topBit = 0x8000
)

type Service struct {
	ip        net.IP
	iface     *net.Interface
	timeout   time.Duration
	mu        sync.RWMutex
	domains   map[string]bool
	conflicts map[string]bool
	waiters   map[string][]chan bool
	conn      *net.UDPConn
}

func New(ipString string, timeout time.Duration) (*Service, error) {
	ip := net.ParseIP(ipString).To4()
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var selected *net.Interface
	for i := range interfaces {
		if interfaces[i].Flags&net.FlagUp == 0 || interfaces[i].Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := interfaces[i].Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil {
				continue
			}
			if ip == nil || n.IP.Equal(ip) {
				ip = n.IP.To4()
				selected = &interfaces[i]
				break
			}
		}
		if selected != nil {
			break
		}
	}
	if selected == nil {
		return nil, errors.New("no matching gateway IPv4 interface")
	}
	slog.Info("mdns interface selected", "interface", selected.Name, "ipv4", ip.String())
	return &Service{ip: ip, iface: selected, timeout: timeout, domains: map[string]bool{}, conflicts: map[string]bool{}, waiters: map[string][]chan bool{}}, nil
}

func (s *Service) Start(ctx context.Context) error {
	addr, _ := net.ResolveUDPAddr("udp4", multicastAddr)
	conn, err := net.ListenMulticastUDP("udp4", s.iface, addr)
	if err != nil {
		return err
	}
	s.conn = conn
	go func() { defer func() { _ = recover() }(); <-ctx.Done(); _ = conn.Close() }()
	go func() { defer func() { _ = recover() }(); s.serve(ctx, conn) }()
	go func() { defer func() { _ = recover() }(); s.monitor(ctx) }()
	return nil
}
func (s *Service) Stop() error {
	if s.conn != nil {
		return s.conn.Close()
	}
	return nil
}
func (s *Service) Status() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.conflicts) > 0 {
		return "CONFLICT"
	}
	if s.conn == nil {
		return "STOPPED"
	}
	return "OK"
}
func (s *Service) Conflicts() map[string]bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]bool{}
	for k, v := range s.conflicts {
		out[k] = v
	}
	return out
}

func (s *Service) Replace(ctx context.Context, state []sites.Site) error {
	next := map[string]bool{}
	for _, v := range state {
		if v.Enabled {
			next[v.Domain] = true
		}
	}
	s.mu.Lock()
	previous := s.domains
	s.domains = next
	for domain := range s.conflicts {
		if !next[domain] {
			delete(s.conflicts, domain)
		}
	}
	s.mu.Unlock()
	if s.conn != nil {
		dst, _ := net.ResolveUDPAddr("udp4", multicastAddr)
		for domain := range previous {
			if !next[domain] {
				_, _ = s.conn.WriteToUDP(responseTTL(domain, s.ip, 0), dst)
				slog.Info("mdns unregister", "domain", domain)
			}
		}
		for domain := range next {
			if !previous[domain] {
				_, _ = s.conn.WriteToUDP(responseTTL(domain, s.ip, 120), dst)
				slog.Info("mdns register", "domain", domain)
			}
		}
	}
	slog.Info("mdns records replaced", "count", len(next))
	return nil
}

// Probe 查询 A 记录并排除本机地址；无响应仅表示当前未发现冲突。
func (s *Service) Probe(ctx context.Context, domain string) (bool, error) {
	dst, _ := net.ResolveUDPAddr("udp4", multicastAddr)
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: s.ip})
	if err != nil {
		return false, err
	}
	defer conn.Close()
	ch := make(chan bool, 1)
	s.mu.Lock()
	s.waiters[domain] = append(s.waiters[domain], ch)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		list := s.waiters[domain]
		for i, entry := range list {
			if entry == ch {
				s.waiters[domain] = append(list[:i], list[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
	}()
	query := question(domain)
	if _, err := conn.WriteToUDP(query, dst); err != nil {
		return false, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(s.timeout))
	go func() {
		defer func() { _ = recover() }()
		buffer := make([]byte, 1500)
		for {
			n, _, err := conn.ReadFromUDP(buffer)
			if err != nil {
				return
			}
			for _, a := range answers(buffer[:n]) {
				if a.name == domain && !a.ip.Equal(s.ip) {
					select {
					case ch <- true:
					default:
					}
					return
				}
			}
		}
	}()
	timer := time.NewTimer(s.timeout)
	defer timer.Stop()
	select {
	case <-ch:
		slog.Warn("mdns conflict discovered", "domain", domain)
		return true, nil
	case <-timer.C:
		return false, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (s *Service) monitor(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.mu.RLock()
			domains := make([]string, 0, len(s.domains))
			for d := range s.domains {
				domains = append(domains, d)
			}
			s.mu.RUnlock()
			for _, d := range domains {
				conflict, err := s.Probe(ctx, d)
				if err != nil {
					continue
				}
				s.mu.Lock()
				wasConflict := s.conflicts[d]
				if conflict {
					s.conflicts[d] = true
				} else {
					delete(s.conflicts, d)
				}
				s.mu.Unlock()
				if wasConflict && !conflict && s.conn != nil {
					dst, _ := net.ResolveUDPAddr("udp4", multicastAddr)
					_, _ = s.conn.WriteToUDP(responseTTL(d, s.ip, 120), dst)
					slog.Info("mdns conflict cleared", "domain", d)
				}
			}
		}
	}
}

func (s *Service) serve(ctx context.Context, conn *net.UDPConn) {
	buf := make([]byte, 1500)
	dst, _ := net.ResolveUDPAddr("udp4", multicastAddr)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if ctx.Err() != nil {
			return
		}
		s.respond(conn, buf[:n], src, dst)
		// for _, q := range questions(buf[:n]) {
		// 	s.mu.RLock()
		// 	active := s.domains[q] && !s.conflicts[q]
		// 	s.mu.RUnlock()
		// 	if active {
		// 		_, _ = conn.WriteToUDP(response(q, s.ip), dst)
		// 	}
		// }
		for _, a := range answers(buf[:n]) {
			s.mu.Lock()
			newConflict := false
			if !a.ip.Equal(s.ip) {
				for _, ch := range s.waiters[a.name] {
					select {
					case ch <- true:
					default:
					}
				}
			}
			if s.domains[a.name] && !a.ip.Equal(s.ip) {
				newConflict = !s.conflicts[a.name]
				s.conflicts[a.name] = true
			}
			s.mu.Unlock()
			if newConflict {
				_, _ = conn.WriteToUDP(responseTTL(a.name, s.ip, 0), dst)
				slog.Warn("mdns runtime conflict", "domain", a.name, "remote_ip", a.ip.String())
			}
		}
	}
}

// respond 按查询来源选择应答方式。源端口不是 5353 的查询方（如 Android 系统解析器）不监听组播组，
// 只能收到发往其源端口的单播应答；完整 mDNS 客户端仍使用组播，QU 查询额外收到一份单播。
func (s *Service) respond(conn *net.UDPConn, packet []byte, src, group *net.UDPAddr) {
	// 应答报文也可能携带问题段，不能当作查询处理。
	if len(packet) < 12 || packet[2]&0x80 != 0 {
		return
	}
	var active []query
	unicast := false
	s.mu.RLock()
	for _, q := range questions(packet) {
		if s.domains[q.name] && !s.conflicts[q.name] {
			active = append(active, q)
			unicast = unicast || q.class&topBit != 0
		}
	}
	s.mu.RUnlock()
	if len(active) == 0 {
		return
	}
	if src.Port != multicastPort {
		_, _ = conn.WriteToUDP(legacyResponse(binary.BigEndian.Uint16(packet), active, s.ip), src)
		return
	}
	payload := multicastResponse(active, s.ip)
	if unicast {
		_, _ = conn.WriteToUDP(payload, src)
	}
	_, _ = conn.WriteToUDP(payload, group)
}

func encodeName(domain string) []byte {
	var out []byte
	for _, p := range strings.Split(domain, ".") {
		out = append(out, byte(len(p)))
		out = append(out, p...)
	}
	return append(out, 0)
}
func question(domain string) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b[4:], 1)
	b = append(b, encodeName(domain)...)
	return append(b, 0, 1, 0, 1)
}
func response(domain string, ip net.IP) []byte { return responseTTL(domain, ip, recordTTL) }
func responseTTL(domain string, ip net.IP, ttl uint32) []byte {
	b := responseHeader(0, 0, 1, 0)
	return append(b, addressRecord(domain, ip, classIN|topBit, ttl)...)
}

// multicastResponse 对 A 查询返回地址；对 AAAA 查询以 NSEC 声明该名称仅有 A 记录，避免客户端等待超时。
func multicastResponse(queries []query, ip net.IP) []byte {
	var records []byte
	for _, q := range queries {
		if q.typ == typeAAAA {
			records = append(records, nsecRecord(q.name, classIN|topBit, recordTTL)...)
		} else {
			records = append(records, addressRecord(q.name, ip, classIN|topBit, recordTTL)...)
		}
	}
	return append(responseHeader(0, 0, len(queries), 0), records...)
}

// legacyResponse 生成传统 DNS 形式的应答：回显查询 ID 与问题，且不设置 cache-flush 位。
// 传统解析器以空 Answer 段判断无数据，因此 NSEC 放在 Authority 段。
func legacyResponse(id uint16, queries []query, ip net.IP) []byte {
	var echoed, answers, authority []byte
	answerCount, authorityCount := 0, 0
	for _, q := range queries {
		echoed = append(echoed, encodeName(q.name)...)
		echoed = binary.BigEndian.AppendUint16(echoed, q.typ)
		echoed = binary.BigEndian.AppendUint16(echoed, q.class&^topBit)
		if q.typ == typeAAAA {
			authority = append(authority, nsecRecord(q.name, classIN, legacyTTL)...)
			authorityCount++
		} else {
			answers = append(answers, addressRecord(q.name, ip, classIN, legacyTTL)...)
			answerCount++
		}
	}
	b := append(responseHeader(id, len(queries), answerCount, authorityCount), echoed...)
	return append(append(b, answers...), authority...)
}

func responseHeader(id uint16, questionCount, answerCount, authorityCount int) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b, id)
	binary.BigEndian.PutUint16(b[2:], 0x8400)
	binary.BigEndian.PutUint16(b[4:], uint16(questionCount))
	binary.BigEndian.PutUint16(b[6:], uint16(answerCount))
	binary.BigEndian.PutUint16(b[8:], uint16(authorityCount))
	return b
}
func addressRecord(domain string, ip net.IP, class uint16, ttl uint32) []byte {
	return record(domain, typeA, class, ttl, ip.To4())
}

// nsecRecord 的类型位图仅包含 A（窗口 0、长度 1、位 1）。
func nsecRecord(domain string, class uint16, ttl uint32) []byte {
	return record(domain, typeNSEC, class, ttl, append(encodeName(domain), 0, 1, 0x40))
}
func record(domain string, typ, class uint16, ttl uint32, data []byte) []byte {
	b := encodeName(domain)
	b = binary.BigEndian.AppendUint16(b, typ)
	b = binary.BigEndian.AppendUint16(b, class)
	b = binary.BigEndian.AppendUint32(b, ttl)
	b = binary.BigEndian.AppendUint16(b, uint16(len(data)))
	return append(b, data...)
}

func readName(packet []byte, offset int) (string, int, bool) {
	var parts []string
	next := offset
	jumped := false
	for hops := 0; hops < 32; hops++ {
		if offset >= len(packet) {
			return "", 0, false
		}
		n := int(packet[offset])
		if n == 0 {
			if !jumped {
				next = offset + 1
			}
			return strings.Join(parts, "."), next, true
		}
		if n&0xc0 == 0xc0 {
			if offset+1 >= len(packet) {
				return "", 0, false
			}
			ptr := int(n&0x3f)<<8 | int(packet[offset+1])
			if !jumped {
				next = offset + 2
			}
			offset = ptr
			jumped = true
			continue
		}
		if n > 63 || offset+1+n > len(packet) {
			return "", 0, false
		}
		parts = append(parts, strings.ToLower(string(packet[offset+1:offset+1+n])))
		offset += 1 + n
		if !jumped {
			next = offset
		}
	}
	return "", 0, false
}

type query struct {
	name       string
	typ, class uint16
}

// questions 只返回网关能够答复的地址类问题；class 保留 QU 位供应答方式判断。
func questions(packet []byte) []query {
	if len(packet) < 12 {
		return nil
	}
	count := int(binary.BigEndian.Uint16(packet[4:]))
	offset := 12
	var out []query
	for i := 0; i < count && i < 100; i++ {
		name, next, ok := readName(packet, offset)
		if !ok || next+4 > len(packet) {
			return out
		}
		q := query{name, binary.BigEndian.Uint16(packet[next:]), binary.BigEndian.Uint16(packet[next+2:])}
		class := q.class &^ topBit
		if (q.typ == typeA || q.typ == typeAAAA || q.typ == typeANY) && (class == classIN || class == classANY) {
			out = append(out, q)
		}
		offset = next + 4
	}
	return out
}

type answer struct {
	name string
	ip   net.IP
}

func answers(packet []byte) []answer {
	if len(packet) < 12 {
		return nil
	}
	offset := 12
	qn := int(binary.BigEndian.Uint16(packet[4:]))
	an := int(binary.BigEndian.Uint16(packet[6:]))
	var out []answer
	for i := 0; i < qn && i < 100; i++ {
		_, next, ok := readName(packet, offset)
		if !ok || next+4 > len(packet) {
			return out
		}
		offset = next + 4
	}
	for i := 0; i < an && i < 100; i++ {
		name, next, ok := readName(packet, offset)
		if !ok || next+10 > len(packet) {
			return out
		}
		typ := binary.BigEndian.Uint16(packet[next:])
		length := int(binary.BigEndian.Uint16(packet[next+8:]))
		offset = next + 10 + length
		if offset > len(packet) {
			return out
		}
		if typ == 1 && length == 4 {
			out = append(out, answer{name, net.IP(packet[next+10 : offset]).To4()})
		}
	}
	return out
}
