package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSSEnsureEnv covers the generated .env: it must carry all three keys the
// compose interpolates, with non-empty random passwords, and it must NOT be
// rewritten on a second call (rebuilding containers with new passwords would
// break the credentials inside the Mongo data volume).
func TestSSEnsureEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ssEnvFile)
	if err := ssEnsureEnv(dir); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"MONGO_INITDB_ROOT_USERNAME=", "MONGO_INITDB_ROOT_PASSWORD=", "REDIS_PASSWORD="} {
		if !strings.Contains(string(first), key) {
			t.Errorf(".env is missing %s", key)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(string(first)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 || parts[1] == "" {
			t.Errorf("bad .env line: %q", line)
		}
	}
	// Second call must keep the existing file untouched.
	if err := ssEnsureEnv(dir); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != string(first) {
		t.Error(".env must not be rewritten once it exists")
	}
}
