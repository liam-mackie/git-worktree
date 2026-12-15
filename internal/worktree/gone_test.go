package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDeletedUpstreamIsAStateNotAnObstacle(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	for name, value := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_COUNT": "0",
		"GIT_AUTHOR_NAME": "wt test", "GIT_AUTHOR_EMAIL": "wt@example.invalid",
		"GIT_COMMITTER_NAME": "wt test", "GIT_COMMITTER_EMAIL": "wt@example.invalid",
		// The developer's own settings must not reach the test.
		"XDG_CONFIG_HOME": t.TempDir(), "AppData": t.TempDir(),
	} {
		t.Setenv(name, value)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = gitEnvironment()
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	origin, repo := filepath.Join(root, "origin"), filepath.Join(root, "repo")
	git("init", "-b", "main", origin)
	git("-C", origin, "commit", "--allow-empty", "-m", "base")
	branches := []string{"merged", "edited", "forced", "active", "unpushed"}
	for _, branch := range branches {
		git("-C", origin, "branch", branch)
	}
	git("clone", origin, repo)
	ctx := context.Background()
	s, err := Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	paths := make(map[string]string, len(branches))
	for _, branch := range branches {
		if paths[branch], err = s.Track(ctx, "origin/"+branch, ""); err != nil {
			t.Fatal(err)
		}
	}
	// A squash-merged pull request: the remote branch is deleted, and the local
	// one is not an ancestor of anything.
	for _, branch := range branches[:3] {
		git("-C", origin, "branch", "-D", branch)
	}
	git("-C", repo, "fetch", "--prune")
	// Local commits that no other branch contains.
	for _, branch := range []string{"forced", "unpushed"} {
		git("-C", paths[branch], "commit", "--allow-empty", "-m", "local work")
	}
	for _, branch := range branches[1:3] {
		if err := os.WriteFile(filepath.Join(paths[branch], "scratch.txt"), []byte("local"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	if status := s.Inspect(ctx, paths["merged"]); status.Error != "" || !status.Gone || status.Upstream != "origin/merged" {
		t.Fatalf("a deleted upstream must be reported, not treated as an unknown status: %+v", status)
	}
	if status := s.Inspect(ctx, paths["active"]); status.Error != "" || status.Gone {
		t.Fatalf("a live upstream must not be reported as gone: %+v", status)
	}
	if _, err := s.Remove(ctx, "forced", true, true); err != nil {
		t.Fatalf("a dirty worktree with a deleted upstream must be removable with force, and its branch with it: %v", err)
	}
	if exists, err := s.branchExists(ctx, "forced"); err != nil || exists {
		t.Fatalf("a branch whose upstream is gone must be deleted on request: %v %v", exists, err)
	}
	// A live upstream still decides: unpushed commits keep the branch.
	if _, err := s.Remove(ctx, "unpushed", false, true); err == nil {
		t.Fatal("deleting a branch with unpushed commits must be refused while its upstream exists")
	}
	if exists, err := s.branchExists(ctx, "unpushed"); err != nil || !exists {
		t.Fatalf("a refused deletion must leave the branch: %v %v", exists, err)
	}

	removals, err := s.RemoveGone(ctx, false, false)
	if err != nil {
		t.Fatal(err)
	}
	kept := make(map[string]bool, len(removals))
	for _, removal := range removals {
		kept[removal.Worktree.Branch] = removal.Err != nil
	}
	if len(kept) != 2 || kept["merged"] || !kept["edited"] {
		t.Fatalf("only worktrees with a deleted upstream are candidates, and local changes keep one: %+v", removals)
	}
	for branch, removed := range map[string]bool{"merged": true, "forced": true, "edited": false, "active": false} {
		if _, err := os.Stat(paths[branch]); os.IsNotExist(err) != removed {
			t.Fatalf("worktree %s: removed must be %v: %v", branch, removed, err)
		}
	}
	// Removal retains the branch, as its commits may exist nowhere else.
	git("-C", repo, "show-ref", "--verify", "refs/heads/merged")
}
