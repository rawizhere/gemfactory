package downloader

import (
	"context"
	"os/exec"
	"syscall"
)

// command is exec.CommandContext that kills the whole process group: yt-dlp's ffmpeg child would otherwise keep the pipes open.
func command(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd
}
