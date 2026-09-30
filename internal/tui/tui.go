package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/liammackie/git-worktree/internal/worktree"
	"golang.org/x/term"
)

// Run presents the worktree picker without writing to stdout. Its input is the
// controlling terminal, so it also works inside a shell command substitution.
func Run(ctx context.Context, service *worktree.Service) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if service == nil {
		return "", errors.New("the worktree picker requires an open repository")
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return "", fmt.Errorf("open interactive terminal: %w; run wt switch in a terminal, or pass an explicit worktree target", err)
	}
	defer tty.Close()
	if !term.IsTerminal(int(tty.Fd())) || !term.IsTerminal(int(os.Stderr.Fd())) {
		return "", errors.New("the worktree picker requires a controlling terminal and terminal stderr; leave stderr attached to the terminal, or pass an explicit worktree target")
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := newModel(ctx, service)
	if width, height, sizeErr := term.GetSize(int(os.Stderr.Fd())); sizeErr == nil {
		m.width, m.height = max(1, width-2), max(2, height-1)
		m.resizeInputs()
	}
	program := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(tty), tea.WithOutput(os.Stderr), tea.WithAltScreen())
	_, err = program.Run()
	if m.cancelScan != nil {
		m.cancelScan()
	}
	m.closeDialog()
	if m.canceled || errors.Is(err, tea.ErrInterrupted) {
		return "", context.Canceled
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("run worktree picker: %w", err)
	}
	return m.selection, nil
}

type model struct {
	ctx           context.Context
	service       *worktree.Service
	width, height int // Interior columns and rows including the titled top border.
	styles        styles

	items           []worktree.Worktree
	visible         []int
	index           int
	statuses        map[string]worktree.Status
	pending         []string
	inspectionTotal int
	generation      int
	cancelScan      context.CancelFunc
	scanCtx         context.Context
	loading         bool
	inventoryError  string

	filter         textinput.Model
	filtering      bool
	previousFilter string
	help           bool
	helpScroll     int
	dialog         *dialog
	dialogID       int
	busy           string
	notice         string
	problem        string
	selection      string
	canceled       bool
}

type inventoryMsg struct {
	generation int
	preferred  string
	items      []worktree.Worktree
	err        error
}

type statusMsg struct {
	generation int
	path       string
	status     worktree.Status
}

type selectedMsg struct {
	path string
	err  error
}

type mutationMsg struct {
	path     string
	notice   string
	err      error
	existing *worktree.Worktree
}

func newModel(ctx context.Context, service *worktree.Service) *model {
	m := &model{
		ctx: ctx, service: service, width: 78, height: 23,
		styles: newStyles(), statuses: make(map[string]worktree.Status),
	}
	m.filter = m.newInput("branch or path")
	m.resizeInputs()
	return m
}

func (m *model) Init() tea.Cmd {
	return m.refresh("")
}

func (m *model) refresh(preferred string) tea.Cmd {
	if m.cancelScan != nil {
		m.cancelScan()
	}
	m.scanCtx, m.cancelScan = context.WithCancel(m.ctx)
	m.generation++
	m.inspectionTotal = 0
	m.pending = nil
	m.loading = true
	m.inventoryError = ""
	ctx, service, generation := m.scanCtx, m.service, m.generation
	return func() tea.Msg {
		items, err := service.Inventory(ctx)
		return inventoryMsg{generation: generation, preferred: preferred, items: items, err: err}
	}
}

func (m *model) nextInspection() tea.Cmd {
	if len(m.pending) == 0 {
		return nil
	}
	path := m.pending[0]
	m.pending = m.pending[1:]
	ctx, service, generation := m.scanCtx, m.service, m.generation
	return func() tea.Msg {
		return statusMsg{generation: generation, path: path, status: service.Inspect(ctx, path)}
	}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = max(1, msg.Width-2), max(2, msg.Height-1)
		m.resizeInputs()
		return m, nil
	case inventoryMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.inventoryError = msg.err.Error()
			return m, nil
		}
		preferred := msg.preferred
		if preferred == "" {
			preferred = m.selectedPath()
		}
		m.items = msg.items
		m.statuses = make(map[string]worktree.Status, len(m.items))
		if preferred == "" {
			for _, item := range m.items {
				if item.Current {
					preferred = item.Path
					break
				}
			}
		}
		m.rebuildVisible(preferred)
		selected := m.selectedPath()
		for _, item := range m.items {
			if item.Path == selected && !item.Bare && !item.Missing {
				m.pending = append(m.pending, item.Path)
			}
		}
		for _, item := range m.items {
			if item.Path != selected && !item.Bare && !item.Missing {
				m.pending = append(m.pending, item.Path)
			}
		}
		m.inspectionTotal = len(m.pending)
		cmds := make([]tea.Cmd, 0, 4)
		for range 4 {
			if cmd := m.nextInspection(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		return m, tea.Batch(cmds...)
	case statusMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		m.statuses[msg.path] = msg.status
		return m, m.nextInspection()
	case refsMsg:
		if d := m.findDialog(msg.id); d != nil {
			d.refsLoading = false
			d.refs = msg.refs
			d.refIndex = -1
			if msg.err != nil {
				d.refsError = msg.err.Error()
			} else {
				d.refsError = ""
			}
			if d == m.dialog && d.kind == createDialog {
				var focus tea.Cmd
				if d.focus >= 0 && !m.inputVisible(d.focus) {
					focus = m.focusControl(0)
				}
				return m, tea.Batch(focus, m.previewDestination(false))
			}
		}
		return m, nil
	case destinationRequestMsg:
		return m, m.loadDestination(msg.id, msg.version)
	case destinationMsg:
		if d := m.findDialog(msg.id); d != nil && d.destinationVersion == msg.version {
			d.destinationLoading = false
			d.destination = msg.path
			d.destinationError = ""
			if msg.err != nil {
				d.destinationError = msg.err.Error()
			}
		}
		return m, nil
	case removalMsg:
		return m, m.receiveRemoval(msg)
	case pruneMsg:
		if d := m.findDialog(msg.id); d != nil && d.checkVersion == msg.version {
			d.checking, d.ready = false, false
			d.focus = cancelControl
			d.err, d.pruneEntries = "", nil
			if msg.err != nil {
				d.err = msg.err.Error()
			} else {
				d.pruneEntries = msg.entries
				for _, entry := range msg.entries {
					if entry.Prune {
						d.ready = true
						break
					}
				}
			}
		}
		return m, nil
	case mutationMsg:
		m.busy = ""
		if msg.existing != nil {
			parent := m.dialog
			m.setDialog(&dialog{kind: existingDialog, target: *msg.existing, parent: parent, ready: selectionError(*msg.existing) == nil})
			return m, nil
		}
		if msg.err != nil {
			m.setError(msg.err)
			cmds := []tea.Cmd{m.refresh("")}
			if m.dialog != nil && (m.dialog.kind == removeDialog || m.dialog.kind == forceDialog) {
				m.dialog.kind = removeDialog
				m.dialog.inputs = nil
				m.focusControl(cancelControl)
				m.dialog.checking = true
				m.dialog.ready = false
				cmds = append(cmds, m.checkRemoval())
			}
			return m, tea.Batch(cmds...)
		}
		m.closeDialog()
		m.notice = msg.notice
		m.problem = ""
		if msg.path != "" {
			m.filter.SetValue("")
			m.filter.Blur()
			m.filtering = false
		}
		return m, m.refresh(msg.path)
	case selectedMsg:
		m.busy = ""
		if msg.err != nil {
			m.setError(msg.err)
			return m, m.refresh("")
		}
		m.selection = msg.path
		return m, tea.Quit
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			m.canceled = true
			return m, tea.Quit
		}
		if m.busy != "" {
			return m, nil
		}
		if m.terminalTooSmall() {
			switch msg.String() {
			case "q", "esc":
				if m.dialog != nil {
					return m, m.dismissDialog()
				}
				return m, tea.Quit
			case "j", "k", "up", "down":
				m.navigate(msg.String())
			}
			return m, nil
		}
		if m.help {
			switch msg.String() {
			case "?", "q", "esc", "enter":
				m.help = false
			case "down", "j":
				m.helpScroll++
			case "up", "k":
				m.helpScroll = max(0, m.helpScroll-1)
			case "pgdown", "ctrl+d":
				m.helpScroll += max(1, m.height-5)
			case "pgup", "ctrl+u":
				m.helpScroll = max(0, m.helpScroll-max(1, m.height-5))
			case "home", "g":
				m.helpScroll = 0
			case "end", "G":
				m.helpScroll = len(m.helpLines())
			}
			m.helpScroll = min(m.helpScroll, max(0, len(m.helpLines())-max(1, m.height-2)))
			return m, nil
		}
		if m.dialog != nil {
			return m, m.updateDialog(msg)
		}
		if m.filtering {
			switch msg.String() {
			case "esc":
				path := m.selectedPath()
				m.filter.SetValue(m.previousFilter)
				m.filter.Blur()
				m.filtering = false
				m.rebuildVisible(path)
				return m, nil
			case "tab", "shift+tab":
				m.filter.Blur()
				m.filtering = false
				return m, nil
			case "enter":
				if item, ok := m.selected(); ok {
					return m, m.selectWorktree(item)
				}
				return m, nil
			case "up", "down":
				m.navigate(msg.String())
				return m, nil
			}
			return m, m.updateFilter(msg)
		}
		return m, m.updateList(msg)
	}
	if m.busy == "" && m.dialog != nil {
		return m, m.updateDialogInput(msg)
	}
	if m.filtering {
		return m, m.updateFilter(msg)
	}
	return m, nil
}

func (m *model) updateList(key tea.KeyMsg) tea.Cmd {
	switch key.String() {
	case "q", "esc":
		return tea.Quit
	case "up", "down", "j", "k", "home", "end", "g", "G", "pgup", "pgdown", "ctrl+u", "ctrl+d":
		m.navigate(key.String())
	case "/", "tab", "shift+tab":
		m.previousFilter = m.filter.Value()
		m.filtering = true
		return m.filter.Focus()
	case "?":
		m.help = true
		m.helpScroll = 0
	case "r":
		m.problem = ""
		m.notice = ""
		return m.refresh("")
	case "enter":
		if item, ok := m.selected(); ok {
			return m.selectWorktree(item)
		}
	case "n", "d", "m", "l", "p":
		if m.loading {
			m.notice = "Loading worktrees · navigation available"
			return nil
		}
		m.problem, m.notice = "", ""
		switch key.String() {
		case "n":
			return m.openCreate()
		case "p":
			return m.openPrune()
		}
		item, ok := m.selected()
		if !ok {
			m.problem = "No worktree selected · clear filter"
			return nil
		}
		switch key.String() {
		case "d":
			return m.openRemoval(item)
		case "m":
			return m.openMove(item)
		case "l":
			return m.openLock(item)
		}
	}
	return nil
}

func (m *model) updateFilter(msg tea.Msg) tea.Cmd {
	path := m.selectedPath()
	before := m.filter.Value()
	input, cmd := m.filter.Update(msg)
	if !printableInput(input.Value()) {
		input.SetValue(before)
		m.filter = input
		m.problem = "Filter requires printable characters"
		return cmd
	}
	m.filter = input
	m.rebuildVisible(path)
	return cmd
}

func (m *model) rebuildVisible(preferred string) {
	query := strings.ToLower(m.filter.Value())
	m.visible = m.visible[:0]
	for i, item := range m.items {
		if query == "" || strings.Contains(strings.ToLower(item.Branch+" "+item.Path), query) {
			m.visible = append(m.visible, i)
		}
	}
	m.index = min(max(0, m.index), max(0, len(m.visible)-1))
	for i, index := range m.visible {
		if m.items[index].Path == preferred {
			m.index = i
			break
		}
	}
}

func (m *model) selected() (worktree.Worktree, bool) {
	if len(m.visible) == 0 || m.index < 0 || m.index >= len(m.visible) {
		return worktree.Worktree{}, false
	}
	return m.items[m.visible[m.index]], true
}

func (m *model) selectedPath() string {
	item, ok := m.selected()
	if !ok {
		return ""
	}
	return item.Path
}

func (m *model) navigate(key string) {
	step := max(1, m.tableCapacity()-1)
	switch key {
	case "up", "k":
		m.index--
	case "down", "j":
		m.index++
	case "pgup", "ctrl+u":
		m.index -= step
	case "pgdown", "ctrl+d":
		m.index += step
	case "home", "g":
		m.index = 0
	case "end", "G":
		m.index = len(m.visible) - 1
	}
	m.index = min(max(0, m.index), max(0, len(m.visible)-1))
	// Bring the newly selected checkout to the front of the inspection queue.
	// The running inspections stay independent of keyboard navigation.
	path := m.selectedPath()
	for i, pending := range m.pending {
		if pending == path {
			copy(m.pending[1:i+1], m.pending[:i])
			m.pending[0] = path
			break
		}
	}
}

func (m *model) selectWorktree(item worktree.Worktree) tea.Cmd {
	if err := selectionError(item); err != nil {
		m.setError(err)
		return nil
	}
	m.busy = "Checking worktree..."
	ctx, service, path := m.ctx, m.service, item.Path
	return func() tea.Msg {
		item, err := service.Resolve(ctx, path)
		if err != nil {
			return selectedMsg{err: err}
		}
		if err := selectionError(item); err != nil {
			return selectedMsg{err: err}
		}
		info, err := os.Stat(item.Path)
		if err != nil {
			return selectedMsg{err: fmt.Errorf("worktree is unavailable: %w", err)}
		}
		if !info.IsDir() {
			return selectedMsg{err: errors.New("selected worktree path is not a directory")}
		}
		return selectedMsg{path: item.Path}
	}
}

func selectionError(item worktree.Worktree) error {
	if item.Bare {
		return errors.New("bare repository · n: add checkout")
	}
	if item.Missing {
		return errors.New("checkout missing · restore it or p: prune preview")
	}
	return nil
}

func protectedReason(item worktree.Worktree) string {
	switch {
	case item.Main:
		return "Main worktree · move/remove blocked"
	case item.Current:
		return "Current worktree · switch elsewhere to move/remove"
	case item.Locked:
		return "Locked worktree · l: unlock before move/remove"
	case item.Bare:
		return "Bare repository · move/remove blocked"
	}
	return ""
}

func (m *model) setError(err error) {
	m.notice = ""
	if m.dialog != nil {
		m.dialog.err = err.Error()
		if len(m.dialog.inputs) == 0 || m.dialog.kind == forceDialog {
			m.focusControl(cancelControl)
		}
		m.dialog.followFocus = true
	} else {
		m.problem = err.Error()
	}
}

func (m *model) mutate(label string, operation func() mutationMsg) tea.Cmd {
	m.busy = label
	m.problem, m.notice = "", ""
	if m.dialog != nil {
		m.dialog.err = ""
	}
	return func() tea.Msg { return operation() }
}
