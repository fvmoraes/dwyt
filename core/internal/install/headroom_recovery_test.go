package install

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHeadroomFailedInstallPreservesExistingEnvironment(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	bin := filepath.Join(home, "bin")
	wrapper := filepath.Join(bin, headroomWrapperName())
	config := filepath.Join(home, "headroom-venv", "pyvenv.cfg")
	for _, file := range []string{wrapper, config} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Headroom(bin, home); err == nil {
		t.Fatal("expected missing interpreter")
	}
	for _, file := range []string{wrapper, config} {
		if data, err := os.ReadFile(file); err != nil || string(data) != "existing" {
			t.Errorf("%s changed: %q %v", file, data, err)
		}
	}
}
