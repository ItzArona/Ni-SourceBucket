package media

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/png"
	"testing"
)

func TestImageAndDataURLValidation(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	data := b.Bytes()
	url, err := DataURL(data)
	if err != nil {
		t.Fatal(err)
	}
	if mime, raw, ok := DecodeDataURL(url); !ok || mime != "image/png" || !bytes.Equal(raw, data) {
		t.Fatal("valid image rejected")
	}
	for _, raw := range [][]byte{[]byte("\x89PNG\r\n\x1a\nicon"), data[:len(data)-12], bytes.Repeat([]byte{'x'}, MaxBytes+1)} {
		if _, err := Validate(raw); err == nil {
			t.Fatal("invalid image accepted")
		}
	}
	bomb := bytes.Clone(data)
	binary.BigEndian.PutUint32(bomb[16:20], 100000)
	binary.BigEndian.PutUint32(bomb[20:24], 100000)
	binary.BigEndian.PutUint32(bomb[29:33], crc32.ChecksumIEEE(bomb[12:29]))
	if _, err := Validate(bomb); err == nil {
		t.Fatal("dimension bomb accepted")
	}
	for _, bad := range []string{"data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data), "data:image/png;base64,notbase64", url + "\n"} {
		if _, _, ok := DecodeDataURL(bad); ok {
			t.Fatal("invalid/mismatched data URL accepted")
		}
	}
}
