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
		var u *unix.Xucred
		if u, got = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED); got == nil {
			uid = u.Uid
		}
	})
	if err == nil {
		err = got
	}
	return uid, err
}
