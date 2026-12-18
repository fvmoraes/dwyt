package integrate

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEnsureGitignoreBlock_CreatesWhenNotExists(t *testing.T) {
	projectPath := t.TempDir()

	err := EnsureGitignoreBlock(projectPath)
	if err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(projectPath, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	if content != gitignoreManagedBlock {
		t.Fatalf("expected fresh block, got:\n%s", content)
	}
}

func TestEnsureGitignoreBlock_AppendsWhenNoBlock(t *testing.T) {
	projectPath := t.TempDir()
	original := ".DS_Store\n.env\n"
	writeTestFile(t, filepath.Join(projectPath, ".gitignore"), original)

	err := EnsureGitignoreBlock(projectPath)
	if err != nil {
		t.Fatal(err)
	}

	content := readTestFile(t, filepath.Join(projectPath, ".gitignore"))
	if !strings.HasPrefix(content, original) {
		t.Fatalf("user content was not preserved at start:\n%s", content)
	}
	expectedBlock := "\n" + gitignoreManagedBlock
	if !strings.HasSuffix(content, expectedBlock) {
		t.Fatalf("expected block appended:\n%s", content)
	}
	if strings.Count(content, gitignoreStartMarker) != 1 {
		t.Fatalf("expected exactly one DWYT start marker:\n%s", content)
	}
}

func TestEnsureGitignoreBlock_AppendsWhenNoBlockNoTrailingNewline(t *testing.T) {
	projectPath := t.TempDir()
	original := ".DS_Store\n.env"
	writeTestFile(t, filepath.Join(projectPath, ".gitignore"), original)

	err := EnsureGitignoreBlock(projectPath)
	if err != nil {
		t.Fatal(err)
	}

	content := readTestFile(t, filepath.Join(projectPath, ".gitignore"))
	if !strings.HasPrefix(content, original) {
		t.Fatalf("user content was not preserved at start:\n%s", content)
	}
	expectedPrefix := original + "\n\n" + gitignoreManagedBlock
	if content != expectedPrefix {
		t.Fatalf("expected:\n%q\ngot:\n%q", expectedPrefix, content)
	}
	if strings.Count(content, gitignoreStartMarker) != 1 {
		t.Fatalf("expected exactly one DWYT start marker:\n%s", content)
	}
}

func TestEnsureGitignoreBlock_UpdatesOutdatedBlock(t *testing.T) {
	projectPath := t.TempDir()
	original := ".DS_Store\n\n" + "# dwyt start\nold-content\n# dwyt end\n\n.env\n"
	writeTestFile(t, filepath.Join(projectPath, ".gitignore"), original)

	err := EnsureGitignoreBlock(projectPath)
	if err != nil {
		t.Fatal(err)
	}

	content := readTestFile(t, filepath.Join(projectPath, ".gitignore"))
	if !strings.HasPrefix(content, ".DS_Store\n\n") {
		t.Fatalf("user content before block was modified:\n%s", content)
	}
	if !strings.Contains(content, "\n.env\n") {
		t.Fatalf("user content after block was removed:\n%s", content)
	}
	if strings.Count(content, gitignoreStartMarker) != 1 {
		t.Fatalf("expected exactly one DWYT start marker:\n%s", content)
	}
	if strings.Count(content, gitignoreEndMarker) != 1 {
		t.Fatalf("expected exactly one DWYT end marker:\n%s", content)
	}
	if !strings.Contains(content, "*mcp.json\n") {
		t.Fatalf("expected *mcp.json in block:\n%s", content)
	}
	if !strings.Contains(content, "*opencode.json\n") {
		t.Fatalf("expected *opencode.json in block:\n%s", content)
	}
	if strings.Contains(content, "old-content") {
		t.Fatalf("old content was not removed:\n%s", content)
	}
}

func TestEnsureGitignoreBlock_IdempotentWhenAlreadyCorrect(t *testing.T) {
	projectPath := t.TempDir()
	original := ".DS_Store\n\n" + gitignoreManagedBlock + "\n.env\n"
	writeTestFile(t, filepath.Join(projectPath, ".gitignore"), original)

	err := EnsureGitignoreBlock(projectPath)
	if err != nil {
		t.Fatal(err)
	}

	content := readTestFile(t, filepath.Join(projectPath, ".gitignore"))
	if content != original {
		t.Fatalf("content was modified when it should not have been:\nexpected:\n%q\ngot:\n%q", original, content)
	}
	if strings.Count(content, gitignoreStartMarker) != 1 {
		t.Fatalf("expected exactly one DWYT start marker:\n%s", content)
	}
}

func TestEnsureGitignoreBlock_MultipleCallsNeverDuplicate(t *testing.T) {
	projectPath := t.TempDir()
	original := ".DS_Store\n.env\n"
	writeTestFile(t, filepath.Join(projectPath, ".gitignore"), original)

	for i := 0; i < 5; i++ {
		err := EnsureGitignoreBlock(projectPath)
		if err != nil {
			t.Fatalf("attempt %d failed: %v", i, err)
		}
	}

	content := readTestFile(t, filepath.Join(projectPath, ".gitignore"))
	if strings.Count(content, gitignoreStartMarker) != 1 {
		t.Fatalf("expected exactly one DWYT start marker after 5 calls, got %d:\n%s",
			strings.Count(content, gitignoreStartMarker), content)
	}
}

func TestEnsureGitignoreBlock_UpdatesWhenFutureContentChanges(t *testing.T) {
	projectPath := t.TempDir()
	original := "# top comment\n\n" + "# dwyt start\n*mcp.json\n# dwyt end\n\n# bottom comment\n"
	writeTestFile(t, filepath.Join(projectPath, ".gitignore"), original)

	err := EnsureGitignoreBlock(projectPath)
	if err != nil {
		t.Fatal(err)
	}

	content := readTestFile(t, filepath.Join(projectPath, ".gitignore"))
	if !strings.HasPrefix(content, "# top comment\n\n") {
		t.Fatalf("user content before block was modified:\n%s", content)
	}
	if !strings.HasSuffix(content, "\n# bottom comment\n") {
		t.Fatalf("user content after block was removed:\n%s", content)
	}
	if !strings.Contains(content, "*opencode.json") {
		t.Fatalf("expected *opencode.json to be added:\n%s", content)
	}
	if strings.Count(content, gitignoreStartMarker) != 1 {
		t.Fatalf("expected exactly one DWYT start marker:\n%s", content)
	}
}

func TestEnsureGitignoreBlock_EmptyFile(t *testing.T) {
	projectPath := t.TempDir()
	writeTestFile(t, filepath.Join(projectPath, ".gitignore"), "")

	err := EnsureGitignoreBlock(projectPath)
	if err != nil {
		t.Fatal(err)
	}

	content := readTestFile(t, filepath.Join(projectPath, ".gitignore"))
	if content != gitignoreManagedBlock {
		t.Fatalf("expected only managed block, got:\n%q", content)
	}
}

func TestEnsureGitignoreBlock_UserContentFullyPreserved(t *testing.T) {
	projectPath := t.TempDir()
	userContent := "# Project ignore rules\n.DS_Store\n*.log\nnode_modules/\ndist/\n.env.local\n\n# IDE\n.vscode/\n.idea/\n"
	writeTestFile(t, filepath.Join(projectPath, ".gitignore"), userContent)

	err := EnsureGitignoreBlock(projectPath)
	if err != nil {
		t.Fatal(err)
	}

	content := readTestFile(t, filepath.Join(projectPath, ".gitignore"))
	if !strings.HasPrefix(content, userContent) {
		t.Fatalf("user content was not fully preserved at start:\n%s", content)
	}
	if strings.Count(content, gitignoreStartMarker) != 1 {
		t.Fatalf("expected exactly one DWYT start marker:\n%s", content)
	}

	err = EnsureGitignoreBlock(projectPath)
	if err != nil {
		t.Fatal(err)
	}
	content2 := readTestFile(t, filepath.Join(projectPath, ".gitignore"))
	if content != content2 {
		t.Fatalf("content changed on second call:\nexpected:\n%q\ngot:\n%q", content, content2)
	}
}

func TestEnsureGitignoreBlock_BlockOnly(t *testing.T) {
	projectPath := t.TempDir()
	writeTestFile(t, filepath.Join(projectPath, ".gitignore"), gitignoreManagedBlock)

	err := EnsureGitignoreBlock(projectPath)
	if err != nil {
		t.Fatal(err)
	}

	content := readTestFile(t, filepath.Join(projectPath, ".gitignore"))
	if content != gitignoreManagedBlock {
		t.Fatalf("expected same block, got:\n%q", content)
	}
}

func TestEnsureGitignoreBlock_CRLFDoesNotAccumulateBlankLines(t *testing.T) {
	projectPath := t.TempDir()
	original := ".DS_Store\r\n\r\n# dwyt start\r\n*mcp.json\r\n*opencode.json\r\n# dwyt end\r\n"
	writeTestFile(t, filepath.Join(projectPath, ".gitignore"), original)

	var content string
	for i := 0; i < 3; i++ {
		if err := EnsureGitignoreBlock(projectPath); err != nil {
			t.Fatalf("attempt %d failed: %v", i, err)
		}
		content = readTestFile(t, filepath.Join(projectPath, ".gitignore"))
		if strings.Contains(content, "end\n\r\n") || strings.Contains(content, "end\r\n\r\n") {
			t.Fatalf("attempt %d: orphaned blank line after end marker:\n%q", i, content)
		}
	}
}

func TestGitignoreConvergesWithoutRewriting(t *testing.T) {
	const lf = "# dwyt start\n*mcp.json\n*opencode.json\n# dwyt end\n"
	const crlf = "# dwyt start\r\n*mcp.json\r\n*opencode.json\r\n# dwyt end\r\n"
	const comment = "# example: # dwyt start\nmine\n# dwyt end here\n"
	for _, tt := range []struct{ name, input, want string }{
		{"crlf", "mine\r\n\r\n" + crlf, "mine\r\n\r\n" + crlf},
		{"append crlf", "mine\r\n\r\n", "mine\r\n\r\n" + crlf},
		{"append unfinished line", "foo\r\nbar", "foo\r\nbar\r\n\r\n" + crlf},
		{"no trailing newline", lf[:len(lf)-1], lf[:len(lf)-1]},
		{"bom", "\ufeff# dwyt start\r\nold\r\n# dwyt end\r\n", "\ufeff" + crlf},
		{"duplicates", lf + "mine\n" + crlf + "# end", lf + "mine\n# end"},
		{"comments", comment, comment + "\n" + lf},
		{"mixed", "keep\n" + crlf + "tail\n", "keep\n" + crlf + "tail\n"},
		{"normalize legacy LF block in CRLF file", ".env\r\n" + lf + "bin/\r\n", ".env\r\n" + crlf + "bin/\r\n"},
		{"CRLF evidence after block", lf + "mine\r\n", crlf + "mine\r\n"},
		{"BOM with legacy LF block", "\ufeffmine\r\n" + lf, "\ufeffmine\r\n" + crlf},
		{"mixed user endings preserve managed style", "mine\r\nkeep\n" + lf + "tail\r\n", "mine\r\nkeep\n" + lf + "tail\r\n"},
		{"existing rule", "*mcp.json\n", "*mcp.json\n\n# dwyt start\n*opencode.json\n# dwyt end\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, ".gitignore")
			writeTestFile(t, path, tt.input)
			if err := EnsureGitignoreBlock(dir); err != nil {
				t.Fatal(err)
			}
			got := readTestFile(t, path)
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
			stamp := time.Unix(1000000000, 0)
			if err := os.Chtimes(path, stamp, stamp); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				if err := EnsureGitignoreBlock(dir); err != nil {
					t.Fatal(err)
				}
				if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(stamp) {
					t.Fatalf("unchanged file rewritten: %v (%v)", info, err)
				}
				if sha256.Sum256([]byte(readTestFile(t, path))) != sha256.Sum256([]byte(got)) {
					t.Fatal("hash changed")
				}
			}
		})
	}
}

func TestGitignoreRejectsAmbiguousContent(t *testing.T) {
	for _, input := range []string{"# dwyt start\nmine\n", "# dwyt end\n", "\xff\xfeA\x00", "# dwyt start\nmine\n" + gitignoreManagedBlock} {
		dir := t.TempDir()
		path := filepath.Join(dir, ".gitignore")
		writeTestFile(t, path, input)
		if EnsureGitignoreBlock(dir) == nil || readTestFile(t, path) != input {
			t.Errorf("ambiguous content must remain untouched: %q", input)
		}
	}
}

func writeTestFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestEnsureGitignoreBlock_KeepsCRLFFile(t *testing.T) {
	projectPath := t.TempDir()
	path := filepath.Join(projectPath, ".gitignore")
	crlfBlock := strings.ReplaceAll(gitignoreManagedBlock, "\n", "\r\n")

	// Append to a CRLF file: no bare LF may be introduced.
	writeTestFile(t, path, ".env\r\nbin/\r\n")
	if err := EnsureGitignoreBlock(projectPath); err != nil {
		t.Fatal(err)
	}
	want := ".env\r\nbin/\r\n\r\n" + crlfBlock
	if got := readTestFile(t, path); got != want {
		t.Fatalf("append: got %q, want %q", got, want)
	}

	// Rerun is a no-op.
	if err := EnsureGitignoreBlock(projectPath); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, path); got != want {
		t.Fatalf("rerun changed file: %q", got)
	}

	// An LF block left by older versions in a CRLF file is normalized.
	writeTestFile(t, path, ".env\r\n"+gitignoreManagedBlock+"bin/\r\n")
	if err := EnsureGitignoreBlock(projectPath); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, path); got != ".env\r\n"+crlfBlock+"bin/\r\n" {
		t.Fatalf("normalize: got %q", got)
	}
}
