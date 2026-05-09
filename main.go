package main

import (
	"fmt"
	"os"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"randomvideo/internal/config"
	"randomvideo/internal/logger"
	"randomvideo/internal/tui"
)

func main() {
	logger.Init(config.LogPath())

	noThumbs := false
	rootPath := "."
	for _, arg := range os.Args[1:] {
		if arg == "--no-thumbs" {
			noThumbs = true
		} else {
			rootPath = arg
		}
	}

	if _, err := os.Stat(rootPath); os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "Error: path does not exist: %s\n", rootPath)
		os.Exit(1)
	}
	abs, err := filepath.Abs(rootPath)
	if err == nil {
		rootPath = abs
	}

	cfg := config.Load()
	config.AddLastDir(rootPath)
	logger.Logf("main: rootPath=%s noThumbs=%v", rootPath, noThumbs)

	m := tui.New(rootPath, noThumbs, cfg)
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		logger.Logf("fatal: %v", err)
		os.Exit(1)
	}
}
