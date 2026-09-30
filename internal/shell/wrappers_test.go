package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A picker is a child process: only the installed shell function can change PWD.
// The fixture also emits a path on failure to ensure failed picks cannot navigate.
func TestTUINavigation(t *testing.T) {
	for _, name := range []string{"bash", "zsh", "fish"} {
		t.Run(name, func(t *testing.T) {
			program, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s unavailable", name)
			}
			home := t.TempDir()
			destination := filepath.Join(home, "selected worktree")
			if err := os.Mkdir(destination, 0700); err != nil {
				t.Fatal(err)
			}
			picker := filepath.Join(home, "test picker")
			fixture := "#!/bin/sh\nif [ \"$1\" = completion ]; then exit 0; fi\nprintf '%s\\n' \"$WT_TEST_DESTINATION\"\nexit \"${WT_TEST_EXIT:-0}\"\n"
			if err := os.WriteFile(picker, []byte(fixture), 0700); err != nil {
				t.Fatal(err)
			}
			init, err := Init(name, picker)
			if err != nil {
				t.Fatal(err)
			}
			environment := append(os.Environ(), "HOME="+home, "ZDOTDIR="+home,
				"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
				"WT_TEST_HOME="+home, "WT_TEST_DESTINATION="+destination, "WT_TEST_EXIT=0")
			run := func(t *testing.T, command string, terminal bool) string {
				t.Helper()
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				var args []string
				switch name {
				case "bash":
					args = []string{"--noprofile", "--norc", "-c", init + command}
				case "zsh":
					args = []string{"-f", "-c", init + command}
				case "fish":
					args = []string{"--no-config", "-c", init + command}
				}
				var cmd *exec.Cmd
				if terminal {
					script, err := exec.LookPath("script")
					if err != nil {
						t.Skip("script unavailable for PTY regression")
					}
					switch runtime.GOOS {
					case "darwin":
						cmd = exec.CommandContext(ctx, script, append([]string{"-q", "/dev/null", program}, args...)...)
					case "linux":
						words := []string{quote("bash", program)}
						for _, arg := range args {
							words = append(words, quote("bash", arg))
						}
						cmd = exec.CommandContext(ctx, script, "-q", "-e", "-c", strings.Join(words, " "), "/dev/null")
					default:
						t.Skip("PTY regression requires macOS or Linux script")
					}
				} else {
					cmd = exec.CommandContext(ctx, program, args...)
				}
				cmd.Dir, cmd.Env = home, environment
				output, err := cmd.Output()
				if err != nil {
					t.Fatalf("shell navigation failed: %v\n%s", err, output)
				}
				return string(output)
			}
			t.Run("explicit-and-cancel", func(t *testing.T) {
				command := `wt tui || exit 10
printf '%s\0' "$PWD"
export WT_TEST_DESTINATION="$WT_TEST_HOME" WT_TEST_EXIT=130
wt tui
result=$?
printf '%s\0%s' "$PWD" "$result"
`
				if name == "fish" {
					command = `wt tui; or exit 10
printf '%s\0' "$PWD"
set -gx WT_TEST_DESTINATION "$WT_TEST_HOME"
set -gx WT_TEST_EXIT 130
wt tui
set result $status
printf '%s\0%s' "$PWD" "$result"
`
				}
				if got, want := run(t, command, false), destination+"\x00"+destination+"\x00130"; got != want {
					t.Fatalf("selection must change directory, cancellation must preserve it, and neither may leak a path: got %q, want %q", got, want)
				}
			})
			t.Run("interactive-default", func(t *testing.T) {
				command := `wt
printf '\nDEFAULT:%s\n' "$PWD"
cd "$WT_TEST_HOME"
wt -C "$WT_TEST_HOME"
printf '\nDIRECTORY:%s\n' "$PWD"
`
				output := run(t, command, true)
				for _, marker := range []string{"DEFAULT:", "DIRECTORY:"} {
					if !strings.Contains(output, marker+destination) {
						t.Fatalf("interactive selection did not change the parent shell's directory: %q", output)
					}
				}
			})
		})
	}
}
