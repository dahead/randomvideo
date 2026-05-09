package main

import (
	"fmt"
	"os"
	"path/filepath"

	"randomvideo/internal/app"
	"randomvideo/internal/config"
	"randomvideo/internal/logger"
)

func main() {
	logger.Init(config.LogPath())

	rootPath := "."
	for _, arg := range os.Args[1:] {
		rootPath = arg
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
	logger.Logf("main: rootPath=%s", rootPath)

	if err := app.Run(rootPath, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		logger.Logf("fatal: %v", err)
		os.Exit(1)
	}
}
