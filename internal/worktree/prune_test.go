package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPruneForgetsOnlyStaleRegistrations(t *testing.T) {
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
	orphan := filepath.Join(s.commonDir, "worktrees", "orphan")
	if err := os.Mkdir(orphan, 0700); err != nil {
		t.Fatal(err)
	}
	preview, err := s.Prune(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(preview, "Removing worktrees/") != 2 || !strings.Contains(preview, "worktrees/orphan") {
		t.Fatalf("preview must list exactly the deleted and malformed registrations: %q", preview)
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
	if preview, err := s.Prune(context.Background(), false); err != nil || preview != "" {
		t.Fatalf("cleanup left a prune candidate: %q, %v", preview, err)
	}
	if tree, err := s.Resolve(context.Background(), "locked"); err != nil || !tree.Locked {
		t.Fatalf("prune removed the locked registration: %#v, %v", tree, err)
	}
	if data, err := os.ReadFile(localFile); err != nil || string(data) != "keep local data" {
		t.Fatalf("prune changed checkout files: %q, %v", data, err)
	}
	git("-C", repo, "show-ref", "--verify", "refs/heads/deleted")
}
