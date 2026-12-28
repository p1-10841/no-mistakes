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
	for _, name := range []types.AgentName{types.AgentClaude, types.AgentCodex, types.AgentPi, types.AgentAntigravity} {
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

// Pi starts a second process, the --version probe, before a structured turn.
// Both must go through the wrapper.
func TestExecWrapperReceivesPiVersionProbe(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "argv")
	wrapper := filepath.Join(dir, "wrapper")
	script := "#!/bin/sh\nprintf '%s ' \"$@\" >> '" + record + "'\necho >> '" + record + "'\n" +
		"for last; do :; done\n[ \"$last\" = --version ] && { echo 1.11.0; exit 0; }\nexit 3\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(dir, "ran-unwrapped")
	bin := filepath.Join(dir, "pi")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ntouch '"+ran+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pi, err := NewWithOptions(types.AgentPi, bin, nil, Options{ExecWrapper: wrapper})
	if err != nil {
		t.Fatal(err)
	}
	schema := []byte(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`)
	if _, err := pi.Run(context.Background(), RunOpts{Prompt: "p", CWD: t.TempDir(), Purpose: "review", JSONSchema: schema}); err == nil {
		t.Fatal("a wrapper that refuses must fail the agent turn")
	}
	launches, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("wrapper never ran: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(launches)), "\n")
	if len(lines) < 2 {
		t.Fatalf("want the probe and the turn under the wrapper, got:\n%s", launches)
	}
	for _, line := range lines {
		if !strings.Contains(line, "--role=agent --agent=pi --purpose=review ") {
			t.Errorf("launch without pi's wrapper arguments: %s", line)
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(lines[0]), "-- "+bin+" --version") {
		t.Errorf("first launch is not the version probe: %s", lines[0])
	}
	if !strings.Contains(lines[1], "--extension") {
		t.Errorf("the probe did not enable the strict output tool: %s", lines[1])
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("pi ran outside the wrapper")
	}
}

func TestExecWrapperRefusesAdaptersThatWouldIgnoreIt(t *testing.T) {
	for _, name := range []types.AgentName{types.AgentGrok, types.AgentCopilot, types.AgentOpenCode, types.AgentRovoDev, "acp:local"} {
		if _, err := NewWithOptions(name, "x", nil, Options{ExecWrapper: "/usr/bin/true"}); err == nil {
			t.Errorf("%s would have launched unconfined", name)
		}
	}
}
