//go:build !windows

package secure

const osProtectedStorage = false
const storageProtectionNote = "File permissions (0600); OS keyring unavailable on this platform"

func protectBytes(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, nil
	}
	return append([]byte(nil), plain...), nil
}

func unprotectBytes(cipher []byte) ([]byte, error) {
	if len(cipher) == 0 {
		return nil, nil
	}
	return append([]byte(nil), cipher...), nil
}
