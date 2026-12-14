package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agenttether/internal/protocol"
)

func TestSessionTimelinePagesAndLiveWatermark(t *testing.T) {
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://hub.example.com", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := context.Background()
	if _, err = h.db.Exec("INSERT INTO devices(id,name,platform,public_key) VALUES('worker','Worker','darwin',X'00')"); err != nil {
		t.Fatal(err)
	}
	manual := protocol.SessionID("worker", "manual", "long-thread")
	if _, err = h.db.Exec(`INSERT INTO observed_sessions(id,device_id,native_id,project_id,status,updated_at)
		VALUES(?,'worker','long-thread','work','idle',2000)`, manual); err != nil {
		t.Fatal(err)
	}
	appendManual := func(text string, at int64) int64 {
		t.Helper()
		body, err := json.Marshal(protocol.Event{Kind: "output", Text: text, CreatedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		result, err := h.db.Exec("INSERT INTO observed_events(session_id,body) VALUES(?,?)", manual, string(body))
		if err != nil {
			t.Fatal(err)
		}
		seq, err := result.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	const count = 123
	for i := range count {
		appendManual(fmt.Sprintf("message %d", i), 1000+int64(i/4))
	}
	late := appendManual("earliest observation, received late", 999)
	read := func(id string, before *timelineCursor) timelinePage {
		t.Helper()
		target := "/v1/app/sessions/" + id + "/timeline"
		if before != nil {
			target += fmt.Sprintf("?before=%d.%d", before.CreatedAt, before.Seq)
		}
		r := httptest.NewRequest("GET", target, nil)
		r.SetPathValue("id", id)
		response := httptest.NewRecorder()
		h.sessionTimeline(response, r)
		var page timelinePage
		if err := json.Unmarshal(response.Body.Bytes(), &page); response.Code != 200 || err != nil {
			t.Fatalf("timeline HTTP %d: %v", response.Code, err)
		}
		return page
	}
	latest := read(manual, nil)
	if len(latest.Events) != timelinePageSize || latest.Before == nil || latest.Through != late ||
		latest.Events[0].Text != "message 73" || latest.Events[49].Text != "message 122" {
		t.Fatalf("unexpected timeline tail or live watermark: events=%d before=%+v through=%d", len(latest.Events), latest.Before, latest.Through)
	}
	second := read(manual, latest.Before)
	if len(second.Events) != timelinePageSize || second.Before == nil || second.Events[49].Text != "message 72" {
		t.Fatal("the earlier page overlapped or skipped tied timestamps")
	}
	first := read(manual, second.Before)
	if len(first.Events) != 24 || first.Before != nil || first.Events[0].Seq != late || first.Events[23].Text != "message 22" {
		t.Fatal("the last available page should include the late observation at its original position")
	}
	newest := appendManual("observed while the browser connected", 3000)
	delta, err := h.liveEvents(ctx, manual, latest.Through)
	if err != nil || len(delta) != 1 || delta[0].Seq != newest {
		t.Fatalf("stream after the snapshot must contain only the new event: %+v, %v", delta, err)
	}

	if _, err = h.db.Exec(`INSERT INTO observed_events(session_id,body) VALUES(?, '{"kind":"turn_model","turnId":"t1","model":"test-model","reasoningEffort":"high","createdAt":1000}')`, manual); err != nil {
		t.Fatal(err)
	}
	if model := read(manual, nil).LatestModel; model == nil || model.Model != "test-model" || model.ReasoningEffort != "high" {
		t.Fatalf("model lost outside first page: %+v", model)
	}
	if _, err = h.db.Exec(`INSERT INTO tasks(id,device_id,project_id,prompt,status,created_at,updated_at)
		VALUES('long-task','worker','work','Check task history','completed',3000,3000)`); err != nil {
		t.Fatal(err)
	}
	for i := range 30 {
		body, err := json.Marshal(protocol.Event{Kind: "output", Text: strings.Repeat("x", protocol.MaxOutput-3), CreatedAt: 3000 - int64(i)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.db.Exec("INSERT INTO task_events(task_id,body) VALUES('long-task',?)", string(body)); err != nil {
			t.Fatal(err)
		}
	}
	task := read("t-long-task", nil)
	if len(task.Events) != 16 || task.Before == nil || task.Before.CreatedAt != 0 || task.Through != task.Events[15].Seq || task.Events[15].CreatedAt != 2971 {
		t.Fatalf("task chunks should respect byte budget and preserve stream order: events=%d before=%+v", len(task.Events), task.Before)
	}
	taskOlder := read("t-long-task", task.Before)
	if len(taskOlder.Events) != 14 || taskOlder.Before != nil || taskOlder.Events[13].Seq+1 != task.Events[0].Seq {
		t.Fatal("task history did not continue from the byte-limited page")
	}
}
