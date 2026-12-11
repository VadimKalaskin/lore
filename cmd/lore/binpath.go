package main

import (
	"os"
	"path/filepath"
	"strings"
)

// executable returns the path that launchd/systemd units and Claude Code
// hooks should run.
func executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return stableBinary(exe), nil
}

// stableBinary resolves symlinks in exe, except for package-manager links.
// Homebrew keeps the binary in a versioned directory
// (<prefix>/Caskroom/lore/0.1.0/lore, <prefix>/Cellar/lore/0.1.0/bin/lore)
// and links it from <prefix>/bin. The versioned directory is deleted on
// upgrade, so installed units must point at the stable link instead.
func stableBinary(exe string) string {
	real := exe
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		real = r
	}
	if link, ok := brewLink(real); ok {
		return link
	}
	return real
}

// brewLink returns <prefix>/bin/<name> when real lives in a Homebrew
// Caskroom or Cellar and that link points at it.
func brewLink(real string) (string, bool) {
	for _, marker := range []string{"/Caskroom/", "/Cellar/"} {
		i := strings.Index(real, marker)
		if i < 0 {
			continue
		}
		link := filepath.Join(real[:i], "bin", filepath.Base(real))
		if r, err := filepath.EvalSymlinks(link); err == nil && r == real {
			return link, true
		}
	}
	return "", false
}
