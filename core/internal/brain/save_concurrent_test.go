package brain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// TestSaveEntryConcurrentNoFilenameCollision guards the filename-collision fix:
// rapid/concurrent saves to one vault must each land in a distinct file. The old
// timestamp + UnixNano()%10000 suffix repeats under load (10000 values cycle every
// 10µs) and silently overwrote notes; the per-vault saveSeq disambiguates them.
func TestSaveEntryConcurrentNoFilenameCollision(t *testing.T) {
	pb := testVault(t)
	const n = 24
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := pb.SaveEntry("note", fmt.Sprintf("COLLISION-MARKER[%d]", i), nil); err != nil {
				t.Errorf("save %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()

	found := map[int]bool{}
	_ = filepath.WalkDir(pb.GetBrainDir(), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		for i := 0; i < n; i++ {
			if strings.Contains(string(data), fmt.Sprintf("COLLISION-MARKER[%d]", i)) {
				found[i] = true
			}
		}
		return nil
	})
	for i := 0; i < n; i++ {
		if !found[i] {
			t.Fatalf("note %d lost to a filename collision", i)
		}
	}
}
