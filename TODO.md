# TODO

- Pre-encode kitty animation strings inside the genqueue worker (not on
  first render) so layout changes never block the UI thread on
  composing GIF frames.
- Cap the kittyAnimCache so memory does not grow unbounded as the user
  scrolls through huge directories.
- Cross-compile build scripts under /scripts/ (build-linux.sh,
  build-windows.sh, build-windows.ps1) per project conventions.
- Windows build is currently broken because internal/term references
  syscall.SIGWINCH; gate via build tags.
