package codex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"agenttether/internal/protocol"
	"github.com/coder/websocket/wsjson"
)

type DesktopCommandApproval struct {
	ID, Text   string
	CanApprove bool
}

type desktopFrame struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

func DesktopCommandRequest(ctx context.Context, endpoint DesktopEndpoint, threadID, expectedID, decision string) (DesktopCommandApproval, error) {
	client, err := connectDesktopClient(ctx, endpoint, true)
	if err != nil {
		return DesktopCommandApproval{}, err
	}
	defer client.connection.CloseNow()
	var state struct{ Thread desktopThread }
	if err := client.request(ctx, "thread/read", map[string]any{"threadId": threadID, "includeTurns": false}, &state); err != nil {
		return DesktopCommandApproval{}, err
	}
	if state.Thread.ID != threadID || !filepath.IsAbs(state.Thread.CWD) || state.Thread.Status.Type != "active" ||
		!slices.Contains(state.Thread.Status.ActiveFlags, "waitingOnApproval") {
		return DesktopCommandApproval{}, errors.New("原会话已没有这条待审批请求")
	}
	var frames []desktopFrame
	client.onFrame = func(frame desktopFrame) {
		if len(frames) < 32 && frame.Method == "item/commandExecution/requestApproval" {
			frames = append(frames, frame)
		}
	}
	if err := client.request(ctx, "thread/resume", map[string]any{"threadId": threadID, "excludeTurns": true}, nil); err != nil {
		return DesktopCommandApproval{}, err
	}
	for {
		var frame desktopFrame
		if len(frames) > 0 {
			frame, frames = frames[0], frames[1:]
		} else if err := wsjson.Read(ctx, client.connection, &frame); err != nil {
			return DesktopCommandApproval{}, err
		}
		if frame.Method != "item/commandExecution/requestApproval" || len(frame.ID) == 0 {
			continue
		}
		var p struct {
			ThreadID, TurnID, ItemID, Kind, Command, Cwd, Reason string
			NetworkApprovalContext, AdditionalPermissions        json.RawMessage
			AvailableDecisions                                   []json.RawMessage
		}
		if json.Unmarshal(frame.Params, &p) != nil || p.ThreadID != threadID || p.TurnID == "" || p.ItemID == "" {
			continue
		}
		var params bytes.Buffer
		if json.Compact(&params, frame.Params) != nil {
			continue
		}
		digest := sha256.Sum256([]byte(frame.Method + "\x00" + string(frame.ID) + "\x00" + params.String()))
		approval := DesktopCommandApproval{ID: "approval-" + protocol.Encode(digest[:])}
		if expectedID != "" && approval.ID != expectedID {
			continue
		}
		cwd, cwdErr := filepath.EvalSymlinks(p.Cwd)
		threadRoot, rootErr := filepath.EvalSymlinks(state.Thread.CWD)
		detail := strings.TrimSpace(p.Command + "\n" + p.Cwd + "\n" + p.Reason)
		safeDetail := len(detail) <= protocol.MaxOutput && strings.IndexFunc(detail, func(r rune) bool {
			return (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r)
		}) < 0
		acceptAllowed, declineAllowed := p.AvailableDecisions == nil, p.AvailableDecisions == nil
		for _, raw := range p.AvailableDecisions {
			acceptAllowed = acceptAllowed || string(raw) == `"accept"`
			declineAllowed = declineAllowed || string(raw) == `"decline"`
		}
		if !safeDetail || p.Command == "" || !declineAllowed {
			return DesktopCommandApproval{}, errors.New("原请求未提供可核对的命令或拒绝选项")
		}
		approval.Text = detail
		approval.CanApprove = acceptAllowed && cwdErr == nil && rootErr == nil && filepath.IsAbs(p.Cwd) &&
			withinRoot(threadRoot, cwd) && (p.Kind == "" || p.Kind == "command") &&
			(len(p.NetworkApprovalContext) == 0 || string(p.NetworkApprovalContext) == "null") &&
			(len(p.AdditionalPermissions) == 0 || string(p.AdditionalPermissions) == "null")
		if decision == "" {
			return approval, nil
		}
		if decision != "decline" && (decision != "accept" || !approval.CanApprove) {
			return DesktopCommandApproval{}, errors.New("原请求当前无法远程批准")
		}
		if err := wsjson.Write(ctx, client.connection, map[string]any{"id": frame.ID, "result": map[string]string{"decision": decision}}); err != nil {
			return DesktopCommandApproval{}, err
		}
		for {
			var notice desktopFrame
			if err := wsjson.Read(ctx, client.connection, &notice); err != nil {
				return DesktopCommandApproval{}, err
			}
			if notice.Method != "serverRequest/resolved" {
				continue
			}
			var resolved struct {
				ThreadID  string
				RequestID json.RawMessage
			}
			if json.Unmarshal(notice.Params, &resolved) == nil && resolved.ThreadID == threadID && bytes.Equal(resolved.RequestID, frame.ID) {
				return approval, nil
			}
		}
	}
}
