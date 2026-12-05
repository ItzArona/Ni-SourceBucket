package storage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"ni-sourcebucket/internal/domain"
)

const testKey = "123e4567-e89b-42d3-a456-426614174000"
const otherTestKey = "123e4567-e89b-42d3-a456-426614174001"

func testMasterKey() []byte { return bytes.Repeat([]byte{0x42}, 32) }

func testSource(t *testing.T, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.jar")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readObject(t *testing.T, m *Manager, o domain.StoredObject) []byte {
	t.Helper()
	body, size, err := m.Open(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	b, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(b)) != size {
		t.Fatalf("reported size %d, downloaded %d", size, len(b))
	}
	return b
}

func TestLocalRoundTrip(t *testing.T) {
	root := filepath.Join(t.TempDir(), "objects", "local")
	m := New(root, testMasterKey())
	data := []byte("\x00Minecraft mod\xff\n")
	source := testSource(t, data)
	o, err := m.Put(context.Background(), "local", testKey, "example.jar", source, "project-1", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	if o.Key != testKey || o.Path != testKey || o.Backend != "local" || o.Size != int64(len(data)) || o.Encrypted {
		t.Fatalf("unexpected object: %#v", o)
	}
	encoded, _ := json.Marshal(o)
	if bytes.Contains(encoded, []byte(root)) || filepath.IsAbs(o.Path) {
		t.Fatal("local absolute path exposed")
	}
	if !bytes.Equal(readObject(t, m, o), data) {
		t.Fatal("local roundtrip changed bytes")
	}
	info, err := os.Stat(filepath.Join(root, o.Path))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("object permissions: %o", info.Mode().Perm())
	}
	if _, err = m.Put(context.Background(), "local", testKey, "other.jar", source, "project-1", "1.1"); err == nil {
		t.Fatal("duplicate key overwrote local object")
	}
	if !bytes.Equal(readObject(t, m, o), data) {
		t.Fatal("duplicate put changed original")
	}
	if err = m.Delete(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if _, _, err = m.Open(context.Background(), o); err == nil {
		t.Fatal("deleted local object still exists")
	}
	if err = m.Delete(context.Background(), o); err == nil {
		t.Fatal("missing local delete error was swallowed")
	}
	generated, err := m.Put(context.Background(), "local", "", "example.jar", source, "project-1", "1.0")
	if err != nil || !validUUID(generated.Key) || generated.Key == testKey {
		t.Fatalf("UUID generation failed: %#v, %v", generated, err)
	}
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".tmp-") {
			t.Fatal("temporary local file leaked")
		}
	}
}

func TestLocalRejectsTraversal(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "objects"), testMasterKey())
	source := testSource(t, []byte("test"))
	for _, key := range []string{"../escape", "..\\escape", "/absolute", "C:\\outside", "not-a-uuid", strings.ToUpper(testKey)} {
		if _, err := m.Put(context.Background(), "local", key, "mod.jar", source, "p", "v"); err == nil {
			t.Errorf("accepted key %q", key)
		}
	}
	for _, filename := range []string{"../escape.jar", "..\\escape.jar", "a/b.jar", "C:escape.jar", "CON", "mod.jar ", ".", "..", "a\n.jar"} {
		if _, err := m.Put(context.Background(), "local", testKey, filename, source, "p", "v"); err == nil {
			t.Errorf("accepted filename %q", filename)
		}
	}
	for _, path := range []string{"../escape", "/etc/passwd", "C:\\outside", otherTestKey} {
		o := domain.StoredObject{Backend: "local", Key: testKey, Path: path, Size: 1}
		if _, _, err := m.Open(context.Background(), o); err == nil {
			t.Errorf("opened unsafe path %q", path)
		}
		if err := m.Delete(context.Background(), o); err == nil {
			t.Errorf("deleted unsafe path %q", path)
		}
	}
	if _, err := m.Put(context.Background(), "unrecognized", testKey, "mod.jar", source, "p", "v"); err == nil {
		t.Fatal("accepted unknown backend")
	}
}

func TestLocalRejectsSymlinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	outsideFile := filepath.Join(outside, "secret")
	if err := os.WriteFile(outsideFile, []byte("outside secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(root, testKey)); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	m := New(root, testMasterKey())
	o := domain.StoredObject{Backend: "local", Key: testKey, Path: testKey, Size: 14}
	if _, _, err := m.Open(context.Background(), o); err == nil {
		t.Fatal("opened object symlink")
	}
	if err := m.Delete(context.Background(), o); err == nil {
		t.Fatal("deleted object symlink")
	}
	if _, err := m.Put(context.Background(), "local", testKey, "mod.jar", testSource(t, []byte("new")), "p", "v"); err == nil {
		t.Fatal("replaced object symlink")
	}
	ancestor := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(outside, ancestor); err != nil {
		t.Fatal(err)
	}
	linked := New(filepath.Join(ancestor, "objects"), testMasterKey())
	if _, err := linked.Put(context.Background(), "local", otherTestKey, "mod.jar", testSource(t, []byte("new")), "p", "v"); err == nil {
		t.Fatal("accepted symlink in storage root ancestry")
	}
	b, err := os.ReadFile(outsideFile)
	if err != nil || string(b) != "outside secret" {
		t.Fatal("outside data changed")
	}
}

func TestLocalContextCancellation(t *testing.T) {
	m := New(t.TempDir(), testMasterKey())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Put(ctx, "local", testKey, "mod.jar", testSource(t, []byte("test")), "p", "v"); !errors.Is(err, context.Canceled) {
		t.Fatalf("put cancellation: %v", err)
	}
	if _, _, err := m.Open(ctx, domain.StoredObject{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("open cancellation: %v", err)
	}
}

func TestGistEncryptionAuthenticatesKeyAndCiphertext(t *testing.T) {
	master := testMasterKey()
	m := New(t.TempDir(), master)
	master[0] ^= 0xff
	plain := []byte("private mod bytes\x00\xff")
	encoded, err := m.encryptGist(testKey, plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(encoded, string(plain)) {
		t.Fatal("plaintext in encrypted envelope")
	}
	decoded, err := m.decryptGist(testKey, encoded)
	if err != nil || !bytes.Equal(decoded, plain) {
		t.Fatalf("decrypt: %v", err)
	}
	second, err := m.encryptGist(testKey, plain)
	if err != nil || second == encoded {
		t.Fatal("GCM nonce was reused")
	}
	if _, err = m.decryptGist(otherTestKey, encoded); err == nil {
		t.Fatal("AAD did not bind storage key")
	}
	payload, _ := base64.StdEncoding.DecodeString(encoded)
	payload[len(payload)-1] ^= 1
	if _, err = m.decryptGist(testKey, base64.StdEncoding.EncodeToString(payload)); err == nil {
		t.Fatal("ciphertext tampering was not detected")
	}
	wrong := New(t.TempDir(), bytes.Repeat([]byte{0x24}, 32))
	if _, err = wrong.decryptGist(testKey, encoded); err == nil {
		t.Fatal("wrong master key accepted")
	}
	invalid := New(t.TempDir(), []byte("short"))
	if _, err = invalid.encryptGist(testKey, plain); err == nil {
		t.Fatal("non-AES256 master key accepted")
	}
	if _, err = m.encryptGist(testKey, make([]byte, gistLimit+1)); err == nil {
		t.Fatal("oversized Gist accepted")
	}
	for _, malformed := range []string{"", "not base64", base64.StdEncoding.EncodeToString([]byte("NSBG1"))} {
		if _, err = m.decryptGist(testKey, malformed); err == nil {
			t.Errorf("accepted malformed envelope %q", malformed)
		}
	}
}

type blockedLocalReader struct {
	entered chan struct{}
	release chan struct{}
	read    bool
}

func (r *blockedLocalReader) Read(p []byte) (int, error) {
	if r.read {
		return 0, io.EOF
	}
	r.read = true
	close(r.entered)
	<-r.release
	p[0] = 'x'
	return 1, nil
}

func TestLocalUUIDClaimAcrossManagers(t *testing.T) {
	root := t.TempDir()
	m1, m2 := New(root, testMasterKey()), New(root, testMasterKey())
	source := &blockedLocalReader{entered: make(chan struct{}), release: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		_, err := m1.putLocal(context.Background(), testKey, source, 1)
		result <- err
	}()
	<-source.entered
	_, duplicateErr := m2.putLocal(context.Background(), testKey, strings.NewReader("y"), 1)
	// Other keys must progress while the first writer is still copying.
	_, independentErr := m1.putLocal(context.Background(), otherTestKey, strings.NewReader("z"), 1)
	close(source.release)
	firstErr := <-result
	if duplicateErr == nil || independentErr != nil || firstErr != nil {
		t.Fatalf("duplicate=%v independent=%v first=%v", duplicateErr, independentErr, firstErr)
	}
	o := domain.StoredObject{Backend: "local", Key: testKey, Path: testKey, Size: 1}
	if string(readObject(t, m2, o)) != "x" {
		t.Fatal("duplicate UUID overwrote first writer")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".tmp-") || strings.HasPrefix(entry.Name(), ".claim-") {
			t.Fatalf("temporary file leaked: %s", entry.Name())
		}
	}
}

func TestLocalFailedCopyRemovesTemporaryAndClaim(t *testing.T) {
	root := t.TempDir()
	m := New(root, testMasterKey())
	if _, err := m.putLocal(context.Background(), testKey, strings.NewReader("too long"), 1); err == nil {
		t.Fatal("source changed during copy was accepted")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed copy leaked temporary/claim: %v, %v", entries, err)
	}
	if _, err := m.putLocal(context.Background(), testKey, strings.NewReader("x"), 1); err != nil {
		t.Fatalf("failed copy prevented retry: %v", err)
	}
}
