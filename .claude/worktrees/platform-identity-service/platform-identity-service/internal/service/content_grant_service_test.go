package service

import "testing"

func TestNormalizeGrantPath(t *testing.T) {
	cases := map[string]string{
		"/content/java-algorithms/01-giris/02-x.md": "java-algorithms/01-giris/02-x",
		"java-algorithms/01-giris/":                 "java-algorithms/01-giris",
		"  java-algorithms/01-giris  ":              "java-algorithms/01-giris",
	}
	for in, want := range cases {
		got, err := NormalizeGrantPath(in)
		if err != nil || got != want {
			t.Errorf("NormalizeGrantPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "/", "../etc/passwd", "a/../b", "a?b", "a#b"} {
		if _, err := NormalizeGrantPath(bad); err == nil {
			t.Errorf("NormalizeGrantPath(%q) expected error", bad)
		}
	}
}

func TestContentPathFromURI(t *testing.T) {
	if p, ok := ContentPathFromURI("/content/java-algorithms/01-giris/02-x.md?v=1"); !ok || p != "java-algorithms/01-giris/02-x" {
		t.Errorf("content uri mapped to %q, %v", p, ok)
	}
	if p, ok := ContentPathFromURI("/search-index.json"); !ok || p != "search-index.json" {
		t.Errorf("search index mapped to %q, %v", p, ok)
	}
	if _, ok := ContentPathFromURI("/index.html"); ok {
		t.Error("unprotected path must not be mapped")
	}
}
