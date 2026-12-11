package metrics

import (
	"net"
	"testing"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

func TestMatchEchoReply(t *testing.T) {
	dst := net.ParseIP("1.1.1.1")
	peer := &net.IPAddr{IP: dst}
	msg := func(typ ipv4.ICMPType, id, seq int) []byte {
		b, err := (&icmp.Message{Type: typ, Body: &icmp.Echo{ID: id, Seq: seq}}).Marshal(nil)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	tests := []struct {
		name string
		msg  []byte
		peer net.Addr
		want bool
	}{
		{"correct reply", msg(ipv4.ICMPTypeEchoReply, 7, 9), peer, true},
		{"wrong id", msg(ipv4.ICMPTypeEchoReply, 8, 9), peer, false},
		{"wrong seq", msg(ipv4.ICMPTypeEchoReply, 7, 10), peer, false},
		{"wrong peer", msg(ipv4.ICMPTypeEchoReply, 7, 9), &net.IPAddr{IP: net.ParseIP("8.8.8.8")}, false},
		{"non-IP peer", msg(ipv4.ICMPTypeEchoReply, 7, 9), &net.UDPAddr{IP: dst}, false},
		{"echo request", msg(ipv4.ICMPTypeEcho, 7, 9), peer, false},
		{"garbage", []byte{1, 2, 3}, peer, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := matchEchoReply(tt.msg, tt.peer, dst, 7, 9); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
