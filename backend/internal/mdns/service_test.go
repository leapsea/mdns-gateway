package mdns

import (
	"encoding/binary"
	"net"
	"testing"
	"time"
)

func TestQuestionAndAnswerPacket(t *testing.T) {
	query := question("media.local")
	q := questions(query)
	if len(q) != 1 || q[0].name != "media.local" {
		t.Fatalf("questions: %v", q)
	}
	packet := response("media.local", net.ParseIP("192.0.2.10"))
	a := answers(packet)
	if len(a) != 1 || a[0].name != "media.local" || !a[0].ip.Equal(net.ParseIP("192.0.2.10")) {
		t.Fatalf("answers: %v", a)
	}
}

// exchange 用回环 socket 代替组播组，返回查询方与组播组各自收到的报文（未收到为 nil）。
func exchange(t *testing.T, s *Service, packet []byte, sourcePort int) (direct, group []byte) {
	t.Helper()
	listen := func() *net.UDPConn {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	gateway, querier, multicast := listen(), listen(), listen()
	src := querier.LocalAddr().(*net.UDPAddr)
	if sourcePort != 0 {
		src = &net.UDPAddr{IP: src.IP, Port: sourcePort}
	}
	s.respond(gateway, packet, src, multicast.LocalAddr().(*net.UDPAddr))
	read := func(conn *net.UDPConn) []byte {
		buf := make([]byte, 1500)
		_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			return nil
		}
		return buf[:n]
	}
	return read(querier), read(multicast)
}

func testService() *Service {
	return &Service{ip: net.IPv4(192, 0, 2, 10).To4(), domains: map[string]bool{"media.local": true, "clash.local": true}, conflicts: map[string]bool{"clash.local": true}}
}

func typedQuestion(domain string, typ, class uint16) []byte {
	b := question(domain)
	binary.BigEndian.PutUint16(b, 0x1234)
	binary.BigEndian.PutUint16(b[len(b)-4:], typ)
	binary.BigEndian.PutUint16(b[len(b)-2:], class)
	return b
}

// 临时端口的查询方只监听自身端口，应答须单播且符合传统 DNS 格式。
func TestLegacyQueryGetsUnicastAnswer(t *testing.T) {
	for _, class := range []uint16{classIN, classIN | topBit} {
		direct, group := exchange(t, testService(), typedQuestion("media.local", typeA, class), 0)
		if direct == nil || group != nil {
			t.Fatalf("class %#x: direct=%x group=%x", class, direct, group)
		}
		if binary.BigEndian.Uint16(direct) != 0x1234 {
			t.Fatalf("query ID not echoed: %x", direct)
		}
		q, a := questions(direct), answers(direct)
		if len(q) != 1 || q[0] != (query{"media.local", typeA, classIN}) {
			t.Fatalf("question not echoed: %v", q)
		}
		if len(a) != 1 || a[0].name != "media.local" || !a[0].ip.Equal(net.IPv4(192, 0, 2, 10)) {
			t.Fatalf("answers: %v", a)
		}
		want := addressRecord("media.local", net.IPv4(192, 0, 2, 10), classIN, legacyTTL)
		if string(direct[len(direct)-len(want):]) != string(want) {
			t.Fatalf("legacy record must use a short TTL without cache-flush: %x", direct)
		}
	}
}

// AAAA 查询须明确答复无数据：传统查询方的 Answer 段为空，完整客户端收到 NSEC。
func TestAAAAQueryGetsNegativeAnswer(t *testing.T) {
	direct, _ := exchange(t, testService(), typedQuestion("media.local", typeAAAA, classIN), 0)
	if direct == nil || binary.BigEndian.Uint16(direct[6:]) != 0 || binary.BigEndian.Uint16(direct[8:]) != 1 {
		t.Fatalf("legacy negative answer: %x", direct)
	}
	_, group := exchange(t, testService(), typedQuestion("media.local", typeAAAA, classIN), multicastPort)
	want := append(responseHeader(0, 0, 1, 0), nsecRecord("media.local", classIN|topBit, recordTTL)...)
	if string(group) != string(want) {
		t.Fatalf("multicast negative answer: %x", group)
	}
}

func TestMulticastQueryKeepsMulticastAnswer(t *testing.T) {
	_, group := exchange(t, testService(), typedQuestion("media.local", typeA, classIN), multicastPort)
	if string(group) != string(response("media.local", net.IPv4(192, 0, 2, 10))) {
		t.Fatalf("multicast answer changed: %x", group)
	}
}

// 冲突或未知域名、非地址类型及应答报文均不得触发应答。
func TestQueriesWithoutAnswerStaySilent(t *testing.T) {
	reply := typedQuestion("media.local", typeA, classIN)
	reply[2] |= 0x80
	for name, packet := range map[string][]byte{
		"conflict": typedQuestion("clash.local", typeA, classIN),
		"unknown":  typedQuestion("other.local", typeA, classIN),
		"type":     typedQuestion("media.local", 16, classIN),
		"response": reply,
		"short":    {0x12},
	} {
		if direct, group := exchange(t, testService(), packet, 0); direct != nil || group != nil {
			t.Fatalf("%s: direct=%x group=%x", name, direct, group)
		}
	}
}
