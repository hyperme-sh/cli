//go:build !windows

package config

import "io/fs"

func operatorSessionModeAllowed(mode fs.FileMode) bool {
	return mode.Perm()&0o077 == 0
}

func protectOperatorSession(plaintext []byte) ([]byte, error) {
	return plaintext, nil
}

func unprotectOperatorSession(stored []byte) ([]byte, error) {
	return stored, nil
}
