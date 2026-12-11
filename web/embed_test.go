package web

import (
	"bytes"
	"strings"
	"testing"
)

func TestEmbeddedIconsAreRealImages(t *testing.T) {
	ico, err := FS.ReadFile("tray.ico")
	if err != nil || !bytes.HasPrefix(ico, []byte{0, 0, 1, 0}) {
		t.Fatalf("tray.ico is missing or not an ICO file: %v", err)
	}
	png, err := FS.ReadFile("tray.png")
	if err != nil || !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("tray.png is missing or not a PNG: %v", err)
	}
	svg, err := FS.ReadFile("icon.svg")
	if err != nil || !strings.Contains(string(svg), "<svg") {
		t.Fatalf("icon.svg is missing: %v", err)
	}
}

func TestPageLinksOnlyToEmbeddedFiles(t *testing.T) {
	html, err := FS.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"icon.svg", "app.js", "style.css", "fonts.css"} {
		if !strings.Contains(string(html), `"`+f+`"`) {
			t.Errorf("index.html does not reference %s", f)
		}
		if _, err := FS.ReadFile(f); err != nil {
			t.Errorf("%s is referenced but not embedded: %v", f, err)
		}
	}
}
