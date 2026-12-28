//go:build unix

package cli

import (
	"os"

	"golang.org/x/sys/unix"
)

func tryInstallLock(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }
