package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// PrunePreview enriches Git's dry-run report without changing registrations or
// checkout contents. Only that report determines which entries will be pruned.
func (s *Service) PrunePreview(ctx context.Context) ([]PruneEntry, error) {
	report, err := s.Prune(ctx, false)
	if err != nil {
		return nil, err
	}
	root := filepath.Join(s.commonDir, "worktrees")
	registrations, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read worktree registrations for prune preview: %w", err)
	}
	candidates, err := parsePruneReport(report, registrations)
	if err != nil {
		return nil, fmt.Errorf("%w; inspect 'git worktree prune --dry-run --verbose --expire now', then refresh the preview", err)
	}

	var entries []PruneEntry
	for _, registration := range registrations {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id := registration.Name()
		directory := filepath.Join(root, id)
		lockPath := filepath.Join(directory, "locked")
		_, lockErr := os.Lstat(lockPath)
		locked := lockErr == nil
		if lockErr != nil && !errors.Is(lockErr, os.ErrNotExist) && !errors.Is(lockErr, syscall.ENOTDIR) {
			return nil, fmt.Errorf("inspect worktree lock %q: %w", id, lockErr)
		}
		reason, prune := candidates[id]
		if !prune && !locked {
			continue
		}
		if prune && locked {
			return nil, fmt.Errorf("worktree registration %q became locked; refresh the prune preview", id)
		}
		path, err := pruneCheckoutPath(directory)
		if err != nil {
			return nil, fmt.Errorf("resolve checkout for registration %q: %w; refresh the prune preview", id, err)
		}
		if locked {
			data, err := os.ReadFile(lockPath)
			if err != nil {
				return nil, fmt.Errorf("read worktree lock %q: %w", id, err)
			}
			reason = strings.Trim(string(data), " \t\n\r\v\f")
			if reason == "" {
				reason = "locked"
			}
		}
		entries = append(entries, PruneEntry{ID: id, Path: path, Reason: reason, Prune: prune, Locked: locked})
	}
	if len(entries) == 0 {
		return nil, nil
	}

	output, err := runGit(ctx, s.Directory, false, "worktree", "list", "--porcelain", "-z", "--expire", "now")
	if err != nil {
		return nil, err
	}
	trees, err := parseInventory(output)
	if err != nil {
		return nil, err
	}
	byPath := make(map[string]*Worktree, len(trees)-1)
	for i := 1; i < len(trees); i++ {
		path, err := absolutePath(s.Directory, trees[i].Path)
		if err != nil {
			return nil, err
		}
		if _, exists := byPath[path]; exists {
			// Duplicate registrations can share a checkout but name different
			// branches. Their own HEAD, not an arbitrary inventory row, wins.
			byPath[path] = nil
		} else {
			byPath[path] = &trees[i]
		}
	}
	for i := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entry := &entries[i]
		if tree := byPath[entry.Path]; tree != nil {
			if tree.Locked != entry.Locked {
				return nil, fmt.Errorf("worktree lock %q changed; refresh the prune preview", entry.ID)
			}
			entry.Branch = tree.Branch
		} else {
			entry.Branch = pruneHeadBranch(filepath.Join(root, entry.ID))
		}
	}
	return entries, nil
}

func parsePruneReport(report string, registrations []os.DirEntry) (map[string]string, error) {
	ids := make(map[string]bool, len(registrations))
	maxIDLength := 0
	for _, registration := range registrations {
		id := registration.Name()
		ids[id] = true
		maxIDLength = max(maxIDLength, len(id))
	}
	candidates := make(map[string]string)
	for report != "" {
		rest, ok := strings.CutPrefix(report, "Removing worktrees/")
		if !ok {
			return nil, fmt.Errorf("unrecognized Git prune report %q", report)
		}
		// IDs may contain colons, spaces, and newlines. Match complete known
		// names before treating a colon or newline as a report delimiter.
		prefix := rest[:min(len(rest), maxIDLength+2)]
		id := ""
		for offset := 0; offset < len(prefix); {
			index := strings.Index(prefix[offset:], ": ")
			if index < 0 {
				break
			}
			index += offset
			if name := prefix[:index]; ids[name] {
				if id != "" {
					return nil, fmt.Errorf("ambiguous Git prune registration IDs %q and %q", id, name)
				}
				id = name
			}
			offset = index + 2
		}
		if id == "" {
			return nil, fmt.Errorf("Git prune report has no matching registration: %q", report)
		}
		reason, remaining, terminated := strings.Cut(rest[len(id)+2:], "\n")
		if !terminated || reason == "" {
			return nil, fmt.Errorf("invalid Git prune reason for registration %q", id)
		}
		if _, duplicate := candidates[id]; duplicate {
			return nil, fmt.Errorf("Git prune reported registration %q more than once", id)
		}
		candidates[id] = reason
		report = remaining
	}
	return candidates, nil
}

func pruneCheckoutPath(directory string) (string, error) {
	data, err := os.ReadFile(filepath.Join(directory, "gitdir"))
	if err != nil {
		// Missing, unreadable, and non-directory registrations are native
		// prune candidates too; none provides a recoverable checkout path.
		return "", nil
	}
	gitdir := strings.TrimRight(string(data), "\r\n")
	if strings.IndexByte(gitdir, 0) >= 0 || (gitdir != ".git" && !strings.HasSuffix(filepath.ToSlash(gitdir), "/.git")) {
		return "", nil
	}
	path := filepath.Dir(gitdir)
	if filepath.IsAbs(path) {
		return absolutePath("", path)
	}
	// Relative gitdir back-pointers are anchored at the physical registration
	// directory, not the caller's working directory or a checkout basename.
	base, err := canonicalPath("", directory)
	if err != nil {
		return "", err
	}
	return canonicalPath(base, path)
}

func pruneHeadBranch(directory string) string {
	data, err := os.ReadFile(filepath.Join(directory, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimRight(string(data), "\r\n")
	branch, ok := strings.CutPrefix(head, "ref: refs/heads/")
	if !ok || strings.ContainsFunc(branch, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return ""
	}
	return branch
}
