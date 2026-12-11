package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadEnvFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, EnvFileName)
	body := "# keys for lore\n\nexport LORE_T_A=one\nLORE_T_B=\"two words\"\nLORE_T_C='three'\nLORE_T_SET=fromfile\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"LORE_T_A", "LORE_T_B", "LORE_T_C"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	t.Setenv("LORE_T_SET", "real")

	set, err := LoadEnvFile(path)
	if err != nil {
		t.Fatalf("LoadEnvFile: %v", err)
	}
	if strings.Join(set, ",") != "LORE_T_A,LORE_T_B,LORE_T_C" {
		t.Fatalf("set = %v", set)
	}
	if os.Getenv("LORE_T_A") != "one" || os.Getenv("LORE_T_B") != "two words" || os.Getenv("LORE_T_C") != "three" {
		t.Fatalf("values not set")
	}
	if os.Getenv("LORE_T_SET") != "real" {
		t.Fatal("the real environment must win over the file")
	}

	if set, err := LoadEnvFile(filepath.Join(dir, "missing")); err != nil || set != nil {
		t.Fatalf("missing file: %v %v", set, err)
	}

	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadEnvFile(path); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("world-readable file: err = %v", err)
	}

	bad := filepath.Join(dir, "bad")
	if err := os.WriteFile(bad, []byte("not a pair\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadEnvFile(bad); err == nil {
		t.Fatal("malformed line must be an error")
	}
	if EnvFilePath("/x/y/config.yaml") != "/x/y/env" {
		t.Fatal("EnvFilePath")
	}
}
