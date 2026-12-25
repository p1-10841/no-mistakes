//go:build !windows

package execwrap

import (
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func TestApplyRunsTheCommandUnderTheWrapper(t *testing.T) {
	cmd := exec.Command("sh", "-c", "echo unwrapped")
	inv := Invocation{Role: RoleAgent, Agent: "codex", Purpose: "review", Dir: "/w", Evidence: "/e"}
	if err := Apply(cmd, "/usr/bin/printf", inv); err != nil {
		t.Fatal(err)
	}
	want := []string{"--role=agent", "--agent=codex", "--purpose=review", "--dir=/w", "--evidence=/e", "--"}
	if got := cmd.Args[1:7]; !reflect.DeepEqual(got, want) {
		t.Fatalf("wrapper args = %q, want %q", got, want)
	}
	if tail := cmd.Args[8:]; !reflect.DeepEqual(tail, []string{"-c", "echo unwrapped"}) {
		t.Fatalf("command args = %q", tail)
	}
}

func TestApplyWithoutWrapperLeavesTheCommandAlone(t *testing.T) {
	out := exec.Command("sh", "-c", "echo same")
	if err := Apply(out, "", Invocation{Role: RoleCommand}); err != nil {
		t.Fatal(err)
	}
	got, err := out.Output()
	if err != nil || strings.TrimSpace(string(got)) != "same" {
		t.Fatalf("output = %q, err = %v", got, err)
	}
}

func TestApplyRefusesARelativeWrapper(t *testing.T) {
	if err := Apply(exec.Command("sh"), "tools/sandbox", Invocation{}); err == nil {
		t.Fatal("a relative wrapper would resolve inside the worktree under validation")
	}
}
