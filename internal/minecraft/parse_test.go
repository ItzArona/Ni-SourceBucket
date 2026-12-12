package minecraft

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ni-sourcebucket/internal/domain"
)

type entry struct{ name, body string }

func testImage(format string) string {
	var b bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	if format == "png" {
		_ = png.Encode(&b, img)
	} else {
		_ = jpeg.Encode(&b, img, nil)
	}
	return b.String()
}

var pngBytes = testImage("png")
var jpg = testImage("jpeg")
var fabric = `{"id":"sample","name":"\u4e2d\u6587\u6a21\u7ec4","version":"1.2","description":"<b>Hello</b>\nworld\u00a7a!","environment":"client","authors":["Alice",{"name":"Bob"}],"license":["MIT"],"depends":{"minecraft":">=1.20 <1.22","fabricloader":">=0.15"},"icon":{"512":"unsafe.svg","256":"large.jpg","64":"small.png"}}`
var quilt = `{"quilt_loader":{"id":"quilty","version":"2","depends":[{"id":"minecraft","versions":[">=1.21","1.20.6"]},{"id":"quilt_loader","versions":">=0.25"}],"metadata":{"name":"Quilty","description":"Quilt summary","contributors":{"Carol":"Owner"},"license":{"id":"Apache-2.0"},"icon":"small.png"}},"minecraft":{"environment":"server"}}`
var forge = `modLoader="javafml"
license="MIT"
[[mods]]
modId="forged"
displayName="Forged"
version="${file.jarVersion}"
description="Forge summary"
authors="Dave, Eve"
logoFile="small.png"
[[dependencies.forged]]
modId="minecraft"
versionRange="[1.20,1.22)"
[[dependencies.forged]]
modId="forge"
versionRange="[47,)"
`

func zipped(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range entries {
		f, err := w.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func parseBytes(t *testing.T, filename string, b []byte) (domain.Metadata, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "upload")
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	return Parse(p, filename)
}

func TestFormats(t *testing.T) {
	icons := []entry{{"small.png", pngBytes}, {"large.jpg", jpg}, {"unsafe.svg", "<svg/>"}}
	cases := []struct {
		name, filename, kind, title, version, summary, license, env, mime string
		entries                                                           []entry
		loaders, mc, authors                                              []string
		warning                                                           bool
	}{
		{"fabric", "mod.jar", "mod", "\u4e2d\u6587\u6a21\u7ec4", "1.2", "Hello world!", "MIT", "client", "image/jpeg", []entry{{"fabric.mod.json", fabric}}, []string{"fabric"}, []string{">=1.20 <1.22"}, []string{"Alice", "Bob"}, true},
		{"quilt", "mod.jar", "mod", "Quilty", "2", "Quilt summary", "Apache-2.0", "server", "image/png", []entry{{"quilt.mod.json", quilt}}, []string{"quilt"}, []string{">=1.21", "1.20.6"}, []string{"Carol"}, false},
		{"forge", "mod.jar", "mod", "Forged", "3.4", "Forge summary", "MIT", "both", "image/png", []entry{{"META-INF/mods.toml", forge}, {"META-INF/MANIFEST.MF", "Manifest-Version: 1.0\r\nImplementation-Version: 3.\r\n 4\r\n\r\n"}}, []string{"forge"}, []string{"[1.20,1.22)"}, []string{"Dave", "Eve"}, false},
		{"neoforge", "mod.jar", "mod", "Forged", "3.4", "Forge summary", "MIT", "both", "image/png", []entry{{"META-INF/neoforge.mods.toml", strings.ReplaceAll(forge, "modId=\"forge\"", "modId=\"neoforge\"")}, {"META-INF/MANIFEST.MF", "Implementation-Version: 3.4\n"}}, []string{"neoforge"}, []string{"[1.20,1.22)"}, []string{"Dave", "Eve"}, false},
		{"mrpack", "pack.mrpack", "modpack", "Pack", "4", "Pack summary", "", "", "", []entry{{"modrinth.index.json", `{"game":"minecraft","formatVersion":1,"name":"Pack","versionId":"4","summary":"Pack summary","dependencies":{"minecraft":"1.21.1","fabric-loader":"0.16"}}`}}, []string{"fabric"}, []string{"1.21.1"}, []string{}, false},
		{"curseforge", "pack.zip", "modpack", "Curse", "5", "", "", "", "", []entry{{"manifest.json", `{"manifestType":"minecraftModpack","name":"Curse","version":"5","author":"Frank","minecraft":{"version":"1.20.1","modLoaders":[{"id":"forge-47.2"}]}}`}}, []string{"forge"}, []string{"1.20.1"}, []string{"Frank"}, false},
		{"resourcepack", "textures.zip", "resourcepack", "textures", "", "Nice pack", "", "", "", []entry{{"pack.mcmeta", `{"pack":{"pack_format":15,"description":{"text":"Nice ","extra":[{"text":"pack","color":"red"}]}}}`}}, []string{}, []string{}, []string{}, true},
		{"shader", "lighting.zip", "shader", "lighting", "", "", "", "", "", []entry{{"shaders/", ""}, {"shaders/main.fsh", "void main() {}"}}, []string{}, []string{}, []string{}, false},
		{"multi-loader", "multi.jar", "mod", "\u4e2d\u6587\u6a21\u7ec4", "1.2", "Hello world!", "MIT", "client", "image/jpeg", []entry{{"fabric.mod.json", fabric}, {"quilt.mod.json", quilt}}, []string{"fabric", "quilt"}, []string{">=1.20 <1.22", ">=1.21", "1.20.6"}, []string{"Alice", "Bob", "Carol"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entries := append([]entry{}, tc.entries...)
			if tc.mime != "" {
				entries = append(entries, icons...)
			}
			b := zipped(t, entries...)
			m, err := parseBytes(t, tc.filename, b)
			if err != nil {
				t.Fatal(err)
			}
			got := []string{m.Type, m.Name, m.Version, m.Summary, m.License, m.Environment}
			want := []string{tc.kind, tc.title, tc.version, tc.summary, tc.license, tc.env}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("fields = %q; want %q", got, want)
			}
			for _, pair := range [][2][]string{{m.Loaders, tc.loaders}, {m.MCVersions, tc.mc}, {m.Authors, tc.authors}} {
				if !reflect.DeepEqual(pair[0], pair[1]) {
					t.Fatalf("collection = %q; want %q", pair[0], pair[1])
				}
			}
			if (len(m.Warnings) > 0) != tc.warning {
				t.Fatalf("warnings = %v", m.Warnings)
			}
			if tc.mime != "" {
				icon := pngBytes
				if tc.mime == "image/jpeg" {
					icon = jpg
				}
				if m.Icon != "data:"+tc.mime+";base64,"+base64.StdEncoding.EncodeToString([]byte(icon)) {
					t.Fatal("incorrect icon data URI")
				}
			}
			if len(tc.mc) > 0 && m.Dependencies["minecraft"] == "" {
				t.Fatal("missing Minecraft dependency")
			}
			h1, h512 := sha1.Sum(b), sha512.Sum512(b)
			if m.Size != int64(len(b)) || m.SHA1 != hex.EncodeToString(h1[:]) || m.SHA512 != hex.EncodeToString(h512[:]) {
				t.Fatal("original-file hashes/size mismatch")
			}
			encoded, _ := json.Marshal(m)
			for _, key := range []string{"loaders", "mc_versions", "authors", "warnings", "dependencies"} {
				if bytes.Contains(encoded, []byte(`"`+key+`":null`)) {
					t.Fatalf("null collection %s", key)
				}
			}
		})
	}
}

// Patch central-directory declarations without allocating their alleged expanded size.
func declared(t *testing.T, b []byte, sizes ...uint32) []byte {
	t.Helper()
	b = bytes.Clone(b)
	start := 0
	for _, size := range sizes {
		i := bytes.Index(b[start:], []byte("PK\x01\x02"))
		if i < 0 {
			t.Fatal("no central directory")
		}
		i += start
		binary.LittleEndian.PutUint32(b[i+24:i+28], size)
		start = i + 46
	}
	return b
}
func TestRejectedArchives(t *testing.T) {
	base := zipped(t, entry{"fabric.mod.json", `{"id":"ok"}`})
	cases := []struct {
		name string
		b    []byte
	}{{"not-zip", []byte("not a zip")}, {"truncated", base[:len(base)-10]}, {"duplicate-metadata", zipped(t, entry{"fabric.mod.json", `{}`}, entry{"Fabric.Mod.Json", `{}`})}, {"duplicate-icon", zipped(t, entry{"fabric.mod.json", `{"id":"x","icon":"a.png"}`}, entry{"a.png", pngBytes}, entry{"a.png", pngBytes})}, {"metadata", zipped(t, entry{"fabric.mod.json", strings.Repeat(" ", int(maxMetadata)+1)})}, {"declared-bomb", declared(t, zipped(t, entry{"a", "a"}), uint32(maxExpanded+1))}, {"total-bomb", declared(t, zipped(t, entry{"a", "a"}, entry{"b", "b"}), uint32(maxExpanded), 1)}, {"invalid-json", zipped(t, entry{"fabric.mod.json", `{`})}, {"invalid-toml", zipped(t, entry{"META-INF/mods.toml", `[[`})}}
	for _, name := range []string{"../escape", "a/../../escape", "/absolute", "C:/drive", "a\\..\\escape", "a/../fabric.mod.json"} {
		cases = append(cases, struct {
			name string
			b    []byte
		}{"path-" + name, zipped(t, entry{name, "bad"})})
	}
	many := []entry{}
	for i := 0; i <= maxEntries; i++ {
		many = append(many, entry{fmt.Sprint(i), ""})
	}
	cases = append(cases, struct {
		name string
		b    []byte
	}{"entry-count", zipped(t, many...)})
	// The deflate stream is larger than its forged declaration: the read limit still wins.
	bomb := zipped(t, entry{"fabric.mod.json", strings.Repeat(" ", int(maxMetadata)+1024)})
	cases = append(cases, struct {
		name string
		b    []byte
	}{"actual-read-bomb", declared(t, bomb, 1)})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseBytes(t, "input.jar", tc.b); err == nil {
				t.Fatal("accepted unsafe or corrupt archive")
			}
		})
	}
}

func TestFallbackAndText(t *testing.T) {
	for _, tc := range []struct {
		filename, kind string
		entries        []entry
	}{{"unknown.jar", "mod", []entry{{"shaders/a", "not a mod"}}}, {"resource-pack.zip", "resourcepack", nil}, {"shader.zip", "shader", nil}, {"modpack.zip", "modpack", nil}, {"unknown.mrpack", "modpack", nil}, {"unknown.zip", "mod", nil}} {
		t.Run(tc.filename, func(t *testing.T) {
			m, err := parseBytes(t, tc.filename, zipped(t, tc.entries...))
			if err != nil || m.Type != tc.kind || len(m.Warnings) == 0 {
				t.Fatalf("fallback: %+v, %v", m, err)
			}
			if strings.HasSuffix(tc.filename, ".jar") && !strings.Contains(m.Warnings[0], "Cannot automatically identify") {
				t.Fatal("JAR warning is not explicit")
			}
		})
	}
	for _, tc := range []struct{ description, want string }{{`"Plain\ntext"`, "Plain text"}, {`[{"text":"A"},{"text":" B"}]`, "A B"}, {`{"translate":"key","fallback":"Readable","extra":[{"text":" text"}]}`, "Readable text"}, {`{"color":"red","bold":true}`, ""}, {`"Version < 2 > 1"`, "Version < 2 > 1"}} {
		m, err := parseBytes(t, "pack.zip", zipped(t, entry{"pack.mcmeta", `{"pack":{"pack_format":1,"description":` + tc.description + `}}`}))
		if err != nil || m.Summary != tc.want {
			t.Fatalf("text = %q, %v; want %q", m.Summary, err, tc.want)
		}
	}
	for _, icon := range []string{"https://example.com/a.png", "a.svg", "fake.png", "../a.png"} {
		m, err := parseBytes(t, "mod.jar", zipped(t, entry{"fabric.mod.json", `{"id":"x","icon":"` + icon + `"}`}, entry{"fake.png", "<svg/>"}))
		if err != nil || m.Icon != "" || len(m.Warnings) == 0 {
			t.Fatalf("unsafe icon = %q, %v", m.Icon, err)
		}
	}
	m, err := parseBytes(t, "mod.jar", zipped(t, entry{"META-INF/mods.toml", forge}, entry{"small.png", pngBytes}))
	if err != nil || m.Version != "" || !slices.Contains(m.Warnings, "Unresolved ${file.jarVersion}; Implementation-Version is missing") {
		t.Fatalf("unresolved version: %+v, %v", m, err)
	}
}

func TestBoundaryCases(t *testing.T) {
	for _, name := range documents {
		if _, err := parseBytes(t, "a.zip", zipped(t, entry{name, "x"}, entry{name, "x"})); err == nil {
			t.Fatalf("duplicate accepted: %s", name)
		}
		if _, err := parseBytes(t, "a.zip", zipped(t, entry{name, strings.Repeat("x", int(maxMetadata)+1)})); err == nil {
			t.Fatalf("oversized metadata accepted: %s", name)
		}
	}
	for _, name := range []string{"fabric.mod.json", "quilt.mod.json", "modrinth.index.json", "pack.mcmeta"} {
		if _, err := parseBytes(t, "a.zip", zipped(t, entry{name, "null"})); err == nil {
			t.Fatalf("null metadata accepted: %s", name)
		}
	}
	m, err := parseBytes(t, "pack.zip", zipped(t, entry{"pack.mcmeta", `{"pack":{"description":"Pack"}}`}, entry{"pack.png", pngBytes}))
	if err != nil || !strings.HasPrefix(m.Icon, "data:image/png;") {
		t.Fatalf("pack icon: %q, %v", m.Icon, err)
	}
	m, err = parseBytes(t, "mod.jar", zipped(t, entry{"fabric.mod.json", `{"id":"x","icon":{"1024":"huge.png","64":"small.png"}}`}, entry{"huge.png", pngBytes + strings.Repeat("a", int(maxIcon))}, entry{"small.png", pngBytes}))
	if err != nil || !strings.HasPrefix(m.Icon, "data:image/png;") || len(m.Warnings) == 0 {
		t.Fatalf("safe smaller icon: %q, %v", m.Icon, err)
	}
	info := `{"id":"x","icon":"a.png"}`
	b := zipped(t, entry{"fabric.mod.json", info}, entry{"a.png", pngBytes + strings.Repeat("a", int(maxIcon))})
	if _, err = parseBytes(t, "mod.jar", declared(t, b, uint32(len(info)), 1)); err == nil {
		t.Fatal("icon read bomb accepted")
	}
	b = zipped(t, entry{"fabric.mod.json", `{"id":"x"}`})
	i := bytes.Index(b, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint32(b[i+16:i+20], 0)
	if _, err = parseBytes(t, "a.jar", b); err == nil {
		t.Fatal("bad metadata CRC accepted")
	}
	b = zipped(t, entry{"fabric.mod.json", `{"id":"x","depends":{"minecraft":[">=1.20 <1.21","~1.21"]}}`})
	m, err = parseBytes(t, "a.jar", b)
	if err != nil || m.Dependencies["minecraft"] != ">=1.20 <1.21 || ~1.21" {
		t.Fatalf("dependency ranges lost: %+v, %v", m, err)
	}
	p := filepath.Join(t.TempDir(), "a.jar")
	if err = os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Parse(p, ""); err != nil {
		t.Fatalf("empty filename: %v", err)
	}
	if _, err = Parse(p, "a.exe"); err == nil {
		t.Fatal("unsupported extension accepted")
	}
	if _, err = Parse(filepath.Join(t.TempDir(), "missing.jar"), "missing.jar"); err == nil {
		t.Fatal("missing file accepted")
	}
}
