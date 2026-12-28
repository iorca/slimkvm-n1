package mdns

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/ipv4"
)

const (
	mdnsPort  = 5353
	llmnrPort = 5355

	dnsTypeA    uint16 = 1
	dnsTypePTR  uint16 = 12
	dnsTypeTXT  uint16 = 16
	dnsTypeAAAA uint16 = 28
	dnsTypeSRV  uint16 = 33
	dnsTypeNSEC uint16 = 47
	dnsTypeANY  uint16 = 255

	dnsClassIN         uint16 = 1
	dnsClassANY        uint16 = 255
	dnsClassCacheFlush uint16 = 0x8000

	defaultMDNSTTL  uint32 = 120
	defaultLLMNRTTL uint32 = 30
)

var (
	mdnsGroupIPv4  = net.IPv4(224, 0, 0, 251)
	llmnrGroupIPv4 = net.IPv4(224, 0, 0, 252)
	mdnsGroupAddr  = &net.UDPAddr{IP: mdnsGroupIPv4, Port: mdnsPort}
)

type ifaceState struct {
	iface net.Interface
	ip4   net.IP
}

// Responder answers RFC 6762 mDNS (<hostname>.local), RFC 6763 DNS-SD (_http._tcp.local),
// and RFC 4795 LLMNR (<hostname>) queries dynamically across hot-plugged / DHCP interfaces.
type Responder struct {
	hostname     string // bare label, e.g. "slimkvm"
	fqdn         string // e.g. "slimkvm.local."
	llmnrName    string // e.g. "slimkvm."
	serviceFQDN  string // "_http._tcp.local."
	instanceFQDN string // "SlimKVM._http._tcp.local."
	dnsSDFQDN    string // "_services._dns-sd._udp.local."
	httpPort     uint16

	mu     sync.RWMutex
	ifaces map[int]ifaceState // ifIndex -> active IPv4 state
}

// NormalizeHostname strips optional ".local" suffixes and whitespace; returns "" if disabled.
func NormalizeHostname(raw string) string {
	h := strings.TrimSpace(raw)
	if h == "" {
		return "slimkvm"
	}
	switch strings.ToLower(h) {
	case "off", "false", "none", "disabled", "0":
		return ""
	}
	h = strings.TrimSuffix(h, ".")
	if strings.HasSuffix(strings.ToLower(h), ".local") {
		h = h[:len(h)-len(".local")]
	}
	h = strings.TrimSpace(h)
	if idx := strings.IndexByte(h, '.'); idx > 0 {
		h = h[:idx]
	}
	if h == "" {
		return "slimkvm"
	}
	return strings.ToLower(h)
}

func parseListenPort(listenAddr string) uint16 {
	listenAddr = strings.TrimSpace(listenAddr)
	if listenAddr == "" {
		return 8080
	}
	_, portStr, err := net.SplitHostPort(listenAddr)
	if err != nil {
		portStr = strings.TrimPrefix(listenAddr, ":")
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p <= 0 || p > 65535 {
		return 8080
	}
	return uint16(p)
}

// NewResponder creates a configured mDNS/DNS-SD/LLMNR responder.
func NewResponder(hostname string, httpPort uint16) *Responder {
	h := NormalizeHostname(hostname)
	if h == "" {
		return nil
	}
	if httpPort == 0 {
		httpPort = 8080
	}
	return &Responder{
		hostname:     h,
		fqdn:         h + ".local.",
		llmnrName:    h + ".",
		serviceFQDN:  "_http._tcp.local.",
		instanceFQDN: "SlimKVM._http._tcp.local.",
		dnsSDFQDN:    "_services._dns-sd._udp.local.",
		httpPort:     httpPort,
		ifaces:       make(map[int]ifaceState),
	}
}

// Start launches the background mDNS (:5353) and LLMNR (:5355) responders until ctx is cancelled.
func Start(ctx context.Context, rawHostname, listenAddr string) error {
	r := NewResponder(rawHostname, parseListenPort(listenAddr))
	if r == nil {
		log.Printf("mDNS已在配置中禁用")
		return nil
	}
	return r.Start(ctx)
}

func (r *Responder) Start(ctx context.Context) error {
	lc := net.ListenConfig{Control: setSocketReuse}
	pc, err := lc.ListenPacket(ctx, "udp4", fmt.Sprintf("0.0.0.0:%d", mdnsPort))
	if err != nil {
		return fmt.Errorf("bind udp4 :%d: %w", mdnsPort, err)
	}
	udpConn, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return errors.New("unexpected PacketConn type")
	}

	p4 := ipv4.NewPacketConn(udpConn)
	// RFC 6762 §11 requires IP TTL = 255 on mDNS packets so resolvers accept them as link-local.
	_ = p4.SetMulticastTTL(255)
	_ = p4.SetTTL(255)
	_ = p4.SetMulticastLoopback(true)
	_ = p4.SetControlMessage(ipv4.FlagInterface|ipv4.FlagDst, true)

	// Best-effort optional LLMNR (:5355) for bare "http://slimkvm:8080" on Windows/Linux LANs
	var llmnrP4 *ipv4.PacketConn
	var llmnrRaw net.PacketConn
	if lpc, lerr := lc.ListenPacket(ctx, "udp4", fmt.Sprintf("0.0.0.0:%d", llmnrPort)); lerr == nil {
		if ludp, lok := lpc.(*net.UDPConn); lok {
			llmnrRaw = lpc
			llmnrP4 = ipv4.NewPacketConn(ludp)
			_ = llmnrP4.SetMulticastTTL(1)
			_ = llmnrP4.SetTTL(255)
			_ = llmnrP4.SetControlMessage(ipv4.FlagInterface, true)
		} else {
			_ = lpc.Close()
		}
	}

	// Initial interface scan (and periodic DHCP / hotplug rescan every 3s)
	r.refreshInterfaces(p4, llmnrP4)

	go func() {
		<-ctx.Done()
		_ = p4.Close()
		_ = udpConn.Close()
		if llmnrP4 != nil {
			_ = llmnrP4.Close()
		}
		if llmnrRaw != nil {
			_ = llmnrRaw.Close()
		}
	}()

	go func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.refreshInterfaces(p4, llmnrP4)
			}
		}
	}()

	go r.serveMDNS(ctx, udpConn, p4)
	if llmnrP4 != nil {
		go r.serveLLMNR(ctx, llmnrP4)
	}

	return nil
}

func firstIPv4(iface net.Interface) net.IP {
	addrs, err := iface.Addrs()
	if err != nil {
		return nil
	}
	var linkLocal net.IP
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		ip4 := ip.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsUnspecified() {
			continue
		}
		if ip4.IsLinkLocalUnicast() {
			if linkLocal == nil {
				linkLocal = append(net.IP(nil), ip4...)
			}
			continue
		}
		return append(net.IP(nil), ip4...)
	}
	return linkLocal
}

func (r *Responder) refreshInterfaces(p4, llmnrP4 *ipv4.PacketConn) {
	list, err := net.Interfaces()
	if err != nil {
		return
	}

	var newlyReady []ifaceState
	next := make(map[int]ifaceState)

	r.mu.RLock()
	prev := make(map[int]ifaceState, len(r.ifaces))
	for k, v := range r.ifaces {
		prev[k] = v
	}
	r.mu.RUnlock()

	for _, iface := range list {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		ip4 := firstIPv4(iface)
		if ip4 == nil {
			continue
		}
		st := ifaceState{iface: iface, ip4: ip4}
		next[iface.Index] = st

		old, existed := prev[iface.Index]
		if !existed || !old.ip4.Equal(ip4) {
			if jerr := p4.JoinGroup(&iface, &net.UDPAddr{IP: mdnsGroupIPv4}); jerr != nil {
				log.Printf("警告: mDNS加入组播组失败 (%s): %v", iface.Name, jerr)
			}
			if llmnrP4 != nil {
				_ = llmnrP4.JoinGroup(&iface, &net.UDPAddr{IP: llmnrGroupIPv4})
			}
			newlyReady = append(newlyReady, st)
		}
	}

	r.mu.Lock()
	r.ifaces = next
	r.mu.Unlock()

	for _, st := range newlyReady {
		log.Printf("mDNS局域网发现已就绪 (%s): http://%s.local:%d -> http://%s:%d",
			st.iface.Name, r.hostname, r.httpPort, st.ip4.String(), r.httpPort)
		stCopy := st
		go func() {
			r.sendAnnouncement(p4, stCopy)
			time.Sleep(1 * time.Second)
			r.sendAnnouncement(p4, stCopy)
		}()
	}
}

func (r *Responder) sendAnnouncement(p4 *ipv4.PacketConn, st ifaceState) {
	pkt := r.BuildAnnouncement(st.ip4)
	if len(pkt) == 0 {
		return
	}
	_ = p4.SetMulticastInterface(&st.iface)
	_, _ = p4.WriteTo(pkt, nil, mdnsGroupAddr)
}

func (r *Responder) pickInterface(ifIndex int, srcIP net.IP) (ifaceState, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if ifIndex > 0 {
		if st, ok := r.ifaces[ifIndex]; ok {
			return st, true
		}
	}
	if src4 := srcIP.To4(); src4 != nil {
		for _, st := range r.ifaces {
			if addrs, err := st.iface.Addrs(); err == nil {
				for _, a := range addrs {
					if ipnet, ok := a.(*net.IPNet); ok && ipnet.Contains(src4) {
						return st, true
					}
				}
			}
		}
	}
	for _, st := range r.ifaces {
		return st, true
	}
	return ifaceState{}, false
}

func (r *Responder) serveMDNS(ctx context.Context, udpConn *net.UDPConn, p4 *ipv4.PacketConn) {
	buf := make([]byte, 2048)
	for {
		n, cm, src, err := p4.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		uaddr, ok := src.(*net.UDPAddr)
		if !ok || n < 12 {
			continue
		}
		ifIdx := 0
		if cm != nil {
			ifIdx = cm.IfIndex
		}
		st, ok := r.pickInterface(ifIdx, uaddr.IP)
		if !ok {
			continue
		}

		resp, unicastOnly := r.HandleMDNSQuery(buf[:n], st.ip4, uaddr.Port != mdnsPort)
		if len(resp) == 0 {
			continue
		}

		if unicastOnly || uaddr.Port != mdnsPort {
			_, _ = udpConn.WriteToUDP(resp, uaddr)
		} else {
			// Always send a direct unicast reply to the querier (defeats Wi-Fi AP wired->WLAN multicast
			// filtering/isolation) in addition to the standard RFC 6762 multicast announcement.
			_, _ = udpConn.WriteToUDP(resp, uaddr)
			_ = p4.SetMulticastInterface(&st.iface)
			_, _ = udpConn.WriteToUDP(resp, mdnsGroupAddr)
		}
	}
}

func (r *Responder) serveLLMNR(ctx context.Context, lp4 *ipv4.PacketConn) {
	buf := make([]byte, 1024)
	for {
		n, cm, src, err := lp4.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		uaddr, ok := src.(*net.UDPAddr)
		if !ok || n < 12 {
			continue
		}
		ifIdx := 0
		if cm != nil {
			ifIdx = cm.IfIndex
		}
		st, ok := r.pickInterface(ifIdx, uaddr.IP)
		if !ok {
			continue
		}
		resp := r.HandleLLMNRQuery(buf[:n], st.ip4)
		if len(resp) > 0 {
			_, _ = lp4.WriteTo(resp, nil, uaddr)
		}
	}
}

// ---------------- DNS Wire Protocol Helpers (RFC 1035 / RFC 6762 / RFC 6763) ----------------

type dnsQuestion struct {
	name  string
	qtype uint16
	qcls  uint16
}

type dnsRR struct {
	name  string
	rtype uint16
	rcls  uint16
	ttl   uint32
	rdata []byte
}

func parseQuestions(pkt []byte) (txID uint16, flags uint16, questions []dnsQuestion, ok bool) {
	if len(pkt) < 12 {
		return 0, 0, nil, false
	}
	txID = binary.BigEndian.Uint16(pkt[0:2])
	flags = binary.BigEndian.Uint16(pkt[2:4])
	qdCount := int(binary.BigEndian.Uint16(pkt[4:6]))
	if qdCount <= 0 || qdCount > 64 {
		return txID, flags, nil, false
	}

	off := 12
	questions = make([]dnsQuestion, 0, qdCount)
	for i := 0; i < qdCount; i++ {
		name, nextOff, err := decodeDNSName(pkt, off)
		if err != nil || nextOff+4 > len(pkt) {
			return txID, flags, nil, false
		}
		qt := binary.BigEndian.Uint16(pkt[nextOff : nextOff+2])
		qc := binary.BigEndian.Uint16(pkt[nextOff+2 : nextOff+4])
		off = nextOff + 4
		questions = append(questions, dnsQuestion{name: name, qtype: qt, qcls: qc})
	}
	return txID, flags, questions, true
}

func decodeDNSName(pkt []byte, start int) (string, int, error) {
	var labels []string
	off := start
	nextOff := -1
	jumps := 0

	for {
		if off >= len(pkt) {
			return "", 0, errors.New("truncated name")
		}
		l := int(pkt[off])
		if l == 0 {
			if nextOff < 0 {
				nextOff = off + 1
			}
			break
		}
		if l&0xC0 == 0xC0 {
			if off+1 >= len(pkt) {
				return "", 0, errors.New("truncated pointer")
			}
			ptr := ((l & 0x3F) << 8) | int(pkt[off+1])
			if ptr >= len(pkt) {
				return "", 0, errors.New("bad pointer")
			}
			if nextOff < 0 {
				nextOff = off + 2
			}
			off = ptr
			jumps++
			if jumps > 16 {
				return "", 0, errors.New("pointer loop")
			}
			continue
		}
		if l&0xC0 != 0 || off+1+l > len(pkt) {
			return "", 0, errors.New("invalid label")
		}
		labels = append(labels, string(pkt[off+1:off+1+l]))
		off += 1 + l
	}

	if len(labels) == 0 {
		return ".", nextOff, nil
	}
	return strings.Join(labels, ".") + ".", nextOff, nil
}

func encodeDNSName(fqdn string) []byte {
	fqdn = strings.TrimSuffix(fqdn, ".")
	if fqdn == "" {
		return []byte{0}
	}
	parts := strings.Split(fqdn, ".")
	var out []byte
	for _, p := range parts {
		if len(p) == 0 || len(p) > 63 {
			continue
		}
		out = append(out, byte(len(p)))
		out = append(out, p...)
	}
	out = append(out, 0)
	return out
}

func buildResponsePacket(txID uint16, flags uint16, questions []dnsQuestion, answers []dnsRR, additionals []dnsRR) []byte {
	out := make([]byte, 12, 512)
	binary.BigEndian.PutUint16(out[0:2], txID)
	binary.BigEndian.PutUint16(out[2:4], flags)
	binary.BigEndian.PutUint16(out[4:6], uint16(len(questions)))
	binary.BigEndian.PutUint16(out[6:8], uint16(len(answers)))
	binary.BigEndian.PutUint16(out[8:10], 0) // NSCOUNT
	binary.BigEndian.PutUint16(out[10:12], uint16(len(additionals)))

	for _, q := range questions {
		out = append(out, encodeDNSName(q.name)...)
		var tmp [4]byte
		binary.BigEndian.PutUint16(tmp[0:2], q.qtype)
		binary.BigEndian.PutUint16(tmp[2:4], q.qcls)
		out = append(out, tmp[:]...)
	}

	appendRR := func(rr dnsRR) {
		out = append(out, encodeDNSName(rr.name)...)
		var hdr [10]byte
		binary.BigEndian.PutUint16(hdr[0:2], rr.rtype)
		binary.BigEndian.PutUint16(hdr[2:4], rr.rcls)
		binary.BigEndian.PutUint32(hdr[4:8], rr.ttl)
		binary.BigEndian.PutUint16(hdr[8:10], uint16(len(rr.rdata)))
		out = append(out, hdr[:]...)
		out = append(out, rr.rdata...)
	}

	for _, rr := range answers {
		appendRR(rr)
	}
	for _, rr := range additionals {
		appendRR(rr)
	}
	return out
}

func (r *Responder) makeARecord(ip4 net.IP, cacheFlush bool, ttl uint32) dnsRR {
	cls := dnsClassIN
	if cacheFlush {
		cls |= dnsClassCacheFlush
	}
	return dnsRR{
		name:  r.fqdn,
		rtype: dnsTypeA,
		rcls:  cls,
		ttl:   ttl,
		rdata: append([]byte(nil), ip4.To4()...),
	}
}

// makeNSECAOnlyRecord builds an RFC 6762 §6.1 negative NSEC record asserting ONLY Type A (bit 1 -> 0x40)
// exists across Window 0 types 0..31 (explicitly covering Type AAAA = 28 as 0).
func (r *Responder) makeNSECAOnlyRecord(cacheFlush bool) dnsRR {
	cls := dnsClassIN
	if cacheFlush {
		cls |= dnsClassCacheFlush
	}
	rdata := encodeDNSName(r.fqdn)
	rdata = append(rdata, 0x00, 0x04, 0x40, 0x00, 0x00, 0x00) // Window 0, length 4 (types 0..31), only Type A (1) set
	return dnsRR{
		name:  r.fqdn,
		rtype: dnsTypeNSEC,
		rcls:  cls,
		ttl:   defaultMDNSTTL,
		rdata: rdata,
	}
}

func (r *Responder) makeSRVRecord(cacheFlush bool) dnsRR {
	cls := dnsClassIN
	if cacheFlush {
		cls |= dnsClassCacheFlush
	}
	target := encodeDNSName(r.fqdn)
	rdata := make([]byte, 6+len(target))
	binary.BigEndian.PutUint16(rdata[0:2], 0) // priority
	binary.BigEndian.PutUint16(rdata[2:4], 0) // weight
	binary.BigEndian.PutUint16(rdata[4:6], r.httpPort)
	copy(rdata[6:], target)
	return dnsRR{
		name:  r.instanceFQDN,
		rtype: dnsTypeSRV,
		rcls:  cls,
		ttl:   defaultMDNSTTL,
		rdata: rdata,
	}
}

func (r *Responder) makeTXTRecord(cacheFlush bool) dnsRR {
	cls := dnsClassIN
	if cacheFlush {
		cls |= dnsClassCacheFlush
	}
	txt := "path=/"
	rdata := append([]byte{byte(len(txt))}, []byte(txt)...)
	return dnsRR{
		name:  r.instanceFQDN,
		rtype: dnsTypeTXT,
		rcls:  cls,
		ttl:   defaultMDNSTTL,
		rdata: rdata,
	}
}

func (r *Responder) makePTRRecord(owner, target string) dnsRR {
	return dnsRR{
		name:  owner,
		rtype: dnsTypePTR,
		rcls:  dnsClassIN,
		ttl:   defaultMDNSTTL,
		rdata: encodeDNSName(target),
	}
}

// BuildAnnouncement builds an unsolicited mDNS announcement packet for <hostname>.local and _http._tcp.local.
func (r *Responder) BuildAnnouncement(ip4 net.IP) []byte {
	ip4 = ip4.To4()
	if ip4 == nil {
		return nil
	}
	answers := []dnsRR{
		r.makeARecord(ip4, true, defaultMDNSTTL),
		r.makeNSECAOnlyRecord(true),
		r.makePTRRecord(r.serviceFQDN, r.instanceFQDN),
		r.makeSRVRecord(true),
		r.makeTXTRecord(true),
	}
	return buildResponsePacket(0, 0x8400, nil, answers, nil)
}

// HandleMDNSQuery parses an incoming mDNS UDP payload and returns a response packet (if matched)
// along with whether the reply should be sent unicast-only.
func (r *Responder) HandleMDNSQuery(pkt []byte, ip4 net.IP, legacyUnicast bool) (resp []byte, unicast bool) {
	ip4 = ip4.To4()
	if ip4 == nil {
		return nil, false
	}
	txID, flags, questions, ok := parseQuestions(pkt)
	if !ok {
		return nil, false
	}
	// Must be a standard query (QR == 0, Opcode == 0)
	if flags&0x8000 != 0 || (flags>>11)&0x0F != 0 {
		return nil, false
	}

	cacheFlush := !legacyUnicast
	allQU := true
	var answers []dnsRR
	var additionals []dnsRR
	addedAnsA := false
	addedAddA := false
	addedAnsNSEC := false
	needAddNSEC := false

	for _, q := range questions {
		qu := (q.qcls & 0x8000) != 0
		baseCls := q.qcls & 0x7FFF
		if baseCls != dnsClassIN && baseCls != dnsClassANY {
			continue
		}

		switch {
		case strings.EqualFold(q.name, r.fqdn):
			if !qu {
				allQU = false
			}
			if q.qtype == dnsTypeA || q.qtype == dnsTypeANY {
				if !addedAnsA {
					answers = append(answers, r.makeARecord(ip4, cacheFlush, defaultMDNSTTL))
					addedAnsA = true
				}
				if !legacyUnicast {
					needAddNSEC = true
				}
			} else {
				// RFC 6762 §6.1: Negative NSEC answer MUST be in Answer section for AAAA/missing types
				if !addedAnsNSEC {
					answers = append(answers, r.makeNSECAOnlyRecord(cacheFlush))
					addedAnsNSEC = true
				}
				if !addedAnsA && !addedAddA {
					additionals = append(additionals, r.makeARecord(ip4, cacheFlush, defaultMDNSTTL))
					addedAddA = true
				}
			}

		case strings.EqualFold(q.name, r.serviceFQDN):
			if q.qtype == dnsTypePTR || q.qtype == dnsTypeANY {
				if !qu {
					allQU = false
				}
				answers = append(answers, r.makePTRRecord(r.serviceFQDN, r.instanceFQDN))
				additionals = append(additionals,
					r.makeSRVRecord(cacheFlush),
					r.makeTXTRecord(cacheFlush),
				)
				if !addedAnsA && !addedAddA {
					additionals = append(additionals, r.makeARecord(ip4, cacheFlush, defaultMDNSTTL))
					addedAddA = true
				}
			}

		case strings.EqualFold(q.name, r.instanceFQDN):
			if !qu {
				allQU = false
			}
			if q.qtype == dnsTypeSRV || q.qtype == dnsTypeANY {
				answers = append(answers, r.makeSRVRecord(cacheFlush))
				if !addedAnsA && !addedAddA {
					additionals = append(additionals, r.makeARecord(ip4, cacheFlush, defaultMDNSTTL))
					addedAddA = true
				}
			}
			if q.qtype == dnsTypeTXT || q.qtype == dnsTypeANY {
				answers = append(answers, r.makeTXTRecord(cacheFlush))
			}

		case strings.EqualFold(q.name, r.dnsSDFQDN):
			if q.qtype == dnsTypePTR || q.qtype == dnsTypeANY {
				if !qu {
					allQU = false
				}
				answers = append(answers, r.makePTRRecord(r.dnsSDFQDN, r.serviceFQDN))
			}
		}
	}

	if needAddNSEC && !addedAnsNSEC {
		additionals = append(additionals, r.makeNSECAOnlyRecord(true))
	}

	if len(answers) == 0 {
		return nil, false
	}

	if legacyUnicast {
		// RFC 6762 §6.7: Legacy unicast responses echo the TxID and question section
		return buildResponsePacket(txID, 0x8400, questions, answers, additionals), true
	}
	if allQU {
		return buildResponsePacket(txID, 0x8400, nil, answers, additionals), true
	}
	return buildResponsePacket(0, 0x8400, nil, answers, additionals), false
}

// HandleLLMNRQuery answers RFC 4795 LLMNR queries for bare "<hostname>" (e.g. http://slimkvm:8080 on Windows).
func (r *Responder) HandleLLMNRQuery(pkt []byte, ip4 net.IP) []byte {
	ip4 = ip4.To4()
	if ip4 == nil {
		return nil
	}
	txID, flags, questions, ok := parseQuestions(pkt)
	if !ok || len(questions) != 1 {
		return nil
	}
	// Must be a query (QR == 0, Opcode == 0, Conflict C == 0)
	if flags&0x8000 != 0 || (flags>>11)&0x0F != 0 || flags&0x0400 != 0 {
		return nil
	}
	q := questions[0]
	if q.qcls != dnsClassIN && q.qcls != dnsClassANY {
		return nil
	}
	if !strings.EqualFold(q.name, r.llmnrName) {
		return nil
	}
	var answers []dnsRR
	if q.qtype == dnsTypeA || q.qtype == dnsTypeANY {
		answers = append(answers, dnsRR{
			name:  r.llmnrName,
			rtype: dnsTypeA,
			rcls:  dnsClassIN,
			ttl:   defaultLLMNRTTL,
			rdata: append([]byte(nil), ip4...),
		})
	}
	// Note: for LLMNR AAAA when IPv4-only, returning empty ANCOUNT (SOA-less NOERROR) tells Windows immediately no IPv6 exists!
	return buildResponsePacket(txID, 0x8000, questions, answers, nil)
}
