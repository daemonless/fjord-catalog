package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyIconSanitizesSVGDoctype(t *testing.T) {
	dir := t.TempDir()

	// Public DOCTYPE declaration (Affinity / Inkscape / Corel export).
	srcPublic := filepath.Join(dir, "public.svg")
	dstPublic := filepath.Join(dir, "out-public.svg")
	inPublic := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!DOCTYPE svg PUBLIC \"-//W3C//DTD SVG 1.1//EN\" \"http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd\">\n<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 16 16\"><rect width=\"16\" height=\"16\"/></svg>\n"
	if err := os.WriteFile(srcPublic, []byte(inPublic), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyIcon(srcPublic, dstPublic, "sample"); err != nil {
		t.Fatal(err)
	}
	gotPublic, err := os.ReadFile(dstPublic)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToUpper(string(gotPublic)), "<!DOCTYPE") {
		t.Fatalf("DOCTYPE not stripped: %s", gotPublic)
	}
	if !strings.Contains(string(gotPublic), "<svg ") {
		t.Fatalf("SVG root missing after strip: %s", gotPublic)
	}

	// Internal DTD subset with ENTITY declaration.
	srcSubset := filepath.Join(dir, "subset.svg")
	dstSubset := filepath.Join(dir, "out-subset.svg")
	inSubset := "<!DOCTYPE svg [\n  <!ENTITY x \"y\">\n]>\n<svg xmlns=\"http://www.w3.org/2000/svg\"/>\n"
	if err := os.WriteFile(srcSubset, []byte(inSubset), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyIcon(srcSubset, dstSubset, "subset"); err != nil {
		t.Fatal(err)
	}
	gotSubset, err := os.ReadFile(dstSubset)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotSubset) != "<svg xmlns=\"http://www.w3.org/2000/svg\"/>\n" {
		t.Fatalf("unexpected subset output: %q", gotSubset)
	}

	// Plain SVG without DOCTYPE stays byte-identical.
	srcPlain := filepath.Join(dir, "plain.svg")
	dstPlain := filepath.Join(dir, "out-plain.svg")
	inPlain := []byte("<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 24 24\"/>\n")
	if err := os.WriteFile(srcPlain, inPlain, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyIcon(srcPlain, dstPlain, "plain"); err != nil {
		t.Fatal(err)
	}
	gotPlain, err := os.ReadFile(dstPlain)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotPlain, inPlain) {
		t.Fatalf("plain SVG altered: got %q, want %q", gotPlain, inPlain)
	}

	// Non-SVG icons (PNG) are copied byte-identical.
	srcPNG := filepath.Join(dir, "logo.png")
	dstPNG := filepath.Join(dir, "out.png")
	inPNG := []byte("\x89PNG\r\n\x1a\n<!DOCTYPE not-an-svg>")
	if err := os.WriteFile(srcPNG, inPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyIcon(srcPNG, dstPNG, "pngapp"); err != nil {
		t.Fatal(err)
	}
	gotPNG, err := os.ReadFile(dstPNG)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotPNG, inPNG) {
		t.Fatalf("PNG bytes altered")
	}
}
