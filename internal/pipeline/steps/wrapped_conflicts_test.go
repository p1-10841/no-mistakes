//go:build !windows

package steps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/config"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/scm"
)

// wrappedConflictRepo has a feature branch with two commits that each conflict
// with main, in a file whose name Git would quote.
func wrappedConflictRepo(t *testing.T) (dir, base, head, target string) {
	t.Helper()
	dir = t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(message string) string {
		gitCmd(t, dir, "add", "-A")
		gitCmd(t, dir, "commit", "-m", message)
		return gitCmd(t, dir, "rev-parse", "HEAD")
	}
	gitCmd(t, dir, "init", "-b", "main")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "config", "user.email", "test@test.com")
	write("perché.txt", "base\n")
	write("two.txt", "base\n")
	write("other.txt", "base\n")
	base = commit("base")
	gitCmd(t, dir, "checkout", "-b", "feature")
	write("perché.txt", "feature\n")
	commit("first")
	write("two.txt", "feature\n")
	head = commit("second")
	gitCmd(t, dir, "checkout", "main")
	write("perché.txt", "main\n")
	write("two.txt", "main\n")
	target = commit("main")
	gitCmd(t, dir, "checkout", "feature")
	return dir, base, head, target
}

func TestWrappedAgentOnlyEditsFilesAndThePipelineConcludes(t *testing.T) {
	for _, merging := range []bool{false, true} {
		dir, base, head, target := wrappedConflictRepo(t)
		ag := &mockAgent{name: "test", runFn: func(_ context.Context, _ agent.RunOpts) (*agent.Result, error) {
			for _, name := range []string{"perché.txt", "two.txt"} {
				raw, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					return nil, err
				}
				if strings.Contains(string(raw), "<<<<<<<") {
					if err := os.WriteFile(filepath.Join(dir, name), []byte("main\nfeature\n"), 0o644); err != nil {
						return nil, err
					}
				}
			}
			return &agent.Result{Output: json.RawMessage(`{"summary":"kept both"}`)}, nil
		}}
		sctx := newTestContext(t, ag, dir, base, head, config.Commands{})
		sctx.Config.ExecWrapper = "/usr/bin/true"
		integrate, wantCalls := rebaseWithAgent, 2
		if merging {
			integrate, wantCalls = mergeWithAgent, 1
		}
		if err := integrate(context.Background(), sctx, target); err != nil {
			t.Fatalf("merging=%v: %v", merging, err)
		}
		if len(ag.calls) != wantCalls {
			t.Errorf("merging=%v: agent calls = %d, want %d", merging, len(ag.calls), wantCalls)
		}
		for _, name := range []string{"perché.txt", "two.txt"} {
			if got := gitCmd(t, dir, "show", "HEAD:"+name); got != "main\nfeature" {
				t.Errorf("merging=%v: %s = %q", merging, name, got)
			}
		}
		gitCmd(t, dir, "merge-base", "--is-ancestor", target, "HEAD")
		if merging {
			gitCmd(t, dir, "merge-base", "--is-ancestor", head, "HEAD")
		}
		if status := gitCmd(t, dir, "status", "--porcelain"); status != "" {
			t.Errorf("merging=%v: worktree not clean: %q", merging, status)
		}
	}
}

func TestWrappedConflictResolutionIsRefusedAndTheBranchRestored(t *testing.T) {
	for name, edit := range map[string]func(dir string) error{
		"markers left": func(string) error { return nil },
		"unrelated file": func(dir string) error {
			if err := os.WriteFile(filepath.Join(dir, "perché.txt"), []byte("ok\n"), 0o644); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, "other.txt"), []byte("changed\n"), 0o644)
		},
		"new file": func(dir string) error {
			if err := os.WriteFile(filepath.Join(dir, "perché.txt"), []byte("ok\n"), 0o644); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new\n"), 0o644)
		},
	} {
		t.Run(name, func(t *testing.T) {
			for operation, integrate := range map[string]func(context.Context, *pipeline.StepContext, string) error{"rebase": rebaseWithAgent, "merge": mergeWithAgent} {
				dir, base, head, target := wrappedConflictRepo(t)
				if err := os.WriteFile(filepath.Join(dir, "mine.txt"), []byte("mine\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				ag := &mockAgent{name: "test", runFn: func(_ context.Context, _ agent.RunOpts) (*agent.Result, error) {
					return &agent.Result{Output: json.RawMessage(`{"summary":"done"}`)}, edit(dir)
				}}
				sctx := newTestContext(t, ag, dir, base, head, config.Commands{})
				sctx.Config.ExecWrapper = "/usr/bin/true"
				if err := integrate(context.Background(), sctx, target); err == nil {
					t.Fatalf("%s: expected a refusal", operation)
				}
				if got := gitCmd(t, dir, "rev-parse", "HEAD"); got != head {
					t.Errorf("%s: HEAD = %s, want %s", operation, got, head)
				}
				if rebaseInProgress(context.Background(), dir) || mergeInProgress(context.Background(), dir) {
					t.Errorf("%s left in progress", operation)
				}
				// Nothing the agent wrote survives; a file that was there before does.
				if got := gitCmd(t, dir, "status", "--porcelain"); got != "?? mine.txt" {
					t.Errorf("%s: status = %q", operation, got)
				}
			}
		})
	}
}

func TestWrappedCIRepairRebasesInThePipeline(t *testing.T) {
	for name, checks := range map[string][]string{"conflict only": nil, "conflict and failing check": {"test"}} {
		t.Run(name, func(t *testing.T) {
			dir, base, head, target := wrappedConflictRepo(t)
			var prompts []string
			ag := &mockAgent{name: "test", runFn: func(_ context.Context, opts agent.RunOpts) (*agent.Result, error) {
				prompts = append(prompts, opts.Prompt)
				if !rebaseInProgress(context.Background(), dir) {
					if err := os.WriteFile(filepath.Join(dir, "other.txt"), []byte("repaired\n"), 0o644); err != nil {
						return nil, err
					}
					return &agent.Result{Output: json.RawMessage(`{"summary":"repair test","code_change_needed":true}`)}, nil
				}
				for _, file := range []string{"perché.txt", "two.txt"} {
					raw, _ := os.ReadFile(filepath.Join(dir, file))
					if strings.Contains(string(raw), "<<<<<<<") {
						if err := os.WriteFile(filepath.Join(dir, file), []byte("main\nfeature\n"), 0o644); err != nil {
							return nil, err
						}
					}
				}
				return &agent.Result{Output: json.RawMessage(`{"summary":"kept both"}`)}, nil
			}}
			sctx := newTestContextWithDBRecords(t, ag, dir, base, head, config.Commands{})
			sctx.Config.ExecWrapper = "/usr/bin/true"
			repair, err := (&CIStep{}).autoFixCI(sctx, &forgejoLogTestHost{}, &scm.PR{Number: "42", BaseBranch: "main"}, ciTargetsFor(checks, true))
			if err != nil {
				t.Fatal(err)
			}
			if !repair.HeadAdvanced || !repair.Revalidate {
				t.Errorf("repair = %+v, want a local repair that is reviewed again", repair)
			}
			if want := 2 + len(checks); len(prompts) != want {
				t.Fatalf("agent calls = %d, want %d", len(prompts), want)
			}
			gitCmd(t, dir, "merge-base", "--is-ancestor", target, "HEAD")
			if len(checks) > 0 {
				if got := gitCmd(t, dir, "show", "HEAD:other.txt"); got != "repaired" {
					t.Errorf("other.txt = %q", got)
				}
				if last := prompts[2]; strings.Contains(last, "rebase onto the base branch and resolve") || !strings.Contains(last, "already rebased") {
					t.Errorf("the repair prompt still asks for a rebase:\n%s", last)
				}
			}
		})
	}
}
