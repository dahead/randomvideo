# TODO

- Keep the UI fully responsive while the cache fills. The renderer must
  never decode/compose/encode images on the UI goroutine; all heavy
  work runs in the background generator/encoder pool, and the render
  pass only emits already-cached escape strings.
