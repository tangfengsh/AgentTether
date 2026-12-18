package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type desktopThread struct {
	ID                   string
	CWD                  string
	Name                 string
	CanAcceptDirectInput *bool
	Status               struct {
		Type        string
		ActiveFlags []string
	}
}

type desktopClient struct {
	connection *websocket.Conn
	read       func(context.Context, any) error
	write      func(context.Context, any) error
	nextID     int
	onFrame    func(desktopFrame)
}

type desktopRejected struct {
	method  string
	code    int
	message string
}

func (e *desktopRejected) activeWriter() bool {
	return e.method == "thread/resume" && strings.Contains(strings.ToLower(e.message), "already has an active writer")
}

func (e *desktopRejected) Error() string {
	return fmt.Sprintf("%s was rejected (%d)", e.method, e.code)
}

func (c *desktopClient) request(ctx context.Context, method string, params any, result any) error {
	c.nextID++
	if err := c.write(ctx, map[string]any{"id": c.nextID, "method": method, "params": params}); err != nil {
		return err
	}
	for {
		var response struct {
			desktopFrame
			Result json.RawMessage
			Error  *struct {
				Code    int
				Message string
			}
		}
		if err := c.read(ctx, &response); err != nil {
			return err
		}
		var id int
		if json.Unmarshal(response.ID, &id) != nil || id != c.nextID || response.Method != "" {
			if c.onFrame != nil {
				c.onFrame(response.desktopFrame)
			}
			continue
		}
		if response.Error != nil {
			return &desktopRejected{method: method, code: response.Error.Code, message: response.Error.Message}
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(response.Result, result)
	}
}

func allowedDesktopThread(thread desktopThread, id, root string, allSessions bool) bool {
	if thread.ID != id || !filepath.IsAbs(thread.CWD) {
		return false
	}
	cwd, err := filepath.EvalSymlinks(thread.CWD)
	if err != nil {
		return false
	}
	if allSessions {
		info, err := os.Stat(cwd)
		return err == nil && info.IsDir()
	}
	rel, err := filepath.Rel(root, cwd)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

type DesktopEndpoint struct {
	socket    string
	local     *LocalAppServer
	dialOwner func() (desktopOwnerPipe, error)
	appTools  func(context.Context) []openDesktopToolPipe
}

func ControlSocket(path string) DesktopEndpoint {
	return DesktopEndpoint{}.WithDesktopSocket(path)
}

func (e DesktopEndpoint) WithDesktopSocket(path string) DesktopEndpoint {
	e.socket = path
	e.dialOwner = dialDesktopOwner
	e.appTools = findDesktopAppTools
	return e
}

func openDesktopClient(ctx context.Context, endpoint DesktopEndpoint) (*desktopClient, error) {
	return connectDesktopClient(ctx, endpoint, false)
}

var ErrDesktopUnavailable = errors.New("本机 Codex 服务暂时无法连接")

func connectDesktopClient(ctx context.Context, endpoint DesktopEndpoint, experimental bool) (*desktopClient, error) {
	transport := &http.Transport{}
	options := &websocket.DialOptions{HTTPClient: &http.Client{Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	url := "ws://localhost/"
	if endpoint.local != nil {
		url = "ws://" + endpoint.local.address
		options.HTTPHeader = http.Header{"Authorization": {"Bearer " + endpoint.local.token}}
	} else {
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", endpoint.socket)
		}
	}
	defer transport.CloseIdleConnections()
	connection, _, err := websocket.Dial(ctx, url, options)
	if err != nil {
		return nil, ErrDesktopUnavailable
	}
	connection.SetReadLimit(8 << 20)
	client := desktopClient{
		connection: connection,
		read:       func(ctx context.Context, value any) error { return wsjson.Read(ctx, connection, value) },
		write:      func(ctx context.Context, value any) error { return wsjson.Write(ctx, connection, value) },
	}
	if err := client.initialize(ctx, experimental); err != nil {
		connection.CloseNow()
		return nil, errDesktopNotReady
	}
	return &client, nil
}

func (c *desktopClient) initialize(ctx context.Context, experimental bool) error {
	params := map[string]any{
		"clientInfo": map[string]string{"name": "agenttether", "version": "0.1.0"},
	}
	if experimental {
		params["capabilities"] = map[string]bool{"experimentalApi": true}
	}
	if err := c.request(ctx, "initialize", params, nil); err != nil {
		return err
	}
	return c.write(ctx, map[string]string{"method": "initialized"})
}

func DesktopModels(ctx context.Context, endpoint DesktopEndpoint) ([]protocol.CodexModel, error) {
	client, err := openDesktopClient(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer client.connection.CloseNow()
	return client.models(ctx)
}

// DesktopWaitingApprovals reads the state of loaded threads without joining a turn.
func DesktopWaitingApprovals(ctx context.Context, endpoint DesktopEndpoint) (map[string]string, error) {
	client, err := openDesktopClient(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer client.connection.CloseNow()
	waiting := map[string]string{}
	var cursor string
	for {
		var loaded struct {
			Data       []string
			NextCursor string
		}
		params := map[string]any{"limit": 100}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if err := client.request(ctx, "thread/loaded/list", params, &loaded); err != nil {
			return nil, err
		}
		if len(loaded.Data) != 0 {
			var matching struct{ Data []desktopThread }
			if err := client.request(ctx, "thread/list", map[string]any{
				"includedThreadIds": loaded.Data, "limit": len(loaded.Data), "useStateDbOnly": true,
			}, &matching); err != nil {
				return nil, err
			}
			for _, thread := range matching.Data {
				if thread.Status.Type == "active" && slices.Contains(thread.Status.ActiveFlags, "waitingOnApproval") &&
					protocol.ValidID(thread.ID) && filepath.IsAbs(thread.CWD) {
					waiting[thread.ID] = thread.CWD
				}
			}
		}
		if loaded.NextCursor == "" {
			return waiting, nil
		}
		if cursor == loaded.NextCursor {
			return nil, errors.New("invalid loaded thread cursor")
		}
		cursor = loaded.NextCursor
	}
}

type modelList struct {
	Data []struct {
		IsDefault                 bool
		Model, DisplayName        string
		Hidden                    bool
		InputModalities           []string
		DefaultReasoningEffort    string
		SupportedReasoningEfforts []struct{ ReasoningEffort string }
	}
}

func (c *desktopClient) models(ctx context.Context) ([]protocol.CodexModel, error) {
	var response modelList
	if err := c.request(ctx, "model/list", map[string]any{"limit": 64, "includeHidden": false}, &response); err != nil {
		return nil, err
	}
	return response.available(), nil
}
func (response modelList) available() []protocol.CodexModel {
	models := []protocol.CodexModel{}
	for _, m := range response.Data {
		if m.Hidden || !protocol.ValidCodexModel(m.Model) || len(models) == 64 ||
			slices.ContainsFunc(models, func(known protocol.CodexModel) bool { return known.ID == m.Model }) {
			continue
		}
		name := strings.TrimSpace(m.DisplayName)
		if !protocol.ValidName(name) {
			name = m.Model
			if !protocol.ValidName(name) {
				continue
			}
		}
		model := protocol.CodexModel{Default: m.IsDefault, ID: m.Model, Name: name, Images: m.InputModalities == nil || slices.Contains(m.InputModalities, "image")}
		for _, option := range m.SupportedReasoningEfforts {
			effort := option.ReasoningEffort
			if protocol.ValidCodexReasoningEffort(effort) && !slices.Contains(model.ReasoningEfforts, effort) && len(model.ReasoningEfforts) < protocol.MaxCodexReasoningEfforts {
				model.ReasoningEfforts = append(model.ReasoningEfforts, effort)
			}
		}
		if slices.Contains(model.ReasoningEfforts, m.DefaultReasoningEffort) {
			model.DefaultReasoningEffort = m.DefaultReasoningEffort
		}
		models = append(models, model)
	}
	return models
}

var ErrUnconfirmedReply = errors.New("送达待确认，请核对原会话")
var ErrReplyTurnEnded = errors.New("插话对应的回合已结束，可确认后作为下一轮回复发送")
var ErrReplyWriterBusy = errors.New("原会话仍由本机另一个 Codex 窗口占用，释放后可继续回复")
var errDesktopNotReady = errors.New("本机 Codex 服务暂未就绪")

// ReplyToDesktopThread sends input to the original thread through a local Codex service.
func ReplyToDesktopThread(ctx context.Context, endpoint DesktopEndpoint, root string, allSessions bool, reply protocol.SessionReply, prepare func(context.Context) ([]string, string, error)) (string, error) {
	turn, err := replyToDesktopThread(ctx, endpoint, root, allSessions, reply, prepare)
	if !errors.Is(err, ErrReplyWriterBusy) {
		return turn, err
	}
	// A writer rejection occurs before Codex receives any input.
	if endpoint.local != nil && endpoint.socket != "" {
		turn, err = replyToDesktopThread(ctx, ControlSocket(endpoint.socket), root, allSessions, reply, prepare)
		if !errors.Is(err, ErrDesktopUnavailable) && !errors.Is(err, errDesktopNotReady) && !errors.Is(err, ErrReplyWriterBusy) {
			return turn, err
		}
	}
	if endpoint.dialOwner != nil && reply.StartOnly && !reply.SteerOnly {
		var prepareOnce sync.Once
		var images []string
		var text string
		var prepareErr error
		prepareInput := func(ctx context.Context) ([]string, string, error) {
			prepareOnce.Do(func() { images, text, prepareErr = prepare(ctx) })
			return images, text, prepareErr
		}
		turn, err := replyToDesktopOwner(ctx, endpoint, root, allSessions, reply, prepareInput)
		if !errors.Is(err, ErrReplyWriterBusy) {
			return turn, err
		}
		if reply.Model != "" {
			if sendWindowsDesktopReply != nil && len(reply.Attachments) == 0 && ReplyWaitDetail(err) != protocol.ReplyWaitingCodexTurn {
				started, windowErr := replyThroughDesktopWindow(ctx, endpoint, root, allSessions, reply, prepareInput)
				if !errors.Is(windowErr, ErrReplyWriterBusy) {
					return started, windowErr
				}
				err = windowErr
			}
			if endpoint.appTools != nil && len(reply.Attachments) == 0 && ReplyWaitDetail(err) != protocol.ReplyWaitingCodexTurn {
				started, toolErr := replyToDesktopAppTools(ctx, endpoint, root, allSessions, reply, prepareInput)
				if toolErr != ErrReplyWriterBusy {
					return started, toolErr
				}
			}
			return turn, err
		}
		queued, queueErr := enqueueDesktopReply(ctx, endpoint, root, allSessions, reply, prepareInput)
		if queued || queueErr != nil {
			return "", queueErr
		}
		return "", err
	}
	return "", ErrReplyWriterBusy
}

func replyToDesktopThread(ctx context.Context, endpoint DesktopEndpoint, root string, allSessions bool, reply protocol.SessionReply, prepare func(context.Context) ([]string, string, error)) (string, error) {
	client, err := openDesktopClient(ctx, endpoint)
	if err != nil {
		return "", err
	}
	threadID := reply.ThreadID
	keepOpen := false
	defer func() {
		if !keepOpen {
			_ = client.connection.CloseNow()
		}
	}()
	var completedTurn string
	if endpoint.local != nil {
		client.onFrame = func(frame desktopFrame) {
			if id := frame.completedTurn(threadID); id != "" {
				completedTurn = id
			}
		}
	}
	var state struct{ Thread desktopThread }
	if err := client.request(ctx, "thread/read", map[string]any{"threadId": threadID, "includeTurns": false}, &state); err != nil {
		return "", errors.New("本机 Codex 无法读取这条会话")
	}
	if !allowedDesktopThread(state.Thread, threadID, root, allSessions) {
		return "", errors.New("会话已离开授权的工作目录")
	}
	if reply.SteerOnly && state.Thread.Status.Type != "active" {
		return "", ErrReplyTurnEnded
	}
	if state.Thread.Status.Type == "notLoaded" || (endpoint.local != nil && state.Thread.Status.Type == "idle") {
		if err := client.request(ctx, "thread/resume", map[string]any{"threadId": threadID, "excludeTurns": true}, &state); err != nil {
			var rejected *desktopRejected
			if errors.As(err, &rejected) && rejected.activeWriter() {
				return "", ErrReplyWriterBusy
			}
			return "", errors.New("本机 Codex 无法恢复这条会话")
		}
		if !allowedDesktopThread(state.Thread, threadID, root, allSessions) {
			return "", errors.New("恢复后的会话已离开授权的工作目录")
		}
	}
	if state.Thread.CanAcceptDirectInput != nil && !*state.Thread.CanAcceptDirectInput {
		return "", errors.New("原会话当前为只读，暂时无法继续回复")
	}
	images, text, err := prepare(ctx)
	if err != nil {
		return "", err
	}
	method := "turn/start"
	var turnID string
	params := desktopReplyInput(reply, text, images)
	switch state.Thread.Status.Type {
	case "idle":
		if err := client.setReplyModel(ctx, reply, images, params); err != nil {
			return "", err
		}
	case "active":
		if reply.StartOnly {
			return "", errors.New("本机已开始另一个回合，请等它结束后回复")
		}
		if reply.Model != "" {
			return "", errors.New("本机已有回合运行，结束后可以切换模型")
		}
		turnID, err = client.activeTurn(ctx, threadID)
		if err != nil {
			return "", err
		}
		if reply.ExpectedTurnID != "" && turnID != reply.ExpectedTurnID {
			return "", ErrReplyTurnEnded
		}
		method = "turn/steer"
		params["expectedTurnId"] = turnID
	default:
		return "", errors.New("本机 Codex 当前无法接收回复")
	}
	var outcome struct {
		Turn struct{ ID string }
	}
	if err := client.request(ctx, method, params, &outcome); err != nil {
		var rejected *desktopRejected
		if errors.As(err, &rejected) {
			return "", errors.New("本机 Codex 未接收这条回复，请检查当前回合")
		}
		return "", ErrUnconfirmedReply
	}
	if turnID == "" {
		turnID = outcome.Turn.ID
	}
	if endpoint.local != nil && turnID != "" && completedTurn != turnID {
		keepOpen = true
		endpoint.local.followTurn(client, threadID, turnID)
	}
	return turnID, nil
}

func desktopReplyInput(reply protocol.SessionReply, text string, images []string) map[string]any {
	var body []map[string]any
	if text != "" {
		body = input(text)
	}
	for _, path := range images {
		body = append(body, map[string]any{"type": "localImage", "path": path})
	}
	return map[string]any{"threadId": reply.ThreadID, "input": body, "clientUserMessageId": protocol.CodexReplyMessagePrefix + reply.ID}
}

func (client *desktopClient) setReplyModel(ctx context.Context, reply protocol.SessionReply, images []string, params map[string]any) error {
	if reply.Model == "" {
		return nil
	}
	models, err := client.models(ctx)
	if err != nil {
		return errors.New("本机 Codex 目前无法核对模型")
	}
	at := slices.IndexFunc(models, func(m protocol.CodexModel) bool { return m.ID == reply.Model })
	if at < 0 {
		return errors.New("本机 Codex 已无法使用所选模型")
	}
	if len(images) > 0 && !models[at].Images {
		return errors.New("所选模型暂不支持图片，请选择其他模型")
	}
	params["model"] = reply.Model
	if reply.ReasoningEffort != "" {
		if !slices.Contains(models[at].ReasoningEfforts, reply.ReasoningEffort) {
			return errors.New("所选模型暂不支持这个思考级别")
		}
		params["effort"] = reply.ReasoningEffort
	}
	return nil
}

func (client *desktopClient) activeTurn(ctx context.Context, threadID string) (string, error) {
	var turns struct{ Data []struct{ ID, Status string } }
	if err := client.request(ctx, "thread/turns/list", map[string]any{
		"threadId": threadID, "limit": 1, "itemsView": "notLoaded",
	}, &turns); err != nil {
		return "", errors.New("暂时无法读取正在运行的回合")
	}
	if len(turns.Data) == 0 || turns.Data[0].Status != "inProgress" || turns.Data[0].ID == "" {
		return "", errors.New("Codex 当前没有可操作的回合")
	}
	return turns.Data[0].ID, nil
}

// InterruptDesktopThread targets the exact turn the operator saw in the Hub.
func InterruptDesktopThread(ctx context.Context, endpoint DesktopEndpoint, root string, allSessions bool, threadID, expectedTurnID string) error {
	client, err := openDesktopClient(ctx, endpoint)
	if err != nil {
		return err
	}
	defer client.connection.CloseNow()
	var state struct{ Thread desktopThread }
	if err := client.request(ctx, "thread/read", map[string]any{"threadId": threadID, "includeTurns": false}, &state); err != nil {
		return errors.New("本机 Codex 无法读取这条会话")
	}
	if !allowedDesktopThread(state.Thread, threadID, root, allSessions) {
		return errors.New("会话已离开授权的工作目录")
	}
	if state.Thread.Status.Type != "active" {
		return errors.New("当前回合已结束")
	}
	turnID, err := client.activeTurn(ctx, threadID)
	if err != nil {
		return err
	}
	if turnID != expectedTurnID {
		return errors.New("当前回合已变化，请重新确认")
	}
	if err := client.request(ctx, "turn/interrupt", map[string]string{"threadId": threadID, "turnId": turnID}, nil); err != nil {
		return errors.New("停止状态待确认，请查看当前回合")
	}
	return nil
}

var ErrUnconfirmedDeletion = errors.New("Codex 删除结果待确认，请查看执行电脑上的原会话")

// DeleteDesktopThread uses the native thread store, including archived rollouts.
func DeleteDesktopThread(ctx context.Context, endpoint DesktopEndpoint, root string, allSessions bool, threadID string) error {
	client, err := connectDesktopClient(ctx, endpoint, true)
	if err != nil {
		return err
	}
	defer client.connection.CloseNow()
	return client.deleteThread(ctx, root, allSessions, threadID)
}

// DeleteClosedCLIThread opens the native store over stdio after the Worker verifies that Codex is closed.
func DeleteClosedCLIThread(ctx context.Context, configured, home, root string, allSessions bool, threadID string) error {
	binary, err := BinaryPath(configured)
	if err != nil {
		return errors.New("本机缺少可用的 Codex CLI")
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	process := exec.CommandContext(run, binary, "app-server", "--listen", "stdio://")
	process.Env = append(process.Environ(), "CODEX_HOME="+home)
	output, err := process.StdoutPipe()
	if err != nil {
		return errors.New("无法连接本机 Codex CLI")
	}
	input, err := process.StdinPipe()
	if err != nil {
		return errors.New("无法连接本机 Codex CLI")
	}
	if err := process.Start(); err != nil {
		return errors.New("无法启动本机 Codex CLI 的会话服务")
	}
	defer func() {
		_ = input.Close()
		stop()
		_ = process.Wait()
	}()
	decoder, encoder := json.NewDecoder(output), json.NewEncoder(input)
	client := desktopClient{
		read:  func(_ context.Context, value any) error { return decoder.Decode(value) },
		write: func(_ context.Context, value any) error { return encoder.Encode(value) },
	}
	if err := client.initialize(ctx, true); err != nil {
		return errors.New("本机 Codex CLI 的会话服务暂未就绪")
	}
	return client.deleteThread(ctx, root, allSessions, threadID)
}

func (client *desktopClient) deleteThread(ctx context.Context, root string, allSessions bool, threadID string) error {
	var state struct{ Thread desktopThread }
	params := map[string]any{"threadId": threadID}
	if err := client.request(ctx, "thread/read", params, &state); err != nil {
		return errors.New("本机 Codex 无法读取这条会话")
	}
	if !allowedDesktopThread(state.Thread, threadID, root, allSessions) {
		return errors.New("会话已离开本机共享范围")
	}
	if state.Thread.Status.Type != "idle" && state.Thread.Status.Type != "notLoaded" {
		return errors.New("请先结束本机 Codex 会话的当前回合")
	}
	var result map[string]json.RawMessage
	err := client.request(ctx, "thread/delete", params, &result)
	var rejected *desktopRejected
	switch {
	case err == nil && result != nil:
		return nil
	case errors.As(err, &rejected) && rejected.code == -32601:
		return errors.New("本机 Codex 版本未提供删除接口，请更新 Codex")
	case errors.As(err, &rejected) && rejected.code == -32602:
		return errors.New("本机 Codex 拒绝了删除，请检查会话当前状态")
	default:
		return ErrUnconfirmedDeletion
	}
}
