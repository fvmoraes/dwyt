package memory

import "testing"

func TestDebugTempDir(t *testing.T) {
	a := t.TempDir()
	b := t.TempDir()
	t.Logf("same=%v a=%s", a == b, a)
}
