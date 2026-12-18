//go:build !darwin

package transcript

import "errors"

// clone has no copy-on-write clone to use here: Fork copies the bytes.
func clone(src, dst string) error { return errors.ErrUnsupported }
