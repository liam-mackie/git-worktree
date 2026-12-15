package worktree

// Worktree is Git's registered checkout plus its current local status.
type Worktree struct {
	Path        string `json:"path"`
	Branch      string `json:"branch,omitempty"`
	Head        string `json:"head,omitempty"`
	Main        bool   `json:"main"`
	Current     bool   `json:"current"`
	Bare        bool   `json:"bare"`
	Detached    bool   `json:"detached"`
	Locked      bool   `json:"locked"`
	LockReason  string `json:"lock_reason,omitempty"`
	Prunable    bool   `json:"prunable"`
	PruneReason string `json:"prune_reason,omitempty"`
	Missing     bool   `json:"missing"`
	Status      Status `json:"status"`
}

type Status struct {
	Staged    int    `json:"staged"`
	Unstaged  int    `json:"unstaged"`
	Untracked int    `json:"untracked"`
	Ignored   int    `json:"ignored"`
	Upstream  string `json:"upstream,omitempty"`
	// Gone reports an upstream whose branch no longer exists, which is what a
	// merged pull request leaves behind once its branch is deleted and pruned.
	Gone    bool   `json:"upstream_gone"`
	Ahead   int    `json:"ahead"`
	Behind  int    `json:"behind"`
	Subject string `json:"subject,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Dirty reports staged, unstaged, or untracked changes, excluding ignored files.
func (s Status) Dirty() bool { return s.Staged+s.Unstaged+s.Untracked > 0 }

type Ref struct {
	Name   string
	Remote bool
	// LocalName is the default local branch for a configured remote ref.
	LocalName string
}
