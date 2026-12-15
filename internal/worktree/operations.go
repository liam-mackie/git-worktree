package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Create creates an explicitly named local branch without changing existing refs.
func (s *Service) Create(ctx context.Context, branch, from, path string) (string, error) {
	return s.create(ctx, branch, from, path, false)
}

func (s *Service) create(ctx context.Context, branch, from, path string, track bool) (string, error) {
	branch, err := s.branchName(ctx, branch)
	if err != nil {
		return "", err
	}
	// Git creates -b branches before checking the worktree destination. Do the
	// filesystem and registration checks first so a collision creates neither.
	destination, err := s.destination(ctx, branch, path)
	if err != nil {
		return "", err
	}
	exists, err := s.branchExists(ctx, branch)
	if err != nil {
		return "", err
	}
	if exists {
		return "", fmt.Errorf("local branch %q already exists; use 'wt add' or switch to its existing worktree", branch)
	}
	trees, err := s.Inventory(ctx)
	if err != nil {
		return "", err
	}
	for _, tree := range trees {
		// An unborn branch has no refs/heads entry yet, but still belongs to
		// its checkout and must not be created underneath that checkout.
		if tree.Branch == branch {
			return "", fmt.Errorf("branch %q is already assigned to worktree %q; choose a new branch name", branch, tree.Path)
		}
	}
	if from == "" {
		from = "HEAD"
	}
	if _, err := s.commit(ctx, from); err != nil {
		return "", err
	}
	// Keeping the verified spelling allows Git's normal upstream configuration
	// when --from names a remote-tracking branch; no fetching or resetting occurs.
	args := []string{"worktree", "add", "--no-guess-remote"}
	if track {
		args = append(args, "--track")
	}
	args = append(args, "-b", branch, "--", destination, from)
	if _, err := runGit(ctx, s.Directory, false, args...); err != nil {
		return "", fmt.Errorf("create worktree for %q: %w", branch, err)
	}
	return destination, s.provision(ctx, destination, branch)
}

// Track creates a local tracking branch for an explicit remote-tracking ref.
// Existing local branches are never reset or silently substituted.
func (s *Service) Track(ctx context.Context, remote, path string) (string, error) {
	name := strings.TrimPrefix(remote, "refs/remotes/")
	refs, err := s.Refs(ctx)
	if err != nil {
		return "", err
	}
	for _, ref := range refs {
		if !ref.Remote || ref.Name != name {
			continue
		}
		if ref.LocalName == "" {
			return "", fmt.Errorf("remote ref %q has no configured remote; use a new branch with an explicit starting ref instead", name)
		}
		return s.create(ctx, ref.LocalName, "refs/remotes/"+ref.Name, path, true)
	}
	return "", fmt.Errorf("remote branch %q is not available locally; fetch it with Git first", name)
}

func (s *Service) Add(ctx context.Context, ref, path string, detach bool) (string, error) {
	name := ref
	var checkout string
	var err error
	if detach {
		checkout, err = s.commit(ctx, ref)
		if err != nil {
			return "", err
		}
	} else {
		name, err = s.branchName(ctx, ref)
		if err != nil {
			return "", err
		}
		exists, err := s.branchExists(ctx, name)
		if err != nil {
			return "", err
		}
		if !exists {
			return "", fmt.Errorf("local branch %q does not exist; use 'wt new <branch> --from <ref>' or 'wt add --detach <ref>' (no fetch is performed)", name)
		}
		if _, err := s.commit(ctx, "refs/heads/"+name); err != nil {
			return "", err
		}
		checkout = name
	}
	destination, err := s.destination(ctx, name, path)
	if err != nil {
		return "", err
	}
	args := []string{"worktree", "add", "--no-guess-remote"}
	if detach {
		args = append(args, "--detach")
	}
	args = append(args, "--", destination, checkout)
	if _, err := runGit(ctx, s.Directory, false, args...); err != nil {
		return "", fmt.Errorf("add worktree for %q: %w", ref, err)
	}
	return destination, s.provision(ctx, destination, name)
}

func protectedWorktree(tree Worktree, action string) error {
	switch {
	case tree.Main:
		return fmt.Errorf("cannot %s the main worktree %q", action, tree.Path)
	case tree.Bare:
		return fmt.Errorf("cannot %s bare repository %q as a linked worktree", action, tree.Path)
	case tree.Current:
		return fmt.Errorf("cannot %s worktree %q containing the invocation directory or current working directory; change directories first", action, tree.Path)
	case tree.Locked:
		if tree.LockReason != "" {
			return fmt.Errorf("cannot %s locked worktree %q (%s); unlock it first", action, tree.Path, tree.LockReason)
		}
		return fmt.Errorf("cannot %s locked worktree %q; unlock it first", action, tree.Path)
	}
	return nil
}

// Remove removes a linked worktree and, when asked, deletes its branch as
// well. The worktree it resolved is returned so a caller can report the
// deleted branch's last commit.
func (s *Service) Remove(ctx context.Context, target string, force, deleteBranch bool) (Worktree, error) {
	tree, err := s.Resolve(ctx, target)
	if err != nil {
		return Worktree{}, err
	}
	return tree, s.remove(ctx, tree, force, deleteBranch)
}

// Removal is one worktree's outcome in RemoveGone.
type Removal struct {
	Worktree Worktree
	Err      error // why it, or its branch, was kept; nil once removal is complete
}

// RemoveGone removes every linked worktree whose branch tracks an upstream
// that no longer exists, each under Remove's own protections. Nothing is
// fetched, so only upstreams already pruned from this repository count.
func (s *Service) RemoveGone(ctx context.Context, force, deleteBranch bool) ([]Removal, error) {
	output, err := runGit(ctx, s.Directory, false, "for-each-ref", "--format=%(refname)%00%(upstream:track,nobracket)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	gone := make(map[string]bool)
	for line := range strings.Lines(string(output)) {
		name, track, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\x00")
		if !ok {
			return nil, errors.New("Git returned invalid branch tracking data")
		}
		if track == "gone" {
			gone[strings.TrimPrefix(name, "refs/heads/")] = true
		}
	}
	trees, err := s.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	var removals []Removal
	for _, tree := range trees {
		// The main checkout can never be removed, so it is not reported as kept.
		if tree.Main || tree.Bare || !gone[tree.Branch] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return removals, err
		}
		removals = append(removals, Removal{Worktree: tree, Err: s.remove(ctx, tree, force, deleteBranch)})
	}
	return removals, nil
}

func (s *Service) remove(ctx context.Context, tree Worktree, force, deleteBranch bool) error {
	if err := protectedWorktree(tree, "remove"); err != nil {
		return err
	}
	status := s.Inspect(ctx, tree.Path)
	if err := ctx.Err(); err != nil {
		return err
	}
	if status.Error != "" {
		return fmt.Errorf("cannot remove %q because its status is unknown, even with --force: %s; restore the checkout or explicitly prune a stale registration", tree.Path, status.Error)
	}
	if status.Dirty() && !force {
		return fmt.Errorf("worktree %q has local changes (%d staged, %d unstaged, %d untracked, %d ignored); commit or save them, or use --force to discard all local files", tree.Path, status.Staged, status.Unstaged, status.Untracked, status.Ignored)
	}
	args := []string{"worktree", "remove"}
	if force {
		// One --force never overrides Git's worktree lock protection.
		args = append(args, "--force")
	}
	args = append(args, "--", tree.Path)
	if _, err := runGit(ctx, s.Directory, false, args...); err != nil {
		return err
	}
	// A nested layout leaves release/ behind once release/2020.4 is gone, and
	// an empty one would block a later branch called release. The worktree is
	// recognised by its surviving parent, since Git may have registered it
	// under another spelling of the same folder, such as a substituted drive.
	if expected, err := s.PlannedPath(tree.Branch); err == nil && strings.HasSuffix(s.template(), "{branch-path}") &&
		filepath.Base(expected) == filepath.Base(tree.Path) && samePath(filepath.Dir(expected), filepath.Dir(tree.Path)) {
		parent := tree.Path
		for range strings.Count(tree.Branch, "/") {
			parent = filepath.Dir(parent)
			if os.Remove(parent) != nil {
				break
			}
		}
	}
	if deleteBranch && tree.Branch != "" {
		// Git deletes a branch only once its upstream, or else HEAD, contains
		// it. A deleted upstream can vouch for nothing, and a squash merge
		// leaves the branch outside every other one, so there the deletion is
		// forced. Anywhere else Git's own check decides.
		mode := "-d"
		if status.Gone {
			mode = "-D"
		}
		if _, err := runGit(ctx, s.Directory, false, "branch", mode, "--", tree.Branch); err != nil {
			return fmt.Errorf("removed worktree %q, but kept its branch %q: %w", tree.Path, tree.Branch, err)
		}
	}
	return nil
}

func (s *Service) Move(ctx context.Context, target, path string) (string, error) {
	tree, err := s.Resolve(ctx, target)
	if err != nil {
		return "", err
	}
	if err := protectedWorktree(tree, "move"); err != nil {
		return "", err
	}
	if path == "" {
		return "", errors.New("a move destination is required")
	}
	destination, err := s.availableDestination(ctx, path)
	if err != nil {
		return "", err
	}
	// Native move preserves dirty files and updates Git's registrations. Its
	// submodule and filesystem restrictions remain authoritative.
	if _, err := runGit(ctx, s.Directory, false, "worktree", "move", "--", tree.Path, destination); err != nil {
		return "", fmt.Errorf("move worktree %q to %q: %w", tree.Path, destination, err)
	}
	return destination, nil
}

func (s *Service) Lock(ctx context.Context, target, reason string) error {
	if strings.IndexByte(reason, 0) >= 0 {
		return errors.New("a worktree lock reason cannot contain NUL")
	}
	tree, err := s.Resolve(ctx, target)
	if err != nil {
		return err
	}
	if tree.Main || tree.Bare {
		return fmt.Errorf("only linked worktrees can be locked; %q is the main or bare repository", tree.Path)
	}
	args := []string{"worktree", "lock"}
	if reason != "" {
		args = append(args, "--reason="+reason)
	}
	args = append(args, "--", tree.Path)
	_, err = runGit(ctx, s.Directory, false, args...)
	return err
}

func (s *Service) Unlock(ctx context.Context, target string) error {
	tree, err := s.Resolve(ctx, target)
	if err != nil {
		return err
	}
	if tree.Main || tree.Bare {
		return fmt.Errorf("only linked worktrees can be unlocked; %q is the main or bare repository", tree.Path)
	}
	_, err = runGit(ctx, s.Directory, false, "worktree", "unlock", "--", tree.Path)
	return err
}

func (s *Service) Prune(ctx context.Context, apply bool) (string, error) {
	args := []string{"worktree", "prune", "--verbose", "--expire", "now"}
	if !apply {
		args = append(args, "--dry-run")
	}
	output, err := runGit(ctx, s.Directory, true, args...)
	if err != nil {
		return "", err
	}
	if len(output) == 0 {
		return "", nil
	}
	text := string(output)
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text, nil
}
