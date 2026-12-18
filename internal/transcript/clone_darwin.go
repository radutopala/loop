package transcript

import "golang.org/x/sys/unix"

// clone copies src to dst with clonefile(2): the copy shares the source's
// blocks until either is written.
func clone(src, dst string) error { return unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW) }
