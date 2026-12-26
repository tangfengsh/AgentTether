package hub

import (
	"net/http"
	"strings"

	"agenttether/internal/protocol"
)

const codexSubagentMarker = `json_extract(e.body,'$.kind')='session_started' AND json_extract(e.body,'$.tool')='` + protocol.CodexSubagentTool + `'`

type sessionSubagent struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Preview   string `json:"preview,omitempty"`
	Status    string `json:"status"`
	UpdatedAt int64  `json:"updatedAt"`
}

func (s *Server) sessionSubagents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validSessionID(id) {
		fail(w, http.StatusNotFound, "session not found")
		return
	}
	root := `SELECT d.id,s.native_id AS thread FROM observed_sessions s
		JOIN devices d ON d.id=s.device_id AND d.revoked=0 WHERE s.id=?1 AND ` + observedAgent + `='codex'`
	if task, managed := strings.CutPrefix(id, "t-"); managed {
		id = task
		root = `SELECT d.id,(SELECT json_extract(body,'$.toolTarget') FROM task_events e WHERE e.task_id=t.id
			AND json_extract(body,'$.kind') IN ('running','tool') AND json_extract(body,'$.tool')='` + protocol.CodexThreadTool + `'
			ORDER BY seq LIMIT 1) AS thread FROM tasks t
			JOIN devices d ON d.id=t.device_id AND d.revoked=0 WHERE t.id=?1`
	}
	rows, err := s.sessionReader().QueryContext(r.Context(), `WITH RECURSIVE root AS (`+root+`),
		related(session_id,thread,depth) AS (
			SELECT '',thread,0 FROM root WHERE thread<>''
			UNION
			SELECT child.id,child.native_id,related.depth+1 FROM related
			JOIN observed_events e INDEXED BY observed_codex_subagents ON json_extract(e.body,'$.toolTarget')=related.thread
			JOIN observed_sessions child ON child.id=e.session_id AND child.device_id=(SELECT id FROM root)
			WHERE `+codexSubagentMarker+` AND related.depth<8 AND child.native_id<>(SELECT thread FROM root)
			LIMIT 65
		), agents AS (SELECT DISTINCT session_id FROM related WHERE depth>0)
		SELECT child.id,CASE WHEN child.status='idle' THEN COALESCE((
			SELECT CASE json_extract(e.body,'$.kind') WHEN 'turn_completed' THEN 'completed' ELSE 'interrupted' END
			FROM observed_events e WHERE e.session_id=child.id AND `+observedEventTime+`=child.status_at
			AND json_extract(e.body,'$.kind') IN ('turn_completed','interrupted') ORDER BY e.seq DESC LIMIT 1
		),child.status) ELSE child.status END,child.updated_at,
			COALESCE((SELECT NULLIF(json_extract(e.body,'$.text'),'') FROM observed_events e INDEXED BY observed_codex_subagent_session
				WHERE e.session_id=child.id AND `+codexSubagentMarker+` ORDER BY e.seq DESC LIMIT 1),'') AS name,
			COALESCE((SELECT substr(json_extract(e.body,'$.text'),1,240) FROM observed_events e
				WHERE e.session_id=child.id AND json_extract(e.body,'$.kind') IN ('output','progress')
				ORDER BY `+observedEventTime+` DESC,e.seq DESC LIMIT 1),'') AS preview
		FROM agents JOIN observed_sessions child ON child.id=agents.session_id
		ORDER BY (child.status='running') DESC,child.updated_at DESC,child.id`, id)
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	items := []sessionSubagent{}
	for rows.Next() {
		var item sessionSubagent
		if err := rows.Scan(&item.ID, &item.Status, &item.UpdatedAt, &item.Name, &item.Preview); err != nil {
			internalError(w, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, items)
}
