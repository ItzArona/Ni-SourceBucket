package minecraft

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"ni-sourcebucket/internal/domain"
)

// Check the actual central-directory record count before archive/zip allocates
// entries. Declared EOCD counts alone are forgeable. ZIP64/multi-volume archives
// are intentionally unsupported, with no extraction or fallback execution.
func checkDirectory(f *os.File, size int64) error {
	if size < 22 {
		return fmt.Errorf("truncated ZIP")
	}
	n := min(size, int64(22+65535))
	tail := make([]byte, n)
	if _, err := f.ReadAt(tail, size-n); err != nil {
		return err
	}
	for i := len(tail) - 22; i >= 0; i-- {
		if binary.LittleEndian.Uint32(tail[i:]) != 0x06054b50 || i+22+int(binary.LittleEndian.Uint16(tail[i+20:])) != len(tail) {
			continue
		}
		h := tail[i:]
		count := binary.LittleEndian.Uint16(h[10:])
		length := int64(binary.LittleEndian.Uint32(h[12:]))
		offset := int64(binary.LittleEndian.Uint32(h[16:]))
		end := size - n + int64(i)
		if binary.LittleEndian.Uint16(h[4:]) != 0 || binary.LittleEndian.Uint16(h[6:]) != 0 || binary.LittleEndian.Uint16(h[8:]) != count || count == 65535 || length == 0xffffffff || offset == 0xffffffff {
			return fmt.Errorf("ZIP64 and multi-volume archives are unsupported")
		}
		if count > maxEntries || length > 8<<20 || offset < 0 || length < 0 || offset > end || length != end-offset {
			return fmt.Errorf("ZIP central directory exceeds safe limits or is invalid")
		}
		actual := 0
		for cursor := offset; cursor < end; {
			var header [46]byte
			if end-cursor < 46 {
				return fmt.Errorf("truncated central directory")
			}
			if _, err := f.ReadAt(header[:], cursor); err != nil {
				return err
			}
			if binary.LittleEndian.Uint32(header[:]) != 0x02014b50 {
				return fmt.Errorf("invalid central-directory record")
			}
			step := int64(46) + int64(binary.LittleEndian.Uint16(header[28:])) + int64(binary.LittleEndian.Uint16(header[30:])) + int64(binary.LittleEndian.Uint16(header[32:]))
			if step > end-cursor {
				return io.ErrUnexpectedEOF
			}
			cursor += step
			actual++
			if actual > maxEntries {
				return fmt.Errorf("ZIP exceeds 10000 actual entries")
			}
		}
		if actual != int(count) {
			return fmt.Errorf("ZIP central-directory count mismatch")
		}
		return nil
	}
	return fmt.Errorf("missing ZIP end directory")
}

func (a archive) metadataRoot(m *domain.Metadata) (archive, error) {
	for _, name := range documents {
		if len(a[name]) > 0 {
			return a, nil
		}
	}
	wrapper := ""
	for name := range a {
		if !strings.Contains(strings.TrimSuffix(name, "/"), "/") && strings.HasSuffix(name, "/") {
			continue
		}
		first, _, ok := strings.Cut(name, "/")
		if !ok || first == "" {
			return a, nil
		}
		if wrapper == "" {
			wrapper = first
		} else if first != wrapper {
			return a, nil
		}
	}
	if wrapper == "" {
		return a, nil
	}
	root := archive{}
	prefix := wrapper + "/"
	for name, entries := range a {
		if strings.HasPrefix(name, prefix) {
			root[strings.TrimPrefix(name, prefix)] = entries
		}
	}
	recognized := false
	for _, name := range documents {
		if len(root[name]) > 0 {
			recognized = true
		}
	}
	if !recognized {
		return a, nil
	}
	for name, entries := range root {
		if slices.Contains(documents, name) {
			if len(entries) != 1 {
				return nil, fmt.Errorf("duplicate wrapped metadata")
			}
			if entries[0].UncompressedSize64 > uint64(maxMetadata) {
				return nil, fmt.Errorf("wrapped metadata exceeds limit")
			}
		}
	}
	add(&m.Warnings, "Metadata detected inside a single common wrapper directory; verify the package root before publishing")
	return root, nil
}
