package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/x/ansi"
)

type footer struct {
	lines   []string
	divider int
}

func hint(label, description string, keys ...string) key.Binding {
	return key.NewBinding(key.WithKeys(keys...), key.WithHelp(label, description))
}

var (
	moveHint     = hint("↑↓/jk", "move", "j", "k", "up", "down")
	selectHint   = hint("enter", "select", "enter")
	filterHint   = hint("/", "filter", "/")
	newHint      = hint("n", "add", "n")
	removeHint   = hint("d", "remove", "d")
	moveTreeHint = hint("m", "move", "m")
	lockHint     = hint("l", "lock", "l")
	pruneHint    = hint("p", "prune", "p")
	refreshHint  = hint("r", "refresh", "r")
	helpHint     = hint("?", "help", "?")
	quitHint     = hint("q", "quit", "q", "esc")
	focusHint    = hint("tab/shift+tab", "focus", "tab", "shift+tab")
	activateHint = hint("enter", "activate", "enter")
	submitHint   = hint("enter", "submit", "enter")
	acceptHint   = hint("enter", "accept ref", "enter")
	cancelHint   = hint("esc", "back", "esc")

	browseNavigationHints  = []key.Binding{focusHint, moveHint, filterHint, selectHint}
	browseManagementHints  = []key.Binding{newHint, removeHint, moveTreeHint, lockHint, pruneHint, refreshHint, helpHint, quitHint}
	mediumNavigationHints  = []key.Binding{focusHint, moveHint, selectHint}
	mediumManagementHints  = []key.Binding{newHint, removeHint, moveTreeHint, lockHint, pruneHint, helpHint, quitHint}
	compactNavigationHints = []key.Binding{focusHint, selectHint}
	compactManagementHints = []key.Binding{newHint, helpHint, quitHint}
	minimalBrowseHints     = []key.Binding{focusHint, selectHint, quitHint}
	interruptHints         = []key.Binding{hint("ctrl+c", "cancel", "ctrl+c")}
	filterHints            = []key.Binding{focusHint, selectHint, cancelHint}
	focusHints             = []key.Binding{focusHint}
	suggestionHints        = []key.Binding{hint("↑↓", "suggestions", "up", "down")}
	choiceHints            = []key.Binding{hint("←→/↑↓", "change choice", "left", "right", "up", "down")}
	helpNavigationHints    = []key.Binding{hint("j/k", "scroll", "j", "k", "up", "down"), hint("pgup/dn", "page", "pgup", "pgdown"), hint("?/esc", "back", "?", "esc", "q")}
	compactHelpHints       = []key.Binding{hint("j/k", "scroll", "j", "k", "up", "down"), hint("?/esc", "back", "?", "esc", "q")}
)

// Keep complete bindings together and wrap, rather than silently dropping the
// final controls in a narrow terminal.
func (m *model) keyFooter(groups ...[]key.Binding) footer {
	view := footer{lines: make([]string, 1, len(groups)+1)}
	view.lines[0] = m.footerRule("")
	helper := m.styles.hints
	helper.Width = 0
	for _, group := range groups {
		var row []key.Binding
		width := 0
		for _, binding := range group {
			size := ansi.StringWidth(helper.ShortHelpView([]key.Binding{binding}))
			separator := 0
			if len(row) > 0 {
				separator = ansi.StringWidth(helper.ShortSeparator)
			}
			if len(row) > 0 && width+separator+size > m.width {
				view.lines = append(view.lines, m.styles.keys.Width(m.width).Render(helper.ShortHelpView(row)))
				row, width, separator = nil, 0, 0
			}
			row = append(row, binding)
			width += separator + size
		}
		if len(row) > 0 {
			view.lines = append(view.lines, m.styles.keys.Width(m.width).Render(helper.ShortHelpView(row)))
		}
	}
	return view
}

func (m *model) footerRule(detail string) string {
	label := " Keybindings "
	if m.width < 60 {
		label = " Keys "
	}
	if detail != "" {
		detail = " " + ansi.Truncate(detail, max(0, m.width-ansi.StringWidth(label)-3), "…") + " "
	}
	padding := max(0, m.width-1-ansi.StringWidth(label)-ansi.StringWidth(detail))
	return m.styles.border.Render("─" + label + strings.Repeat("─", padding) + detail)
}
