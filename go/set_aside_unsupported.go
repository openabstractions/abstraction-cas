//go:build !windows && !linux && !darwin

package cas

import "errors"

func renameAsideExclusive(_ int, _, _ string) error { return errors.ErrUnsupported }
