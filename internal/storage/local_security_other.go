//go:build !windows

package storage

import (
	"errors"
	"os"
)

func secureLocalRoot(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return errors.New("cannot open local storage directory for permission protection")
	}
	defer dir.Close()
	if err = dir.Chmod(0700); err != nil {
		return errors.New("cannot secure local storage directory permissions")
	}
	return nil
}

func secureLocalFile(root *os.Root, file *os.File, name string) error {
	return file.Chmod(0600)
}
