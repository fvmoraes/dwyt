package env

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const defaultHeadroomPort = 8787

// Init writes DWYT's managed environment files. It attempts every independent
// configuration step and returns all configuration failures so callers can warn
// without aborting startup.
func Init(dwytHome, dwytBin, dwytData, shellRC, loginRC string) error {
	var errs []error
	for _, dir := range []struct {
		name string
		path string
	}{
		{name: "home", path: dwytHome},
		{name: "bin", path: dwytBin},
		{name: "data", path: dwytData},
	} {
		if err := os.MkdirAll(dir.path, 0755); err != nil {
			errs = append(errs, fmt.Errorf("create DWYT %s directory %q: %w", dir.name, dir.path, err))
		}
	}

	if runtime.GOOS == "windows" {
		if err := initWindows(dwytHome, dwytBin, dwytData); err != nil {
			errs = append(errs, err)
		}
	} else if err := initUnix(dwytHome, dwytBin, dwytData, shellRC, loginRC); err != nil {
		errs = append(errs, err)
	}

	// Symlink/copy the binary so `dwyt` is immediately available. A locked
	// executable can make this incomplete, but startup remains nonfatal and the
	// caller reports the failure.
	if err := installBinaryOnPath(dwytBin); err != nil {
		errs = append(errs, err)
	}

	if err := errors.Join(errs...); err != nil {
		return err
	}
	fmt.Printf("  ✓ Ambiente configurado\n")
	return nil
}

// ── Unix (Linux + macOS) ──────────────────────────────────────────────────────

func initUnix(dwytHome, dwytBin, dwytData, shellRC, loginRC string) error {
	envFile := filepath.Join(dwytHome, "env.sh")
	var errs []error
	if err := os.WriteFile(envFile, []byte(unixEnvContent(dwytHome, dwytBin, dwytData, defaultHeadroomPort)), 0644); err != nil {
		errs = append(errs, fmt.Errorf("write managed shell environment %q: %w", envFile, err))
	}
	if err := injectUnixRC(envFile, shellRC); err != nil {
		errs = append(errs, err)
	}
	if loginRC != "" {
		if err := injectUnixRC(envFile, loginRC); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func unixEnvContent(dwytHome, dwytBin, dwytData string, headroomPort int) string {
	content := fmt.Sprintf(
		"export XDG_CACHE_HOME=%s\nexport DWYT_HOME=%s\nexport PATH=%s:$PATH\n"+
			"# Headroom proxy — automatic compression of AI API calls\n"+
			"export HEADROOM_PORT=%d\n"+
			"export OPENAI_BASE_URL=%s\n"+
			"export ANTHROPIC_BASE_URL=%s\n"+
			"# Disable Headroom's server-side buffered CCR: with headroom_retrieve present it\n"+
			"# forces stream:false upstream, which the OpenAI Responses API rejects for ChatGPT\n"+
			"# OAuth (Codex plan) with 400 \"Stream must be set to true\". Retrieval stays\n"+
			"# client-side via the OpenCode plugin's headroom_retrieve tool (issue #3082).\n"+
			"# The daemon also passes --no-ccr-response-handling on the proxy command line.\n"+
			"export HEADROOM_NO_CCR_RESPONSE_HANDLING=1\n"+
			"# Codebase — store indexes in ~/.dwyt/codebase\n"+
			"export CBM_CACHE_DIR=%s\n",
		posixShellLiteral(dwytData),
		posixShellLiteral(dwytHome),
		posixShellLiteral(dwytBin),
		headroomPort,
		posixShellLiteral(fmt.Sprintf("http://127.0.0.1:%d/v1", headroomPort)),
		posixShellLiteral(fmt.Sprintf("http://127.0.0.1:%d", headroomPort)),
		posixShellLiteral(path.Join(dwytHome, "codebase")),
	)
	// Preserve any custom upstream the user had behind the base URL variables
	// so the proxy forwards to the original endpoint instead of silently
	// redirecting traffic (and billing) to a default provider.
	targets := UpstreamTargets(os.Environ(), headroomPort)
	for _, key := range SortedTargetKeys(targets) {
		content += fmt.Sprintf("export %s=%s\n", key, shellEnvValue(targets[key]))
	}
	return content
}

func posixShellLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func injectUnixRC(envFile, rcFile string) error {
	if rcFile == "" {
		return nil
	}
	marker := "# dwyt:source"
	sourceLine := unixSourceLine(envFile)

	data, err := os.ReadFile(rcFile)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read shell profile %q: %w", rcFile, err)
	}
	if strings.Contains(string(data), marker) {
		return nil
	}
	f, err := os.OpenFile(rcFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("open shell profile %q: %w", rcFile, err)
	}
	if _, err := fmt.Fprintf(f, "\n%s\n%s\n", marker, sourceLine); err != nil {
		if closeErr := f.Close(); closeErr != nil {
			return errors.Join(
				fmt.Errorf("write shell profile %q: %w", rcFile, err),
				fmt.Errorf("close shell profile %q: %w", rcFile, closeErr),
			)
		}
		return fmt.Errorf("write shell profile %q: %w", rcFile, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close shell profile %q: %w", rcFile, err)
	}
	return nil
}

func unixSourceLine(envFile string) string {
	return fmt.Sprintf("[[ -f %s ]] && source %s", posixShellLiteral(envFile), posixShellLiteral(envFile))
}

// ── Windows ───────────────────────────────────────────────────────────────────

func initWindows(dwytHome, dwytBin, dwytData string) error {
	var errs []error
	// 1. Write a PowerShell env file
	envFile := filepath.Join(dwytHome, "env.ps1")
	if err := os.WriteFile(envFile, []byte(windowsEnvContent(dwytHome, dwytBin, dwytData, defaultHeadroomPort)), 0644); err != nil {
		errs = append(errs, fmt.Errorf("write managed PowerShell environment %q: %w", envFile, err))
	}

	// 2. Inject into both supported PowerShell profile locations: Windows
	// PowerShell 5.1 uses Documents/WindowsPowerShell while PowerShell 7+
	// uses Documents/PowerShell.
	for _, profile := range getPowerShellProfiles() {
		if err := os.MkdirAll(filepath.Dir(profile), 0755); err != nil {
			errs = append(errs, fmt.Errorf("create PowerShell profile directory %q: %w", filepath.Dir(profile), err))
		}
		if err := injectPowerShellProfileAt(profile, envFile); err != nil {
			errs = append(errs, err)
		}
	}

	// 3. Add dwytBin to the user PATH via registry (best practice on Windows)
	if err := addToWindowsUserPath(dwytBin); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// windowsEnvContent is intentionally rendered with PowerShell single-quoted
// literals. Go's %q escapes Windows backslashes (C:\\Users...), but PowerShell
// does not interpret backslash escapes and would retain both slashes.
func windowsEnvContent(dwytHome, dwytBin, dwytData string, headroomPort int) string {
	content := fmt.Sprintf(
		"$env:XDG_CACHE_HOME = %s\r\n"+
			"$env:DWYT_HOME = %s\r\n"+
			"$env:PATH = %s + ';' + $env:PATH\r\n"+
			"# Headroom proxy — automatic compression of AI API calls\r\n"+
			"$env:HEADROOM_PORT = %s\r\n"+
			"$env:OPENAI_BASE_URL = %s\r\n"+
			"$env:ANTHROPIC_BASE_URL = %s\r\n"+
			"# Disable Headroom's server-side buffered CCR: with headroom_retrieve present it\r\n"+
			"# forces stream:false upstream, which the OpenAI Responses API rejects for ChatGPT\r\n"+
			"# OAuth (Codex plan) with 400 \"Stream must be set to true\". Retrieval stays\r\n"+
			"# client-side via the OpenCode plugin's headroom_retrieve tool (issue #3082).\r\n"+
			"# The daemon also passes --no-ccr-response-handling on the proxy command line.\r\n"+
			"$env:HEADROOM_NO_CCR_RESPONSE_HANDLING = '1'\r\n"+
			"# Codebase — store indexes in ~/.dwyt/codebase\r\n"+
			"$env:CBM_CACHE_DIR = %s\r\n",
		powerShellLiteral(dwytData),
		powerShellLiteral(dwytHome),
		powerShellLiteral(dwytBin),
		powerShellLiteral(strconv.Itoa(headroomPort)),
		powerShellLiteral(fmt.Sprintf("http://127.0.0.1:%d/v1", headroomPort)),
		powerShellLiteral(fmt.Sprintf("http://127.0.0.1:%d", headroomPort)),
		powerShellLiteral(windowsPathJoin(dwytHome, "codebase")),
	)
	targets := UpstreamTargets(os.Environ(), headroomPort)
	for _, key := range SortedTargetKeys(targets) {
		content += fmt.Sprintf("$env:%s = %s\r\n", key, powerShellLiteral(targets[key]))
	}
	return content
}

func windowsPathJoin(base, name string) string {
	return strings.TrimRight(base, `\/`) + `\` + name
}

func powerShellLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// SetHeadroomPort publishes the actual port selected at runtime. The parent
// shell cannot be mutated by a child daemon, but updating its environment and
// the DWYT-managed env file keeps wrappers, new terminals, and subsequent
// client launches consistent after a fallback from 8787.
func SetHeadroomPort(dwytHome string, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid Headroom port %d", port)
	}
	// Capture custom upstreams before the proxy rewrite overwrites the base
	// URL variables in this process.
	targets := UpstreamTargets(os.Environ(), port)
	portText := strconv.Itoa(port)
	for key, value := range map[string]string{
		"HEADROOM_PORT":      portText,
		"OPENAI_BASE_URL":    fmt.Sprintf("http://127.0.0.1:%d/v1", port),
		"ANTHROPIC_BASE_URL": fmt.Sprintf("http://127.0.0.1:%d", port),
	} {
		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}
	for key, value := range targets {
		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}
	if dwytHome == "" {
		return nil
	}

	name := "env.sh"
	windows := runtime.GOOS == "windows"
	if windows {
		name = "env.ps1"
	}
	envFile := filepath.Join(dwytHome, name)
	content, err := os.ReadFile(envFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	updated := updateHeadroomEnvContent(string(content), port, windows, targets)
	return os.WriteFile(envFile, []byte(updated), 0644)
}

func updateHeadroomEnvContent(content string, port int, windows bool, targets ...map[string]string) string {
	assignments := []struct {
		name  string
		value string
	}{
		{"HEADROOM_PORT", strconv.Itoa(port)},
		{"OPENAI_BASE_URL", fmt.Sprintf("http://127.0.0.1:%d/v1", port)},
		{"ANTHROPIC_BASE_URL", fmt.Sprintf("http://127.0.0.1:%d", port)},
		// Keep the buffered-CCR opt-out present on port republish so a sync of an
		// env file written by an older DWYT heals itself (see unixEnvContent).
		{"HEADROOM_NO_CCR_RESPONSE_HANDLING", "1"},
	}
	// Forwarding targets keep the user's original upstream across port
	// fallbacks. Existing target lines in the file are never dropped.
	for _, targetMap := range targets {
		for _, key := range SortedTargetKeys(targetMap) {
			assignments = append(assignments, struct {
				name  string
				value string
			}{key, targetMap[key]})
		}
	}
	for _, assignment := range assignments {
		line := "export " + assignment.name + "=" + shellEnvValue(assignment.value)
		prefix := "export " + assignment.name + "="
		if windows {
			line = "$env:" + assignment.name + " = " + powerShellLiteral(assignment.value)
			prefix = "$env:" + assignment.name
		}
		content = replaceEnvLine(content, prefix, line)
	}
	return content
}

func shellEnvValue(value string) string {
	if strings.ContainsAny(value, " \t\"'$`\\") {
		return posixShellLiteral(value)
	}
	return value
}

func replaceEnvLine(content, prefix, replacement string) string {
	lineEnding := "\n"
	if strings.Contains(content, "\r\n") {
		lineEnding = "\r\n"
	}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToUpper(trimmed), strings.ToUpper(prefix)) {
			ending := ""
			if strings.HasSuffix(line, "\r") {
				ending = "\r"
			}
			lines[i] = replacement + ending
			return strings.Join(lines, "\n")
		}
	}
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += lineEnding
	}
	return content + replacement + lineEnding
}

func getPowerShellProfiles() []string {
	home, _ := os.UserHomeDir()
	return powerShellProfilesForHome(home)
}

func powerShellProfilesForHome(home string) []string {
	return []string{
		filepath.Join(home, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1"),
		filepath.Join(home, "Documents", "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1"),
	}
}

func injectPowerShellProfileAt(profile, envFile string) error {
	marker := "# dwyt:source"
	line := powerShellProfileSourceLine(envFile)

	data, err := os.ReadFile(profile)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read PowerShell profile %q: %w", profile, err)
	}
	if strings.Contains(string(data), marker) {
		return nil
	}
	f, err := os.OpenFile(profile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("open PowerShell profile %q: %w", profile, err)
	}
	if _, err := fmt.Fprintf(f, "\r\n%s\r\n%s\r\n", marker, line); err != nil {
		if closeErr := f.Close(); closeErr != nil {
			return errors.Join(
				fmt.Errorf("write PowerShell profile %q: %w", profile, err),
				fmt.Errorf("close PowerShell profile %q: %w", profile, closeErr),
			)
		}
		return fmt.Errorf("write PowerShell profile %q: %w", profile, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close PowerShell profile %q: %w", profile, err)
	}
	return nil
}

func powerShellProfileSourceLine(envFile string) string {
	return ". " + powerShellLiteral(envFile)
}

// addToWindowsUserPath adds dir to HKCU\Environment\PATH via reg.exe.
// This is the standard Windows way — no admin required, persists across sessions.
func addToWindowsUserPath(dir string) error {
	// Read current user PATH from registry.
	out, err := runCmd("reg", "query", `HKCU\Environment`, "/v", "PATH")
	currentPath := ""
	if err == nil {
		currentPath = parseWindowsUserPath(string(out))
	}

	// Already in PATH? Compare semicolon-delimited entries. A substring check
	// incorrectly treats C:\\dwyt\\binary as if C:\\dwyt\\bin were present.
	if windowsPathContains(currentPath, dir) {
		return nil
	}

	newPath := dir
	if currentPath != "" {
		newPath = dir + ";" + currentPath
	}

	if _, err := runCmd("reg", "add", `HKCU\Environment`, "/v", "PATH", "/t", "REG_EXPAND_SZ", "/d", newPath, "/f"); err != nil {
		return fmt.Errorf("add %q to Windows user PATH: %w", dir, err)
	}
	return nil
}

func windowsPathContains(pathValue, dir string) bool {
	for _, entry := range strings.Split(pathValue, ";") {
		if strings.EqualFold(strings.TrimSpace(entry), strings.TrimSpace(dir)) {
			return true
		}
	}
	return false
}

// parseWindowsUserPath accepts both the spaces and tabs emitted by reg.exe,
// while preserving spaces in actual path entries (for example Program Files).
func parseWindowsUserPath(output string) string {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || !strings.EqualFold(fields[0], "PATH") {
			continue
		}
		typeIndex := strings.Index(line, fields[1])
		if typeIndex < 0 {
			continue
		}
		return strings.TrimSpace(line[typeIndex+len(fields[1]):])
	}
	return ""
}

func runCmd(name string, args ...string) ([]byte, error) {
	cmd := fmt.Sprintf("%s %s", name, strings.Join(args, " "))
	_ = cmd
	// Use os/exec indirectly to avoid import cycle — call via shell
	// We use a simple approach: write a temp script and run it
	// Actually just use exec directly here
	return execRun(name, args...)
}

// ── PATH symlink (Unix) / copy (Windows) ─────────────────────────────────────

func installBinaryOnPath(dwytBin string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve running executable: %w", err)
	}

	// Resolve the real path — critical on macOS where os.Executable()
	// may return the symlink itself, causing "too many levels of symbolic links".
	realExe, err := filepath.EvalSymlinks(exe)
	if err != nil {
		realExe = exe // fallback to original if resolution fails
	}

	if runtime.GOOS == "windows" {
		dst := filepath.Join(dwytBin, "dwyt.exe")
		if err := copyFile(realExe, dst); err != nil {
			return fmt.Errorf("install Windows launcher %q: %w", dst, err)
		}
		return nil
	}

	// Unix: symlink into ~/.local/bin (usually already in PATH on modern distros).
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory for DWYT launcher: %w", err)
	}
	if home == "" {
		return fmt.Errorf("resolve home directory for DWYT launcher: empty home directory")
	}
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0755); err != nil {
		return fmt.Errorf("create launcher directory %q: %w", localBin, err)
	}

	var errs []error
	for _, link := range []string{
		filepath.Join(localBin, "dwyt"),
		filepath.Join(dwytBin, "dwyt"),
	} {
		// Skip if the link would point to the same on-disk file as the binary.
		// On macOS, /tmp is a symlink to /private/tmp, so a string compare alone
		// misses this — we must resolve the link's parent directory too.
		// Without this, we'd remove the binary and replace it with a symlink to
		// itself, producing "too many levels of symbolic links".
		if sameFile(link, realExe) {
			continue
		}
		// Skip if an existing symlink already points to the right place.
		if existing, err := os.Readlink(link); err == nil && existing == realExe {
			continue
		}
		if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("remove existing launcher %q: %w", link, err))
			continue
		}
		if err := os.Symlink(realExe, link); err != nil {
			errs = append(errs, fmt.Errorf("create launcher %q -> %q: %w", link, realExe, err))
		}
	}
	return errors.Join(errs...)
}

// sameFile reports whether two paths resolve to the same on-disk file. It
// handles hard links and symlinks when both paths exist, then falls back to a
// normalized parent-path comparison for a destination that has not been
// created yet (including macOS's /tmp -> /private/tmp indirection).
func sameFile(path, target string) bool {
	if path == target {
		return true
	}
	pathInfo, pathErr := os.Stat(path)
	targetInfo, targetErr := os.Stat(target)
	if pathErr == nil && targetErr == nil && os.SameFile(pathInfo, targetInfo) {
		return true
	}
	return normalizedFilePath(path) == normalizedFilePath(target)
}

func normalizedFilePath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		return filepath.Join(parent, filepath.Base(abs))
	}
	return filepath.Clean(abs)
}

// copyFile copies through a sibling temporary file and only replaces dst after
// a complete successful write. This is safe for running executables on Unix
// and avoids truncating the destination before a Windows replacement can be
// attempted. On Windows, a locked destination may reject the direct rename;
// in that case we move it aside, install the replacement, and restore it if
// the second rename fails.
func copyFile(src, dst string) (retErr error) {
	// This is essential when `dwyt` was launched from dwytBin already. Opening
	// dst with os.Create would truncate the currently running executable (and
	// its source handle) before any bytes could be copied.
	if sameFile(src, dst) {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := in.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close source executable %q: %w", src, closeErr))
		}
	}()

	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".dwyt-"+filepath.Base(dst)+"-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	tmpClosed := false
	defer func() {
		if !tmpClosed {
			if closeErr := tmp.Close(); closeErr != nil {
				retErr = errors.Join(retErr, fmt.Errorf("close temporary executable %q: %w", tmpName, closeErr))
			}
		}
		if removeErr := os.Remove(tmpName); removeErr != nil && !os.IsNotExist(removeErr) {
			retErr = errors.Join(retErr, fmt.Errorf("remove temporary executable %q: %w", tmpName, removeErr))
		}
	}()

	if _, err := io.Copy(tmp, in); err != nil {
		return fmt.Errorf("copy executable %q to %q: %w", src, dst, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary executable %q: %w", tmpName, err)
	}
	tmpClosed = true

	// The normal path is atomic because the temporary lives alongside dst.
	if err := os.Rename(tmpName, dst); err == nil {
		return nil
	} else if _, statErr := os.Stat(dst); statErr != nil {
		return fmt.Errorf("install replacement executable %q: %w", dst, err)
	}

	// Windows cannot replace a locked executable in one rename. Never delete
	// the old binary first: move it aside and restore it on any failure.
	backup := dst + ".old"
	if err := os.Remove(backup); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove stale executable backup %q: %w", backup, err)
	}
	if err := os.Rename(dst, backup); err != nil {
		return fmt.Errorf("move existing executable aside: %w", err)
	}
	if err := os.Rename(tmpName, dst); err != nil {
		if restoreErr := os.Rename(backup, dst); restoreErr != nil {
			return errors.Join(
				fmt.Errorf("install replacement executable: %w", err),
				fmt.Errorf("restore existing executable: %w", restoreErr),
			)
		}
		return fmt.Errorf("install replacement executable: %w", err)
	}
	if err := os.Remove(backup); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove replaced executable backup %q: %w", backup, err)
	}
	return nil
}
