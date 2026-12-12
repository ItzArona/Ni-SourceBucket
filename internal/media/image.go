// Package media validates images identically for archive, JSON and multipart input.
package media

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"strings"

	_ "golang.org/x/image/webp"
)

const MaxBytes = 2 << 20
const MaxDimension = 4096
const MaxPixels = 4 << 20

func Validate(data []byte) (string, error) {
	if len(data) == 0 || len(data) > MaxBytes {
		return "", errors.New("image exceeds byte limit or is empty")
	}
	mime := http.DetectContentType(data)
	if mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" {
		return "", errors.New("PNG, JPEG, or WebP required")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || "image/"+format != mime || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxDimension || cfg.Height > MaxDimension || int64(cfg.Width)*int64(cfg.Height) > MaxPixels {
		return "", errors.New("invalid image or image dimensions exceed limit")
	}
	decoded, decodedFormat, err := image.Decode(bytes.NewReader(data))
	if err != nil || decodedFormat != format || decoded.Bounds().Dx() != cfg.Width || decoded.Bounds().Dy() != cfg.Height {
		return "", errors.New("incomplete or invalid image")
	}
	return mime, nil
}

func DataURL(data []byte) (string, error) {
	mime, err := Validate(data)
	if err != nil {
		return "", err
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

func DecodeDataURL(value string) (string, []byte, bool) {
	if len(value) > base64.StdEncoding.EncodedLen(MaxBytes)+32 {
		return "", nil, false
	}
	header, encoded, ok := strings.Cut(value, ",")
	if !ok || strings.ContainsAny(encoded, "\r\n \t") {
		return "", nil, false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return "", nil, false
	}
	mime, err := Validate(data)
	if err != nil || header != "data:"+mime+";base64" {
		return "", nil, false
	}
	return mime, data, true
}
