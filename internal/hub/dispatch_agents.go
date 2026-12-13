package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"agenttether/internal/protocol"
)

const dispatchAgentSchema = `
CREATE TABLE IF NOT EXISTS device_dispatch_agents (
	device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
	agents TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS task_execution (
	task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
	agent TEXT NOT NULL,
	workspace TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS hub_pair_dispatches (
	task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE
);
`

const taskExecutionAgent = `COALESCE((SELECT agent FROM task_execution WHERE task_id=tasks.id),'codex')`
const taskExecutionWorkspace = `COALESCE((SELECT workspace FROM task_execution WHERE task_id=tasks.id),'')`

func saveDispatchAgents(ctx context.Context, tx *sql.Tx, device string, agents *[]string) error {
	if agents == nil {
		_, err := tx.ExecContext(ctx, "DELETE FROM device_dispatch_agents WHERE device_id=?", device)
		return err
	}
	seen := make([]string, 0, len(*agents))
	for _, agent := range *agents {
		if !protocol.ValidDispatchAgent(agent) || slices.Contains(seen, agent) {
			return errors.New("invalid dispatch agent inventory")
		}
		seen = append(seen, agent)
	}
	body, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO device_dispatch_agents(device_id,agents) VALUES(?,?)
		ON CONFLICT(device_id) DO UPDATE SET agents=excluded.agents WHERE agents<>excluded.agents`, device, string(body))
	return err
}

func deviceCanDispatch(ctx context.Context, tx *sql.Tx, device, agent string) (bool, error) {
	var allowed bool
	err := tx.QueryRowContext(ctx, `SELECT COALESCE((
		SELECT EXISTS(SELECT 1 FROM json_each(a.agents) WHERE value=?1)
		FROM device_dispatch_agents a WHERE a.device_id=?2
	),?1='codex')`, agent, device).Scan(&allowed)
	return allowed, err
}
