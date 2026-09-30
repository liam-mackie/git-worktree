package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPrunePreviewMatchesCleanup(t *testing.T) {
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
	repo := filepath.Join(root, "repo")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = gitEnvironment()
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	git("init", "-b", "main", repo)
	git("-C", repo, "commit", "--allow-empty", "-m", "initial")
	deleted := filepath.Join(root, "missing checkout")
	locked := filepath.Join(root, "locked checkout")
	active := filepath.Join(root, "active checkout")
	for branch, path := range map[string]string{"deleted": deleted, "locked": locked, "active": active} {
		git("-C", repo, "worktree", "add", "-b", branch, path)
	}
	git("-C", repo, "worktree", "lock", "--reason", "offline drive", locked)
	for _, path := range []string{deleted, locked} {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	localFile := filepath.Join(active, "local.txt")
	if err := os.WriteFile(localFile, []byte("keep local data"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	// Git can prune malformed registrations which worktree list does not show.
	// The unusual ID also prevents treating each output line as a separate row.
	orphanID := "orphan: registration\ncontinued"
	orphan := filepath.Join(s.commonDir, "worktrees", orphanID)
	if err := os.Mkdir(orphan, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "HEAD"), []byte("ref: refs/heads/main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	entries, err := s.PrunePreview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var foundDeleted, foundLocked, foundOrphan bool
	pruning := 0
	for _, entry := range entries {
		if entry.Prune {
			pruning++
		}
		switch {
		case entry.Path == deleted:
			foundDeleted = entry.Prune && !entry.Locked && entry.Branch == "deleted"
		case entry.Path == locked:
			foundLocked = !entry.Prune && entry.Locked
		case entry.ID == orphanID:
			foundOrphan = entry.Prune
		}
	}
	if !foundDeleted || !foundLocked || !foundOrphan || pruning != 2 {
		t.Fatalf("preview must show exactly the native cleanup candidates and protected checkout: %#v", entries)
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Fatalf("preview mutated registration: %v", err)
	}
	if _, err := s.Prune(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("malformed registration was not pruned: %v", err)
	}
	entries, err = s.PrunePreview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Prune {
			t.Fatalf("cleanup left a prune candidate: %#v", entry)
		}
	}
	if tree, err := s.Resolve(context.Background(), "locked"); err != nil || !tree.Locked {
		t.Fatalf("prune removed the locked registration: %#v, %v", tree, err)
	}
	if data, err := os.ReadFile(localFile); err != nil || string(data) != "keep local data" {
		t.Fatalf("prune changed checkout files: %q, %v", data, err)
	}
	git("-C", repo, "show-ref", "--verify", "refs/heads/deleted")
}
