package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/liam-mackie/git-worktree/internal/worktree"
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
	tty, err := terminalInput()
	if err != nil {
		return "", fmt.Errorf("open interactive terminal: %w; run wt switch in a terminal, or pass an explicit worktree target", err)
	}
	// A Windows console read cannot be canceled: closing the handle under
	// Bubble Tea's reader would wait for one more key press before returning.
	if runtime.GOOS != "windows" {
		defer tty.Close()
	}
	if !term.IsTerminal(int(tty.Fd())) || !term.IsTerminal(int(os.Stderr.Fd())) {
		return "", errors.New("the worktree picker requires a controlling terminal and terminal stderr; leave stderr attached to the terminal, or pass an explicit worktree target")
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := newPicker(ctx, service, newStyles(lipgloss.NewRenderer(os.Stderr)))
	if width, height, sizeErr := term.GetSize(int(os.Stderr.Fd())); sizeErr == nil {
		m.resize(width, height)
	}
	_, err = tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(tty), tea.WithOutput(os.Stderr), tea.WithAltScreen()).Run()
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

// terminalInput is the keyboard, even while a shell wrapper captures stdout.
func terminalInput() (*os.File, error) {
	if runtime.GOOS != "windows" {
		return os.OpenFile("/dev/tty", os.O_RDWR, 0)
	}
	// Bubble Tea reads console events, including resizes, only from the
	// process's own stdin. CONIN$ still supplies keys when stdin is redirected.
	if term.IsTerminal(int(os.Stdin.Fd())) {
		return os.Stdin, nil
	}
	return os.OpenFile("CONIN$", os.O_RDWR, 0)
}

type styles struct {
	normal   lipgloss.Style
	title    lipgloss.Style
	muted    lipgloss.Style
	selected lipgloss.Style
	danger   lipgloss.Style
	success  lipgloss.Style
	border   lipgloss.Style
}

// The renderer belongs to stderr: capability detection and all styling stay
// off the captured stdout channel that carries the selected, unescaped path.
func newStyles(renderer *lipgloss.Renderer) styles {
	base := renderer.NewStyle().Foreground(lipgloss.Color("#cad3f5")).Background(lipgloss.Color("#24273a"))
	return styles{
		normal:   base,
		title:    base.Bold(true),
		muted:    base.Foreground(lipgloss.Color("#939ab7")),
		selected: base.Bold(true).Foreground(lipgloss.Color("#24273a")).Background(lipgloss.Color("#b7bdf8")),
		danger:   base.Foreground(lipgloss.Color("#ed8796")),
		success:  base.Foreground(lipgloss.Color("#a6da95")),
		border:   base.Foreground(lipgloss.Color("#5b6078")),
	}
}

// Long paths wrap at either platform's separator.
const pathBreaks = `/\`

func printableInput(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsFunc(value, func(r rune) bool { return !unicode.IsPrint(r) })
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

func cell(value string, width int) string {
	value = ansi.Truncate(value, max(0, width), "…")
	return value + strings.Repeat(" ", max(0, width-ansi.StringWidth(value)))
}
