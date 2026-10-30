package theme

// builtinOrder is the order built-in themes are listed in.
var builtinOrder = []string{"default", "catppuccin-mocha", "gruvbox-dark", "nord", "solarized-dark"}

// builtins are compiled in and never exist as files. Each maps the same
// roles: error is the palette's magenta / purple tone, pending its red.
var builtins = map[string]Theme{
	// The xterm-256 colours rv used before themes existed.
	"default": mustTheme(
		"#ffff00", "#00ffff", "#8a8a8a", "#ff00ff", "#00ff00", "#ff0000",
		"#00afff", "#00ff00", "#ff8700", "#af87ff", "#00ffff", "#d78700", "#87ff87", "#87d7ff",
	),
	"catppuccin-mocha": mustTheme(
		"#f9e2af", "#89dceb", "#9399b2", "#f5c2e7", "#a6e3a1", "#f38ba8",
		"#89b4fa", "#a6e3a1", "#fab387", "#cba6f7", "#94e2d5", "#f2cdcd", "#b4befe", "#74c7ec",
	),
	"gruvbox-dark": mustTheme(
		"#fabd2f", "#8ec07c", "#928374", "#d3869b", "#b8bb26", "#fb4934",
		"#83a598", "#b8bb26", "#fe8019", "#b16286", "#8ec07c", "#d79921", "#689d6a", "#458588",
	),
	"nord": mustTheme(
		"#ebcb8b", "#88c0d0", "#616e88", "#b48ead", "#a3be8c", "#bf616a",
		"#81a1c1", "#a3be8c", "#d08770", "#b48ead", "#8fbcbb", "#5e81ac", "#88c0d0", "#d8dee9",
	),
	"solarized-dark": mustTheme(
		"#b58900", "#2aa198", "#586e75", "#d33682", "#859900", "#dc322f",
		"#268bd2", "#859900", "#cb4b16", "#6c71c4", "#2aa198", "#93a1a1", "#657b83", "#eee8d5",
	),
}

// mustTheme builds a built-in theme from accent, secondary, muted,
// error, done, pending and the folder colours. The values are
// constants, so a bad one is a programming error caught by the tests.
func mustTheme(hex ...string) Theme {
	c := make([]RGB, len(hex))
	for i, h := range hex {
		v, err := ParseHex(h)
		if err != nil {
			panic(err)
		}
		c[i] = v
	}
	return Theme{
		Accent: c[0], Secondary: c[1], Muted: c[2],
		Error: c[3], Done: c[4], Pending: c[5],
		Folders: c[6:],
	}
}
