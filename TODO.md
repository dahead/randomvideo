# TODO

- Cyberpunk look extends to grid + thumbnails: yellow cell-borders,
  cyan invert for the selected cell, double-line frame around the
  thumbnail.
- Progressive thumbnails: when the requested bucket is not cached
  yet, fall back to the next-smaller cached bucket as a low-res
  placeholder. Zero extra memory — just an alternate cache lookup
  before scheduling the encode.
- Live cache-phase counter in the UI ("encoding 12/80") so the user
  sees that work is happening between scan_done and the first
  visible thumbnail.
