package tui

import (
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/liammackie/git-worktree/internal/worktree"
)

func TestBranchPickerMatchesRemoteBranches(t *testing.T) {
	input := textinput.New()
	input.SetValue("origin/fea")
	d := dialog{
		kind: createDialog, mode: branchMode,
		inputs: []textinput.Model{input},
		refs: []worktree.Ref{
			{Name: "main"},
			{Name: "feature"},
			{Name: "origin/feature", Remote: true, LocalName: "feature"},
			{Name: "upstream/feature", Remote: true, LocalName: "feature"},
		},
	}
	matches := d.matchingRefs()
	if len(matches) != 1 || matches[0].Name != "origin/feature" || !matches[0].Remote {
		t.Fatalf("branch suggestions must include matching remote refs without unrelated local or remote branches: %#v", matches)
	}
}
