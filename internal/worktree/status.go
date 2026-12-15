package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Inspect never substitutes a clean status for an unavailable checkout, failed
// command, or malformed response. Removal must honor Error even when forced.
func (s *Service) Inspect(ctx context.Context, path string) Status {
	if err := ctx.Err(); err != nil {
		return Status{Error: err.Error()}
	}
	path, err := canonicalPath(s.Directory, path)
	if err != nil {
		return Status{Error: err.Error()}
	}
	info, err := os.Stat(path)
	if err != nil {
		return Status{Error: fmt.Sprintf("cannot inspect worktree %q: %v", path, err)}
	}
	if !info.IsDir() {
		return Status{Error: fmt.Sprintf("worktree %q is not a directory", path)}
	}
	// A deleted .git file must not make Git silently inspect an ancestor
	// repository; likewise, a replacement checkout must belong to this service.
	toplevel, err := gitPath(ctx, path, "--show-toplevel")
	if err != nil {
		return Status{Error: err.Error()}
	}
	if !samePath(toplevel, path) {
		return Status{Error: fmt.Sprintf("%q is not a checkout root; Git found %q instead", path, toplevel)}
	}
	common, err := gitPath(ctx, path, "--git-common-dir")
	if err != nil {
		return Status{Error: err.Error()}
	}
	if !samePath(common, s.commonDir) {
		return Status{Error: fmt.Sprintf("worktree %q belongs to a different Git repository", path)}
	}
	output, diagnostics, err := invokeGit(ctx, path, false, "status", "--porcelain=v2", "-z", "--branch", "--ahead-behind", "--untracked-files=all", "--ignored=traditional", "--ignore-submodules=none")
	if err != nil {
		return Status{Error: err.Error()}
	}
	status, head, err := parseStatus(output)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	if detail := strings.TrimSpace(string(diagnostics)); detail != "" {
		// Git may exit successfully after warning about unreadable directories.
		// Such a partial scan cannot authorize removal, including forced removal.
		status.Error = "Git status reported an incomplete or uncertain scan: " + detail
		return status
	}
	if head == "(initial)" {
		return status
	}
	subject, err := runGit(ctx, path, false, "show", "--no-patch", "--no-notes", "--no-show-signature", "--format=%s", "--end-of-options", head, "--")
	if err != nil {
		status.Error = fmt.Sprintf("read HEAD subject: %v", err)
		return status
	}
	status.Subject = strings.TrimSuffix(string(subject), "\n")
	return status
}

func parseStatus(data []byte) (Status, string, error) {
	var status Status
	var head string
	var divergence bool
	for len(data) > 0 {
		end := bytes.IndexByte(data, 0)
		if end < 0 {
			return status, head, errors.New("Git returned unterminated status porcelain data")
		}
		record := data[:end]
		data = data[end+1:]
		if len(record) == 0 {
			return status, head, errors.New("Git returned an empty status record")
		}
		switch record[0] {
		case '#':
			line := string(record)
			switch {
			case strings.HasPrefix(line, "# branch.oid "):
				head = strings.TrimPrefix(line, "# branch.oid ")
				if head != "(initial)" && !objectID(head) {
					return status, head, errors.New("Git returned an invalid status commit ID")
				}
			case strings.HasPrefix(line, "# branch.upstream "):
				status.Upstream = strings.TrimPrefix(line, "# branch.upstream ")
			case strings.HasPrefix(line, "# branch.ab "):
				counts := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
				if len(counts) != 2 || len(counts[0]) < 2 || counts[0][0] != '+' || len(counts[1]) < 2 || counts[1][0] != '-' {
					return status, head, errors.New("Git returned invalid ahead/behind counts")
				}
				ahead, aheadErr := strconv.Atoi(counts[0][1:])
				behind, behindErr := strconv.Atoi(counts[1][1:])
				if aheadErr != nil || behindErr != nil || ahead < 0 || behind < 0 {
					return status, head, errors.New("Git returned invalid ahead/behind counts")
				}
				status.Ahead, status.Behind = ahead, behind
				divergence = true
			}
		case '1', '2', 'u':
			fields := 9
			if record[0] == '2' {
				fields = 10
			} else if record[0] == 'u' {
				fields = 11
			}
			staged, unstaged, err := statusColumns(record, fields)
			if err != nil {
				return status, head, err
			}
			if record[0] == 'u' {
				status.Staged++
				status.Unstaged++
			} else {
				if staged != '.' {
					status.Staged++
				}
				if unstaged != '.' || record[5] == 'S' && (record[6] != '.' || record[7] != '.' || record[8] != '.') {
					status.Unstaged++
				}
			}
			if record[0] == '2' {
				// Renames/copies have a second NUL-terminated path. It is not
				// another status record, even if its filename looks like one.
				end = bytes.IndexByte(data, 0)
				if end <= 0 {
					return status, head, errors.New("Git returned a rename without its original path")
				}
				data = data[end+1:]
			}
		case '?', '!':
			if len(record) < 3 || record[1] != ' ' {
				return status, head, errors.New("Git returned an invalid untracked or ignored record")
			}
			if record[0] == '?' {
				status.Untracked++
			} else {
				status.Ignored++
			}
		default:
			return status, head, fmt.Errorf("Git returned an unknown status record %q", record[0])
		}
	}
	if head == "" {
		return status, head, errors.New("Git status did not report a HEAD state")
	}
	// Git names a configured upstream but omits its counts once the upstream
	// branch is gone. That is a known state, and no reason to refuse removal.
	status.Gone = status.Upstream != "" && !divergence && head != "(initial)"
	return status, head, nil
}

func statusColumns(record []byte, fields int) (byte, byte, error) {
	if len(record) < 10 || record[1] != ' ' || record[4] != ' ' || record[9] != ' ' {
		return 0, 0, errors.New("Git returned an invalid tracked status record")
	}
	remaining := record
	for range fields - 1 {
		separator := bytes.IndexByte(remaining, ' ')
		if separator <= 0 {
			return 0, 0, errors.New("Git returned an incomplete tracked status record")
		}
		remaining = remaining[separator+1:]
	}
	if len(remaining) == 0 {
		return 0, 0, errors.New("Git returned a tracked status record without a path")
	}
	return record[2], record[3], nil
}
