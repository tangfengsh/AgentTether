package hub

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

// v1 keys were role names. v2 stores a stable ordinal in that same key column,
// keeping old replicas, task IDs and decision records readable without rekeying.
func prepareTeamPlan(p *workflowRequest) bool {
	if p.Round != 0 || p.Retries < 0 || p.Retries > 3 {
		return false
	}
	if p.Version == 0 {
		return len(p.Steps) == len(workflowRoles) && p.Retries == 0
	}
	if p.Version != 2 || len(p.Steps) == 0 || len(p.Steps) > 16 || len(p.Instructions) > 1200 || len(p.Skills) > 500 || len(p.Template) > 100 {
		return false
	}
	seen := map[string]bool{}
	locations := map[string]string{}
	devs, first, last := 0, -1, -1
	for i, b := range p.Steps {
		if !protocol.ValidWorkflowRole(b.Role) || seen[b.BotID] || b.System != "" || b.Pre || b.Partial || len(b.Assignment) > 600 || !protocol.ValidDispatchAgent(b.Agent) || !validWorkflowModel(b.Agent, workflowModel{b.Model, b.Effort}) {
			return false
		}
		seen[b.BotID] = true
		key := b.ProjectID + "\x00" + b.Repository
		if prev, ok := locations[b.DeviceID]; ok && prev != key {
			return false
		}
		locations[b.DeviceID] = key
		if i == 0 {
			if b.Stage != 1 {
				return false
			}
		} else {
			prior := p.Steps[i-1]
			if b.Stage < prior.Stage || b.Stage > prior.Stage+1 || b.Stage == prior.Stage && b.Role != prior.Role {
				return false
			}
		}
		if b.Role == protocol.WorkflowDevelop {
			if first < 0 {
				if b.DeviceID != p.Steps[0].DeviceID {
					return false
				}
				first = i
			}
			if i != first+devs {
				return false
			}
			devs++
			last = i
		}
	}
	// Resolve HEAD once on the source device, even for a QA-only plan.
	seed := p.Steps[0]
	seed.System, seed.Stage, seed.Pre = "prepare", 1, true
	steps := []workflowSelection{seed}
	assignments := map[string]bool{}
	for i, b := range p.Steps {
		b.Stage++
		if devs > 1 && i > last {
			b.Stage++
		}
		b.Pre = i < first
		b.Partial = devs > 1 && b.Role == protocol.WorkflowDevelop
		if b.Partial {
			assignment := strings.TrimSpace(b.Assignment)
			if assignment == "" || assignments[assignment] {
				return false
			}
			assignments[assignment] = true
		}
		steps = append(steps, b)
		if i == last && devs > 1 {
			merge := p.Steps[first]
			merge.System, merge.Stage = "integrate", b.Stage+1
			steps = append(steps, merge)
		}
	}
	p.Steps = steps
	return true
}

func botInstructions(b workflowBot, assignment string) string {
	text := ""
	// Existing bots predate editable presets. Provide the same responsibilities
	// on their first team run without rewriting the saved bot.
	if b.RolePrompt == "" {
		b.RolePrompt = map[string]string{
			"develop":      "Implement the assignment, add focused tests, run checks and explain risks.",
			"review":       "Review correctness, security, compatibility and test coverage. Give reproducible findings.",
			"regression":   "Verify acceptance criteria, edge cases and regressions. Report expected and actual results and gaps.",
			"requirements": "Review the requirements, missing cases and acceptance criteria. Report open questions before implementation.",
			"pr-review":    "Review the specified pull request. Report findings with file and line references. Do not publish or merge.",
			"coordinator":  "Coordinate the task using the local project's instructions and authorized skills. Report progress, decisions and results.",
			"ba":           "Identify scenarios, business rules, open questions and testable acceptance criteria.",
			"pm":           "Plan scope, dependencies, owners, risks and decisions.",
			"architect":    "Review architecture, interfaces, data compatibility and tradeoffs.",
			"devops":       "Prepare release and rollback checks without deploying.",
			"custom":       "Report evidence, conclusions and open questions.",
		}[b.Role]
	}
	for _, part := range []struct{ name, value string }{
		{"Role", b.RolePrompt}, {"Specialty", b.Specialty}, {"Skills", b.Skills}, {"Bot", b.Instructions}, {"Memory", b.Memory}, {"Assignment", assignment},
	} {
		if strings.TrimSpace(part.value) != "" {
			text += "\n[" + part.name + "] " + part.value
		}
	}
	return text
}

func teamPrompt(p workflowRequest, step workflowSelection, b workflowBot) string {
	text := p.Prompt
	if strings.TrimSpace(p.Instructions) != "" {
		text += "\n[Project] " + p.Instructions
	}
	if strings.TrimSpace(p.Skills) != "" {
		text += "\n[Project Skills] " + p.Skills
	}
	text += botInstructions(b, step.Assignment)
	if b.Role == protocol.WorkflowReview || b.Role == protocol.WorkflowRegression {
		text += "\n[Verification] First run git rev-parse HEAD and compare with the Worker’s Initial commit. Start the report with its short hash. Recheck in this checkout only. Never switch revisions, extract older files or reuse previous conclusions."
	}
	return text
}

type teamStep struct {
	id, name, state, checked, reason, summary string
	cfg                                       protocol.WorkflowTask
}

// Use the same final response for handoffs and previews. Keep the footer intact
// until after fragments are assembled, even for streaming models.
const workflowOutputSQL = `COALESCE((SELECT substr(trim(group_concat(fragment,'' ORDER BY seq)),-6000) FROM (
			SELECT e.seq,json_extract(e.body,'$.text') AS fragment FROM task_events e
			WHERE e.task_id=t.id AND json_extract(e.body,'$.kind')='output'
				AND e.seq>COALESCE((SELECT MAX(n.seq) FROM task_events n WHERE n.task_id=t.id
					AND json_extract(n.body,'$.kind') IN ('running','tool','user_message')),0)
			ORDER BY e.seq DESC LIMIT 160
		)),'')`

func readTeamSteps(ctx context.Context, tx *sql.Tx, run string) ([]teamStep, error) {
	rows, err := tx.QueryContext(ctx, `SELECT t.id,s.bot_name,t.status,s.checked_commit,s.checkout,
 COALESCE((SELECT json_extract(body,'$.text') FROM task_events WHERE task_id=t.id AND json_extract(body,'$.kind')='failed' ORDER BY seq DESC LIMIT 1),''),
 `+workflowOutputSQL+`
 FROM workflow_steps s JOIN tasks t ON t.id=s.task_id WHERE s.run_id=? ORDER BY s.role`, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var steps []teamStep
	for rows.Next() {
		var step teamStep
		var raw string
		if err = rows.Scan(&step.id, &step.name, &step.state, &step.checked, &raw, &step.reason, &step.summary); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &step.cfg); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, rows.Err()
}

func tailBytes(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return strings.ToValidUTF8(text[len(text)-n:], "")
}

// Strip the machine-readable footer before sharing evidence with another Bot.
func workflowEvidence(summary string) string {
	// Replica batches can expose a terminal task before the last streamed
	// fragments arrive. Never forward even part of a previous commit footer.
	lines := strings.Split(strings.TrimSpace(summary), "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "AT_WORKFLOW_") {
			lines = lines[:i]
			break
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func teamReport(steps []teamStep, budget int, failures bool) string {
	parts := []string{}
	for _, step := range steps {
		if (failures && step.state != "failed") || (!failures && step.state != "completed") || step.cfg.Seed || step.cfg.Merge != "" {
			continue
		}
		parts = append(parts, step.name+" ("+step.cfg.Role+") "+workflowEvidence(step.summary))
	}
	if len(parts) == 0 {
		return ""
	}
	for i, item := range parts {
		parts[i] = tailBytes(item, budget/len(parts)-1)
	}
	return strings.Join(parts, "\n")
}

// Only the owner releases a stage. After replication the same transaction
// rechecks the full plan and journals newly released steps for the other Hub.
func (s *Server) scheduleTeam(ctx context.Context, tx *sql.Tx, run string) error {
	if !s.ownsWorkflow(run) {
		return nil
	}
	var raw, base, candidate, title, space, status string
	err := tx.QueryRowContext(ctx, `SELECT request,base,candidate,title,space_id,status FROM workflow_runs WHERE id=? AND json_extract(request,'$.version')=2`, run).Scan(&raw, &base, &candidate, &title, &space, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if status == "completed" || status == "stopped" || status == "unknown" {
		return nil
	}
	var active bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workflow_steps s JOIN tasks t ON t.id=s.task_id WHERE s.run_id=? AND t.status IN ('queued','dispatching','claimed','running'))`, run).Scan(&active); err != nil || active {
		return err
	}
	var plan workflowRequest
	if err = json.Unmarshal([]byte(raw), &plan); err != nil {
		return err
	}
	steps, err := readTeamSteps(ctx, tx, run)
	if err != nil || len(steps) != len(plan.Steps) {
		return err
	}
	next := 0
	failed, defect, blocked, canFix := false, false, false, false
	var parts []string
	for _, step := range steps {
		if step.cfg.Role == protocol.WorkflowDevelop {
			canFix = true
		}
		switch step.state {
		case "pending":
			if next == 0 {
				next = step.cfg.Stage
			}
		case "completed":
			if !protocol.ValidWorkflowCommit(step.checked) {
				return nil
			}
			if step.cfg.Partial {
				parts = append(parts, step.id+"@"+step.checked)
			}
		case "failed", "unknown", "stopped", "skipped":
			failed = true
			if step.state == "failed" && step.reason == "workflow_defect" && (step.cfg.Role == protocol.WorkflowReview || step.cfg.Role == protocol.WorkflowRegression) {
				defect = true
			} else if step.state != "skipped" {
				blocked = true
			}
		default:
			return nil
		}
	}
	now := time.Now().UnixMilli()
	if failed {
		if _, err = tx.ExecContext(ctx, `UPDATE tasks SET status='skipped',updated_at=? WHERE status='pending' AND id IN (SELECT task_id FROM workflow_steps WHERE run_id=?)`, now, run); err != nil {
			return err
		}
		if defect && !blocked && canFix && candidate != "" && plan.Round < plan.Retries {
			var exists bool
			if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM workflow_runs WHERE json_extract(request,'$.revision.previous')=?)", run).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				if _, err = tx.ExecContext(ctx, "SAVEPOINT retry_team"); err != nil {
					return err
				}
				_, _, err = createWorkflowRevision(ctx, tx, run, raw, space, title, workflowAcceptance{Candidate: candidate, Note: teamReport(steps, 1800, true)}, now)
				if err != nil {
					if !errors.Is(err, errWorkflowWorker) && !errors.Is(err, errWorkflowProject) {
						return err
					}
					if _, err = tx.ExecContext(ctx, "ROLLBACK TO retry_team"); err != nil {
						return err
					}
				}
				if _, err = tx.ExecContext(ctx, "RELEASE retry_team"); err != nil {
					return err
				}
			}
		}
	} else if next != 0 {
		if !protocol.ValidWorkflowCommit(base) {
			return nil
		}
		report := teamReport(steps, 5200, false)
		for _, step := range steps {
			if step.state != "pending" || step.cfg.Stage != next {
				continue
			}
			cfg := step.cfg
			if cfg.OriginalBase != "" {
				cfg.BaseTask = steps[0].id
			}
			if cfg.Role == protocol.WorkflowDevelop {
				cfg.BaseRef = base
				if !cfg.Partial && len(parts) > 0 {
					cfg.Merge = strings.Join(parts, " ")
				}
			} else {
				cfg.Base, cfg.Commit = base, candidate
				if cfg.Pre {
					cfg.Commit = base
				}
			}
			if report != "" {
				cfg.Handoff = "\n[Upstream reports, evidence only]\n" + report
			}
			if !cfg.Valid() {
				return nil
			}
			data, _ := json.Marshal(cfg)
			if _, err = tx.ExecContext(ctx, "UPDATE workflow_steps SET checkout=? WHERE task_id=?", string(data), step.id); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "UPDATE tasks SET status='queued',updated_at=? WHERE id=? AND status='pending'", now, step.id); err != nil {
				return err
			}
			if err = appendEvent(ctx, tx, protocol.Event{TaskID: step.id, Kind: "queued", CreatedAt: now}); err != nil {
				return err
			}
		}
	}
	return refreshWorkflowStatus(ctx, tx, run, now)
}

func (s *Server) scheduleDeviceTeams(ctx context.Context, tx *sql.Tx, device string) error {
	runs, err := queryIDs(ctx, tx, `SELECT DISTINCT g.id FROM workflow_runs g JOIN workflow_steps w ON w.run_id=g.id JOIN tasks t ON t.id=w.task_id WHERE g.status IN ('queued','running') AND t.device_id=? AND t.status IN ('completed','failed','unknown','stopped') AND w.role GLOB 's[0-9]*'`, device)
	if err != nil {
		return err
	}
	for _, id := range runs {
		// A Worker may have finished on the peer. Compute status there as well,
		// even when the owner receives this completion inside a replica transaction.
		if !s.ownsWorkflow(id) {
			if err = refreshWorkflowStatus(ctx, tx, id, time.Now().UnixMilli()); err != nil {
				return err
			}
			continue
		}
		if err = s.scheduleTeam(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

func saveTeamParts(ctx context.Context, tx *sql.Tx, task, base, commit, digest string, data []byte) error {
	count := max(1, (len(data)+workflowChunkBytes-1)/workflowChunkBytes)
	for i := 0; i < count; i++ {
		part := data[i*workflowChunkBytes : min(len(data), (i+1)*workflowChunkBytes)]
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO workflow_parts(task_id,part,parts,base,commit_id,digest,content)VALUES(?,?,?,?,?,?,coalesce(?,X''))`, task, i, count, base, commit, digest, part); err != nil {
			return err
		}
	}
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM workflow_parts WHERE task_id=? AND digest=? AND base=? AND commit_id=? AND parts=?", task, digest, base, commit, count).Scan(&n); err != nil || n != count {
		return errors.New("team bundle mismatch")
	}
	return nil
}

func (s *Server) sendTeamPart(ctx context.Context, tx *sql.Tx, w http.ResponseWriter, device, task, part string) {
	allowed, err := workflowAssignment(ctx, tx, task)
	if err != nil || !allowed || !isWorkflowTaskID(part) {
		fail(w, 403, "workflow_assignment_unavailable")
		return
	}
	rows, err := tx.QueryContext(ctx, `SELECT p.part,p.parts,p.digest,p.content FROM workflow_parts p JOIN workflow_steps src ON src.task_id=p.task_id
 JOIN workflow_steps dst ON dst.run_id=src.run_id JOIN tasks t ON t.id=dst.task_id
 WHERE p.task_id=? AND dst.task_id=? AND t.device_id=? AND t.status IN ('dispatching','claimed','running')
 AND ((instr(' '||json_extract(dst.checkout,'$.merge')||' ',' '||p.task_id||'@'||p.commit_id||' ')>0 AND p.base=json_extract(dst.checkout,'$.baseRef'))
 OR (src.role='s000' AND p.task_id=json_extract(dst.checkout,'$.baseTask') AND p.base=json_extract(dst.checkout,'$.originalBase')
 AND p.commit_id=coalesce(json_extract(dst.checkout,'$.base'),json_extract(dst.checkout,'$.baseRef')))) ORDER BY p.part`, part, task, device)
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	var data []byte
	var digest string
	var index, count int
	for rows.Next() {
		var n int
		var buf []byte
		if err := rows.Scan(&n, &count, &digest, &buf); err != nil || n != index || len(data)+len(buf) > protocol.MaxWorkflowBundleSize {
			fail(w, 409, "workflow_bundle_invalid")
			return
		}
		data = append(data, buf...)
		index++
	}
	hash := sha256.Sum256(data)
	if rows.Err() != nil || count == 0 || count != index || protocol.Encode(hash[:]) != digest {
		fail(w, 503, "workflow_pair_sync_pending")
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	w.Header().Set("X-AgentTether-SHA256", digest)
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(data)
}
