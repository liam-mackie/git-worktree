package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func absolutePath(directory, path string) (string, error) {
	if path == "" || strings.IndexByte(path, 0) >= 0 {
		return "", fmt.Errorf("invalid empty or NUL-containing path %q", path)
	}
	if !filepath.IsAbs(path) {
		if directory == "" {
			var err error
			directory, err = os.Getwd()
			if err != nil {
				return "", fmt.Errorf("determine current directory: %w", err)
			}
		}
		path = filepath.Join(directory, path)
	}
	return filepath.Abs(path)
}

// canonicalPath resolves existing ancestors too, so missing worktrees and new
// destinations retain the same identity when reached through a symlink.
func canonicalPath(directory, path string) (string, error) {
	absolute, err := absolutePath(directory, path)
	if err != nil {
		return "", err
	}
	return canonicalMissingPath(absolute, 0)
}

func canonicalMissingPath(path string, links int) (string, error) {
	probe := path
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(probe)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("resolve path %q: %w", path, err)
		}
		info, statErr := os.Lstat(probe)
		if statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			if links >= 40 {
				return "", fmt.Errorf("too many symbolic links resolving %q", path)
			}
			target, readErr := os.Readlink(probe)
			if readErr != nil {
				return "", fmt.Errorf("read symbolic link %q: %w", probe, readErr)
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(probe), target)
			}
			resolved, resolveErr := canonicalMissingPath(target, links+1)
			if resolveErr != nil {
				return "", resolveErr
			}
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return "", fmt.Errorf("inspect path %q: %w", probe, statErr)
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return "", fmt.Errorf("resolve path %q: %w", path, err)
		}
		missing = append(missing, filepath.Base(probe))
		probe = parent
	}
}

func samePath(a, b string) bool {
	if a == b {
		return true
	}
	aInfo, aErr := os.Stat(a)
	bInfo, bErr := os.Stat(b)
	return aErr == nil && bErr == nil && os.SameFile(aInfo, bInfo)
}

func directoryContains(directory, path string) bool {
	relative, err := filepath.Rel(directory, path)
	if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative) {
		return true
	}
	// File identity also handles differently-cased spellings on a
	// case-insensitive filesystem; string prefixes alone are not protection.
	root, err := os.Stat(directory)
	if err != nil {
		return false
	}
	for {
		info, statErr := os.Stat(path)
		if statErr == nil && os.SameFile(root, info) {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

// Destination previews exactly the path used by Create and Add. Neither parent
// directories nor branches are created by this method.
func (s *Service) Destination(ctx context.Context, ref, path string, detach bool) (string, error) {
	if detach {
		if err := revisionInput(ref); err != nil {
			return "", err
		}
	} else {
		var err error
		ref, err = s.branchName(ctx, ref)
		if err != nil {
			return "", err
		}
	}
	return s.destination(ctx, ref, path)
}

func (s *Service) destination(ctx context.Context, ref, path string) (string, error) {
	if path == "" {
		name, err := directorySlug(ref)
		if err != nil {
			return "", err
		}
		path = filepath.Join(s.Root, name)
	}
	return s.availableDestination(ctx, path)
}

func directorySlug(ref string) (string, error) {
	var name strings.Builder
	name.Grow(len(ref))
	for _, char := range ref {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9', char == '.', char == '_', char == '-':
			name.WriteRune(char)
		default:
			name.WriteByte('-')
		}
	}
	slug := strings.Trim(name.String(), ".-")
	if slug == "" {
		return "", fmt.Errorf("cannot generate a safe directory name for %q; specify --path", ref)
	}
	return slug, nil
}

func (s *Service) availableDestination(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	absolute, err := absolutePath(s.Directory, path)
	if err != nil {
		return "", err
	}
	// Lstat deliberately rejects even empty directories and dangling symlinks.
	if _, err := os.Lstat(absolute); err == nil {
		return "", fmt.Errorf("destination %q already exists; choose a different path", absolute)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect destination %q: %w", absolute, err)
	}
	destination, err := canonicalPath(s.Directory, absolute)
	if err != nil {
		return "", err
	}
	if destination != absolute {
		if _, err := os.Lstat(destination); err == nil {
			return "", fmt.Errorf("destination %q already exists; choose a different path", destination)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("inspect destination %q: %w", destination, err)
		}
	}
	trees, err := s.Inventory(ctx)
	if err != nil {
		return "", err
	}
	for _, tree := range trees {
		if samePath(destination, tree.Path) {
			return "", fmt.Errorf("destination %q is already registered as a worktree; choose another path or explicitly prune its stale registration", destination)
		}
	}
	return destination, nil
}
