package hub

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestMemberCodexLoginLease(t *testing.T) {
	const origin = "https://local.test"
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), origin, protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := h.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	saveMember := func(m member) {
		b, _ := json.Marshal(m)
		exec("INSERT OR REPLACE INTO share_members(id,policy,revision) VALUES(?,?,?)", m.ID, string(b), m.Revision)
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	device, other := protocol.Token(), protocol.Token()
	for _, id := range []string{device, other} {
		exec(`INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,'Mac','darwin',?,'[{"id":"work","name":"Work"}]')`, id, []byte(pub))
	}
	m := member{ID: "starter", Revision: protocol.Token(), Grant: grant{Devices: []string{device}, Projects: []string{device + "/work"}, Rights: []string{"create", "codex", "reuseAgent"}}}
	saveMember(m)
	id := "member-" + protocol.Token()
	exec("INSERT INTO tasks VALUES(?,?,'work','test','queued',1,1)", id, device)
	p := protocol.SharedTask{Member: m.ID, ReuseAgent: true}
	saveTurn := func() {
		body, _ := json.Marshal(p)
		exec("INSERT OR REPLACE INTO share_tasks VALUES(?,?,?,?)", id, m.ID, m.Revision, string(body))
	}
	saveTurn()
	lease := func(worker, turn string, want int) {
		t.Helper()
		path := "/v1/workers/member-tasks/" + id + "?action=codex-login" + turn
		r := httptest.NewRequest("GET", origin+path, nil)
		now := strconv.FormatInt(time.Now().Unix(), 10)
		r.Header.Set("X-AgentTether-Device", worker)
		r.Header.Set("X-AgentTether-Time", now)
		r.Header.Set("X-AgentTether-Signature", protocol.Encode(ed25519.Sign(key, protocol.WorkerRequestProof("member-task", origin, worker, "GET", path, now, ""))))
		rec := httptest.NewRecorder()
		h.Handler().ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("got %d, want %d", rec.Code, want)
		}
		if want == 200 {
			var payload map[string]string
			if rec.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(rec.Body.Bytes(), &payload) != nil || payload["token"] != "" || payload["repository"] != "" {
				t.Fatal("unexpected credential on login lease")
			}
		}
	}
	lease(device, "", 403)
	exec("UPDATE tasks SET status='running'")
	lease(other, "", 403)
	lease(device, "", 200)
	p.ReuseAgent = false
	saveTurn()
	lease(device, "", 403)
	p.ReuseAgent = true
	p.Turn = 1
	saveTurn()
	lease(device, "", 403)
	lease(device, "&turn=0", 403)
	lease(device, "&turn=1", 200)
	exec("INSERT INTO task_execution VALUES(?,'claude-code','')", id)
	lease(device, "&turn=1", 403)
	exec("UPDATE task_execution SET agent='codex'")
	m.Grant.Blocked = map[string][]string{device: {"reuseAgent"}}
	saveMember(m)
	lease(device, "&turn=1", 403)
	// When another member replies, check their rights and audit their ID.
	actor := member{ID: "responder", Revision: protocol.Token(), Grant: grant{All: true, AllProjects: true, Rights: []string{"codex", "others", "replyOthers"}}}
	saveMember(actor)
	p.Responder, p.ResponderRevision = actor.ID, actor.Revision
	saveTurn()
	lease(device, "&turn=1", 403)
	actor.Grant.Rights = append(actor.Grant.Rights, "reuseAgent")
	saveMember(actor)
	lease(device, "&turn=1", 200)
	var n int
	if err := h.db.QueryRow("SELECT count(*) FROM share_audit WHERE actor=? AND action='worker.codex-login' AND target=?", actor.ID, id).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	exec("UPDATE share_members SET revision='changed' WHERE id=?", actor.ID)
	lease(device, "&turn=1", 403)
	saveMember(actor)
	exec("INSERT INTO task_controls VALUES(?,'stop','stop','{}','queued')", id)
	lease(device, "&turn=1", 403)
}
