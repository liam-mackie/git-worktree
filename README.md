# wt

[![CI](https://github.com/liam-mackie/git-worktree/actions/workflows/ci.yml/badge.svg)](https://github.com/liam-mackie/git-worktree/actions/workflows/ci.yml)

wt is a terminal picker for Git worktrees. Run it inside a repository, type a few letters of a branch name and press Enter. If that branch already has a worktree, you land in it. If it doesn't, wt makes one in a folder beside your checkout and drops you there.

It keeps no state of its own. Everything on screen comes from `git worktree`, so the two never disagree.

wt ships as a single binary and needs Git 2.31 or newer.

<img src="docs/find.png" alt="Typing part of a branch name lists its worktree, a matching remote branch and the option to create a new one" width="720">

Tab opens the options for whichever row is highlighted. On a worktree that means open, remove, move and lock. On a branch you're about to create, it's where you choose what to start from.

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
```

`wt --help` lists the rest.

## License

[MIT](LICENSE)

[releases]: https://github.com/liam-mackie/git-worktree/releases
