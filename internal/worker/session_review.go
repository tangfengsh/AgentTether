package worker

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

func (w *taskWorker) rememberReviewContext(ctx context.Context, taskID, cwd string) {
	record, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var base string
	if git, err := exec.LookPath("git"); err == nil {
		base = reviewHead(record, git, cwd)
	}
	_, _ = w.outbox.db.ExecContext(record,
		`INSERT OR IGNORE INTO task_review_contexts(owner,task_id,cwd,base) VALUES(?,?,?,?)`,
		replyOwner(w.identity), taskID, cwd, base)
}

func (w *taskWorker) readSessionDiff(media attachmentTransport, read protocol.SessionDiffRead) {
	defer func() {
		w.readingSessionDiff.Store(false)
		w.notify()
	}()
	ctx, cancel := context.WithTimeout(w.ctx, 7*time.Second)
	cwd, taskBase, err := w.sessionReviewWorkspace(ctx, read)
	diff := protocol.SessionDiff{Error: "review_diff_workspace"}
	if err == nil && read.Tool != nil {
		cancel()
		ctx, cancel = context.WithTimeout(w.ctx, 17*time.Second)
		diff.Result, diff.Error = w.workspaceRequest(ctx, cwd, read)
	} else if err == nil {
		diff = readWorkspaceDiff(ctx, cwd, taskBase)
	}
	cancel()
	body, err := json.Marshal(diff)
	if err != nil {
		return
	}
	send, stop := context.WithTimeout(w.ctx, 6*time.Second)
	defer stop()
	response, err := media.request(send, w.identity, protocol.SessionDiffProof, http.MethodPost, "/v1/workers/session-diff/"+read.ID, body)
	if err == nil {
		response.Body.Close()
	}
}

func (w *taskWorker) sessionReviewWorkspace(ctx context.Context, read protocol.SessionDiffRead) (string, string, error) {
	cfg, err := w.loadConfig()
	if err != nil {
		return "", "", err
	}
	if protocol.MemberTask(read.TaskID) {
		if read.ThreadID != protocol.SharedReviewScope || !protocol.ValidID(read.TaskID) || !protocol.ValidDispatchWorkspace(read.ProjectID) {
			return "", "", errors.New("invalid shared review scope")
		}
		if _, err = w.resolveManagedProject(ctx, cfg, read.ProjectID); err != nil {
			return "", "", err
		}
		var saved, base string
		err = w.outbox.db.QueryRowContext(ctx, `SELECT cwd,base FROM task_review_contexts WHERE owner=? AND task_id=?`, replyOwner(w.identity), read.TaskID).Scan(&saved, &base)
		if err != nil {
			return "", "", err
		}
		root, err := canonicalRoot(filepath.Join(filepath.Dir(w.path), "shared-tasks"))
		if err != nil {
			return "", "", err
		}
		expected := filepath.Join(root, read.TaskID, "checkout")
		actual, err := canonicalRoot(expected)
		metadata, e := os.Lstat(filepath.Join(expected, ".git"))
		if err != nil || actual != expected || saved != expected || e != nil || !metadata.IsDir() || !validReviewCommit(base) {
			return "", "", errors.New("shared checkout unavailable")
		}
		return saved, base, nil
	}
	if read.TaskID != "" && read.ThreadID == "" && protocol.ValidID(read.TaskID) && protocol.ValidDispatchWorkspace(read.ProjectID) {
		var cwd string
		if read.ProjectID == protocol.DefaultWorkspaceID {
			cwd, err = resolveDefaultWorkspace(w.path, false)
		} else {
			cwd, err = w.resolveManagedProject(ctx, cfg, read.ProjectID)
		}
		if err != nil {
			return "", "", err
		}
		workflow, err := w.workflowReviewWorkspace(ctx, read, cwd)
		if err != nil {
			return "", "", err
		}
		if workflow != nil {
			return workflow.checkout, workflow.base, nil
		}
		var original, base string
		err = w.outbox.db.QueryRowContext(ctx, `SELECT cwd,base FROM task_review_contexts WHERE owner=? AND task_id=?`,
			replyOwner(w.identity), read.TaskID).Scan(&original, &base)
		if errors.Is(err, sql.ErrNoRows) {
			return cwd, "", nil
		}
		if err == nil && original != cwd {
			err = errors.New("the task workspace directory changed")
		}
		return cwd, base, err
	}
	if read.TaskID != "" || !protocol.ValidID(read.ThreadID) || !protocol.ValidObservationScope(read.ProjectID) ||
		!protocol.ValidAgent(read.Agent) {
		return "", "", errors.New("invalid review scope")
	}
	project, _ := cfg.workspace(read.ProjectID)
	if cfg.ObserveSince == 0 {
		return "", "", errors.New("session observation is disabled")
	}
	if slices.Contains(project.BlockedCodexThreads, read.ThreadID) {
		return "", "", errors.New("session sharing was revoked")
	}
	var cwd string
	err = w.outbox.db.QueryRowContext(ctx, `SELECT cwd FROM observation_cursor WHERE native_id=? AND cwd<>''
		ORDER BY updated_at DESC LIMIT 1`, read.ThreadID).Scan(&cwd)
	if err != nil {
		return "", "", err
	}
	cwd, err = canonicalRoot(cwd)
	if err != nil {
		return "", "", err
	}
	if projectForCWD(cfg, cwd) != read.ProjectID ||
		(read.Agent != protocol.AgentCodex && !cfg.ObserveAllAgentSessions) {
		return "", "", errors.New("the original session directory is no longer shared")
	}
	return cwd, "", nil
}

func (w *taskWorker) workflowReviewWorkspace(ctx context.Context, read protocol.SessionDiffRead, root string) (*workflowWorkspace, error) {
	var workspace workflowWorkspace
	var source, project string
	err := w.outbox.db.QueryRowContext(ctx, `SELECT project_id,project_root,repo,checkout,directory,base
		FROM workflow_workspaces WHERE owner=? AND task_id=?`, replyOwner(w.identity), read.TaskID).
		Scan(&project, &source, &workspace.repository, &workspace.checkout, &workspace.directory, &workspace.base)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if root != "" && source != root || project != read.ProjectID {
		return nil, errors.New("workflow project is no longer authorized")
	}
	for _, path := range []string{workspace.repository, workspace.checkout, workspace.directory} {
		resolved, err := canonicalRoot(path)
		if err != nil || resolved != path {
			return nil, errors.New("workflow workspace changed")
		}
	}
	if !withinProject(source, workspace.repository) || !withinProject(workspace.checkout, workspace.directory) {
		return nil, errors.New("workflow workspace changed")
	}
	return &workspace, nil
}

func readWorkspaceDiff(ctx context.Context, cwd, taskBase string) protocol.SessionDiff {
	git, err := exec.LookPath("git")
	if err != nil {
		return protocol.SessionDiff{Error: "review_diff_git_unavailable"}
	}
	inside, err := reviewGit(ctx, git, cwd, 32, nil, "rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(inside.String()) != "true" {
		return protocol.SessionDiff{Error: "review_diff_not_git"}
	}
	head := reviewHead(ctx, git, cwd)
	base := head
	if validReviewCommit(taskBase) {
		if _, err := reviewGit(ctx, git, cwd, 32, nil, "cat-file", "-e", taskBase+"^{tree}"); err == nil {
			base = taskBase
		}
	}
	tree := base
	if tree == "" {
		empty, err := reviewGit(ctx, git, cwd, 80, nil, "hash-object", "-t", "tree", "--stdin")
		if err != nil || !validReviewCommit(strings.TrimSpace(empty.String())) {
			return protocol.SessionDiff{Error: "review_diff_read_failed"}
		}
		tree = strings.TrimSpace(empty.String())
	}
	filters, err := disabledReviewFilters(ctx, git, cwd)
	if err != nil {
		return protocol.SessionDiff{Error: "review_diff_read_failed"}
	}
	patch, err := reviewGit(ctx, git, cwd, protocol.MaxDiffPatch, filters, "diff", "--patch",
		"--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--no-relative", "--ignore-submodules=dirty", "--submodule=short",
		"--src-prefix=a/", "--dst-prefix=b/", "--line-prefix=", tree, "--", ".")
	if (err != nil && !patch.truncated) || ctx.Err() != nil {
		return protocol.SessionDiff{Error: "review_diff_read_failed"}
	}
	paths, err := reviewGit(ctx, git, cwd, 16<<10, filters, "ls-files", "--others", "--exclude-standard", "--full-name", "-z", "--", ".")
	if (err != nil && !paths.truncated) || ctx.Err() != nil {
		return protocol.SessionDiff{Error: "review_diff_read_failed"}
	}
	names := strings.Split(paths.String(), "\x00")
	names = names[:len(names)-1]
	diff := protocol.SessionDiff{Base: base, TaskBase: base != "" && base == taskBase,
		Patch: strings.ToValidUTF8(patch.completeLines(), "?"), Truncated: patch.truncated || paths.truncated || len(names) > protocol.MaxDiffUntracked}
	for _, name := range names[:min(len(names), protocol.MaxDiffUntracked)] {
		diff.Untracked = append(diff.Untracked, strings.ToValidUTF8(name, "?"))
	}
	return diff
}

func reviewHead(ctx context.Context, git, cwd string) string {
	output, err := reviewGit(ctx, git, cwd, 80, nil, "rev-parse", "--verify", "HEAD")
	head := strings.TrimSpace(output.String())
	if err != nil || !validReviewCommit(head) {
		return ""
	}
	return head
}

func validReviewCommit(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// Git uses clean filters when comparing files in a working tree. Disable
// executable filter drivers as well as external diff and textconv helpers.
func disabledReviewFilters(ctx context.Context, git, cwd string) ([]string, error) {
	options, err := reviewGit(ctx, git, cwd, 8<<10, nil, "config", "--null", "--name-only", "--get-regexp", "^filter\\..*\\.(clean|smudge|process|required)$")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && options.buf.Len() == 0 && !options.truncated {
		return nil, nil
	}
	if err != nil || options.truncated {
		return nil, errors.New("git filter configuration could not be read")
	}
	var result []string
	seen := map[string]bool{}
	for _, key := range strings.Split(strings.TrimSuffix(options.String(), "\x00"), "\x00") {
		if strings.ContainsAny(key, "=\r\n") {
			return nil, errors.New("git filter could not be disabled")
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		value := ""
		if strings.HasSuffix(key, ".required") {
			value = "false"
		}
		result = append(result, "-c", key+"="+value)
	}
	return result, nil
}

type reviewOutput struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (o *reviewOutput) Write(value []byte) (int, error) {
	remaining := o.limit - o.buf.Len()
	if len(value) <= remaining {
		return o.buf.Write(value)
	}
	_, _ = o.buf.Write(value[:remaining])
	o.truncated = true
	return remaining, errors.New("git review limit reached")
}

func (o *reviewOutput) String() string { return o.buf.String() }

func (o *reviewOutput) completeLines() string {
	if o.truncated {
		end := bytes.LastIndexByte(o.buf.Bytes(), '\n') + 1
		return string(o.buf.Bytes()[:end])
	}
	return o.String()
}

func reviewGit(ctx context.Context, git, cwd string, limit int, options []string, args ...string) (*reviewOutput, error) {
	flags := []string{"--no-pager", "-c", "core.fsmonitor=false", "-c", "core.quotePath=false", "-c", "core.attributesFile=" + os.DevNull}
	cmd := exec.CommandContext(ctx, git, append(append(flags, options...), args...)...)
	cmd.Dir = cwd
	for _, value := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(value), "GIT_") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_ATTR_NOSYSTEM=1", "LC_ALL=C")
	output := &reviewOutput{limit: limit}
	cmd.Stdout, cmd.Stderr = output, io.Discard
	cmd.WaitDelay = 200 * time.Millisecond
	return output, cmd.Run()
}
