package integrate

import (
	"errors"
	"os"
	"strings"
)

const gitignoreStartMarker = "# dwyt start"
const gitignoreEndMarker = "# dwyt end"

const gitignoreRules = "*mcp.json\n*opencode.json"
const gitignoreManagedBlock = gitignoreStartMarker + "\n" + gitignoreRules + "\n" + gitignoreEndMarker + "\n"

func EnsureGitignoreBlock(projectPath string) error {
	root, err := os.OpenRoot(projectPath)
	if err != nil {
		return err
	}
	defer root.Close()
	const path = ".gitignore"
	data, err := root.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return root.WriteFile(path, []byte(gitignoreManagedBlock), 0644)
		}
		return err
	}

	content := string(data)
	updated, err := updateGitignoreBlock(content)
	if err != nil || updated == content {
		return err
	}
	return root.WriteFile(path, []byte(updated), 0644)
}

// Only complete, standalone markers confer ownership. Keep user bytes (including
// mixed line endings and the BOM) outside those spans exactly as found.
func updateGitignoreBlock(content string) (string, error) {
	if strings.ContainsRune(content, 0) {
		return "", errors.New("unsupported .gitignore encoding")
	}
	body := strings.TrimPrefix(content, "\ufeff")
	offset := len(content) - len(body)
	start := -1
	blocks := []blockSpan{}
	userRules := map[string]bool{}
	ambiguous := errors.New("unpaired or nested DWYT markers in .gitignore")
	for line := range strings.Lines(body) {
		text := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		switch text {
		case gitignoreStartMarker:
			if start >= 0 {
				return "", ambiguous
			}
			start = offset
		case gitignoreEndMarker:
			if start < 0 {
				return "", ambiguous
			}
			blocks = append(blocks, blockSpan{start: start, end: offset + len(line)})
			start = -1
		default:
			if start < 0 {
				userRules[text] = true
			}
		}
		offset += len(line)
	}
	if start >= 0 {
		return "", ambiguous
	}

	eol := "\n"
	sample := body
	if len(blocks) > 0 {
		sample = content[blocks[0].start:blocks[0].end]
	}
	if first, _, _ := strings.Cut(sample, "\n"); strings.HasSuffix(first, "\r") {
		eol = "\r\n"
	}
	lines := []string{gitignoreStartMarker}
	for rule := range strings.SplitSeq(gitignoreRules, "\n") {
		if !userRules[rule] {
			lines = append(lines, rule)
		}
	}
	block := strings.Join(append(lines, gitignoreEndMarker), eol)
	if len(blocks) == 0 {
		if len(lines) == 1 {
			return content, nil
		}
		if body != "" && !strings.HasSuffix(body, "\n") {
			content += eol
		}
		if strings.TrimSpace(body) != "" && !strings.HasSuffix(content, "\n"+eol) {
			content += eol
		}
		return content + block + eol, nil
	}

	var result strings.Builder
	result.WriteString(content[:blocks[0].start])
	result.WriteString(block)
	if strings.HasSuffix(sample, "\n") {
		result.WriteString(eol)
	}
	offset = blocks[0].end
	for _, duplicate := range blocks[1:] {
		result.WriteString(content[offset:duplicate.start])
		offset = duplicate.end
	}
	result.WriteString(content[offset:])
	return result.String(), nil
}
