package minecraft

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"ni-sourcebucket/internal/domain"

	"gopkg.in/yaml.v3"
)

func source(m *domain.Metadata, name string) { add(&m.Compatibility.Sources, name) }
func hint(m *domain.Metadata, sourceName, kind, value string) {
	if value == "" {
		return
	}
	m.Compatibility.Hints = append(m.Compatibility.Hints, domain.CompatibilityHint{Source: sourceName, Kind: kind, Value: value, Uncertain: true})
}

// Only top-level scalar/list nodes are inspected. Aliases, merge keys, custom
// tags and complex nested values are not resolved or executed.
func (a archive) parsePlugin(m *domain.Metadata, key string, data []byte) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("invalid plugin YAML")
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("plugin YAML must be a mapping")
	}
	root := doc.Content[0]
	seen := map[string]bool{}
	loader := "spigot"
	if key == "paper-plugin.yml" {
		loader = "paper"
	}
	add(&m.Loaders, loader)
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			continue
		}
		name := strings.ToLower(k.Value)
		if seen[name] {
			return fmt.Errorf("duplicate plugin YAML key")
		}
		seen[name] = true
		scalar := ""
		if v.Kind == yaml.ScalarNode && (v.Tag == "!!str" || v.Tag == "!!int" || v.Tag == "!!float") {
			scalar = plain(v.Value)
		}
		switch name {
		case "name":
			if m.Name == "" {
				m.Name = scalar
			}
		case "version":
			if m.Version == "" {
				m.Version = scalar
			}
		case "description":
			if m.Summary == "" {
				m.Summary = scalar
			}
		case "author":
			add(&m.Authors, scalar)
		case "authors":
			if v.Kind == yaml.SequenceNode {
				for _, author := range v.Content {
					if author.Kind == yaml.ScalarNode && author.Tag == "!!str" {
						add(&m.Authors, plain(author.Value))
					}
				}
			}
		case "api-version":
			if scalar != "" {
				hint(m, key, "declared_api_lower_bound", scalar)
				add(&m.Warnings, "Plugin api-version is an API baseline, not an exact Minecraft compatibility declaration; confirm supported versions manually")
			}
		}
	}
	return nil
}

// Known stable format-era hints are deliberately NOT placed in mc_versions.
// Sources: minecraft.wiki/w/Pack_format and Java_Edition_1.21. This small table
// is intentionally incomplete; unlisted/new/snapshot formats remain unknown.
var stableFormatHints = map[string]map[int]string{
	"datapack":     {15: "1.20-1.20.1", 18: "1.20.2", 26: "1.20.3-1.20.4", 41: "1.20.5-1.20.6", 48: "1.21-1.21.1"},
	"resourcepack": {15: "1.20-1.20.1", 18: "1.20.2", 22: "1.20.3-1.20.4", 32: "1.20.5-1.20.6", 34: "1.21-1.21.1"},
}

func (a archive) packCompatibility(m *domain.Metadata) {
	data, err := a.read("pack.mcmeta", maxMetadata)
	if err != nil || len(data) == 0 {
		return
	}
	var d map[string]any
	if json.Unmarshal(data, &d) != nil {
		return
	}
	p := object(d["pack"])
	m.Compatibility.PackFormat = p["pack_format"]
	m.Compatibility.SupportedFormats = p["supported_formats"]
	if p["min_format"] != nil || p["max_format"] != nil {
		hint(m, "pack.mcmeta", "declared_pack_format_range", fmt.Sprint(p["min_format"])+" - "+fmt.Sprint(p["max_format"]))
	}
	if p["supported_formats"] != nil {
		b, _ := json.Marshal(p["supported_formats"])
		hint(m, "pack.mcmeta", "declared_pack_format_range", string(b))
	}
	if format, ok := p["pack_format"].(float64); ok {
		hint(m, "pack.mcmeta", "pack_format", fmt.Sprint(format))
		if mapped := stableFormatHints[m.Type][int(format)]; format == float64(int(format)) && mapped != "" {
			hint(m, "https://minecraft.wiki/w/Pack_format", "format_era_not_compatibility", mapped)
		}
	}
	add(&m.Warnings, "Pack formats identify serialization formats, not guaranteed game compatibility; confirm supported Minecraft versions manually")
}

var placeholders = regexp.MustCompile(`\$\{[^}]*\}|\{\{[^}]*\}\}|@[^@\s]+@`)

func finalizeCompatibility(m *domain.Metadata) {
	m.Compatibility.RequiresConfirmation = true
	if m.Compatibility.Sources == nil {
		m.Compatibility.Sources = []string{}
	}
	if m.Compatibility.Hints == nil {
		m.Compatibility.Hints = []domain.CompatibilityHint{}
	}
	if placeholders.MatchString(m.Version) {
		add(&m.Warnings, "Unresolved release version placeholder; enter the actual release version manually")
		m.Version = ""
	}
	filtered := []string{}
	for _, value := range m.MCVersions {
		if placeholders.MatchString(value) {
			hint(m, "archive", "unresolved_game_version", value)
			add(&m.Warnings, "Unresolved Minecraft version placeholder; set supported versions manually")
			continue
		}
		if normalized, ok := domain.NormalizeCompatibility([]string{value}, false); ok {
			for _, item := range normalized {
				add(&filtered, item)
			}
		} else {
			add(&m.Warnings, "Ignored invalid Minecraft version declaration; confirm supported versions manually")
		}
	}
	m.MCVersions = filtered
	if len(m.MCVersions) == 0 && len(m.Compatibility.Hints) == 0 {
		hint(m, "archive", "missing_game_version", "No explicit Minecraft compatibility declaration was found")
	}
}
