package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/liam-mackie/git-worktree/internal/shell"
	"github.com/liam-mackie/git-worktree/internal/tui"
	"github.com/liam-mackie/git-worktree/internal/worktree"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// Execute runs wt. Navigation help and diagnostics never contaminate captured paths.
func Execute(ctx context.Context, version string) error {
	root := command(os.Stdout, os.Stderr)
	root.Version = version
	return root.ExecuteContext(ctx)
}

func command(out, errOut io.Writer) *cobra.Command {
	var directory string
	root := &cobra.Command{
		Use: "wt", Short: "Manage Git worktrees from the command line or terminal UI",
		Long: `Manage Git worktrees without a separate registry. Run wt in a terminal to browse, or wt list for scriptable output.

Settings are TOML. ".wt.toml" at the top of the main checkout applies to that repository;
"wt/config.toml" in your configuration folder (~/.config, or %AppData% on Windows) applies to
every repository, and can hold a [repo.<folder name>] table for one repository. The narrowest
setting wins: the repository's own file, then its table, then the shared top level.

  path  = '~/worktrees/{repo}/{branch}'    # where new worktrees go
  copy  = [".env", "config/*.local.json"]  # copied from the main checkout into each new worktree
  setup = "npm install"                    # run in each new worktree

  [repo.calamari]                          # in wt/config.toml: only for the repository in a folder named calamari
  path = 'W:\git\worktrees\{repo}\{branch-path}'

In path, {repo} is the repository's folder name, {branch} the branch with its slashes as hyphens
(lm/test becomes lm-test), and {branch-path} the branch with its slashes kept as folders
(lm/test becomes lm\test on Windows). The default is ../{repo}.worktrees/{branch},
relative to the main checkout. Copies never replace an existing file. The setup command runs with
WT_MAIN, WT_WORKTREE and WT_BRANCH set.

Install current-shell navigation and completions with: wt shell install
After activation, Enter in wt or wt tui changes your shell's directory. Use wt switch [branch-or-path] for direct navigation, or wt pick to print a selected path for scripts.`,
		SilenceUsage: true, SilenceErrors: true,
		Args: cobra.NoArgs,
	}
	root.SetOut(out)
	root.SetErr(errOut)
	root.PersistentFlags().StringVarP(&directory, "directory", "C", ".", "Run in this repository directory")
	// Commands print the paths they create on stdout, so the setup command reports on stderr.
	open := func(cmd *cobra.Command) (*worktree.Service, error) {
		s, err := worktree.Open(cmd.Context(), directory)
		if err == nil {
			s.Output = errOut
		}
		return s, err
	}
	browse := func(cmd *cobra.Command, requireSelection bool) error {
		s, err := open(cmd)
		if err != nil {
			return err
		}
		// The picker owns the screen; it shows setup output only on failure.
		s.Output = nil
		path, err := tui.Run(cmd.Context(), s)
		if err != nil {
			return err
		}
		if path == "" {
			if requireSelection {
				return context.Canceled
			}
			return nil
		}
		_, err = fmt.Fprintln(out, path)
		if err == nil && !requireSelection {
			fmt.Fprintln(errOut, "To change your shell's directory on Enter, run 'wt shell install' and activate the shell integration.")
		}
		return err
	}
	listing := func(cmd *cobra.Command, asJSON bool) error {
		s, err := open(cmd)
		if err != nil {
			return err
		}
		trees, err := s.List(cmd.Context())
		if err != nil {
			return err
		}
		if asJSON {
			if trees == nil {
				trees = []worktree.Worktree{}
			}
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(trees)
		}
		return printList(out, trees)
	}
	root.RunE = func(cmd *cobra.Command, _ []string) error {
		if term.IsTerminal(int(os.Stdout.Fd())) && term.IsTerminal(int(os.Stdin.Fd())) {
			return browse(cmd, false)
		}
		return listing(cmd, false)
	}
	var asJSON bool
	list := &cobra.Command{Use: "list", Short: "List registered worktrees and local status", Args: cobra.NoArgs,
		Long: "List registered worktrees and local status.\n\nIgnored files do not make a worktree dirty. They remain counted in JSON and TUI details, and wt remove deletes them without requiring --force.",
		RunE: func(cmd *cobra.Command, _ []string) error { return listing(cmd, asJSON) }}
	list.Flags().BoolVar(&asJSON, "json", false, "Emit JSON instead of a table")
	root.AddCommand(list)
	root.AddCommand(&cobra.Command{Use: "tui", Short: "Open the interactive worktree manager", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return browse(cmd, false) }})
	root.AddCommand(&cobra.Command{Use: "pick", Short: "Pick a worktree and print its absolute path", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return browse(cmd, true) }})
	resolve := func(cmd *cobra.Command, args []string) error {
		s, err := open(cmd)
		if err != nil {
			return err
		}
		w, err := s.Resolve(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		if w.Bare || w.Missing {
			return fmt.Errorf("worktree %q has no available checkout", w.Path)
		}
		_, err = fmt.Fprintln(out, w.Path)
		return err
	}
	root.AddCommand(&cobra.Command{Use: "path <branch-or-path>", Short: "Print an existing worktree's absolute path", Args: cobra.ExactArgs(1), RunE: resolve})
	root.AddCommand(&cobra.Command{Use: "switch [branch-or-path]", Short: "Change your shell's directory (requires wt shell install)", Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, _ []string) error {
			return fmt.Errorf("current-shell navigation is not active; run 'wt shell install', then follow its activation instructions; use 'wt path <target>' without integration")
		}})
	navigate := &cobra.Command{Use: "__switch [branch-or-path]", Hidden: true, Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return browse(cmd, true)
			}
			return resolve(cmd, args)
		}}
	navigate.SetOut(errOut)
	root.AddCommand(navigate)
	navigateTUI := &cobra.Command{Use: "__tui", Hidden: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return browse(cmd, true) }}
	navigateTUI.SetOut(errOut)
	root.AddCommand(navigateTUI)
	var from, newPath string
	create := &cobra.Command{Use: "new <branch>", Short: "Create a new branch and linked worktree", Args: cobra.ExactArgs(1),
		Long:    "Create a new branch from --from (default HEAD) and check it out in a linked worktree.\nBranch slashes become hyphens in generated directory names. Existing destinations are never reused.\nNo fetch is performed; use an existing local or remote-tracking ref as the starting point.",
		Example: "  wt new feature/login --from main\n  wt new experiment --from origin/main --path ../scratch",
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := open(cmd)
			if err != nil {
				return err
			}
			path, err := s.Create(cmd.Context(), args[0], from, newPath)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, path)
			return err
		}}
	create.Flags().StringVar(&from, "from", "HEAD", "Starting commit or ref (no implicit fetch)")
	create.Flags().StringVar(&newPath, "path", "", "Destination directory instead of the generated path")
	root.AddCommand(create)
	root.AddCommand(&cobra.Command{Use: "pr <number-or-url>", Short: "Check out a GitHub pull request in its own worktree (requires gh)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := open(cmd)
			if err != nil {
				return err
			}
			reference, ok := worktree.PullRequestReference(args[0])
			if !ok {
				reference, ok = worktree.PullRequestReference("#" + args[0])
			}
			if !ok {
				return fmt.Errorf("%q is not a pull request number or URL", args[0])
			}
			path, err := s.PullRequest(cmd.Context(), reference)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, path)
			return err
		}})
	var addPath string
	var detached bool
	add := &cobra.Command{Use: "add <branch-or-ref>", Short: "Add a worktree for an existing local branch or detached ref", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := open(cmd)
			if err != nil {
				return err
			}
			path, err := s.Add(cmd.Context(), args[0], addPath, detached)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, path)
			return err
		}}
	add.Flags().StringVar(&addPath, "path", "", "Destination directory instead of the generated path")
	add.Flags().BoolVar(&detached, "detach", false, "Check out a commit without attaching a branch")
	root.AddCommand(add)
	var force, gone, deleteBranch bool
	remove := &cobra.Command{Use: "remove <branch-or-path>...", Aliases: []string{"rm"}, Short: "Remove linked worktrees, retaining their branches",
		Long: "Remove linked worktrees, retaining their branches.\n\nIgnored files are deleted during normal removal. Staged, unstaged, and nonignored untracked changes require --force to discard.\n\n" +
			"--gone removes every worktree whose branch tracks a remote branch that no longer exists, which is what a merged pull request leaves behind once its branch is deleted.\n" +
			"No fetch is performed, so run 'git fetch --prune' first. wt list marks these worktrees \"upstream gone\".\n\n" +
			"--delete-branch also deletes each removed worktree's local branch. A branch whose remote branch was deleted is deleted unconditionally, including any commits that were never pushed;\n" +
			"any other branch only when Git considers it merged. The deleted commit is printed, and 'git branch <name> <commit>' restores it.",
		Example: "  wt rm feature/login feature/billing\n  git fetch --prune && wt rm --gone --delete-branch",
		Args: func(_ *cobra.Command, args []string) error {
			switch {
			case gone && len(args) > 0:
				return errors.New("--gone selects the worktrees itself; leave out the branches and paths")
			case !gone && len(args) == 0:
				return errors.New("name the branches or paths to remove, or use --gone for every worktree whose remote branch was deleted")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := open(cmd)
			if err != nil {
				return err
			}
			var kept []error
			deleted := func(tree worktree.Worktree) error {
				if !deleteBranch || tree.Branch == "" {
					return nil
				}
				_, err := fmt.Fprintf(out, "Deleted branch %s (was %s)\n", printable(tree.Branch), shortHead(tree.Head))
				return err
			}
			if !gone {
				for _, target := range args {
					tree, err := s.Remove(cmd.Context(), target, force, deleteBranch)
					if err == nil {
						err = deleted(tree)
					}
					kept = append(kept, err)
				}
				return errors.Join(kept...)
			}
			removals, err := s.RemoveGone(cmd.Context(), force, deleteBranch)
			for _, removal := range removals {
				if removal.Err != nil {
					kept = append(kept, removal.Err)
					continue
				}
				if _, err := fmt.Fprintln(out, "Removed", printable(removal.Worktree.Branch)); err != nil {
					return err
				}
				if err := deleted(removal.Worktree); err != nil {
					return err
				}
			}
			if err != nil {
				return err
			}
			if len(removals) == 0 {
				_, err = fmt.Fprintln(out, "No worktree's remote branch has been deleted.")
				return err
			}
			return errors.Join(kept...)
		}}
	remove.Flags().BoolVar(&force, "force", false, "Discard staged, unstaged, and nonignored untracked changes; never overrides locks or main/current protection")
	remove.Flags().BoolVar(&gone, "gone", false, "Remove every worktree whose remote branch was deleted (no fetch is performed)")
	remove.Flags().BoolVar(&deleteBranch, "delete-branch", false, "Also delete the local branch: always when its remote branch was deleted, otherwise only when merged")
	root.AddCommand(remove)
	root.AddCommand(&cobra.Command{Use: "move <branch-or-path> <destination>", Short: "Move a linked worktree using Git", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := open(cmd)
			if err != nil {
				return err
			}
			path, err := s.Move(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, path)
			return err
		}})
	var reason string
	lock := &cobra.Command{Use: "lock <branch-or-path>", Short: "Protect a worktree against pruning, movement and removal", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := open(cmd)
			if err != nil {
				return err
			}
			return s.Lock(cmd.Context(), args[0], reason)
		}}
	lock.Flags().StringVar(&reason, "reason", "", "Describe why this worktree is locked")
	root.AddCommand(lock)
	root.AddCommand(&cobra.Command{Use: "unlock <branch-or-path>", Short: "Release a worktree lock", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := open(cmd)
			if err != nil {
				return err
			}
			return s.Unlock(cmd.Context(), args[0])
		}})
	var apply bool
	prune := &cobra.Command{Use: "prune", Short: "Preview stale registrations; use --apply to prune now", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := open(cmd)
			if err != nil {
				return err
			}
			text, err := s.Prune(cmd.Context(), apply)
			if err != nil {
				return err
			}
			if text == "" {
				text = "No stale worktree registrations.\n"
			}
			_, err = fmt.Fprint(out, text)
			return err
		}}
	prune.Flags().BoolVar(&apply, "apply", false, "Remove stale registrations instead of previewing")
	root.AddCommand(prune)
	root.AddCommand(shellCommand(out))
	return root
}

func shellCommand(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{Use: "shell", Short: "Install current-shell navigation and completions", Args: cobra.NoArgs}
	init := &cobra.Command{Use: "init <bash|zsh|fish|powershell>", Short: "Print navigation and completion initialization code", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			executable, err := os.Executable()
			if err != nil {
				return err
			}
			text, err := shell.Init(args[0], executable)
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(out, text)
			return err
		}}
	cmd.AddCommand(init)
	for _, action := range []string{"install", "status", "uninstall"} {
		var selectedShell string
		sub := &cobra.Command{Use: action, Short: map[string]string{
			"install":   "Install wt navigation and completions without replacing existing shell configuration",
			"status":    "Inspect installed shell integration",
			"uninstall": "Remove only shell integration owned by wt",
		}[action], Args: cobra.NoArgs,
			RunE: func(_ *cobra.Command, _ []string) error {
				name := selectedShell
				if name == "" {
					name = shell.Detect()
				}
				var text string
				var err error
				switch action {
				case "install":
					var executable string
					executable, err = os.Executable()
					if err == nil {
						text, err = shell.Install(name, executable)
					}
				case "status":
					text, err = shell.Status(name)
				case "uninstall":
					text, err = shell.Uninstall(name)
				}
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(out, strings.TrimRight(text, "\n"))
				return err
			}}
		sub.Flags().StringVar(&selectedShell, "shell", "", "Shell to configure: bash, zsh, fish or powershell (default: detected shell)")
		cmd.AddCommand(sub)
	}
	return cmd
}

func printList(out io.Writer, trees []worktree.Worktree) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(w, "BRANCH\tSTATE\tPATH"); err != nil {
		return err
	}
	for _, tree := range trees {
		branch := tree.Branch
		if tree.Detached {
			branch = "(detached " + shortHead(tree.Head) + ")"
		}
		if tree.Bare {
			branch = "(bare)"
		}
		if branch == "" {
			branch = "(unborn)"
		}
		var state []string
		switch {
		case tree.Missing:
			state = append(state, "missing")
		case tree.Bare: // There is no checkout to inspect.
		case tree.Status.Error != "":
			state = append(state, "status error: "+tree.Status.Error)
		case tree.Status.Dirty():
			state = append(state, fmt.Sprintf("%d staged, %d unstaged, %d untracked, %d ignored", tree.Status.Staged, tree.Status.Unstaged, tree.Status.Untracked, tree.Status.Ignored))
		default:
			state = append(state, "clean")
		}
		if tree.Status.Gone {
			state = append(state, "upstream gone")
		}
		if tree.Main {
			state = append(state, "main")
		}
		if tree.Current {
			state = append(state, "here")
		}
		if tree.Locked {
			state = append(state, "locked")
		}
		if tree.Prunable {
			state = append(state, "prunable")
		}
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\n", printable(branch), printable(strings.Join(state, " · ")), printable(tree.Path)); err != nil {
			return err
		}
	}
	return w.Flush()
}

func shortHead(head string) string {
	if len(head) > 8 {
		return head[:8]
	}
	return head
}

func printable(value string) string {
	if strings.ContainsFunc(value, unicode.IsControl) {
		return strconv.Quote(value)
	}
	return value
}
