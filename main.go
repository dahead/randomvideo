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
	cfg := config.Load()

	var rootPath string
	if len(os.Args) > 1 {
		rootPath = os.Args[1]
		if _, err := os.Stat(rootPath); os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "Error: path does not exist: %s\n", rootPath)
			os.Exit(1)
		}
		if abs, err := filepath.Abs(rootPath); err == nil {
			rootPath = abs
		}
		config.AddLastDir(rootPath)
	}
	logger.Logf("main: rootPath=%q (from-arg=%v)", rootPath, rootPath != "")

	if err := app.Run(rootPath, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		logger.Logf("fatal: %v", err)
		os.Exit(1)
	}
}
