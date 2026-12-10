package web

import "testing"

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
