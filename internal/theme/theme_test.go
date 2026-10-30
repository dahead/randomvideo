package theme

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestParseHex(t *testing.T) {
	if c, err := ParseHex("#0a10ff"); err != nil || c != (RGB{10, 16, 255}) {
		t.Errorf("ParseHex(#0a10ff) = %v, %v", c, err)
	}
	for _, bad := range []string{"", "0a10ff", "#0a10f", "#0a10fg", "#0a10ff0"} {
		if _, err := ParseHex(bad); err == nil {
			t.Errorf("ParseHex(%q) accepted", bad)
		}
	}
}

func TestBuiltinsComplete(t *testing.T) {
	if len(builtinOrder) != len(builtins) {
		t.Fatalf("builtinOrder has %d names, builtins %d", len(builtinOrder), len(builtins))
	}
	for _, name := range builtinOrder {
		th, ok := builtins[name]
		if !ok {
			t.Errorf("%s listed but not defined", name)
		}
		if len(th.Folders) != 8 {
			t.Errorf("%s: %d folder colours, want 8", name, len(th.Folders))
		}
	}
}

func TestParseFallsBackPerField(t *testing.T) {
	data := []byte(`{"accent": "#010203", "muted": "grey", "folders": ["#000001", "bad"]}`)
	th, warnings, err := parse(data)
	if err != nil {
		t.Fatal(err)
	}
	def := Default()
	if th.Accent != (RGB{1, 2, 3}) {
		t.Errorf("accent = %v", th.Accent)
	}
	if th.Muted != def.Muted || th.Secondary != def.Secondary {
		t.Error("invalid / missing fields must keep the default")
	}
	if len(th.Folders) != 1 || th.Folders[0] != (RGB{0, 0, 1}) {
		t.Errorf("folders = %v", th.Folders)
	}
	// secondary, error, done, pending missing; muted and folders[1] invalid.
	if len(warnings) != 6 {
		t.Errorf("warnings = %q, want 6", warnings)
	}
}

func TestFileAndBuiltinShareName(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "rv", "themes")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nord.json"), []byte(`{"accent": "#123456"}`), 0644); err != nil {
		t.Fatal(err)
	}
	refs := List()
	var file, builtin bool
	for _, r := range refs {
		if r.Name == "nord" {
			file = file || !r.Builtin
			builtin = builtin || r.Builtin
		}
	}
	if !file || !builtin {
		t.Fatalf("List() = %v, want both nord entries", refs)
	}
	fromFile, _, err := Load(Ref{Name: "nord"})
	if err != nil || fromFile.Accent != (RGB{0x12, 0x34, 0x56}) {
		t.Errorf("file nord: %v, %v", fromFile.Accent, err)
	}
	if b, _, _ := Load(Ref{Name: "nord", Builtin: true}); b.Accent == fromFile.Accent {
		t.Error("built-in nord must not read the file")
	}
	if _, _, err := Load(Ref{Name: "missing"}); !errors.Is(err, ErrUnknown) {
		t.Errorf("missing file: err = %v, want ErrUnknown", err)
	}
}
