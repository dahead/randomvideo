package app

import (
	"image"
	"sync"

	"randomvideo/internal/hd"
	"randomvideo/internal/logger"
	"randomvideo/internal/thumb"
)

// hdState holds the cached HD-preview rendering bits for the current
// selection. Recomputed on selection change so the renderer stays cheap.
type hdState struct {
	mu       sync.Mutex
	protocol hd.Protocol
	detected bool
	detectErr error

	// What we have prepared for the currently focused file.
	currentPath string
	currentImg  image.Image
	loadErr     error
}

var hdSt hdState

// detectProtocol lazily detects the terminal's inline-image protocol once and
// caches the result.
func (a *App) detectProtocol() (hd.Protocol, error) {
	hdSt.mu.Lock()
	defer hdSt.mu.Unlock()
	if !hdSt.detected {
		hdSt.protocol, hdSt.detectErr = hd.Detect()
		hdSt.detected = true
		logger.Logf("hd protocol: %s err=%v", hdSt.protocol, hdSt.detectErr)
	}
	return hdSt.protocol, hdSt.detectErr
}

// enterHDPreview transitions into HD preview mode, eagerly detecting the
// terminal protocol so we can show a clear error before consuming the screen.
func (a *App) enterHDPreview() {
	if a.cursor < 0 || a.cursor >= len(a.files) {
		return
	}
	proto, err := a.detectProtocol()
	a.prevMode = a.mode
	a.mode = modeHDPreview
	a.hdProtocol = proto.String()
	a.hdError = ""
	if err != nil {
		a.hdError = err.Error()
		return
	}
	a.refreshHDPreview()
}

// refreshHDPreview prepares the image for the currently focused file and
// reuses it across renders until the selection changes.
func (a *App) refreshHDPreview() {
	hdSt.mu.Lock()
	defer hdSt.mu.Unlock()

	if a.cursor < 0 || a.cursor >= len(a.files) {
		hdSt.currentPath = ""
		hdSt.currentImg = nil
		hdSt.loadErr = nil
		return
	}
	target := a.files[a.cursor].Path
	if target == hdSt.currentPath && hdSt.currentImg != nil {
		return
	}

	hdPath, err := thumb.Generate(target, a.cfg, 1280)
	if err != nil {
		hdSt.currentPath = target
		hdSt.currentImg = nil
		hdSt.loadErr = err
		return
	}
	img, err := hd.LoadImage(hdPath)
	hdSt.currentPath = target
	hdSt.currentImg = img
	hdSt.loadErr = err
}

// exitHDPreview returns to the previous mode and cleans up any kitty images.
func (a *App) exitHDPreview() {
	a.mode = a.prevMode
	a.hdError = ""

	if hdSt.protocol == hd.ProtoKitty {
		// Full data wipe (d=A) to free the large preview image; the
		// grid's residency tracking is void afterwards, so the next
		// grid paint re-transmits its tiles.
		a.t.WriteString(hd.KittyDeleteAll())
		a.sentImages = nil
	}
}

// hdImage returns the prepared image and any pending error for the current
// focus, used by the renderer.
func (a *App) hdImage() (image.Image, error) {
	hdSt.mu.Lock()
	defer hdSt.mu.Unlock()
	return hdSt.currentImg, hdSt.loadErr
}
