package root

import (
	"net"

	"golang.org/x/sys/unix"
)

func peer(c net.Conn) (uid uint32, err error) {
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return 0, err
	}
	var got error
	err = raw.Control(func(fd uintptr) {
		var u *unix.Ucred
		if u, got = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED); got == nil {
			uid = u.Uid
		}
	})
	if err == nil {
		err = got
	}
	return uid, err
}
