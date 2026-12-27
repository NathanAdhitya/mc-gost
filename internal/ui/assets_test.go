package ui

import (
	"io"
	"strings"
	"testing"
)

func TestEmbeddedAssets(t *testing.T) {
	f, err := Assets().Open("index.html")
	if err != nil {
		t.Fatalf("index.html: %v", err)
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "mc-gost") {
		t.Fatal("index.html does not look like the app")
	}
	for _, name := range []string{"app.js", "override-schema.js", "ui-utils.js", "style.css", "bindings/mc-gost/internal/ui/index.js"} {
		f, err := Assets().Open(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		f.Close()
	}
}
