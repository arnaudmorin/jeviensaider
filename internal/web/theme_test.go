package web

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The dark theme is written twice in app.css: once for a device in dark mode
// (unless the visitor chose light), once for a visitor who chose dark. Both
// blocks must hold the same values.
func TestDarkThemeBlocksMatch(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	s := string(css)
	block := func(sel string) string {
		i := strings.Index(s, sel+" {")
		if i < 0 {
			t.Fatalf("no %s block", sel)
		}
		body := s[i+len(sel)+2:]
		body = body[:strings.Index(body, "}")]
		return strings.Join(strings.Fields(regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body, "")), " ")
	}
	device := block(`:root:not([data-theme="light"])`)
	chosen := block(`:root[data-theme="dark"]`)
	if device == "" || device != chosen {
		t.Errorf("the two dark theme blocks differ:\n%s\n%s", device, chosen)
	}
}

// Every page loads the theme script and has the theme button, hidden until
// the script shows it.
func TestThemeToggle(t *testing.T) {
	e := newEnv(t, Config{})
	c := e.client()
	expect(t, e.get(c, "/"), 200, `/static/theme.js?v=`, `data-theme-toggle`, `aria-label="Thème sombre"`, `hidden`)
	expect(t, e.get(c, "/static/theme.js"), 200, "data-theme")
}
