//go:build go1.24 && !go1.25 && !linux && !windows

package storage

import (
	"errors"
	"os"
)

func renameLocal(root *os.Root, from, to string) error {
	return errors.New("safe local atomic rename requires Go 1.25 on this platform")
}
