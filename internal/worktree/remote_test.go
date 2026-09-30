package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoteTrackingCheckout(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	for name, value := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_COUNT": "0",
		"GIT_AUTHOR_NAME": "wt test", "GIT_AUTHOR_EMAIL": "wt@example.invalid",
		"GIT_COMMITTER_NAME": "wt test", "GIT_COMMITTER_EMAIL": "wt@example.invalid",
	} {
		t.Setenv(name, value)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = gitEnvironment()
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	origin, repo := filepath.Join(root, "origin"), filepath.Join(root, "repo")
	git("init", "-b", "main", origin)
	git("-C", origin, "commit", "--allow-empty", "-m", "base")
	base := git("-C", origin, "rev-parse", "HEAD")
	git("-C", origin, "checkout", "-b", "feature")
	git("-C", origin, "commit", "--allow-empty", "-m", "remote work")
	remoteCommit := git("-C", origin, "rev-parse", "HEAD")
	git("-C", origin, "branch", "collision")
	git("-C", origin, "branch", "topic")
	git("-C", origin, "checkout", "main")
	git("clone", origin, repo)
	git("-C", repo, "config", "branch.autoSetupMerge", "false")
	git("-C", repo, "branch", "origin/feature")
	git("-C", repo, "branch", "collision")
	s, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	path, err := s.Track(context.Background(), "origin/feature", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := git("-C", path, "rev-parse", "HEAD"); got != remoteCommit {
		t.Fatalf("remote checkout used the wrong commit: %s, want %s", got, remoteCommit)
	}
	if got := git("-C", path, "symbolic-ref", "--short", "HEAD"); got != "feature" {
		t.Fatalf("remote checkout used the wrong local branch: %q", got)
	}
	if got := git("-C", path, "rev-parse", "--symbolic-full-name", "@{upstream}"); got != "refs/remotes/origin/feature" {
		t.Fatalf("explicit remote selection did not establish tracking: %q", got)
	}
	if got := git("-C", repo, "rev-parse", "refs/heads/origin/feature"); got != base {
		t.Fatal("remote selection changed a similarly named local branch")
	}
	conflictPath := filepath.Join(root, "conflict-checkout")
	if _, err := s.Track(context.Background(), "origin/collision", conflictPath); err == nil {
		t.Fatal("remote checkout must not replace an existing local branch")
	}
	if got := git("-C", repo, "rev-parse", "refs/heads/collision"); got != base {
		t.Fatal("remote checkout reset the conflicting local branch")
	}
	if _, err := os.Stat(conflictPath); !os.IsNotExist(err) {
		t.Fatalf("failed remote checkout created its destination: %v", err)
	}
	git("-C", repo, "remote", "add", "team/upstream", origin)
	git("-C", repo, "fetch", "team/upstream")
	path, err = s.Track(context.Background(), "refs/remotes/team/upstream/topic", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := git("-C", path, "symbolic-ref", "--short", "HEAD"); got != "topic" {
		t.Fatalf("remote name components leaked into the local branch: %q", got)
	}
	if got := git("-C", path, "rev-parse", "--symbolic-full-name", "@{upstream}"); got != "refs/remotes/team/upstream/topic" {
		t.Fatalf("wrong tracking remote: %q", got)
	}
}
