//go:build !windows

// Command peerchirpw is the Windows sign-in launcher. Elsewhere the system
// starts peerchirp itself; see `peerchirp setup`.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "peerchirpw is only used on Windows; run `peerchirp start` instead")
	os.Exit(2)
}
