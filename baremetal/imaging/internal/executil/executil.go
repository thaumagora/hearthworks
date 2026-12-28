package executil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// CommandSpec identifies a command and its explicit argument vector.
type CommandSpec struct {
	Name string
	Args []string
}

// CmdResult holds captured outputs and exit status from an executed command.
type CmdResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// Runner abstracts external command and pipeline execution for testability.
type Runner interface {
	LookPath(file string) (string, error)
	Run(ctx context.Context, name string, args ...string) (CmdResult, error)
	RunWithStdin(ctx context.Context, stdin io.Reader, name string, args ...string) (CmdResult, error)
	RunToWriter(ctx context.Context, stdout io.Writer, name string, args ...string) ([]byte, error)
	RunPipelineToWriter(ctx context.Context, stdout io.Writer, first, second CommandSpec) error
	RunPipeline(ctx context.Context, first, second CommandSpec) (CmdResult, error)
}

// OSRunner executes real commands via os/exec with context cancellation.
type OSRunner struct{}

// NewOSRunner creates a Runner backed by os/exec.
func NewOSRunner() *OSRunner {
	return &OSRunner{}
}

func (r *OSRunner) LookPath(file string) (string, error) {
	return resolveExecutable(file)
}

func resolveExecutable(file string) (string, error) {
	if p, err := exec.LookPath(file); err == nil {
		return p, nil
	} else if strings.ContainsRune(file, os.PathSeparator) || !pathIncludesSystemBin(os.Getenv("PATH")) {
		return "", err
	}
	for _, dir := range []string{"/usr/sbin", "/sbin"} {
		candidate := filepath.Join(dir, file)
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() && info.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
	}
	return exec.LookPath(file)
}

func pathIncludesSystemBin(pathEnv string) bool {
	for _, entry := range filepath.SplitList(pathEnv) {
		if entry == "/usr/bin" || entry == "/bin" {
			return true
		}
	}
	return false
}

func (r *OSRunner) Run(ctx context.Context, name string, args ...string) (CmdResult, error) {
	return r.RunWithStdin(ctx, nil, name, args...)
}

func newCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	if resolved, err := resolveExecutable(name); err == nil {
		name = resolved
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func (r *OSRunner) RunWithStdin(ctx context.Context, stdin io.Reader, name string, args ...string) (CmdResult, error) {
	cmd := newCommand(ctx, name, args...)
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	res := CmdResult{
		Stdout:   stdout.Bytes(),
		Stderr:   stderr.Bytes(),
		ExitCode: exitCodeFromError(err),
	}
	if err != nil {
		return res, formatCmdError(name, res.ExitCode, res.Stderr, err)
	}
	return res, nil
}

func (r *OSRunner) RunToWriter(ctx context.Context, stdout io.Writer, name string, args ...string) ([]byte, error) {
	cmd := newCommand(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stdout = stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		return stderr.Bytes(), formatCmdError(name, exitCodeFromError(err), stderr.Bytes(), err)
	}
	return stderr.Bytes(), nil
}

// RunPipelineToWriter streams first's stdout directly into second's stdin and
// writes second's stdout to stdout. Both processes are always waited on, and
// failure or context cancellation terminates the sibling process group cleanly.
func (r *OSRunner) RunPipelineToWriter(ctx context.Context, stdout io.Writer, first, second CommandSpec) error {
	pipeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	pr, pw, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("create pipeline pipe for %s | %s: %w", first.Name, second.Name, err)
	}

	cmd1 := newCommand(pipeCtx, first.Name, first.Args...)
	var stderr1 bytes.Buffer
	cmd1.Stdout = pw
	cmd1.Stderr = &stderr1

	cmd2 := newCommand(pipeCtx, second.Name, second.Args...)
	var stderr2 bytes.Buffer
	cmd2.Stdin = pr
	cmd2.Stdout = stdout
	cmd2.Stderr = &stderr2

	if err := cmd1.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return fmt.Errorf("start %s: %w", first.Name, err)
	}
	// Parent closes write end once cmd1 inherits it so cmd2 observes EOF on exit.
	if err := pw.Close(); err != nil {
		cancel()
		_ = pr.Close()
		_ = cmd1.Wait()
		return fmt.Errorf("close pipeline write end after starting %s: %w", first.Name, err)
	}

	if err := cmd2.Start(); err != nil {
		cancel()
		_ = pr.Close()
		_ = cmd1.Wait()
		return fmt.Errorf("start %s: %w", second.Name, err)
	}
	// Parent closes read end once cmd2 inherits it so cmd1 observes SIGPIPE if cmd2 exits early.
	if err := pr.Close(); err != nil {
		cancel()
		_ = cmd1.Wait()
		_ = cmd2.Wait()
		return fmt.Errorf("close pipeline read end after starting %s: %w", second.Name, err)
	}

	errCh1 := make(chan error, 1)
	errCh2 := make(chan error, 1)

	go func() {
		errCh1 <- cmd1.Wait()
	}()
	go func() {
		errCh2 <- cmd2.Wait()
	}()

	var err1, err2 error
	done1, done2 := false, false
	for !done1 || !done2 {
		select {
		case err1 = <-errCh1:
			done1 = true
			if err1 != nil {
				cancel()
			}
		case err2 = <-errCh2:
			done2 = true
			if err2 != nil {
				cancel()
			}
		}
	}

	if ctx.Err() != nil {
		return fmt.Errorf("pipeline %s | %s cancelled: %w", first.Name, second.Name, ctx.Err())
	}

	var errs []error
	if err1 != nil {
		errs = append(errs, formatCmdError(first.Name, exitCodeFromError(err1), stderr1.Bytes(), err1))
	}
	if err2 != nil {
		errs = append(errs, formatCmdError(second.Name, exitCodeFromError(err2), stderr2.Bytes(), err2))
	}
	if len(errs) > 0 {
		return fmt.Errorf("pipeline %s | %s failed: %w", first.Name, second.Name, errors.Join(errs...))
	}
	return nil
}

// RunPipeline runs first | second and captures second's stdout.
func (r *OSRunner) RunPipeline(ctx context.Context, first, second CommandSpec) (CmdResult, error) {
	var stdout bytes.Buffer
	err := r.RunPipelineToWriter(ctx, &stdout, first, second)
	res := CmdResult{
		Stdout:   stdout.Bytes(),
		ExitCode: exitCodeFromError(err),
	}
	if err != nil {
		if res.ExitCode == 0 {
			res.ExitCode = 1
		}
		return res, err
	}
	return res, nil
}

func exitCodeFromError(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

func formatCmdError(name string, exitCode int, stderr []byte, err error) error {
	msg := strings.TrimSpace(string(stderr))
	if msg != "" {
		// Keep error readable by limiting to first 300 chars.
		if len(msg) > 300 {
			msg = msg[:300] + "..."
		}
		return fmt.Errorf("%s failed (exit=%d): %s: %w", name, exitCode, msg, err)
	}
	return fmt.Errorf("%s failed (exit=%d): %w", name, exitCode, err)
}
