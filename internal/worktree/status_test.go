package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestIgnoredFilesStayCleanAndAllowNormalRemoval(t *testing.T) {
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
	git := func(t *testing.T, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = gitEnvironment()
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return string(output)
	}
	writeFile := func(t *testing.T, path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	repo := filepath.Join(root, "repo")
	git(t, "init", "-b", "main", repo)
	writeFile(t, filepath.Join(repo, ".gitignore"), ".env\nbuild/\n")
	writeFile(t, filepath.Join(repo, "tracked.txt"), "committed\n")
	git(t, "-C", repo, "add", ".")
	git(t, "-C", repo, "commit", "-m", "initial")
	ctx := context.Background()
	s, err := Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		staged    int
		unstaged  int
		untracked int
	}{
		{name: "ignored-only"},
		{name: "staged", staged: 1},
		{name: "unstaged", unstaged: 1},
		{name: "untracked", untracked: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkout := filepath.Join(root, tc.name)
			git(t, "-C", repo, "worktree", "add", "-b", tc.name, checkout)
			if err := os.Mkdir(filepath.Join(checkout, "build"), 0700); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{
				filepath.Join(checkout, ".env"):                "secret=local\n",
				filepath.Join(checkout, "build", "output.txt"): "generated\n",
				filepath.Join(checkout, "tracked.txt"):         "committed\n",
			}
			if tc.staged+tc.unstaged > 0 {
				files[filepath.Join(checkout, "tracked.txt")] = "modified\n"
			}
			if tc.untracked > 0 {
				files[filepath.Join(checkout, "untracked.txt")] = "local\n"
			}
			for path, contents := range files {
				writeFile(t, path, contents)
			}
			if tc.staged > 0 {
				git(t, "-C", checkout, "add", "tracked.txt")
			}
			dirty := tc.staged+tc.unstaged+tc.untracked > 0
			status := s.Inspect(ctx, checkout)
			if status.Error != "" || status.Ignored != 2 || status.Staged != tc.staged ||
				status.Unstaged != tc.unstaged || status.Untracked != tc.untracked || status.Dirty() != dirty {
				t.Fatalf("ignored files must stay counted without masking genuine changes: %+v", status)
			}
			_, err := s.Remove(ctx, checkout, false, false)
			if dirty {
				if err == nil {
					t.Fatal("removal without force must protect local changes")
				}
				for path, want := range files {
					if data, err := os.ReadFile(path); err != nil || string(data) != want {
						t.Fatalf("refused removal changed file %q: %q, %v", path, data, err)
					}
				}
				wantIndex := "committed\n"
				if tc.staged > 0 {
					wantIndex = "modified\n"
				}
				if got := git(t, "-C", checkout, "show", ":tracked.txt"); got != wantIndex {
					t.Fatalf("refused removal changed staged content: got %q, want %q", got, wantIndex)
				}
				if _, err := s.Remove(ctx, checkout, true, false); err != nil {
					t.Fatalf("explicit force must remove dirty checkout: %v", err)
				}
			} else if err != nil {
				t.Fatalf("ignored-only checkout must be removable without force: %v", err)
			}
			for path := range files {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("removal left local file %q: %v", path, err)
				}
			}
			if _, err := os.Stat(checkout); !os.IsNotExist(err) {
				t.Fatalf("removal left checkout: %v", err)
			}
			if got := git(t, "-C", repo, "show", tc.name+":tracked.txt"); got != "committed\n" {
				t.Fatalf("removal changed retained branch content: %q", got)
			}
		})
	}
}
