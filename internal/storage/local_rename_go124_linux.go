//go:build go1.24 && !go1.25 && linux

package storage

import (
	"os"
	"syscall"
)

func renameLocal(root *os.Root, from, to string) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return syscall.Renameat(int(dir.Fd()), from, int(dir.Fd()), to)
}
