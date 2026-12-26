package hub

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestMatchBotRequest(t *testing.T) {
	for input, want := range map[string]string{
		"请帮我评审一下这个需求：扫码登录": "requirements", "帮我做需求评审，看看有没漏掉的场景": "requirements",
		"评审这份退款需求，指出缺漏、冲突和验收条件。先不写代码。": "requirements",
		"帮我评审一下这段登录代码":                 "review", "评审购物车需求文档": "requirements",
		"检查一下这个 PR 的改动": "pr-review", "帮我做个 PR Review": "pr-review",
		"测试一下新增接口": "regression", "麻烦帮我跑一下回归测试": "regression", "测一下重复提交": "regression",
		"需求评审和 PR Review 这两个 Bot 有什么不同": "", "PR Review 是什么": "", "代码评审 Bot 怎么配置": "",
		"评审订单，后续需求待确认": "", "测试环境部署在哪": "", "分析代码评审 Bot 有什么用": "",
		"评审需求，说明原型和实现有什么区别":                     "requirements",
		"https://github.com/a/b/pull/45 帮我评审一下": "pr-review", "https://github.com/a/b/pull/45 先不用审核": "",
		"需求评审：设计扫码": "requirements", "Review requirements for joining": "requirements",
		"帮我 review 一下这个 PR": "pr-review", "PR Review #27": "pr-review", "review this pr": "pr-review",
		"评审 PR https://github.com/a/b/pull/123": "pr-review", "麻烦审一下这个 PR": "pr-review",
		"https://github.com/a/b/pull/123/files?view=split": "pr-review", "https://gitlab.acme.test/a/b/-/merge_requests/5": "pr-review",
		"review https://example.com:8888/org/repo/pull-requests/42": "pr-review",
		"开发登录功能，完成后评审代码":                                            "develop", "修复 https://github.com/a/b/pull/123 这个问题": "develop",
		"代码评审，请看当前修改": "review", "请帮我跑一下测试": "regression",
		"review code": "review", "run tests": "regression", "按 DevFlow 修一下": "coordinator",
		"review product decisions": "", "developer guide": "", "开发环境是什么": "", "开发者账号怎么申请": "",
		"不用审核 PR": "", "不要评审需求": "", "在 README 里说明 https://github.com/a/b/pull/123": "",
		"https://github.com/a/b/issues/12": "", "https://github.com/a/b/pull/notanumber": "",
		"告诉我代码评审是什么": "", "": "",
	} {
		if got := detectBotRole(input); got != want {
			t.Errorf("%q = %s, want %s", input, got, want)
		}
	}
	b := botBindings{
		defaults: []botRule{{Role: "review", BotID: "old", Mode: "auto", Keyword: "old-code"}, {Role: "develop", BotID: "dev", Mode: "auto"}, {Role: "regression", BotID: "test", Mode: "auto"}},
		project:  []botRule{{Role: "review", BotID: "new", Mode: "ask", Keyword: "audit"}, {Role: "custom-role", Mode: "auto", BotID: "biz", Keyword: "R&D"}, {Role: "regression", Mode: "stay"}},
	}
	for input, want := range map[string]botMatchView{
		"代码评审":      {Role: "review", BotID: "new", Mode: "ask", Source: "project"},
		"修复问题":      {Role: "develop", BotID: "dev", Mode: "auto", Source: "device"},
		"运行测试":      {Role: "regression", Mode: "stay", Source: "project"},
		"old-code":  {Mode: "stay"},
		"R&d":       {Role: "custom-role", Mode: "auto", BotID: "biz", Source: "project"},
		"R&d audit": {Mode: "choose"},
		"需求评审":      {Mode: "stay", Role: "requirements"},
	} {
		if got := b.match(input, ""); got != want {
			t.Errorf("match(%q) = %+v, want %+v", input, got, want)
		}
	}
	if got := b.match("R&D", "review"); got.BotID != "new" || got.Mode != "ask" {
		t.Errorf("explicit role changed by child text: %+v", got)
	}
}

func checkBotAssignments(t *testing.T, h *Server, origin, owner, d, extra, a, blocked, planOnly, botOnly, both string, do func(string, string, string, any, int) *httptest.ResponseRecorder) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.db.Exec("UPDATE devices SET public_key=? WHERE id IN (?,?)", pub, d, extra); err != nil {
		t.Fatal(err)
	}
	if _, err = h.db.Exec("INSERT INTO device_bot_dispatch(device_id) VALUES(?)", d); err != nil {
		t.Fatal(err)
	}
	worker := func(device, id, role string, status int) protocol.BotAssignment {
		t.Helper()
		path := "/v1/workers/bot-requests/" + id
		if role != "" {
			path += "?role=" + role
		}
		req := httptest.NewRequest("GET", origin+path, nil)
		stamp := strconv.FormatInt(time.Now().Unix(), 10)
		req.Header.Set("X-AgentTether-Device", device)
		req.Header.Set("X-AgentTether-Time", stamp)
		req.Header.Set("X-AgentTether-Signature", protocol.Encode(ed25519.Sign(key, protocol.WorkerRequestProof("bot-request", origin, device, "GET", path, stamp, ""))))
		rec := httptest.NewRecorder()
		h.Handler().ServeHTTP(rec, req)
		var result protocol.BotAssignment
		if rec.Code != status || status == 200 && json.Unmarshal(rec.Body.Bytes(), &result) != nil {
			t.Fatalf("request %s got %d, want %d, %s", path, rec.Code, status, rec.Body)
		}
		return result
	}
	bot := workflowBot{ID: "spec", Name: "需求评审 Bot", Role: "requirements", Agent: "codex", DeviceID: d, Memory: "owner note", Skills: "spec-skill", Instructions: "private rubric"}
	do("PUT", "workflow-bots/spec", owner, bot, 200)
	if result := do("GET", "workspace/workflow-bots", both, nil, 200).Body.String(); strings.Contains(result, "owner note") || strings.Contains(result, "spec-skill") || strings.Contains(result, "private rubric") {
		t.Fatal("owner configuration leaked")
	}
	q := botScope{Space: "default", Device: d, Agent: "codex"}
	defaults := botRuleSet{q, []botRule{{Role: "requirements", Mode: "auto", BotID: "spec"}, {Role: "review", Mode: "ask", BotID: "bot-a"}}}
	do("PUT", "bot-rules", both, defaults, 403)
	do("PUT", "bot-rules", owner, defaults, 200)
	do("GET", "bot-rules?space=default&deviceId="+d+"&agent=codex", owner, nil, 200)
	for _, rules := range [][]botRule{
		{{Role: "../bad", Mode: "stay"}},
		{{Role: "review", Mode: "stay", BotID: "spec"}},
		{{Role: "review", Mode: "auto"}},
		{{Role: "review", Mode: "unknown", BotID: "spec"}},
		{{Role: "review", Mode: "stay"}, {Role: "review", Mode: "stay"}},
		{{Role: "review", Mode: "stay", Keyword: "a"}, {Role: "other", Mode: "stay", Keyword: "A"}},
	} {
		do("PUT", "bot-rules", owner, botRuleSet{q, rules}, 400)
	}
	do("PUT", "bot-rules", owner, botRuleSet{q, []botRule{{Role: "review", Mode: "auto", BotID: "bot-hidden"}}}, 409)
	q.Project = "repo"
	preview := struct {
		botScope
		Prompt string `json:"prompt"`
	}{q, "需求评审 登录"}
	for _, token := range []string{a, planOnly, blocked} {
		do("POST", "workspace/bot-match?space=default", token, preview, 403)
	}
	for _, token := range []string{both, botOnly, owner} {
		route := "workspace/bot-match?space=default"
		if token == owner {
			route = "bot-match"
		}
		raw := do("POST", route, token, preview, 200).Body.Bytes()
		var match botMatchView
		if json.Unmarshal(raw, &match) != nil || match.BotID != "spec" || match.Source != "device" {
			t.Fatal("preview", string(raw))
		}
	}
	// Native computer dispatch can name a role; ambiguous or unbound
	// requests must never become ordinary Agent work.
	taskID := "task-" + protocol.Token()
	direct := map[string]any{"id": taskID, "prompt": "Fix code, then check this spec", "agent": "codex", "deviceId": d, "projectId": "repo", "bot": botPick{Mode: "role", Role: "unbound"}}
	do("POST", "tasks", owner, direct, 409)
	direct["bot"] = botPick{Mode: "role", Role: "requirements"}
	do("POST", "tasks", owner, direct, 201)
	do("POST", "tasks", owner, direct, 200)
	if _, err = h.db.Exec("UPDATE tasks SET status='running' WHERE id=?", taskID); err != nil {
		t.Fatal(err)
	}
	if native := worker(d, taskID, "", 200); native.ID != "spec" || native.Role != "requirements" {
		t.Fatal(native)
	}
	if _, err = h.db.Exec("UPDATE tasks SET status='completed' WHERE id=?", taskID); err != nil {
		t.Fatal(err)
	}
	preview.Project = "hidden"
	do("POST", "workspace/bot-match?space=default", both, preview, 403)
	o := sharedOptions{Action: "create", Device: d, Project: "repo", Agent: "codex", Prompt: preview.Prompt, Bot: &botPick{Mode: "auto", BotID: "spec"}}
	o.Bot.ExpectedMode = "ask"
	do("POST", "shared", both, o, 409)
	o.Bot.ExpectedMode = "auto"
	for _, token := range []string{a, blocked, planOnly} {
		do("POST", "shared", token, o, 403)
	}
	create := func(token string) string {
		t.Helper()
		var task protocol.Task
		if json.Unmarshal(do("POST", "shared", token, o, 201).Body.Bytes(), &task) != nil || task.ID == "" {
			t.Fatal("missing task")
		}
		worker(d, task.ID, "", 403) // still queued
		if _, err := h.db.Exec("UPDATE tasks SET status='running' WHERE id=?", task.ID); err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	single := create(botOnly)
	if b := worker(d, single, "", 200); b.Handoff || len(b.Roles) > 0 || b.ID != "spec" {
		t.Fatal(b)
	}
	worker(d, single, "review", 403)
	if _, err := h.db.Exec("UPDATE tasks SET status='completed' WHERE id=?", single); err != nil {
		t.Fatal(err)
	}
	worker(d, single, "", 403)
	id := create(both)
	b := worker(d, id, "", 200)
	if b.ID != "spec" || !b.Handoff || !strings.Contains(b.Instructions, "owner note") || len(b.Skills) != 1 || b.Skills[0] != "spec-skill" {
		t.Fatal(b)
	}
	if c := worker(d, id, "review", 200); c.ID != "bot-a" || c.Mode != "ask" {
		t.Fatal(c)
	}
	if c := worker(d, id, "unbound", 200); c.ID != "" || c.Mode != "stay" {
		t.Fatal(c)
	}
	worker(extra, id, "review", 403)
	do("PUT", "bot-rules", owner, botRuleSet{q, []botRule{{Role: "requirements", Mode: "stay"}, {Role: "review", Mode: "stay"}}}, 200)
	do("POST", "shared", both, o, 409)
	if c := worker(d, id, "review", 200); c.ID != "" || c.Mode != "stay" {
		t.Fatal(c)
	}
	o.Bot = &botPick{Mode: "manual", BotID: "bot-hidden"}
	do("POST", "shared", both, o, 409)
	o.Bot = &botPick{Mode: "manual", BotID: "spec"}
	if _, err := h.db.Exec("UPDATE tasks SET status='completed' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	id2 := create(both)
	bot.Memory = "different note"
	do("PUT", "workflow-bots/spec", owner, bot, 200)
	worker(d, id, "review", 403)
	worker(d, id2, "", 403)
	if _, err := h.db.Exec("UPDATE tasks SET status='stopped' WHERE id=?", id2); err != nil {
		t.Fatal(err)
	}
}

// Both nodes must understand task tickets before exposing the selector, and
// the default binding must replicate separately from the legacy team profile.
func TestBotCapabilityNegotiationAndPairSync(t *testing.T) {
	a, b := newReplicaPair(t)
	ctx := t.Context()
	device := protocol.Token()
	if _, err := a.db.Exec("INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,'Test','darwin',?,?)", device, make([]byte, 32), `[{"id":"demo","name":"Demo"}]`); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"device_workflow_tasks", "device_bot_dispatch"} {
		if _, err := a.db.Exec("INSERT INTO "+table+"(device_id) VALUES(?)", device); err != nil {
			t.Fatal(err)
		}
	}
	exchange := func(from, to *Server, old bool) {
		t.Helper()
		out, err := from.readReplicaExchange(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if old {
			out.Bots = false
			for _, change := range out.Changes {
				if change.Table == "device_bot_dispatch" {
					t.Fatal("new table sent to legacy peer")
				}
			}
		}
		if err = to.applyReplicaExchange(ctx, out); err != nil {
			t.Fatal(err)
		}
	}
	exchange(a, b, true)
	exchange(b, a, true)
	if a.botsEnabled() || b.botsEnabled() {
		t.Fatal("Bot capability exposed on mixed pair")
	}
	exchange(a, b, false)
	exchange(b, a, false)
	exchange(a, b, false)
	exchange(b, a, false)
	if !a.botsEnabled() || !b.botsEnabled() {
		t.Fatal("Bot feature unavailable on current pair")
	}
	ds, err := b.devices(ctx)
	if err != nil || len(ds) != 1 || ds[0].ID != device || !ds[0].BotDispatch {
		t.Fatal("Worker capability not replicated", ds, err)
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	p := workflowProfile{Space: "default", Device: device, BotRules: map[string][]botRule{"codex": {{Role: "review", Mode: "stay"}}}}
	if err = putWorkflowProfile(ctx, tx, p); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	exchange(b, a, false)
	other, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Rollback()
	rules, err := (botScope{Space: "default", Device: device, Project: "demo", Agent: "codex"}).bindings(ctx, other)
	if err != nil || rules.match("代码评审", "").Source != "device" {
		t.Fatal("lost binding", rules, err)
	}
}
