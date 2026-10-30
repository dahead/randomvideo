# Roadmap

Decision ledger for the improvements agreed on 2026-10-30. Keys named
below are provisional until item 16 (unified key scheme) is settled.

## Locked

1. Footer key hint: `SPC:random` as first entry; hidden by default,
   toggled with a key (provisional: `i`); not persisted.
2. Random pool: videos only by default. Config field `random_pool`:
   `videos` (default), `images`, `all`.
3. Random without repetition, per directory. A new round starts when
   every file has been drawn, or on a reset key (provisional: `Ctrl+n`).
4. Random open moves the cursor to the drawn file.
5. Random history: a popup of the last drawn files (Enter opens, j/k
   select; provisional key `p`) and a key that reopens the last one
   (provisional: `P`). Length from config `random_history_len`
   (default 20); session only, not persisted.

Order: item 16 is decided first, then 1–5 are built with its keys.

## Open

6. Filter `/` also matches the subdirectory path.
7. Persist sort and grouping mode.
8. Sort by file size and by video duration.
9. Multi-select for delete / move.
10. Folder colour in the text-only grid (`renderGridText`).
11. Separator line with the folder name at the start of each group block.
12. Tidy the help overlay (`legacy` F-key block).
13. Negative `inflight_total` in `loop_heartbeat` — counter bug in
    `internal/genqueue`.
14. `first_tile` benchmarks (cold / warm cache, large directory).
15. Split `render.go` (1575 LOC), `app.go` (705), `keys.go` (691)
    below 600 LOC each.
16. Unified, logical key scheme: no mix of Ctrl / Alt / Shift / Space /
    F-keys without a rule; as simple and consistent as possible.
