package worker

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
)

type workflowWorkspace struct {
	git, hooks, repository, checkout, directory string
	base, commit                                string
}

func (w *taskWorker) runWorkflowTask(ctx context.Context, cfg Config, root string, job protocol.Dispatch, controls <-chan protocol.Control, emit func(protocol.Event)) {
	failed := func(err error) {
		log.Printf("workflow task %s: %v", job.TaskID, err)
		emit(protocol.Event{Kind: "failed", Text: err.Error()})
	}
	if !job.Workflow.Valid() {
		failed(errors.New("workflow_invalid"))
		return
	}
	setup, cancel := context.WithTimeout(ctx, 4*time.Minute)
	ws, err := w.prepareWorkflowWorkspace(setup, root, job)
	cancel()
	if err != nil {
		failed(err)
		return
	}
	if job.Workflow.Seed && job.Workflow.OriginalBase == "" {
		emit(protocol.Event{Kind: "running"})
		emit(protocol.Event{Kind: "completed", Workflow: &protocol.WorkflowResult{Base: ws.base, Commit: ws.base}})
		return
	}
	if _, err := w.outbox.db.ExecContext(ctx, `INSERT INTO workflow_workspaces(owner,task_id,project_id,project_root,repo,checkout,directory,base)
		VALUES(?,?,?,?,?,?,?,?)`, replyOwner(w.identity), job.TaskID, job.ProjectID, root, ws.repository, ws.checkout, ws.directory, ws.base); err != nil {
		failed(errors.New("workflow_workspace_unavailable"))
		return
	}
	spec := *job.Workflow
	if spec.Seed {
		emit(protocol.Event{Kind: "running"})
		export, stop := context.WithTimeout(ctx, 4*time.Minute)
		defer stop()
		ws.base = spec.OriginalBase
		if _, err := ws.command(export, ws.checkout, "merge-base", "--is-ancestor", ws.base, ws.commit); err != nil {
			failed(errors.New("workflow_base_unavailable"))
			return
		}
		if err := w.publishWorkflowBundle(export, job, ws, ws.commit); err != nil {
			failed(err)
			return
		}
		emit(protocol.Event{Kind: "completed", Workflow: &protocol.WorkflowResult{Base: ws.commit, Commit: ws.commit}})
		return
	}
	if spec.Merge != "" {
		emit(protocol.Event{Kind: "running"})
		mergeCtx, stop := context.WithTimeout(ctx, 4*time.Minute)
		defer stop()
		if err := w.mergeWorkflowParts(mergeCtx, job, ws); err != nil {
			failed(err)
			return
		}
		result, err := w.completeWorkflowTask(mergeCtx, job, ws, "")
		if err != nil {
			failed(err)
			return
		}
		emit(protocol.Event{Kind: "completed", Workflow: &result})
		return
	}
	job.Prompt += spec.Handoff + workflowInstructions(spec, ws)
	var assistantText string
	report := func(text string) {
		assistantText += text
		if len(assistantText) > 2048 {
			assistantText = assistantText[len(assistantText)-2048:]
		}
	}
	emitChecked := func(e protocol.Event) {
		if e.Kind == "running" && spec.Role != protocol.WorkflowDevelop {
			e.Workflow = &protocol.WorkflowResult{Base: ws.base, Commit: ws.commit}
		}
		if e.Kind == "completed" {
			complete, stop := context.WithTimeout(ctx, 4*time.Minute)
			result, err := w.completeWorkflowTask(complete, job, ws, assistantText)
			stop()
			if err != nil {
				failed(err)
				return
			}
			e.Workflow = &result
		}
		emit(e)
	}
	switch job.Agent {
	case protocol.AgentCodex:
		codex.Run(ctx, codex.Options{Binary: cfg.CodexBinary, Root: ws.directory, Task: job, AssistantText: report}, controls, emitChecked)
	case protocol.AgentClaudeCode:
		kind, detail := runClaudeTaskWithModel(ctx, claudeBinary(), ws.directory, job.Prompt, spec.Model, controls, emitChecked, report)
		emitChecked(protocol.Event{Kind: kind, Text: detail})
	default:
		failed(errors.New("workflow_worker_unavailable"))
	}
}

func workflowDirectory(root, relative string) (string, error) {
	path := filepath.FromSlash(relative)
	if relative != "" && !filepath.IsLocal(path) {
		return "", errors.New("workflow_directory_invalid")
	}
	directory, err := canonicalRoot(filepath.Join(root, path))
	if err != nil || !withinProject(root, directory) {
		return "", errors.New("workflow_directory_invalid")
	}
	return directory, nil
}

func (ws workflowWorkspace) command(ctx context.Context, cwd string, args ...string) ([]byte, error) {
	gitArgs := []string{"-C", cwd, "-c", "core.hooksPath=" + ws.hooks, "-c", "core.longpaths=true",
		"-c", "submodule.recurse=false", "-c", "gc.auto=0"}
	cmd := exec.CommandContext(ctx, ws.git, append(gitArgs, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return out, nil
}

func (ws workflowWorkspace) revision(ctx context.Context, cwd, ref string) string {
	output, err := ws.command(ctx, cwd, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	commit := strings.TrimSpace(string(output))
	if err != nil || !protocol.ValidWorkflowCommit(commit) {
		return ""
	}
	return commit
}

func (w *taskWorker) prepareWorkflowWorkspace(ctx context.Context, root string, job protocol.Dispatch) (workflowWorkspace, error) {
	spec := job.Workflow
	git, err := exec.LookPath("git")
	if err != nil {
		return workflowWorkspace{}, errors.New("workflow_git_missing")
	}
	repository, err := workflowDirectory(root, spec.Repository)
	if err != nil {
		return workflowWorkspace{}, err
	}
	state, err := filepath.Abs(filepath.Join(filepath.Dir(w.path), "workflow-worktrees"))
	if err != nil {
		return workflowWorkspace{}, errors.New("workflow_workspace_unavailable")
	}
	ws := workflowWorkspace{git: git, repository: repository, hooks: filepath.Join(state, "empty-hooks"),
		checkout: filepath.Join(state, job.TaskID, "checkout")}
	if err := os.MkdirAll(ws.hooks, 0700); err != nil {
		return ws, errors.New("workflow_workspace_unavailable")
	}
	top, err := ws.command(ctx, repository, "rev-parse", "--show-toplevel")
	if err != nil {
		return ws, errors.New("workflow_repository_invalid")
	}
	gitRoot, err := canonicalRoot(filepath.FromSlash(strings.TrimSpace(string(top))))
	if err != nil || !withinProject(repository, gitRoot) || !withinProject(gitRoot, repository) {
		return ws, errors.New("workflow_repository_invalid")
	}
	if spec.OriginalBase != "" && !spec.Seed {
		base := spec.Base
		if spec.Role == protocol.WorkflowDevelop {
			base = spec.BaseRef
		}
		if ws.revision(ctx, repository, base) != base {
			if ws.revision(ctx, repository, spec.OriginalBase) != spec.OriginalBase {
				return ws, errors.New("workflow_base_unavailable")
			}
			if err := os.MkdirAll(filepath.Dir(ws.checkout), 0700); err != nil {
				return ws, err
			}
			ws.base, ws.commit = spec.OriginalBase, base
			if err := w.importWorkflowBundle(ctx, job, ws, spec.BaseTask); err != nil {
				return ws, err
			}
		}
	}
	if spec.Seed && spec.OriginalBase == "" {
		ws.base = ws.revision(ctx, repository, spec.BaseRef)
		if ws.base == "" {
			return ws, errors.New("workflow_base_unavailable")
		}
		return ws, nil
	}
	if err := os.MkdirAll(filepath.Dir(ws.checkout), 0700); err != nil {
		return ws, errors.New("workflow_workspace_unavailable")
	}
	if spec.Role == protocol.WorkflowDevelop || spec.Seed {
		ws.base = ws.revision(ctx, repository, spec.BaseRef)
		ws.commit = ws.base
	} else {
		ws.base, ws.commit = spec.Base, spec.Commit
		if ws.revision(ctx, repository, ws.base) != ws.base {
			return ws, errors.New("workflow_base_unavailable")
		}
		if ws.base != ws.commit {
			if err := w.importWorkflowBundle(ctx, job, ws); err != nil {
				return ws, err
			}
		}
	}
	if ws.base == "" {
		return ws, errors.New("workflow_base_unavailable")
	}
	if ws.revision(ctx, repository, ws.commit) != ws.commit {
		return ws, errors.New("workflow_unverified_commit")
	}
	if _, err := ws.command(ctx, repository, "worktree", "add", "--detach", "--quiet", ws.checkout, ws.commit); err != nil {
		return ws, errors.New("workflow_workspace_unavailable")
	}
	ws.checkout, err = canonicalRoot(ws.checkout)
	if err != nil || ws.revision(ctx, ws.checkout, "HEAD") != ws.commit {
		return ws, errors.New("workflow_unverified_commit")
	}
	ws.directory, err = workflowDirectory(ws.checkout, spec.Module)
	return ws, err
}

func workflowInstructions(spec protocol.WorkflowTask, ws workflowWorkspace) string {
	scope := spec.Module
	if scope == "" {
		scope = "."
	}
	prefix := fmt.Sprintf("\n\nAgentTether workflow step: %s. Repository: %q. Module: %q. Initial commit: %s.\n"+
		"Use this isolated checkout. Work within the specified module. Leave push, merge and deployment to the operator. Answer in the language of the request.\n",
		spec.Role, ws.checkout, scope, ws.commit)
	verdict := workflowVerdictInstruction
	if spec.Slot != "" && (spec.Role == protocol.WorkflowReview || spec.Role == protocol.WorkflowRegression) {
		verdict += " Only for a confirmed code defect, give reproducible evidence and end with AT_WORKFLOW_DEFECT instead of AT_WORKFLOW_FAIL. Missing tools, permissions, or environment problems are never confirmed defects."
	}
	if spec.Role == protocol.WorkflowReview || spec.Role == protocol.WorkflowRegression {
		prefix += "First run git rev-parse HEAD here. It must equal the Initial commit above. Start your report with the short HEAD hash. " +
			"Recheck this HEAD from scratch, including after rework. Previous feedback and upstream reports are context only. " +
			"Do not switch revisions, extract other versions or reuse prior results. If HEAD differs or cannot be verified, stop and report AT_WORKFLOW_FAIL. "
		verdict += " Immediately before the final verdict line, write AT_WORKFLOW_COMMIT followed by a space and the full hash printed by git rev-parse HEAD on its own line. Use plain text without backticks."
	}
	switch spec.Role {
	case protocol.WorkflowDevelop:
		return prefix + "Implement the requested change. Leave the changes in this checkout for the Worker to create and transfer the local candidate commit. Summarize what changed."
	case protocol.WorkflowReview:
		return prefix + "Review HEAD using " + ws.base + " only as the left side of the diff. Keep source files unchanged. Report any blocking findings with file references. " + verdict
	case protocol.WorkflowRegression:
		return prefix + "Run the relevant regression tests for this exact candidate. Keep source files unchanged. Report the commands run, results and any report file paths. " + verdict
	default:
		return prefix + "Perform your assigned analysis and summarize the evidence and next steps. Do not modify source files or deploy. " + verdict
	}
}

const workflowVerdictInstruction = "On a final line, write AT_WORKFLOW_PASS if the check passed. Write AT_WORKFLOW_FAIL if it failed or could not be verified."

func (w *taskWorker) completeWorkflowTask(ctx context.Context, job protocol.Dispatch, ws workflowWorkspace, report string) (protocol.WorkflowResult, error) {
	if job.Workflow.Role == protocol.WorkflowDevelop {
		candidate, err := ws.snapshot(ctx, job.Workflow.Module)
		if err != nil {
			return protocol.WorkflowResult{}, err
		}
		if err := w.publishWorkflowBundle(ctx, job, ws, candidate); err != nil {
			return protocol.WorkflowResult{}, err
		}
		return protocol.WorkflowResult{Base: ws.base, Commit: candidate}, nil
	}
	if ws.revision(ctx, ws.checkout, "HEAD") != ws.commit {
		return protocol.WorkflowResult{}, errors.New("workflow_unverified_commit")
	}
	modified, err := ws.command(ctx, ws.checkout, "diff", "--name-only", "HEAD", "--")
	if err != nil || len(modified) != 0 {
		return protocol.WorkflowResult{}, errors.New("workflow_check_modified_files")
	}
	return workflowVerdict(*job.Workflow, ws, report)
}

func workflowVerdict(spec protocol.WorkflowTask, ws workflowWorkspace, report string) (protocol.WorkflowResult, error) {
	lines := strings.Split(strings.TrimSpace(report), "\n")
	lastLine := strings.TrimSpace(lines[len(lines)-1])
	check := spec.Role == protocol.WorkflowReview || spec.Role == protocol.WorkflowRegression
	// Both accepting and requesting rework depend on this exact candidate.
	if check && (lastLine == "AT_WORKFLOW_PASS" || lastLine == "AT_WORKFLOW_DEFECT") {
		if len(lines) < 2 || strings.TrimSpace(lines[len(lines)-2]) != "AT_WORKFLOW_COMMIT "+ws.commit {
			return protocol.WorkflowResult{}, errors.New("workflow_unverified_commit")
		}
	}
	switch lastLine {
	case "AT_WORKFLOW_PASS":
		return protocol.WorkflowResult{Base: ws.base, Commit: ws.commit}, nil
	case "AT_WORKFLOW_DEFECT":
		if spec.Slot != "" && check {
			return protocol.WorkflowResult{}, errors.New("workflow_defect")
		}
		return protocol.WorkflowResult{}, errors.New("workflow_check_failed")
	case "AT_WORKFLOW_FAIL":
		return protocol.WorkflowResult{}, errors.New("workflow_check_failed")
	default:
		return protocol.WorkflowResult{}, errors.New("workflow_verdict_missing")
	}
}

func (ws workflowWorkspace) snapshot(ctx context.Context, module string) (string, error) {
	if _, err := ws.command(ctx, ws.checkout, "merge-base", "--is-ancestor", ws.base, "HEAD"); err != nil {
		return "", errors.New("workflow_unverified_commit")
	}
	if _, err := ws.command(ctx, ws.checkout, "add", "--all", "--", "."); err != nil {
		return "", errors.New("workflow_snapshot_failed")
	}
	files, err := ws.command(ctx, ws.checkout, "diff", "--cached", "--name-only", "--no-renames", "-z", ws.base, "--")
	if err != nil {
		return "", errors.New("workflow_snapshot_failed")
	}
	if module != "" {
		for _, file := range strings.Split(strings.TrimRight(string(files), "\x00"), "\x00") {
			if file != "" && !strings.HasPrefix(file, module+"/") {
				return "", errors.New("workflow_changes_outside_module")
			}
		}
	}
	staged, err := ws.command(ctx, ws.checkout, "diff", "--cached", "--name-only", "HEAD", "--")
	if err != nil {
		return "", errors.New("workflow_snapshot_failed")
	}
	if len(staged) != 0 {
		if _, err := ws.command(ctx, ws.checkout, "-c", "user.name=AgentTether", "-c", "user.email=workflow@agenttether.invalid",
			"-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "AgentTether workflow candidate"); err != nil {
			return "", errors.New("workflow_snapshot_failed")
		}
	}
	candidate := ws.revision(ctx, ws.checkout, "HEAD")
	if candidate == "" {
		return "", errors.New("workflow_unverified_commit")
	}
	return candidate, nil
}

func workflowBundlePath(task string) string {
	return "/v1/workers/workflow-tasks/" + task + "/bundle"
}

func workflowBundleRef(run string) string { return "refs/agenttether/workflows/" + run }

// Recheck the original project grant before sharing a cached Git bundle.
func (w *taskWorker) canRestoreWorkflowBundle(ctx context.Context, job protocol.Dispatch) bool {
	cfg, err := w.loadConfig()
	if err != nil {
		return false
	}
	root, err := w.resolveManagedProject(ctx, cfg, job.ProjectID)
	if err != nil {
		return false
	}
	var available bool
	err = w.outbox.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workflow_bundle_cache b
 JOIN workflow_workspaces w USING(owner,task_id) WHERE b.owner=? AND b.task_id=? AND w.project_id=? AND w.project_root=?)`,
		replyOwner(w.identity), job.TaskID, job.ProjectID, root).Scan(&available)
	return err == nil && available
}

func (w *taskWorker) publishWorkflowBundle(ctx context.Context, job protocol.Dispatch, ws workflowWorkspace, candidate string) error {
	var data []byte
	if candidate != ws.base {
		path := filepath.Join(filepath.Dir(ws.checkout), "candidate.bundle")
		ref := workflowBundleRef(job.Workflow.RunID)
		if job.Workflow.Partial || job.Workflow.Seed {
			ref = workflowBundleRef(job.TaskID)
		}
		if _, err := ws.command(ctx, ws.checkout, "update-ref", ref, candidate, strings.Repeat("0", len(candidate))); err != nil {
			return errors.New("workflow_snapshot_failed")
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_, _ = ws.command(cleanup, ws.checkout, "update-ref", "-d", ref, candidate)
			_ = os.Remove(path)
		}()
		if _, err := ws.command(ctx, ws.checkout, "bundle", "create", path, ref, "^"+ws.base); err != nil {
			return errors.New("workflow_snapshot_failed")
		}
		file, err := os.Open(path)
		if err != nil {
			return errors.New("workflow_snapshot_failed")
		}
		data, err = io.ReadAll(io.LimitReader(file, protocol.MaxWorkflowBundleSize+1))
		_ = file.Close()
		if err != nil {
			return errors.New("workflow_snapshot_failed")
		}
		if len(data) > protocol.MaxWorkflowBundleSize {
			return errors.New("workflow_bundle_size")
		}
	}
	if readHubPair(w.path, w.identity).ID != "" {
		// Keep the original bytes for handoff even if the uploading Hub fails
		// between acknowledging the upload and replicating its first chunk.
		tx, err := w.outbox.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, "DELETE FROM workflow_bundle_cache WHERE saved_at<?", time.Now().Add(-7*24*time.Hour).UnixMilli()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO workflow_bundle_cache(owner,task_id,base,candidate,content,saved_at)
   VALUES(?,?,?,?,coalesce(?,X''),?)`, replyOwner(w.identity), job.TaskID, ws.base, candidate, data, time.Now().UnixMilli()); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	params := url.Values{"base": {ws.base}, "commit": {candidate}}
	_, err := w.transferWorkflowBundle(ctx, http.MethodPost, workflowBundlePath(job.TaskID)+"?"+params.Encode(), data)
	return err
}

func (w *taskWorker) mergeWorkflowParts(ctx context.Context, job protocol.Dispatch, ws workflowWorkspace) error {
	for _, input := range strings.Fields(job.Workflow.Merge) {
		id, hash, _ := strings.Cut(input, "@")
		if hash == ws.base {
			continue
		}
		src := ws
		src.commit = hash
		if err := w.importWorkflowBundle(ctx, job, src, id); err != nil {
			return err
		}
		if _, err := ws.command(ctx, ws.checkout, "-c", "user.name=AgentTether", "-c", "user.email=workflow@agenttether.invalid", "-c", "commit.gpgsign=false", "merge", "--no-edit", "--no-verify", hash); err != nil {
			return errors.New("workflow_merge_conflict")
		}
	}
	return nil
}

func (w *taskWorker) importWorkflowBundle(ctx context.Context, job protocol.Dispatch, ws workflowWorkspace, part ...string) error {
	endpoint, ref := workflowBundlePath(job.TaskID), workflowBundleRef(job.Workflow.RunID)
	if len(part) > 0 {
		endpoint += "?part=" + url.QueryEscape(part[0])
		ref = workflowBundleRef(part[0])
	}
	data, err := w.transferWorkflowBundle(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	path := filepath.Join(filepath.Dir(ws.checkout), "candidate.bundle")
	if err := os.WriteFile(path, data, 0600); err != nil {
		return errors.New("workflow_workspace_unavailable")
	}
	defer os.Remove(path)
	heads, err := ws.command(ctx, ws.repository, "bundle", "list-heads", path)
	if err != nil || strings.TrimSpace(string(heads)) != ws.commit+" "+ref {
		return errors.New("workflow_bundle_invalid")
	}
	if _, err := ws.command(ctx, ws.repository, "bundle", "verify", path); err != nil {
		return errors.New("workflow_bundle_invalid")
	}
	if _, err := ws.command(ctx, ws.repository, "fetch", "--no-tags", "--no-write-fetch-head", path, ref); err != nil {
		return errors.New("workflow_bundle_invalid")
	}
	if _, err := ws.command(ctx, ws.repository, "merge-base", "--is-ancestor", ws.base, ws.commit); err != nil {
		return errors.New("workflow_unverified_commit")
	}
	return nil
}

func (w *taskWorker) transferWorkflowBundle(ctx context.Context, method, path string, data []byte) ([]byte, error) {
	for delay := time.Second; ; delay = min(delay*2, 8*time.Second) {
		body, retry, err := w.tryWorkflowBundle(ctx, method, path, data)
		if !retry {
			return body, err
		}
		select {
		case <-ctx.Done():
			return nil, errors.New("workflow_transfer_unavailable")
		case <-time.After(delay):
		}
	}
}

func (w *taskWorker) tryWorkflowBundle(ctx context.Context, method, path string, data []byte) ([]byte, bool, error) {
	attempt, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	response, err := w.media.request(attempt, w.identity, protocol.WorkflowBundleProof, method, path, data)
	if err != nil {
		return nil, true, err
	}
	defer response.Body.Close()
	if method == http.MethodPost && response.StatusCode == http.StatusNoContent {
		return nil, false, nil
	}
	if method == http.MethodGet && response.StatusCode == http.StatusOK {
		body, err := io.ReadAll(io.LimitReader(response.Body, protocol.MaxWorkflowBundleSize+1))
		if err != nil {
			return nil, true, err
		}
		hash := sha256.Sum256(body)
		if len(body) == 0 || len(body) > protocol.MaxWorkflowBundleSize ||
			response.Header.Get("X-AgentTether-SHA256") != protocol.Encode(hash[:]) {
			return nil, false, errors.New("workflow_bundle_invalid")
		}
		return body, false, nil
	}
	if response.StatusCode == http.StatusRequestEntityTooLarge {
		return nil, false, errors.New("workflow_bundle_size")
	}
	return nil, response.StatusCode >= 500 || response.StatusCode == http.StatusTooManyRequests, errors.New("workflow_transfer_unavailable")
}
