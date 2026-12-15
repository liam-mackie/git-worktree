package worktree

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

var pullRequestPattern = regexp.MustCompile(`^(?:#(\d+)|(https://[^/\s]+/[^/\s]+/[^/\s]+/pull/\d+)(?:[/?#]\S*)?)$`)

// PullRequestReference recognises "#123" or a pull request's URL, returning
// the form the GitHub CLI accepts.
func PullRequestReference(text string) (string, bool) {
	match := pullRequestPattern.FindStringSubmatch(text)
	if match == nil {
		return "", false
	}
	return match[1] + match[2], true
}

// PullRequest checks a pull request out in its own worktree. The GitHub CLI
// does the fetching and sets the branch up for pushing, forks included; wt
// only decides where the worktree goes.
func (s *Service) PullRequest(ctx context.Context, reference string) (string, error) {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return "", errors.New("checking out a pull request needs the GitHub CLI (gh) on your PATH")
	}
	run := func(directory string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, gh, args...)
		cmd.Dir, cmd.Env = directory, environment()
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			if contextErr := ctx.Err(); contextErr != nil {
				return nil, contextErr
			}
			return nil, fmt.Errorf("gh %s: %s: %w", strings.Join(args[:2], " "), strings.TrimSpace(stderr.String()), err)
		}
		return stdout.Bytes(), nil
	}
	output, err := run(s.Directory, "pr", "view", reference, "--json", "headRefName,headRepositoryOwner,isCrossRepository")
	if err != nil {
		return "", err
	}
	var pr struct {
		HeadRefName         string
		IsCrossRepository   bool
		HeadRepositoryOwner struct{ Login string }
	}
	if err := json.Unmarshal(output, &pr); err != nil || pr.HeadRefName == "" {
		return "", fmt.Errorf("gh pr view returned an unexpected answer for %s", reference)
	}
	branch := pr.HeadRefName
	if pr.IsCrossRepository {
		// A fork's branch is often called main; its owner keeps it apart.
		branch = pr.HeadRepositoryOwner.Login + "/" + branch
	}
	if branch, err = s.branchName(ctx, branch); err != nil {
		return "", err
	}
	trees, err := s.Inventory(ctx)
	if err != nil {
		return "", err
	}
	for _, tree := range trees {
		if tree.Branch == branch && !tree.Missing {
			return tree.Path, nil
		}
	}
	destination, err := s.destination(ctx, branch, "")
	if err != nil {
		return "", err
	}
	// The files arrive with the pull request's branch, so nothing is checked
	// out twice.
	if _, err := runGit(ctx, s.Directory, false, "worktree", "add", "--no-checkout", "--detach", "--", destination, "HEAD"); err != nil {
		return "", fmt.Errorf("add worktree for %s: %w", reference, err)
	}
	if _, err := run(destination, "pr", "checkout", reference, "--branch", branch); err != nil {
		// Without its branch the worktree is an empty folder nobody asked for.
		if _, removeErr := runGit(context.WithoutCancel(ctx), s.Directory, false, "worktree", "remove", "--force", "--", destination); removeErr != nil {
			return "", fmt.Errorf("%w; the unfinished worktree %q is still there: %v", err, destination, removeErr)
		}
		return "", err
	}
	return destination, s.provision(ctx, destination, branch)
}
