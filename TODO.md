# TODO

## Open

- **Idle re-encode at higher quality.** The DoD says: when nothing
  needs doing, replace the sub-bucket stills with the optimal-bucket
  ones already on disk, and replace the optimal stills with GIFs. The
  current ladder upgrades on demand (when the user looks at a cell)
  but doesn't re-walk the directory in idle to push everyone to the
  best available level.
- **Viewport-switch should drop stale jobs.** When the user scrolls,
  the previous viewport's PriVisible jobs sit in front of the new
  viewport's jobs in the FIFO queue. New viewport waits for stale
  work. Tag each job with a viewport-version and have workers skip
  jobs whose version has been superseded.
- **Cyberpunk look on the grid itself.** Yellow cell borders, cyan
  invert for the selected cell, double-line frame around each
  thumbnail. Currently the cell area is just a bare image + label.
- **Konsole 25.04+ live verification.** Documented as kitty-capable
  by the rasterm + Konsole release notes; nobody has actually opened
  rv in it.
- **Cleanup obsolete config field.** `grid_zoom` is still parsed but
  has no effect — cell height is derived from `grid_rows`. Drop after
  a few releases so old configs continue to load cleanly.
- **Cleanup orphan helpers.** `app.openManager()` is no longer wired
  to a hotkey (F6 took its slot for GIF toggle); decide whether to
  re-expose via overlay or delete.
- **Tests.** Pool / renderer have zero unit tests. APC parser has 4.
  Cover at minimum:
    - Pool dedup (same path × bucket scheduled twice → single job).
    - Pool priority order (gif visible drains before gif look-ahead).
    - Cache eviction (over-cap → oldest deleted).
    - emittedCells ladder (qNone → qTileSub → qTileOpt → qAnim,
      never downgrades).

## Done in current line of work

See `BUGS.md` for the chronological "what was broken, what's fixed"
history with commit hashes.
