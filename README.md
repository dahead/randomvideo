# Random Video

A terminal-based media browser with thumbnail previews for browsing and opening videos and images.

## Usage

```bash
randomvideo /path/to/your/media/folder
```

## Features

- **Search**: Enter a search term to filter files by name
- **Thumbnail previews**: Visual previews of videos and images in the terminal
- **Two view modes**:
  - List view (default): Detailed view with paths
  - Grid view: Compact thumbnail grid
- **Quick random access**: Jump to a random file instantly

## Controls

### General
- `Enter` - Search or open selected file
- `Esc` - Return to search
- `q` or `Ctrl+C` - Quit

### Navigation
- `↑/↓` or `j/k` - Navigate up/down
- `←/→` or `h/l` - Navigate left/right (grid view)
- `PgUp/PgDown` - Jump one screen
- `Home/End` - Jump to first/last item

### View Options
- `Tab` - Toggle between list and grid view
- `F3` - Show fewer items per row (grid view)
- `F4` - Show more items per row (grid view)

### Actions
- `F5` - Shuffle the current results
- `F6` - Open a random file from results

## Supported Formats

**Videos**: mp4, mkv, avi, mov, wmv, flv
**Images**: jpg, jpeg, png, bmp, webp

## Requirements

- `ffmpeg` and `ffprobe` must be installed for thumbnail generation
