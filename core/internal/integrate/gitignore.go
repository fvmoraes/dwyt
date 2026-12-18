package integrate

import (
	"os"
	"path/filepath"
	"strings"
)

const gitignoreStartMarker = "# dwyt start"
const gitignoreEndMarker = "# dwyt end"

const gitignoreManagedBlock = "# dwyt start\n*mcp.json\n*opencode.json\n# dwyt end\n"

func EnsureGitignoreBlock(projectPath string) error {
	gitignorePath := filepath.Join(projectPath, ".gitignore")
	data, err := os.ReadFile(gitignorePath)
	if err != nil {
		if os.IsNotExist(err) {
			return os.WriteFile(gitignorePath, []byte(gitignoreManagedBlock), 0644)
		}
		return err
	}

	content := string(data)
	// Match the file's existing line endings: on Windows (core.autocrlf=true) the
	// checkout is CRLF, and an LF block leaves the file "mixed" and git-dirty.
	nl, block := "\n", gitignoreManagedBlock
	if strings.Contains(content, "\r\n") {
		nl, block = "\r\n", strings.ReplaceAll(gitignoreManagedBlock, "\n", "\r\n")
	}
	if hasGitignoreBlock(content) {
		newContent := updateGitignoreBlock(content, block)
		if newContent == content {
			return nil
		}
		return os.WriteFile(gitignorePath, []byte(newContent), 0644)
	}

	separator := ""
	if strings.TrimSpace(content) != "" {
		if !strings.HasSuffix(content, nl) {
			separator = nl + nl
		} else if !strings.HasSuffix(content, nl+nl) {
			separator = nl
		}
	}
	newContent := content + separator + block
	return os.WriteFile(gitignorePath, []byte(newContent), 0644)
}

func hasGitignoreBlock(content string) bool {
	return strings.Contains(content, gitignoreStartMarker) && strings.Contains(content, gitignoreEndMarker)
}

func updateGitignoreBlock(content, block string) string {
	var result strings.Builder
	result.Grow(len(content))

	offset := 0
	for {
		startIdx := strings.Index(content[offset:], gitignoreStartMarker)
		if startIdx < 0 {
			result.WriteString(content[offset:])
			break
		}
		startIdx += offset
		endIdx := strings.Index(content[startIdx:], gitignoreEndMarker)
		if endIdx < 0 {
			result.WriteString(content[offset:])
			break
		}
		endIdx = startIdx + endIdx + len(gitignoreEndMarker)
		if endIdx+1 < len(content) && content[endIdx] == '\r' && content[endIdx+1] == '\n' {
			endIdx += 2
		} else if endIdx < len(content) && content[endIdx] == '\n' {
			endIdx++
		}

		result.WriteString(content[offset:startIdx])
		result.WriteString(block)
		offset = endIdx
	}

	return result.String()
}
