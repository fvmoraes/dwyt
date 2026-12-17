//go:build !windows

package status

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRTKProjectJSONWithoutLocalMarker(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "rtk")
	for _, test := range []struct {
		input string
		saved int64
	}{
		{`{"summary":{"total_commands":8,"total_input":10240,"total_output":1000,"total_saved":9240}}`, 9240},
		{`{"summary":{"total_commands":0,"total_input":0,"total_output":0,"total_saved":0}}`, 0},
		{`{"summary":{}}`, -1},
	} {
		script := "#!/bin/sh\n[ \"$*\" = 'gain --format json --project' ] || exit 1\necho '" + test.input + "'\n"
		if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		m := GetRTKMetricsForPathBinary(bin, dir)
		if test.saved < 0 {
			if m != nil {
				t.Errorf("empty summary: %+v", m)
			}
		} else if m == nil || m.TokensSaved != test.saved {
			t.Errorf("got %+v, expected %d", m, test.saved)
		}
	}
}
