package worktree

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A copy of this test binary stands in for the GitHub CLI: it answers
// "gh pr view" from the environment and fetches the pull request ref from
// origin on "gh pr checkout", as the real one does.
func TestMain(m *testing.M) {
	// The developer's own settings must not reach the tests.
	empty, err := os.MkdirTemp("", "wt-settings")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CONFIG_HOME", empty)
	os.Setenv("AppData", empty)
	if answer, ok := os.LookupEnv("WT_TEST_GH_VIEW"); ok {
		switch {
		case len(os.Args) > 2 && os.Args[2] == "view":
			fmt.Println(answer)
		case os.Getenv("WT_TEST_GH_FAIL") != "":
			fmt.Fprintln(os.Stderr, "could not find pull request")
			os.Exit(1)
		default:
			branch := os.Args[len(os.Args)-1]
			for _, args := range [][]string{{"fetch", "--quiet", "origin", "refs/pull/7/head"}, {"checkout", "--quiet", "-b", branch, "FETCH_HEAD"}} {
				if output, err := exec.Command("git", args...).CombinedOutput(); err != nil {
					fmt.Fprintf(os.Stderr, "git %v: %v\n%s", args, err, output)
					os.Exit(1)
				}
			}
		}
		os.Exit(0)
	}
	code := m.Run()
	os.RemoveAll(empty)
	os.Exit(code)
}

type repository struct {
	t          *testing.T
	root, path string
}

func newRepository(t *testing.T) *repository {
	t.Helper()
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
	r := &repository{t: t, root: root, path: filepath.Join(root, "api")}
	r.git("init", "--quiet", "-b", "main", r.path)
	r.write("tracked.txt", "committed\n")
	r.git("-C", r.path, "add", ".")
	r.git("-C", r.path, "commit", "--quiet", "-m", "initial")
	return r
}

func (r *repository) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Env = gitEnvironment()
	output, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func (r *repository) write(name, contents string) {
	r.t.Helper()
	path := filepath.Join(r.path, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repository) open() *Service {
	r.t.Helper()
	s, err := Open(context.Background(), r.path)
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPathTemplatePlacesAndCleansUpNestedWorktrees(t *testing.T) {
	r := newRepository(t)
	ctx := context.Background()
	user, err := UserConfig()
	if err != nil {
		t.Fatal(err)
	}
	settings := func(text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(user), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(user, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Remove(user) })
	}
	// Literal TOML strings, as a Windows path needs. The table for this
	// repository replaces the shared path; another repository's is ignored.
	settings("path = '../shared/{branch}'\n" +
		"[repo.other]\npath = '../other/{branch}'\n" +
		"[repo.api]\npath = '" + filepath.Join(r.root, "trees", "{repo}", "{branch-path}") + "'\n")
	s := r.open()

	old, err := s.Create(ctx, "release/2020.4", "HEAD", "")
	if want := filepath.Join(r.root, "trees", "api", "release", "2020.4"); err != nil || old != want {
		t.Fatalf("a branch's slashes must become folders under the repository's name: %q, %v, want %q", old, err, want)
	}
	current, err := s.Create(ctx, "release/2020.5", "HEAD", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Remove(ctx, old, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(current); err != nil {
		t.Fatalf("removing one release disturbed its sibling: %v", err)
	}
	if _, err := s.Remove(ctx, current, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.root, "trees", "api", "release")); !os.IsNotExist(err) {
		t.Fatalf("the emptied release folder must go, or a branch called release could not be placed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.root, "trees", "api")); err != nil {
		t.Fatalf("cleanup must stop at the branch's own folders: %v", err)
	}

	for _, text := range []string{"path = '../all-in-one-place'", "path = '../{repo}/{nonsense}/{branch}'", "pth = '../{branch}'", "[repo.api]\ncolour = 'x'"} {
		settings(text)
		if _, err := Open(ctx, r.path); err == nil {
			t.Fatalf("settings %q must be refused", text)
		}
	}
}

func TestNewWorktreesReceiveCopiesAndRunSetup(t *testing.T) {
	r := newRepository(t)
	ctx := context.Background()
	r.write(".env", "SECRET=1\n")
	r.write("config/local.json", "{}\n")
	r.write("config/nested/deep.json", "{}\n")
	r.write("tracked.txt", "edited in main\n")
	// The repository's file replaces the shared one key by key.
	user, err := UserConfig()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(user), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(user, []byte("copy = ['tracked.txt']\nsetup = 'exit 9'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(user) })
	r.write(RepositoryConfig, `copy = [".env", "config", "tracked.txt", "missing-*"]
setup = '''printf '%s|%s' "$WT_BRANCH" "$(cat .env)" > "$WT_MAIN/seen.txt"'''
`)
	path, err := r.open().Create(ctx, "topic", "HEAD", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".env", "config/local.json", "config/nested/deep.json"} {
		if got, want := read(t, filepath.Join(path, filepath.FromSlash(name))), read(t, filepath.Join(r.path, filepath.FromSlash(name))); got != want {
			t.Fatalf("%s was not copied: %q", name, got)
		}
	}
	if got := read(t, filepath.Join(path, "tracked.txt")); got != "committed\n" {
		t.Fatalf("a copy replaced a file Git had checked out: %q", got)
	}
	if got := read(t, filepath.Join(r.path, "seen.txt")); got != "topic|SECRET=1" {
		t.Fatalf("setup must run in the new worktree, after the copies, knowing its branch: %q", got)
	}

	r.write(RepositoryConfig, `setup = "echo installing; echo no such package >&2; exit 3"`)
	s := r.open()
	path, err = s.Create(ctx, "broken", "HEAD", "")
	if err == nil || !strings.Contains(err.Error(), "no such package") || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("a failed setup must say why and where: %v", err)
	}
	if tree, resolveErr := s.Resolve(ctx, "broken"); resolveErr != nil || tree.Path != path {
		t.Fatalf("the worktree must survive its failed setup: %v", resolveErr)
	}

	r.write(RepositoryConfig, `copy = ["../outside"]`)
	if _, err := r.open().Create(ctx, "escape", "HEAD", ""); err == nil || !strings.Contains(err.Error(), "inside the repository") {
		t.Fatalf("copies must stay inside the repository: %v", err)
	}
}

func TestPullRequestGetsItsOwnWorktree(t *testing.T) {
	r := newRepository(t)
	ctx := context.Background()
	// origin holds a pull request from a fork: one changed file, one untouched.
	origin := filepath.Join(r.root, "origin.git")
	r.git("clone", "--quiet", "--bare", r.path, origin)
	r.git("-C", r.path, "remote", "add", "origin", origin)
	r.git("-C", r.path, "checkout", "--quiet", "-b", "theirs")
	r.write("feature.txt", "from the pull request\n")
	r.git("-C", r.path, "add", ".")
	r.git("-C", r.path, "commit", "--quiet", "-m", "feature")
	r.git("-C", r.path, "push", "--quiet", "origin", "theirs:refs/pull/7/head")
	r.git("-C", r.path, "checkout", "--quiet", "main")
	r.git("-C", r.path, "branch", "--quiet", "-D", "theirs")

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(r.root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "gh"+strings.TrimSuffix(filepath.Ext(self), ".test")), binary, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("WT_TEST_GH_VIEW", `{"headRefName":"fix","headRepositoryOwner":{"login":"octo"},"isCrossRepository":true}`)

	s := r.open()
	t.Setenv("WT_TEST_GH_FAIL", "1")
	if _, err := s.PullRequest(ctx, "7"); err == nil || !strings.Contains(err.Error(), "could not find pull request") {
		t.Fatalf("a failed checkout must report what gh said: %v", err)
	}
	if trees, _ := s.Inventory(ctx); len(trees) != 1 {
		t.Fatalf("a failed checkout left a worktree behind: %#v", trees)
	}

	t.Setenv("WT_TEST_GH_FAIL", "")
	path, err := s.PullRequest(ctx, "7")
	if want := filepath.Join(r.root, "api.worktrees", "octo-fix"); err != nil || path != want {
		t.Fatalf("a fork's pull request must land under its owner's name: %q, %v, want %q", path, err, want)
	}
	if got := r.git("-C", path, "symbolic-ref", "--short", "HEAD"); got != "octo/fix" {
		t.Fatalf("branch = %q, want octo/fix", got)
	}
	// The untouched file proves the whole tree was checked out, not only
	// what the pull request changed.
	if read(t, filepath.Join(path, "feature.txt")) != "from the pull request\n" || read(t, filepath.Join(path, "tracked.txt")) != "committed\n" {
		t.Fatal("the worktree does not hold the pull request's files")
	}
	if status := r.git("-C", path, "status", "--porcelain"); status != "" {
		t.Fatalf("the new worktree is not clean:\n%s", status)
	}
	if again, err := s.PullRequest(ctx, "7"); err != nil || again != path {
		t.Fatalf("asking again must return the existing worktree: %q, %v", again, err)
	}
}

func TestPullRequestReference(t *testing.T) {
	for text, want := range map[string]string{
		"#42":                                 "42",
		"https://github.com/octo/api/pull/42": "https://github.com/octo/api/pull/42",
		"https://github.com/octo/api/pull/42/files":        "https://github.com/octo/api/pull/42",
		"https://git.example.com/octo/api/pull/42#issue-1": "https://git.example.com/octo/api/pull/42",
		"42":                                    "",
		"#42a":                                  "",
		"feature/#42":                           "",
		"https://github.com/octo/api/issues/42": "",
	} {
		if got, _ := PullRequestReference(text); got != want {
			t.Errorf("PullRequestReference(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestBranchPlaceholdersFlattenOrNest(t *testing.T) {
	s := &Service{MainPath: filepath.Join(string(filepath.Separator), "code", "api")}
	for template, want := range map[string]string{
		"":                          filepath.Join(string(filepath.Separator), "code", "api.worktrees", "lm-test"),
		"../trees/{branch}":         filepath.Join(string(filepath.Separator), "code", "trees", "lm-test"),
		"../trees/{branch-path}":    filepath.Join(string(filepath.Separator), "code", "trees", "lm", "test"),
		"../{repo}-{branch}/{repo}": filepath.Join(string(filepath.Separator), "code", "api-lm-test", "api"),
	} {
		s.pathTemplate = template
		got, err := s.PlannedPath("lm/test")
		// Only the part below the volume matters; Windows adds a drive.
		if err != nil || !strings.HasSuffix(got, want) {
			t.Errorf("path %q places lm/test at %q, %v; want %q", template, got, err, want)
		}
	}
}
