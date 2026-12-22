package api

import (
	"errors"
	"runtime"

	"golang.org/x/sys/unix"
)

// asExecutor runs fn on a thread whose filesystem uid and gid are uid and
// gid, with no supplementary groups, so the kernel decides what the executor
// could reach: permission bits along the path, ACLs and the capabilities
// root loses with its fsuid all apply. fn must not start goroutines.
func asExecutor(uid, gid int, fn func() error) error {
	if uid <= 0 || gid <= 0 {
		return errors.New("no executor ids")
	}
	ch := make(chan error, 1)
	go func() {
		// Never unlocked: the thread exits with this goroutine, so no other
		// goroutine runs with its changed credentials.
		runtime.LockOSThread()
		if err := unix.Setgroups(nil); err != nil {
			ch <- err
			return
		}
		// setfsuid reports no failure, so the ids are read back instead.
		_, _ = unix.SetfsgidRetGid(gid)
		_, _ = unix.SetfsuidRetUid(uid)
		g, _ := unix.SetfsgidRetGid(-1)
		u, _ := unix.SetfsuidRetUid(-1)
		if g != gid || u != uid {
			ch <- errors.New("could not take on the executor's ids")
			return
		}
		ch <- fn()
	}()
	return <-ch
}
