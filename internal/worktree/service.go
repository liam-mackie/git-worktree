package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Service operates on Git's own worktree registrations. Directory is the
// invocation directory; MainPath and Root are shared by every linked checkout.
type Service struct {
	Directory string
	MainPath  string
	Root      string
	commonDir string
}

func Open(ctx context.Context, directory string) (*Service, error) {
	if directory == "" {
		directory = "."
	}
	directory, err := canonicalPath("", directory)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(directory)
	if err != nil {
		return nil, fmt.Errorf("open repository directory %q: %w", directory, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("repository directory %q is not a directory", directory)
	}
	common, err := gitPath(ctx, directory, "--git-common-dir")
	if err != nil {
		return nil, fmt.Errorf("open Git repository in %q: %w", directory, err)
	}
	s := &Service{Directory: directory, commonDir: common}
	trees, err := s.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	// Git lists the main checkout (or bare repository) first. In particular,
	// the main path is not inferred by stripping .git from the common directory.
	s.MainPath = trees[0].Path
	root := s.MainPath + ".worktrees"
	configured, err := runGit(ctx, directory, false, "config", "--local", "--null", "--get", "wt.root")
	if err != nil && !gitExitCode(err, 1) {
		return nil, fmt.Errorf("read repository wt.root setting: %w", err)
	}
	if err == nil {
		if len(configured) == 0 || configured[len(configured)-1] != 0 {
			return nil, errors.New("Git returned an invalid wt.root setting")
		}
		root = string(configured[:len(configured)-1])
		if root == "" {
			return nil, errors.New("wt.root is empty; set a directory with 'git config --local wt.root <path>' or unset the setting")
		}
	}
	s.Root, err = canonicalPath(s.MainPath, root)
	if err != nil {
		return nil, fmt.Errorf("resolve worktree root: %w", err)
	}
	return s, nil
}

// Inventory reads registration metadata without scanning worktree contents.
// Current protects both -C and the process's real working directory.
func (s *Service) Inventory(ctx context.Context) ([]Worktree, error) {
	output, err := runGit(ctx, s.Directory, false, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	trees, err := parseInventory(output)
	if err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("determine current directory for worktree protection: %w", err)
	}
	cwd, err = canonicalPath("", cwd)
	if err != nil {
		return nil, err
	}
	for i := range trees {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tree := &trees[i]
		tree.Path, err = canonicalPath(s.Directory, tree.Path)
		if err != nil {
			return nil, fmt.Errorf("resolve registered worktree path: %w", err)
		}
		tree.Main = i == 0
		tree.Current = directoryContains(tree.Path, s.Directory) || directoryContains(tree.Path, cwd)
		info, statErr := os.Stat(tree.Path)
		switch {
		case errors.Is(statErr, os.ErrNotExist):
			tree.Missing = true
			tree.Status.Error = "worktree directory is missing; restore it or explicitly prune its registration"
		case statErr != nil:
			tree.Status.Error = fmt.Sprintf("cannot inspect worktree directory: %v", statErr)
		case !info.IsDir():
			tree.Missing = true
			tree.Status.Error = "registered worktree path is not a directory"
		}
	}
	return trees, nil
}

func parseInventory(data []byte) ([]Worktree, error) {
	var trees []Worktree
	var tree Worktree
	for len(data) > 0 {
		end := bytes.IndexByte(data, 0)
		if end < 0 {
			return nil, errors.New("Git returned unterminated worktree porcelain data")
		}
		record := string(data[:end])
		data = data[end+1:]
		if record == "" {
			if tree.Path != "" {
				trees = append(trees, tree)
				tree = Worktree{}
			}
			continue
		}
		key, value, _ := strings.Cut(record, " ")
		if key == "worktree" {
			if tree.Path != "" || value == "" {
				return nil, errors.New("Git returned an invalid worktree record")
			}
			tree.Path = value
			continue
		}
		if tree.Path == "" {
			return nil, errors.New("Git returned worktree attributes without a path")
		}
		switch key {
		case "HEAD":
			tree.Head = value
		case "branch":
			tree.Branch = strings.TrimPrefix(value, "refs/heads/")
		case "bare":
			tree.Bare = true
		case "detached":
			tree.Detached = true
		case "locked":
			tree.Locked = true
			tree.LockReason = value
		case "prunable":
			tree.Prunable = true
			tree.PruneReason = value
		}
	}
	if tree.Path != "" {
		trees = append(trees, tree)
	}
	if len(trees) == 0 {
		return nil, errors.New("Git returned no registered worktrees")
	}
	return trees, nil
}

func (s *Service) List(ctx context.Context) ([]Worktree, error) {
	trees, err := s.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	for i := range trees {
		if !trees[i].Bare && trees[i].Status.Error == "" {
			trees[i].Status = s.Inspect(ctx, trees[i].Path)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return trees, nil
}

func (s *Service) Refs(ctx context.Context) ([]Ref, error) {
	output, err := runGit(ctx, s.Directory, false, "for-each-ref", "--sort=refname", "--format=%(refname)%00%(symref)", "refs/heads/", "refs/remotes/")
	if err != nil {
		return nil, err
	}
	var refs []Ref
	hasRemote := false
	remaining := string(output)
	for remaining != "" {
		line, rest, terminated := strings.Cut(remaining, "\n")
		if !terminated {
			return nil, errors.New("Git returned unterminated reference data")
		}
		remaining = rest
		name, symbolic, ok := strings.Cut(line, "\x00")
		if !ok {
			return nil, errors.New("Git returned invalid reference data")
		}
		if symbolic != "" && strings.HasSuffix(name, "/HEAD") {
			continue
		}
		switch {
		case strings.HasPrefix(name, "refs/heads/"):
			refs = append(refs, Ref{Name: strings.TrimPrefix(name, "refs/heads/")})
		case strings.HasPrefix(name, "refs/remotes/"):
			refs = append(refs, Ref{Name: strings.TrimPrefix(name, "refs/remotes/"), Remote: true})
			hasRemote = true
		}
	}
	if hasRemote {
		output, err := runGit(ctx, s.Directory, false, "remote")
		if err != nil {
			return nil, err
		}
		remotes := strings.Split(strings.TrimSuffix(string(output), "\n"), "\n")
		for i := range refs {
			if !refs[i].Remote {
				continue
			}
			longest := 0
			for _, remote := range remotes {
				if len(remote) > longest && strings.HasPrefix(refs[i].Name, remote+"/") {
					refs[i].LocalName = strings.TrimPrefix(refs[i].Name, remote+"/")
					longest = len(remote)
				}
			}
		}
	}
	return refs, nil
}

// Resolve matches an exact branch name or an exact canonical path. Basenames
// and partial branch names are intentionally not aliases for a worktree.
func (s *Service) Resolve(ctx context.Context, target string) (Worktree, error) {
	if target == "" || strings.IndexByte(target, 0) >= 0 {
		return Worktree{}, errors.New("an exact branch name or worktree path is required")
	}
	trees, err := s.Inventory(ctx)
	if err != nil {
		return Worktree{}, err
	}
	path, pathErr := canonicalPath(s.Directory, target)
	var matches []Worktree
	for _, tree := range trees {
		branchMatch := tree.Branch != "" && (tree.Branch == target || "refs/heads/"+tree.Branch == target)
		pathMatch := pathErr == nil && samePath(tree.Path, path)
		if branchMatch || pathMatch {
			matches = append(matches, tree)
		}
	}
	switch len(matches) {
	case 0:
		if pathErr != nil {
			return Worktree{}, fmt.Errorf("no worktree matches branch %q, and its path cannot be resolved: %w", target, pathErr)
		}
		return Worktree{}, fmt.Errorf("no worktree matches branch or path %q; use 'wt list' to see registered worktrees", target)
	case 1:
		return matches[0], nil
	default:
		paths := make([]string, len(matches))
		for i := range matches {
			paths[i] = fmt.Sprintf("%q", matches[i].Path)
		}
		return Worktree{}, fmt.Errorf("ambiguous worktree target %q matches %s; use an absolute path, or prune duplicate registrations", target, strings.Join(paths, ", "))
	}
}
