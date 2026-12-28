package runner

import (
	"context"
	"strconv"
	"strings"

	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/runner/outbound"
)

type DockerPreflight struct {
	Reason         string
	Workspaces     []DockerWorkspaceCheck
	ActiveTasks    int64
	ActiveSessions int64
}

type DockerWorkspaceCheck struct {
	Path      string
	Reason    string
	Modified  *int64
	Untracked *int64
	Unpushed  *int64
}

func (d *DockerRunners) Preflight(ctx context.Context, id string) (DockerPreflight, error) {
	row, err := d.q.GetDockerRunner(ctx, id)
	if err != nil {
		return DockerPreflight{}, err
	}
	paths, err := d.q.DockerRunnerWorkspaces(ctx, id)
	if err != nil {
		return DockerPreflight{}, err
	}
	sessions, err := d.q.DockerRunnerActiveSessions(ctx, id)
	if err != nil {
		return DockerPreflight{}, err
	}
	tasks, err := d.q.DockerRunnerActiveTasks(ctx, id)
	if err != nil {
		return DockerPreflight{}, err
	}
	out := DockerPreflight{
		ActiveTasks: tasks, ActiveSessions: sessions, Workspaces: make([]DockerWorkspaceCheck, len(paths)),
	}
	for i, path := range paths {
		out.Workspaces[i].Path = path
	}
	if len(paths) == 0 {
		out.Reason = "No workspace paths are recorded."
		return out, nil
	}
	client := d.runners.online(id)
	if row.Phase != "ready" || client == nil {
		out.Reason = "The Runner is offline or unavailable."
		return out, nil
	}
	for i, path := range paths {
		out.Workspaces[i] = inspectGitWorkspace(ctx, client, path)
		if out.Workspaces[i].Reason != "" {
			out.Reason = "Some workspace checks could not finish."
		}
	}
	return out, nil
}

func inspectGitWorkspace(ctx context.Context, client *outbound.Client, path string) DockerWorkspaceCheck {
	out := DockerWorkspaceCheck{Path: path}
	status, ok := preflightGit(ctx, client, path, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if !ok {
		out.Reason = "Git status failed or the path is outside a Git workspace."
		return out
	}
	var modified, untracked int64
	skip := false
	for entry := range strings.SplitSeq(strings.TrimSuffix(status, "\x00"), "\x00") {
		if skip {
			skip = false
			continue
		}
		if len(entry) < 3 {
			if status == "" {
				break
			}
			out.Reason = "Git returned an invalid status."
			return out
		}
		if entry[:2] == "??" {
			untracked++
			continue
		}
		modified++
		skip = strings.ContainsAny(entry[:2], "RC")
	}
	out.Modified, out.Untracked = new(modified), new(untracked)
	count, ok := preflightGit(ctx, client, path, "rev-list", "--count", "@{upstream}..HEAD", "--")
	unpushed, err := strconv.ParseInt(strings.TrimSpace(count), 10, 64)
	if !ok || err != nil || unpushed < 0 {
		out.Reason = "Git could not check unpushed commits. The branch may have no upstream."
		return out
	}
	out.Unpushed = new(unpushed)
	return out
}

func preflightGit(ctx context.Context, client *outbound.Client, cwd string, args ...string) (string, bool) {
	argv := append([]string{"git", "--no-optional-locks", "-c", "core.fsmonitor=false"}, args...)
	var stdout strings.Builder
	truncated := false
	code, err := client.Exec(ctx, argv, outbound.ExecParams{
		Cwd: cwd, Env: map[string]string{"GIT_TERMINAL_PROMPT": "0", "GIT_NO_LAZY_FETCH": "1"}, Timeout: new(10.0),
	}, func(text string, stream env.ShellStream) {
		if stream != env.ShellStdout {
			return
		}
		if stdout.Len()+len(text) > 1024*1024 {
			truncated = true
			return
		}
		stdout.WriteString(text)
	})
	return stdout.String(), err == nil && code == 0 && !truncated
}
