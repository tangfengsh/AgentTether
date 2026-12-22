package hub

import (
	"net/http"
	"strings"

	"agenttether/internal/protocol"
)

const sessionProjectCatalog = `, project_metadata AS (
	SELECT d.id AS device_id,json_extract(j.value,'$.id') AS id,json_extract(j.value,'$.name') AS name,
		COALESCE(json_extract(j.value,'$.location'),'') AS location,d.revoked
	FROM devices d,json_each(d.projects) j
	WHERE json_extract(j.value,'$.id') NOT IN ('` + protocol.AllAgentSessionsID + `','` + protocol.DefaultWorkspaceID + `')
), project_aliases AS (
	SELECT device_id,name,MIN(id) AS id FROM project_metadata GROUP BY device_id,name HAVING COUNT(*)=1
), project_members AS (
	SELECT k.*,CASE
		WHEN k.project_id='` + protocol.DefaultWorkspaceID + `' THEN 'standalone'
		WHEN k.project_id<>'` + protocol.AllAgentSessionsID + `'
			AND (k.source IN ('managed','workflow') OR k.workspace='' OR k.workspace=declared.name) THEN 'id:'||k.project_id
		WHEN k.workspace='' OR (k.agent='workbuddy' AND k.workspace GLOB
			'[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]-[0-9][0-9]-[0-9][0-9]-[0-9][0-9]') THEN 'standalone'
		WHEN alias.id IS NOT NULL THEN 'id:'||alias.id
		ELSE 'name:'||k.workspace
	END AS project_key
	FROM catalog k
	LEFT JOIN project_metadata declared ON declared.device_id=k.device_id AND declared.id=k.project_id
	LEFT JOIN project_aliases alias ON alias.device_id=k.device_id AND alias.name=k.workspace
)`

type sessionProject struct {
	Key       string `json:"key"`
	DeviceID  string `json:"deviceId"`
	Name      string `json:"name"`
	Location  string `json:"location,omitempty"`
	Count     int    `json:"count"`
	UpdatedAt int64  `json:"updatedAt"`
}

func validSessionProject(key string) bool {
	kind, value, _ := strings.Cut(key, ":")
	return key == "standalone" || (kind == "id" && protocol.ValidID(value)) ||
		(kind == "name" && protocol.ValidName(value))
}

func (s *Server) sessionProjects(w http.ResponseWriter, r *http.Request) {
	space, ok := requestSpace(w, r)
	if !ok {
		return
	}
	device := r.URL.Query().Get("deviceId")
	if device != "" && !protocol.ValidDeviceID(device) {
		fail(w, http.StatusBadRequest, "invalid device filter")
		return
	}
	args := []any{device, space, r.URL.Query().Get("excludeManaged") == "1"}
	filter := creatorClause(r.URL.Query().Get("creator"), "", &args)
	rows, err := s.sessionReader().QueryContext(r.Context(), sessionCatalog+sessionProjectCatalog+`, activity AS (
		SELECT device_id,project_key,COUNT(*) AS count,MAX(updated_at) AS updated_at
		FROM project_members WHERE (?1='' OR device_id=?1) AND (NOT ?3 OR source<>'managed' OR EXISTS(SELECT 1 FROM share_tasks a WHERE a.task=reference)) `+filter+` GROUP BY device_id,project_key
	), project_keys AS (
		SELECT device_id,project_key FROM activity
		UNION SELECT device_id,'id:'||id FROM project_metadata WHERE revoked=0 AND (?1='' OR device_id=?1)
	)
	SELECT k.project_key,k.device_id,CASE WHEN k.project_key='standalone' THEN '独立会话'
		WHEN k.project_key LIKE 'id:%' THEN COALESCE(p.name,substr(k.project_key,4))
		ELSE substr(k.project_key,6) END AS name,
		COALESCE(p.location,''),COALESCE(a.count,0),COALESCE(a.updated_at,0) AS recent_activity
	FROM project_keys k
	LEFT JOIN activity a ON a.device_id=k.device_id AND a.project_key=k.project_key
	LEFT JOIN project_metadata p ON p.device_id=k.device_id AND 'id:'||p.id=k.project_key
	WHERE (?2='' OR `+deviceSpaceSQL("k.device_id")+`=?2)
		ORDER BY k.project_key='standalone',recent_activity DESC,name,k.device_id,k.project_key`, args...)
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	items := []sessionProject{}
	for rows.Next() {
		var p sessionProject
		if err := rows.Scan(&p.Key, &p.DeviceID, &p.Name, &p.Location, &p.Count, &p.UpdatedAt); err != nil {
			internalError(w, err)
			return
		}
		items = append(items, p)
	}
	if err := rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, items)
}
