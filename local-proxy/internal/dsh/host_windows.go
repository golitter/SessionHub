package dsh

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func hostCommand(ctx context.Context, path string, args []string) *exec.Cmd {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat":
		// npm installs a command shim. Expand its path once inside quotes.
		// All arguments here are fixed; prompts and IDs only travel over HTTP.
		cmd := exec.CommandContext(ctx, "cmd.exe")
		cmd.Env = append(cmd.Environ(), "SESSIONHUB_DSH_CMD="+path)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CmdLine: `cmd.exe /d /v:off /s /c ""%SESSIONHUB_DSH_CMD%" ` + strings.Join(args, " ") + `"`,
		}
		return cmd
	}
	return exec.CommandContext(ctx, path, args...)
}

// Killing only cmd.exe would leave npm's Node process holding the session.
// A job also releases the tree if the proxy itself is forcibly stopped.
func trackHost(ctx context.Context, process *os.Process) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	closeJob := func() { windows.CloseHandle(job) }
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		closeJob()
		return nil, err
	}
	child, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(process.Pid))
	if err != nil {
		closeJob()
		return nil, err
	}
	defer windows.CloseHandle(child)
	if err := windows.AssignProcessToJobObject(job, child); err != nil {
		closeJob()
		return nil, err
	}
	// A shim's child inherits the output pipe. Close the job on cancellation
	// before Wait waits for EOF, and also when the launcher exits on its own.
	release := sync.OnceFunc(closeJob)
	stop := context.AfterFunc(ctx, release)
	return func() {
		stop()
		release()
	}, nil
}
