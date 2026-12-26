package hub

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"agenttether/internal/protocol"
)

// Never infer project access from a workspace name. A device-wide observation
// can be grouped by its display name only after passing the device-wide grant.
const memberProjectCatalog = `, project_members AS (
 SELECT k.*, CASE WHEN k.project_id='` + protocol.AllAgentSessionsID + `'
 THEN CASE WHEN k.workspace='' THEN 'standalone' ELSE 'name:'||k.workspace END
 ELSE 'id:'||k.project_id END AS project_key FROM catalog k)`

func (s *Server) localSessionAccess(ctx context.Context, ws *memberWorkspace, id string) (protocol.Session, bool) {
	if len(ws.local) == 0 || !strings.HasPrefix(id, "s-") || !validSessionID(id) {
		return protocol.Session{}, false
	}
	item, err := s.readSessionSummary(ctx, id)
	return item, err == nil && item.Source == "manual" && ws.local[item.DeviceID+"/"+item.ProjectID]
}

// This identity can authorize only a command issued under the same member
// login, grant revision and project. It is never an owner app session.
func (s *Server) localSessionRequest(w http.ResponseWriter, r *http.Request, ws *memberWorkspace, digest string) {
	ctx := r.Context()
	id := r.PathValue("id")
	item, ok := s.localSessionAccess(ctx, ws, id)
	if !ok {
		denyMember(w, r)
		return
	}
	ws.decorate(&item)
	issuer := "member:" + digest + ":" + ws.member.Revision + ":" + item.ProjectID
	r = r.WithContext(context.WithValue(ctx, appSessionKey{}, appSession{ID: issuer}))
	g := ws.member.Grant.on(item.DeviceID)
	switch r.Pattern {
	case memberFileGet, memberFilePost:
		s.openReport(w, r, &memberReport{digest: digest, revision: ws.member.Revision})
	case "GET /v1/app/workspace/sessions/{id}":
		write(w, 200, item)
	case "GET /v1/app/workspace/sessions/{id}/timeline":
		s.sessionTimeline(w, r)
	case "GET /v1/app/workspace/sessions/{id}/events":
		after, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		if err != nil || after < 0 {
			fail(w, 400, "invalid event cursor")
			return
		}
		events, err := s.readStoredEvents(ctx, "SELECT seq,body FROM observed_events WHERE session_id=? AND seq>? ORDER BY seq LIMIT 100", id, after)
		if err != nil {
			internalError(w, err)
			return
		}
		write(w, 200, events)
	case "GET /v1/app/workspace/sessions/{id}/attachments/{attachment}":
		s.appAttachment(w, r)
	case "POST /v1/app/workspace/sessions/{id}/approvals/{approval}/decision":
		if !g.has("approveLocal") {
			denyMember(w, r)
			return
		}
		s.createDesktopDecision(w, r)
	default:
		if !g.has("operateLocal") {
			denyMember(w, r)
			return
		}
		switch r.Pattern {
		case "POST /v1/app/workspace/sessions/{id}/replies":
			s.createSessionReply(w, r)
		case "POST /v1/app/workspace/sessions/{id}/actions":
			s.createSessionAction(w, r)
		case "GET /v1/app/workspace/sessions/{id}/models":
			s.sessionModels(w, r)
		case "GET /v1/app/workspace/sessions/{id}/replies/{reply}":
			s.sessionReplyStatus(w, r)
		case "DELETE /v1/app/workspace/sessions/{id}/replies/{reply}":
			s.cancelSessionReply(w, r)
		case "POST /v1/app/workspace/sessions/{id}/replies/{reply}/handoff":
			s.handoffClaudeReply(w, r)
		case "POST /v1/app/workspace/sessions/{id}/attachments":
			s.uploadAppAttachment(w, r)
		default:
			denyMember(w, r)
		}
	}
}

// The Worker may pick up a queued command long after the HTTP request.
// Bind it to the current login, revision, expiry and registered project.
// The column names below are fixed SQL aliases, never request parameters.
func activeLocalIssuer(issuer, owner string) string {
	return `((` + owner + `.expires_at=0 OR ` + owner + `.expires_at>?) OR
  (` + issuer + ` LIKE 'member:%' AND ` + activeMemberIssuer(issuer) + `))`
}

func activeMemberIssuer(issuer string) string {
	return `EXISTS (
   SELECT 1 FROM share_logins l JOIN share_members sm ON sm.id=l.member
   JOIN devices dev ON dev.id=s.device_id AND dev.revoked=0
   WHERE l.digest=substr(` + issuer + `,8,43) AND ` + issuer + `='member:'||l.digest||':'||sm.revision||':'||s.project_id
    AND l.expires>unixepoch('subsec')*1000 AND NOT json_extract(sm.policy,'$.Disabled')
    AND (json_extract(sm.policy,'$.Until')=0 OR json_extract(sm.policy,'$.Until')>unixepoch('subsec')*1000)
    AND EXISTS (SELECT 1 FROM json_each(dev.projects) p WHERE json_extract(p.value,'$.id')=s.project_id)
  )`
}
