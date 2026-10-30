package scan

import (
	"time"

	"golang.org/x/sys/unix"
)

// statFile returns size, modification and creation time of path in one
// statx call. Created falls back to the modification time when the
// file system does not record a birth time.
func statFile(path string) (size int64, mod, created time.Time, ok bool) {
	var st unix.Statx_t
	err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW,
		unix.STATX_SIZE|unix.STATX_MTIME|unix.STATX_BTIME, &st)
	if err != nil {
		return 0, time.Time{}, time.Time{}, false
	}
	mod = time.Unix(st.Mtime.Sec, int64(st.Mtime.Nsec))
	created = mod
	if st.Mask&unix.STATX_BTIME != 0 {
		created = time.Unix(st.Btime.Sec, int64(st.Btime.Nsec))
	}
	return int64(st.Size), mod, created, true
}
