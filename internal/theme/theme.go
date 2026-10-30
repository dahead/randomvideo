// Package theme loads rv's colour themes: built-in ones compiled into
// the binary and user ones from ~/.config/rv/themes/<name>.json.
package theme

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"randomvideo/internal/config"
)

// RGB is one truecolor value.
type RGB struct{ R, G, B uint8 }

// Theme is the full set of colours the renderer uses.
type Theme struct {
	Accent    RGB   // frames, selection, highlights
	Secondary RGB   // section headings, footer
	Muted     RGB   // hints, paths
	Error     RGB   // errors, delete confirm
	Done      RGB   // marks, status LED finished
	Pending   RGB   // status LED not started
	Folders   []RGB // subdirectory frames and names
}

// Ref identifies a theme: a built-in one or a user file of that name.
// Both may exist under the same name.
type Ref struct {
	Name    string
	Builtin bool
}

// Label is the name as shown to the user; built-ins carry "(INT)".
func (r Ref) Label() string {
	if r.Builtin {
		return r.Name + " (INT)"
	}
	return r.Name
}

// ErrUnknown is returned when a theme does not exist.
var ErrUnknown = errors.New("unknown theme")

// ParseHex parses "#rrggbb".
func ParseHex(s string) (RGB, error) {
	if len(s) != 7 || s[0] != '#' {
		return RGB{}, fmt.Errorf("%q is not #rrggbb", s)
	}
	v, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return RGB{}, fmt.Errorf("%q is not #rrggbb", s)
	}
	return RGB{uint8(v >> 16), uint8(v >> 8), uint8(v)}, nil
}

// List returns every available theme: built-ins first in their fixed
// order, then the user files sorted by name.
func List() []Ref {
	refs := make([]Ref, 0, len(builtinOrder))
	for _, name := range builtinOrder {
		refs = append(refs, Ref{Name: name, Builtin: true})
	}
	entries, _ := os.ReadDir(config.ThemesDir())
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			files = append(files, strings.TrimSuffix(e.Name(), ".json"))
		}
	}
	sort.Strings(files)
	for _, name := range files {
		refs = append(refs, Ref{Name: name})
	}
	return refs
}

// Exists reports whether ref names an available theme.
func Exists(ref Ref) bool {
	if ref.Builtin {
		_, ok := builtins[ref.Name]
		return ok
	}
	st, err := os.Stat(filePath(ref.Name))
	return err == nil && !st.IsDir()
}

// Default returns the built-in default theme.
func Default() Theme { return builtins[config.DefaultTheme] }

// Load returns the theme ref names. A user file's missing or invalid
// fields fall back to the default theme and are reported as warnings.
// An unknown theme returns the default theme and ErrUnknown.
func Load(ref Ref) (Theme, []string, error) {
	if ref.Builtin {
		t, ok := builtins[ref.Name]
		if !ok {
			return Default(), nil, fmt.Errorf("%w: %s", ErrUnknown, ref.Label())
		}
		return t, nil, nil
	}
	data, err := os.ReadFile(filePath(ref.Name))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = fmt.Errorf("%w: %s", ErrUnknown, ref.Label())
		}
		return Default(), nil, err
	}
	t, warnings, err := parse(data)
	return t, warnings, err
}

func filePath(name string) string {
	return filepath.Join(config.ThemesDir(), name+".json")
}

// themeFile is the on-disk JSON shape.
type themeFile struct {
	Accent    *string  `json:"accent"`
	Secondary *string  `json:"secondary"`
	Muted     *string  `json:"muted"`
	Error     *string  `json:"error"`
	Done      *string  `json:"done"`
	Pending   *string  `json:"pending"`
	Folders   []string `json:"folders"`
}

// parse decodes a theme file over the default theme. Invalid JSON is an
// error; a missing or invalid field is a warning and keeps the default.
func parse(data []byte) (Theme, []string, error) {
	t := Default()
	var f themeFile
	if err := json.Unmarshal(data, &f); err != nil {
		return t, nil, fmt.Errorf("parse theme: %w", err)
	}
	var warnings []string
	fields := []struct {
		name string
		val  *string
		dst  *RGB
	}{
		{"accent", f.Accent, &t.Accent},
		{"secondary", f.Secondary, &t.Secondary},
		{"muted", f.Muted, &t.Muted},
		{"error", f.Error, &t.Error},
		{"done", f.Done, &t.Done},
		{"pending", f.Pending, &t.Pending},
	}
	for _, fd := range fields {
		if fd.val == nil {
			warnings = append(warnings, fd.name+": missing")
			continue
		}
		c, err := ParseHex(*fd.val)
		if err != nil {
			warnings = append(warnings, fd.name+": "+err.Error())
			continue
		}
		*fd.dst = c
	}
	var folders []RGB
	for i, s := range f.Folders {
		c, err := ParseHex(s)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("folders[%d]: %v", i, err))
			continue
		}
		folders = append(folders, c)
	}
	if len(folders) > 0 {
		t.Folders = folders
	} else {
		warnings = append(warnings, "folders: no valid colour")
	}
	return t, warnings, nil
}
