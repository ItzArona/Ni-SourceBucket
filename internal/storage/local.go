package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"ni-sourcebucket/internal/domain"
)

// Open every directory relative to an already-open boundary. This rejects
// symlinks even in ancestors and avoids MkdirAll following a newly inserted link.
func (m *Manager) localRoot(create bool) (*os.Root, error) {
	if m.rootErr != nil {
		return nil, m.rootErr
	}
	volume := filepath.VolumeName(m.root)
	base := volume + string(filepath.Separator)
	if m.root == filepath.Clean(base) {
		return nil, errors.New("local storage root cannot be a filesystem root")
	}
	relative, err := filepath.Rel(base, m.root)
	if err != nil || relative == "." || strings.HasPrefix(relative, "..") {
		return nil, errors.New("invalid local storage root")
	}
	r, err := os.OpenRoot(base)
	if err != nil {
		return nil, errors.New("cannot open local storage boundary")
	}
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		info, statErr := r.Lstat(part)
		if os.IsNotExist(statErr) && create {
			if err = r.Mkdir(part, 0700); err != nil && !os.IsExist(err) {
				r.Close()
				return nil, errors.New("cannot create local storage directory")
			}
			info, statErr = r.Lstat(part)
		}
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			r.Close()
			return nil, errors.New("local storage directories must exist and must not be symlinks")
		}
		next, openErr := r.OpenRoot(part)
		if openErr != nil {
			r.Close()
			return nil, errors.New("cannot open local storage directory")
		}
		opened, openedErr := next.Stat(".")
		r.Close()
		if openedErr != nil || !os.SameFile(info, opened) {
			next.Close()
			return nil, errors.New("local storage directory changed while opening")
		}
		r = next
	}
	if err = secureLocalRoot(r); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

func (m *Manager) putLocal(ctx context.Context, key string, source io.Reader, size int64) (domain.StoredObject, error) {
	r, err := m.localRoot(true)
	if err != nil {
		return domain.StoredObject{}, err
	}
	defer r.Close()
	// Exclusive claims serialize identical UUIDs across Manager instances without
	// holding a global mutex for a potentially large copy. A stale crash claim
	// fails closed; generated UUIDs make reuse unnecessary.
	claimName := ".claim-" + key
	claim, err := r.OpenFile(claimName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return domain.StoredObject{}, errors.New("local object key is already being written or cannot be reserved")
	}
	defer func() {
		claim.Close()
		r.Remove(claimName)
	}()
	if err = secureLocalFile(r, claim, claimName); err != nil {
		return domain.StoredObject{}, errors.New("cannot secure local object reservation")
	}
	if _, err = r.Lstat(key); !os.IsNotExist(err) {
		return domain.StoredObject{}, errors.New("local object key already exists or cannot be inspected")
	}
	tempKey, err := newUUID()
	if err != nil {
		return domain.StoredObject{}, err
	}
	tempName := ".tmp-" + tempKey
	f, err := r.OpenFile(tempName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return domain.StoredObject{}, errors.New("cannot create local temporary object")
	}
	committed := false
	defer func() {
		f.Close()
		if !committed {
			r.Remove(tempName)
		}
	}()
	if err = secureLocalFile(r, f, tempName); err != nil {
		return domain.StoredObject{}, errors.New("cannot secure local temporary object")
	}
	n, err := io.CopyBuffer(f, io.LimitReader(contextReader{ctx: ctx, r: source}, size+1), make([]byte, 64*1024))
	if err != nil {
		if ctx.Err() != nil {
			return domain.StoredObject{}, ctx.Err()
		}
		return domain.StoredObject{}, errors.New("cannot write local object")
	}
	if n != size {
		return domain.StoredObject{}, errors.New("storage source changed while copying")
	}
	if err = f.Sync(); err != nil {
		return domain.StoredObject{}, errors.New("cannot synchronize local object")
	}
	if err = f.Close(); err != nil {
		return domain.StoredObject{}, errors.New("cannot close local object")
	}
	if err = ctx.Err(); err != nil {
		return domain.StoredObject{}, err
	}
	if _, err = r.Lstat(key); !os.IsNotExist(err) {
		return domain.StoredObject{}, errors.New("local object key appeared during storage")
	}
	if err = renameLocal(r, tempName, key); err != nil {
		return domain.StoredObject{}, errors.New("cannot atomically commit local object")
	}
	committed = true
	return domain.StoredObject{Backend: "local", Key: key, Path: key, Size: n}, nil
}

func (m *Manager) openLocal(ctx context.Context, o domain.StoredObject) (io.ReadCloser, int64, error) {
	r, err := m.localRoot(false)
	if err != nil {
		return nil, 0, err
	}
	defer r.Close()
	before, err := r.Lstat(o.Key)
	if err != nil || !before.Mode().IsRegular() {
		return nil, 0, errors.New("local object is missing or is not a regular file")
	}
	f, err := r.Open(o.Key)
	if err != nil {
		return nil, 0, errors.New("cannot open local object")
	}
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		f.Close()
		return nil, 0, errors.New("local object changed while opening")
	}
	if err = ctx.Err(); err != nil {
		f.Close()
		return nil, 0, err
	}
	return &localReadCloser{ctx: ctx, file: f}, after.Size(), nil
}

type localReadCloser struct {
	ctx  context.Context
	file *os.File
}

func (r *localReadCloser) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.file.Read(p)
	if err != nil && err != io.EOF {
		return n, errors.New("cannot read local object")
	}
	return n, err
}

func (r *localReadCloser) Seek(offset int64, whence int) (int64, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	position, err := r.file.Seek(offset, whence)
	if err != nil {
		return 0, errors.New("cannot seek local object")
	}
	return position, nil
}

func (r *localReadCloser) Close() error {
	if err := r.file.Close(); err != nil {
		return errors.New("cannot close local object")
	}
	return nil
}

func (m *Manager) deleteLocal(ctx context.Context, o domain.StoredObject) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r, err := m.localRoot(false)
	if err != nil {
		return err
	}
	defer r.Close()
	info, err := r.Lstat(o.Key)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("local object is missing or is not a regular file")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = r.Remove(o.Key); err != nil {
		return errors.New("cannot delete local object")
	}
	return nil
}
