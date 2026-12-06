package assets

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// A browser refuses to draw an SVG that is not well-formed XML, and the tab
// then shows the generic globe with nothing in the console to say why. The
// usual cause is a "--" inside a comment, which XML forbids.
func TestPublicSVGsAreWellFormedXML(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "..", "web", "console", "public", "*.svg"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no SVGs found under web/console/public (err=%v)", err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		dec := xml.NewDecoder(bytes.NewReader(raw))
		for {
			_, err := dec.Token()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Errorf("%s is not well-formed XML: %v", filepath.Base(f), err)
				break
			}
		}
	}
}
