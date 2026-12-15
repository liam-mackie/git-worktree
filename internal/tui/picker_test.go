package tui

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/liam-mackie/git-worktree/internal/worktree"
	"github.com/muesli/termenv"
)

func press(t *testing.T, m *picker, keys ...string) tea.Cmd {
	t.Helper()
	var cmd tea.Cmd
	for _, name := range keys {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(name)}
		switch name {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "tab":
			msg = tea.KeyMsg{Type: tea.KeyTab}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "ctrl+d":
			msg = tea.KeyMsg{Type: tea.KeyCtrlD}
		}
		_, cmd = m.Update(msg)
	}
	return cmd
}

// Colours are forced on: the tests must see what a terminal would.
func testStyles() styles {
	renderer := lipgloss.NewRenderer(io.Discard)
	renderer.SetColorProfile(termenv.TrueColor)
	return newStyles(renderer)
}

func loadedPicker(trees []worktree.Worktree, refs []worktree.Ref, statuses map[string]worktree.Status) *picker {
	m := newPicker(context.Background(), &worktree.Service{Directory: "/code/api", MainPath: "/code/api"}, testStyles())
	m.Update(loadedMsg{load: m.load, trees: trees, refs: refs})
	for path, status := range statuses {
		m.statuses[path] = status
	}
	return m
}

func rowNames(m *picker) []string {
	names := make([]string, len(m.rows))
	for i, row := range m.rows {
		name, kind, _ := m.rowText(row)
		names[i] = name + "|" + kind
	}
	return names
}

func TestTypingOffersWorktreesThenBranchesThenCreate(t *testing.T) {
	m := loadedPicker(
		[]worktree.Worktree{
			{Path: "/code/api", Branch: "main", Main: true, Current: true},
			{Path: "/code/api.worktrees/feature-login", Branch: "feature/login"},
		},
		[]worktree.Ref{
			{Name: "feature/login"},
			{Name: "feature/old"},
			{Name: "main"},
			{Name: "origin/feature/login", Remote: true, LocalName: "feature/login"},
			{Name: "origin/feature/old", Remote: true, LocalName: "feature/old"},
			{Name: "origin/feature/search", Remote: true, LocalName: "feature/search"},
		}, map[string]worktree.Status{"/code/api": {}, "/code/api.worktrees/feature-login": {Untracked: 1}})
	if got := strings.Join(rowNames(m), ","); got != "main|here,feature/login|●1" {
		t.Fatalf("an empty filter must list only worktrees: %s", got)
	}
	press(t, m, "feature")
	want := "feature/login|●1,feature/old|branch,feature/search|remote,+ feature|new branch"
	if got := strings.Join(rowNames(m), ","); got != want {
		t.Fatalf("a branch must be offered once: as its worktree, else its local branch, else its remote\n got %s\nwant %s", got, want)
	}
	press(t, m, "/old")
	if got := strings.Join(rowNames(m), ","); got != "feature/old|branch" {
		t.Fatalf("an existing branch name must not also be offered as a new branch: %s", got)
	}
}

func TestRemovalDefaultsToCancelAndNamesWhatIsLost(t *testing.T) {
	login := worktree.Worktree{Path: "/code/api.worktrees/feature-login", Branch: "feature/login"}
	trees := []worktree.Worktree{{Path: "/code/api", Branch: "main", Main: true, Current: true}, login}
	m := loadedPicker(trees, nil, map[string]worktree.Status{login.Path: {Unstaged: 2, Untracked: 1, Ignored: 5}})
	press(t, m, "login", "tab", "down", "enter")
	menu := m.menu
	if menu == nil || menu.kind != removeMenu || menu.items[menu.index].label != "Cancel" {
		t.Fatalf("removal must open on Cancel: %#v", menu)
	}
	if menu.items[1].label != "Remove and discard 3 changes" || !strings.Contains(strings.Join(menu.info, "\n"), "5 ignored files will be deleted") {
		t.Fatalf("removal must state the changes and ignored files it destroys: %q %q", menu.items[1].label, menu.info)
	}
	if cmd := press(t, m, "enter"); cmd != nil || m.menu == nil || m.menu.kind != worktreeMenu {
		t.Fatal("Cancel must return to the worktree's options without running anything")
	}

	// Until its status is known, a worktree cannot be removed at all.
	delete(m.statuses, login.Path)
	press(t, m, "enter", "down")
	if m.menu.kind != removeMenu || m.menu.index != 0 || m.menu.items[1].disabled == "" {
		t.Fatal("removal must stay unavailable while the worktree's changes are unknown")
	}
}

func TestCtrlDConfirmsRemovalAndPreselectsItOnlyOnceTheUpstreamIsGone(t *testing.T) {
	merged := worktree.Worktree{Path: "/code/api.worktrees/merged", Branch: "merged"}
	edited := worktree.Worktree{Path: "/code/api.worktrees/edited", Branch: "edited"}
	active := worktree.Worktree{Path: "/code/api.worktrees/active", Branch: "active"}
	m := loadedPicker([]worktree.Worktree{{Path: "/code/api", Branch: "main", Main: true, Current: true}, merged, edited, active}, nil, map[string]worktree.Status{
		merged.Path: {Upstream: "origin/merged", Gone: true, Ignored: 3},
		edited.Path: {Upstream: "origin/edited", Gone: true, Unstaged: 1},
		active.Path: {Upstream: "origin/active"},
	})
	for filter, want := range map[string]string{"merged": "Remove", "edited": "Cancel", "active": "Cancel"} {
		press(t, m, filter, "ctrl+d")
		if m.menu == nil || m.menu.kind != removeMenu || m.target.Branch != filter {
			t.Fatalf("Ctrl+D must open the removal of %s: %#v", filter, m.menu)
		}
		if got := m.menu.items[m.menu.index].label; !strings.HasPrefix(got, want) {
			t.Fatalf("removal of %s opened on %q, want %q", filter, got, want)
		}
		// Deleting the branch is offered, never preselected, and only once its upstream is gone.
		if offered := strings.HasSuffix(m.menu.items[len(m.menu.items)-1].label, "delete the branch"); offered != (filter != "active") {
			t.Fatalf("removal of %s: deleting the branch offered = %v: %#v", filter, offered, m.menu.items)
		}
		if press(t, m, "esc"); m.menu != nil || m.input.Value() != filter {
			t.Fatal("Esc must return to the filtered list")
		}
		press(t, m, "esc")
	}
	if press(t, m, "main", "ctrl+d"); m.menu != nil || !strings.Contains(m.problem, "main checkout") {
		t.Fatalf("Ctrl+D on a protected worktree must say why it stays: %q", m.problem)
	}
}

func TestProtectedWorktreesCannotBeRemovedOrMoved(t *testing.T) {
	for name, tree := range map[string]worktree.Worktree{
		"main":    {Path: "/code/api", Branch: "main", Main: true},
		"current": {Path: "/code/api.worktrees/here", Branch: "here", Current: true},
		"locked":  {Path: "/code/api.worktrees/usb", Branch: "usb", Locked: true},
	} {
		t.Run(name, func(t *testing.T) {
			m := loadedPicker([]worktree.Worktree{tree}, nil, map[string]worktree.Status{tree.Path: {}})
			press(t, m, "tab")
			for _, item := range m.menu.items[1:3] {
				if item.disabled == "" {
					t.Fatalf("%s must be unavailable for the %s worktree", item.label, name)
				}
			}
			// Down skips unavailable items, so Enter can never land on one.
			press(t, m, "down")
			if label := m.menu.items[m.menu.index].label; label == "Remove…" || label == "Move…" {
				t.Fatalf("an unavailable item was highlighted: %s", label)
			}
		})
	}
}

func TestEscapeStepsBackBeforeQuitting(t *testing.T) {
	m := loadedPicker([]worktree.Worktree{{Path: "/code/api", Branch: "main", Main: true}}, []worktree.Ref{{Name: "main"}}, nil)
	press(t, m, "new", "tab", "down", "enter")
	if m.mode != baseMode {
		t.Fatal("the create options must lead to the base branch picker")
	}
	if cmd := press(t, m, "esc"); cmd != nil || m.mode != browseMode || m.menu == nil || m.input.Value() != "new" {
		t.Fatal("Esc in the base picker must return to the create options with the typed name intact")
	}
	if cmd := press(t, m, "esc"); cmd != nil || m.menu != nil {
		t.Fatal("Esc in a menu must return to the list")
	}
	if cmd := press(t, m, "esc"); cmd != nil || m.input.Value() != "" {
		t.Fatal("Esc with a filter must clear it rather than quit")
	}
	if cmd := press(t, m, "esc"); cmd == nil || m.selection != "" || m.canceled {
		t.Fatal("Esc on the bare list must quit without a selection")
	}
}

// Drives the picker against a real repository: the commands it returns are the
// same ones Bubble Tea would run.
func TestCreateFromChosenBaseAndDiscardingRemoval(t *testing.T) {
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
	git := func(args ...string) string {
		t.Helper()
		output, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	repo := filepath.Join(root, "api")
	git("init", "-b", "main", repo)
	git("-C", repo, "commit", "--allow-empty", "-m", "initial")
	git("-C", repo, "branch", "release")
	git("-C", repo, "commit", "--allow-empty", "-m", "main moves on")
	t.Chdir(repo)
	service, err := worktree.Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}

	var m *picker
	var settle func(cmd tea.Cmd) (quit bool)
	settle = func(cmd tea.Cmd) bool {
		if cmd == nil {
			return false
		}
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			quit := false
			for _, each := range msg {
				quit = settle(each) || quit
			}
			return quit
		case tea.QuitMsg:
			return true
		case loadedMsg, statusMsg, doneMsg:
			_, next := m.Update(msg)
			return settle(next)
		}
		return false
	}
	start := func() {
		m = newPicker(context.Background(), service, testStyles())
		settle(m.Init())
	}

	start()
	press(t, m, "topic", "tab", "down")
	settle(press(t, m, "enter")) // Start from another branch…
	press(t, m, "rel")
	settle(press(t, m, "enter")) // release
	if !settle(press(t, m, "enter")) || m.problem != "" {
		t.Fatalf("creating must open the new worktree: %q", m.problem)
	}
	created := filepath.Join(root, "api.worktrees", "topic")
	if m.selection != created || git("-C", repo, "rev-parse", "topic") != git("-C", repo, "rev-parse", "release") {
		t.Fatalf("the new branch must start from the chosen base and be the selection: %q", m.selection)
	}

	if err := os.WriteFile(filepath.Join(created, "scratch.txt"), []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	start()
	press(t, m, "topic", "tab", "down")
	settle(press(t, m, "enter")) // Remove…
	press(t, m, "down")
	if settle(press(t, m, "enter")) || m.problem != "" || m.notice != "Removed topic" {
		t.Fatalf("confirmed removal must discard changes and return to the list: %q %q", m.problem, m.notice)
	}
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Fatalf("worktree folder remains: %v", err)
	}
	git("-C", repo, "show-ref", "--verify", "refs/heads/topic")
	if len(m.rows) != 1 || m.input.Value() != "" {
		t.Fatalf("the list must start over once its row is gone: %d rows, filter %q", len(m.rows), m.input.Value())
	}
}

// A cell without a background shows the terminal's own colour through the
// picker, which is most visible on terminals whose theme differs from it.
func TestEveryCellIsPainted(t *testing.T) {
	login := worktree.Worktree{Path: "/code/api.worktrees/feature-login", Branch: "feature/login", Head: "ff3087d1aa", Locked: true, LockReason: "on a USB drive"}
	trees := []worktree.Worktree{{Path: "/code/api", Branch: "main", Main: true, Current: true}, login}
	statuses := map[string]worktree.Status{"/code/api": {}, login.Path: {Unstaged: 2, Ignored: 1, Upstream: "origin/feature/login", Ahead: 1, Subject: "validate email"}}
	for name, keys := range map[string][]string{
		"empty filter":     nil,
		"typed filter":     {"feature"},
		"nothing matches":  {"zzz zzz"},
		"worktree options": {"login", "tab"},
		"create options":   {"topic", "tab"},
		"base picker":      {"topic", "tab", "down", "enter", "ma"},
		"pull request":     {"#42"},
	} {
		t.Run(name, func(t *testing.T) {
			m := loadedPicker(trees, []worktree.Ref{{Name: "main"}, {Name: "origin/feature/search", Remote: true, LocalName: "feature/search"}}, statuses)
			m.resize(64, 14)
			press(t, m, keys...)
			assertPainted(t, m.View(), 64)

			m.problem = "worktree \"/code/api.worktrees/topic\" was created, but setup failed:\nnpm ERR! missing script\nexit status 1"
			assertPainted(t, m.View(), 64)
		})
	}
	t.Run("removal and move", func(t *testing.T) {
		login.Locked = false
		m := loadedPicker([]worktree.Worktree{trees[0], login}, nil, statuses)
		m.resize(64, 14)
		press(t, m, "login", "tab", "down", "enter")
		assertPainted(t, m.View(), 64)
		press(t, m, "esc", "down", "enter", "../elsewhere")
		if m.mode != moveMode {
			t.Fatal("expected the move prompt")
		}
		assertPainted(t, m.View(), 64)
	})
}

func assertPainted(t *testing.T, view string, width int) {
	t.Helper()
	painted := false
	for number, line := range strings.Split(view, "\n") {
		if got := ansi.StringWidth(line); got != width {
			t.Fatalf("line %d is %d cells wide, want %d: %q", number+1, got, width, ansi.Strip(line))
		}
		column := 0
		for i := 0; i < len(line); {
			if strings.HasPrefix(line[i:], "\x1b[") {
				end := i + strings.IndexByte(line[i:], 'm')
				codes := strings.Split(line[i+2:end], ";")
				for c := 0; c < len(codes); c++ {
					switch codes[c] {
					case "", "0", "49":
						painted = false
					case "48":
						painted = true
						fallthrough
					case "38": // skip the colour's own arguments
						if c+1 < len(codes) && codes[c+1] == "2" {
							c += 4
						} else {
							c += 2
						}
					}
				}
				i = end + 1
				continue
			}
			_, size := utf8.DecodeRuneInString(line[i:])
			if !painted {
				t.Fatalf("line %d, column %d has no background: %q", number+1, column+1, ansi.Strip(line))
			}
			column++
			i += size
		}
	}
}

func TestPullRequestsAreOfferedFromANumberOrURL(t *testing.T) {
	m := loadedPicker([]worktree.Worktree{{Path: "/code/api", Branch: "main", Main: true}}, nil, nil)
	press(t, m, "#42")
	if name, kind, _ := m.rowText(m.rows[0]); name != "#42" || kind != "pull request" {
		t.Fatalf("a pull request number must be the first thing offered: %v", rowNames(m))
	}
	press(t, m, "esc", "https://github.com/octo/api/pull/42/files")
	if len(m.rows) != 1 || m.rows[0].pr != "https://github.com/octo/api/pull/42" {
		t.Fatalf("a pull request URL must offer only that pull request: %v", rowNames(m))
	}
}
