// Package execwrap prefixes agent and repository-command subprocesses with the
// operator's global exec_wrapper, so an external program can confine them.
package execwrap

import (
	"fmt"
	"os/exec"
	"path/filepath"
)

// Roles name the two kinds of process that run code from the change under
// validation. Git, forge and daemon processes are never wrapped.
const (
	RoleAgent   = "agent"
	RoleCommand = "command"
)

// Invocation describes one wrapped process to the wrapper.
type Invocation struct {
	Role     string
	Agent    string // agent name, empty for commands
	Purpose  string // pipeline duty, empty when the caller names none
	Dir      string // working directory of the process
	Evidence string // the one directory outside Dir the process may write
}

// Validate reports whether wrapper is usable: empty (off) or an absolute path.
// A relative path would resolve inside the worktree under validation.
func Validate(wrapper string) error {
	if wrapper != "" && !filepath.IsAbs(wrapper) {
		return fmt.Errorf("exec_wrapper must be an absolute path, got %q", wrapper)
	}
	return nil
}

// Apply rewrites cmd to run under wrapper:
//
//	<wrapper> --role=R --agent=A --purpose=P --dir=D --evidence=E -- <path> <args...>
//
// An empty wrapper leaves cmd unchanged. A wrapper that cannot be started makes
// the command fail: there is no unwrapped fallback.
func Apply(cmd *exec.Cmd, wrapper string, inv Invocation) error {
	if wrapper == "" {
		return nil
	}
	if err := Validate(wrapper); err != nil {
		return err
	}
	if cmd.Err != nil {
		return cmd.Err
	}
	args := []string{
		wrapper,
		"--role=" + inv.Role,
		"--agent=" + inv.Agent,
		"--purpose=" + inv.Purpose,
		"--dir=" + inv.Dir,
		"--evidence=" + inv.Evidence,
		"--", cmd.Path,
	}
	cmd.Args = append(args, cmd.Args[1:]...)
	cmd.Path = wrapper
	return nil
}
