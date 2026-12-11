package config

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// EnvFileName is the optional file next to config.yaml with environment
// variables (API keys) for lore. launchd agents and systemd user units do
// not see variables exported in a shell profile; this file is how keys
// reach the daemon without being written into config.yaml.
const EnvFileName = "env"

var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// EnvFilePath is the env file that belongs to the config file at path.
func EnvFilePath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), EnvFileName)
}

// LoadEnvFile sets the variables from the env file at path that are not
// already set in the process environment (the real environment wins). A
// missing file is not an error. The file must not be readable by group or
// others, because it holds secrets. Lines are KEY=VALUE, optionally
// prefixed with "export " and quoted; blank lines and # comments are
// ignored. It returns the names it set (never the values).
func LoadEnvFile(path string) ([]string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("env file %s: %w", path, err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("env file %s is readable by other users (mode %o); run: chmod 600 %s", path, info.Mode().Perm(), path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("env file %s: %w", path, err)
	}
	var set []string
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		key, val, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || !envKey.MatchString(key) {
			return set, fmt.Errorf("env file %s line %d: want KEY=VALUE", path, n)
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
			val = val[1 : len(val)-1]
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, val); err != nil {
			return set, err
		}
		set = append(set, key)
	}
	return set, sc.Err()
}
