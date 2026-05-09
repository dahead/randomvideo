package osutil

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// OpenFile launches the OS default handler for the given path
// (xdg-open / open / rundll32). Returns immediately after starting the process.
func OpenFile(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	return cmd.Start()
}

// OpenManager opens the OS file manager focused on the given path.
// On Linux it just opens the parent directory; on macOS/Windows the file
// is highlighted ("reveal in finder" / "select").
func OpenManager(path string) error {
	dir := filepath.Dir(path)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", "/select,", filepath.FromSlash(path))
	case "darwin":
		cmd = exec.Command("open", "-R", path)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	return cmd.Start()
}

// MoveToTrash moves the given file to the OS recycle bin / trash.
// Linux: gio trash (preferred), falls back to trash-put if available.
// macOS: AppleScript Finder "delete" (sends to Trash).
// Windows: PowerShell + VisualBasic FileSystem.DeleteFile with RecycleBin flag.
func MoveToTrash(path string) error {
	switch runtime.GOOS {
	case "windows":
		ps := fmt.Sprintf(
			`Add-Type -AssemblyName Microsoft.VisualBasic; [Microsoft.VisualBasic.FileIO.FileSystem]::DeleteFile('%s','OnlyErrorDialogs','SendToRecycleBin')`,
			escapePSSingleQuote(filepath.FromSlash(path)),
		)
		return exec.Command("powershell", "-NoProfile", "-Command", ps).Run()
	case "darwin":
		script := fmt.Sprintf(
			`tell application "Finder" to delete POSIX file "%s"`,
			path,
		)
		return exec.Command("osascript", "-e", script).Run()
	default:
		if _, err := exec.LookPath("gio"); err == nil {
			return exec.Command("gio", "trash", "--", path).Run()
		}
		if _, err := exec.LookPath("trash-put"); err == nil {
			return exec.Command("trash-put", "--", path).Run()
		}
		return fmt.Errorf("no trash command available (install gio or trash-cli)")
	}
}

// DeletePermanently removes the file from disk without using the trash.
func DeletePermanently(path string) error {
	return os.Remove(path)
}

func escapePSSingleQuote(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r == '\'' {
			out = append(out, '\'', '\'')
			continue
		}
		out = append(out, r)
	}
	return string(out)
}
