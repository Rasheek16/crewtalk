//go:build !windows

package install

import "errors"

// InstallDir is used only by double-click setup, which only Windows has.
func InstallDir() string { return "" }

// InstallSelf is double-click setup, which only Windows has; elsewhere the
// installer script puts peerchirp in place.
func InstallSelf(exe string) (string, error) {
	return "", errors.New("double-click setup is only for Windows; use the install script")
}

// AddToUserPath is part of double-click setup, which only Windows has.
func AddToUserPath(dir string) (bool, error) { return false, nil }
