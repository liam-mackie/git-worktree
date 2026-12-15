package tui

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/liam-mackie/git-worktree/internal/worktree"
)

// Typing always filters. Enter does the obvious thing with the highlighted row
// (open a worktree, check out a branch, create a new one) and Tab opens that
// row's options. Every option is a menu item, so there are no forms. Ctrl+D is
// the one shortcut: it goes straight to removing the highlighted worktree.

type pickerMode uint8

const (
	browseMode pickerMode = iota // worktrees, then branches and "create" once something is typed
	baseMode                     // choosing the branch a new worktree starts from
	moveMode                     // typing a worktree's new folder
)

type row struct {
	tree   *worktree.Worktree // an existing worktree
	ref    *worktree.Ref      // a branch without a worktree, or a base candidate
	pr     string             // a pull request, as the GitHub CLI names it
	create bool               // the typed name as a new branch
	head   bool               // base candidate: wherever wt was started
}

type menuKind uint8

const (
	worktreeMenu menuKind = iota
	removeMenu
	createMenu
)

type menuItem struct {
	label    string
	disabled string // why it is unavailable; empty when it can run
	danger   bool
	run      func() tea.Cmd
}

type optionMenu struct {
	kind   menuKind
	crumbs []string
	info   []string
	items  []menuItem
	index  int
	parent *optionMenu
}

type picker struct {
	ctx           context.Context
	service       *worktree.Service
	styles        styles
	gh            bool // the GitHub CLI is installed
	width, height int

	trees    []worktree.Worktree
	refs     []worktree.Ref
	statuses map[string]worktree.Status
	load     int
	loading  bool

	input  textinput.Model
	filter string // the browse filter while the input is borrowed by another mode
	mode   pickerMode
	rows   []row
	index  int
	menu   *optionMenu
	target worktree.Worktree // the worktree whose options are open
	branch string            // the new branch whose options are open
	base   *worktree.Ref     // its starting point; nil is HEAD

	busy, notice, problem string
	selection             string
	canceled              bool
}

type loadedMsg struct {
	load  int
	trees []worktree.Worktree
	refs  []worktree.Ref
	err   error
}

type statusMsg struct {
	load, index int
	path        string
	status      worktree.Status
}

type doneMsg struct {
	open, notice string
	err          error
}

func newPicker(ctx context.Context, service *worktree.Service, styles styles) *picker {
	m := &picker{ctx: ctx, service: service, styles: styles, width: 78, height: 24, loading: true}
	m.input = textinput.New()
	m.input.Prompt = "> "
	m.input.PromptStyle = m.styles.muted
	m.input.TextStyle = m.styles.normal
	m.input.PlaceholderStyle = m.styles.muted
	m.input.Cursor.Style = m.styles.selected
	m.input.Cursor.TextStyle = m.styles.normal
	m.borrowInput("", "type to find or create a worktree")
	m.input.Focus()
	_, err := exec.LookPath("gh")
	m.gh = err == nil
	return m
}

func (m *picker) Init() tea.Cmd {
	return tea.Batch(m.reload(), textinput.Blink)
}

func (m *picker) reload() tea.Cmd {
	m.load++
	m.loading = true
	ctx, service, load := m.ctx, m.service, m.load
	return func() tea.Msg {
		trees, err := service.Inventory(ctx)
		if err != nil {
			return loadedMsg{load: load, err: err}
		}
		refs, err := service.Refs(ctx)
		return loadedMsg{load: load, trees: trees, refs: refs, err: err}
	}
}

// inspect reads one status at a time, so a large repository cannot start a
// Git process per worktree at once.
func (m *picker) inspect(index int) tea.Cmd {
	for ; index < len(m.trees); index++ {
		if !m.trees[index].Bare && !m.trees[index].Missing {
			break
		}
	}
	if index >= len(m.trees) {
		return nil
	}
	ctx, service, load, path := m.ctx, m.service, m.load, m.trees[index].Path
	return func() tea.Msg {
		return statusMsg{load: load, index: index, path: path, status: service.Inspect(ctx, path)}
	}
}

func (m *picker) act(label string, run func(ctx context.Context) (open, notice string, err error)) tea.Cmd {
	m.busy = label
	ctx := m.ctx
	return func() tea.Msg {
		open, notice, err := run(ctx)
		return doneMsg{open: open, notice: notice, err: err}
	}
}

func (m *picker) borrowInput(value, placeholder string) {
	m.input.SetValue(value)
	m.input.CursorEnd()
	m.input.Placeholder = placeholder
}

func (m *picker) browse() {
	m.mode = browseMode
	m.borrowInput(m.filter, "type to find or create a worktree")
	m.rebuild()
}

func (m *picker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
	case loadedMsg:
		if msg.load != m.load {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.problem = msg.err.Error()
			return m, nil
		}
		first := m.trees == nil
		m.trees, m.refs = msg.trees, msg.refs
		m.statuses = make(map[string]worktree.Status, len(m.trees))
		m.rebuild()
		if first {
			for i, row := range m.rows {
				if row.tree != nil && row.tree.Current {
					m.index = i
				}
			}
		}
		return m, m.inspect(0)
	case statusMsg:
		if msg.load != m.load {
			return m, nil
		}
		m.statuses[msg.path] = msg.status
		if m.menu != nil && msg.path == m.target.Path {
			m.openMenu(m.menu.kind, m.menu.parent, m.menu.index)
		}
		return m, m.inspect(msg.index + 1)
	case doneMsg:
		m.busy = ""
		switch {
		case msg.err != nil:
			// A failed setup still leaves a new worktree to show.
			m.problem = msg.err.Error()
			return m, m.reload()
		case msg.open != "":
			m.selection = msg.open
			return m, tea.Quit
		default:
			// The row acted on may be gone, so the list starts over.
			m.notice, m.filter = msg.notice, ""
			m.menu = nil
			m.browse()
			return m, m.reload()
		}
	case tea.KeyMsg:
		return m, m.key(msg)
	default:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *picker) key(msg tea.KeyMsg) tea.Cmd {
	name := msg.String()
	if name == "ctrl+c" {
		m.canceled = true
		return tea.Quit
	}
	if m.busy != "" {
		return nil
	}
	m.problem, m.notice = "", ""
	if m.mode == browseMode && m.menu != nil {
		return m.menuKey(name)
	}
	switch name {
	case "esc":
		switch {
		case m.mode != browseMode:
			m.browse() // back to the menu that asked
		case m.input.Value() != "":
			m.input.SetValue("")
			m.rebuild()
		default:
			return tea.Quit
		}
	case "up", "ctrl+p":
		m.index = max(0, m.index-1)
	case "down", "ctrl+n":
		m.index = max(0, min(len(m.rows)-1, m.index+1))
	case "enter":
		return m.enter()
	case "tab":
		m.options()
	case "ctrl+d":
		if m.mode == browseMode {
			m.remove()
			break
		}
		fallthrough // elsewhere it edits the text being typed
	default:
		before := m.input.Value()
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		if m.input.Value() != before {
			m.index = 0
			m.rebuild()
		}
		return cmd
	}
	return nil
}

func (m *picker) menuKey(name string) tea.Cmd {
	menu := m.menu
	step := 0
	switch name {
	case "esc":
		m.menu = menu.parent
	case "up", "ctrl+p", "shift+tab":
		step = -1
	case "down", "ctrl+n", "tab":
		step = 1
	case "enter":
		if item := menu.items[menu.index]; item.disabled == "" {
			return item.run()
		}
	}
	for i := menu.index + step; step != 0 && i >= 0 && i < len(menu.items); i += step {
		if menu.items[i].disabled == "" {
			menu.index = i
			break
		}
	}
	return nil
}

func (m *picker) rebuild() {
	value := m.input.Value()
	query := strings.ToLower(value)
	m.rows = m.rows[:0]
	defer func() { m.index = max(0, min(m.index, len(m.rows)-1)) }()
	switch m.mode {
	case moveMode:
		return
	case baseMode:
		if query == "" || strings.Contains("head", query) {
			m.rows = append(m.rows, row{head: true})
		}
		for i := range m.refs {
			if strings.Contains(strings.ToLower(m.refs[i].Name), query) {
				m.rows = append(m.rows, row{ref: &m.refs[i]})
			}
		}
		return
	}
	if reference, ok := worktree.PullRequestReference(value); ok {
		m.rows = append(m.rows, row{pr: reference})
	}
	held := make(map[string]bool, len(m.trees)) // branches that already have a worktree
	for i := range m.trees {
		tree := &m.trees[i]
		held[tree.Branch] = tree.Branch != ""
		if query == "" || strings.Contains(strings.ToLower(tree.Branch+" "+tree.Path), query) {
			m.rows = append(m.rows, row{tree: tree})
		}
	}
	if query == "" {
		return
	}
	local := make(map[string]bool, len(m.refs))
	for _, ref := range m.refs {
		if !ref.Remote {
			local[ref.Name] = true
		}
	}
	branches := 0
	for i := range m.refs {
		ref := &m.refs[i]
		name := ref.Name
		if ref.Remote {
			// A remote branch is offered until it has a local counterpart.
			if name = ref.LocalName; name == "" || local[name] {
				continue
			}
		}
		if held[name] || !strings.Contains(strings.ToLower(ref.Name), query) {
			continue
		}
		if branches++; branches > 8 {
			break
		}
		m.rows = append(m.rows, row{ref: ref})
	}
	if !held[value] && !local[value] && printableInput(value) && strings.TrimSpace(value) == value && !strings.Contains(value, "://") {
		m.rows = append(m.rows, row{create: true})
	}
}

func (m *picker) enter() tea.Cmd {
	service := m.service
	if m.mode == moveMode {
		tree, destination := m.target, m.input.Value()
		if destination == "" {
			return nil
		}
		return m.act("Moving…", func(ctx context.Context) (string, string, error) {
			_, err := service.Move(ctx, tree.Path, destination)
			return "", "Moved " + branchLabel(tree), err
		})
	}
	if m.index >= len(m.rows) {
		return nil
	}
	row := m.rows[m.index]
	switch {
	case m.mode == baseMode:
		m.base = row.ref
		m.browse()
		m.openMenu(createMenu, nil, 0)
	case row.pr != "":
		reference := row.pr
		return m.act("Checking out the pull request…", func(ctx context.Context) (string, string, error) {
			path, err := service.PullRequest(ctx, reference)
			return path, "", err
		})
	case row.tree != nil:
		return m.open(*row.tree)
	case row.create:
		m.branch, m.base = m.input.Value(), nil
		return m.create()
	default:
		ref := *row.ref
		return m.act("Checking out…", func(ctx context.Context) (string, string, error) {
			if ref.Remote {
				path, err := service.Track(ctx, ref.Name, "")
				return path, "", err
			}
			path, err := service.Add(ctx, ref.Name, "", false)
			return path, "", err
		})
	}
	return nil
}

func (m *picker) options() {
	if m.mode != browseMode || m.index >= len(m.rows) {
		return
	}
	switch row := m.rows[m.index]; {
	case row.tree != nil:
		m.filter, m.target = m.input.Value(), *row.tree
		m.openMenu(worktreeMenu, nil, 0)
	case row.create:
		m.filter, m.branch, m.base = m.input.Value(), m.input.Value(), nil
		m.openMenu(createMenu, nil, 0)
	}
}

// remove asks to remove the highlighted worktree without going through its options.
func (m *picker) remove() {
	if m.index >= len(m.rows) || m.rows[m.index].tree == nil {
		return
	}
	tree := *m.rows[m.index].tree
	if reason := pinned(tree); reason != "" {
		m.problem = "Cannot remove " + branchLabel(tree) + ": " + reason
		return
	}
	m.filter, m.target = m.input.Value(), tree
	m.confirmRemoval(nil)
}

// confirmRemoval opens on Cancel unless removing is the expected answer: the
// worktree has no uncommitted changes and its upstream branch was deleted, as
// it is once a pull request is merged.
func (m *picker) confirmRemoval(parent *optionMenu) {
	index := 0
	if status, known := m.statuses[m.target.Path]; known && status.Error == "" && status.Gone && changes(status) == 0 {
		index = 1
	}
	m.openMenu(removeMenu, parent, index)
}

// pinned is why a worktree can be neither removed nor moved; empty when it can.
func pinned(tree worktree.Worktree) string {
	switch {
	case tree.Main:
		return "this is the main checkout"
	case tree.Current:
		return "you are in it"
	case tree.Locked:
		return "unlock it first"
	case tree.Missing:
		return "folder is missing"
	case tree.Bare:
		return "bare repository"
	}
	return ""
}

func (m *picker) open(tree worktree.Worktree) tea.Cmd {
	if tree.Bare || tree.Missing {
		m.problem = "Cannot open " + branchLabel(tree) + ": its folder is missing or it is a bare repository"
		return nil
	}
	m.selection = tree.Path
	return tea.Quit
}

func (m *picker) resize(width, height int) {
	m.width, m.height = max(1, width-2), height
	m.input.Width = max(1, m.width-5)
}

func (m *picker) create() tea.Cmd {
	service, branch, from := m.service, m.branch, "HEAD"
	if m.base != nil {
		from = "refs/heads/" + m.base.Name
		if m.base.Remote {
			from = "refs/remotes/" + m.base.Name
		}
	}
	return m.act("Creating…", func(ctx context.Context) (string, string, error) {
		path, err := service.Create(ctx, branch, from, "")
		return path, "", err
	})
}

// hereLabel names the default starting point: the branch wt was started in.
func (m *picker) hereLabel() string {
	for _, tree := range m.trees {
		if tree.Current {
			return branchLabel(tree)
		}
	}
	return "HEAD"
}

func (m *picker) baseLabel() string {
	if m.base != nil {
		return safeText(m.base.Name)
	}
	return m.hereLabel()
}

// short is a path relative to the folder that holds the repository, which is
// where worktrees live by default.
func (m *picker) short(path string) string {
	if relative, err := filepath.Rel(filepath.Dir(m.service.MainPath), path); err == nil && filepath.IsLocal(relative) {
		return safeText(relative)
	}
	return safeText(path)
}

func plural(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", count, noun)
}

func changes(status worktree.Status) int {
	return status.Staged + status.Unstaged + status.Untracked
}

// openMenu builds a menu from current data; a status arriving later rebuilds
// it in place, which is why the highlighted index is a parameter.
func (m *picker) openMenu(kind menuKind, parent *optionMenu, index int) {
	menu := &optionMenu{kind: kind, parent: parent, index: index}
	tree, service := m.target, m.service
	status, known := m.statuses[tree.Path]
	dirty := changes(status)
	switch kind {
	case worktreeMenu:
		menu.crumbs = []string{branchLabel(tree)}
		menu.info = append(menu.info, m.styles.muted.Render(m.short(tree.Path)))
		switch {
		case tree.Bare:
			menu.info = append(menu.info, m.styles.normal.Render("Bare repository: there are no files to open here"))
		case tree.Missing:
			menu.info = append(menu.info, m.styles.danger.Render("The folder is missing"))
		case !known:
			menu.info = append(menu.info, m.styles.muted.Render("Checking for changes…"))
		case status.Error != "":
			menu.info = append(menu.info, m.styles.danger.Render(status.Error))
		default:
			summary := "No uncommitted changes"
			if dirty > 0 {
				summary = plural(dirty, "uncommitted change")
			}
			if upstream := safeText(status.Upstream); upstream != "" {
				switch {
				case status.Gone:
					summary += " · " + upstream + " was deleted"
				case status.Ahead > 0 && status.Behind > 0:
					summary += fmt.Sprintf(" · %d ahead, %d behind %s", status.Ahead, status.Behind, upstream)
				case status.Ahead > 0:
					summary += fmt.Sprintf(" · %d ahead of %s", status.Ahead, upstream)
				case status.Behind > 0:
					summary += fmt.Sprintf(" · %d behind %s", status.Behind, upstream)
				default:
					summary += " · up to date with " + upstream
				}
			}
			menu.info = append(menu.info, m.styles.normal.Render(summary))
			menu.info = append(menu.info, m.styles.muted.Render(shortHead(tree.Head)+" "+safeText(status.Subject)))
		}
		if tree.Locked {
			menu.info = append(menu.info, m.styles.normal.Render("Locked "+safeText(tree.LockReason)))
		}
		unavailable, fixed := "", pinned(tree)
		switch {
		case tree.Bare:
			unavailable = "bare repository"
		case tree.Missing:
			unavailable = "folder is missing"
		}
		lock, locked := "Lock", "main checkout cannot be locked"
		if tree.Locked {
			lock = "Unlock"
		}
		if !tree.Main && !tree.Bare {
			locked = ""
		}
		menu.items = []menuItem{
			{label: "Open", disabled: unavailable, run: func() tea.Cmd { return m.open(tree) }},
			{label: "Remove…", disabled: fixed, run: func() tea.Cmd { m.confirmRemoval(m.menu); return nil }},
			{label: "Move…", disabled: fixed, run: func() tea.Cmd {
				m.mode = moveMode
				m.borrowInput("", "new folder")
				m.rebuild()
				return nil
			}},
			{label: lock, disabled: locked, run: func() tea.Cmd {
				return m.act(lock+"ing…", func(ctx context.Context) (string, string, error) {
					if tree.Locked {
						return "", "Unlocked " + branchLabel(tree), service.Unlock(ctx, tree.Path)
					}
					return "", "Locked " + branchLabel(tree), service.Lock(ctx, tree.Path, "")
				})
			}},
		}
		if tree.Missing || tree.Prunable {
			menu.items = append(menu.items, menuItem{label: "Forget missing worktrees", run: func() tea.Cmd {
				return m.act("Cleaning up…", func(ctx context.Context) (string, string, error) {
					_, err := service.Prune(ctx, true)
					return "", "Forgot missing worktrees", err
				})
			}})
		}
	case removeMenu:
		menu.crumbs = []string{branchLabel(tree), "Remove"}
		menu.info = []string{m.styles.normal.Render("Deletes the folder " + m.short(tree.Path) + ".")}
		// Only a branch whose upstream is gone can be deleted from here: its
		// pull request is over, and nothing else says what became of it.
		deletable := tree.Branch != "" && known && status.Error == "" && status.Gone
		switch {
		case deletable:
			menu.info = append(menu.info, m.styles.normal.Render("The branch "+branchLabel(tree)+" is kept unless you delete it too."))
		case tree.Branch != "":
			menu.info = append(menu.info, m.styles.normal.Render("The branch "+branchLabel(tree)+" is kept."))
		}
		confirm := menuItem{label: "Remove", danger: true, run: func() tea.Cmd {
			return m.act("Removing…", func(ctx context.Context) (string, string, error) {
				_, err := service.Remove(ctx, tree.Path, dirty > 0, false)
				return "", "Removed " + branchLabel(tree), err
			})
		}}
		switch {
		case !known:
			confirm.disabled = "checking for changes…"
		case status.Error != "":
			confirm.disabled = "its changes cannot be checked"
			menu.info = append(menu.info, m.styles.danger.Render(status.Error))
		case dirty > 0:
			confirm.label = "Remove and discard " + plural(dirty, "change")
			menu.info = append(menu.info, m.styles.danger.Render(plural(dirty, "uncommitted change")+" will be lost."))
		}
		if status.Ignored > 0 {
			menu.info = append(menu.info, m.styles.danger.Render(plural(status.Ignored, "ignored file")+" will be deleted."))
		}
		menu.items = []menuItem{{label: "Cancel", run: func() tea.Cmd { m.menu = m.menu.parent; return nil }}, confirm}
		if deletable {
			menu.items = append(menu.items, menuItem{label: confirm.label + " and delete the branch", danger: true, run: func() tea.Cmd {
				return m.act("Removing…", func(ctx context.Context) (string, string, error) {
					_, err := service.Remove(ctx, tree.Path, dirty > 0, true)
					// The commit is how an unpushed branch is brought back.
					return "", "Removed " + branchLabel(tree) + " and deleted its branch (was " + shortHead(tree.Head) + ")", err
				})
			}})
		}
	case createMenu:
		menu.crumbs = []string{"New worktree"}
		menu.info = []string{m.styles.normal.Render("New branch " + safeText(m.branch))}
		if path, err := service.PlannedPath(m.branch); err == nil {
			menu.info = append(menu.info, m.styles.muted.Render("in "+m.short(path)))
		}
		menu.items = []menuItem{
			{label: "Create from " + m.baseLabel(), run: m.create},
			{label: "Start from another branch…", run: func() tea.Cmd {
				m.mode = baseMode
				m.borrowInput("", "type to find a branch")
				m.index = 0
				m.rebuild()
				return nil
			}},
		}
	}
	for menu.index < len(menu.items)-1 && menu.items[menu.index].disabled != "" {
		menu.index++
	}
	m.menu = menu
}

func (m *picker) state(tree worktree.Worktree) string {
	var parts []string
	if tree.Current {
		parts = append(parts, "here")
	}
	status, known := m.statuses[tree.Path]
	switch {
	case tree.Bare:
		parts = append(parts, "bare")
	case tree.Missing:
		parts = append(parts, "missing")
	case !known:
		parts = append(parts, "…")
	case status.Error != "":
		parts = append(parts, "unknown")
	default:
		if dirty := changes(status); dirty > 0 {
			parts = append(parts, fmt.Sprintf("●%d", dirty))
		}
		if status.Ahead > 0 {
			parts = append(parts, fmt.Sprintf("↑%d", status.Ahead))
		}
		if status.Behind > 0 {
			parts = append(parts, fmt.Sprintf("↓%d", status.Behind))
		}
		if status.Gone {
			parts = append(parts, "gone")
		}
	}
	if tree.Locked {
		parts = append(parts, "locked")
	}
	return strings.Join(parts, " ")
}

func (m *picker) rowText(row row) (name, state, detail string) {
	switch {
	case row.pr != "" && m.gh:
		return "#" + row.pr[strings.LastIndexByte(row.pr, '/')+1:], "pull request", "check out with the GitHub CLI"
	case row.pr != "":
		return "#" + row.pr[strings.LastIndexByte(row.pr, '/')+1:], "pull request", "needs the GitHub CLI (gh)"
	case row.tree != nil:
		return branchLabel(*row.tree), m.state(*row.tree), m.short(row.tree.Path)
	case row.create:
		return "+ " + safeText(m.input.Value()), "new branch", "from " + m.hereLabel()
	case row.head:
		return m.hereLabel(), "current", "where you are now"
	case m.mode == baseMode && row.ref.Remote:
		return safeText(row.ref.Name), "remote", ""
	case m.mode == baseMode:
		return safeText(row.ref.Name), "", ""
	case row.ref.Remote:
		return safeText(row.ref.LocalName), "remote", "check out " + safeText(row.ref.Name)
	default:
		return safeText(row.ref.Name), "branch", "check out in a new worktree"
	}
}

func (m *picker) View() string {
	if m.width < 24 || m.height < 8 {
		return "wt: terminal too small"
	}
	var crumbs, body []string
	hint := "enter choose · esc back"
	if m.mode == browseMode && m.menu != nil {
		crumbs = m.menu.crumbs
		body = append(body, m.menu.info...)
		body = append(body, "")
		for i, item := range m.menu.items {
			line, style := "  "+item.label, m.styles.normal
			switch {
			case item.disabled != "":
				line, style = cell(line, 12)+"  "+item.disabled, m.styles.muted
			case i == m.menu.index && m.busy == "":
				line, style = "> "+item.label, m.styles.selected
			case item.danger:
				style = m.styles.danger
			}
			body = append(body, style.Render(cell(line, m.width-1)))
		}
	} else {
		body = []string{m.inputLine(), ""}
		switch m.mode {
		case baseMode:
			crumbs = []string{"New worktree", "Start from"}
		case moveMode:
			crumbs, hint = []string{branchLabel(m.target), "Move"}, "enter move · esc back"
			body = append(body,
				m.styles.normal.Render("Moves "+m.short(m.target.Path)+". Its branch and files are kept."),
				m.styles.muted.Render("Relative to "+safeText(m.service.Directory)))
		default:
			hint = m.browseHint()
		}
		names := make([][3]string, len(m.rows))
		nameWidth := 12
		for i, row := range m.rows {
			names[i][0], names[i][1], names[i][2] = m.rowText(row)
			nameWidth = max(nameWidth, ansi.StringWidth(names[i][0]))
		}
		nameWidth = min(nameWidth, max(12, m.width/3))
		capacity := max(1, m.height-4-len(body)-len(m.feedback()))
		start := min(max(0, m.index-capacity/2), max(0, len(m.rows)-capacity))
		for i := start; i < min(len(m.rows), start+capacity); i++ {
			line, style := "  ", m.styles.normal
			if i == m.index && m.busy == "" {
				line, style = "> ", m.styles.selected
			}
			line += cell(names[i][0], nameWidth) + "  " + cell(names[i][1], 12) + "  " + names[i][2]
			body = append(body, style.Render(cell(line, m.width-1)))
		}
		switch {
		case m.loading && len(m.rows) == 0:
			body = append(body, m.styles.muted.Render("  Loading…"))
		case len(m.rows) == 0 && m.mode != moveMode:
			body = append(body, m.styles.muted.Render("  Nothing matches"))
		}
	}
	feedback := m.feedback()
	for len(body)+len(feedback) < m.height-4 {
		body = append(body, "")
	}
	body = append(body[:max(0, m.height-4-len(feedback))], feedback...)

	title := "wt · " + safeText(filepath.Base(m.service.MainPath))
	for _, crumb := range crumbs {
		title += " › " + crumb
	}
	title = " " + ansi.Truncate(title, m.width-4, "…") + " "
	border := m.styles.border
	frame := []string{border.Render("┌─") + m.styles.title.Render(title) + border.Render(strings.Repeat("─", max(0, m.width-1-ansi.StringWidth(title)))+"┐")}
	// Every cell is painted. A line carries its own styles, so the padding
	// around it is styled separately: text after a line's reset would otherwise
	// show the terminal's background instead of the picker's.
	for _, line := range body {
		padding := strings.Repeat(" ", max(0, m.width-1-ansi.StringWidth(line)))
		frame = append(frame, border.Render("│")+m.styles.normal.Render(" ")+ansi.Truncate(line, m.width-1, "")+ansi.ResetStyle+m.styles.normal.Render(padding)+border.Render("│"))
	}
	frame = append(frame,
		border.Render("├"+strings.Repeat("─", m.width)+"┤"),
		border.Render("│")+m.styles.muted.Render(cell(" "+hint, m.width))+border.Render("│"),
		border.Render("└"+strings.Repeat("─", m.width)+"┘"))
	return strings.Join(frame, "\n")
}

func (m *picker) inputLine() string {
	if m.input.Value() != "" {
		return m.input.View()
	}
	// The text input pads an empty field's placeholder with unstyled spaces.
	cursor := m.input.Cursor
	cursor.SetChar(" ")
	return m.styles.muted.Render(m.input.Prompt) + cursor.View() + m.styles.muted.Render(m.input.Placeholder)
}

func (m *picker) browseHint() string {
	leave := "esc quit"
	if m.input.Value() != "" {
		leave = "esc clear"
	}
	if m.index < len(m.rows) {
		switch row := m.rows[m.index]; {
		case row.tree != nil:
			return "enter open · tab options · ctrl+d remove · " + leave
		case row.create:
			return "enter create · tab options · " + leave
		default:
			return "enter check out · " + leave
		}
	}
	return leave
}

func (m *picker) feedback() []string {
	text, style := m.notice, m.styles.success
	switch {
	case m.busy != "":
		text, style = m.busy, m.styles.muted
	case m.problem != "":
		text, style = m.problem, m.styles.danger
	}
	if text == "" {
		return nil
	}
	lines := strings.Split(ansi.Wrap(safeText(strings.Join(strings.Fields(text), " ")), max(1, m.width-2), pathBreaks), "\n")
	if len(lines) > 4 {
		// An error opens with what failed and ends with why.
		lines = append(lines[:1:1], "…", lines[len(lines)-2], lines[len(lines)-1])
	}
	for i := range lines {
		lines[i] = style.Render(lines[i])
	}
	return lines
}
