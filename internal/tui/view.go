package tui

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/liammackie/git-worktree/internal/worktree"
)

type styles struct {
	normal   lipgloss.Style
	title    lipgloss.Style
	muted    lipgloss.Style
	selected lipgloss.Style
	danger   lipgloss.Style
	success  lipgloss.Style
	border   lipgloss.Style
	keys     lipgloss.Style
	hints    help.Model
}

func newStyles() styles {
	// Capability detection and all styling belong to stderr, never the captured
	// stdout channel that carries the selected, unescaped path.
	renderer := lipgloss.NewRenderer(os.Stderr)
	base := renderer.NewStyle().Foreground(lipgloss.Color("#cad3f5")).Background(lipgloss.Color("#24273a"))
	bar := base.Background(lipgloss.Color("#1e2030"))
	return styles{
		normal:   base,
		title:    base.Bold(true),
		muted:    base.Foreground(lipgloss.Color("#939ab7")),
		selected: base.Bold(true).Foreground(lipgloss.Color("#24273a")).Background(lipgloss.Color("#b7bdf8")),
		danger:   base.Foreground(lipgloss.Color("#ed8796")),
		success:  base.Foreground(lipgloss.Color("#a6da95")),
		border:   base.Foreground(lipgloss.Color("#5b6078")),
		keys:     bar,
		hints: help.Model{
			ShortSeparator: " • ",
			Ellipsis:       "…",
			Styles: help.Styles{
				ShortKey:       bar.Bold(true),
				ShortDesc:      bar.Foreground(lipgloss.Color("#939ab7")),
				ShortSeparator: bar.Foreground(lipgloss.Color("#5b6078")),
				Ellipsis:       bar.Foreground(lipgloss.Color("#939ab7")),
			},
		},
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

func (m *model) fitView(lines []string, footerDivider int) string {
	if m.width < 4 || m.height < 2 {
		return cell("wt", max(1, m.width+2))
	}
	title := "wt"
	if len(lines) > 0 {
		title = ansi.Strip(lines[0])
	}
	title = " " + ansi.Truncate(title, m.width-4, "…") + " "
	border := m.styles.border
	framed := make([]string, 0, m.height+1)
	framed = append(framed, border.Render("┌─")+m.styles.title.Render(title)+border.Render(strings.Repeat("─", max(0, m.width-1-ansi.StringWidth(title)))+"┐"))
	for row := 1; row < m.height; row++ {
		line := ""
		if row < len(lines) {
			line = lines[row]
		}
		left, right := "│", "│"
		if row == footerDivider {
			left, right = "├", "┤"
		}
		framed = append(framed, border.Render(left)+m.styles.normal.Render(cell(line, m.width))+border.Render(right))
	}
	framed = append(framed, border.Render("└"+strings.Repeat("─", m.width)+"┘"))
	return strings.Join(framed, "\n")
}

func (m *model) panelSections() bool {
	return m.height >= 18
}

func (m *model) section(title string) string {
	label := "─ " + title + " "
	return m.styles.border.Render(label + strings.Repeat("─", max(0, m.width-ansi.StringWidth(label))))
}

func (m *model) terminalTooSmall() bool {
	return m.width < 30 || m.height < 9
}

func (m *model) View() string {
	if m.terminalTooSmall() {
		lines := m.wrapped("wt | Minimum 32 columns × 10 rows", m.styles.muted)
		lines = append(lines, m.wrapped("q/esc cancel  ctrl+c interrupt", m.styles.muted)...)
		return m.fitView(lines, -1)
	}
	if m.help {
		return m.helpView()
	}
	if m.dialog != nil {
		return m.dialogView()
	}
	return m.listView()
}

func (m *model) listFooter() footer {
	if m.busy != "" {
		return m.keyFooter(interruptHints)
	}
	if m.filtering {
		return m.keyFooter(filterHints)
	}
	if m.height < 12 {
		return m.keyFooter(minimalBrowseHints)
	}
	if m.width < 40 {
		return m.keyFooter(compactNavigationHints, compactManagementHints)
	}
	if m.width < 72 {
		return m.keyFooter(mediumNavigationHints, mediumManagementHints)
	}
	return m.keyFooter(browseNavigationHints, browseManagementHints)
}

func (m *model) feedbackLines() []string {
	label, text, style := "Done", m.notice, m.styles.success
	switch {
	case m.problem != "":
		label, text, style = "Error", m.problem, m.styles.danger
	case m.inventoryError != "":
		label, text, style = "Inventory", m.inventoryError, m.styles.danger
	case m.busy != "":
		label, text, style = "Status", m.busy, m.styles.normal
	}
	if text == "" {
		return nil
	}
	lines := m.field(label, text, style)
	limit := max(1, min(3, m.height/8))
	if len(lines) > limit {
		lines = lines[:limit]
		lines[limit-1] = ansi.Truncate(lines[limit-1], max(1, m.width-1), "") + "…"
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
	if m.width < 64 && m.height >= 12 {
		return 2
	}
	return 1
}

func (m *model) tableCapacity() int {
	fixed := 4 + m.detailCapacity() + len(m.feedbackLines()) + len(m.listFooter().lines)
	if m.panelSections() {
		fixed++
		if m.detailCapacity() > 0 {
			fixed++
		}
	}
	return max(1, (m.height-fixed)/m.tableRowHeight())
}

func cell(value string, width int) string {
	value = ansi.Truncate(value, max(0, width), "…")
	return value + strings.Repeat(" ", max(0, width-ansi.StringWidth(value)))
}

func (m *model) formValueWidth() int {
	return max(1, m.width-13)
}

func (m *model) fieldPrefix(label string) string {
	return m.styles.muted.Render(cell(label, 10) + " │ ")
}

func (m *model) field(label, value string, style lipgloss.Style) []string {
	values := strings.Split(ansi.Wrap(safeText(value), m.formValueWidth(), "/"), "\n")
	for i, value := range values {
		key := ""
		if i == 0 {
			key = label
		}
		values[i] = m.fieldPrefix(key) + style.Render(value)
	}
	return values
}

// Every control has visible boundaries and a focus marker even without color.
// Disabled controls use crossed boundaries rather than color alone.
func (m *model) control(value string, focused, enabled bool) string {
	if m.busy != "" {
		focused, enabled = false, false
		value = ansi.Strip(value)
	}
	marker, style := " ", m.styles.normal
	if focused {
		marker, style = ">", m.styles.selected
	}
	if !enabled {
		return m.styles.muted.Render(marker + "[-" + value + "-]")
	}
	return style.Render(marker + "[ " + value + " ]")
}

func (m *model) inputControl(input textinput.Model, focused bool) string {
	if focused {
		input.TextStyle = m.styles.selected
		input.PlaceholderStyle = m.styles.selected
		input.Cursor.Style = m.styles.selected.Reverse(true)
		input.Cursor.TextStyle = m.styles.selected
	}
	return m.control(input.View(), focused, true)
}

func wrappedRow(values []string, widths []int) []string {
	columns := make([][]string, len(values))
	height := 1
	for i, value := range values {
		columns[i] = strings.Split(ansi.Wrap(safeText(value), max(1, widths[i]), "/"), "\n")
		height = max(height, len(columns[i]))
	}
	lines := make([]string, height)
	for row := range height {
		var line strings.Builder
		for column, values := range columns {
			if column > 0 {
				line.WriteString(" │ ")
			}
			value := ""
			if row < len(values) {
				value = values[row]
			}
			line.WriteString(cell(value, widths[column]))
		}
		lines[row] = line.String()
	}
	return lines
}

func (m *model) changesTable(status worktree.Status) []string {
	style := m.styles.success
	if status.Dirty() {
		style = m.styles.danger
	}
	labels := []string{"Staged", "Unstaged", "Untracked", "Ignored"}
	counts := []int{status.Staged, status.Unstaged, status.Untracked, status.Ignored}
	if m.width < 40 {
		var lines []string
		for i, label := range labels {
			lines = append(lines, m.field(label, strconv.Itoa(counts[i]), style)...)
		}
		return lines
	}
	width := min(12, (m.width-3)/4)
	var header, values strings.Builder
	for i, label := range labels {
		if i > 0 {
			header.WriteByte(' ')
			values.WriteByte(' ')
		}
		header.WriteString(cell(strings.ToUpper(label), width))
		values.WriteString(cell(strconv.Itoa(counts[i]), width))
	}
	return []string{m.styles.muted.Render(header.String()), style.Render(values.String())}
}

func (m *model) tableColumns() (branch, state, path int) {
	available := m.width - 4
	branch = min(28, max(10, available/4))
	state = min(28, max(12, available/3))
	path = max(1, available-branch-state)
	return
}

func (m *model) listView() string {
	title := fmt.Sprintf("wt · Worktrees  %d/%d", len(m.visible), len(m.items))
	if m.loading {
		title += "  loading"
	} else if len(m.statuses) < m.inspectionTotal {
		title += fmt.Sprintf("  scan %d/%d", len(m.statuses), m.inspectionTotal)
	}
	lines := []string{
		m.styles.title.Render(title),
		m.fieldPrefix("Repository") + safeText(m.service.MainPath),
	}
	lines = append(lines, m.fieldPrefix("Filter")+m.inputControl(m.filter, m.filtering))
	if m.panelSections() {
		lines = append(lines, m.section("Worktrees"))
	}
	branchWidth, stateWidth, pathWidth := m.tableColumns()
	if m.tableRowHeight() == 2 {
		lines = append(lines, m.styles.muted.Render("  "+cell("BRANCH", m.width/2-2)+" STATE"))
	} else {
		lines = append(lines, m.styles.muted.Render("  "+cell("BRANCH", branchWidth)+" "+cell("STATE", stateWidth)+" "+cell("PATH", pathWidth)))
	}
	capacity := m.tableCapacity()
	start := min(max(0, m.index-capacity/2), max(0, len(m.visible)-capacity))
	for row := range capacity {
		index := start + row
		if index >= len(m.visible) {
			text := ""
			if row == 0 {
				text = "No matches"
				if m.loading {
					text = "Loading…"
				}
				text = m.control(text, !m.filtering, false)
			}
			lines = append(lines, text)
			if m.tableRowHeight() == 2 {
				lines = append(lines, "")
			}
			continue
		}
		item := m.items[m.visible[index]]
		status, known := m.statuses[item.Path]
		prefix, style := "│ ", m.styles.normal
		if index == m.index {
			prefix = "• "
			if !m.filtering && m.busy == "" {
				prefix, style = "> ", m.styles.selected
			}
		}
		if m.busy != "" {
			style = m.styles.muted
		}
		branch, state, path := branchLabel(item), stateLabel(item, status, known), safeText(item.Path)
		if m.tableRowHeight() == 2 {
			lines = append(lines, style.Render(cell(prefix+cell(branch, m.width/2-2)+" "+state, m.width)), style.Render(cell("  "+path, m.width)))
		} else {
			lines = append(lines, style.Render(prefix+cell(branch, branchWidth)+" "+cell(state, stateWidth)+" "+cell(path, pathWidth)))
		}
	}
	if m.panelSections() && m.detailCapacity() > 0 {
		lines = append(lines, m.section("Details"))
	}
	lines = append(lines, m.selectedDetails()...)
	lines = append(lines, m.feedbackLines()...)
	footer := m.listFooter()
	for len(lines)+len(footer.lines) < m.height {
		lines = append(lines, "")
	}
	divider := len(lines) + footer.divider
	lines = append(lines, footer.lines...)
	return m.fitView(lines, divider)
}

func (m *model) selectedDetails() []string {
	capacity := m.detailCapacity()
	if capacity == 0 {
		return nil
	}
	var lines []string
	add := func(label, value string, style lipgloss.Style) {
		lines = append(lines, m.field(label, value, style)...)
	}
	if item, ok := m.selected(); ok {
		status, known := m.statuses[item.Path]
		switch {
		case item.Bare:
			add("Status", "Bare", m.styles.muted)
		case item.Missing:
			add("Status", "Missing checkout", m.styles.danger)
		case !known:
			add("Status", "Checking…", m.styles.muted)
		case status.Error != "":
			add("Error", status.Error, m.styles.danger)
		default:
			lines = append(lines, m.changesTable(status)...)
		}
		add("Path", item.Path, m.styles.normal)
		tracking := "—"
		if !known || status.Error != "" {
			tracking = "Unknown"
		} else if status.Upstream != "" {
			tracking = fmt.Sprintf("%s  +%d -%d", status.Upstream, status.Ahead, status.Behind)
		}
		add("Upstream", tracking, m.styles.normal)
		commit := shortHead(item.Head)
		if commit == "" {
			commit = "(unborn)"
		}
		if status.Subject != "" {
			commit += " " + status.Subject
		}
		add("Commit", commit, m.styles.normal)
		add("State", stateLabel(item, status, known), m.styles.normal)
		if item.Locked && item.LockReason != "" {
			add("Lock", item.LockReason, m.styles.normal)
		}
		if item.Prunable {
			add("Prunable", item.PruneReason, m.styles.danger)
		}
	} else {
		add("Selection", "—", m.styles.muted)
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
		return "Add"
	case removeDialog:
		return "Remove"
	case forceDialog:
		return "Force remove"
	case moveDialog:
		return "Move"
	case lockDialog:
		return "Lock"
	case unlockDialog:
		return "Unlock"
	case pruneDialog:
		return "Prune"
	case existingDialog:
		return "Existing checkout"
	default:
		return "Worktrees"
	}
}

func (m *model) actionLabel() string {
	switch m.dialog.kind {
	case createDialog:
		d := m.dialog
		if d.mode == branchMode && len(d.inputs) > 0 {
			if _, remote := d.remoteBranch(); !remote {
				if _, ok := existingCheckout(m.items, d.inputs[0].Value()); ok {
					return "Review checkout"
				}
			}
		}
		return "Create"
	case removeDialog:
		if m.dialog.status.Dirty() {
			return "Review force"
		}
		return "Remove"
	case forceDialog:
		return "Force remove"
	case moveDialog:
		return "Move"
	case lockDialog:
		return "Lock"
	case unlockDialog:
		return "Unlock"
	case pruneDialog:
		prune, _ := m.pruneCounts()
		return fmt.Sprintf("Prune %d", prune)
	case existingDialog:
		return "Select checkout"
	default:
		return "Confirm"
	}
}

func (m *model) dialogFooter() footer {
	d := m.dialog
	action := m.control(m.actionLabel(), d.focus == actionControl, m.actionEnabled())
	cancel := m.control("Cancel", d.focus == cancelControl, true)
	lines := []string{cancel + "  " + action}
	if ansi.StringWidth(lines[0]) > m.width {
		lines = []string{cancel, action}
	}
	bar := m.keyFooter(interruptHints)
	if m.busy == "" {
		activation := activateHint
		if m.inputVisible(d.focus) {
			activation = submitHint
			if d.focus == d.referenceField() && d.refIndex >= 0 {
				activation = acceptHint
			}
		}
		bar = m.keyFooter(focusHints, []key.Binding{activation, cancelHint})
		if d.focus >= 0 && d.focus == d.referenceField() {
			bar = m.keyFooter(focusHints, []key.Binding{activation, cancelHint}, suggestionHints)
		} else if d.focus == modeControl || d.focus == overrideControl {
			bar = m.keyFooter(focusHints, []key.Binding{activation, cancelHint}, choiceHints)
		}
	}
	bar.divider += len(lines)
	bar.lines = append(lines, bar.lines...)
	return bar
}

func (m *model) dialogCapacity() int {
	return max(1, m.height-1-len(m.dialogFooter().lines))
}

func (m *model) dialogOffset(lines []string, focus, capacity int) int {
	d := m.dialog
	offset := min(max(0, d.scroll), max(0, len(lines)-capacity))
	if d.followFocus && focus >= 0 {
		if focus >= offset+capacity {
			offset = focus - capacity + 1
		}
		if focus < offset {
			offset = focus
		}
	}
	return min(max(0, offset), max(0, len(lines)-capacity))
}

func (m *model) dialogView() string {
	body, focus := m.dialogBody()
	footer := m.dialogFooter()
	capacity := max(1, m.height-1-len(footer.lines))
	offset := m.dialogOffset(body, focus, capacity)
	end := min(len(body), offset+capacity)
	title := "wt / " + m.dialogTitle()
	if m.busy != "" {
		title += " · Running"
	}
	lines := []string{m.styles.title.Render(title)}
	lines = append(lines, body[offset:end]...)
	for len(lines) < capacity+1 {
		lines = append(lines, "")
	}
	var hints []string
	if m.busy == "" && (m.dialog.kind == removeDialog || m.dialog.kind == pruneDialog) {
		hints = append(hints, "r check")
	}
	if len(body) > capacity {
		hints = append(hints, fmt.Sprintf("pgup/dn %d-%d/%d", offset+1, end, len(body)))
	}
	footer.lines[footer.divider] = m.footerRule(strings.Join(hints, " · "))
	divider := len(lines) + footer.divider
	lines = append(lines, footer.lines...)
	return m.fitView(lines, divider)
}

func (m *model) pruneCounts() (prune, keep int) {
	for _, entry := range m.dialog.pruneEntries {
		if entry.Prune {
			prune++
		} else {
			keep++
		}
	}
	return
}

func (m *model) pruneColumns() []int {
	if m.width < 80 {
		return []int{11, max(1, m.width-14)}
	}
	available := m.width - 9
	branch := min(22, available/5)
	reason := available / 4
	return []int{11, branch, available - 11 - branch - reason, reason}
}

func (m *model) pruneHeader() []string {
	d := m.dialog
	if d.kind != pruneDialog {
		return nil
	}
	prune, keep := m.pruneCounts()
	summary := fmt.Sprintf("Prune %d · Keep %d", prune, keep)
	if d.checking {
		summary = "Checking…"
	} else if d.err != "" {
		summary = "Unavailable"
	}
	lines := m.field("Preview", summary, m.styles.normal)
	lines = append(lines, m.field("Scope", "Registrations", m.styles.normal)...)
	lines = append(lines, m.field("Retained", "Files + branches", m.styles.success)...)
	if !d.checking && d.err == "" && len(d.pruneEntries) > 0 {
		if m.panelSections() {
			lines = append(lines, m.section("Registrations"))
		}
		labels := []string{"ACTION", "BRANCH"}
		if m.width >= 80 {
			labels = append(labels, "PATH / REGISTRATION", "REASON")
		}
		for _, line := range wrappedRow(labels, m.pruneColumns()) {
			lines = append(lines, m.styles.muted.Render(line))
		}
	}
	return lines
}

func (m *model) pruneRows() []string {
	var lines []string
	widths := m.pruneColumns()
	for i, entry := range m.dialog.pruneEntries {
		action, style := "Keep", m.styles.normal
		if entry.Prune {
			action, style = "Prune", m.styles.danger
		}
		if entry.Locked {
			action, style = "Keep/Locked", m.styles.normal
		}
		branch, path, reason := entry.Branch, entry.Path, entry.Reason
		if branch == "" {
			branch = "—"
		}
		if path == "" {
			path = "worktrees/" + entry.ID
		}
		if reason == "" {
			reason = "—"
		}
		values := []string{action, branch}
		if m.width >= 80 {
			values = append(values, path, reason)
		}
		for _, line := range wrappedRow(values, widths) {
			lines = append(lines, style.Render(line))
		}
		if m.width < 80 {
			label := "Path"
			if entry.Path == "" {
				label = "Registry"
			}
			lines = append(lines, m.field(label, path, m.styles.normal)...)
			lines = append(lines, m.field("Reason", reason, m.styles.normal)...)
			if i < len(m.dialog.pruneEntries)-1 {
				lines = append(lines, "")
			}
		}
	}
	return lines
}

func (m *model) dialogBody() ([]string, int) {
	d := m.dialog
	var lines []string
	focus := -1
	add := func(label, value string, style lipgloss.Style) {
		lines = append(lines, m.field(label, value, style)...)
	}
	input := func(index int, label string) {
		if d.focus == index {
			focus = len(lines)
		}
		lines = append(lines, m.fieldPrefix(label)+m.inputControl(d.inputs[index], d.focus == index))
		if d.focus == index && index == d.referenceField() {
			choices := m.refChoices()
			if d.refIndex >= 0 {
				start, _ := m.refWindow(len(d.matchingRefs()))
				focus = len(lines) + 1 + d.refIndex - start
			}
			lines = append(lines, choices...)
		}
	}
	choice := func(control int, label, value string) {
		if d.focus == control {
			focus = len(lines)
		}
		// Narrow layouts wrap the label separately rather than clipping a
		// choice's boundaries or hiding its selected value.
		rendered := m.control(value, d.focus == control, true)
		if ansi.StringWidth(rendered) > m.formValueWidth() {
			lines = append(lines, m.styles.muted.Render(label), rendered)
			if d.focus == control {
				focus++
			}
		} else {
			lines = append(lines, m.fieldPrefix(label)+rendered)
		}
	}
	override := func() {
		state := "Off"
		if d.optionsExpanded {
			state = "On"
		}
		choice(overrideControl, "Override", state)
		if d.optionsExpanded {
			input(len(d.inputs)-1, "Directory")
		}
	}
	target := func() {
		add("Path", d.target.Path, m.styles.normal)
		add("Ref", branchLabel(d.target), m.styles.normal)
		var protected []string
		if d.target.Main {
			protected = append(protected, "main")
		}
		if d.target.Current {
			protected = append(protected, "current")
		}
		if d.target.Locked {
			protected = append(protected, "locked")
		}
		if len(protected) > 0 {
			add("Protected", strings.Join(protected, ", "), m.styles.danger)
		}
		if d.target.Locked && d.target.LockReason != "" {
			add("Lock", d.target.LockReason, m.styles.normal)
		}
	}
	preview := func(label string) {
		switch {
		case d.destinationLoading:
			add(label, "Calculating…", m.styles.muted)
		case d.destinationError != "":
			add("Path error", d.destinationError, m.styles.danger)
		case d.destination != "":
			add(label, d.destination, m.styles.normal)
		default:
			add(label, "—", m.styles.muted)
		}
	}
	switch d.kind {
	case createDialog:
		mode := "(Branch) / Detached"
		if d.mode == detachedMode {
			mode = "Branch / (Detached)"
		}
		choice(modeControl, "Mode", mode)
		if d.mode == branchMode {
			input(0, "Branch")
			name := d.inputs[0].Value()
			remote, track := d.remoteBranch()
			existing, checkedOut := existingCheckout(m.items, name)
			checkedOut = checkedOut && !track
			action := "Existing / new"
			switch {
			case checkedOut:
				action = "Select checkout"
			case d.refsLoading:
				action = "Checking…"
			case d.refsError != "":
				action = "Unknown"
			case track && remote.LocalName == "":
				action = "Remote unavailable"
			case track && hasLocalBranch(d.refs, remote.LocalName):
				action = "Local branch exists"
			case track:
				action = "Track remote"
			case hasLocalBranch(d.refs, name):
				action = "Checkout branch"
			case name != "":
				action = "Create branch"
			}
			add("Action", action, m.styles.normal)
			if track {
				add("Local", remote.LocalName, m.styles.normal)
				add("Upstream", remote.Name, m.styles.normal)
			}
			if m.baseBranchVisible() {
				input(1, "Base")
			}
			override()
			if checkedOut {
				add("Path", existing.Path, m.styles.normal)
			} else {
				preview("Path")
			}
		} else {
			input(0, "Ref")
			add("Action", "Detached checkout", m.styles.normal)
			override()
			preview("Path")
		}
		if d.optionsExpanded {
			add("Path base", m.service.Directory, m.styles.normal)
		}
	case removeDialog, forceDialog:
		if !d.checking && d.status.Error == "" && d.status.Ignored > 0 {
			files := "files"
			if d.status.Ignored == 1 {
				files = "file"
			}
			add("Warning", fmt.Sprintf("Removal deletes %d ignored %s", d.status.Ignored, files), m.styles.danger)
		}
		target()
		switch {
		case d.checking:
			add("Status", "Checking files…", m.styles.muted)
		case d.status.Error != "":
			add("Status", "Unknown; blocked", m.styles.danger)
			if d.err == "" {
				add("Error", d.status.Error, m.styles.danger)
			}
		case d.target.Missing || d.target.Bare:
			add("Status", "No checkout", m.styles.muted)
		default:
			lines = append(lines, m.changesTable(d.status)...)
			if d.status.Upstream != "" {
				add("Upstream", fmt.Sprintf("%s  +%d -%d", d.status.Upstream, d.status.Ahead, d.status.Behind), m.styles.normal)
			}
		}
		add("Guards", "Main/current/locked", m.styles.normal)
		add("Branch", "Retained", m.styles.success)
		if d.checking || d.status.Error != "" || !d.ready {
			add("Files", "Removal unavailable", m.styles.muted)
		} else if d.kind == forceDialog {
			add("Files", "Discard all local", m.styles.danger)
			add("Undo", "Unavailable in wt", m.styles.danger)
			add("Required", "REMOVE (exact)", m.styles.danger)
			input(0, "Confirm")
		} else if d.status.Dirty() {
			add("Files", "Retained until force", m.styles.danger)
			add("Next", "Typed confirmation", m.styles.normal)
		} else {
			add("Files", "Removed with checkout", m.styles.danger)
		}
	case moveDialog:
		target()
		input(0, "To")
		preview("Resolved")
		add("Target", "New directory only", m.styles.normal)
		add("Path base", m.service.Directory, m.styles.normal)
		add("Files", "Retained", m.styles.success)
		add("Branch", "Retained", m.styles.success)
	case lockDialog:
		target()
		add("Blocks", "Prune, move, remove", m.styles.normal)
		add("Files", "Retained", m.styles.success)
		input(0, "Reason")
	case unlockDialog:
		target()
		add("Protection", "Remove lock", m.styles.normal)
		add("Scope", "Prune, move, remove", m.styles.normal)
		add("Files", "Retained", m.styles.success)
		add("Branch", "Retained", m.styles.success)
	case pruneDialog:
		lines = append(lines, m.pruneHeader()...)
		switch {
		case d.checking:
			add("Status", "Checking Git…", m.styles.muted)
		case d.err != "":
			add("Status", "Preview failed", m.styles.danger)
		default:
			if prune, _ := m.pruneCounts(); prune == 0 {
				add("Status", "No stale registrations", m.styles.success)
			}
			lines = append(lines, m.pruneRows()...)
		}
	case existingDialog:
		add("Action", "Select checkout", m.styles.normal)
		target()
		add("Files", "Retained", m.styles.success)
		add("Branch", "Retained", m.styles.success)
		if err := selectionError(d.target); err != nil {
			add("Error", err.Error(), m.styles.danger)
		} else if status, known := m.statuses[d.target.Path]; known {
			if status.Error != "" {
				add("Error", status.Error, m.styles.danger)
			} else {
				lines = append(lines, m.changesTable(status)...)
			}
		}
		add("Cancel", "Back to form", m.styles.normal)
	}
	if d.err != "" {
		if d.followFocus && (d.focus == cancelControl || d.focus == actionControl) {
			focus = len(lines)
		}
		add("Error", d.err, m.styles.danger)
	}
	return lines, focus
}

func (m *model) refChoices() []string {
	d := m.dialog
	if d.refsLoading {
		return m.field("Refs", "Loading…", m.styles.muted)
	}
	if d.refsError != "" {
		return m.field("Refs error", d.refsError, m.styles.danger)
	}
	refs := d.matchingRefs()
	if len(refs) == 0 {
		return m.field("Refs", "No matches", m.styles.muted)
	}
	start, end := m.refWindow(len(refs))
	lines := m.field("Refs", fmt.Sprintf("%d-%d/%d  ↑↓", start+1, end, len(refs)), m.styles.muted)
	for i := start; i < end; i++ {
		ref := refs[i]
		prefix, style := "│ ", m.styles.normal
		if i == d.refIndex {
			prefix, style = "> ", m.styles.selected
		}
		width := m.formValueWidth() - 2
		kind := "local"
		if ref.Remote {
			kind = "remote"
		} else if _, ok := existingCheckout(m.items, ref.Name); ok {
			kind = "in use"
		}
		width -= 9
		kind = " │ " + cell(kind, 6)
		lines = append(lines, m.fieldPrefix("")+style.Render(prefix+cell(safeText(ref.Name), width)+kind))
	}
	return lines
}

func (m *model) refWindow(count int) (int, int) {
	capacity := 3
	if m.height >= 28 {
		capacity = 5
	}
	capacity = min(capacity, max(1, m.dialogCapacity()-2))
	start := min(max(0, m.dialog.refIndex-capacity/2), max(0, count-capacity))
	return start, min(count, start+capacity)
}

func (m *model) helpLines() []string {
	sections := []struct {
		title string
		rows  [][2]string
	}{
		{"BROWSE", [][2]string{
			{"j/k, ↑/↓", "Previous / next"},
			{"g/G, home/end", "First / last"},
			{"pgup/dn, ^u/d", "Previous / next page"},
			{"tab, shift+tab", "Cycle filter / list focus"},
			{"/", "Focus branch / path filter"},
			{"enter", "Select checkout"},
			{"r", "Refresh"},
			{"?", "Help"},
			{"q, esc", "Quit; no selection"},
			{"ctrl+c", "Interrupt"},
		}},
		{"FILTER", [][2]string{
			{"↑/↓", "Move selection"},
			{"enter", "Select highlighted checkout"},
			{"tab, shift+tab", "Focus list; keep filter"},
			{"esc", "Restore filter"},
		}},
		{"ADD", [][2]string{
			{"n", "Local, remote, or new branch"},
			{"Mode control", "Branch or detached checkout"},
			{"Override control", "Enable / clear custom directory"},
			{"↑/↓ in ref", "Highlight a suggestion; no fetch"},
			{"enter with suggestion", "Accept suggestion; stay in input"},
		}},
		{"CONTROLS", [][2]string{
			{"tab, shift+tab", "Next / previous control, never accept"},
			{"enter on input", "Accept suggestion, else submit form"},
			{"enter on control", "Activate focused choice / button"},
			{"arrows", "List / suggestions / choice; text cursor"},
			{"space on choice", "Toggle choice"},
			{"[ ... ]", "Interactive control"},
			{">[ ... ]", "Focused control"},
			{"[- ... -]", "Disabled; cannot activate"},
			{"Plain values", "Read-only information"},
			{"pgup/dn", "Scroll dialog details"},
			{"esc", "Back / cancel"},
		}},
		{"OPERATIONS", [][2]string{
			{"d", "Review removal; branch retained"},
			{"REMOVE", "Authorize local-file discard"},
			{"Ignored files", "Warned, deleted without force"},
			{"d / m", "Blocked: main, current, locked"},
			{"m", "Move to unused path"},
			{"l", "Lock / unlock"},
			{"p", "Prune registrations only"},
		}},
		{"CONFIRM", [][2]string{
			{"tab, shift+tab", "Cycle controls; Cancel before action"},
			{"enter", "Activate; destructive default is Cancel"},
			{"r", "Recheck removal / prune"},
			{"pgup/dn", "Scroll details"},
			{"esc", "Cancel"},
		}},
		{"HELP", [][2]string{
			{"j/k, ↑/↓", "Scroll"},
			{"pgup/dn, ^u/d", "Page"},
			{"g/G, home/end", "First / last"},
			{"?, q, esc", "Close help"},
		}},
		{"SHELL", [][2]string{
			{"wt shell install", "Enable shell integration"},
			{"wt / wt tui", "Current-shell cd with integration"},
			{"wt switch", "Direct navigation"},
			{"wt pick", "Path on stdout"},
		}},
	}
	var lines []string
	keyWidth := min(18, max(12, m.width/3))
	widths := []int{keyWidth, max(1, m.width-keyWidth-3)}
	for _, section := range sections {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, m.section(section.title))
		for _, line := range wrappedRow([]string{"KEY", "ACTION"}, widths) {
			lines = append(lines, m.styles.muted.Render(line))
		}
		for _, row := range section.rows {
			lines = append(lines, wrappedRow(row[:], widths)...)
		}
	}
	return lines
}

func (m *model) helpView() string {
	body := m.helpLines()
	hints := compactHelpHints
	if m.width >= 54 {
		hints = helpNavigationHints
	}
	footer := m.keyFooter(hints)
	capacity := max(1, m.height-1-len(footer.lines))
	offset := min(max(0, m.helpScroll), max(0, len(body)-capacity))
	end := min(len(body), offset+capacity)
	lines := []string{m.styles.title.Render("wt / Help")}
	lines = append(lines, body[offset:end]...)
	for len(lines)+len(footer.lines) < m.height {
		lines = append(lines, "")
	}
	footer.lines[footer.divider] = m.footerRule(fmt.Sprintf("%d-%d/%d", offset+1, end, len(body)))
	divider := len(lines) + footer.divider
	lines = append(lines, footer.lines...)
	return m.fitView(lines, divider)
}
