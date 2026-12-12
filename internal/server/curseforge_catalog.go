package server

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

//go:embed curseforge_catalog.json
var curseForgeCatalogFiles embed.FS

type curseForgeCatalog struct {
	Game         json.RawMessage   `json:"game"`
	Categories   []json.RawMessage `json:"categories"`
	VersionTypes []json.RawMessage `json:"versionTypes"`
	VersionsV1   []json.RawMessage `json:"versionsV1"`
	VersionsV2   []json.RawMessage `json:"versionsV2"`
}

var (
	curseForgeCatalogOnce sync.Once
	curseForgeCatalogData curseForgeCatalog
	curseForgeCatalogErr  error
)

func loadCurseForgeCatalog() (curseForgeCatalog, error) {
	curseForgeCatalogOnce.Do(func() {
		data, err := curseForgeCatalogFiles.ReadFile("curseforge_catalog.json")
		if err != nil {
			curseForgeCatalogErr = fmt.Errorf("read embedded CurseForge catalog: %w", err)
			return
		}
		if err := json.Unmarshal(data, &curseForgeCatalogData); err != nil {
			curseForgeCatalogErr = fmt.Errorf("decode embedded CurseForge catalog: %w", err)
			return
		}
		for name, value := range map[string]json.RawMessage{
			"game":         curseForgeCatalogData.Game,
			"categories":   mustMarshal(curseForgeCatalogData.Categories),
			"versionTypes": mustMarshal(curseForgeCatalogData.VersionTypes),
			"versionsV1":   mustMarshal(curseForgeCatalogData.VersionsV1),
			"versionsV2":   mustMarshal(curseForgeCatalogData.VersionsV2),
		} {
			if !json.Valid(value) {
				curseForgeCatalogErr = fmt.Errorf("embedded CurseForge catalog has invalid %s data", name)
				return
			}
		}
	})
	return curseForgeCatalogData, curseForgeCatalogErr
}

func mustMarshal(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return data
}

var curseForgeVersionTypesOnce sync.Once
var curseForgeVersionTypesByName map[string]int

func curseForgeVersionTypeID(name string) int {
	curseForgeVersionTypesOnce.Do(func() {
		curseForgeVersionTypesByName = make(map[string]int)
		catalog, err := loadCurseForgeCatalog()
		if err != nil {
			return
		}
		for _, raw := range catalog.VersionsV1 {
			var group struct {
				Type     int      `json:"type"`
				Versions []string `json:"versions"`
			}
			if json.Unmarshal(raw, &group) != nil {
				continue
			}
			for _, value := range group.Versions {
				curseForgeVersionTypesByName[strings.ToLower(value)] = group.Type
			}
		}
	})
	return curseForgeVersionTypesByName[strings.ToLower(name)]
}
