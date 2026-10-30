# Roadmap

Decision ledger for the improvements agreed on 2026-10-30.

## Done

Items 1–17 were built on 2026-10-30.

1. Footer key hint: `SPC:random` as first entry; hidden by default,
   toggled with `i`; persisted since item 7.
2. Random pool: videos only by default. Config field `random_pool`:
   `videos` (default), `images`, `all`.
3. Random without repetition, per directory. A new round starts when
   every file has been drawn, or on `u`.
4. Random open moves the cursor to the drawn file.
5. Random history: `p` opens a popup of the last drawn files (arrows
   select, Enter opens), `P` reopens the last one. Length from config
   `random_history_len` (default 20); session only, not persisted.
   New round: `u` (Shift+Space was rejected: it needs the kitty
   keyboard protocol in report-all-keys mode, which also turns Ctrl+c
   into an escape code and breaks the emergency exit).
6. Filter: plain text matches file names; `//text` matches the
   subdirectory path.
7. Persist globally in config.json: sort, grouping, grid / list, grid
   columns and rows, key hint line, GIF on/off. Saved on every change.
8. One key per sort criterion, lower case ascending, upper case
   descending: `n` name, `m` modified, `c` created (statx birth time,
   falls back to mtime), `s` size. Sort by video length was dropped.
   Grouping moved to `d` / `D` (same key again: off), directories to
   `o` / `O`.
9. Multi-select: Insert (alias `t`) marks / unmarks and moves on;
   Del / Shift+Del act on all marked files, else on the selected one;
   Esc clears marks before the filter. Move, copy and opening several
   files together were dropped.
10. Text-only grid: subdirectory file names in their folder colour;
    marks shown as in the image grid.
11. Folder separators while grouping is on: each block starts on a new
    grid row with the folder name in its top border line; the list
    gets a header line per block. Config `folder_separators` (default
    on).
12. Help overlay: the `legacy` F-key block is gone (part of 16).
13. Negative `inflight_total`: a job running at its old priority and
    its promoted copy both ran (double ffmpeg / encode, double
    decrement). Workers now claim a job atomically (`claimJob`), running
    jobs are not promoted, and the finish bookkeeping reads the current
    priority before deleting the entry (view-inflight counters no
    longer leak after a promotion). Replay with 120 videos and fast
    paging: old build min −20 / −17, fixed build min 0.
14. `scripts/bench-first-tile.sh` measures first_tile on a cold and a
    warm cache; results in `docs/benchmarks.md`.
15. Split the files over 600 lines (pure moves, verified line-identical):
    render.go → render, render_grid, render_list, render_modals,
    overlay, schedule; app.go → app, scanflow; keys.go → keys, nav;
    genqueue.go → genqueue, ffstage, encstage, lru.
16. Unified key scheme (see below).
17. `startup_dir`: `picker` (default), `last` or a fixed path; used when
    rv starts without a directory argument.

### Key scheme

Principle: when the keyboard has a dedicated key whose meaning matches
the action (Enter, Del, Space, Esc, arrows, Home/End, PgUp/PgDn, F1,
F5, F11), that key is used. Letters only where no such key exists:
lower case = action, upper case = a variant of the same action. No Ctrl
or Alt, except `Ctrl+c` as emergency exit and `Shift+Del` (the file
manager convention for permanent delete). Every action has exactly one
key; extra keys are aliases, declared in one table in code.

Browse mode:

| Key | Action | Alias |
|---|---|---|
| Arrows | move | |
| Home / End | first / last file | |
| PgUp / PgDn | page | |
| Enter | open | |
| Del | move to trash (confirm) | |
| Shift+Del | delete permanently (confirm) | |
| Insert | mark / unmark, then next file | t |
| Space | random file | |
| u | new random round | |
| p / P | random history popup / reopen last | |
| / | filter | |
| n / N | sort by name asc / desc | |
| m / M | sort by modified asc / desc | |
| c / C | sort by created asc / desc | |
| s / S | sort by size asc / desc | |
| d / D | root / subdirectory files first (again: off) | |
| z | shuffle | |
| F5 | rescan | r |
| F11 | fullscreen preview | f |
| o / O | open directory by path / recent directories | |
| a | toggle GIF previews | |
| i | toggle footer key hint | |
| Tab | grid / list | |
| + - | zoom | |
| [ ] | columns | |
| { } | rows | |
| F1 | help overlay | |
| q | quit | |
| Esc | clear filter / close modal | |
| Ctrl+c | emergency exit | |

Removed: F2–F4, F6–F10, F12, `?`, `h j k l`, `g G`, `o`, `x X`, `H`,
`R`, `Shift+arrows`.

Modals: delete confirm Enter/`y` = yes, Esc/`n` = no. Recent
directories: arrows select, Enter opens, Del removes an entry,
Shift+Del clears all, `o` path input, Esc back. Fullscreen preview:
arrows step, Esc or F11 closes. Random history: arrows select, Enter
opens, Esc closes.

## Open

### 18. Themes (decided 2026-10-30, not built)

- A theme sets six role colours and the subdirectory palette. JSON
  fields, values `"#rrggbb"` (truecolor):

  | Field | Today | Used for |
  |---|---|---|
  | `accent` | yellow | frames, selection, highlights |
  | `secondary` | cyan | section headings, footer |
  | `muted` | grey | hints, paths |
  | `error` | magenta | errors, delete confirm |
  | `done` | green | marks, status LED finished |
  | `pending` | red | status LED not started |
  | `folders` | 8 colours | subdirectory frames and names |

- User themes: `~/.config/rv/themes/<name>.json`. A missing or invalid
  field falls back to the `default` value, with a warning in the log.
- Built-in themes exist only inside the binary, never as files:
  `default` (today's colours), `catppuccin-mocha`, `gruvbox-dark`,
  `nord`, `solarized-dark`.
- A file and a built-in theme may share a name; both stay selectable.
- Selection is persisted in `config.json` as `"theme": "<name>"` plus
  `"theme_builtin": true|false`. No entry: built-in `default`.
- Three ways to select, all persisted:
  - `v` opens a popup listing all themes, built-ins marked `(INT)`.
    Arrows select with live preview, Enter applies and saves, Esc
    restores the previous theme.
  - Editing `config.json`.
  - `--theme <name>` (file) / `--builtin-theme <name>` (built-in). An
    unknown name exits with an error that lists the available themes.

### 19. XDG directories (decided 2026-10-30, not built)

`~/.rv_cache` held config and cache together, so deleting the cache
also deleted the config. Split:

- `~/.config/rv/`: `config.json`, `last_dirs.json`, `themes/`.
- `~/.cache/rv/`: thumbnails.

No migration from `~/.rv_cache`; there are no users yet.

