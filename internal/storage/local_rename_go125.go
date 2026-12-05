//go:build go1.25

package storage

import "os"

func renameLocal(root *os.Root, from, to string) error {
	return root.Rename(from, to)
}
