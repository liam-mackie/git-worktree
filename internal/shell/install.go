package shell

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const (
	beginMarker = "# >>> wt shell integration >>>"
	endMarker   = "# <<< wt shell integration <<<"
)

type block struct{ start, end int }

type configFile struct {
	path, target string
	content      []byte
	info         fs.FileInfo
	symlink      bool
	blocks       []block
	required     bool
	role         string
	warning      string
}

type fileChange struct {
	before  *configFile
	content []byte
	remove  bool
	temp    string
	backup  string
	applied bool
}

// Install explicitly updates shell configuration, not the calling shell process.
func Install(name, executable string) (string, error) {
	name, err := shellName(name)
	if err != nil {
		return "", err
	}
	definition, err := Init(name, executable)
	if err != nil {
		return "", err
	}
	files, err := configuration(name)
	if err != nil {
		return "", err
	}
	if name == "fish" && files[0].info != nil && len(files[0].blocks) == 0 {
		return "", fmt.Errorf("refusing to overwrite unmanaged fish configuration %q; move it aside or use wt shell init fish manually", files[0].path)
	}
	if name == "bash" {
		// .profile can also be read by POSIX shells. Quoting the static definition
		// keeps Bash array syntax out of their parser. No selected path is eval'd.
		definition = "if [ -n \"${BASH_VERSION-}\" ]; then\n  eval " + quote("bash", definition) + "\nfi\n"
	}
	// The leading separator belongs to the block, even if the previous file
	// ended without a newline. Removing it restores the original bytes exactly.
	managed := []byte("\n" + beginMarker + "\n" + definition + endMarker + "\n")
	required := make(map[string]bool)
	for _, file := range files {
		if file.required {
			required[file.target] = true
		}
	}
	seen := make(map[string]bool)
	var changes []*fileChange
	for _, file := range files {
		if seen[file.target] {
			continue
		}
		seen[file.target] = true
		var replacement []byte
		if required[file.target] {
			replacement = managed
		}
		content := replaceBlocks(file.content, file.blocks, replacement)
		if !bytes.Equal(content, file.content) {
			changes = append(changes, &fileChange{before: file, content: content})
		}
	}
	if err := applyChanges(changes); err != nil {
		return "", err
	}
	var result strings.Builder
	if len(changes) == 0 {
		fmt.Fprintf(&result, "wt navigation and completions for %s are already installed.\n", name)
	} else {
		fmt.Fprintf(&result, "Installed wt navigation and completions for %s.\n", name)
		result.WriteString(changeDetails(changes))
	}
	for _, file := range files {
		if file.required {
			fmt.Fprintf(&result, "  %s: %s\n", file.role, placement(file))
			result.WriteString(file.warning)
		}
	}
	if name == "bash" {
		result.WriteString("Bash completions require bash-completion 1.3+; standard installation paths are loaded automatically.\n")
	}
	activate := "source " + quote(name, files[0].path)
	if name == "powershell" {
		// Each edition resolves this to the profile reported for it above.
		activate = ". $PROFILE.CurrentUserAllHosts"
	}
	fmt.Fprintf(&result, "Activate in your %s session by running (not performed automatically):\n  %s", name, activate)
	return result.String(), nil
}

// Status reports actual managed block locations, including inactive Bash profiles.
func Status(name string) (string, error) {
	name, err := shellName(name)
	if err != nil {
		return "", err
	}
	files, err := configuration(name)
	if err != nil {
		return "", err
	}
	var result strings.Builder
	fmt.Fprintf(&result, "wt shell integration for %s:\n", name)
	for _, file := range files {
		state := "not installed (no managed block)"
		if file.info == nil {
			state = "not installed (file absent)"
		} else if len(file.blocks) == 1 {
			state = "managed block present"
		} else if len(file.blocks) > 1 {
			state = fmt.Sprintf("%d managed blocks present; reinstall to deduplicate", len(file.blocks))
		} else if name == "fish" {
			state = "unmanaged file; installation will not overwrite it"
		}
		fmt.Fprintf(&result, "  %s (%s): %s\n", placement(file), file.role, state)
		result.WriteString(file.warning)
	}
	result.WriteString("Current-shell activation cannot be inspected from this process.")
	return result.String(), nil
}

// Uninstall removes only complete owned blocks, leaving other configuration intact.
func Uninstall(name string) (string, error) {
	name, err := shellName(name)
	if err != nil {
		return "", err
	}
	files, err := configuration(name)
	if err != nil {
		return "", err
	}
	seen := make(map[string]bool)
	var changes []*fileChange
	for _, file := range files {
		if seen[file.target] || len(file.blocks) == 0 {
			continue
		}
		seen[file.target] = true
		content := replaceBlocks(file.content, file.blocks, nil)
		// A symlink must not be left dangling. Other shell startup files are
		// retained, even when empty; only the dedicated Fish file is removed.
		remove := name == "fish" && len(content) == 0 && !file.symlink
		changes = append(changes, &fileChange{before: file, content: content, remove: remove})
	}
	if err := applyChanges(changes); err != nil {
		return "", err
	}
	if len(changes) == 0 {
		return fmt.Sprintf("No managed wt integration found for %s; configuration left unchanged.", name), nil
	}
	var result strings.Builder
	fmt.Fprintf(&result, "Removed managed wt integration for %s.\n", name)
	result.WriteString(changeDetails(changes))
	deactivate := "unset -f wt; complete -r wt"
	switch name {
	case "zsh":
		deactivate = "unfunction wt; compdef -d wt"
	case "fish":
		deactivate = "functions --erase wt; complete --erase --command wt"
	case "powershell":
		deactivate = "Remove-Item Function:wt"
	}
	fmt.Fprintf(&result, "Existing shell sessions are unchanged. Start a new shell, or disable navigation and completions in your %s session with:\n  %s", name, deactivate)
	return result.String(), nil
}

func configuration(name string) ([]*configFile, error) {
	if name == "powershell" {
		return powerShellConfiguration()
	}
	var directory string
	var names []string
	switch name {
	case "bash":
		names = []string{".bashrc", ".bash_profile", ".bash_login", ".profile"}
	case "zsh":
		directory = os.Getenv("ZDOTDIR")
		names = []string{".zshrc"}
	case "fish":
		directory = os.Getenv("XDG_CONFIG_HOME")
		// The XDG specification requires absolute paths; relative values are ignored.
		if !filepath.IsAbs(directory) {
			directory = ""
		}
		names = []string{filepath.Join("fish", "conf.d", "wt.fish")}
	}
	if directory == "" {
		home, err := homeDirectory()
		if err != nil {
			return nil, fmt.Errorf("locate shell configuration: %w", err)
		}
		directory = home
		if name == "fish" {
			directory = filepath.Join(home, ".config")
		}
	}
	var files []*configFile
	for _, base := range names {
		file, err := managedConfig(filepath.Join(directory, base))
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	files[0].required = true
	files[0].role = "interactive startup"
	if name == "fish" {
		files[0].role = "conf.d startup"
	}
	if name == "bash" {
		active := 1
		for i := 1; i < len(files); i++ {
			files[i].role = "inactive login profile"
		}
		for i := 1; i < len(files); i++ {
			if files[i].info != nil {
				active = i
				break
			}
		}
		files[active].required = true
		files[active].role = "active login profile"
	}
	return files, nil
}

// MSYS and Cygwin shells read their startup files from HOME, which need not be
// the Windows profile directory that os.UserHomeDir reports.
func homeDirectory() (string, error) {
	if home := os.Getenv("HOME"); runtime.GOOS == "windows" && filepath.IsAbs(home) {
		return home, nil
	}
	return os.UserHomeDir()
}

func managedConfig(path string) (*configFile, error) {
	file, err := readConfig(path)
	if err != nil {
		return nil, err
	}
	file.blocks, err = managedBlocks(file.content)
	if err != nil {
		return nil, fmt.Errorf("refusing to modify %q: %w", file.path, err)
	}
	return file, nil
}

// Every installed edition reports its own profile: Documents can be redirected,
// and Windows PowerShell and PowerShell 7+ do not share a profile directory.
func powerShellConfiguration() ([]*configFile, error) {
	const query = "[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false; " +
		"[Console]::Out.Write($PROFILE.CurrentUserAllHosts + [char]0 + (Get-ExecutionPolicy))"
	var files []*configFile
	for _, edition := range []struct{ program, role string }{
		{"pwsh", "PowerShell profile"},
		{"powershell", "Windows PowerShell profile"},
	} {
		program, err := exec.LookPath(edition.program)
		if err != nil {
			continue
		}
		cmd := exec.Command(program, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", query)
		// One edition cannot load the modules on a PSModulePath inherited from
		// the other; without the variable each computes its own default.
		cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
			key, _, _ := strings.Cut(entry, "=")
			return strings.EqualFold(key, "PSModulePath")
		})
		output, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("ask %s for its profile path: %w", edition.program, err)
		}
		path, policy, ok := strings.Cut(strings.TrimPrefix(string(output), "\ufeff"), "\x00")
		if !ok || !filepath.IsAbs(path) {
			return nil, fmt.Errorf("%s reported an invalid profile path %q", edition.program, output)
		}
		file, err := managedConfig(path)
		if err != nil {
			return nil, err
		}
		// Windows PowerShell's redirection operators create UTF-16 files, where
		// the markers are invisible and an appended UTF-8 block would be garbage.
		if bytes.HasPrefix(file.content, []byte{0xff, 0xfe}) || bytes.HasPrefix(file.content, []byte{0xfe, 0xff}) {
			return nil, fmt.Errorf("refusing to modify UTF-16 profile %q; save it as UTF-8, or load 'wt shell init powershell' from it manually", file.path)
		}
		file.required, file.role = true, edition.role
		if policy == "Restricted" || policy == "AllSigned" {
			file.warning = fmt.Sprintf("    The %s execution policy stops this profile from loading; allow it with:\n      Set-ExecutionPolicy -Scope CurrentUser RemoteSigned\n", policy)
		}
		files = append(files, file)
	}
	if len(files) == 0 {
		return nil, errors.New("neither pwsh nor powershell is on PATH; load 'wt shell init powershell' from your profile manually")
	}
	return files, nil
}

func placement(file *configFile) string {
	if file.path != file.target {
		return fmt.Sprintf("%q -> %q", file.path, file.target)
	}
	return fmt.Sprintf("%q", file.path)
}

func managedBlocks(content []byte) ([]block, error) {
	var blocks []block
	open := -1
	for offset := 0; offset < len(content); {
		end := bytes.IndexByte(content[offset:], '\n')
		next := len(content)
		if end < 0 {
			end = len(content)
		} else {
			end += offset
			next = end + 1
		}
		line := strings.TrimSuffix(string(content[offset:end]), "\r")
		switch line {
		case beginMarker:
			if open >= 0 {
				return nil, fmt.Errorf("nested wt integration markers")
			}
			open = offset
			if open > 0 && content[open-1] == '\n' {
				open--
			}
			if len(blocks) > 0 && open < blocks[len(blocks)-1].end {
				open = offset
			}
		case endMarker:
			if open < 0 {
				return nil, fmt.Errorf("wt integration end marker has no beginning")
			}
			blocks = append(blocks, block{start: open, end: next})
			open = -1
		default:
			if strings.Contains(line, "# >>> wt shell integration") || strings.Contains(line, "# <<< wt shell integration") {
				return nil, fmt.Errorf("malformed wt integration marker")
			}
		}
		offset = next
	}
	if open >= 0 {
		return nil, fmt.Errorf("wt integration beginning marker has no end")
	}
	return blocks, nil
}

func replaceBlocks(content []byte, blocks []block, replacement []byte) []byte {
	if len(blocks) == 0 && len(replacement) == 0 {
		return content
	}
	result := make([]byte, 0, len(content)+len(replacement))
	previous := 0
	for i, span := range blocks {
		result = append(result, content[previous:span.start]...)
		if i == 0 {
			result = append(result, replacement...)
		}
		previous = span.end
	}
	result = append(result, content[previous:]...)
	if len(blocks) == 0 {
		result = append(result, replacement...)
	}
	return result
}

// resolveTarget follows existing symlinks, including directory symlinks. Missing
// descendants are appended to the resolved ancestor without creating anything.
func resolveTarget(path string) (string, error) {
	var missing []string
	ancestor := path
	for {
		_, err := os.Lstat(ancestor)
		if err == nil {
			resolved, err := filepath.EvalSymlinks(ancestor)
			if err != nil {
				return "", fmt.Errorf("cannot safely resolve shell configuration %q: %w", path, err)
			}
			if len(missing) > 0 {
				info, err := os.Stat(resolved)
				if err != nil {
					return "", err
				}
				if !info.IsDir() {
					return "", fmt.Errorf("shell configuration ancestor %q is not a directory", resolved)
				}
			}
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("inspect shell configuration %q: %w", ancestor, err)
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return "", fmt.Errorf("no existing ancestor for shell configuration %q", path)
		}
		missing = append(missing, filepath.Base(ancestor))
		ancestor = parent
	}
}

func readConfig(path string) (*configFile, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	target, err := resolveTarget(path)
	if err != nil {
		return nil, err
	}
	file := &configFile{path: path, target: target}
	link, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("inspect %q: %w", path, err)
	}
	file.symlink = link != nil && link.Mode()&os.ModeSymlink != 0
	info, err := os.Stat(target)
	if os.IsNotExist(err) {
		return file, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read shell configuration %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular shell configuration %q", path)
	}
	handle, err := os.Open(target)
	if err != nil {
		return nil, fmt.Errorf("read shell configuration %q: %w", path, err)
	}
	defer handle.Close()
	file.info, err = handle.Stat()
	if err != nil {
		return nil, err
	}
	if !file.info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular shell configuration %q", path)
	}
	file.content, err = io.ReadAll(handle)
	if err != nil {
		return nil, fmt.Errorf("read shell configuration %q: %w", path, err)
	}
	return file, nil
}

func unchanged(before *configFile) error {
	current, err := readConfig(before.path)
	if err != nil {
		return err
	}
	same := current.target == before.target && (current.info == nil) == (before.info == nil)
	if same && before.info != nil {
		same = os.SameFile(current.info, before.info) && current.info.Mode() == before.info.Mode()
	}
	if !same || !bytes.Equal(current.content, before.content) {
		return fmt.Errorf("refusing to overwrite %q: configuration changed during this operation; retry", before.path)
	}
	return nil
}

func stagedFile(directory, pattern string, content []byte, mode fs.FileMode) (path string, err error) {
	handle, err := os.CreateTemp(directory, pattern)
	if err != nil {
		return "", err
	}
	path = handle.Name()
	defer func() {
		handle.Close()
		if err != nil {
			os.Remove(path)
		}
	}()
	if _, err = handle.Write(content); err != nil {
		return path, err
	}
	if err = handle.Chmod(mode); err != nil {
		return path, err
	}
	if err = handle.Sync(); err != nil {
		return path, err
	}
	err = handle.Close()
	return path, err
}

func applyChanges(changes []*fileChange) (err error) {
	defer func() {
		for _, change := range changes {
			if change.temp != "" {
				os.Remove(change.temp)
			}
		}
		if err != nil {
			if details := changeDetails(changes); details != "" {
				err = fmt.Errorf("%w\n%s", err, strings.TrimSuffix(details, "\n"))
			}
		}
	}()
	// Stage every replacement and backup before changing any existing file.
	for _, change := range changes {
		if err := unchanged(change.before); err != nil {
			return err
		}
		directory := filepath.Dir(change.before.target)
		if err := os.MkdirAll(directory, 0700); err != nil {
			return fmt.Errorf("create shell configuration directory %q: %w", directory, err)
		}
		mode := fs.FileMode(0600)
		if change.before.info != nil {
			mode = change.before.info.Mode()
			backup, err := stagedFile(directory, filepath.Base(change.before.target)+".wt-backup-*", change.before.content, mode)
			if err != nil {
				return fmt.Errorf("back up %q: %w", change.before.path, err)
			}
			change.backup = backup
		}
		if !change.remove {
			change.temp, err = stagedFile(directory, ".wt-write-*", change.content, mode)
			if err != nil {
				return fmt.Errorf("stage shell configuration %q: %w", change.before.path, err)
			}
		}
	}
	for _, change := range changes {
		if err := unchanged(change.before); err != nil {
			return err
		}
	}
	for _, change := range changes {
		if err := unchanged(change.before); err != nil {
			return err
		}
		if change.remove {
			err = os.Remove(change.before.target)
		} else {
			err = os.Rename(change.temp, change.before.target)
		}
		if err != nil {
			return fmt.Errorf("update shell configuration %q: %w", change.before.path, err)
		}
		change.applied = true
		change.temp = ""
	}
	return nil
}

func changeDetails(changes []*fileChange) string {
	var result strings.Builder
	for _, change := range changes {
		if change.applied {
			action := "Updated"
			if change.remove {
				action = "Removed"
			}
			fmt.Fprintf(&result, "  %s %s\n", action, placement(change.before))
		}
		if change.backup != "" {
			fmt.Fprintf(&result, "  Backup: %q\n", change.backup)
		}
	}
	return result.String()
}
