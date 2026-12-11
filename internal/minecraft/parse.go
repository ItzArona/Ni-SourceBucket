// Package minecraft reads archive metadata without extracting files or executing JARs.
package minecraft

import (
	"archive/zip"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"ni-sourcebucket/internal/domain"
)

const (
	maxEntries  = 10000
	maxExpanded = uint64(2 << 30)
	maxMetadata = int64(2 << 20)
	maxIcon     = int64(512 << 10)
)

var documents = []string{"fabric.mod.json", "quilt.mod.json", "meta-inf/mods.toml", "meta-inf/neoforge.mods.toml", "mcmod.info", "plugin.yml", "paper-plugin.yml", "modrinth.index.json", "manifest.json", "pack.mcmeta", "meta-inf/manifest.mf"}
var loaderIDs = map[string]string{"fabric": "fabric", "fabricloader": "fabric", "fabric-loader": "fabric", "quilt": "quilt", "quilt_loader": "quilt", "quilt-loader": "quilt", "forge": "forge", "neoforge": "neoforge"}

type archive map[string][]*zip.File

// Parse streams hashes of the original file and preserves declared Minecraft version ranges.
func Parse(filePath, filename string) (domain.Metadata, error) {
	m := domain.Metadata{Loaders: []string{}, MCVersions: []string{}, Authors: []string{}, Warnings: []string{}, Dependencies: map[string]string{}}
	f, err := os.Open(filePath)
	if err != nil {
		return m, err
	}
	defer f.Close()
	if filename == "" {
		filename = f.Name()
	}
	filename = path.Base(strings.ReplaceAll(filename, "\\", "/"))
	ext := strings.ToLower(path.Ext(filename))
	if !slices.Contains([]string{".jar", ".zip", ".mrpack"}, ext) {
		return m, fmt.Errorf("unsupported extension: %s", ext)
	}
	st, err := f.Stat()
	if err != nil {
		return m, err
	}
	if !st.Mode().IsRegular() {
		return m, fmt.Errorf("archive must be a regular file")
	}
	z, err := zip.NewReader(f, st.Size())
	if err != nil {
		return m, fmt.Errorf("invalid ZIP: %w", err)
	}
	if len(z.File) > maxEntries {
		return m, fmt.Errorf("ZIP exceeds 10000 entries")
	}
	a, total := archive{}, uint64(0)
	for _, entry := range z.File {
		if !safePath(entry.Name) {
			return m, fmt.Errorf("unsafe ZIP path: %q", entry.Name)
		}
		offset, e := entry.DataOffset()
		if e != nil || offset < 0 || offset > st.Size() || entry.CompressedSize64 > uint64(st.Size()-offset) {
			return m, fmt.Errorf("invalid ZIP entry: %s", entry.Name)
		}
		if entry.UncompressedSize64 > maxExpanded-total {
			return m, fmt.Errorf("ZIP declared expansion exceeds 2 GiB")
		}
		total += entry.UncompressedSize64
		key := strings.ToLower(entry.Name)
		if slices.Contains(documents, key) {
			if len(a[key]) != 0 {
				return m, fmt.Errorf("duplicate metadata entry: %s", entry.Name)
			}
			if entry.UncompressedSize64 > uint64(maxMetadata) {
				return m, fmt.Errorf("metadata exceeds 2 MiB: %s", entry.Name)
			}
		}
		a[key] = append(a[key], entry)
	}
	h1, h512 := sha1.New(), sha512.New()
	m.Size, err = io.Copy(io.MultiWriter(h1, h512), f)
	if err != nil {
		return m, err
	}
	if m.Size != st.Size() {
		return m, fmt.Errorf("archive size changed while hashing")
	}
	m.SHA1, m.SHA512 = hex.EncodeToString(h1.Sum(nil)), hex.EncodeToString(h512.Sum(nil))
	for i, key := range documents[:10] {
		if len(a[key]) == 0 || (i >= 7 && (m.Type != "" || ext == ".jar")) {
			continue
		}
		data, e := a.read(key, maxMetadata)
		if e != nil {
			return m, e
		}
		if key == "mcmod.info" {
			e = a.mcmodInfo(&m, data)
			if e != nil {
				return m, fmt.Errorf("%s: %w", key, e)
			}
			m.Type = "mod"
			continue
		}
		if key == "plugin.yml" || key == "paper-plugin.yml" {
			a.pluginYAML(&m, key, string(data))
			if m.Type == "" {
				m.Type = "mod"
			}
			continue
		}
		d := map[string]any{}
		if strings.HasSuffix(key, ".toml") {
			if _, e = toml.Decode(string(data), &d); e == nil {
				e = a.forge(&m, key, d)
			}
		} else if e = json.Unmarshal(data, &d); e == nil {
			if d == nil {
				e = fmt.Errorf("metadata must be a JSON object")
			} else if i < 2 {
				e = a.mod(&m, key, d)
			} else {
				a.pack(&m, key, d)
			}
		}
		if e != nil {
			return m, fmt.Errorf("%s: %w", key, e)
		}
		if i < 4 {
			m.Type = "mod"
		}
	}
	if ext != ".jar" && (m.Type == "" || m.Type == "resourcepack" || m.Type == "datapack") {
		hasShaders, hasData, hasAssets := false, false, false
		for key := range a {
			if strings.HasPrefix(key, "shaders/") {
				hasShaders = true
			} else if strings.HasPrefix(key, "data/") {
				hasData = true
			} else if strings.HasPrefix(key, "assets/") {
				hasAssets = true
			}
		}
		switch {
		case hasShaders:
			m.Type = "shader"
		case m.Type == "resourcepack" && hasData && !hasAssets:
			m.Type = "datapack"
		case m.Type == "" && hasData && !hasAssets:
			m.Type = "datapack"
		}
	}
	if ext != ".jar" && m.Type != "mod" {
		if err = a.icon(&m, "pack.png"); err != nil {
			return m, err
		}
	}
	if strings.Contains(m.Version, "${file.jarVersion}") {
		data, e := a.read("meta-inf/manifest.mf", maxMetadata)
		if e != nil {
			return m, e
		}
		unfolded := strings.ReplaceAll(strings.ReplaceAll(string(data), "\r\n ", ""), "\n ", "")
		for _, line := range strings.Split(unfolded, "\n") {
			if strings.TrimSpace(line) == "" {
				break
			}
			key, value, _ := strings.Cut(line, ":")
			if strings.EqualFold(key, "Implementation-Version") {
				m.Version = strings.ReplaceAll(m.Version, "${file.jarVersion}", strings.TrimSpace(value))
				break
			}
		}
		if strings.Contains(m.Version, "${file.jarVersion}") {
			add(&m.Warnings, "Unresolved ${file.jarVersion}; Implementation-Version is missing")
		}
	}
	if m.Type == "" {
		m.Type = "mod"
		warning := "Cannot automatically identify this JAR; type=mod requires manual correction"
		if ext != ".jar" {
			warning = "Unrecognized ZIP; type is a filename hint and requires manual correction"
			lower := strings.ToLower(filename)
			switch {
			case ext == ".mrpack" || strings.Contains(lower, "modpack"):
				m.Type = "modpack"
			case strings.Contains(lower, "datapack") || strings.Contains(lower, "data_pack") || strings.Contains(lower, "data-pack"):
				m.Type = "datapack"
			case strings.Contains(lower, "shader"):
				m.Type = "shader"
			case strings.Contains(lower, "resource") || strings.Contains(lower, "texture"):
				m.Type = "resourcepack"
			}
		}
		add(&m.Warnings, warning)
	}
	if m.Name == "" {
		m.Name = plain(strings.TrimSuffix(filename, path.Ext(filename)))
	}
	if m.Environment == "*" || (m.Environment == "" && m.Type == "mod" && len(m.Loaders) > 0) {
		m.Environment = "both"
	}
	return m, nil
}

func safePath(name string) bool {
	return name != "" && !strings.ContainsAny(name, "\\:\x00") && !strings.HasPrefix(name, "/") && name != ".." && !strings.HasPrefix(name, "../") && path.Clean(name) == strings.TrimSuffix(name, "/")
}

func (a archive) read(name string, limit int64) ([]byte, error) {
	entries := a[strings.ToLower(name)]
	if len(entries) == 0 {
		return nil, nil
	}
	if len(entries) != 1 {
		return nil, fmt.Errorf("duplicate critical entry: %s", name)
	}
	if entries[0].UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("entry exceeds %d bytes: %s", limit, name)
	}
	r, err := entries[0].Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	// Central-directory sizes are untrusted; bound actual decompressed bytes too.
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("entry exceeds read limit: %s", name)
	}
	return b, err
}

func (a archive) mod(m *domain.Metadata, key string, d map[string]any) error {
	info, deps, icon, environment, id := d, object(d["depends"]), d["icon"], str(d["environment"]), str(d["id"])
	loader := "fabric"
	if key == "quilt.mod.json" {
		loader = "quilt"
		q := object(d["quilt_loader"])
		info, deps, id = object(q["metadata"]), nil, str(q["id"])
		apply(m, q)
		icon, environment = info["icon"], str(object(d["minecraft"])["environment"])
		for _, name := range keys(object(info["contributors"])) {
			add(&m.Authors, name)
		}
		for _, dep := range objects(q["depends"]) {
			dependency(m, str(dep["id"]), dep["versions"])
		}
	}
	if id == "" {
		return fmt.Errorf("missing mod id")
	}
	if m.Environment == "" {
		m.Environment = environment
	}
	add(&m.Loaders, loader)
	apply(m, info)
	for _, id := range keys(deps) {
		dependency(m, id, deps[id])
	}
	return a.icon(m, icon)
}

func (a archive) forge(m *domain.Metadata, key string, d map[string]any) error {
	loader := "forge"
	if key == "meta-inf/neoforge.mods.toml" {
		loader = "neoforge"
	}
	add(&m.Loaders, loader)
	apply(m, map[string]any{"license": d["license"]})
	mods := objects(d["mods"])
	if len(mods) == 0 {
		return fmt.Errorf("missing mods declaration")
	}
	for _, mod := range mods {
		apply(m, map[string]any{"id": mod["modId"], "name": mod["displayName"], "description": mod["description"], "version": mod["version"], "authors": strings.Split(str(mod["authors"]), ",")})
		if err := a.icon(m, mod["logoFile"]); err != nil {
			return err
		}
	}
	for _, id := range keys(object(d["dependencies"])) {
		for _, dep := range objects(object(d["dependencies"])[id]) {
			dependency(m, str(dep["modId"]), dep["versionRange"])
		}
	}
	return nil
}

func (a archive) mcmodInfo(m *domain.Metadata, data []byte) error {
	var list []map[string]any
	if err := json.Unmarshal(data, &list); err != nil {
		var wrapper struct {
			ModList []map[string]any `json:"modList"`
		}
		if err2 := json.Unmarshal(data, &wrapper); err2 != nil || len(wrapper.ModList) == 0 {
			return fmt.Errorf("invalid mcmod.info")
		}
		list = wrapper.ModList
	}
	if len(list) == 0 {
		return fmt.Errorf("empty mcmod.info")
	}
	add(&m.Loaders, "forge")
	for _, mod := range list {
		apply(m, map[string]any{
			"id":          mod["modid"],
			"name":        mod["name"],
			"description": mod["description"],
			"version":     mod["version"],
			"authors":     mod["authorList"],
		})
		if mc := plain(mod["mcversion"]); mc != "" {
			add(&m.MCVersions, mc)
		}
		if err := a.icon(m, mod["logoFile"]); err != nil {
			return err
		}
	}
	return nil
}

func (a archive) pluginYAML(m *domain.Metadata, key, content string) {
	loader := "spigot"
	if key == "paper-plugin.yml" {
		loader = "paper"
	}
	add(&m.Loaders, loader)
	for _, rawLine := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if len(rawLine) == 0 || rawLine[0] == ' ' || rawLine[0] == '\t' || strings.HasPrefix(strings.TrimSpace(rawLine), "#") {
			continue
		}
		k, v, ok := strings.Cut(rawLine, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		if v == "" {
			continue
		}
		switch k {
		case "name":
			if m.Name == "" {
				m.Name = plain(v)
			}
		case "version":
			if m.Version == "" {
				m.Version = plain(v)
			}
		case "description":
			if m.Summary == "" {
				m.Summary = plain(v)
			}
		case "author":
			add(&m.Authors, plain(v))
		case "api-version":
			add(&m.MCVersions, plain(v))
		}
	}
}

func (a archive) pack(m *domain.Metadata, key string, d map[string]any) {
	switch key {
	case "modrinth.index.json":
		m.Type, m.Version = "modpack", str(d["versionId"])
		d["description"] = d["summary"]
		apply(m, d)
		for _, id := range keys(object(d["dependencies"])) {
			dependency(m, id, object(d["dependencies"])[id])
		}
	case "manifest.json":
		mc := object(d["minecraft"])
		if str(d["manifestType"]) != "minecraftModpack" && mc == nil {
			return
		}
		m.Type = "modpack"
		apply(m, d)
		for _, name := range values(d["author"]) {
			add(&m.Authors, name)
		}
		dependency(m, "minecraft", mc["version"])
		for _, loader := range objects(mc["modLoaders"]) {
			parts := strings.SplitN(str(loader["id"]), "-", 2)
			if len(parts) == 2 {
				dependency(m, parts[0], parts[1])
			}
		}
	case "pack.mcmeta":
		m.Type, m.Summary = "resourcepack", plain(object(d["pack"])["description"])
		add(&m.Warnings, "pack_format does not uniquely identify Minecraft versions; set them manually")
	}
}

func apply(m *domain.Metadata, d map[string]any) {
	for _, field := range []struct {
		out   *string
		value any
	}{{&m.ModID, d["id"]}, {&m.Name, d["name"]}, {&m.Version, d["version"]}, {&m.Summary, d["description"]}, {&m.License, strings.Join(values(d["license"]), ", ")}} {
		if *field.out == "" {
			*field.out = plain(field.value)
		}
	}
	for _, name := range values(d["authors"]) {
		add(&m.Authors, name)
	}
}

func dependency(m *domain.Metadata, id string, v any) {
	if id == "" || v == nil {
		return
	}
	ranges := values(v)
	if len(ranges) == 0 {
		b, _ := json.Marshal(v)
		ranges = []string{string(b)}
	}
	value := strings.Join(ranges, " || ")
	if old := m.Dependencies[id]; old != "" && old != value {
		value = old + "; " + value
		add(&m.Warnings, "Multiple dependency declarations for "+id)
	}
	m.Dependencies[id] = value
	if id == "minecraft" {
		for _, r := range ranges {
			add(&m.MCVersions, r)
		}
	}
	if loader := loaderIDs[id]; loader != "" {
		add(&m.Loaders, loader)
	}
}

func (a archive) icon(m *domain.Metadata, v any) error {
	if v == nil {
		return nil
	}
	choices := values(v)
	if sizes, ok := v.(map[string]any); ok {
		ks := keys(sizes)
		sort.SliceStable(ks, func(i, j int) bool { x, _ := strconv.Atoi(ks[i]); y, _ := strconv.Atoi(ks[j]); return x > y })
		choices = nil
		for _, k := range ks {
			if n, err := strconv.Atoi(k); err == nil && n > 0 {
				choices = append(choices, str(sizes[k]))
			}
		}
	}
	for _, name := range choices {
		if len(a[strings.ToLower(name)]) > 1 {
			return fmt.Errorf("duplicate icon entry: %s", name)
		}
	}
	if m.Icon != "" {
		return nil
	}
	oversized := false
	for _, name := range choices {
		ext := strings.ToLower(path.Ext(name))
		if !safePath(name) || !slices.Contains([]string{".png", ".jpg", ".jpeg"}, ext) {
			add(&m.Warnings, "Ignored unsafe or unsupported icon path")
			continue
		}
		entries := a[strings.ToLower(name)]
		if len(entries) == 0 {
			if name != "pack.png" {
				add(&m.Warnings, "Icon entry is missing")
			}
			continue
		}
		if entries[0].UncompressedSize64 > uint64(maxIcon) {
			oversized = true
			continue
		}
		b, err := a.read(name, maxIcon)
		if err != nil {
			return err
		}
		mime := http.DetectContentType(b)
		if mime != "image/png" && mime != "image/jpeg" {
			add(&m.Warnings, "Icon is not PNG/JPEG by magic bytes")
			continue
		}
		m.Icon = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b)
		if oversized {
			add(&m.Warnings, "Ignored oversized icon candidate")
		}
		return nil
	}
	if oversized {
		return fmt.Errorf("icon exceeds 512 KiB")
	}
	return nil
}

func str(v any) string            { s, _ := v.(string); return s }
func object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func keys(m map[string]any) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
func objects(v any) []map[string]any {
	list, ok := v.([]any)
	if !ok {
		maps, _ := v.([]map[string]any)
		return maps
	}
	out := []map[string]any{}
	for _, item := range list {
		out = append(out, object(item))
	}
	return out
}
func values(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []string:
		return x
	case []any:
		out := []string{}
		for _, item := range x {
			out = append(out, values(item)...)
		}
		return out
	case map[string]any:
		for _, key := range []string{"name", "id"} {
			if s := str(x[key]); s != "" {
				return []string{s}
			}
		}
	}
	return nil
}
func add(dst *[]string, s string) {
	s = strings.TrimSpace(s)
	if s != "" && !slices.Contains(*dst, s) {
		*dst = append(*dst, s)
	}
}
func component(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var b strings.Builder
		for _, item := range x {
			b.WriteString(component(item))
		}
		return b.String()
	case map[string]any:
		var b strings.Builder
		for _, key := range []string{"text", "fallback", "translate"} {
			if s := str(x[key]); s != "" {
				b.WriteString(s)
				break
			}
		}
		b.WriteString(component(x["with"]))
		b.WriteString(component(x["extra"]))
		return b.String()
	}
	return ""
}

var markup = regexp.MustCompile("(?i)</?[a-z][^>]*>|\u00a7[0-9a-fk-or]")
var controls = regexp.MustCompile(`\p{Cc}`)

func plain(v any) string {
	s := markup.ReplaceAllString(html.UnescapeString(component(v)), "")
	return strings.Join(strings.Fields(controls.ReplaceAllString(s, " ")), " ")
}
