package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

const maxImageUploadBytes = int64(2 << 20) // 2 MiB raw image upload limit

// readUploadedImageDataURL reads a single multipart image field (accepting the
// primary field name or an optional fallback name), verifies PNG/JPEG/WebP magic
// bytes, and returns a canonical data URL.
func readUploadedImageDataURL(w http.ResponseWriter, r *http.Request, fieldName, altFieldName string) (string, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxImageUploadBytes+(64<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		fail(w, http.StatusUnsupportedMediaType, "multipart/form-data required")
		return "", false
	}
	var raw []byte
	for count := 0; ; count++ {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			uploadBodyError(w, err)
			return "", false
		}
		if count >= 8 {
			part.Close()
			fail(w, http.StatusBadRequest, "too many multipart parts")
			return "", false
		}
		name := part.FormName()
		if name != fieldName && (altFieldName == "" || name != altFieldName) {
			part.Close()
			fail(w, http.StatusBadRequest, "unexpected upload field")
			return "", false
		}
		if raw != nil {
			part.Close()
			fail(w, http.StatusBadRequest, "exactly one image file required")
			return "", false
		}
		data, readErr := io.ReadAll(io.LimitReader(part, maxImageUploadBytes+1))
		part.Close()
		if readErr != nil {
			uploadBodyError(w, readErr)
			return "", false
		}
		if int64(len(data)) > maxImageUploadBytes {
			fail(w, http.StatusRequestEntityTooLarge, "image exceeds 2 MiB limit")
			return "", false
		}
		raw = data
	}
	if len(raw) == 0 {
		fail(w, http.StatusBadRequest, "image file required")
		return "", false
	}
	mimeType := detectImageMIME(raw)
	if mimeType == "" {
		fail(w, http.StatusBadRequest, "unsupported image format; PNG, JPEG, or WebP required")
		return "", false
	}
	return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(raw), true
}

func detectImageMIME(data []byte) string {
	switch http.DetectContentType(data) {
	case "image/png":
		return "image/png"
	case "image/jpeg":
		return "image/jpeg"
	case "image/webp":
		return "image/webp"
	default:
		return ""
	}
}

func decodeImageDataURL(value string) (string, []byte, bool) {
	var mimeType, encoded string
	switch {
	case strings.HasPrefix(value, "data:image/png;base64,"):
		mimeType = "image/png"
		encoded = strings.TrimPrefix(value, "data:image/png;base64,")
	case strings.HasPrefix(value, "data:image/jpeg;base64,"):
		mimeType = "image/jpeg"
		encoded = strings.TrimPrefix(value, "data:image/jpeg;base64,")
	case strings.HasPrefix(value, "data:image/webp;base64,"):
		mimeType = "image/webp"
		encoded = strings.TrimPrefix(value, "data:image/webp;base64,")
	default:
		return "", nil, false
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return "", nil, false
	}
	return mimeType, raw, true
}

// serveDataURLImage writes raw image bytes with ETag, conditional 304 support,
// and Cloudflare-safe private browser caching headers.
func serveDataURLImage(w http.ResponseWriter, r *http.Request, dataURL, filename string) {
	mimeType, raw, ok := decodeImageDataURL(dataURL)
	if !ok {
		fail(w, http.StatusNotFound, "image not found")
		return
	}
	sum := sha256.Sum256(raw)
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
	w.Header().Set("Cache-Control", "private, max-age=3600, stale-while-revalidate=86400")
	w.Header().Set("CDN-Cache-Control", "no-store")
	w.Header().Set("Vary", "Cookie")
	http.ServeContent(w, r, filename, time.Time{}, bytes.NewReader(raw))
}
