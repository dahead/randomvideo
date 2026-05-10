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
