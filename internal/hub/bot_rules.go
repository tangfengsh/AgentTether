package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"agenttether/internal/protocol"
)

// A binding answers one role request. It never specifies a next step.
// An empty project is the per-device default. Both scopes live in the
// existing, replicated profile store, separately for each execution Agent.
type botRule struct {
	Role    string `json:"role"`
	Keyword string `json:"keyword,omitempty"`
	Mode    string `json:"mode"`
	BotID   string `json:"botId,omitempty"`
}

type botScope struct {
	Space   string `json:"spaceId"`
	Device  string `json:"deviceId"`
	Agent   string `json:"agent"`
	Project string `json:"projectId"`
}

type botRuleSet struct {
	botScope
	Rules []botRule `json:"rules"`
}

type botPick struct {
	Role         string `json:"role,omitempty"`
	ExpectedMode string `json:"expectedMode,omitempty"`
	Mode         string `json:"mode"`
	BotID        string `json:"botId,omitempty"`
}

type botMatchView struct {
	Mode   string `json:"mode"`
	Role   string `json:"role,omitempty"`
	Source string `json:"source,omitempty"`
	BotID  string `json:"botId,omitempty"`
}

var errBotChanged = errors.New("Bot 或匹配规则已变化，请刷新后重新选择")

func validBotRole(role string) bool {
	return protocol.ValidWorkflowRole(role) || role == "requirements" || role == "pr-review" || role == "coordinator"
}
func validBotSkills(names string) bool {
	for _, name := range protocol.BotSkills(names) {
		if !protocol.ValidSkillName(name) {
			return false
		}
	}
	return true
}

func (s *Server) botsEnabled() bool {
	return s.cluster == nil || s.workflowsEnabled() && s.teamEnabled() && s.cluster.peerBots.Load()
}

func (s *Server) botRules(w http.ResponseWriter, r *http.Request) {
	if !s.botsEnabled() {
		fail(w, 503, "workflow_pair_sync_pending")
		return
	}
	var req botRuleSet
	if r.Method == "GET" {
		q := r.URL.Query()
		req.botScope = botScope{Space: q.Get("space"), Device: q.Get("deviceId"), Agent: q.Get("agent"), Project: q.Get("projectId")}
	} else if !readRequest(w, r, &req) {
		return
	}
	if !validSpace(req.Space) || !protocol.ValidDeviceID(req.Device) || !protocol.ValidDispatchAgent(req.Agent) || req.Project != "" && !protocol.ValidDispatchWorkspace(req.Project) || len(req.Rules) > 32 {
		fail(w, 400, "无效的 Bot 规则")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	if err := workflowDevice(ctx, tx, req.Device, req.Space, req.Agent); err != nil {
		workflowError(w, err)
		return
	}
	if req.Project != "" && !canUseBotProject(ctx, tx, req.Device, req.Project) {
		fail(w, 409, "workflow_project_unavailable")
		return
	}
	profile, err := readWorkflowProfile(ctx, tx, req.Space, req.Device, req.Project, "")
	if err != nil {
		internalError(w, err)
		return
	}
	if r.Method == "GET" {
		req.Rules = profile.BotRules[req.Agent]
	} else {
		seen, words := map[string]bool{}, map[string]bool{}
		for i, rule := range req.Rules {
			word := strings.TrimSpace(rule.Keyword)
			key := strings.ToLower(word)
			if !protocol.ValidID(rule.Role) || seen[rule.Role] || words[key] || utf8.RuneCountInString(word) > 64 || strings.IndexFunc(word, unicode.IsControl) >= 0 ||
				(rule.Mode != "auto" && rule.Mode != "ask" && rule.Mode != "stay") || (rule.Mode == "stay") != (rule.BotID == "") {
				fail(w, 400, "无效的 Bot 规则")
				return
			}
			seen[rule.Role] = true
			if word != "" {
				words[key] = true
			}
			req.Rules[i].Keyword = word
			if rule.BotID != "" {
				if _, _, err := req.bot(ctx, tx, rule.BotID); err != nil {
					fail(w, 409, errBotChanged.Error())
					return
				}
			}
		}
		if profile.BotRules == nil {
			profile.BotRules = map[string][]botRule{}
		}
		profile.BotRules[req.Agent] = req.Rules
		if err = putWorkflowProfile(ctx, tx, profile); err == nil {
			err = tx.Commit()
		}
		if err != nil {
			internalError(w, err)
			return
		}
	}
	if req.Rules == nil {
		req.Rules = []botRule{}
	}
	write(w, 200, req)
}

func canUseBotProject(ctx context.Context, tx *sql.Tx, device, project string) bool {
	var ok int
	return tx.QueryRowContext(ctx, `SELECT 1 FROM devices d, json_each(d.projects) p WHERE d.id=? AND d.revoked=0
 AND json_extract(p.value,'$.id')=? AND COALESCE(json_extract(p.value,'$.observeOnly'),0)=0`, device, project).Scan(&ok) == nil
}

func (q botScope) bot(ctx context.Context, tx *sql.Tx, id string) (workflowBot, string, error) {
	var b workflowBot
	var raw string
	if !protocol.ValidID(id) || tx.QueryRowContext(ctx, "SELECT spec FROM workflow_bots WHERE id=? AND device_id=?", id, q.Device).Scan(&raw) != nil ||
		json.Unmarshal([]byte(raw), &b) != nil || b.ID != id || b.DeviceID != q.Device || b.Agent != q.Agent || !validBotRole(b.Role) || !validBotSkills(b.Skills) ||
		b.Model != "" && checkWorkflowModel(ctx, tx, q.Device, b.Agent, workflowModel{b.Model, b.ReasoningEffort}) != nil {
		return b, "", errBotChanged
	}
	return b, memberDigest(raw), nil
}

// Match explicit requests only. A URL elsewhere in a prompt is context, not
// permission to start a review. Project bindings replace the same role even
// when the override is "stay". User keywords are literal, never executable.
var prLink = regexp.MustCompile(`(?i)^https?://[a-z0-9.-]+(:[0-9]+)?/[^?#\s]+/(?:pull|pull-requests|merge_requests)/[1-9][0-9]*(?:[/?#][^\s]*)?$`)
var explicitReview = regexp.MustCompile(`^(?:评审|审核|审查|分析|检查|审一下|审|review)(?:一下|下)?(?:这个|这份|这个版本的|该|这段|这项|这次|当前)?(需求|代码|pr(?:[^a-z]|$))`)

// A named subject must be in the same short clause as the review verb.
// "评审这份退款需求" qualifies, "评审订单，后续需求待确认" does not.
var namedReview = regexp.MustCompile(`^(?:评审|审核|审查|审一下|review)[\p{Han}a-z0-9_-]{1,18}?(需求|代码)(?:文档|说明|清单|变更|改动)?(?:$|[，,。:：、!?！？;；])`)

// Questions about role settings should remain with the current Agent.
const rolePhrase = `(?:需求评审|代码评审|prreview|回归测试|自动化测试|开发bot|测试bot)`

var botQuestion = regexp.MustCompile(`^(?:分析|检查)?` + rolePhrase +
	`(?:[和跟与及、]` + rolePhrase + `(?:这两个)?)?(?:的?bot)?` +
	`(?:是什么|有什么(?:用|区别|不同|差异)|怎么(?:配置|设置|用)|如何(?:配置|设置|使用))`)
var reviewAfterLink = regexp.MustCompile(`(?i)^(?:请|帮我|帮忙|麻烦|please\s+)*(?:评审|审核|审查|审一下|review\b)`)
var nonDevelopment = regexp.MustCompile(`^(?:开发环境|开发者|开发工具|开发账号|开发文档|开发流程|开发机|实现原理|实现方式|修复记录|修复进度)`)
var roleIntents = []struct {
	role  string
	verbs []string
}{
	{"pr-review", []string{"pr review", "review pr", "review this pr", "审核pr", "审查pr", "评审pr", "pr评审", "pr审核", "pr审查", "review pull request"}},
	{"requirements", []string{"需求评审", "需求分析", "评审需求", "分析需求", "审查需求", "审核需求", "review requirements", "review spec"}},
	{"review", []string{"代码评审", "评审代码", "代码审查", "审查代码", "代码审核", "code review", "review code"}},
	{"regression", []string{"自动化测试", "回归测试", "运行测试", "执行测试", "跑一下测试", "跑一下回归测试", "测试一下", "测一下", "跑个测试", "run tests", "regression test"}},
	{"architect", []string{"架构设计", "设计架构", "架构评审"}},
	{"devops", []string{"运维排查", "部署检查", "发布检查"}},
	{"coordinator", []string{"devflow", "按 devflow", "按devflow", "协调任务"}},
	{"develop", []string{"开发", "实现", "修复", "implement ", "fix "}},
}

func detectBotRole(prompt string) string {
	text := strings.ToLower(strings.TrimSpace(prompt))
	for _, prefix := range []string{"麻烦", "请", "帮我", "帮忙", "please ", "看一下", "给我", "对这个", "对这份", "做一下", "做一次", "做一个", "做个", "进行", "做"} {
		text = strings.TrimSpace(strings.TrimPrefix(text, prefix))
	}
	compact := strings.Join(strings.Fields(text), "")
	if nonDevelopment.MatchString(compact) || botQuestion.MatchString(compact) {
		return ""
	}
	explicit := explicitReview.FindStringSubmatch(compact)
	if explicit == nil {
		explicit = namedReview.FindStringSubmatch(compact)
	}
	if explicit != nil {
		switch explicit[1] {
		case "需求":
			return "requirements"
		case "代码":
			return "review"
		default:
			return "pr-review"
		}
	}
	if prLink.MatchString(text) {
		return "pr-review"
	}
	if i := strings.IndexFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r == '，' || r == '。' }); i > 0 &&
		prLink.MatchString(text[:i]) && reviewAfterLink.MatchString(strings.TrimLeft(text[i:], "，。 \t\n\r")) {
		return "pr-review"
	}
	for _, word := range []string{"评审", "审核", "审查", "审一下", "看一下", "review "} {
		if !strings.HasPrefix(text, word) {
			continue
		}
		for _, part := range strings.Fields(strings.NewReplacer("，", " ", "。", " ", "：", " ", "、", " ").Replace(strings.TrimPrefix(text, word))) {
			if prLink.MatchString(strings.Trim(part, "<>[]()（）,.")) {
				return "pr-review"
			}
		}
	}
	for _, it := range roleIntents {
		for _, word := range it.verbs {
			haystack := text
			if !strings.Contains(word, " ") {
				haystack = compact
			}
			if !strings.HasPrefix(haystack, word) {
				continue
			}
			// A match must end on a word boundary. For example, "review
			// product decisions" is unrelated to a pull request.
			if n := len(word); n < len(haystack) && word[n-1] >= 'a' && word[n-1] <= 'z' && haystack[n] >= 'a' && haystack[n] <= 'z' {
				continue
			}
			return it.role
		}
	}
	return ""
}

type botBindings struct{ project, defaults []botRule }

func (q botScope) bindings(ctx context.Context, tx *sql.Tx) (botBindings, error) {
	var b botBindings
	p, err := readWorkflowProfile(ctx, tx, q.Space, q.Device, q.Project, "")
	if err != nil {
		return b, err
	}
	d, err := readWorkflowProfile(ctx, tx, q.Space, q.Device, "", "")
	if err != nil {
		return b, err
	}
	b.project, b.defaults = p.BotRules[q.Agent], d.BotRules[q.Agent]
	return b, nil
}
func (b botBindings) roles() []string {
	var names []string
	for _, list := range [][]botRule{b.project, b.defaults} {
		for _, r := range list {
			if !slices.Contains(names, r.Role) {
				names = append(names, r.Role)
			}
		}
	}
	return names
}
func (b botBindings) match(prompt, role string) botMatchView {
	intent := role
	if role == "" {
		intent = detectBotRole(prompt)
	}
	seen := map[string]bool{}
	for i, list := range [][]botRule{b.project, b.defaults} {
		var best *botRule
		for j, rule := range list {
			if seen[rule.Role] {
				continue
			}
			seen[rule.Role] = true
			if role == "" && rule.Keyword != "" && strings.Contains(strings.ToLower(prompt), strings.ToLower(rule.Keyword)) {
				if best != nil && best.Role != rule.Role && best.Keyword != "" && strings.Contains(strings.ToLower(prompt), strings.ToLower(best.Keyword)) {
					return botMatchView{Mode: "choose"}
				}
				best = &list[j]
			} else if rule.Role == intent && best == nil {
				best = &list[j]
			}
		}
		if best != nil {
			source := "project"
			if i == 1 {
				source = "device"
			}
			return botMatchView{Role: best.Role, Mode: best.Mode, Source: source, BotID: best.BotID}
		}
	}
	return botMatchView{Mode: "stay", Role: intent}
}

func (s *Server) botMatch(w http.ResponseWriter, r *http.Request, ws *memberWorkspace) {
	if !s.botsEnabled() {
		fail(w, 503, "workflow_pair_sync_pending")
		return
	}
	var in struct {
		botScope
		Prompt string `json:"prompt"`
	}
	if !readRequest(w, r, &in) {
		return
	}
	if !protocol.ValidDeviceID(in.Device) || !protocol.ValidDispatchWorkspace(in.Project) || !protocol.ValidDispatchAgent(in.Agent) || len(in.Prompt) > protocol.MaxPrompt {
		fail(w, 400, "invalid Bot request")
		return
	}
	ctx := r.Context()
	if ws != nil {
		if !ws.member.Grant.on(in.Device).has("useBot") || !slices.ContainsFunc(ws.devices, func(d protocol.Device) bool {
			return d.ID == in.Device && d.BotDispatch && d.DispatchAgents != nil && slices.Contains(*d.DispatchAgents, in.Agent) &&
				slices.ContainsFunc(d.Projects, func(p protocol.Project) bool { return p.ID == in.Project })
		}) {
			denyMember(w, r)
			return
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	var space string
	if tx.QueryRowContext(ctx, "SELECT "+deviceSpaceSQL("d.id")+" FROM devices d JOIN device_bot_dispatch cap ON cap.device_id=d.id WHERE d.id=? AND d.revoked=0", in.Device).Scan(&space) != nil ||
		ws == nil && in.Space != space || !canUseBotProject(ctx, tx, in.Device, in.Project) {
		fail(w, 409, "workflow_project_unavailable")
		return
	}
	in.Space = space // a member can organize their own device spaces
	bindings, err := in.bindings(ctx, tx)
	if err != nil {
		internalError(w, err)
		return
	}
	match := bindings.match(in.Prompt, "")
	if match.BotID != "" {
		if _, _, err = in.bot(ctx, tx, match.BotID); err != nil {
			fail(w, 409, errBotChanged.Error())
			return
		}
	}
	write(w, 200, match)
}
