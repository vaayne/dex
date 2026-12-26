//go:build linux || darwin

package resources

import "syscall"

func disk(s *Snapshot, root string) {
	var st syscall.Statfs_t
	if syscall.Statfs(root, &st) == nil && st.Bsize > 0 && st.Blocks > 0 && st.Bavail <= st.Blocks {
		s.DiskFree = new(st.Bavail * uint64(st.Bsize))
		s.DiskTotal = new(st.Blocks * uint64(st.Bsize))
	}
}
