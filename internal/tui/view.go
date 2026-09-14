package tui

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/liammackie/git-worktree/internal/worktree"
)

type styles struct {
	normal   lipgloss.Style
	title    lipgloss.Style
	accent   lipgloss.Style
	muted    lipgloss.Style
	selected lipgloss.Style
	danger   lipgloss.Style
	success  lipgloss.Style
}

func newStyles() styles {
	// Capability detection and all styling belong to stderr, never the captured
	// stdout channel that carries the selected, unescaped path.
	renderer := lipgloss.NewRenderer(os.Stderr)
	base := renderer.NewStyle()
	return styles{
		normal:   base,
		title:    base.Bold(true).Foreground(lipgloss.Color("75")),
		accent:   base.Foreground(lipgloss.Color("81")),
		muted:    base.Foreground(lipgloss.Color("245")),
		selected: base.Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("237")),
		danger:   base.Foreground(lipgloss.Color("203")),
		success:  base.Foreground(lipgloss.Color("114")),
	}
}

func safeText(value string) string {
	if !printableInput(value) {
		return strconv.Quote(value)
	}
	return value
}

func shortHead(head string) string {
	if len(head) > 8 {
		return head[:8]
	}
	return head
}

func branchLabel(item worktree.Worktree) string {
	switch {
	case item.Bare:
		return "(bare)"
	case item.Detached:
		return "(detached " + safeText(shortHead(item.Head)) + ")"
	case item.Branch == "":
		return "(unborn)"
	default:
		return safeText(item.Branch)
	}
}

func stateLabel(item worktree.Worktree, status worktree.Status, known bool) string {
	var parts []string
	if item.Main {
		parts = append(parts, "main")
	}
	if item.Current {
		parts = append(parts, "here")
	}
	if item.Locked {
		parts = append(parts, "locked")
	}
	if item.Prunable {
		parts = append(parts, "prunable")
	}
	switch {
	case item.Bare:
		parts = append(parts, "bare")
	case item.Missing:
		parts = append(parts, "missing")
	case !known:
		parts = append(parts, "checking")
	case status.Error != "":
		parts = append(parts, "status error")
	case status.Dirty():
		parts = append(parts, "dirty")
	default:
		parts = append(parts, "clean")
	}
	return strings.Join(parts, ",")
}

func (m *model) wrapped(text string, style lipgloss.Style) []string {
	lines := strings.Split(ansi.Wrap(text, max(1, m.width), "/"), "\n")
	for i := range lines {
		lines[i] = style.Render(lines[i])
	}
	return lines
}

func (m *model) fitView(lines []string) string {
	if len(lines) > max(1, m.height) {
		lines = lines[:max(1, m.height)]
	}
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], max(1, m.width), "…")
	}
	return strings.Join(lines, "\n")
}

func (m *model) View() string {
	if m.width < 32 || m.height < 10 {
		lines := m.wrapped("wt: resize the terminal to at least 32 columns and 10 rows. q/esc cancels; Ctrl+C interrupts.", m.styles.muted)
		return m.fitView(lines)
	}
	if m.help {
		return m.helpView()
	}
	if m.dialog != nil {
		return m.dialogView()
	}
	return m.listView()
}

func (m *model) listFooter() []string {
	if m.busy != "" {
		return []string{
			m.styles.muted.Render("Checking selection; Ctrl+C interrupts."),
			m.styles.muted.Render("Other actions resume after completion."),
		}
	}
	if m.width < 72 {
		return []string{
			m.styles.muted.Render("j/k move  / filter  enter select"),
			m.styles.muted.Render("n d m l p r   ? help   q/esc quit"),
		}
	}
	return []string{
		m.styles.muted.Render("j/k move  / filter  enter select  n new  d remove  m move"),
		m.styles.muted.Render("l lock/unlock  p prune  r refresh  ? help  q/esc quit"),
	}
}

func (m *model) feedbackLines() []string {
	text, style := m.notice, m.styles.success
	switch {
	case m.problem != "":
		text, style = m.problem, m.styles.danger
	case m.inventoryError != "":
		text, style = "Inventory: "+m.inventoryError+" (r to retry)", m.styles.danger
	case m.busy != "":
		text, style = m.busy, m.styles.accent
	}
	if text == "" {
		return []string{""}
	}
	lines := m.wrapped(safeText(text), style)
	limit := max(1, min(3, m.height/8))
	if len(lines) > limit {
		lines = lines[:limit]
		lines[limit-1] = ansi.Truncate(lines[limit-1], max(1, m.width-3), "") + "..."
	}
	return lines
}

func (m *model) detailCapacity() int {
	switch {
	case m.height >= 24:
		return 6
	case m.height >= 18:
		return 4
	case m.height >= 14:
		return 2
	default:
		return 0
	}
}

func (m *model) tableRowHeight() int {
	if m.width < 64 {
		return 2
	}
	return 1
}

func (m *model) tableCapacity() int {
	fixed := 5 + m.detailCapacity() + len(m.feedbackLines()) + len(m.listFooter())
	return max(1, (m.height-fixed)/m.tableRowHeight())
}

func cell(value string, width int) string {
	value = ansi.Truncate(value, max(0, width), "…")
	return value + strings.Repeat(" ", max(0, width-ansi.StringWidth(value)))
}

func (m *model) tableColumns() (branch, state, path int) {
	available := m.width - 4
	branch = min(28, max(10, available/4))
	state = min(28, max(12, available/3))
	path = max(1, available-branch-state)
	return
}

func (m *model) listView() string {
	lines := []string{
		m.styles.title.Render("wt  Git worktrees"),
		m.styles.muted.Render("Repository: " + strconv.Quote(m.service.MainPath)),
	}
	if m.filtering {
		lines = append(lines, m.filter.View())
	} else if m.filter.Value() != "" {
		lines = append(lines, "Filter: "+safeText(m.filter.Value())+"  (/ to edit)")
	} else {
		lines = append(lines, m.styles.muted.Render("Filter: all worktrees  (/ to edit)"))
	}
	summary := fmt.Sprintf("%d of %d worktrees", len(m.visible), len(m.items))
	if len(m.visible) > 0 {
		summary += fmt.Sprintf(" | row %d", m.index+1)
	}
	if m.loading {
		summary += " | loading inventory..."
	} else if len(m.statuses) < m.inspectionTotal {
		summary += fmt.Sprintf(" | local status %d/%d", len(m.statuses), m.inspectionTotal)
	}
	lines = append(lines, m.styles.muted.Render(summary))
	branchWidth, stateWidth, pathWidth := m.tableColumns()
	if m.tableRowHeight() == 2 {
		lines = append(lines, m.styles.muted.Render("BRANCH / STATE   (path below)"))
	} else {
		lines = append(lines, m.styles.muted.Render("  "+cell("BRANCH", branchWidth)+" "+cell("STATE", stateWidth)+" "+cell("PATH", pathWidth)))
	}
	capacity := m.tableCapacity()
	start := min(max(0, m.index-capacity/2), max(0, len(m.visible)-capacity))
	for row := range capacity {
		index := start + row
		if index >= len(m.visible) {
			if row == 0 {
				text := "No worktrees match the filter. Press / to edit it."
				if m.loading {
					text = "Loading worktree inventory..."
				}
				lines = append(lines, m.styles.muted.Render(text))
			} else {
				lines = append(lines, "")
			}
			if m.tableRowHeight() == 2 {
				lines = append(lines, "")
			}
			continue
		}
		item := m.items[m.visible[index]]
		status, known := m.statuses[item.Path]
		prefix, style := "  ", m.styles.normal
		if index == m.index {
			prefix, style = "> ", m.styles.selected
		}
		branch, state, path := branchLabel(item), stateLabel(item, status, known), safeText(item.Path)
		if m.tableRowHeight() == 2 {
			lines = append(lines, style.Render(prefix+branch+"  ["+state+"]"), style.Render("  "+path))
		} else {
			lines = append(lines, style.Render(prefix+cell(branch, branchWidth)+" "+cell(state, stateWidth)+" "+cell(path, pathWidth)))
		}
	}
	lines = append(lines, m.selectedDetails()...)
	lines = append(lines, m.feedbackLines()...)
	lines = append(lines, m.listFooter()...)
	return m.fitView(lines)
}

func (m *model) selectedDetails() []string {
	capacity := m.detailCapacity()
	if capacity == 0 {
		return nil
	}
	var lines []string
	item, ok := m.selected()
	if !ok {
		lines = append(lines, m.styles.muted.Render("No worktree selected."))
	} else {
		status, known := m.statuses[item.Path]
		switch {
		case item.Bare:
			lines = append(lines, m.styles.muted.Render("Local: bare repository; add a linked checkout with n."))
		case item.Missing:
			lines = append(lines, m.styles.danger.Render("Local: checkout directory is missing; p previews stale registrations."))
		case !known:
			lines = append(lines, m.styles.muted.Render("Local: checking staged, unstaged, untracked and ignored files..."))
		case status.Error != "":
			lines = append(lines, m.styles.danger.Render("Local status unavailable: "+safeText(status.Error)))
		default:
			style := m.styles.success
			if status.Dirty() {
				style = m.styles.danger
			}
			lines = append(lines, style.Render("Local: "+localSummary(status)))
		}
		lines = append(lines, "Path: "+strconv.Quote(item.Path))
		tracking := "Tracking: no upstream"
		if status.Error != "" {
			tracking = "Tracking: unavailable until local status can be read"
		} else if !known && !item.Bare && !item.Missing {
			tracking = "Tracking: checking..."
		} else if status.Upstream != "" {
			tracking = fmt.Sprintf("Tracking: %s | %d ahead, %d behind", safeText(status.Upstream), status.Ahead, status.Behind)
		}
		lines = append(lines, m.styles.muted.Render(tracking))
		commit := safeText(shortHead(item.Head))
		if commit == "" {
			commit = "(unborn)"
		}
		if status.Subject != "" {
			commit += " " + safeText(status.Subject)
		}
		lines = append(lines, "Commit: "+commit)
		state := "State: " + stateLabel(item, status, known)
		if item.Locked && item.LockReason != "" {
			state += " | " + strconv.Quote(item.LockReason)
		}
		lines = append(lines, m.styles.muted.Render(state))
		if item.Prunable {
			lines = append(lines, m.styles.danger.Render("Prunable: "+safeText(item.PruneReason)))
		} else {
			lines = append(lines, "Branch: "+branchLabel(item))
		}
	}
	if len(lines) > capacity {
		lines = lines[:capacity]
	}
	for len(lines) < capacity {
		lines = append(lines, "")
	}
	return lines
}

func (m *model) dialogTitle() string {
	switch m.dialog.kind {
	case createDialog:
		return "Add a worktree"
	case removeDialog:
		return "Review worktree removal"
	case forceDialog:
		return "Confirm discarding local files"
	case moveDialog:
		return "Move a worktree"
	case lockDialog:
		return "Lock a worktree"
	case unlockDialog:
		return "Unlock a worktree"
	case pruneDialog:
		return "Preview stale registrations"
	case existingDialog:
		return "Branch already checked out"
	default:
		return "Worktree manager"
	}
}

func (m *model) actionLabel() string {
	switch m.dialog.kind {
	case createDialog:
		if m.dialog.mode == newBranchMode {
			return "Create"
		}
		return "Add"
	case removeDialog:
		if m.dialog.status.Dirty() {
			return "Review force removal"
		}
		return "Remove worktree"
	case forceDialog:
		return "Discard files and remove"
	case moveDialog:
		return "Move"
	case lockDialog:
		return "Lock"
	case unlockDialog:
		return "Unlock"
	case pruneDialog:
		return "Apply prune"
	case existingDialog:
		return "Select existing checkout"
	default:
		return "Confirm"
	}
}

func (m *model) dialogFooter() []string {
	d := m.dialog
	if m.busy != "" {
		lines := m.wrapped(safeText(m.busy), m.styles.accent)
		return append(lines, m.wrapped("Ctrl+C interrupts. Refresh before retrying an interrupted operation.", m.styles.muted)...)
	}
	action, cancel := "[ "+m.actionLabel()+" ]", "[ Cancel ]"
	if len(d.inputs) > 0 {
		if d.focus == len(d.inputs) {
			action = m.styles.selected.Render(action)
		}
		if d.focus == len(d.inputs)+1 {
			cancel = m.styles.selected.Render(cancel)
		}
	} else {
		if !d.ready || d.checking {
			action = m.styles.muted.Render(action)
		}
		if d.choice {
			action = m.styles.selected.Render(action)
		} else {
			cancel = m.styles.selected.Render(cancel)
		}
	}
	buttons := action + "  " + cancel
	if len(d.inputs) == 0 {
		buttons = cancel + "  " + action
	}
	lines := strings.Split(ansi.Wrap(buttons, max(1, m.width), ""), "\n")
	if d.kind == createDialog {
		lines = append(lines, m.wrapped("alt+1 new  alt+2 existing  alt+3 detached", m.styles.muted)...)
	}
	hint := "tab next  enter activate  ctrl+s submit  esc cancel"
	if len(d.inputs) == 0 {
		hint = "tab/left/right choose  enter confirm  esc cancel"
	}
	if d.kind == removeDialog || d.kind == pruneDialog {
		hint += "  r recheck"
	}
	hint += "  pgup/pgdown scroll"
	return append(lines, m.wrapped(hint, m.styles.muted)...)
}

func (m *model) dialogCapacity() int {
	return max(1, m.height-2-len(m.dialogFooter()))
}

func (m *model) dialogOffset(lines []string, focus, capacity int) int {
	d := m.dialog
	offset := min(max(0, d.scroll), max(0, len(lines)-capacity))
	if d.followFocus && focus >= 0 {
		if focus < offset {
			offset = focus
		}
		if focus >= offset+capacity {
			offset = focus - capacity + 1
		}
	}
	return min(max(0, offset), max(0, len(lines)-capacity))
}

func (m *model) dialogView() string {
	body, focus := m.dialogBody()
	capacity := m.dialogCapacity()
	offset := m.dialogOffset(body, focus, capacity)
	end := min(len(body), offset+capacity)
	lines := []string{m.styles.title.Render("wt / " + m.dialogTitle())}
	lines = append(lines, body[offset:end]...)
	for len(lines) < capacity+1 {
		lines = append(lines, "")
	}
	scroll := ""
	if len(body) > capacity {
		scroll = fmt.Sprintf("Rows %d-%d of %d | pgup/pgdown scroll", offset+1, end, len(body))
	}
	lines = append(lines, m.styles.muted.Render(scroll))
	lines = append(lines, m.dialogFooter()...)
	return m.fitView(lines)
}

func (m *model) dialogBody() ([]string, int) {
	d := m.dialog
	var lines []string
	focus := -1
	add := func(text string, style lipgloss.Style) { lines = append(lines, m.wrapped(text, style)...) }
	input := func(index int, label string) {
		add(label, m.styles.muted)
		if d.focus == index {
			focus = len(lines)
		}
		lines = append(lines, d.inputs[index].View())
		if d.focus == index && index == d.referenceField() {
			refLines, selected := m.refChoices()
			if selected >= 0 {
				focus = len(lines) + selected
			}
			lines = append(lines, refLines...)
		}
	}
	target := func() {
		add("Exact worktree path:", m.styles.muted)
		add(strconv.Quote(d.target.Path), m.styles.accent)
		add("Branch: "+branchLabel(d.target), m.styles.normal)
		if d.target.Main {
			add("Protected: main worktree.", m.styles.danger)
		}
		if d.target.Current {
			add("Protected: current worktree.", m.styles.danger)
		}
		if d.target.Locked {
			add("Locked: "+strconv.Quote(d.target.LockReason), m.styles.danger)
		}
	}
	preview := func() {
		switch {
		case d.destinationLoading:
			add("Destination: calculating the absolute path...", m.styles.accent)
		case d.destinationError != "":
			add("Destination: "+safeText(d.destinationError), m.styles.danger)
		case d.destination != "":
			add("Destination preview:", m.styles.muted)
			add(strconv.Quote(d.destination), m.styles.accent)
		default:
			add("Destination preview appears after you enter a branch/ref or directory.", m.styles.muted)
		}
	}
	switch d.kind {
	case createDialog:
		modes := []string{"New branch", "Existing branch", "Detached"}
		for i := range modes {
			if createMode(i) == d.mode {
				modes[i] = m.styles.selected.Render("[" + modes[i] + "]")
			}
		}
		lines = append(lines, strings.Split(ansi.Wrap(strings.Join(modes, "  "), max(1, m.width), ""), "\n")...)
		add("No fetch is performed. References are local or remote-tracking refs already present.", m.styles.muted)
		if d.mode == newBranchMode {
			input(0, "New branch name")
			input(1, "Starting ref (blank means HEAD)")
			input(2, "Destination (blank uses the generated path)")
		} else {
			label := "Existing local branch"
			if d.mode == detachedMode {
				label = "Detached ref or commit (blank means HEAD)"
			}
			input(0, label)
			input(1, "Destination (blank uses the generated path)")
		}
		preview()
		if d.mode != detachedMode {
			if item, ok := existingCheckout(m.items, d.inputs[0].Value()); ok {
				add("Already checked out at "+strconv.Quote(item.Path)+". Submit to select that checkout instead.", m.styles.accent)
			}
		}
		add("Relative destinations start at "+strconv.Quote(m.service.Directory)+".", m.styles.muted)
	case removeDialog, forceDialog:
		if d.kind == forceDialog {
			add("FORCE REMOVAL discards staged, unstaged, untracked and ignored local files. This cannot be undone by wt.", m.styles.danger)
		} else {
			add("Review before removal. Cancel is selected by default; the Git branch is retained.", m.styles.normal)
		}
		target()
		if d.checking {
			add("Reading fresh local status, including ignored files...", m.styles.accent)
		} else if d.status.Error != "" {
			add("Local status is unknown: "+safeText(d.status.Error), m.styles.danger)
		} else if d.target.Missing || d.target.Bare {
			add("There is no available checkout to inspect.", m.styles.muted)
		} else {
			style := m.styles.success
			if d.status.Dirty() {
				style = m.styles.danger
			}
			add("Local files: "+localSummary(d.status), style)
			if d.status.Upstream != "" {
				add(fmt.Sprintf("Upstream: %s | %d ahead, %d behind", safeText(d.status.Upstream), d.status.Ahead, d.status.Behind), m.styles.muted)
			}
			if d.status.Dirty() && d.kind == removeDialog {
				add("Local files would be lost. Continue only to review a separate typed force confirmation.", m.styles.danger)
			}
		}
		add("Main, current and locked worktrees cannot be removed, even with force.", m.styles.muted)
		if d.kind == forceDialog {
			input(0, "Type REMOVE exactly to authorize discarding these local files")
		}
	case moveDialog:
		target()
		add("Git moves the linked checkout and its metadata together. The destination must not already exist.", m.styles.normal)
		input(0, "New destination directory")
		preview()
		add("Relative destinations start at "+strconv.Quote(m.service.Directory)+".", m.styles.muted)
	case lockDialog:
		target()
		add("A lock protects this registration from pruning, moving and removal until explicitly unlocked.", m.styles.normal)
		input(0, "Lock reason (optional)")
	case unlockDialog:
		target()
		add("Unlocking removes its protection against pruning, moving and removal. It does not change local files.", m.styles.normal)
	case pruneDialog:
		add("Preview Git's stale worktree registrations. Applying prune removes metadata, not checkout directories. Locked registrations remain protected.", m.styles.normal)
		if d.checking {
			add("Running git worktree prune --dry-run...", m.styles.accent)
		} else if strings.TrimSpace(d.preview) == "" && d.err == "" {
			add("No stale worktree registrations.", m.styles.success)
		} else if d.preview != "" {
			add("Git dry-run output (control characters escaped):", m.styles.muted)
			add(safeText(d.preview), m.styles.normal)
			add("Apply only after reviewing this preview. Cancel is selected by default.", m.styles.danger)
		}
	case existingDialog:
		add("This branch already has a registered worktree. Select its existing checkout rather than creating another one.", m.styles.normal)
		target()
		if err := selectionError(d.target); err != nil {
			add(safeText(err.Error()), m.styles.danger)
		} else if status, known := m.statuses[d.target.Path]; known {
			if status.Error != "" {
				add("Local status unavailable: "+safeText(status.Error), m.styles.danger)
			} else {
				add("Local files: "+localSummary(status), m.styles.normal)
			}
		}
		add("Cancel returns to the form. Selecting returns this absolute path to the caller.", m.styles.muted)
	}
	if len(d.inputs) > 0 && d.focus >= len(d.inputs) {
		focus = len(lines) - 1
	}
	if d.err != "" {
		lines = append(lines, "")
		if d.followFocus {
			focus = len(lines)
		}
		add("Error: "+safeText(d.err), m.styles.danger)
	}
	return lines, focus
}

func (m *model) refChoices() ([]string, int) {
	d := m.dialog
	var lines []string
	if d.refsLoading {
		lines = append(lines, m.wrapped("Loading refs... You can still type and move between fields.", m.styles.muted)...)
	}
	if d.refsError != "" {
		lines = append(lines, m.wrapped("Ref loading failed: "+safeText(d.refsError)+". Manual ref entry is still available.", m.styles.danger)...)
	}
	refs := d.matchingRefs()
	if len(refs) == 0 {
		lines = append(lines, m.styles.muted.Render("No matching refs. Type a ref; no network fetch is performed."))
		return lines, -1
	}
	capacity := 3
	if m.height >= 28 {
		capacity = 5
	}
	start := min(max(0, d.refIndex-capacity/2), max(0, len(refs)-capacity))
	end := min(len(refs), start+capacity)
	lines = append(lines, m.styles.muted.Render(fmt.Sprintf("Refs %d-%d/%d (up/down choose, enter accepts):", start+1, end, len(refs))))
	selected := -1
	for i := start; i < end; i++ {
		ref := refs[i]
		prefix, style := "  ", m.styles.normal
		if i == d.refIndex {
			prefix, style, selected = "> ", m.styles.selected, len(lines)
		}
		label := safeText(ref.Name)
		if ref.Remote {
			label += " (remote)"
		} else if _, ok := existingCheckout(m.items, ref.Name); ok {
			label += " [checked out]"
		}
		lines = append(lines, style.Render(prefix+label))
	}
	return lines, selected
}

func (m *model) helpLines() []string {
	sections := []string{
		"BROWSE",
		"j/k or arrows: move. Home/end or g/G: first/last. Page up/down or Ctrl+U/D: move a page. Status scans continue in the background.",
		"/: edit the branch/path filter. Enter keeps the filter; Esc restores its previous value. Arrow keys can still move through matching worktrees while editing.",
		"Enter: verify and select an available checkout. Bare or missing checkouts cannot be selected. q or Esc quits without selecting. Ctrl+C interrupts with cancellation.",
		"r: refresh Git inventory and local status. ?: open or close this help.",
		"ADD A WORKTREE (n)",
		"Alt+1 creates a new branch; Alt+2 adds an existing local branch; Alt+3 checks out a detached ref or commit. Ctrl+left/right also changes mode.",
		"New branches start at HEAD unless you edit the starting ref. Type to filter refs; up/down chooses a suggestion and Enter or Tab accepts it. No fetch is performed.",
		"Tab/Shift+Tab moves between fields and action buttons. Enter advances a field or activates the focused button; Ctrl+S submits. Esc cancels without changing Git. q is ordinary text in a field.",
		"Leave the destination blank for the generated absolute path shown in the preview, or edit it. Relative destinations are anchored to the repository directory supplied with -C. An already-checked-out branch offers its existing worktree instead.",
		"SAFE OPERATIONS",
		"d: inspect the exact path and fresh local status before removal. Cancel is the default. Dirty or ignored files require a second confirmation where you type REMOVE. The Git branch is retained.",
		"Main, current and locked worktrees cannot be removed or moved. Unknown local status blocks removal, including force. Git rechecks protections when the operation runs.",
		"m: move a linked checkout to an unused destination. l: lock with an optional reason, or review unlocking an existing lock.",
		"p: preview stale registrations, then explicitly confirm pruning. A preview does not change Git. Locked registrations are protected; checkout directories are not deleted by prune.",
		"In confirmation dialogs, Tab or left/right selects Cancel or the action, and Enter activates it. r rechecks removal status or prune previews. Page up/down scrolls long paths and details.",
		"Mutations run asynchronously. While an operation is running, Ctrl+C interrupts; inspect Git state with r before retrying after interruption.",
		"CURRENT-SHELL NAVIGATION",
		"wt shell install enables wt switch to change your current shell directory. The UI itself returns a selected path; it never starts a subshell. UI output goes to stderr, while stdout contains only a selected absolute path.",
		"Paths, refs, commit subjects, lock reasons and errors with control characters are escaped for display. The selected path is returned unchanged, not as its display representation.",
	}
	var lines []string
	for _, section := range sections {
		style := m.styles.normal
		if section == strings.ToUpper(section) {
			if len(lines) > 0 {
				lines = append(lines, "")
			}
			style = m.styles.accent
		}
		lines = append(lines, m.wrapped(section, style)...)
	}
	return lines
}

func (m *model) helpView() string {
	body := m.helpLines()
	capacity := max(1, m.height-2)
	offset := min(max(0, m.helpScroll), max(0, len(body)-capacity))
	end := min(len(body), offset+capacity)
	lines := []string{m.styles.title.Render("wt / Help")}
	lines = append(lines, body[offset:end]...)
	for len(lines) < m.height-1 {
		lines = append(lines, "")
	}
	lines = append(lines, m.styles.muted.Render(fmt.Sprintf("j/k or pgup/pgdown scroll (%d-%d/%d) | ?/q/esc closes", offset+1, end, len(body))))
	return m.fitView(lines)
}
