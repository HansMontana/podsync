package device

import (
	"errors"
	"os"
	"syscall"
)

func isHostResourceFailure(err error) bool {
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	var pathError *os.PathError
	if errors.As(err, &pathError) {
		return true
	}
	for _, target := range []error{syscall.ENOSPC, syscall.EDQUOT, syscall.EROFS, syscall.EMFILE, syscall.ENFILE} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}
