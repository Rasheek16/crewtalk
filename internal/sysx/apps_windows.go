//go:build windows

package sysx

import (
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const appPackages = `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages`

// AppPackageDirs returns the install folders of the Microsoft Store (MSIX)
// apps whose package name starts with prefix, such as "OpenAI.Codex_", the
// newest version first. Windows records them per user, so no administrator
// rights are needed to find them, although the folders themselves cannot be
// listed.
func AppPackageDirs(prefix string) []string {
	k, err := registry.OpenKey(registry.CURRENT_USER, appPackages, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer k.Close()
	names, _ := k.ReadSubKeyNames(-1)
	sort.SliceStable(names, func(i, j int) bool { return versionLess(numbers(names[j]), numbers(names[i])) })
	var out []string
	for _, n := range names {
		if !strings.HasPrefix(n, prefix) {
			continue
		}
		sk, err := registry.OpenKey(k, n, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		if dir, _, err := sk.GetStringValue("PackageRootFolder"); err == nil && dir != "" {
			out = append(out, dir)
		}
		sk.Close()
	}
	return out
}

var getConsoleProcessList = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleProcessList")

// OwnConsole reports whether this process is alone in its console: Windows
// made the console for it, as it does when a person double-clicks the
// program, rather than the program running in a terminal.
func OwnConsole() bool {
	var pids [4]uint32
	n, _, _ := getConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	return n == 1
}
