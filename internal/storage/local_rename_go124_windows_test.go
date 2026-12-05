//go:build go1.24 && !go1.25 && windows

package storage

import (
	"os"
	"testing"
)

func TestWindowsGo124DirectoryRelativeRename(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, err := root.OpenFile("temporary", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("object bytes")); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if err = renameLocal(root, "temporary", testKey); err != nil {
		t.Fatalf("directory-relative rename: %v", err)
	}
	if _, err = root.Lstat("temporary"); !os.IsNotExist(err) {
		t.Fatal("temporary file still exists after rename")
	}
	object, err := root.Open(testKey)
	if err != nil {
		t.Fatal("renamed object is missing")
	}
	object.Close()
}
