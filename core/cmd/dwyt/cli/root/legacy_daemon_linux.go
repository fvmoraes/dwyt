package root

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// Pre-record installations have no durable ownership token. Only a locally
// installed daemon with an explicit matching home can be identified safely.
// Hold a pidfd throughout inspection so a recycled PID cannot be signalled.
func stopLegacyDaemon() {
	bin := filepath.Join(DwytBin, "dwyt")
	if _, err := os.Stat(bin); err != nil {
		return
	}
	entries, _ := os.ReadDir("/proc")
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 || pid == os.Getpid() {
			continue
		}
		dir := filepath.Join("/proc", entry.Name())
		exe, err := os.Readlink(filepath.Join(dir, "exe"))
		if err != nil || exe != bin {
			continue
		}
		fd, err := unix.PidfdOpen(pid, 0)
		if err != nil {
			continue
		}
		exe, _ = os.Readlink(filepath.Join(dir, "exe"))
		args, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
		env, _ := os.ReadFile(filepath.Join(dir, "environ"))
		if exe == bin && string(args) == bin+"\x00daemon\x00" &&
			bytes.Contains(append([]byte{0}, env...), []byte("\x00DWYT_HOME="+DwytHome+"\x00")) {
			_ = unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0)
		}
		_ = unix.Close(fd)
	}
}
