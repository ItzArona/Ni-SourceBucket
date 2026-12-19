package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

func HashPassword(password string) (string, error) {
	if !utf8.ValidString(password) || len(password) < MinPasswordBytes || len(password) > MaxPasswordBytes {
		return "", fmt.Errorf("%w: password must be %d-%d UTF-8 bytes", ErrInvalid, MinPasswordBytes, MaxPasswordBytes)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

func VerifyPassword(encoded, password string) bool {
	if !utf8.ValidString(password) || len(password) < MinPasswordBytes || len(password) > MaxPasswordBytes {
		return false
	}
	cost, err := bcrypt.Cost([]byte(encoded))
	if err != nil || cost < bcrypt.MinCost || cost > bcrypt.DefaultCost+2 {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(encoded), []byte(password)) == nil
}

func HashSecret(raw string) [32]byte { return sha256.Sum256([]byte(raw)) }

func NewSecret() (string, [32]byte, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", [32]byte{}, err
	}
	raw := base64.RawURLEncoding.EncodeToString(entropy[:])
	return raw, HashSecret(raw), nil
}

func secretWithPrefix(prefix string) (string, [32]byte, error) {
	raw, _, err := NewSecret()
	if err != nil {
		return "", [32]byte{}, err
	}
	raw = prefix + raw
	return raw, HashSecret(raw), nil
}

func newID(prefix string) (string, error) {
	var entropy [16]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(entropy[:]), nil
}

func constantSecretEqual(a, b string) bool {
	aHash, bHash := HashSecret(a), HashSecret(b)
	return subtle.ConstantTimeCompare(aHash[:], bHash[:]) == 1
}

// Seal binds ciphertext to the record purpose through authenticated data.
func Seal(key, plaintext, aad []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("%w: expected 32-byte encryption key", ErrInvalid)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plaintext, aad), nil
}

func Open(key, ciphertext, aad []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("%w: expected 32-byte encryption key", ErrInvalid)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(ciphertext) < gcm.NonceSize()+gcm.Overhead() {
		return nil, ErrInvalid
	}
	plain, err := gcm.Open(nil, ciphertext[:gcm.NonceSize()], ciphertext[gcm.NonceSize():], aad)
	if err != nil {
		return nil, fmt.Errorf("%w: encrypted credential could not be authenticated", ErrInvalid)
	}
	return plain, nil
}

func signLink(key []byte, id, secret string) string {
	payload := id + "." + secret
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("nsb-download-v1\x00" + payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// signUploadTicket uses its own domain separator and ID prefix so an upload
// ticket token can never be replayed as a download signed link, or vice versa.
func signUploadTicket(key []byte, id, secret string) string {
	payload := id + "." + secret
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("nsb-upload-v1\x00" + payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func verifyUploadTicket(key []byte, raw string) (string, [32]byte, error) {
	if len(raw) > 256 {
		return "", [32]byte{}, ErrUnauthorized
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || !strings.HasPrefix(parts[0], "upl_") {
		return "", [32]byte{}, ErrUnauthorized
	}
	secret, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(secret) != 32 {
		return "", [32]byte{}, ErrUnauthorized
	}
	provided, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(provided) != sha256.Size {
		return "", [32]byte{}, ErrUnauthorized
	}
	expected := strings.Split(signUploadTicket(key, parts[0], parts[1]), ".")[2]
	expectedBytes, _ := base64.RawURLEncoding.DecodeString(expected)
	if !hmac.Equal(expectedBytes, provided) {
		return "", [32]byte{}, ErrUnauthorized
	}
	return parts[0], HashSecret(parts[1]), nil
}

func verifyLink(key []byte, raw string) (string, [32]byte, error) {
	if len(raw) > 256 {
		return "", [32]byte{}, ErrUnauthorized
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || !strings.HasPrefix(parts[0], "lnk_") {
		return "", [32]byte{}, ErrUnauthorized
	}
	secret, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(secret) != 32 {
		return "", [32]byte{}, ErrUnauthorized
	}
	provided, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(provided) != sha256.Size {
		return "", [32]byte{}, ErrUnauthorized
	}
	expected := strings.Split(signLink(key, parts[0], parts[1]), ".")[2]
	expectedBytes, _ := base64.RawURLEncoding.DecodeString(expected)
	if !hmac.Equal(expectedBytes, provided) {
		return "", [32]byte{}, ErrUnauthorized
	}
	return parts[0], HashSecret(parts[1]), nil
}
