package app

// enterHDPreview transitions into the HD preview mode for the selected item.
// Stage 1 displays a placeholder; stage 2 wires the actual image renderer.
func (a *App) enterHDPreview() {
	if a.cursor < 0 || a.cursor >= len(a.files) {
		return
	}
	a.prevMode = a.mode
	a.mode = modeHDPreview
	a.hdError = ""
	a.refreshHDPreview()
}

// refreshHDPreview is invoked when the focused file changes inside HD mode.
// Stage 1 has no actual rendering work to do.
func (a *App) refreshHDPreview() {
	// No-op in stage 1; rasterm wiring lands in stage 2.
}

// exitHDPreview returns to the previous browse mode.
func (a *App) exitHDPreview() {
	a.mode = a.prevMode
	a.hdError = ""
}
