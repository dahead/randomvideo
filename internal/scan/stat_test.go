package scan

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStatFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f.mp4")
	if err := os.WriteFile(p, make([]byte, 1234), 0o644); err != nil {
		t.Fatal(err)
	}
	size, mod, created, ok := statFile(p)
	if !ok || size != 1234 || mod.IsZero() || created.IsZero() {
		t.Fatalf("got size=%d mod=%v created=%v ok=%v", size, mod, created, ok)
	}
	if _, _, _, ok := statFile(p + ".missing"); ok {
		t.Error("missing file reported ok")
	}
}
