package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/BurntSushi/toml"
)

// Settings are TOML, read from two files. The repository's file is ".wt.toml"
// at the top of the main checkout; the one for every repository is
// "wt/config.toml" in the user's configuration folder, which can also hold a
// [repo.<folder name>] table per repository. The narrower setting wins: the
// repository's own file, then its table, then the shared top level.
//
//	path  = '~/worktrees/{repo}/{branch}'   # where a new worktree goes
//	copy  = [".env", "config/*.local.json"] # copied from the main checkout
//	setup = "npm install"                   # run in the new worktree
//
// The default path keeps worktrees beside the main checkout.
const defaultPath = "../{repo}.worktrees/{branch}"

// RepositoryConfig is the settings file's name inside the main checkout.
const RepositoryConfig = ".wt.toml"

// UserConfig is the settings file shared by every repository.
func UserConfig() (string, error) {
	directory := os.Getenv("XDG_CONFIG_HOME")
	if runtime.GOOS == "windows" || !filepath.IsAbs(directory) {
		var err error
		if runtime.GOOS == "windows" {
			directory, err = os.UserConfigDir()
		} else if directory, err = os.UserHomeDir(); err == nil {
			// Command-line tools on macOS keep their settings here too.
			directory = filepath.Join(directory, ".config")
		}
		if err != nil {
			return "", fmt.Errorf("locate the wt settings file: %w", err)
		}
	}
	return filepath.Join(directory, "wt", "config.toml"), nil
}

type settings struct {
	Path  *string
	Copy  *[]string
	Setup *string
}

func (s *Service) apply(values settings) {
	if values.Path != nil {
		s.pathTemplate = *values.Path
	}
	if values.Copy != nil {
		s.copyPatterns = *values.Copy
	}
	if values.Setup != nil {
		s.setup = *values.Setup
	}
}

func decodeSettings(file string, into any) error {
	meta, err := toml.DecodeFile(file, into)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read settings %q: %w", file, err)
	}
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return fmt.Errorf("settings %q: unknown key %q; use path, copy or setup", file, unknown[0].String())
	}
	return nil
}

// loadSettings applies the narrowest setting last: the shared file, then its
// section for this repository, then the repository's own file.
func (s *Service) loadSettings() error {
	file, err := UserConfig()
	if err != nil {
		return err
	}
	var user struct {
		settings
		Repo map[string]settings
	}
	if err := decodeSettings(file, &user); err != nil {
		return err
	}
	s.apply(user.settings)
	for name, values := range user.Repo {
		// Folder names differ only by case on Windows and macOS.
		if strings.EqualFold(name, filepath.Base(s.MainPath)) {
			s.apply(values)
		}
	}
	var repository settings
	if err := decodeSettings(filepath.Join(s.MainPath, RepositoryConfig), &repository); err != nil {
		return err
	}
	s.apply(repository)
	if !strings.Contains(s.template(), "{branch}") && !strings.Contains(s.template(), "{branch-path}") {
		return fmt.Errorf("path %q must contain {branch} or {branch-path}, or every worktree would share one folder", s.pathTemplate)
	}
	if _, err := s.PlannedPath("branch"); err != nil {
		return err
	}
	return nil
}

func (s *Service) template() string {
	if s.pathTemplate == "" {
		return defaultPath
	}
	return s.pathTemplate
}

// PlannedPath is the folder a new worktree for this branch or ref would get:
// the path setting with {repo} as the main checkout's folder name, {branch} as the
// branch with its slashes turned into hyphens (lm/test is lm-test), and
// {branch-path} as the branch with its slashes kept as folders. A relative result starts at the main checkout.
func (s *Service) PlannedPath(name string) (string, error) {
	slug, err := directorySlug(name)
	if err != nil {
		return "", err
	}
	parts := strings.Split(name, "/")
	for i, part := range parts {
		if parts[i], err = directorySlug(part); err != nil {
			return "", err
		}
	}
	path := strings.NewReplacer(
		"{repo}", filepath.Base(s.MainPath),
		"{branch-path}", filepath.Join(parts...),
		"{branch}", slug,
	).Replace(s.template())
	if strings.ContainsAny(path, "{}") {
		return "", fmt.Errorf("path %q has an unknown placeholder; use {repo}, {branch} or {branch-path}", s.pathTemplate)
	}
	if rest, ok := strings.CutPrefix(filepath.ToSlash(path), "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand path: %w", err)
		}
		path = filepath.Join(home, rest)
	}
	return absolutePath(s.MainPath, path)
}

// provision applies the copy and setup settings to a worktree that now exists, which
// is why a failure reports the worktree instead of removing it.
func (s *Service) provision(ctx context.Context, path, branch string) error {
	if err := s.copyFiles(path); err != nil {
		return fmt.Errorf("worktree %q was created, but copying files failed: %w", path, err)
	}
	if err := s.runSetup(ctx, path, branch); err != nil {
		return fmt.Errorf("worktree %q was created, but setup failed: %w", path, err)
	}
	return nil
}

// copyFiles never replaces a file: anything Git checked out stays as it is.
func (s *Service) copyFiles(destination string) error {
	source := os.DirFS(s.MainPath)
	for _, pattern := range s.copyPatterns {
		pattern = filepath.ToSlash(pattern)
		if !fs.ValidPath(pattern) {
			return fmt.Errorf("%q is not a path inside the repository", pattern)
		}
		matches, err := fs.Glob(source, pattern)
		if err != nil {
			return fmt.Errorf("%q: %w", pattern, err)
		}
		for _, match := range matches {
			err := fs.WalkDir(source, match, func(name string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				target := filepath.Join(destination, filepath.FromSlash(name))
				switch {
				case name == ".git":
					// The main checkout's repository is not a file to share.
					return fs.SkipDir
				case entry.IsDir():
					return os.MkdirAll(target, 0o777)
				case entry.Type().IsRegular():
					return copyFile(source, name, target)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFile(source fs.FS, name, target string) error {
	input, err := source.Open(name)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o777); err != nil {
		return err
	}
	output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		output.Close()
		return err
	}
	return output.Close()
}

func (s *Service) runSetup(ctx context.Context, path, branch string) error {
	if s.setup == "" {
		return nil
	}
	// Git runs a "!" alias with the shell it ships, from the top of the
	// worktree. One command therefore works on every platform, Windows included.
	cmd := exec.CommandContext(ctx, "git", "-C", path, "-c", "alias.wt-setup=!"+s.setup, "wt-setup")
	cmd.Env = environment("WT_MAIN="+s.MainPath, "WT_WORKTREE="+path, "WT_BRANCH="+branch)
	var captured bytes.Buffer
	cmd.Stdout, cmd.Stderr = &captured, &captured
	if s.Output != nil {
		cmd.Stdout, cmd.Stderr = s.Output, s.Output
	}
	if err := cmd.Run(); err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return contextErr
		}
		// The end of the output is where a failing command explains itself.
		detail := strings.TrimSpace(captured.String())
		if len(detail) > 400 {
			detail = "…" + detail[len(detail)-400:]
		}
		if detail == "" {
			return err
		}
		return fmt.Errorf("%s: %w", detail, err)
	}
	return nil
}
