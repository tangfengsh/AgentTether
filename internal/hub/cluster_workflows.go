package hub

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"agenttether/internal/protocol"
)

func (s *Server) workflowsEnabled() bool {
	return s.cluster == nil || s.cluster.peerWorkflows.Load()
}

// A task row and its checkout can arrive on different replication pages.
func isWorkflowTaskID(id string) bool { return len(id) == 46 && strings.HasPrefix(id, "wf-") }
func workflowTaskKey(key string) bool {
	var ids []string
	return json.Unmarshal([]byte(key), &ids) == nil && len(ids) == 1 && isWorkflowTaskID(ids[0])
}

const pairedWorkflowReady = `EXISTS (SELECT 1 FROM workflow_steps w WHERE w.task_id=tasks.id
 AND (SELECT count(*) FROM workflow_steps WHERE run_id=w.run_id)=(SELECT json_array_length(request,'$.steps') FROM workflow_runs WHERE id=w.run_id)
 AND (w.role='develop' OR (json_extract(w.checkout,'$.role') IN ('prepare','develop') AND json_extract(w.checkout,'$.baseRef') IS NOT NULL) OR json_extract(w.checkout,'$.base')=json_extract(w.checkout,'$.commit') OR EXISTS(SELECT 1 FROM workflow_bundles b WHERE b.run_id=w.run_id
 AND b.base=json_extract(w.checkout,'$.base') AND b.commit_id=json_extract(w.checkout,'$.commit'))))`

func enableWorkflowReplication(ctx context.Context, tx *sql.Tx, c *hubCluster) error {
	result, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO hub_cluster_workflows(id) VALUES(1)")
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	ids, err := queryIDs(ctx, tx, "SELECT run_id FROM workflow_bundles")
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := splitWorkflowBundle(ctx, tx, id); err != nil {
			return err
		}
	}
	for _, spec := range replicaTables {
		if spec.workflow {
			if err := seedReplicaTable(ctx, tx, c.tables[spec.name], c.options.Node); err != nil {
				return err
			}
		}
	}
	return nil
}

// A full Git bundle can exceed a replication frame after hex encoding.
// Use independently replayable rows within the existing journal page budget.
const workflowChunkBytes = 256 << 10

func splitWorkflowBundle(ctx context.Context, tx *sql.Tx, run string) error {
	_, err := tx.ExecContext(ctx, `WITH RECURSIVE parts(i) AS (
 SELECT 0 UNION ALL SELECT i+1 FROM parts,workflow_bundles b WHERE b.run_id=?1 AND (i+1)*?2<length(b.content))
 INSERT OR IGNORE INTO workflow_bundle_chunks(run_id,part,parts,base,commit_id,digest,content)
 SELECT run_id,i,max(1,(length(b.content)+?2-1)/?2),base,commit_id,digest,coalesce(substr(b.content,i*?2+1,?2),X'')
 FROM parts,workflow_bundles b WHERE b.run_id=?1 AND NOT EXISTS(SELECT 1 FROM workflow_bundle_chunks WHERE run_id=?1 AND part=i)`, run, workflowChunkBytes)
	return err
}

func assembleWorkflowBundle(ctx context.Context, tx *sql.Tx, run string) error {
	var complete bool
	err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM workflow_bundles WHERE run_id=?1)
 AND count(*)>0 AND count(*)=max(parts) FROM workflow_bundle_chunks WHERE run_id=?1`, run).Scan(&complete)
	if err != nil || !complete {
		return err
	}
	rows, err := tx.QueryContext(ctx, "SELECT part,parts,base,commit_id,digest,content FROM workflow_bundle_chunks WHERE run_id=? ORDER BY part", run)
	if err != nil {
		return err
	}
	defer rows.Close()
	var base, commit, digest string
	var content []byte
	for i := 0; rows.Next(); i++ {
		var part, parts int
		var b, c, d string
		var chunk []byte
		if err := rows.Scan(&part, &parts, &b, &c, &d, &chunk); err != nil {
			return err
		}
		if i == 0 {
			base, commit, digest = b, c, d
		}
		if i != part || parts < 1 || part >= parts || b != base || c != commit || d != digest || len(chunk) > workflowChunkBytes ||
			(part+1 < parts && len(chunk) != workflowChunkBytes) || len(content)+len(chunk) > protocol.MaxWorkflowBundleSize {
			return errors.New("invalid synchronized Git bundle")
		}
		content = append(content, chunk...)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	sum := sha256.Sum256(content)
	if protocol.Encode(sum[:]) != digest || !protocol.ValidWorkflowCommit(base) || !protocol.ValidWorkflowCommit(commit) || (base == commit) != (len(content) == 0) {
		return errors.New("synchronized Git bundle failed verification")
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO workflow_bundles(run_id,base,commit_id,digest,content) VALUES(?,?,?,?,COALESCE(?,X''))", run, base, commit, digest, content)
	return err
}

func reconcileWorkflowChange(ctx context.Context, tx *sql.Tx, change replicaChange, runs map[string]bool) error {
	switch change.Table {
	case "workflow_runs", "workflow_steps", "workflow_bundle_chunks":
		var key []json.RawMessage
		var run string
		if json.Unmarshal([]byte(change.Key), &key) != nil || len(key) == 0 || json.Unmarshal(key[0], &run) != nil {
			return errors.New("invalid workflow replication key")
		}
		if change.Table == "workflow_bundle_chunks" {
			if len(change.Body) != 0 {
				return assembleWorkflowBundle(ctx, tx, run)
			}
			return nil
		}
		runs[run] = true
	case "task_events":
		if len(change.Body) == 0 || !strings.Contains(string(change.Body), `"wf-`) {
			return nil
		}
		var values []json.RawMessage
		if json.Unmarshal(change.Body, &values) != nil {
			return nil
		}
		for _, value := range values {
			var task string
			if json.Unmarshal(value, &task) == nil && isWorkflowTaskID(task) {
				var run string
				if tx.QueryRowContext(ctx, "SELECT run_id FROM workflow_steps WHERE task_id=?", task).Scan(&run) == nil {
					runs[run] = true
				}
				break
			}
		}
	case "tasks":
		if !workflowTaskKey(change.Key) {
			return nil
		}
		var run string
		err := tx.QueryRowContext(ctx, "SELECT run_id FROM workflow_steps WHERE task_id=json_extract(?, '$[0]')", change.Key).Scan(&run)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		runs[run] = true
	}
	return nil
}
