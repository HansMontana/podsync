//go:build !linux && !darwin

package devicefs

import "errors"

func renameNoReplace(string, string) error {
	return errors.New("atomic no-replace media publication is unsupported on this platform")
}

func isUnsupportedNoReplace(error) bool {
	return true
}
