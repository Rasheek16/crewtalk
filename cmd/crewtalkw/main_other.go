//go:build !windows

// Command crewtalkw is the Windows sign-in launcher. Elsewhere the system
// starts crewtalk itself; see `crewtalk setup`.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "crewtalkw is only used on Windows; run `crewtalk start` instead")
	os.Exit(2)
}
