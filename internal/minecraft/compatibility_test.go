package minecraft

import (
	"bytes"
	"encoding/binary"
	"slices"
	"strings"
	"testing"
)

func TestDeclaredCompatibilityAndUncertainHints(t *testing.T) {
	cases := []struct {
		name, filename    string
		entries           []entry
		versions, loaders []string
		hintKind          string
	}{
		{"fabric", "a.jar", []entry{{"fabric.mod.json", `{"id":"a","version":"8.0","depends":{"minecraft":[">=1.20 <1.21","~1.21.1"],"fabricloader":">=0.16"}}`}}, []string{">=1.20 <1.21", "~1.21.1"}, []string{"fabric"}, ""},
		{"legacy-neoforge", "a.jar", []entry{{"META-INF/mods.toml", strings.ReplaceAll(forge, `modId="forge"`, `modId="neoforge"`)}}, []string{"[1.20,1.22)"}, []string{"neoforge"}, ""},
		{"modern-precedence", "a.jar", []entry{{"fabric.mod.json", `{"id":"a","depends":{"minecraft":"1.21.1"}}`}, {"mcmod.info", `[{"modid":"old","mcversion":"1.7.10"}]`}}, []string{"1.21.1"}, []string{"fabric"}, ""},
		{"legacy-forge", "a.jar", []entry{{"mcmod.info", `[{"modid":"old","name":"Old","mcversion":"1.7.10"}]`}}, []string{"1.7.10"}, []string{"forge"}, ""},
		{"plugin-api-baseline", "a.jar", []entry{{"plugin.yml", "name: 'Plugin: #1' # not name\nversion: \"3.0\" # release\napi-version: '1.20' # baseline only\nauthors: [Alice, \"Bob: Jr\"]\n"}}, []string{}, []string{"spigot"}, "declared_api_lower_bound"},
		{"datapack-format-range", "a.zip", []entry{{"pack.mcmeta", `{"pack":{"pack_format":48,"supported_formats":{"min_inclusive":41,"max_inclusive":48},"description":"DP"}}`}, {"data/a/function/a.mcfunction", "say hi"}}, []string{}, []string{}, "format_era_not_compatibility"},
		{"new-format-unknown", "a.zip", []entry{{"pack.mcmeta", `{"pack":{"pack_format":999999,"min_format":[88,0],"max_format":[88,1],"description":"RP"}}`}, {"assets/a/x", "x"}}, []string{}, []string{}, "declared_pack_format_range"},
		{"modrinth", "a.mrpack", []entry{{"modrinth.index.json", `{"game":"minecraft","formatVersion":1,"name":"MR","versionId":"2.0","dependencies":{"minecraft":"1.21.1","neoforge":"21.1.5"}}`}}, []string{"1.21.1"}, []string{"neoforge"}, ""},
		{"curseforge", "a.zip", []entry{{"manifest.json", `{"manifestType":"minecraftModpack","name":"CF","version":"2.0","minecraft":{"version":"1.20.1","modLoaders":[{"id":"forge-47.2.0"}]}}`}}, []string{"1.20.1"}, []string{"forge"}, ""},
		{"placeholder", "a.jar", []entry{{"fabric.mod.json", `{"id":"a","version":"${version}","depends":{"minecraft":"${minecraft_version}"}}`}}, []string{}, []string{"fabric"}, "unresolved_game_version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := parseBytes(t, tc.filename, zipped(t, tc.entries...))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(m.MCVersions, tc.versions) || !slices.Equal(m.Loaders, tc.loaders) || !m.Compatibility.RequiresConfirmation || len(m.Compatibility.Sources) == 0 {
				t.Fatalf("unexpected declarations: %+v", m)
			}
			if tc.hintKind != "" {
				found := false
				for _, hint := range m.Compatibility.Hints {
					if hint.Kind == tc.hintKind && hint.Uncertain {
						found = true
					}
				}
				if !found {
					t.Fatalf("missing uncertainty hint %+v", m.Compatibility)
				}
			}
			if tc.name == "plugin-api-baseline" && (m.Name != "Plugin: #1" || m.Version != "3.0" || !slices.Equal(m.Authors, []string{"Alice", "Bob: Jr"})) {
				t.Fatalf("YAML parsing %+v", m)
			}
			if tc.name == "placeholder" && m.Version != "" {
				t.Fatal("unresolved release placeholder accepted")
			}
		})
	}
}

func TestWrappedArchiveAndNestedLibraries(t *testing.T) {
	m, err := parseBytes(t, "wrapped.zip", zipped(t, entry{"Pack/pack.mcmeta", `{"pack":{"pack_format":48,"description":"Wrapped"}}`}, entry{"Pack/data/a/function/a.mcfunction", "say hi"}, entry{"Pack/pack.png", pngBytes}))
	if err != nil || m.Type != "datapack" || m.Summary != "Wrapped" || m.Icon == "" || len(m.Warnings) == 0 {
		t.Fatalf("wrapped: %+v %v", m, err)
	}
	m, err = parseBytes(t, "mixed.jar", zipped(t, entry{"fabric.mod.json", `{"id":"actual","name":"Actual","depends":{"minecraft":"1.21.1"}}`}, entry{"libraries/other/fabric.mod.json", `{"id":"embedded","name":"Do not use","depends":{"minecraft":"1.7.10"}}`}))
	if err != nil || m.Name != "Actual" || !slices.Equal(m.MCVersions, []string{"1.21.1"}) {
		t.Fatalf("embedded metadata affected root %+v %v", m, err)
	}
}

func TestUnusableIconIsPartialWarningAndDirectoryPreflight(t *testing.T) {
	for _, icon := range []string{pngBytes[:20], pngBytes + strings.Repeat("x", int(maxIcon)), "not image"} {
		m, err := parseBytes(t, "a.jar", zipped(t, entry{"fabric.mod.json", `{"id":"a","name":"Valid Metadata","icon":"a.png"}`}, entry{"a.png", icon}))
		if err != nil || m.Name != "Valid Metadata" || m.Icon != "" || len(m.Warnings) == 0 {
			t.Fatalf("partial icon %+v %v", m, err)
		}
	}
	b := zipped(t, entry{"fabric.mod.json", `{"id":"a"}`}, entry{"a.txt", "a"})
	end := bytes.LastIndex(b, []byte("PK\x05\x06"))
	binary.LittleEndian.PutUint16(b[end+8:], 1)
	binary.LittleEndian.PutUint16(b[end+10:], 1)
	if _, err := parseBytes(t, "forged.jar", b); err == nil {
		t.Fatal("forged EOCD actual entry count accepted")
	}
	b = zipped(t, entry{"fabric.mod.json", `{"id":"a"}`})
	end = bytes.LastIndex(b, []byte("PK\x05\x06"))
	binary.LittleEndian.PutUint16(b[end+8:], 65535)
	binary.LittleEndian.PutUint16(b[end+10:], 65535)
	if _, err := parseBytes(t, "zip64.jar", b); err == nil {
		t.Fatal("ZIP64 sentinel accepted")
	}
}
