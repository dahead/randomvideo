# Random Video

A terminal‑based media browser that lets you search for, preview, and open image and video files.

## Installation

```bash
# Build the binary
go build -o randomvideo main.go
```

The binary can also be run directly with `go run`.

## Usage

```bash
# Browse a directory
randomvideo /path/to/media

# Disable thumbnails (speeds up initial load)
randomvideo --no-thumbs /path/to/media
```

The first argument is the directory to search. If no directory is supplied the program exits with a usage message.

## Features

* **Search** – Enter a term and press **Enter** to filter files by name.
* **Thumbnail previews** – Videos and images are rendered as ASCII art thumbnails (requires `ffmpeg`/`ffprobe`).
* **Two view modes** – List view (default) shows file name and full path; grid view shows compact thumbnails.
* **Random access** – Shuffle results with **r** or open a random file with **R**.
* **Open file manager** – Press **O** or **Ctrl‑R** to open the current file in the OS file manager.
* **Keyboard navigation** – Arrow keys or `j/k` and `h/l` (grid view).
* **Adjust grid columns** – `-` decreases, `=` increases the number of thumbnails per row.
* **Return to search** – Press **Esc** while in list/grid view.

## Key Bindings

| Key | Action |
|-----|--------|
| **Enter** | In search mode: start search. In list/grid mode: open selected file. |
| **Esc** | Return to search mode. |
| **q** / **Ctrl‑C** | Quit. |
| **Tab** | Toggle between list and grid view. |
| **-** | Decrease grid columns (min 1). |
| **=** | Increase grid columns (max 12). |
| **r** | Shuffle the current results. |
| **R** | Open a random file from the current results. |
| **O** / **Ctrl‑R** | Open the selected file in the system file manager. |
| Arrow keys / **h/j/k/l** | Navigate items (grid view uses `h/l` for left/right). |

## Supported File Types

| Type | Extensions |
|------|------------|
| Video | `.mp4`, `.mkv`, `.avi`, `.mov`, `.wmv`, `.flv` |
| Image | `.jpg`, `.jpeg`, `.png`, `.bmp`, `.webp` |

## Dependencies

* `ffmpeg` and `ffprobe` for thumbnail generation.
* `go` for building.

## License

MIT