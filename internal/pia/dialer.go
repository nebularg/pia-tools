package pia

import (
	"net"
	"syscall"
)

// newDialer returns a dialer whose connections are bound to the interface intf,
// or which follow the system's routing as usual if it is empty. DNS lookups are
// not bound, since the resolver is often only reachable over loopback.
func newDialer(intf string) *net.Dialer {
	d := &net.Dialer{}
	if intf != "" {
		d.Control = func(_, _ string, c syscall.RawConn) error {
			var err error
			if cerr := c.Control(func(fd uintptr) {
				err = syscall.BindToDevice(int(fd), intf)
			}); cerr != nil {
				return cerr
			}
			return err
		}
	}
	return d
}
