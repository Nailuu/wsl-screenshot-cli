package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nailuu/wsl-screenshot-cli/internal/daemon"
	"github.com/nailuu/wsl-screenshot-cli/internal/platform"
)

func TestStart_FailsOnWSLCheckError(t *testing.T) {
	origCheck := platform.CheckWSLEnvironment
	defer func() { platform.CheckWSLEnvironment = origCheck }()

	wslErr := fmt.Errorf("not a WSL environment")
	platform.CheckWSLEnvironment = func() error { return wslErr }

	// Reset flags to defaults before test
	interval = 250
	outputDir = t.TempDir()
	daemonize = true
	verbose = false

	err := startCmd.RunE(startCmd, nil)
	if err == nil {
		t.Fatal("expected error from WSL check, got nil")
	}
	if err.Error() != wslErr.Error() {
		t.Errorf("expected WSL error %q, got %q", wslErr, err)
	}
}

func TestStart_FailsOnInteropCheckError(t *testing.T) {
	origWSL := platform.CheckWSLEnvironment
	origInterop := platform.CheckWSLInterop
	defer func() {
		platform.CheckWSLEnvironment = origWSL
		platform.CheckWSLInterop = origInterop
	}()

	platform.CheckWSLEnvironment = func() error { return nil }
	interopErr := fmt.Errorf("WSL interop is disabled")
	platform.CheckWSLInterop = func() error { return interopErr }

	interval = 250
	outputDir = t.TempDir()
	daemonize = false
	verbose = false

	err := startCmd.RunE(startCmd, nil)
	if err == nil {
		t.Fatal("expected error from interop check, got nil")
	}
	if err.Error() != interopErr.Error() {
		t.Errorf("expected interop error %q, got %q", interopErr, err)
	}
}

func TestStart_InvalidInterval(t *testing.T) {
	tests := []struct {
		name     string
		interval int
	}{
		{"too_low", 50},
		{"too_high", 6000},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			interval = tt.interval
			outputDir = t.TempDir()
			daemonize = false
			verbose = false

			err := startCmd.RunE(startCmd, nil)
			if err == nil {
				t.Fatalf("expected error for interval %d, got nil", tt.interval)
			}
		})
	}
}

func TestStart_ForegroundResolvesRelativeOutputDir(t *testing.T) {
	baseDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("eval symlinks: %v", err)
	}

	workDir := filepath.Join(baseDir, "workspace")
	binDir := filepath.Join(baseDir, "bin")
	if err := os.MkdirAll(workDir, 0750); err != nil {
		t.Fatalf("mkdir workDir: %v", err)
	}
	if err := os.MkdirAll(binDir, 0750); err != nil {
		t.Fatalf("mkdir binDir: %v", err)
	}

	wslpathArgFile := filepath.Join(baseDir, "wslpath_arg.txt")
	psUpdateFile := filepath.Join(baseDir, "ps_update.txt")

	fakeWslpath := "#!/bin/sh\n" +
		"if [ \"$(pwd)\" != \"/\" ]; then\n" +
		"  echo \"expected cwd /, got $(pwd)\" >&2\n" +
		"  exit 1\n" +
		"fi\n" +
		"case \"$2\" in\n" +
		"  /*) printf '%s\\n' \"$2\" > \"" + wslpathArgFile + "\"; printf '\\\\\\\\wsl$\\\\Ubuntu\\\\fake.png\\n' ;;\n" +
		"  *) echo \"expected absolute path, got $2\" >&2; exit 1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(binDir, "wslpath"), []byte(fakeWslpath), 0755); err != nil {
		t.Fatalf("write fake wslpath: %v", err)
	}

	fakePS := "#!/bin/sh\n" +
		"echo READY\n" +
		"sent=0\n" +
		"while IFS= read -r line; do\n" +
		"  case \"$line\" in\n" +
		"    EXIT) exit 0 ;;\n" +
		"    CHECK)\n" +
		"      if [ \"$sent\" -eq 0 ]; then\n" +
		"        sent=1\n" +
		"        echo IMAGE\n" +
		"        echo aGVsbG8=\n" +
		"        echo END\n" +
		"      else\n" +
		"        echo NONE\n" +
		"      fi\n" +
		"      ;;\n" +
		"    UPDATE\\|*)\n" +
		"      printf '%s\\n' \"$line\" > \"" + psUpdateFile + "\"\n" +
		"      echo OK\n" +
		"      ;;\n" +
		"  esac\n" +
		"done\n"
	if err := os.WriteFile(filepath.Join(binDir, "powershell.exe"), []byte(fakePS), 0755); err != nil {
		t.Fatalf("write fake powershell.exe: %v", err)
	}

	origWSL := platform.CheckWSLEnvironment
	origInterop := platform.CheckWSLInterop
	origPid := daemon.PidFile
	origState := daemon.StateFile
	origLog := daemon.LogFile
	origOut := daemon.Output
	t.Cleanup(func() {
		platform.CheckWSLEnvironment = origWSL
		platform.CheckWSLInterop = origInterop
		daemon.PidFile = origPid
		daemon.StateFile = origState
		daemon.LogFile = origLog
		daemon.Output = origOut
		startCmd.SetContext(context.Background())
	})

	platform.CheckWSLEnvironment = func() error { return nil }
	platform.CheckWSLInterop = func() error { return nil }
	daemon.PidFile = filepath.Join(baseDir, "test.pid")
	daemon.StateFile = filepath.Join(baseDir, "test.state")
	daemon.LogFile = filepath.Join(baseDir, "test.log")
	daemon.Output = io.Discard

	t.Chdir(workDir)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startCmd.SetContext(ctx)

	interval = 100
	outputDir = "./shots"
	daemonize = false
	verbose = false
	quiet = false

	done := make(chan error, 1)
	go func() {
		done <- startCmd.RunE(startCmd, nil)
	}()

	deadline := time.Now().Add(3 * time.Second)
	var stateObserved string
	for time.Now().Before(deadline) {
		if stateObserved == "" {
			if b, err := os.ReadFile(daemon.StateFile); err == nil {
				stateObserved = strings.TrimSpace(string(b))
			}
		}
		if _, err := os.Stat(psUpdateFile); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("startCmd.RunE() returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("startCmd.RunE() did not exit after context cancel")
	}

	wantShotsDir := filepath.Join(workDir, "shots")
	if stateObserved != wantShotsDir {
		t.Errorf("StateFile outputDir = %q, want %q", stateObserved, wantShotsDir)
	}

	gotArgBytes, err := os.ReadFile(wslpathArgFile)
	if err != nil {
		t.Fatalf("wslpath was not invoked with resolved path: %v", err)
	}
	gotWslArg := strings.TrimSpace(string(gotArgBytes))
	rel, err := filepath.Rel(wantShotsDir, gotWslArg)
	if err != nil || strings.HasPrefix(rel, "..") {
		t.Errorf("wslpath received %q, expected file inside %q", gotWslArg, wantShotsDir)
	}
	if _, err := os.Stat(gotWslArg); err != nil {
		t.Errorf("saved screenshot missing at %q: %v", gotWslArg, err)
	}
}
