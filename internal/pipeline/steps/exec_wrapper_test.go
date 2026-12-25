//go:build !windows

package steps

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
)

func TestRepositoryCommandsRunUnderTheExecWrapper(t *testing.T) {
	dir := t.TempDir()
	wrapper := filepath.Join(t.TempDir(), "wrapper")
	script := "#!/bin/sh\nfor a; do shift; [ \"$a\" = -- ] && break; echo \"$a\"; done\nWRAPPED=yes exec \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sctx := &pipeline.StepContext{Ctx: context.Background(), WorkDir: dir, Config: &config.Config{ExecWrapper: wrapper}}
	for name, run := range map[string]func() (string, int, error){
		"step command":       func() (string, int, error) { return runStepShellCommand(sctx, "echo in=$WRAPPED; exit 7") },
		"configured command": func() (string, int, error) { return executeRepositoryCommand(sctx, "test", "echo in=$WRAPPED; exit 7") },
	} {
		out, code, err := run()
		if err != nil || code != 7 {
			t.Fatalf("%s: code = %d, err = %v", name, code, err)
		}
		if !strings.Contains(out, "in=yes") || !strings.Contains(out, "--role=command") || !strings.Contains(out, "--dir="+dir) {
			t.Errorf("%s did not run under the wrapper: %q", name, out)
		}
	}
	sctx.Config.ExecWrapper = filepath.Join(dir, "missing")
	if out, _, err := runStepShellCommand(sctx, "echo unwrapped"); err == nil || strings.Contains(out, "unwrapped") {
		t.Errorf("a missing wrapper must stop the command, got %q, %v", out, err)
	}
}
