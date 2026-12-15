package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The shells run a copy of this test binary as the picker, so the fixture
// needs no interpreter of its own and behaves the same on every platform. It
// emits a path on failure too, to ensure failed picks cannot navigate.
func TestMain(m *testing.M) {
	if destination, ok := os.LookupEnv("WT_TEST_DESTINATION"); ok {
		if len(os.Args) > 1 && os.Args[1] == "completion" {
			fmt.Println("# no completions")
			os.Exit(0)
		}
		fmt.Println(destination)
		code, _ := strconv.Atoi(os.Getenv("WT_TEST_EXIT"))
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// A picker is a child process: only the installed shell function can change PWD.
func TestTUINavigation(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	for _, shell := range []struct{ name, program string }{
		{"bash", "bash"}, {"zsh", "zsh"}, {"fish", "fish"},
		{"powershell", "pwsh"}, {"powershell", "powershell"},
	} {
		name := shell.name
		t.Run(shell.program, func(t *testing.T) {
			if runtime.GOOS == "windows" && name != "powershell" {
				t.Skip("a POSIX shell on a Windows PATH is usually the WSL launcher, which cannot run the picker by its Windows path")
			}
			program, err := exec.LookPath(shell.program)
			if err != nil {
				t.Skipf("%s unavailable", shell.program)
			}
			// The shells report long names; Windows may hand out an 8.3 one.
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			destination := filepath.Join(home, "selected worktree")
			if err := os.Mkdir(destination, 0700); err != nil {
				t.Fatal(err)
			}
			picker := filepath.Join(home, "test picker"+filepath.Ext(self))
			if err := os.WriteFile(picker, binary, 0700); err != nil {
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
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				var args []string
				switch name {
				case "bash":
					args = []string{"--noprofile", "--norc", "-c", init + command}
				case "zsh":
					args = []string{"-f", "-c", init + command}
				case "fish":
					args = []string{"--no-config", "-c", init + command}
				case "powershell":
					// A file sidesteps Windows command-line quoting of the script.
					script := filepath.Join(home, "navigate.ps1")
					if err := os.WriteFile(script, []byte(init+command), 0600); err != nil {
						t.Fatal(err)
					}
					args = []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script}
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
				switch name {
				case "fish":
					command = `wt tui; or exit 10
printf '%s\0' "$PWD"
set -gx WT_TEST_DESTINATION "$WT_TEST_HOME"
set -gx WT_TEST_EXIT 130
wt tui
set result $status
printf '%s\0%s' "$PWD" "$result"
`
				case "powershell":
					command = `[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false
wt tui
if ($LASTEXITCODE -ne 0) { exit 10 }
[Console]::Out.Write($PWD.ProviderPath + [char]0)
$env:WT_TEST_DESTINATION = $env:WT_TEST_HOME
$env:WT_TEST_EXIT = '130'
wt tui
[Console]::Out.Write($PWD.ProviderPath + [char]0 + $LASTEXITCODE)
exit 0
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
				if name == "powershell" {
					command = `wt
Write-Host ('DEFAULT:' + $PWD.ProviderPath)
Set-Location -LiteralPath $env:WT_TEST_HOME
wt -C $env:WT_TEST_HOME
Write-Host ('DIRECTORY:' + $PWD.ProviderPath)
exit 0
`
				}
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
