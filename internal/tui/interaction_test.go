package tui

import (
	"context"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/liammackie/git-worktree/internal/worktree"
)

func interactionModel(t *testing.T) *model {
	t.Helper()
	m := newModel(context.Background(), nil)
	t.Cleanup(m.closeDialog)
	return m
}

func createInteractionModel(t *testing.T) *model {
	t.Helper()
	m := interactionModel(t)
	m.setDialog(&dialog{kind: createDialog})
	m.createInputs(branchMode, "")
	m.focusControl(modeControl)
	return m
}

func TestCreateControlsFollowVisibleOrder(t *testing.T) {
	m := createInteractionModel(t)
	d := m.dialog
	order := []int{modeControl, 0, 1, overrideControl, cancelControl, actionControl}
	for _, control := range order {
		if d.focus != control {
			t.Fatalf("forward focus = %d, want %d", d.focus, control)
		}
		m.updateDialog(tea.KeyMsg{Type: tea.KeyTab})
	}
	for i := len(order) - 1; i >= 0; i-- {
		m.updateDialog(tea.KeyMsg{Type: tea.KeyShiftTab})
		if d.focus != order[i] {
			t.Fatalf("backward focus = %d, want %d", d.focus, order[i])
		}
	}

	m.focusControl(overrideControl)
	m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter})
	m.updateDialog(tea.KeyMsg{Type: tea.KeyTab})
	if !d.optionsExpanded || d.focus != 2 || !d.inputs[2].Focused() {
		t.Fatal("enabling the override must insert its editable directory after the toggle")
	}
	d.inputs[2].SetValue("custom")
	m.updateDialog(tea.KeyMsg{Type: tea.KeyShiftTab})
	m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter})
	m.updateDialog(tea.KeyMsg{Type: tea.KeyTab})
	if d.optionsExpanded || d.inputs[2].Value() != "" || d.focus != cancelControl {
		t.Fatal("disabling the override must clear its effect and remove the directory from focus order")
	}

	d.refs = []worktree.Ref{{Name: "main"}}
	d.inputs[0].SetValue("main")
	m.focusControl(0)
	m.updateDialog(tea.KeyMsg{Type: tea.KeyTab})
	if d.focus != overrideControl {
		t.Fatal("existing branches must skip the hidden base input")
	}
	m.focusControl(modeControl)
	m.updateDialog(tea.KeyMsg{Type: tea.KeyRight})
	if d.mode != detachedMode || d.focus != modeControl {
		t.Fatal("arrows must change the focused mode without moving focus")
	}
	m.updateDialog(tea.KeyMsg{Type: tea.KeyTab})
	m.updateDialog(tea.KeyMsg{Type: tea.KeyTab})
	if d.focus != overrideControl {
		t.Fatal("detached mode must have no base input in its focus order")
	}
}

func TestTabNeverAcceptsHighlightedSuggestion(t *testing.T) {
	for _, key := range []tea.KeyType{tea.KeyTab, tea.KeyShiftTab} {
		t.Run(tea.KeyMsg{Type: key}.String(), func(t *testing.T) {
			m := createInteractionModel(t)
			d := m.dialog
			d.refs = []worktree.Ref{{Name: "feature"}}
			d.inputs[0].SetValue("fea")
			m.focusControl(0)
			m.updateDialog(tea.KeyMsg{Type: tea.KeyDown})
			if d.refIndex != 0 {
				t.Fatal("down must highlight a matching suggestion")
			}
			m.updateDialog(tea.KeyMsg{Type: key})
			if d.inputs[0].Value() != "fea" || d.focus == 0 || d.refIndex != -1 {
				t.Fatal("tab navigation must leave the typed value untouched and clear suggestion focus")
			}
		})
	}
}

func TestEnterAcceptsSuggestionThenSubmitsForm(t *testing.T) {
	m := createInteractionModel(t)
	d := m.dialog
	d.refs = []worktree.Ref{{Name: "feature"}}
	m.items = []worktree.Worktree{{Path: "/feature", Branch: "feature"}}
	d.inputs[0].SetValue("fea")
	m.focusControl(0)
	m.updateDialog(tea.KeyMsg{Type: tea.KeyDown})
	m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter})
	if m.dialog != d || d.focus != 0 || d.inputs[0].Value() != "feature" || d.refIndex != -1 {
		t.Fatal("enter must accept a highlighted suggestion without submitting or changing control focus")
	}
	m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter})
	if m.dialog.kind != existingDialog || m.dialog.parent != d || m.dialog.focus != cancelControl {
		t.Fatal("enter without a suggestion must submit the form and safely review an existing checkout")
	}
	m.updateDialog(tea.KeyMsg{Type: tea.KeyEscape})
	if m.dialog != d || d.focus != 0 || !d.inputs[0].Focused() {
		t.Fatal("escaping a nested review must restore the originating form control")
	}
}

func TestMoveAndLockUseTheSameFormControls(t *testing.T) {
	for _, kind := range []dialogKind{moveDialog, lockDialog} {
		m := interactionModel(t)
		open := func() {
			item := worktree.Worktree{Path: "/feature"}
			if kind == moveDialog {
				m.openMove(item)
			} else {
				m.openLock(item)
			}
		}
		open()
		m.updateDialog(tea.KeyMsg{Type: tea.KeyTab})
		if m.dialog.focus != cancelControl {
			t.Fatalf("dialog %d: the first button after the input must be Cancel", kind)
		}
		m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter})
		if m.dialog != nil || m.busy != "" {
			t.Fatalf("dialog %d: Cancel must dismiss without applying the form", kind)
		}
		open()
		m.dialog.inputs[0].SetValue("new-directory")
		m.dialog.destination = "/new-directory"
		m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter})
		if m.dialog.focus != 0 || m.busy == "" {
			t.Fatalf("dialog %d: Enter on an input must submit, not advance focus", kind)
		}
	}
}

func TestConfirmationsUseTabAndDefaultToCancel(t *testing.T) {
	for _, kind := range []dialogKind{removeDialog, pruneDialog, unlockDialog, existingDialog} {
		m := interactionModel(t)
		m.setDialog(&dialog{kind: kind, ready: true})
		for _, key := range []tea.KeyMsg{
			{Type: tea.KeyLeft}, {Type: tea.KeyRight},
			{Type: tea.KeyRunes, Runes: []rune("h")},
			{Type: tea.KeyRunes, Runes: []rune("l")},
		} {
			m.updateDialog(key)
			if m.dialog.focus != cancelControl {
				t.Fatalf("dialog %d: arrows and letters must not move button focus", kind)
			}
		}
		m.updateDialog(tea.KeyMsg{Type: tea.KeyTab})
		if m.dialog.focus != actionControl {
			t.Fatalf("dialog %d: tab must reach the primary action", kind)
		}
		m.updateDialog(tea.KeyMsg{Type: tea.KeyShiftTab})
		m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter})
		if m.dialog != nil || m.busy != "" {
			t.Fatalf("dialog %d: cancel must dismiss without starting an operation", kind)
		}
	}
}

func TestAsyncReadinessCannotAuthorizeDestruction(t *testing.T) {
	for _, kind := range []dialogKind{removeDialog, pruneDialog} {
		m := interactionModel(t)
		m.setDialog(&dialog{kind: kind, checking: true, checkVersion: 2})
		d := m.dialog
		m.updateDialog(tea.KeyMsg{Type: tea.KeyTab})
		if cmd := m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil || m.busy != "" {
			t.Fatal("checking status must not authorize an operation")
		}
		if kind == removeDialog {
			m.receiveRemoval(removalMsg{id: d.id, version: 2, target: worktree.Worktree{Path: "/feature"}})
		} else {
			m.Update(pruneMsg{id: d.id, version: 2, entries: []worktree.PruneEntry{{Prune: true}}})
		}
		if !d.ready || d.focus != cancelControl {
			t.Fatal("async readiness must return to cancel rather than arm a previously disabled action")
		}
		m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter})
		if m.dialog != nil || m.busy != "" {
			t.Fatal("enter after readiness must cancel until the user explicitly selects the action")
		}
	}
}

func TestRemovalDecisionSeparatesIgnoredFromDirty(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status worktree.Status
		force  bool
	}{
		{name: "clean"},
		{name: "ignored only", status: worktree.Status{Ignored: 3}},
		{name: "tracked and ignored", status: worktree.Status{Unstaged: 1, Ignored: 3}, force: true},
		{name: "untracked", status: worktree.Status{Untracked: 1}, force: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := interactionModel(t)
			m.setDialog(&dialog{kind: removeDialog, checking: true})
			d := m.dialog
			m.receiveRemoval(removalMsg{id: d.id, target: worktree.Worktree{Path: "/feature"}, status: tc.status})
			m.updateDialog(tea.KeyMsg{Type: tea.KeyTab})
			m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter})
			if tc.force {
				if d.kind != forceDialog || d.focus != cancelControl || m.busy != "" {
					t.Fatal("dirty files must open typed confirmation with cancel focused, without removing")
				}
			} else if d.kind != removeDialog || m.busy == "" {
				t.Fatal("clean and ignored-only checkouts must use ordinary removal, not typed force")
			}
		})
	}
}

func TestUnknownRemovalAndInexactForceStayBlocked(t *testing.T) {
	m := interactionModel(t)
	m.setDialog(&dialog{kind: removeDialog})
	d := m.dialog
	m.receiveRemoval(removalMsg{id: d.id, status: worktree.Status{Error: "inspection failed", Ignored: 2}})
	m.updateDialog(tea.KeyMsg{Type: tea.KeyTab})
	if m.actionEnabled() || m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter}) != nil || m.busy != "" {
		t.Fatal("unknown status must block even ordinary removal")
	}
	m.receiveRemoval(removalMsg{id: d.id, status: worktree.Status{Untracked: 1}})
	m.focusControl(actionControl)
	m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter})
	m.updateDialog(tea.KeyMsg{Type: tea.KeyShiftTab})
	if d.focus != 0 {
		t.Fatal("reverse tab from force cancel must reach the confirmation input")
	}
	d.inputs[0].SetValue("remove")
	if m.actionEnabled() || m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter}) != nil || m.busy != "" {
		t.Fatal("an inexact confirmation must not authorize discarding files")
	}
	d.inputs[0].SetValue("REMOVE")
	m.updateDialog(tea.KeyMsg{Type: tea.KeyEnter})
	if m.busy == "" {
		t.Fatal("exact typed confirmation must permit form submission from the input")
	}
}

func TestBrowseTabRetainsFilterAndEscapeRestoresIt(t *testing.T) {
	m := interactionModel(t)
	m.items = []worktree.Worktree{{Path: "/main", Branch: "main"}, {Path: "/feature", Branch: "feature"}}
	m.rebuildVisible("")
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("feat")})
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.filtering || m.filter.Focused() || m.selectedPath() != "/feature" || m.filter.Value() != "feat" {
		t.Fatal("tab to the list must preserve the edited filter and matching selection")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if !m.filtering || m.filter.Value() != "featq" {
		t.Fatal("browse shortcuts must remain ordinary text while the filter is focused")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEscape})
	if m.filtering || m.filter.Value() != "feat" || m.selectedPath() != "/feature" {
		t.Fatal("escape must restore the filter from before this focus session")
	}
}

func TestCreateTextCursorKeysDoNotSwitchMode(t *testing.T) {
	m := createInteractionModel(t)
	d := m.dialog
	m.focusControl(0)
	d.inputs[0].SetValue("one two")
	d.inputs[0].CursorEnd()
	m.updateDialog(tea.KeyMsg{Type: tea.KeyCtrlLeft})
	if d.mode != branchMode || d.focus != 0 || d.inputs[0].Position() >= len("one two") {
		t.Fatal("ctrl+left must navigate the text rather than change create mode")
	}
	m.updateDialog(tea.KeyMsg{Type: tea.KeyCtrlRight})
	if d.mode != branchMode || d.focus != 0 || d.inputs[0].Position() != len("one two") {
		t.Fatal("ctrl+right must preserve the mode and move the text cursor")
	}
}
