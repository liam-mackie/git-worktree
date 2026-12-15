package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	// MSYS hands SHELL to native programs as a Windows path to bash.exe.
	if name, err := shellName(strings.TrimSuffix(filepath.Base(os.Getenv("SHELL")), ".exe")); err == nil {
		return name
	}
	if runtime.GOOS == "windows" {
		return "powershell"
	}
	return "bash"
}

func shellName(name string) (string, error) {
	switch name {
	case "bash", "zsh", "fish", "powershell":
		return name, nil
	case "pwsh":
		return "powershell", nil
	default:
		return "", fmt.Errorf("unsupported shell %q; choose bash, zsh, fish, or powershell (with --shell for installation commands)", name)
	}
}

// Init emits navigation and completion initialization for the calling shell.
func Init(name, executable string) (string, error) {
	name, err := shellName(name)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(executable) || strings.ContainsRune(executable, '\x00') {
		return "", fmt.Errorf("shell integration requires an absolute executable path, got %q", executable)
	}
	if name == "fish" {
		return strings.ReplaceAll(fishWrapper+"\ncommand __WT_EXECUTABLE__ completion fish | source\n", "__WT_EXECUTABLE__", quote(name, executable)), nil
	}
	if name == "powershell" {
		return strings.ReplaceAll(powerShellWrapper+"& __WT_EXECUTABLE__ completion powershell | Out-String | Invoke-Expression\n", "__WT_EXECUTABLE__", quote(name, executable)), nil
	}
	emulate, index := "", "0"
	completion := bashCompletion
	if name == "zsh" {
		emulate, index = "  emulate -L zsh\n", "1"
		completion = "\nif (( ! $+functions[compdef] )); then\n  autoload -Uz compinit\n  compinit\nfi\neval \"$(command __WT_EXECUTABLE__ completion zsh)\"\n"
	}
	return strings.NewReplacer(
		"__WT_EXECUTABLE__", quote(name, executable),
		"__WT_EMULATE__", emulate,
		"__WT_INDEX__", index,
	).Replace(posixWrapper + completion), nil
}

func quote(name, value string) string {
	switch name {
	case "fish":
		return "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(value) + "'"
	case "powershell":
		// Windows PowerShell reads a profile without a byte-order mark in the
		// ANSI code page, so everything outside printable ASCII is spelled out.
		var literal strings.Builder
		literal.WriteString("('")
		for _, char := range value {
			switch {
			case char == '\'':
				literal.WriteString("''")
			case char >= ' ' && char <= '~':
				literal.WriteRune(char)
			default:
				fmt.Fprintf(&literal, "' + [char]::ConvertFromUtf32(%d) + '", char)
			}
		}
		literal.WriteString("')")
		return literal.String()
	}
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

const posixWrapper = `wt() {
__WT_EMULATE__  local _wt_argument _wt_path _wt_skip=0 _wt_command= _wt_index=__WT_INDEX__
  for _wt_argument in "$@"; do
    if (( _wt_skip )); then
      _wt_skip=0
    else
      case "$_wt_argument" in
        -C|--directory) _wt_skip=1 ;;
        -C?*|--directory=*) ;;
        switch) _wt_command=__switch; break ;;
        tui) _wt_command=__tui; break ;;
        *) break ;;
      esac
    fi
    _wt_index=$((_wt_index + 1))
  done
  if [[ -z "$_wt_command" ]] && (( _wt_index == $# + __WT_INDEX__ && ! _wt_skip )) && [[ -t 0 && -t 1 ]]; then
    _wt_command=__tui
  fi
  if [[ -z "$_wt_command" ]]; then
    command __WT_EXECUTABLE__ "$@"
    return "$?"
  fi
  local -a _wt_arguments
  _wt_arguments=("$@")
  _wt_arguments[_wt_index]=$_wt_command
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
    set -l _wt_command ''
    for _wt_argument in $argv
        if test $_wt_skip -eq 1
            set _wt_skip 0
        else
            switch "$_wt_argument"
                case -C --directory
                    set _wt_skip 1
                case '-C*' '--directory=*'
                case switch
                    set _wt_command __switch
                    break
                case tui
                    set _wt_command __tui
                    break
                case '*'
                    break
            end
        end
        set _wt_index (math $_wt_index + 1)
    end
    if test -z "$_wt_command"; and test $_wt_index -eq (math (count $argv) + 1); and test $_wt_skip -eq 0; and test -t 0; and test -t 1
        set _wt_command __tui
    end
    if test -z "$_wt_command"
        command __WT_EXECUTABLE__ $argv
        return $status
    end
    set -l _wt_arguments $argv
    set _wt_arguments[$_wt_index] $_wt_command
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

// Compatible with Windows PowerShell 5.1 as well as PowerShell 7+. A function
// takes precedence over an application of the same name on PATH.
const powerShellWrapper = `function wt {
    $wtExecutable = __WT_EXECUTABLE__
    $wtCommand = ''
    $wtIndex = 0
    $wtSkip = $false
    foreach ($wtArgument in $args) {
        if ($wtSkip) {
            $wtSkip = $false
        } elseif ("$wtArgument" -cin '-C', '--directory') {
            $wtSkip = $true
        } elseif ("$wtArgument" -clike '-C?*' -or "$wtArgument" -clike '--directory=*') {
        } elseif ("$wtArgument" -ceq 'switch') {
            $wtCommand = '__switch'
            break
        } elseif ("$wtArgument" -ceq 'tui') {
            $wtCommand = '__tui'
            break
        } else {
            break
        }
        $wtIndex++
    }
    if (-not $wtCommand -and $wtIndex -eq $args.Count -and -not $wtSkip -and
        $MyInvocation.PipelineLength -eq 1 -and
        -not [Console]::IsInputRedirected -and -not [Console]::IsOutputRedirected) {
        $wtCommand = '__tui'
    }
    if (-not $wtCommand) {
        & $wtExecutable @args
        return
    }
    $wtArguments = @($args)
    if ($wtIndex -lt $wtArguments.Count) {
        $wtArguments[$wtIndex] = $wtCommand
    } else {
        $wtArguments += $wtCommand
    }
    # wt writes UTF-8, but Windows decodes captured output in the console code page.
    $wtEncoding = [Console]::OutputEncoding
    try {
        [Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false
        $wtPath = @(& $wtExecutable @wtArguments) -join [char]10
    } finally {
        [Console]::OutputEncoding = $wtEncoding
    }
    if ($LASTEXITCODE -eq 0 -and $wtPath) {
        Set-Location -LiteralPath $wtPath
    }
}
`

const bashCompletion = `
if ! declare -F _get_comp_words_by_ref >/dev/null; then
  for _wt_completion_file in "${BASH_COMPLETION:-}" \
      /opt/homebrew/etc/bash_completion /usr/local/etc/bash_completion \
      /opt/homebrew/share/bash-completion/bash_completion \
      /usr/local/share/bash-completion/bash_completion \
      /usr/share/bash-completion/bash_completion /etc/bash_completion; do
    if [[ -n "$_wt_completion_file" && -r "$_wt_completion_file" ]]; then
      source "$_wt_completion_file"
      if declare -F _get_comp_words_by_ref >/dev/null; then
        break
      fi
    fi
  done
  unset _wt_completion_file
fi
if declare -F _get_comp_words_by_ref >/dev/null; then
  eval "$(command __WT_EXECUTABLE__ completion bash)"
else
  printf '%s\n' 'wt: Bash completions require bash-completion (1.3+). Install it with your package manager, then reload your shell configuration.' >&2
fi
`
