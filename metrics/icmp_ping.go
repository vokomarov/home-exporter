package metrics

import (
	"fmt"
	"net"
	"os"
	"sync/atomic"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

const (
	// ProtocolICMP see in https://godoc.org/golang.org/x/net/internal/iana,
	ProtocolICMP = 1
)

// ListenAddr Default to listen on all IPv4 interfaces
var ListenAddr = "0.0.0.0"

var icmpSeq uint32

// ICMPPing sends one echo request and waits for the matching reply.
// Raw ICMP sockets see every reply on the host, so replies are matched by peer, ID and Seq.
func ICMPPing(addr string, timeout time.Duration) (*net.IPAddr, time.Duration, error) {
	c, err := icmp.ListenPacket("ip4:icmp", ListenAddr)
	if err != nil {
		return nil, 0, err
	}
	defer c.Close()

	dst, err := net.ResolveIPAddr("ip4", addr)
	if err != nil {
		return nil, 0, err
	}

	id := os.Getpid() & 0xffff
	seq := int(atomic.AddUint32(&icmpSeq, 1) & 0xffff)

	m := icmp.Message{
		Type: ipv4.ICMPTypeEcho, Code: 0,
		Body: &icmp.Echo{ID: id, Seq: seq, Data: []byte("home-exporter")},
	}
	b, err := m.Marshal(nil)
	if err != nil {
		return dst, 0, err
	}

	start := time.Now()
	n, err := c.WriteTo(b, dst)
	if err != nil {
		return dst, 0, err
	} else if n != len(b) {
		return dst, 0, fmt.Errorf("got %v; want %v", n, len(b))
	}

	if err = c.SetReadDeadline(start.Add(timeout)); err != nil {
		return dst, 0, err
	}

	reply := make([]byte, 1500)
	for {
		n, peer, err := c.ReadFrom(reply)
		if err != nil {
			return dst, 0, err
		}

		if !matchEchoReply(reply[:n], peer, dst.IP, id, seq) {
			continue
		}

		return dst, time.Since(start), nil
	}
}

// matchEchoReply reports whether msg is the echo reply from dst for our id and seq.
func matchEchoReply(msg []byte, peer net.Addr, dst net.IP, id, seq int) bool {
	rm, err := icmp.ParseMessage(ProtocolICMP, msg)
	if err != nil || rm.Type != ipv4.ICMPTypeEchoReply {
		return false
	}

	echo, ok := rm.Body.(*icmp.Echo)
	if !ok || echo.ID != id || echo.Seq != seq {
		return false
	}

	p, ok := peer.(*net.IPAddr)

	return ok && p.IP.Equal(dst)
}
