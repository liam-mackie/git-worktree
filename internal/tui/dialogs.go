package tui

import (
	"context"
	"errors"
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
	branchMode createMode = iota
	detachedMode
)

// Inputs use their slice index; other controls have stable IDs so hiding an
// optional input never changes which button or choice owns focus.
const (
	modeControl = -4 + iota
	overrideControl
	cancelControl
	actionControl
)

type dialog struct {
	id              int
	kind            dialogKind
	parent          *dialog
	ctx             context.Context
	cancel          context.CancelFunc
	target          worktree.Worktree
	status          worktree.Status
	inputs          []textinput.Model
	focus           int
	mode            createMode
	ready           bool
	checking        bool
	checkVersion    int
	err             string
	pruneEntries    []worktree.PruneEntry
	scroll          int
	followFocus     bool
	optionsExpanded bool

	refs           []worktree.Ref
	refsLoading    bool
	refsError      string
	refIndex       int
	selectedRemote string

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
	entries     []worktree.PruneEntry
	err         error
}

func printableInput(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsFunc(value, func(r rune) bool { return !unicode.IsPrint(r) })
}

func (m *model) newInput(placeholder string) textinput.Model {
	input := textinput.New()
	input.Placeholder = placeholder
	input.Prompt = ""
	input.PromptStyle = m.styles.normal
	input.TextStyle = m.styles.normal
	input.PlaceholderStyle = m.styles.muted
	input.CompletionStyle = m.styles.muted
	input.Cursor.Style = m.styles.selected
	input.Cursor.TextStyle = m.styles.normal
	input.Width = max(1, m.formValueWidth()-6)
	return input
}

func (m *model) resizeInputs() {
	m.filter.Width = max(1, m.formValueWidth()-6)
	for d := m.dialog; d != nil; d = d.parent {
		for i := range d.inputs {
			d.inputs[i].Width = max(1, m.formValueWidth()-6)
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
	if len(d.inputs) == 0 {
		d.focus = cancelControl
	}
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
		return m.focusControl(m.dialog.focus)
	}
	return nil
}

func (m *model) baseBranchVisible() bool {
	d := m.dialog
	if d == nil || d.kind != createDialog || d.mode != branchMode || len(d.inputs) < 2 {
		return false
	}
	name := d.inputs[0].Value()
	if _, remote := d.remoteBranch(); remote || hasLocalBranch(d.refs, name) {
		return false
	}
	_, checkedOut := existingCheckout(m.items, name)
	return !checkedOut
}

func (m *model) inputVisible(index int) bool {
	d := m.dialog
	if index < 0 || d == nil || index >= len(d.inputs) {
		return false
	}
	if d.kind != createDialog || index == 0 {
		return true
	}
	if d.mode == branchMode && index == 1 {
		return m.baseBranchVisible()
	}
	return d.optionsExpanded
}

func (m *model) focusControl(control int) tea.Cmd {
	d := m.dialog
	if d == nil {
		return nil
	}
	d.focus = control
	d.followFocus = true
	d.refIndex = -1
	for i := range d.inputs {
		d.inputs[i].Blur()
	}
	if m.inputVisible(control) {
		return d.inputs[control].Focus()
	}
	return nil
}

func (m *model) moveFocus(step int) tea.Cmd {
	d := m.dialog
	// At most three inputs, two choices and two buttons. Keep traversal local
	// instead of retaining a second, potentially stale focus-order model.
	var storage [7]int
	controls := storage[:0]
	if d.kind == createDialog {
		controls = append(controls, modeControl)
	}
	for i := range d.inputs {
		if d.kind == createDialog && i == len(d.inputs)-1 {
			controls = append(controls, overrideControl)
		}
		if m.inputVisible(i) {
			controls = append(controls, i)
		}
	}
	controls = append(controls, cancelControl, actionControl)
	for i, control := range controls {
		if control == m.dialog.focus {
			return m.focusControl(controls[(i+step+len(controls))%len(controls)])
		}
	}
	return m.focusControl(controls[0])
}

func (m *model) openCreate() tea.Cmd {
	d := &dialog{kind: createDialog, mode: branchMode, refsLoading: true, followFocus: true}
	m.setDialog(d)
	m.createInputs(branchMode, "")
	ctx, service, id := d.ctx, m.service, d.id
	return tea.Batch(m.focusControl(modeControl), func() tea.Msg {
		refs, err := service.Refs(ctx)
		return refsMsg{id: id, refs: refs, err: err}
	})
}

func (m *model) createInputs(mode createMode, path string) {
	d := m.dialog
	d.mode = mode
	d.selectedRemote = ""
	if mode == branchMode {
		d.inputs = []textinput.Model{m.newInput("Branch name"), m.newInput("HEAD"), m.newInput("Automatic")}
		d.inputs[1].SetValue("HEAD")
	} else {
		d.inputs = []textinput.Model{m.newInput("Ref or commit"), m.newInput("Automatic")}
		d.inputs[0].SetValue("HEAD")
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
	return tea.Batch(m.focusControl(modeControl), m.previewDestination(false))
}

func (d *dialog) referenceField() int {
	if d.kind != createDialog || d.focus < 0 || d.focus >= len(d.inputs) {
		return -1
	}
	if d.mode == branchMode && d.focus == 1 {
		return 1
	}
	if d.focus == 0 {
		return 0
	}
	return -1
}

func (d *dialog) matchingRefs() []worktree.Ref {
	index := d.referenceField()
	if index < 0 {
		return nil
	}
	query := strings.ToLower(d.inputs[index].Value())
	query = strings.TrimPrefix(strings.TrimPrefix(query, "refs/remotes/"), "refs/heads/")
	branchesOnly := d.mode == branchMode && index == 0
	// An already-selected ref is a starting point, not a filter that hides all
	// the alternatives. A partial name narrows the list as the user types.
	if query == "head" && !branchesOnly {
		query = ""
	}
	for _, ref := range d.refs {
		if strings.EqualFold(ref.Name, query) {
			query = ""
			break
		}
	}
	refs := make([]worktree.Ref, 0, len(d.refs)+1)
	if !branchesOnly && (query == "" || strings.Contains("head", query)) {
		refs = append(refs, worktree.Ref{Name: "HEAD"})
	}
	for _, ref := range d.refs {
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
	selected := refs[d.refIndex]
	value := selected.Name
	if !printableInput(value) {
		d.err = "Non-printing ref; use the CLI"
		return nil
	}
	if d.focus == 0 && d.mode == branchMode {
		d.selectedRemote = ""
		if selected.Remote {
			d.selectedRemote = value
		} else if strings.HasPrefix(value, "refs/") {
			value = "refs/heads/" + value
		}
	} else if selected.Remote {
		value = "refs/remotes/" + value
	}
	d.inputs[d.focus].SetValue(value)
	d.inputs[d.focus].CursorEnd()
	d.refIndex = -1
	d.err = ""
	if d.focus == 0 {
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
	if remote, ok := d.remoteBranch(); ok {
		ref = remote.LocalName
	}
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

func hasLocalBranch(refs []worktree.Ref, name string) bool {
	name = strings.TrimPrefix(name, "refs/heads/")
	for _, ref := range refs {
		if !ref.Remote && ref.Name == name {
			return true
		}
	}
	return false
}

func (d *dialog) remoteBranch() (worktree.Ref, bool) {
	if d.kind != createDialog || d.mode != branchMode || len(d.inputs) == 0 {
		return worktree.Ref{}, false
	}
	input := d.inputs[0].Value()
	explicit := strings.HasPrefix(input, "refs/remotes/") || (input != "" && d.selectedRemote == input)
	if !explicit && hasLocalBranch(d.refs, input) {
		return worktree.Ref{}, false
	}
	name := strings.TrimPrefix(input, "refs/remotes/")
	for _, ref := range d.refs {
		if ref.Remote && ref.Name == name {
			return ref, true
		}
	}
	return worktree.Ref{Name: name, Remote: true}, explicit
}

func (m *model) submitCreate() tea.Cmd {
	d := m.dialog
	if d.mode == branchMode {
		if d.refsLoading {
			return nil
		}
		if d.refsError != "" {
			d.err = d.refsError
			return nil
		}
	}
	remote, track := d.remoteBranch()
	if track {
		if remote.LocalName == "" {
			d.err = "Remote ref unavailable or not configured; fetch with Git or use Base"
			return nil
		}
		if hasLocalBranch(d.refs, remote.LocalName) {
			d.err = "Local branch already exists: " + remote.LocalName + "; select it or use a new name with Base"
			return nil
		}
	}
	ref, _, detached := d.destinationArgs()
	if ref == "" {
		d.err = "Branch or ref required"
		return nil
	}
	if !detached && !track {
		if item, ok := existingCheckout(m.items, ref); ok {
			m.setDialog(&dialog{kind: existingDialog, target: item, parent: d, ready: selectionError(item) == nil})
			return nil
		}
	}
	if !m.destinationReady() {
		return nil
	}
	ctx, service, destination := m.ctx, m.service, d.destination
	from := "HEAD"
	if !detached && d.inputs[1].Value() != "" {
		from = d.inputs[1].Value()
	}
	return m.mutate("Creating worktree...", func() mutationMsg {
		if !detached && !track {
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
		if detached {
			path, err = service.Add(ctx, ref, destination, true)
		} else if track {
			path, err = service.Track(ctx, remote.Name, destination)
		} else {
			refs, refsErr := service.Refs(ctx)
			if refsErr != nil {
				return mutationMsg{err: refsErr}
			}
			if hasLocalBranch(refs, ref) {
				path, err = service.Add(ctx, ref, destination, false)
			} else {
				path, err = service.Create(ctx, ref, from, destination)
			}
		}
		if err != nil {
			// Another process may have checked the branch out after our preview.
			if !detached && !track && ctx.Err() == nil {
				if items, listErr := service.Inventory(ctx); listErr == nil {
					if item, ok := existingCheckout(items, ref); ok {
						return mutationMsg{existing: &item}
					}
				}
			}
			return mutationMsg{err: err}
		}
		return mutationMsg{path: path, notice: "Worktree created · enter: select"}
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
		d.err = "Destination or branch/ref required"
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
	d.checking, d.ready = true, false
	m.focusControl(cancelControl)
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
	d.checking, d.ready = false, false
	d.focus = cancelControl
	d.err = ""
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
		d.err = "Checkout missing · p: prune preview"
	case msg.status.Error != "":
		d.err = "Removal blocked, including force: " + msg.status.Error
	default:
		d.ready = true
	}
	return nil
}

func (m *model) openForce() tea.Cmd {
	d := m.dialog
	d.kind = forceDialog
	d.inputs = []textinput.Model{m.newInput("type REMOVE exactly")}
	d.err = ""
	d.scroll = 0
	return m.focusControl(cancelControl)
}

func (m *model) submitRemoval(force bool) tea.Cmd {
	d := m.dialog
	if !d.ready || d.checking || protectedReason(d.target) != "" || d.status.Error != "" {
		d.err = "Removal unavailable · r: refresh status"
		return nil
	}
	if force && d.inputs[0].Value() != "REMOVE" {
		d.err = "Type REMOVE exactly to discard local files"
		return nil
	}
	ctx, service, path := m.ctx, m.service, d.target.Path
	return m.mutate("Removing worktree...", func() mutationMsg {
		err := service.Remove(ctx, path, force)
		return mutationMsg{notice: "Worktree removed · branch retained", err: err}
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
	m.setDialog(&dialog{kind: moveDialog, target: item, inputs: []textinput.Model{m.newInput("Destination directory")}})
	return m.focusControl(0)
}

func (m *model) submitMove() tea.Cmd {
	d := m.dialog
	if d.inputs[0].Value() == "" {
		d.err = "New directory required"
		return nil
	}
	if !m.destinationReady() {
		return nil
	}
	ctx, service, source, destination := m.ctx, m.service, d.target.Path, d.destination
	return m.mutate("Moving worktree...", func() mutationMsg {
		path, err := service.Move(ctx, source, destination)
		return mutationMsg{path: path, notice: "Worktree moved · enter: select", err: err}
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
	m.setDialog(&dialog{kind: lockDialog, target: item, inputs: []textinput.Model{m.newInput("Optional")}})
	return m.focusControl(0)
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
			return mutationMsg{notice: "Worktree unlocked", err: service.Unlock(ctx, path)}
		}
		return mutationMsg{notice: "Worktree locked", err: service.Lock(ctx, path, reason)}
	})
}

func (m *model) openPrune() tea.Cmd {
	m.setDialog(&dialog{kind: pruneDialog, checking: true})
	return m.checkPrune()
}

func (m *model) checkPrune() tea.Cmd {
	d := m.dialog
	d.checkVersion++
	d.checking, d.ready = true, false
	m.focusControl(cancelControl)
	d.err, d.pruneEntries = "", nil
	ctx, service, id, version := d.ctx, m.service, d.id, d.checkVersion
	return func() tea.Msg {
		entries, err := service.PrunePreview(ctx)
		return pruneMsg{id: id, version: version, entries: entries, err: err}
	}
}

func (m *model) submitPrune() tea.Cmd {
	d := m.dialog
	if !d.ready || d.checking || d.err != "" {
		return nil
	}
	for _, entry := range d.pruneEntries {
		if !entry.Prune {
			continue
		}
		d.ready = false
		m.focusControl(cancelControl)
		ctx, service := m.ctx, m.service
		return m.mutate("Pruning registrations...", func() mutationMsg {
			_, err := service.Prune(ctx, true)
			return mutationMsg{notice: "Stale registrations pruned", err: err}
		})
	}
	return nil
}

func (m *model) activatePrimary() tea.Cmd {
	d := m.dialog
	if len(d.inputs) > 0 {
		if d.kind == forceDialog && !m.actionEnabled() {
			return nil
		}
		return m.submitForm()
	}
	if !m.actionEnabled() {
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

func (m *model) actionEnabled() bool {
	d := m.dialog
	if m.busy != "" {
		return false
	}
	switch d.kind {
	case createDialog:
		if d.mode == branchMode {
			if d.refsLoading || d.refsError != "" || d.inputs[0].Value() == "" {
				return false
			}
			remote, track := d.remoteBranch()
			if track && (remote.LocalName == "" || hasLocalBranch(d.refs, remote.LocalName)) {
				return false
			}
			if _, checkedOut := existingCheckout(m.items, d.inputs[0].Value()); checkedOut && !track {
				return true
			}
		}
		return !d.destinationLoading && d.destinationError == "" && d.destination != ""
	case moveDialog:
		return d.inputs[0].Value() != "" && !d.destinationLoading && d.destinationError == "" && d.destination != ""
	case lockDialog:
		return true
	case removeDialog, forceDialog:
		return d.ready && !d.checking && d.status.Error == "" && protectedReason(d.target) == "" &&
			!d.target.Missing && (d.kind != forceDialog || d.inputs[0].Value() == "REMOVE")
	case pruneDialog:
		return d.ready && !d.checking && d.err == ""
	default:
		return d.ready && !d.checking
	}
}

func (m *model) toggleOverride() tea.Cmd {
	d := m.dialog
	d.optionsExpanded = !d.optionsExpanded
	if !d.optionsExpanded {
		d.inputs[len(d.inputs)-1].SetValue("")
	}
	return tea.Batch(m.focusControl(overrideControl), m.previewDestination(false))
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
	case "tab", "shift+tab":
		step := 1
		if key.String() == "shift+tab" {
			step = -1
		}
		return m.moveFocus(step)
	case "enter":
		switch d.focus {
		case cancelControl:
			return m.dismissDialog()
		case actionControl:
			if m.actionEnabled() {
				return m.activatePrimary()
			}
			return nil
		case modeControl:
			return m.switchCreateMode((d.mode + 1) % 2)
		case overrideControl:
			return m.toggleOverride()
		default:
			if d.focus == d.referenceField() && d.refIndex >= 0 {
				return m.acceptRef()
			}
			return m.activatePrimary()
		}
	}
	if d.focus == modeControl {
		switch key.String() {
		case "left", "up":
			return m.switchCreateMode(branchMode)
		case "right", "down":
			return m.switchCreateMode(detachedMode)
		case " ":
			return m.switchCreateMode((d.mode + 1) % 2)
		}
	}
	if d.focus == overrideControl {
		switch key.String() {
		case "left", "up":
			if d.optionsExpanded {
				return m.toggleOverride()
			}
		case "right", "down":
			if !d.optionsExpanded {
				return m.toggleOverride()
			}
		case " ":
			return m.toggleOverride()
		}
	}
	if key.String() == "r" && len(d.inputs) == 0 && !d.checking {
		d.err = ""
		switch d.kind {
		case removeDialog:
			return m.checkRemoval()
		case pruneDialog:
			return m.checkPrune()
		}
	}
	if d.focus >= 0 && d.focus == d.referenceField() && (key.String() == "up" || key.String() == "down") {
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
		d.err = "Non-printing input; use the CLI"
		return cmd
	}
	d.inputs[index] = input
	if index == 0 && before != input.Value() {
		d.selectedRemote = ""
	}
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
