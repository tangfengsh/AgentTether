package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"agenttether/internal/protocol"
)

const modelSchema = `
CREATE TABLE IF NOT EXISTS worker_codex_models (
	device_id TEXT PRIMARY KEY REFERENCES devices(id),
	body TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS session_reply_models (
	reply_id TEXT PRIMARY KEY REFERENCES session_replies(id),
	model TEXT NOT NULL
);
`

const codexModelFreshness = 3 * time.Minute

func saveCodexModels(ctx context.Context, tx *sql.Tx, device string, models []protocol.CodexModel) error {
	if len(models) > 64 {
		return errors.New("too many Codex models")
	}
	for _, model := range models {
		if !protocol.ValidCodexModel(model.ID) || !protocol.ValidName(model.Name) ||
			len(model.ReasoningEfforts) > protocol.MaxCodexReasoningEfforts ||
			(model.DefaultReasoningEffort != "" && !slices.Contains(model.ReasoningEfforts, model.DefaultReasoningEffort)) {
			return errors.New("invalid Codex model")
		}
		for _, effort := range model.ReasoningEfforts {
			if !protocol.ValidCodexReasoningEffort(effort) {
				return errors.New("invalid Codex reasoning effort")
			}
		}
	}
	body, err := json.Marshal(models)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO worker_codex_models(device_id,body,updated_at) VALUES(?,?,?)
		ON CONFLICT(device_id) DO UPDATE SET body=excluded.body,updated_at=excluded.updated_at
 WHERE body<>excluded.body OR updated_at<=excluded.updated_at-? OR updated_at>excluded.updated_at`, device, string(body), time.Now().UnixMilli(), (codexModelFreshness / 3).Milliseconds())
	return err
}

func (s *Server) sessionModels(w http.ResponseWriter, r *http.Request) {
	models := []protocol.CodexModel{}
	var body string
	err := s.reader().QueryRowContext(r.Context(), `SELECT m.body FROM observed_sessions s
		JOIN worker_codex_models m ON m.device_id=s.device_id
		WHERE s.id=? AND m.updated_at>? AND `+codexReplyGranted,
		r.PathValue("id"), time.Now().Add(-codexModelFreshness).UnixMilli()).Scan(&body)
	if err == nil {
		err = json.Unmarshal([]byte(body), &models)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, models)
}
