package steps

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/git"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
	"github.com/kunchenguid/no-mistakes/internal/testguidance"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

// agentsAreWrapped reports whether agents run under exec_wrapper, where the
// repository's Git directory may be read-only for them.
func agentsAreWrapped(sctx *pipeline.StepContext) bool {
	return sctx.Config != nil && sctx.Config.ExecWrapper != ""
}

// concludeConflictsForAgent finishes a rebase or merge that stopped on
// conflicts when agents run under exec_wrapper. The agent only edits the
// conflicted files; every Git write happens here, outside the wrapper. A rebase
// can stop once per replayed commit, so it loops until Git is done. Any failure
// aborts the operation, which puts the branch back where it was.
func concludeConflictsForAgent(ctx context.Context, sctx *pipeline.StepContext, targetRef string, merging bool) (err error) {
	operation, finish := "rebase", []string{"-c", "rerere.enabled=false", "rebase", "--continue"}
	if merging {
		operation, finish = "merge", []string{"-c", "rerere.enabled=false", "commit", "--no-edit"}
	}
	inProgress := func() bool {
		return rebaseInProgress(ctx, sctx.WorkDir) || mergeInProgress(ctx, sctx.WorkDir)
	}
	untracked, err := untrackedPaths(ctx, sctx.WorkDir)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			// The step's own context may be what ended: the restore must still run.
			err = errors.Join(err, restoreAfterConflict(context.WithoutCancel(ctx), sctx.WorkDir, operation, untracked))
		}
	}()
	for inProgress() {
		files, err := gitPaths(ctx, sctx.WorkDir, "diff", "--name-only", "--diff-filter=U", "-z")
		if err != nil {
			return fmt.Errorf("list conflicted files: %w", err)
		}
		if len(files) == 0 {
			return fmt.Errorf("%s onto %s stopped without conflicts", operation, targetRef)
		}
		// The restore resets tracked files, so it must find no earlier edits.
		if err := onlyConflictsDiffer(ctx, sctx.WorkDir, files, untracked); err != nil {
			return fmt.Errorf("before the agent ran: %w", err)
		}
		if _, err := sctx.RunAgentContext(ctx, agent.RunOpts{
			Prompt:     wrappedConflictPrompt(sctx, targetRef, operation, files),
			CWD:        sctx.WorkDir,
			JSONSchema: commitSummarySchema,
			OnChunk:    sctx.LogChunk,
		}); err != nil {
			return fmt.Errorf("agent resolve conflicts: %w", err)
		}
		if err := onlyConflictsDiffer(ctx, sctx.WorkDir, files, untracked); err != nil {
			return fmt.Errorf("agent resolve conflicts: %w", err)
		}
		if _, err := git.Run(ctx, sctx.WorkDir, append([]string{"--literal-pathspecs", "add", "-A", "--"}, files...)...); err != nil {
			return fmt.Errorf("stage resolved files: %w", err)
		}
		// Read the staged content, not the files: a path the agent replaced with
		// a link must not be followed from outside the wrapper.
		marked, err := git.Run(ctx, sctx.WorkDir, append([]string{"--literal-pathspecs", "grep", "--cached", "-l", "-e", "^<<<<<<< ", "-e", "^>>>>>>> ", "--"}, files...)...)
		var exitErr *exec.ExitError
		if err != nil && !(errors.As(err, &exitErr) && exitErr.ExitCode() == 1) {
			return fmt.Errorf("check for conflict markers: %w", err)
		}
		if err == nil {
			return fmt.Errorf("agent left conflict markers in: %s", strings.ReplaceAll(marked, "\n", ", "))
		}
		if _, err := git.Run(ctx, sctx.WorkDir, finish...); err != nil {
			// The next replayed commit may have conflicts of its own.
			next, listErr := gitPaths(ctx, sctx.WorkDir, "diff", "--name-only", "--diff-filter=U", "-z")
			if listErr != nil || len(next) == 0 {
				return fmt.Errorf("conclude the %s: %w", operation, err)
			}
		}
	}
	return nil
}

func wrappedConflictPrompt(sctx *pipeline.StepContext, targetRef, operation string, files []string) string {
	rule := "- Preserve the intent of both the current branch changes and the upstream changes."
	if operation == "merge" {
		rule = "- Resolve ADDITIVELY. Keep both sides' introduced content; never delete content one side introduced to make the merge apply. Only where the two sides are genuinely mutually exclusive may one supersede the other, and then say which and why in the summary."
	}
	prompt := fmt.Sprintf(`Resolve git %s conflicts. The %s of the current branch with %s has conflicts.

Current conflicted files:
- %s

Instructions:
- Resolve the conflict markers (<<<<<<< ======= >>>>>>>) in these files. If a file has no markers because one side deleted it, keep it or delete it.
- Edit only the files listed above.
- The Git directory is read-only for you: do not run git add, git commit, git %s --continue or --abort. The pipeline stages the files and continues after you return, and calls you again if a later commit conflicts.
%s
- Return JSON with a single "summary" field describing what you resolved.
- Keep the summary under 10 words.`,
		operation, operation, targetRef, strings.Join(files, "\n- "), operation, rule)
	prompt += "\n" + agent.MemoryFilesConflictRule
	if sctx.PreviousFindings != "" {
		prompt += "\n\nPrevious findings:\n" + sanitizedPreviousFindingsForPrompt(sctx.PreviousFindings)
	}
	prompt += userIntentPromptSection(sctx)
	prompt += executionContextPromptSection(sctx.WorkDir)
	return testguidance.LateRepairPrompt(string(types.StepRebase), prompt)
}

// onlyConflictsDiffer refuses worktree changes outside the conflicted files.
// Files that were already untracked when the operation stopped are not staged
// and stay as they are.
func onlyConflictsDiffer(ctx context.Context, workDir string, conflicted, untrackedBefore []string) error {
	changed, err := gitPaths(ctx, workDir, "diff", "--name-only", "-z")
	if err != nil {
		return fmt.Errorf("list changed files: %w", err)
	}
	untracked, err := untrackedPaths(ctx, workDir)
	if err != nil {
		return err
	}
	for _, path := range untracked {
		if !slices.Contains(untrackedBefore, path) {
			changed = append(changed, path)
		}
	}
	for _, path := range changed {
		if !slices.Contains(conflicted, path) {
			return fmt.Errorf("%q changed, but it has no conflict", path)
		}
	}
	return nil
}

// restoreAfterConflict aborts the operation and removes what the agent left, so
// a later repair cannot commit it.
func restoreAfterConflict(ctx context.Context, workDir, operation string, untrackedBefore []string) error {
	if _, err := git.Run(ctx, workDir, operation, "--abort"); err != nil {
		return fmt.Errorf("abort the %s: %w", operation, err)
	}
	if _, err := git.Run(ctx, workDir, "reset", "--hard", "HEAD"); err != nil {
		return fmt.Errorf("restore tracked files: %w", err)
	}
	untracked, err := untrackedPaths(ctx, workDir)
	if err != nil {
		return err
	}
	added := slices.DeleteFunc(untracked, func(path string) bool { return slices.Contains(untrackedBefore, path) })
	if len(added) == 0 {
		return nil
	}
	if _, err := git.Run(ctx, workDir, append([]string{"--literal-pathspecs", "clean", "-f", "-q", "--"}, added...)...); err != nil {
		return fmt.Errorf("remove files the agent added: %w", err)
	}
	return nil
}

func untrackedPaths(ctx context.Context, workDir string) ([]string, error) {
	paths, err := gitPaths(ctx, workDir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, fmt.Errorf("list untracked files: %w", err)
	}
	return paths, nil
}

// gitPaths runs a Git command that prints NUL-separated paths.
func gitPaths(ctx context.Context, workDir string, args ...string) ([]string, error) {
	out, err := git.RunRaw(ctx, workDir, args...)
	if err != nil {
		return nil, err
	}
	paths := strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 })
	slices.Sort(paths)
	return slices.Compact(paths), nil
}
