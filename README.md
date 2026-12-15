# wt

[![CI](https://github.com/liam-mackie/git-worktree/actions/workflows/ci.yml/badge.svg)](https://github.com/liam-mackie/git-worktree/actions/workflows/ci.yml)

wt is a terminal picker for Git worktrees. Run it inside a repository, type a few letters of a branch name and press Enter. If that branch already has a worktree, you land in it. If it doesn't, wt makes one in a folder beside your checkout and drops you there.

It keeps no state of its own. Everything on screen comes from `git worktree`, so the two never disagree.

wt ships as a single binary and needs Git 2.31 or newer.

<img src="docs/find.png" alt="Typing part of a branch name lists its worktree, a matching remote branch and the option to create a new one" width="720">

Tab opens the options for whichever row is highlighted. On a worktree that means open, remove, move and lock. On a branch you're about to create, it's where you choose what to start from.

Ctrl+D on a worktree skips the options and asks whether to remove it. A worktree whose remote branch has been deleted, which is how a merged pull request ends up, shows as `gone`. If it has no uncommitted changes, Remove is already highlighted, so Ctrl+D then Enter clears it out. One row further down removes the worktree and deletes its local branch too.

<img src="docs/options.png" alt="The options for one worktree: open, remove, move and lock" width="720">

<img src="docs/create.png" alt="Creating a new worktree from a chosen base branch" width="720">

## Installing

Grab the archive for your platform from the [releases page][releases], unpack it and put `wt` somewhere on your `PATH`. If you have Go installed, this does the same job:

```
go install github.com/liam-mackie/git-worktree/cmd/wt@latest
```

A program can't change the directory of the shell that started it, so run this once and pressing Enter in wt will move your shell to the worktree you picked:

```
wt shell install
```

That covers bash, zsh, fish and PowerShell. It prints one line to run so your current session picks the change up.

On Windows the name `wt` also belongs to Windows Terminal. Once the shell integration is installed, typing `wt` in PowerShell runs this tool.

## Using it

```
wt                                   open the picker
wt switch feature/login              go straight to a worktree
wt new feature/billing --from main   create a branch and its worktree
wt list                              print every worktree and its state
wt remove feature/login              delete a worktree, keep the branch
wt rm --gone                         delete every worktree whose remote branch was deleted
```

`wt rm --gone` doesn't fetch, so run `git fetch --prune` first. It leaves alone any worktree with uncommitted changes and tells you which.

Add `--delete-branch` to either form to delete the local branch as well. A branch whose remote branch was deleted goes unconditionally, unpushed commits included. Any other branch goes only if Git considers it merged. wt prints the commit each deleted branch pointed at, so `git branch <name> <commit>` brings one back.

`wt --help` lists the rest.

## Pull requests

Type `#123` into the picker, or paste a pull request's URL, and press Enter. wt asks the GitHub CLI to fetch it and gives it a worktree of its own. `wt pr 123` does the same from the command line. You need `gh` installed and signed in.

## Settings

Settings go in a TOML file called `wt/config.toml` in your config folder. That's `~/.config` on macOS and Linux, `%AppData%` on Windows. The top of the file applies to every repository, and a `[repo.<name>]` table applies to the repository whose folder has that name.

```toml
path  = 'W:\git\worktrees\{repo}\{branch}'
copy  = [".env"]

[repo.calamari]
path  = 'W:\git\worktrees\{repo}\{branch-path}'
copy  = [".env", "config/*.local.json"]
setup = "npm install"
```

A repository can also carry its own `.wt.toml` at the top of its main checkout, with the same three keys. The narrowest setting wins: the repository's own file, then its table, then the top of the shared file.

`path` is where new worktrees go, and it has three placeholders. `{repo}` is the repository's folder name. `{branch}` is the branch with its slashes turned into hyphens, so `lm/test` becomes `lm-test`. `{branch-path}` keeps the slashes as folders, which gives `lm\test` on Windows. With the table above, `release/2020.4` in calamari lands in `W:\git\worktrees\calamari\release\2020.4`. Use single quotes around Windows paths so the backslashes are taken literally. Leave `path` out and worktrees sit beside the checkout in `<repo>.worktrees`.

`copy` lists files, folders or globs to copy from the main checkout into each new worktree. It never replaces a file Git checked out, which suits untracked things like `.env`.

`setup` is a command that runs in the new worktree once the copies are done. Git's own shell runs it, so the same line works on Windows. It can read `WT_MAIN`, `WT_WORKTREE` and `WT_BRANCH`.

## License

[MIT](LICENSE)

[releases]: https://github.com/liam-mackie/git-worktree/releases
