package domain

import "testing"

func TestCanonicalReleaseAndFilename(t *testing.T) {
	if CanonicalReleaseKey(" V1.0 ") != CanonicalReleaseKey("v1.0") || CanonicalReleaseKey("caf\u00e9.jar") != CanonicalReleaseKey("CAFE\u0301.JAR") {
		t.Fatal("canonical equality lost")
	}
	for _, name := range []string{"../a.jar", "a\\b.jar", "a.jar ", " a.jar", "NUL.jar", "COM1.zip", "a\x00.jar", "a.jar.", "a:stream.jar", "a\u202e.jar"} {
		if _, ok := NormalizeFilename(name); ok {
			t.Fatalf("unsafe filename accepted %q", name)
		}
	}
	if v, ok := NormalizeReleaseVersion(" 1.0 "); !ok || v != "1.0" {
		t.Fatal(v, ok)
	}
	for _, v := range []string{"", "\x00", "1.0\n2.0"} {
		if _, ok := NormalizeReleaseVersion(v); ok {
			t.Fatalf("unsafe version accepted %q", v)
		}
	}
}
func TestCompatibilityValidation(t *testing.T) {
	for _, v := range []string{"1.21.1", ">=1.20 <1.22", "[1.20,1.22)", "~1.21 || 1.20.6", "24w14a"} {
		if _, ok := NormalizeCompatibility([]string{v}, false); !ok {
			t.Fatalf("valid range rejected %q", v)
		}
	}
	for _, v := range []string{"", " 1.20", "1.20\n", "<script>", "${minecraft_version}"} {
		if _, ok := NormalizeCompatibility([]string{v}, false); ok {
			t.Fatalf("invalid version accepted %q", v)
		}
	}
	if _, ok := NormalizeCompatibility([]string{"unknown-loader"}, true); ok {
		t.Fatal("unknown loader accepted")
	}
}
