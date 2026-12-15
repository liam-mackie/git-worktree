package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
)

// runGit keeps diagnostics out of machine-readable stdout. Prune uses combined
// output because Git writes its dry-run and verbose reports to stderr.
func runGit(ctx context.Context, directory string, combined bool, args ...string) ([]byte, error) {
	output, _, err := invokeGit(ctx, directory, combined, args...)
	return output, err
}

func invokeGit(ctx context.Context, directory string, combined bool, args ...string) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	argv := make([]string, 0, len(args)+3)
	argv = append(argv, "--no-pager", "-C", directory)
	argv = append(argv, args...)
	cmd := exec.CommandContext(ctx, "git", argv...)
	cmd.Env = gitEnvironment()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	if combined {
		cmd.Stderr = &stdout
	} else {
		cmd.Stderr = &stderr
	}
	if err := cmd.Run(); err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return nil, nil, contextErr
		}
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail == "" {
			return nil, nil, fmt.Errorf("git %s in %q: %w", args[0], directory, err)
		}
		return nil, nil, fmt.Errorf("git %s in %q: %s: %w", args[0], directory, detail, err)
	}
	return stdout.Bytes(), stderr.Bytes(), nil
}

// environment is what wt inherited, without the variables that would point
// Git, or a command run on its behalf, at another repository. Each entry in
// set replaces an inherited value.
func environment(set ...string) []string {
	inherited := os.Environ()
	result := make([]string, 0, len(inherited)+len(set))
	for _, entry := range inherited {
		key, _, _ := strings.Cut(entry, "=")
		if runtime.GOOS == "windows" {
			// Windows environment names are case-insensitive.
			key = strings.ToUpper(key)
		}
		switch key {
		case "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			"GIT_PREFIX", "GIT_INTERNAL_SUPER_PREFIX", "GIT_IMPLICIT_WORK_TREE",
			"GIT_SHALLOW_FILE", "GIT_GRAFT_FILE":
			// -C selects the repository and status must inspect its real index.
			// Inherited repository-local paths must not redirect either operation.
			continue
		}
		if slices.ContainsFunc(set, func(replacement string) bool { return strings.HasPrefix(replacement, key+"=") }) {
			continue
		}
		result = append(result, entry)
	}
	return append(result, set...)
}

func gitEnvironment() []string {
	return environment("LC_ALL=C", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1")
}

func gitExitCode(err error, code int) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == code
}

func gitPath(ctx context.Context, directory, option string) (string, error) {
	output, err := runGit(ctx, directory, false, "rev-parse", "--path-format=absolute", option)
	if err != nil {
		return "", err
	}
	if len(output) == 0 || output[len(output)-1] != '\n' {
		return "", fmt.Errorf("git rev-parse %s returned an invalid path", option)
	}
	// Remove the output terminator, not any newlines belonging to the path.
	return canonicalPath(directory, string(output[:len(output)-1]))
}

func (s *Service) branchName(ctx context.Context, name string) (string, error) {
	name = strings.TrimPrefix(name, "refs/heads/")
	if err := revisionInput(name); err != nil {
		return "", fmt.Errorf("invalid branch name: %w", err)
	}
	output, err := runGit(ctx, s.Directory, false, "check-ref-format", "--branch", name)
	if err != nil {
		return "", fmt.Errorf("invalid branch %q: %w", name, err)
	}
	if strings.TrimSuffix(string(output), "\n") != name {
		return "", fmt.Errorf("%q is a branch expression, not an explicit branch name", name)
	}
	return name, nil
}

func (s *Service) branchExists(ctx context.Context, name string) (bool, error) {
	_, err := runGit(ctx, s.Directory, false, "show-ref", "--verify", "--quiet", "--", "refs/heads/"+name)
	if err == nil {
		return true, nil
	}
	if gitExitCode(err, 1) {
		return false, nil
	}
	return false, err
}

func revisionInput(ref string) error {
	if ref == "" {
		return errors.New("a branch or commit reference is required")
	}
	if ref[0] == '-' || strings.IndexByte(ref, 0) >= 0 {
		return fmt.Errorf("invalid reference %q", ref)
	}
	return nil
}

func (s *Service) commit(ctx context.Context, ref string) (string, error) {
	if err := revisionInput(ref); err != nil {
		return "", err
	}
	output, err := runGit(ctx, s.Directory, false, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("cannot resolve %q to a local commit (no fetch is performed): %w", ref, err)
	}
	oid := strings.TrimSuffix(string(output), "\n")
	if !objectID(oid) {
		return "", fmt.Errorf("git returned an invalid commit ID for %q", ref)
	}
	return oid, nil
}

func objectID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for i := range value {
		if !(value[i] >= '0' && value[i] <= '9' || value[i] >= 'a' && value[i] <= 'f') {
			return false
		}
	}
	return true
}
