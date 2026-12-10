package claudemem

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProbe(t *testing.T) {
	if st := Probe(filepath.Join(t.TempDir(), "missing")); st.Exists || st.Supported {
		t.Fatalf("missing dir = %+v", st)
	}
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "logs"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"TOKEN":"x"}`), 0o600)
	st := Probe(dir)
	if !st.Exists || len(st.Databases) != 0 || st.Supported {
		t.Fatalf("no db = %+v", st)
	}
	_ = os.WriteFile(filepath.Join(dir, "claude-mem.db"), nil, 0o600)
	if st := Probe(dir); len(st.Databases) != 1 || st.Supported {
		t.Fatalf("with db = %+v", st)
	}
}
