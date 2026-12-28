package mdns

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
)

func buildQuery(txID uint16, name string, qtype, qcls uint16) []byte {
	pkt := make([]byte, 12)
	binary.BigEndian.PutUint16(pkt[0:2], txID)
	binary.BigEndian.PutUint16(pkt[2:4], 0x0000)
	binary.BigEndian.PutUint16(pkt[4:6], 1)
	pkt = append(pkt, encodeDNSName(name)...)
	var tail [4]byte
	binary.BigEndian.PutUint16(tail[0:2], qtype)
	binary.BigEndian.PutUint16(tail[2:4], qcls)
	pkt = append(pkt, tail[:]...)
	return pkt
}

func TestMDNS_ARecordAndQUFlag(t *testing.T) {
	r := NewResponder("slimkvm", 8080)
	ip := net.IPv4(192, 0, 2, 10)

	// 1. Standard QM multicast A query (case-insensitive)
	q1 := buildQuery(0, "SlimKVM.local.", dnsTypeA, dnsClassIN)
	resp1, unicast1 := r.HandleMDNSQuery(q1, ip, false)
	if len(resp1) == 0 {
		t.Fatalf("expected mDNS A response, got empty")
	}
	if unicast1 {
		t.Fatalf("expected multicast response for QM query")
	}
	if anCount := binary.BigEndian.Uint16(resp1[6:8]); anCount != 1 {
		t.Fatalf("expected ANCOUNT=1, got %d", anCount)
	}
	if !bytes.Contains(resp1, []byte{192, 0, 2, 10}) {
		t.Fatalf("response missing target IPv4 192.0.2.10")
	}

	// 2. QU unicast-requested A query (QCLASS = 0x8001, sent by Windows/macOS on first lookup)
	q2 := buildQuery(0x1234, "slimkvm.local.", dnsTypeA, dnsClassIN|0x8000)
	resp2, unicast2 := r.HandleMDNSQuery(q2, ip, false)
	if len(resp2) == 0 || !unicast2 {
		t.Fatalf("expected unicast mDNS response for QU query")
	}
	if gotTx := binary.BigEndian.Uint16(resp2[0:2]); gotTx != 0x1234 {
		t.Fatalf("expected echoed TxID 0x1234, got 0x%x", gotTx)
	}
}

func TestMDNS_AAAANegativeNSEC(t *testing.T) {
	r := NewResponder("slimkvm", 8080)
	ip := net.IPv4(10, 0, 0, 42)

	q := buildQuery(0, "slimkvm.local.", dnsTypeAAAA, dnsClassIN)
	resp, _ := r.HandleMDNSQuery(q, ip, false)
	if len(resp) == 0 {
		t.Fatalf("expected RFC 6762 NSEC negative response for AAAA query")
	}
	if anCount := binary.BigEndian.Uint16(resp[6:8]); anCount != 1 {
		t.Fatalf("expected ANCOUNT=1 (NSEC), got %d", anCount)
	}
	// Verify NSEC Type Bit Map [0x00, 0x04, 0x40, 0x00, 0x00, 0x00] is present in Answer section
	if !bytes.Contains(resp, []byte{0x00, 0x04, 0x40, 0x00, 0x00, 0x00}) {
		t.Fatalf("expected 4-byte NSEC bitmap [00 04 40 00 00 00] in response, got %x", resp)
	}
}

func TestMDNS_DNSSDHttpService(t *testing.T) {
	r := NewResponder("slimkvm", 8080)
	ip := net.IPv4(192, 168, 1, 88)

	q := buildQuery(0, "_http._tcp.local.", dnsTypePTR, dnsClassIN)
	resp, _ := r.HandleMDNSQuery(q, ip, false)
	if len(resp) == 0 {
		t.Fatalf("expected DNS-SD PTR response")
	}
	if anCount := binary.BigEndian.Uint16(resp[6:8]); anCount != 1 {
		t.Fatalf("expected ANCOUNT=1, got %d", anCount)
	}
	if arCount := binary.BigEndian.Uint16(resp[10:12]); arCount != 3 {
		t.Fatalf("expected ARCOUNT=3 (SRV+TXT+A), got %d", arCount)
	}
}

func TestLLMNR_BareHostname(t *testing.T) {
	r := NewResponder("slimkvm", 8080)
	ip := net.IPv4(192, 168, 1, 88)

	qA := buildQuery(0xBEEF, "slimkvm.", dnsTypeA, dnsClassIN)
	respA := r.HandleLLMNRQuery(qA, ip)
	if len(respA) == 0 {
		t.Fatalf("expected LLMNR A response")
	}
	if anCount := binary.BigEndian.Uint16(respA[6:8]); anCount != 1 {
		t.Fatalf("expected ANCOUNT=1, got %d", anCount)
	}

	qAAAA := buildQuery(0xCAFE, "slimkvm.", dnsTypeAAAA, dnsClassIN)
	respAAAA := r.HandleLLMNRQuery(qAAAA, ip)
	if len(respAAAA) == 0 || binary.BigEndian.Uint16(respAAAA[6:8]) != 0 {
		t.Fatalf("expected empty NOERROR LLMNR response for AAAA")
	}
}
