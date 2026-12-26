package hub

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The two databases keep their own sequence numbers for timeline pagination.
// A separate stable key identifies those event rows across nodes.
const replicaSchema = `
CREATE TABLE IF NOT EXISTS hub_cluster_state (
	id INTEGER PRIMARY KEY CHECK (id=1),
	cluster_id TEXT NOT NULL,
	node TEXT NOT NULL,
	clock INTEGER NOT NULL DEFAULT 0,
	received INTEGER NOT NULL DEFAULT 0,
	acknowledged INTEGER NOT NULL DEFAULT 0,
	applying INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS hub_cluster_log (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	stamp INTEGER NOT NULL,
	table_name TEXT NOT NULL,
	row_key TEXT NOT NULL,
	body TEXT
);
CREATE TABLE IF NOT EXISTS hub_cluster_versions (
	table_name TEXT NOT NULL,
	row_key TEXT NOT NULL,
	stamp INTEGER NOT NULL,
	node TEXT NOT NULL,
	deleted INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (table_name,row_key)
);
CREATE TABLE IF NOT EXISTS hub_pair_browser_handoffs (
	id TEXT PRIMARY KEY,
	expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS hub_pair_browser_ready (
	session_id TEXT PRIMARY KEY REFERENCES app_sessions(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS hub_cluster_workflows (id INTEGER PRIMARY KEY CHECK(id=1));
CREATE TABLE IF NOT EXISTS hub_cluster_bots (id INTEGER PRIMARY KEY CHECK(id=1));
CREATE TABLE IF NOT EXISTS hub_cluster_members (id INTEGER PRIMARY KEY CHECK(id=1));
CREATE TABLE IF NOT EXISTS hub_cluster_skills (id INTEGER PRIMARY KEY CHECK(id=1));
CREATE TABLE IF NOT EXISTS workflow_bundle_chunks (
 run_id TEXT NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
 part INTEGER NOT NULL, parts INTEGER NOT NULL, base TEXT NOT NULL, commit_id TEXT NOT NULL, digest TEXT NOT NULL,
 content BLOB NOT NULL, PRIMARY KEY(run_id,part)
);
CREATE TRIGGER IF NOT EXISTS workflow_chunks_cleanup AFTER DELETE ON workflow_bundles
BEGIN DELETE FROM workflow_bundle_chunks WHERE run_id=OLD.run_id; END;
CREATE TABLE IF NOT EXISTS hub_cluster_spaces (
	id INTEGER PRIMARY KEY CHECK (id=1)
);
`

type replicaSpec struct {
	name     string
	omit     []string
	event    bool
	space    bool
	workflow bool
	bots     bool
	skill    bool
	member   bool
}

var replicaTables = []replicaSpec{
	{name: "devices", omit: []string{"last_seen"}},
	{name: "spaces", space: true},
	{name: "device_spaces", space: true},
	{name: "device_reply_inbox"},
	{name: "device_worker_versions"},
	{name: "device_dispatch_agents"},
	{name: "device_session_deletes"},
	{name: "app_sessions"},
	{name: "app_space_views", space: true},
	{name: "app_session_details"},
	{name: "app_session_names"},
	{name: "app_session_browser_devices"},
	{name: "hub_pair_browser_ready"},
	{name: "share_members", member: true},
	{name: "share_logins", member: true},
	{name: "share_audit", member: true},
	{name: "share_tasks", member: true},
	{name: "share_skills", member: true},
	{name: "tasks"},
	{name: "task_execution"},
	{name: "hub_pair_dispatches"},
	{name: "observed_sessions"},
	{name: "observed_session_titles"},
	{name: "observed_session_sources"},
	{name: "worker_event_receipts"},
	{name: "task_events", event: true},
	{name: "task_controls"},
	{name: "task_approvals"},
	{name: "observed_events", event: true},
	{name: "observed_approvals"},
	{name: "desktop_approval_options"},
	{name: "desktop_decisions"},
	{name: "session_replies"},
	{name: "session_reply_steers"},
	{name: "session_reply_progress"},
	{name: "session_reply_models"},
	{name: "claude_reply_handoffs"},
	{name: "session_attachments"},
	{name: "hub_pair_reply_ready"},
	{name: "session_actions"},
	{name: "session_deletions"},
	{name: "project_creations"},
	{name: "project_creation_sources"},
	{name: "worker_codex_models"},
	{name: "device_workflow_tasks", workflow: true},
	{name: "device_bot_dispatch", bots: true},
	{name: "workflow_bots", workflow: true},
	{name: "workflow_profiles", workflow: true},
	{name: "workflow_agents", workflow: true},
	{name: "workflow_parts", workflow: true},
	{name: "workflow_runs", workflow: true},
	{name: "workflow_steps", workflow: true},
	{name: "workflow_project_locations", workflow: true},
	{name: "workflow_bundle_chunks", workflow: true},
	{name: "skill_sync_contents", skill: true},
	{name: "skill_center_revisions", skill: true},
	{name: "skill_sync_revisions", skill: true},
}

type replicaColumn struct {
	name string
	blob bool
	text bool
	pk   int
}

type replicaTable struct {
	name    string
	columns []replicaColumn
	keys    []replicaColumn
	parents []replicaParent
}

type replicaParent struct {
	table string
	from  []int
	where string
}

type replicaChange struct {
	Seq   int64           `json:"seq"`
	Stamp int64           `json:"stamp"`
	Table string          `json:"table"`
	Key   string          `json:"key"`
	Body  json.RawMessage `json:"body,omitempty"`
}

func quoteColumn(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func inspectReplicaTable(ctx context.Context, tx *sql.Tx, spec replicaSpec) (replicaTable, error) {
	t := replicaTable{name: spec.name}
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info("+quoteColumn(spec.name)+")")
	if err != nil {
		return t, err
	}
	defer rows.Close()
	hasKey := false
	for rows.Next() {
		var c replicaColumn
		var index, required int
		var typ string
		var defaultValue sql.NullString
		if err := rows.Scan(&index, &c.name, &typ, &required, &defaultValue, &c.pk); err != nil {
			return t, err
		}
		hasKey = hasKey || c.name == "hub_cluster_key"
		if (spec.event && c.name == "seq") || containsColumn(spec.omit, c.name) {
			continue
		}
		c.blob = strings.EqualFold(typ, "BLOB")
		c.text = strings.EqualFold(typ, "TEXT")
		if !spec.event && c.pk > 0 {
			t.keys = append(t.keys, c)
		}
		t.columns = append(t.columns, c)
	}
	if err := rows.Err(); err != nil {
		return t, err
	}
	rows.Close()
	if spec.event {
		c := replicaColumn{name: "hub_cluster_key", text: true, pk: 1}
		if !hasKey {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE "+quoteColumn(spec.name)+" ADD COLUMN hub_cluster_key TEXT"); err != nil {
				return t, err
			}
			t.columns = append(t.columns, c)
		}
		t.keys = []replicaColumn{c}
		if _, err := tx.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS "+quoteColumn(spec.name+"_cluster_key")+" ON "+quoteColumn(spec.name)+"(hub_cluster_key)"); err != nil {
			return t, err
		}
	}
	if len(t.keys) == 0 {
		return t, errors.New("replicated table has no primary key")
	}
	t.parents, err = inspectReplicaParents(ctx, tx, t)
	return t, err
}

func inspectReplicaParents(ctx context.Context, tx *sql.Tx, t replicaTable) ([]replicaParent, error) {
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_list("+quoteColumn(t.name)+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var parents []replicaParent
	for rows.Next() {
		var id, index int
		var table, from, to, update, remove, match string
		if err := rows.Scan(&id, &index, &table, &from, &to, &update, &remove, &match); err != nil {
			return nil, err
		}
		if index == 0 {
			parents = append(parents, replicaParent{table: table})
		}
		column := t.columnIndex(from)
		if column < 0 || to == "" || len(parents) == 0 {
			return nil, errors.New("unsupported replicated foreign key")
		}
		parent := &parents[len(parents)-1]
		if index > 0 {
			parent.where += " AND "
		}
		parent.where += quoteColumn(to) + "=?"
		parent.from = append(parent.from, column)
	}
	return parents, rows.Err()
}

func (t replicaTable) columnIndex(name string) int {
	for i, column := range t.columns {
		if column.name == name {
			return i
		}
	}
	return -1
}

func containsColumn(names []string, name string) bool {
	for _, candidate := range names {
		if candidate == name {
			return true
		}
	}
	return false
}

func replicaRow(columns []replicaColumn, prefix string) string {
	values := make([]string, len(columns))
	for i, column := range columns {
		field := prefix + quoteColumn(column.name)
		if column.blob {
			field = "CASE WHEN " + field + " IS NULL THEN NULL ELSE hex(" + field + ") END"
		} else if column.text {
			// SQLite can retain the JSON subtype on values produced by
			// json_object or json_set, even for a TEXT column in a trigger.
			field = "(" + field + "||'')"
		}
		values[i] = field
	}
	return "json_array(" + strings.Join(values, ",") + ")"
}

func captureReplicaRow(name, key, body string) string {
	deleted := "0"
	if body == "NULL" {
		deleted = "1"
	}
	return "UPDATE hub_cluster_state SET clock=MAX(clock+1,CAST(unixepoch('subsec')*1000 AS INTEGER)) WHERE id=1;" +
		"INSERT INTO hub_cluster_log(stamp,table_name,row_key,body) SELECT clock,'" + name + "'," + key + "," + body + " FROM hub_cluster_state WHERE id=1;" +
		"INSERT INTO hub_cluster_versions(table_name,row_key,stamp,node,deleted) SELECT '" + name + "'," + key + ",clock,node," + deleted + " FROM hub_cluster_state WHERE id=1" +
		" ON CONFLICT(table_name,row_key) DO UPDATE SET stamp=excluded.stamp,node=excluded.node,deleted=excluded.deleted;"
}

func eventReplicaKey(table, prefix string) string {
	ref := "session_id"
	if table == "task_events" {
		ref = "task_id"
	}
	scope := prefix + ref
	body := prefix + "body"
	return "CASE WHEN COALESCE(json_extract(" + body + ",'$.id'),'')<>'' THEN " +
		"'event:'||" + scope + "||':'||json_extract(" + body + ",'$.id') " +
		"WHEN json_extract(" + body + ",'$.kind')='user_reply' AND COALESCE(json_extract(" + body + ",'$.controlId'),'')<>'' THEN " +
		"'reply:'||" + scope + "||':'||json_extract(" + body + ",'$.controlId') " +
		"ELSE (SELECT node FROM hub_cluster_state WHERE id=1)||':'||" + prefix + "seq END"
}

func buildReplicaTriggers(ctx context.Context, tx *sql.Tx, t replicaTable, spec replicaSpec) error {
	table := quoteColumn(t.name)
	guard := " WHEN (SELECT applying FROM hub_cluster_state WHERE id=1)=0"
	if spec.workflow {
		guard += " AND EXISTS(SELECT 1 FROM hub_cluster_workflows WHERE id=1)"
	}
	if spec.bots {
		guard += " AND EXISTS(SELECT 1 FROM hub_cluster_bots WHERE id=1)"
	}
	if spec.space {
		guard += " AND EXISTS(SELECT 1 FROM hub_cluster_spaces WHERE id=1)"
	}
	if spec.member {
		guard += " AND EXISTS(SELECT 1 FROM hub_cluster_members WHERE id=1)"
	}
	if spec.skill {
		guard += " AND EXISTS(SELECT 1 FROM hub_cluster_skills WHERE id=1)"
	}
	deleteGuard := guard
	updateGuard := guard
	newKey, newRow := replicaRow(t.keys, "NEW."), replicaRow(t.columns, "NEW.")
	insert := captureReplicaRow(t.name, newKey, newRow)
	if spec.event {
		// Record the assigned key through the UPDATE trigger. The key assignment
		// never changes the order or watermark seen by this Hub's clients.
		insert = "UPDATE OR IGNORE " + table + " SET hub_cluster_key=" + eventReplicaKey(t.name, "NEW.") + " WHERE seq=NEW.seq AND hub_cluster_key IS NULL;" +
			"DELETE FROM " + table + " WHERE seq=NEW.seq AND hub_cluster_key IS NULL;"
		guard += " AND NEW.hub_cluster_key IS NULL"
		deleteGuard += " AND OLD.hub_cluster_key IS NOT NULL"
	}
	action := []struct{ event, filter, sql string }{
		{"INSERT", guard, insert},
		{"UPDATE", updateGuard + " AND " + newRow + " IS NOT " + replicaRow(t.columns, "OLD."), captureReplicaRow(t.name, newKey, newRow)},
		{"DELETE", deleteGuard, captureReplicaRow(t.name, replicaRow(t.keys, "OLD."), "NULL")},
	}
	for _, a := range action {
		trigger := "CREATE TRIGGER IF NOT EXISTS " + quoteColumn("hub_cluster_"+t.name+"_"+strings.ToLower(a.event)) + " AFTER " + a.event + " ON " + table + a.filter + " BEGIN " + a.sql + " END"
		if _, err := tx.ExecContext(ctx, trigger); err != nil {
			return fmt.Errorf("capture %s %s: %w", t.name, a.event, err)
		}
	}
	return nil
}

func seedReplicaTable(ctx context.Context, tx *sql.Tx, t replicaTable, node string) error {
	key, table := replicaRow(t.keys, ""), quoteColumn(t.name)
	if _, err := tx.ExecContext(ctx, "INSERT INTO hub_cluster_log(stamp,table_name,row_key,body) SELECT (SELECT clock FROM hub_cluster_state WHERE id=1),?,"+key+","+replicaRow(t.columns, "")+" FROM "+table+" ORDER BY rowid", t.name); err != nil {
		return fmt.Errorf("seed %s: %w", t.name, err)
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO hub_cluster_versions(table_name,row_key,stamp,node) SELECT ?,"+key+",(SELECT clock FROM hub_cluster_state WHERE id=1),? FROM "+table, t.name, node)
	return err
}

// Start logging space metadata after both Hubs can accept it. Legacy peers
// can continue exchanging the existing tables during a staggered upgrade.
func enableSpaceReplication(ctx context.Context, tx *sql.Tx, c *hubCluster) error {
	result, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO hub_cluster_spaces(id) VALUES(1)")
	if err != nil {
		return err
	}
	added, err := result.RowsAffected()
	if err != nil || added == 0 {
		return err
	}
	for _, spec := range replicaTables {
		if spec.space {
			if err := seedReplicaTable(ctx, tx, c.tables[spec.name], c.options.Node); err != nil {
				return err
			}
		}
	}
	return nil
}

func openReplica(ctx context.Context, db *sql.DB, id, node string) (map[string]replicaTable, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, replicaSchema); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS task_events_pair_timeline ON task_events(task_id,"+observedEventTime+" DESC,seq DESC)"); err != nil {
		return nil, err
	}
	var existingID, existingNode string
	err = tx.QueryRowContext(ctx, "SELECT cluster_id,node FROM hub_cluster_state WHERE id=1").Scan(&existingID, &existingNode)
	seed := errors.Is(err, sql.ErrNoRows)
	if err != nil && !seed {
		return nil, err
	}
	if !seed && (existingID != id || existingNode != node) {
		return nil, errors.New("SQLite history belongs to another Hub pair or node")
	}
	if seed {
		if _, err := tx.ExecContext(ctx, "INSERT INTO hub_cluster_state(id,cluster_id,node,clock,applying) VALUES(1,?,?,?,1)", id, node, time.Now().UnixMilli()); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO task_execution(task_id,agent,workspace) SELECT id,'codex','' FROM tasks;
			INSERT OR IGNORE INTO hub_pair_reply_ready(reply_id) SELECT id FROM session_replies;`); err != nil {
			return nil, err
		}
	}
	tables := make(map[string]replicaTable, len(replicaTables))
	for _, spec := range replicaTables {
		t, err := inspectReplicaTable(ctx, tx, spec)
		if err != nil {
			return nil, fmt.Errorf("inspect %s: %w", spec.name, err)
		}
		tables[spec.name] = t
		if seed && !spec.space && !spec.workflow && !spec.skill && !spec.member && !spec.bots {
			if spec.event {
				if _, err = tx.ExecContext(ctx, "UPDATE OR IGNORE "+quoteColumn(t.name)+" SET hub_cluster_key="+eventReplicaKey(t.name, "")+" WHERE hub_cluster_key IS NULL"); err != nil {
					return nil, err
				}
				// Retain any duplicate events already present before enabling replication.
				if _, err = tx.ExecContext(ctx, "UPDATE "+quoteColumn(t.name)+" SET hub_cluster_key=?||':legacy:'||seq WHERE hub_cluster_key IS NULL", node); err != nil {
					return nil, err
				}
			}
			if err := seedReplicaTable(ctx, tx, t, node); err != nil {
				return nil, err
			}
		}
		if err := buildReplicaTriggers(ctx, tx, t, spec); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE hub_cluster_state SET applying=0 WHERE id=1"); err != nil {
		return nil, err
	}
	return tables, tx.Commit()
}

func decodeReplicaFields(raw []byte, columns []replicaColumn) ([]any, error) {
	var fields []any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&fields); err != nil || len(fields) != len(columns) {
		return nil, errors.New("invalid replicated row")
	}
	for i, field := range fields {
		switch x := field.(type) {
		case nil:
		case string:
			if columns[i].blob {
				decoded, err := hex.DecodeString(x)
				if err != nil {
					return nil, err
				}
				fields[i] = decoded
			}
		case json.Number:
			value, err := strconv.ParseInt(string(x), 10, 64)
			if err != nil {
				return nil, err
			}
			fields[i] = value
		default:
			return nil, fmt.Errorf("unsupported replicated type %T for %s", field, columns[i].name)
		}
	}
	return fields, nil
}

func replicaColumns(columns []replicaColumn) []string {
	names := make([]string, len(columns))
	for i, c := range columns {
		names[i] = quoteColumn(c.name)
	}
	return names
}

func applyReplicaRow(ctx context.Context, tx *sql.Tx, t replicaTable, c replicaChange, newer bool) error {
	key, err := decodeReplicaFields([]byte(c.Key), t.keys)
	if err != nil {
		return err
	}
	where := make([]string, len(t.keys))
	for i, col := range t.keys {
		where[i] = quoteColumn(col.name) + "=?"
	}
	name := quoteColumn(t.name)
	if len(c.Body) == 0 {
		_, err = tx.ExecContext(ctx, "DELETE FROM "+name+" WHERE "+strings.Join(where, " AND "), key...)
		return err
	}
	values, err := decodeReplicaFields(c.Body, t.columns)
	if err != nil {
		return err
	}
	for _, parent := range t.parents {
		refs := make([]any, 0, len(parent.from))
		for _, column := range parent.from {
			if values[column] != nil {
				refs = append(refs, values[column])
			}
		}
		if len(refs) != len(parent.from) {
			continue
		}
		var exists bool
		err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+quoteColumn(parent.table)+" WHERE "+parent.where+")", refs...).Scan(&exists)
		if err != nil || !exists {
			return err
		}
	}
	apply, err := mergeReplicaRow(ctx, tx, t, values, newer)
	if err != nil || !apply {
		return err
	}
	positions := make([]string, len(t.columns))
	updates := make([]string, 0, len(t.columns))
	for i, col := range t.columns {
		positions[i] = "?"
		n := quoteColumn(col.name)
		keyIndex := -1
		for j, k := range t.keys {
			if k.name == col.name {
				keyIndex = j
				break
			}
		}
		if keyIndex >= 0 {
			if fmt.Sprint(values[i]) != fmt.Sprint(key[keyIndex]) {
				return errors.New("replicated primary key did not match")
			}
			continue
		}
		if t.name == "devices" && col.name == "revoked" {
			updates = append(updates, n+"=MAX(devices.revoked,excluded.revoked)")
			continue
		}
		if t.name == "spaces" && col.name == "deleted" {
			updates = append(updates, n+"=MAX(spaces.deleted,excluded.deleted)")
			continue
		}
		if (t.name == "workflow_runs" && (col.name == "base" || col.name == "candidate")) || (t.name == "workflow_steps" && col.name == "checked_commit") {
			updates = append(updates, n+"=COALESCE(NULLIF("+name+"."+n+",''),excluded."+n+")")
			continue
		}
		if t.name == "workflow_runs" && col.name == "updated_at" {
			updates = append(updates, n+"=max(workflow_runs.updated_at,excluded.updated_at)")
			continue
		}
		updates = append(updates, n+"=excluded."+n)
	}
	conflict := " DO NOTHING"
	if len(updates) > 0 {
		conflict = " DO UPDATE SET " + strings.Join(updates, ",")
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO "+name+"("+strings.Join(replicaColumns(t.columns), ",")+") VALUES("+strings.Join(positions, ",")+")"+
		" ON CONFLICT("+strings.Join(replicaColumns(t.keys), ",")+")"+conflict, values...)
	return err
}
