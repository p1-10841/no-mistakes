//go:build !windows

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/types"
)

// recordingWrapper writes its argv to a file and exits without running the
// wrapped agent, so a launch that bypassed it leaves no record.
func recordingWrapper(t *testing.T) (wrapper, record string) {
	t.Helper()
	dir := t.TempDir()
	record = filepath.Join(dir, "argv")
	wrapper = filepath.Join(dir, "wrapper")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> '" + record + "'\nexit 3\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return wrapper, record
}

func TestExecWrapperReceivesEveryAgentLaunch(t *testing.T) {
	for _, name := range []types.AgentName{types.AgentClaude, types.AgentCodex, types.AgentAntigravity} {
		t.Run(string(name), func(t *testing.T) {
			wrapper, record := recordingWrapper(t)
			ran := filepath.Join(t.TempDir(), "ran-unwrapped")
			bin := filepath.Join(t.TempDir(), "agent")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\ntouch '"+ran+"'\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			inner, err := NewWithOptions(name, bin, nil, Options{ExecWrapper: wrapper})
			if err != nil {
				t.Fatal(err)
			}
			cwd := t.TempDir()
			if _, err := WithSteering(inner, "/evidence").Run(context.Background(), RunOpts{Prompt: "p", CWD: cwd, Purpose: "review"}); err == nil {
				t.Fatal("a wrapper that refuses must fail the agent turn")
			}
			argv, err := os.ReadFile(record)
			if err != nil {
				t.Fatalf("wrapper never ran: %v", err)
			}
			for _, want := range []string{"--role=agent", "--agent=" + string(name), "--purpose=review", "--dir=" + cwd, "--evidence=/evidence", bin} {
				if !strings.Contains("\n"+string(argv), "\n"+want+"\n") {
					t.Errorf("wrapper argv lacks %q:\n%s", want, argv)
				}
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("the agent ran outside the wrapper")
			}
		})
	}
}

func TestExecWrapperRefusesAdaptersThatWouldIgnoreIt(t *testing.T) {
	for _, name := range []types.AgentName{types.AgentPi, types.AgentGrok, types.AgentCopilot, types.AgentOpenCode, types.AgentRovoDev, "acp:local"} {
		if _, err := NewWithOptions(name, "x", nil, Options{ExecWrapper: "/usr/bin/true"}); err == nil {
			t.Errorf("%s would have launched unconfined", name)
		}
	}
}
