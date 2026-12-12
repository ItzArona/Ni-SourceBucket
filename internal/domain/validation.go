package domain

import (
	"errors"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// ReleaseConflict describes a project-scoped collision, never a game-version clash.
type ReleaseConflict struct{ Code string }

func (e *ReleaseConflict) Error() string { return e.Code }

func ConflictCode(err error) string {
	var conflict *ReleaseConflict
	if errors.As(err, &conflict) {
		return conflict.Code
	}
	return ""
}

// CanonicalReleaseKey makes case and canonically equivalent Unicode compare alike.
func CanonicalReleaseKey(value string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFC.String(strings.TrimSpace(value))))
}

func NormalizeReleaseVersion(value string) (string, bool) {
	value = norm.NFC.String(strings.TrimSpace(value))
	return value, ValidLabel(value, 100)
}

func ValidLabel(value string, limit int) bool {
	if value == "" || len(value) > limit || !utf8.ValidString(value) || value != strings.TrimSpace(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return false
		}
	}
	return true
}

func NormalizeFilename(value string) (string, bool) {
	value = norm.NFC.String(value)
	if !ValidLabel(value, 240) || strings.ContainsAny(value, "/\\:<>\"|?*") || strings.HasSuffix(value, ".") {
		return "", false
	}
	base := strings.ToLower(strings.SplitN(value, ".", 2)[0])
	if base == "con" || base == "prn" || base == "aux" || base == "nul" || (len(base) == 4 && (strings.HasPrefix(base, "com") || strings.HasPrefix(base, "lpt")) && base[3] >= '1' && base[3] <= '9') {
		return "", false
	}
	switch strings.ToLower(path.Ext(value)) {
	case ".jar", ".zip", ".mrpack":
		return value, true
	}
	return "", false
}

func validCompatibilityDeclaration(value string) bool {
	if value == "" {
		return false
	}
	hasDigit := false
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case c == '<' || c == '>':
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', strings.ContainsRune("._-*+~^=!|,()[] ", rune(c)):
		default:
			return false
		}
		if c == '<' || c == '>' {
			j := i + 1
			if j < len(value) && value[j] == '=' {
				j++
			}
			for j < len(value) && value[j] == ' ' {
				j++
			}
			if j == len(value) || value[j] < '0' || value[j] > '9' {
				return false
			}
		}
	}
	return hasDigit || value == "*"
}

var SupportedLoaders = []string{"fabric", "quilt", "forge", "neoforge", "liteloader", "rift", "spigot", "paper", "bukkit", "purpur", "folia", "velocity", "bungeecord", "waterfall", "vanilla", "optifine", "iris", "canvas"}

// NormalizeCompatibility preserves ranges verbatim; it never expands them into guesses.
func NormalizeCompatibility(values []string, loaders bool) ([]string, bool) {
	limit, length := 128, 200
	if loaders {
		limit, length = 16, 100
	}
	if len(values) > limit {
		return nil, false
	}
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		if loaders {
			value = strings.ToLower(value)
		}
		if !ValidLabel(value, length) || strings.ContainsAny(value, "<>{}\"\\") && loaders {
			return nil, false
		}
		if !loaders && (!validCompatibilityDeclaration(value) || strings.Contains(value, "${") || strings.Contains(value, "{{")) {
			return nil, false
		}
		if loaders {
			known := false
			for _, loader := range SupportedLoaders {
				if value == loader {
					known = true
					break
				}
			}
			if !known {
				return nil, false
			}
		}
		key := CanonicalReleaseKey(value)
		if !seen[key] {
			out = append(out, value)
			seen[key] = true
		}
	}
	return out, true
}
