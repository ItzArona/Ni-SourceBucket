package storage

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net/http"

	"ni-sourcebucket/internal/domain"
)

var gistMagic = []byte("NSBG1")

func gistFilename(key string) string { return "nsb-" + key + ".enc" }

func gistAAD(key string) []byte { return []byte("ni-sourcebucket:gist:v1:" + key) }

func (m *Manager) gistCipher() (cipher.AEAD, error) {
	if len(m.masterKey) != 32 {
		return nil, errors.New("encrypted Gists require a 32-byte AES-256 master key")
	}
	block, err := aes.NewCipher(m.masterKey)
	if err != nil {
		return nil, errors.New("cannot initialize Gist encryption")
	}
	return cipher.NewGCM(block)
}

func (m *Manager) encryptGist(key string, plain []byte) (string, error) {
	if !validUUID(key) || int64(len(plain)) > gistLimit {
		return "", errors.New("invalid Gist key or plaintext size")
	}
	aead, err := m.gistCipher()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return "", errors.New("cannot generate Gist encryption nonce")
	}
	payload := append(append([]byte(nil), gistMagic...), nonce...)
	payload = aead.Seal(payload, nonce, plain, gistAAD(key))
	return base64.StdEncoding.EncodeToString(payload), nil
}

func (m *Manager) decryptGist(key, encoded string) ([]byte, error) {
	if !validUUID(key) || int64(len(encoded)) > ((gistLimit+64+2)/3)*4 {
		return nil, errors.New("invalid encrypted Gist size or key")
	}
	aead, err := m.gistCipher()
	if err != nil {
		return nil, err
	}
	payload, err := base64.StdEncoding.Strict().DecodeString(encoded)
	minimum := len(gistMagic) + aead.NonceSize() + aead.Overhead()
	if err != nil || len(payload) < minimum || !bytes.Equal(payload[:len(gistMagic)], gistMagic) {
		return nil, errors.New("invalid encrypted Gist envelope")
	}
	nonce := payload[len(gistMagic) : len(gistMagic)+aead.NonceSize()]
	plain, err := aead.Open(nil, nonce, payload[len(gistMagic)+aead.NonceSize():], gistAAD(key))
	if err != nil || int64(len(plain)) > gistLimit {
		return nil, errors.New("Gist authentication failed; master key, object key, or ciphertext is incorrect")
	}
	return plain, nil
}

type gistFile struct {
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
	Size      int64  `json:"size"`
}

type gistResponse struct {
	ID        string              `json:"id"`
	Public    bool                `json:"public"`
	Truncated bool                `json:"truncated"`
	Files     map[string]gistFile `json:"files"`
}

func (m *Manager) putGist(ctx context.Context, s githubSettings, key string, source io.Reader, size int64) (domain.StoredObject, error) {
	token, err := gistToken(s)
	if err != nil {
		return domain.StoredObject{}, err
	}
	if size > gistLimit {
		return domain.StoredObject{}, errors.New("encrypted Secret Gists must not exceed 512 KiB before encryption")
	}
	if _, err = m.gistCipher(); err != nil {
		return domain.StoredObject{}, err
	}
	plain, err := readSource(ctx, source, size, gistLimit)
	if err != nil {
		return domain.StoredObject{}, err
	}
	encoded, err := m.encryptGist(key, plain)
	if err != nil {
		return domain.StoredObject{}, err
	}
	fileName := gistFilename(key)
	payload := struct {
		Description string              `json:"description"`
		Public      bool                `json:"public"`
		Files       map[string]gistFile `json:"files"`
	}{"Encrypted ni-sourcebucket object " + key, false, map[string]gistFile{fileName: {Content: encoded}}}
	var created gistResponse
	if err = m.apiJSON(ctx, "create encrypted Secret Gist", http.MethodPost, "/gists", nil, token, payload, &created, http.StatusCreated); err != nil {
		return domain.StoredObject{}, err
	}
	if !validGistID(created.ID) || created.Public {
		return domain.StoredObject{}, errors.New("GitHub did not confirm an encrypted Secret Gist")
	}
	return domain.StoredObject{Backend: "github_gist", Key: key, Path: fileName, GistID: created.ID, Encrypted: true, Size: size}, nil
}

func (m *Manager) openGist(ctx context.Context, s githubSettings, o domain.StoredObject) (io.ReadCloser, int64, error) {
	token, err := gistToken(s)
	if err != nil {
		return nil, 0, err
	}
	var response gistResponse
	// Never fetch raw_url. This encrypted payload stays below the API's 1 MiB
	// content truncation limit, and any unexpected truncation fails closed.
	if err = m.apiJSON(ctx, "read encrypted Gist content", http.MethodGet, "/gists/"+o.GistID, nil, token, nil, &response, http.StatusOK); err != nil {
		return nil, 0, err
	}
	file, exists := response.Files[o.Path]
	if response.ID != o.GistID || response.Public || response.Truncated || !exists || file.Truncated || file.Size < 0 || file.Size > 1024*1024 {
		return nil, 0, errors.New("encrypted Gist is missing, public, or truncated; raw URL fallback is forbidden")
	}
	plain, err := m.decryptGist(o.Key, file.Content)
	if err != nil {
		return nil, 0, err
	}
	if int64(len(plain)) != o.Size {
		return nil, 0, errors.New("encrypted Gist plaintext size does not match the stored object")
	}
	return &memoryReadCloser{ctx: ctx, reader: bytes.NewReader(plain)}, int64(len(plain)), nil
}

func (m *Manager) deleteGist(ctx context.Context, s githubSettings, o domain.StoredObject) error {
	token, err := gistToken(s)
	if err != nil {
		return err
	}
	return m.apiJSON(ctx, "delete encrypted Gist", http.MethodDelete, "/gists/"+o.GistID, nil, token, nil, nil, http.StatusNoContent)
}

type memoryReadCloser struct {
	ctx    context.Context
	reader *bytes.Reader
	closed bool
}

func (r *memoryReadCloser) Read(p []byte) (int, error) {
	if r.closed {
		return 0, errors.New("storage stream is closed")
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func (r *memoryReadCloser) Close() error {
	r.closed = true
	return nil
}
