package timelapse

import "syscall"

// freeMB returns the free space available to us on the filesystem holding dir.
func freeMB(dir string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, false
	}
	return uint64(st.Bavail) * uint64(st.Bsize) / (1 << 20), true
}
