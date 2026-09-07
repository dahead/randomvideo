#!/usr/bin/env bash
# Build and install the rv binary on Linux.
#
# Default destination: $HOME/.local/bin (no sudo required).
# Override with: DEST=/usr/local/bin sudo ./scripts/deploy.sh
#
# Standalone: works regardless of the cwd it was invoked from.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DEST="${DEST:-$HOME/.local/bin}"
SRC="$REPO_ROOT/dist/linux-amd64/rv"

# Build first.
"$REPO_ROOT/scripts/build-linux.sh"

mkdir -p "$DEST"
install -m 0755 "$SRC" "$DEST/rv"

echo "installed: $DEST/rv"

# Desktop entry, so rv is findable as an application in the desktop search.
# Location derives from DEST: ~/.local/bin -> ~/.local/share/applications,
# /usr/local/bin -> /usr/local/share/applications. Override with DESKTOP_DIR.
DESKTOP_DIR="${DESKTOP_DIR:-$(dirname "$DEST")/share/applications}"

mkdir -p "$DESKTOP_DIR"
cat > "$DESKTOP_DIR/rv.desktop" <<EOF
[Desktop Entry]
Type=Application
Version=1.0
Name=rv
GenericName=Video Browser
Comment=Terminal browser for large image and video directories
Exec=$DEST/rv %f
Terminal=true
Icon=utilities-terminal
Categories=AudioVideo;Video;
Keywords=video;image;thumbnail;preview;browser;randomvideo;
EOF

echo "installed: $DESKTOP_DIR/rv.desktop"

if command -v update-desktop-database >/dev/null 2>&1; then
    update-desktop-database "$DESKTOP_DIR" 2>/dev/null || true
fi

# PATH hint: only warn, never modify the user's shell rc.
case ":$PATH:" in
    *":$DEST:"*)
        ;;
    *)
        echo "warning: $DEST is not in your PATH"
        echo "         add this to your shell rc:"
        echo "           export PATH=\"$DEST:\$PATH\""
        ;;
esac
