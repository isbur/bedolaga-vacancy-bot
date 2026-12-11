package web

import (
	"strings"
	"testing"
)

func TestShellIsEmbedded(t *testing.T) {
	for _, name := range []string{
		"static/index.html",
		"static/app.js",
		"static/app.css",
		"static/sw.js",
		"static/manifest.webmanifest",
		"static/icon-192.png",
		"static/icon-512.png",
	} {
		info, err := Static.Open(name)
		if err != nil {
			t.Fatal(name, err)
		}
		stat, err := info.Stat()
		_ = info.Close()
		if err != nil || stat.Size() == 0 {
			t.Fatalf("%s empty", name)
		}
	}
}

func TestUnselectControlIsInTheShell(t *testing.T) {
	js, err := Static.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	body := string(js)
	for _, needle := range []string{"Убрать из отобранных", "/unselect", "В отобранные"} {
		if !strings.Contains(body, needle) {
			t.Fatalf("shell missing %q", needle)
		}
	}
	sw, err := Static.ReadFile("static/sw.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sw), `const CACHE = "bedolaga-shell-v4"`) {
		t.Fatal("service worker cache was not bumped")
	}
}
