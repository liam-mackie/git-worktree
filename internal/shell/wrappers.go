package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Detect chooses a supported shell; --shell remains the explicit override.
func Detect() string {
	for _, candidate := range []struct{ variable, shell string }{
		{"ZSH_VERSION", "zsh"},
		{"BASH_VERSION", "bash"},
		{"FISH_VERSION", "fish"},
	} {
		if os.Getenv(candidate.variable) != "" {
			return candidate.shell
		}
	}
	if name, err := shellName(filepath.Base(os.Getenv("SHELL"))); err == nil {
		return name
	}
	return "bash"
}

func shellName(name string) (string, error) {
	switch name {
	case "bash", "zsh", "fish":
		return name, nil
	default:
		return "", fmt.Errorf("unsupported shell %q; choose bash, zsh, or fish (with --shell for installation commands)", name)
	}
}

// Init emits a function definition, never a command to change the caller's directory.
func Init(name, executable string) (string, error) {
	name, err := shellName(name)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(executable) || strings.ContainsRune(executable, '\x00') {
		return "", fmt.Errorf("shell integration requires an absolute executable path, got %q", executable)
	}
	if name == "fish" {
		return strings.ReplaceAll(fishWrapper, "__WT_EXECUTABLE__", quote(name, executable)), nil
	}
	emulate, index := "", "0"
	if name == "zsh" {
		emulate, index = "  emulate -L zsh\n", "1"
	}
	return strings.NewReplacer(
		"__WT_EXECUTABLE__", quote(name, executable),
		"__WT_EMULATE__", emulate,
		"__WT_INDEX__", index,
	).Replace(posixWrapper), nil
}

func quote(name, value string) string {
	if name == "fish" {
		return "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(value) + "'"
	}
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

const posixWrapper = `wt() {
__WT_EMULATE__  local _wt_argument _wt_path _wt_skip=0 _wt_switch=0 _wt_index=__WT_INDEX__
  for _wt_argument in "$@"; do
    if (( _wt_skip )); then
      _wt_skip=0
    else
      case "$_wt_argument" in
        -C|--directory) _wt_skip=1 ;;
        -C?*|--directory=*) ;;
        switch) _wt_switch=1; break ;;
        *) break ;;
      esac
    fi
    _wt_index=$((_wt_index + 1))
  done
  if (( ! _wt_switch )); then
    command __WT_EXECUTABLE__ "$@"
    return "$?"
  fi
  local -a _wt_arguments
  _wt_arguments=("$@")
  _wt_arguments[_wt_index]=__switch
  # The sentinel protects path newlines from command substitution's trimming.
  if _wt_path=$(
    if command __WT_EXECUTABLE__ "${_wt_arguments[@]}"; then
      builtin printf '.'
    else
      exit "$?"
    fi
  ); then
    _wt_path=${_wt_path%.}
    _wt_path=${_wt_path%$'\n'}
    if [[ -n "$_wt_path" ]]; then
      builtin cd -- "$_wt_path"
      return "$?"
    fi
    return 0
  else
    return "$?"
  fi
}
`

const fishWrapper = `function wt --description 'Manage and navigate Git worktrees'
    set -l _wt_index 1
    set -l _wt_skip 0
    set -l _wt_switch 0
    for _wt_argument in $argv
        if test $_wt_skip -eq 1
            set _wt_skip 0
        else
            switch "$_wt_argument"
                case -C --directory
                    set _wt_skip 1
                case '-C*' '--directory=*'
                case switch
                    set _wt_switch 1
                    break
                case '*'
                    break
            end
        end
        set _wt_index (math $_wt_index + 1)
    end
    if test $_wt_switch -eq 0
        command __WT_EXECUTABLE__ $argv
        return $status
    end
    set -l _wt_arguments $argv
    set _wt_arguments[$_wt_index] __switch
    # NUL separates the untouched output from its exit status. split0 preserves
    # empty fields and embedded/trailing newlines instead of splitting lines.
    set -l _wt_capture (begin
        command __WT_EXECUTABLE__ $_wt_arguments
        set -l _wt_exit $status
        builtin printf '\0%d' $_wt_exit
    end | string split0)
    if test (count $_wt_capture) -ne 2
        builtin printf 'wt: could not capture the selected directory\n' >&2
        return 1
    end
    if test "$_wt_capture[2]" -ne 0
        return "$_wt_capture[2]"
    end
    # Discard only the binary's final newline, not any newline in the path.
    set -l _wt_path (string split --right --max 1 -- \n "$_wt_capture[1]")[1]
    if test -n "$_wt_path"
        builtin cd -- "$_wt_path"
        return $status
    end
    return 0
end
`
