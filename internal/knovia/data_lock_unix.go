//go:build unix

package knovia

import (
	"os"

	"golang.org/x/sys/unix"
)

func tryDataLock(file *os.File) error {
	return unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}
