package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/liammackie/git-worktree/internal/worktree"
)

type dialogKind uint8

const (
	createDialog dialogKind = iota
	removeDialog
	forceDialog
	moveDialog
	lockDialog
	unlockDialog
	pruneDialog
	existingDialog
)

type createMode uint8

const (
	newBranchMode createMode = iota
	existingBranchMode
	detachedMode
)

type dialog struct {
	id           int
	kind         dialogKind
	parent       *dialog
	ctx          context.Context
	cancel       context.CancelFunc
	target       worktree.Worktree
	status       worktree.Status
	inputs       []textinput.Model
	focus        int
	mode         createMode
	choice       bool
	ready        bool
	checking     bool
	checkVersion int
	err          string
	preview      string
	scroll       int
	followFocus  bool

	refs        []worktree.Ref
	refsLoading bool
	refsError   string
	refIndex    int

	destination        string
	destinationError   string
	destinationLoading bool
	destinationVersion int
	cancelPreview      context.CancelFunc
}

type refsMsg struct {
	id   int
	refs []worktree.Ref
	err  error
}

type destinationRequestMsg struct {
	id, version int
}

type destinationMsg struct {
	id, version int
	path        string
	err         error
}

type removalMsg struct {
	id, version int
	target      worktree.Worktree
	status      worktree.Status
	err         error
}

type pruneMsg struct {
	id, version int
	output      string
	err         error
}

func printableInput(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsFunc(value, func(r rune) bool { return !unicode.IsPrint(r) })
}

func (m *model) newInput(placeholder string) textinput.Model {
	input := textinput.New()
	input.Placeholder = placeholder
	input.Prompt = "> "
	input.PromptStyle = m.styles.accent
	input.TextStyle = m.styles.normal
	input.PlaceholderStyle = m.styles.muted
	input.CompletionStyle = m.styles.muted
	input.Cursor.Style = m.styles.accent
	input.Cursor.TextStyle = m.styles.normal
	input.Width = max(1, m.width-3)
	return input
}

func (m *model) resizeInputs() {
	m.filter.Width = max(1, m.width-3)
	for d := m.dialog; d != nil; d = d.parent {
		for i := range d.inputs {
			d.inputs[i].Width = max(1, m.width-3)
		}
	}
}

func (m *model) findDialog(id int) *dialog {
	for d := m.dialog; d != nil; d = d.parent {
		if d.id == id {
			return d
		}
	}
	return nil
}

func (m *model) setDialog(d *dialog) {
	if m.dialog != nil && d.parent != m.dialog {
		m.closeDialog()
	}
	if d.parent != nil {
		for i := range d.parent.inputs {
			d.parent.inputs[i].Blur()
		}
	}
	m.dialogID++
	d.id = m.dialogID
	d.ctx, d.cancel = context.WithCancel(m.ctx)
	d.refIndex = -1
	m.dialog = d
	m.resizeInputs()
}

func (m *model) closeDialog() {
	for m.dialog != nil {
		d := m.dialog
		if d.cancelPreview != nil {
			d.cancelPreview()
		}
		if d.cancel != nil {
			d.cancel()
		}
		m.dialog = d.parent
	}
}

func (m *model) dismissDialog() tea.Cmd {
	d := m.dialog
	if d == nil {
		return nil
	}
	if d.cancelPreview != nil {
		d.cancelPreview()
	}
	if d.cancel != nil {
		d.cancel()
	}
	m.dialog = d.parent
	if m.dialog != nil {
		return m.focusInput(m.dialog.focus)
	}
	return nil
}

func (m *model) focusInput(index int) tea.Cmd {
	d := m.dialog
	if d == nil || len(d.inputs) == 0 {
		return nil
	}
	d.focus = (index + len(d.inputs) + 2) % (len(d.inputs) + 2)
	d.followFocus = true
	d.refIndex = -1
	for i := range d.inputs {
		d.inputs[i].Blur()
	}
	if d.focus < len(d.inputs) {
		return d.inputs[d.focus].Focus()
	}
	return nil
}

func (m *model) openCreate() tea.Cmd {
	d := &dialog{kind: createDialog, mode: newBranchMode, refsLoading: true, followFocus: true}
	m.setDialog(d)
	m.createInputs(newBranchMode, "")
	ctx, service, id := d.ctx, m.service, d.id
	return tea.Batch(m.focusInput(0), func() tea.Msg {
		refs, err := service.Refs(ctx)
		return refsMsg{id: id, refs: refs, err: err}
	})
}

func (m *model) createInputs(mode createMode, path string) {
	d := m.dialog
	d.mode = mode
	if mode == newBranchMode {
		d.inputs = []textinput.Model{m.newInput("feature/name"), m.newInput("HEAD"), m.newInput("blank uses the generated destination")}
		d.inputs[1].SetValue("HEAD")
	} else {
		d.inputs = []textinput.Model{m.newInput("type a ref, or use up/down to choose"), m.newInput("blank uses the generated destination")}
		if mode == detachedMode {
			d.inputs[0].SetValue("HEAD")
		}
	}
	d.inputs[len(d.inputs)-1].SetValue(path)
	d.err = ""
	d.scroll = 0
}

func (m *model) switchCreateMode(mode createMode) tea.Cmd {
	d := m.dialog
	if d.mode == mode {
		return nil
	}
	path := d.inputs[len(d.inputs)-1].Value()
	m.createInputs(mode, path)
	return tea.Batch(m.focusInput(0), m.previewDestination(false))
}

func (d *dialog) referenceField() int {
	if d.kind != createDialog {
		return -1
	}
	if d.mode == newBranchMode {
		return 1
	}
	return 0
}

func (d *dialog) matchingRefs() []worktree.Ref {
	index := d.referenceField()
	if index < 0 {
		return nil
	}
	query := strings.ToLower(d.inputs[index].Value())
	// An already-selected ref is a starting point, not a filter that hides all
	// the alternatives. A partial name narrows the list as the user types.
	if query == "head" && d.mode != existingBranchMode {
		query = ""
	}
	for _, ref := range d.refs {
		if (d.mode != existingBranchMode || !ref.Remote) && strings.EqualFold(ref.Name, query) {
			query = ""
			break
		}
	}
	refs := make([]worktree.Ref, 0, len(d.refs)+1)
	if d.mode != existingBranchMode && (query == "" || strings.Contains("head", query)) {
		refs = append(refs, worktree.Ref{Name: "HEAD"})
	}
	for _, ref := range d.refs {
		if d.mode == existingBranchMode && ref.Remote {
			continue
		}
		if query == "" || strings.Contains(strings.ToLower(ref.Name), query) {
			refs = append(refs, ref)
		}
	}
	return refs
}

func (m *model) acceptRef() tea.Cmd {
	d := m.dialog
	if d.focus != d.referenceField() || d.refIndex < 0 {
		return nil
	}
	refs := d.matchingRefs()
	if d.refIndex >= len(refs) {
		return nil
	}
	value := refs[d.refIndex].Name
	if !printableInput(value) {
		d.err = "This ref contains non-printing characters. Use the CLI to name it exactly."
		return nil
	}
	d.inputs[d.focus].SetValue(value)
	d.inputs[d.focus].CursorEnd()
	d.refIndex = -1
	d.err = ""
	if d.mode != newBranchMode {
		return m.previewDestination(false)
	}
	return nil
}

func (d *dialog) destinationArgs() (ref, path string, detached bool) {
	if d.kind == moveDialog {
		ref = d.target.Branch
		if ref == "" {
			ref = "HEAD"
		}
		return ref, d.inputs[0].Value(), d.target.Detached
	}
	ref = d.inputs[0].Value()
	if d.mode == detachedMode && ref == "" {
		ref = "HEAD"
	}
	return ref, d.inputs[len(d.inputs)-1].Value(), d.mode == detachedMode
}

func (m *model) previewDestination(debounce bool) tea.Cmd {
	d := m.dialog
	if d == nil || (d.kind != createDialog && d.kind != moveDialog) {
		return nil
	}
	if d.cancelPreview != nil {
		d.cancelPreview()
		d.cancelPreview = nil
	}
	d.destinationVersion++
	d.destination, d.destinationError = "", ""
	d.destinationLoading = false
	ref, path, _ := d.destinationArgs()
	if ref == "" || (d.kind == moveDialog && path == "") {
		return nil
	}
	d.destinationLoading = true
	id, version := d.id, d.destinationVersion
	if debounce {
		return tea.Tick(150*time.Millisecond, func(time.Time) tea.Msg {
			return destinationRequestMsg{id: id, version: version}
		})
	}
	return m.loadDestination(id, version)
}

func (m *model) loadDestination(id, version int) tea.Cmd {
	d := m.findDialog(id)
	if d == nil || d.destinationVersion != version || (d.kind != createDialog && d.kind != moveDialog) {
		return nil
	}
	ref, path, detached := d.destinationArgs()
	ctx, cancel := context.WithCancel(d.ctx)
	d.cancelPreview = cancel
	service := m.service
	return func() tea.Msg {
		defer cancel()
		destination, err := service.Destination(ctx, ref, path, detached)
		return destinationMsg{id: id, version: version, path: destination, err: err}
	}
}

func existingCheckout(items []worktree.Worktree, branch string) (worktree.Worktree, bool) {
	branch = strings.TrimPrefix(branch, "refs/heads/")
	if branch == "" {
		return worktree.Worktree{}, false
	}
	for _, item := range items {
		if !item.Bare && !item.Detached && strings.TrimPrefix(item.Branch, "refs/heads/") == branch {
			return item, true
		}
	}
	return worktree.Worktree{}, false
}

func (m *model) submitCreate() tea.Cmd {
	d := m.dialog
	ref, _, detached := d.destinationArgs()
	if ref == "" {
		d.err = "Enter a branch name first."
		return nil
	}
	if !detached {
		if item, ok := existingCheckout(m.items, ref); ok {
			m.setDialog(&dialog{kind: existingDialog, target: item, parent: d, ready: selectionError(item) == nil})
			return nil
		}
	}
	if !m.destinationReady() {
		return nil
	}
	ctx, service, mode, destination := m.ctx, m.service, d.mode, d.destination
	from := "HEAD"
	if mode == newBranchMode && d.inputs[1].Value() != "" {
		from = d.inputs[1].Value()
	}
	return m.mutate("Creating worktree...", func() mutationMsg {
		if !detached {
			items, err := service.Inventory(ctx)
			if err != nil {
				return mutationMsg{err: err}
			}
			if item, ok := existingCheckout(items, ref); ok {
				return mutationMsg{existing: &item}
			}
		}
		var path string
		var err error
		if mode == newBranchMode {
			path, err = service.Create(ctx, ref, from, destination)
		} else {
			path, err = service.Add(ctx, ref, destination, detached)
		}
		if err != nil {
			// Another process may have checked the branch out after our preview.
			if !detached && ctx.Err() == nil {
				if items, listErr := service.Inventory(ctx); listErr == nil {
					if item, ok := existingCheckout(items, ref); ok {
						return mutationMsg{existing: &item}
					}
				}
			}
			return mutationMsg{err: err}
		}
		return mutationMsg{path: path, notice: "Created worktree. Press enter to select it."}
	})
}

func (m *model) destinationReady() bool {
	d := m.dialog
	switch {
	case d.destinationLoading:
		return false
	case d.destinationError != "":
		d.err = d.destinationError
	case d.destination == "":
		d.err = "Enter a destination, or a branch/ref to generate one."
	default:
		return true
	}
	return false
}

func (m *model) openRemoval(item worktree.Worktree) tea.Cmd {
	m.setDialog(&dialog{kind: removeDialog, target: item, checking: true})
	return m.checkRemoval()
}

func (m *model) checkRemoval() tea.Cmd {
	d := m.dialog
	d.checkVersion++
	d.checking, d.ready, d.choice = true, false, false
	ctx, service, id, version, path := d.ctx, m.service, d.id, d.checkVersion, d.target.Path
	return func() tea.Msg {
		item, err := service.Resolve(ctx, path)
		if err != nil {
			return removalMsg{id: id, version: version, err: err}
		}
		status := worktree.Status{}
		if !item.Bare && !item.Missing {
			status = service.Inspect(ctx, item.Path)
		}
		return removalMsg{id: id, version: version, target: item, status: status}
	}
}

func (m *model) receiveRemoval(msg removalMsg) tea.Cmd {
	d := m.findDialog(msg.id)
	if d == nil || d.checkVersion != msg.version {
		return nil
	}
	d.checking, d.ready, d.choice = false, false, false
	if msg.err != nil {
		d.err = msg.err.Error()
		d.status = worktree.Status{Error: msg.err.Error()}
		return nil
	}
	d.target, d.status = msg.target, msg.status
	m.statuses[msg.target.Path] = msg.status
	switch {
	case protectedReason(msg.target) != "":
		d.err = protectedReason(msg.target)
	case msg.target.Missing:
		d.err = "The checkout is missing. Use p to preview pruning its registration instead."
	case msg.status.Error != "":
		d.err = "Local status is unknown; removal is blocked, including force removal. " + msg.status.Error
	default:
		d.ready = true
	}
	return nil
}

func (m *model) openForce() tea.Cmd {
	d := m.dialog
	d.kind = forceDialog
	d.choice = false
	d.inputs = []textinput.Model{m.newInput("type REMOVE exactly")}
	d.err = ""
	d.scroll = 0
	return m.focusInput(0)
}

func (m *model) submitRemoval(force bool) tea.Cmd {
	d := m.dialog
	if !d.ready || d.checking || protectedReason(d.target) != "" || d.status.Error != "" {
		d.err = "Removal is not available. Refresh the local status before continuing."
		return nil
	}
	if force && d.inputs[0].Value() != "REMOVE" {
		d.err = "Nothing was removed. Type REMOVE exactly to authorize discarding local files."
		return nil
	}
	ctx, service, path := m.ctx, m.service, d.target.Path
	return m.mutate("Removing worktree...", func() mutationMsg {
		err := service.Remove(ctx, path, force)
		return mutationMsg{notice: "Removed worktree; its branch was retained.", err: err}
	})
}

func (m *model) openMove(item worktree.Worktree) tea.Cmd {
	if reason := protectedReason(item); reason != "" {
		m.setError(errors.New(reason))
		return nil
	}
	if item.Missing {
		m.setError(errors.New("restore the missing checkout before moving it"))
		return nil
	}
	m.setDialog(&dialog{kind: moveDialog, target: item, inputs: []textinput.Model{m.newInput("new absolute or relative directory")}})
	return m.focusInput(0)
}

func (m *model) submitMove() tea.Cmd {
	d := m.dialog
	if d.inputs[0].Value() == "" {
		d.err = "Enter the new directory."
		return nil
	}
	if !m.destinationReady() {
		return nil
	}
	ctx, service, source, destination := m.ctx, m.service, d.target.Path, d.destination
	return m.mutate("Moving worktree...", func() mutationMsg {
		path, err := service.Move(ctx, source, destination)
		return mutationMsg{path: path, notice: "Moved worktree. Press enter to select its new location.", err: err}
	})
}

func (m *model) openLock(item worktree.Worktree) tea.Cmd {
	if item.Main || item.Bare {
		m.setError(errors.New("only linked worktrees can be locked or unlocked"))
		return nil
	}
	if item.Locked {
		m.setDialog(&dialog{kind: unlockDialog, target: item, ready: true})
		return nil
	}
	m.setDialog(&dialog{kind: lockDialog, target: item, inputs: []textinput.Model{m.newInput("optional lock reason")}})
	return m.focusInput(0)
}

func (m *model) submitLock(unlock bool) tea.Cmd {
	d := m.dialog
	ctx, service, path := m.ctx, m.service, d.target.Path
	reason := ""
	if !unlock {
		reason = d.inputs[0].Value()
	}
	label := "Locking worktree..."
	if unlock {
		label = "Unlocking worktree..."
	}
	return m.mutate(label, func() mutationMsg {
		if unlock {
			return mutationMsg{notice: "Unlocked worktree.", err: service.Unlock(ctx, path)}
		}
		return mutationMsg{notice: "Locked worktree.", err: service.Lock(ctx, path, reason)}
	})
}

func (m *model) openPrune() tea.Cmd {
	m.setDialog(&dialog{kind: pruneDialog, checking: true})
	return m.checkPrune()
}

func (m *model) checkPrune() tea.Cmd {
	d := m.dialog
	d.checkVersion++
	d.checking, d.ready, d.choice = true, false, false
	ctx, service, id, version := d.ctx, m.service, d.id, d.checkVersion
	return func() tea.Msg {
		output, err := service.Prune(ctx, false)
		return pruneMsg{id: id, version: version, output: output, err: err}
	}
}

func (m *model) submitPrune() tea.Cmd {
	d := m.dialog
	if !d.ready || d.checking {
		return nil
	}
	ctx, service := m.ctx, m.service
	return m.mutate("Pruning stale registrations...", func() mutationMsg {
		_, err := service.Prune(ctx, true)
		return mutationMsg{notice: "Pruned stale worktree registrations.", err: err}
	})
}

func (m *model) activateConfirmation() tea.Cmd {
	d := m.dialog
	if !d.choice {
		return m.dismissDialog()
	}
	if !d.ready || d.checking {
		return nil
	}
	switch d.kind {
	case removeDialog:
		if d.status.Dirty() {
			return m.openForce()
		}
		return m.submitRemoval(false)
	case unlockDialog:
		return m.submitLock(true)
	case pruneDialog:
		return m.submitPrune()
	case existingDialog:
		return m.selectWorktree(d.target)
	}
	return nil
}

func (m *model) submitForm() tea.Cmd {
	d := m.dialog
	d.followFocus = true
	switch d.kind {
	case createDialog:
		return m.submitCreate()
	case forceDialog:
		return m.submitRemoval(true)
	case moveDialog:
		return m.submitMove()
	case lockDialog:
		return m.submitLock(false)
	}
	return nil
}

func (m *model) updateDialog(key tea.KeyMsg) tea.Cmd {
	d := m.dialog
	switch key.String() {
	case "esc":
		return m.dismissDialog()
	case "pgup", "pgdown":
		lines, focus := m.dialogBody()
		capacity := m.dialogCapacity()
		offset := m.dialogOffset(lines, focus, capacity)
		step := max(1, capacity-1)
		if key.String() == "pgup" {
			step = -step
		}
		d.scroll = min(max(0, offset+step), max(0, len(lines)-capacity))
		d.followFocus = false
		return nil
	case "alt+1", "alt+2", "alt+3", "ctrl+left", "ctrl+right":
		if d.kind == createDialog {
			mode := d.mode
			switch key.String() {
			case "alt+1":
				mode = newBranchMode
			case "alt+2":
				mode = existingBranchMode
			case "alt+3":
				mode = detachedMode
			case "ctrl+left":
				mode = (mode + 2) % 3
			case "ctrl+right":
				mode = (mode + 1) % 3
			}
			return m.switchCreateMode(mode)
		}
	case "ctrl+s":
		if len(d.inputs) > 0 {
			return m.submitForm()
		}
	case "tab", "shift+tab":
		if len(d.inputs) == 0 {
			if d.ready && !d.checking {
				d.choice = !d.choice
			}
			return nil
		}
		cmd := m.acceptRef()
		step := 1
		if key.String() == "shift+tab" {
			step = -1
		}
		return tea.Batch(cmd, m.focusInput(d.focus+step))
	case "enter":
		if len(d.inputs) == 0 {
			return m.activateConfirmation()
		}
		if d.focus < len(d.inputs) {
			return tea.Batch(m.acceptRef(), m.focusInput(d.focus+1))
		}
		if d.focus == len(d.inputs) {
			return m.submitForm()
		}
		return m.dismissDialog()
	}
	if len(d.inputs) == 0 {
		switch key.String() {
		case "q":
			return m.dismissDialog()
		case "left", "h":
			d.choice = false
		case "right", "l":
			if d.ready && !d.checking {
				d.choice = true
			}
		case "r":
			if !d.checking {
				d.err = ""
				switch d.kind {
				case removeDialog:
					return m.checkRemoval()
				case pruneDialog:
					return m.checkPrune()
				}
			}
		}
		return nil
	}
	if d.focus == d.referenceField() && (key.String() == "up" || key.String() == "down") {
		refs := d.matchingRefs()
		if len(refs) > 0 {
			if key.String() == "down" {
				d.refIndex = (d.refIndex + 1) % len(refs)
			} else if d.refIndex <= 0 {
				d.refIndex = len(refs) - 1
			} else {
				d.refIndex--
			}
			d.followFocus = true
		}
		return nil
	}
	return m.updateDialogInput(key)
}

func (m *model) updateDialogInput(msg tea.Msg) tea.Cmd {
	d := m.dialog
	if d == nil || d.focus >= len(d.inputs) || d.focus < 0 {
		return nil
	}
	index := d.focus
	before := d.inputs[index].Value()
	input, cmd := d.inputs[index].Update(msg)
	if !printableInput(input.Value()) {
		input.SetValue(before)
		d.inputs[index] = input
		d.err = "Non-printing characters cannot be edited here. Use the CLI for unusual names or paths."
		return cmd
	}
	d.inputs[index] = input
	if before == input.Value() {
		return cmd
	}
	d.err = ""
	d.refIndex = -1
	d.followFocus = true
	if d.kind == moveDialog || (d.kind == createDialog && (index == 0 || index == len(d.inputs)-1)) {
		return tea.Batch(cmd, m.previewDestination(true))
	}
	return cmd
}

func localSummary(status worktree.Status) string {
	return fmt.Sprintf("%d staged, %d unstaged, %d untracked, %d ignored", status.Staged, status.Unstaged, status.Untracked, status.Ignored)
}
