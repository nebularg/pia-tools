package pia

import (
	"errors"
	"net"
	"syscall"
	"testing"
)

func TestNewDialer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	for _, tc := range []struct {
		intf string
		want error
	}{
		{"", nil},
		{"lo", nil},
		{"nonexistent0", syscall.ENODEV},
	} {
		t.Run("interface="+tc.intf, func(t *testing.T) {
			conn, err := newDialer(tc.intf).Dial("tcp", l.Addr().String())
			if !errors.Is(err, tc.want) {
				t.Fatalf("got error %v, want %v", err, tc.want)
			}
			if err != nil {
				return
			}
			defer conn.Close()

			raw, err := conn.(*net.TCPConn).SyscallConn()
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			if tc.intf != "" {
				ifi, err := net.InterfaceByName(tc.intf)
				if err != nil {
					t.Fatal(err)
				}
				want = ifi.Index
			}
			const SO_BINDTOIFINDEX = 62
			var got int
			var serr error
			if err := raw.Control(func(fd uintptr) {
				got, serr = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, SO_BINDTOIFINDEX)
			}); err != nil {
				t.Fatal(err)
			}
			if serr != nil {
				t.Fatal(serr)
			}
			if got != want {
				t.Errorf("bound to interface index %d, want %d", got, want)
			}
		})
	}
}
