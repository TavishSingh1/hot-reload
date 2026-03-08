package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

type config struct {
	root     string
	buildCmd string
	execCmd  string
}

type fileState struct {
	modTime int64
	size    int64
}

var ignoredDirs = map[string]struct{}{
	".git":         {},
	".idea":        {},
	".vscode":      {},
	"node_modules": {},
	"bin":          {},
	"build":        {},
	"dist":         {},
	"tmp":          {},
	"vendor":       {},
}

func main() {
	cfg := parseFlags()
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	if err := run(cfg, logger); err != nil {
		logger.Error("hotreload exited", "error", err)
		os.Exit(1)
	}
}

func parseFlags() config {
	var cfg config
	flag.StringVar(&cfg.root, "root", "", "directory to watch")
	flag.StringVar(&cfg.buildCmd, "build", "", "build command")
	flag.StringVar(&cfg.execCmd, "exec", "", "run command")
	flag.Parse()

	if cfg.root == "" || cfg.buildCmd == "" || cfg.execCmd == "" {
		fmt.Fprintln(os.Stderr, "usage: hotreload --root <project-folder> --build \"<build-command>\" --exec \"<run-command>\"")
		os.Exit(2)
	}

	absRoot, err := filepath.Abs(cfg.root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid root path: %v\n", err)
		os.Exit(2)
	}
	cfg.root = absRoot

	return cfg
}

func run(cfg config, logger *slog.Logger) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	changeCh := make(chan string, 32)
	triggerCh := make(chan struct{}, 1)
	doneCh := make(chan struct{})
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		scanLoop(ctx, cfg.root, 250*time.Millisecond, changeCh, logger)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		debounceLoop(ctx, changeCh, 300*time.Millisecond, triggerCh, logger)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		buildRunLoop(ctx, cfg, triggerCh, logger)
		close(doneCh)
	}()

	// Initial build trigger.
	trigger(triggerCh)

	<-doneCh
	cancel()
	wg.Wait()
	return nil
}

func scanLoop(ctx context.Context, root string, interval time.Duration, changeCh chan<- string, logger *slog.Logger) {
	t := time.NewTicker(interval)
	defer t.Stop()

	prev, err := snapshot(root)
	if err != nil {
		logger.Error("initial scan failed", "error", err)
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			next, err := snapshot(root)
			if err != nil {
				logger.Error("scan failed", "error", err)
				continue
			}
			reasons := diff(prev, next)
			if len(reasons) > 0 {
				sort.Strings(reasons)
				triggerReason := reasons[0]
				if len(reasons) > 1 {
					triggerReason = fmt.Sprintf("%s (+%d changes)", reasons[0], len(reasons)-1)
				}
				nonBlockingSend(changeCh, triggerReason)
			}
			prev = next
		}
	}
}

func debounceLoop(ctx context.Context, changeCh <-chan string, window time.Duration, triggerCh chan<- struct{}, logger *slog.Logger) {
	var timer *time.Timer
	var timerCh <-chan time.Time
	lastReason := "initial build"

	for {
		select {
		case <-ctx.Done():
			return
		case reason := <-changeCh:
			lastReason = reason
			if timer == nil {
				timer = time.NewTimer(window)
				timerCh = timer.C
				continue
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(window)
		case <-timerCh:
			logger.Info("change detected, scheduling rebuild", "reason", lastReason)
			trigger(triggerCh)
			timerCh = nil
		}
	}
}

func buildRunLoop(ctx context.Context, cfg config, triggerCh <-chan struct{}, logger *slog.Logger) {
	var running *exec.Cmd

	for {
		select {
		case <-ctx.Done():
			stopProcess("server", running, logger)
			return
		case <-triggerCh:
		}

		// Coalesce pending triggers.
		for {
			select {
			case <-triggerCh:
			default:
				goto rebuild
			}
		}

	rebuild:
		buildCtx, cancelBuild := context.WithCancel(ctx)
		buildDone := make(chan error, 1)
		go func() {
			buildDone <- runForegroundCommand(buildCtx, cfg.root, cfg.buildCmd, "build", logger)
		}()

		cancelled := false
	waitBuild:
		for {
			select {
			case <-ctx.Done():
				cancelBuild()
				_ = <-buildDone
				stopProcess("server", running, logger)
				return
			case <-triggerCh:
				cancelled = true
				cancelBuild()
				_ = <-buildDone
				logger.Info("discarded stale build; rebuilding latest state")
				break waitBuild
			case err := <-buildDone:
				cancelBuild()
				if cancelled || errors.Is(err, context.Canceled) {
					break waitBuild
				}
				if err != nil {
					logger.Error("build failed", "error", err)
					break waitBuild
				}

				stopProcess("server", running, logger)
				nextCmd, err := startBackgroundCommand(ctx, cfg.root, cfg.execCmd, "server", logger)
				if err != nil {
					logger.Error("failed to start server", "error", err)
					break waitBuild
				}
				running = nextCmd
				logger.Info("server restarted")
				break waitBuild
			}
		}
	}
}

func startBackgroundCommand(ctx context.Context, cwd, raw, label string, logger *slog.Logger) (*exec.Cmd, error) {
	cmd := shellCommand(ctx, raw)
	cmd.Dir = cwd
	setCommandGroup(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	go streamLogs(stdout, label, "stdout", logger)
	go streamLogs(stderr, label, "stderr", logger)
	go func() {
		err := cmd.Wait()
		if err != nil {
			logger.Error("process exited", "process", label, "error", err)
			return
		}
		logger.Info("process exited", "process", label)
	}()

	return cmd, nil
}

func runForegroundCommand(ctx context.Context, cwd, raw, label string, logger *slog.Logger) error {
	cmd := shellCommand(ctx, raw)
	cmd.Dir = cwd
	setCommandGroup(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}
	go streamLogs(stdout, label, "stdout", logger)
	go streamLogs(stderr, label, "stderr", logger)

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	select {
	case <-ctx.Done():
		killProcessTree(cmd)
		<-done
		return ctx.Err()
	case err := <-done:
		return err
	}
}

func stopProcess(label string, cmd *exec.Cmd, logger *slog.Logger) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	logger.Info("stopping process", "process", label, "pid", cmd.Process.Pid)
	killProcessTree(cmd)
}

func streamLogs(r io.Reader, procName, stream string, logger *slog.Logger) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		logger.Info(sc.Text(), "process", procName, "stream", stream)
	}
}

func shellCommand(ctx context.Context, raw string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "cmd", "/C", raw)
	}
	return exec.CommandContext(ctx, "sh", "-c", raw)
}

func snapshot(root string) (map[string]fileState, error) {
	out := make(map[string]fileState, 128)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}

		name := d.Name()
		if d.IsDir() {
			if shouldIgnoreDir(name) && path != root {
				return filepath.SkipDir
			}
			return nil
		}
		if shouldIgnoreFile(name) {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return nil
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		out[filepath.ToSlash(rel)] = fileState{
			modTime: info.ModTime().UnixNano(),
			size:    info.Size(),
		}
		return nil
	})
	return out, err
}

func diff(prev, next map[string]fileState) []string {
	var changes []string

	for path, n := range next {
		p, ok := prev[path]
		if !ok {
			changes = append(changes, "created "+path)
			continue
		}
		if p.modTime != n.modTime || p.size != n.size {
			changes = append(changes, "updated "+path)
		}
	}
	for path := range prev {
		if _, ok := next[path]; !ok {
			changes = append(changes, "deleted "+path)
		}
	}

	return changes
}

func shouldIgnoreDir(name string) bool {
	_, ok := ignoredDirs[name]
	return ok
}

func shouldIgnoreFile(name string) bool {
	if strings.HasPrefix(name, ".#") {
		return true
	}
	if strings.HasSuffix(name, "~") ||
		strings.HasSuffix(name, ".swp") ||
		strings.HasSuffix(name, ".swx") ||
		strings.HasSuffix(name, ".tmp") ||
		strings.HasSuffix(name, ".temp") {
		return true
	}
	return false
}

func trigger(ch chan<- struct{}) {
	nonBlockingSend(ch, struct{}{})
}

func nonBlockingSend[T any](ch chan<- T, v T) {
	select {
	case ch <- v:
	default:
	}
}

