package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"time"
)

// LocalLogin belongs to a single authorized member turn, including nested
// Bots. Only Codex manages the computer's persisted login and refresh token.
// Do not put this object on a Dispatch, an event, or a task's command line.
type LocalLogin struct {
	Home          string
	Authorize     func(context.Context) error
	mu            sync.Mutex
	account, user string
}

type chatGPTAccess struct {
	Token   string `json:"accessToken"`
	Account string `json:"chatgptAccountId"`
	Plan    string `json:"chatgptPlanType,omitempty"`
}

var (
	errSignIn           = errors.New("请先在这台电脑上登录 Codex，再重新派活")
	errLoginPermission  = errors.New("无法确认复用本机 Codex 的权限，请检查成员和电脑授权")
	errLoginChanged     = errors.New("本机 Codex 登录账号或工作区已切换，请重新派活")
	errLoginUnsupported = errors.New("当前 Codex 无法复用本机登录，请在电脑上检查 Codex 版本和登录状态")
)

// The installed CLI supplies just the active workspace's access token over
// stdio. Its auth file, refresh token, settings and history stay in place.
func (l *LocalLogin) access(parent context.Context, binary string, refresh bool, previous string) (chatGPTAccess, error) {
	ctx, cancel := context.WithTimeout(parent, 9*time.Second)
	defer cancel()
	var access chatGPTAccess
	if l.Authorize == nil || !filepath.IsAbs(l.Home) || l.Authorize(ctx) != nil {
		return access, errLoginPermission
	}
	err := withLocalCLI(ctx, binary, l.Home, func(call cliCall) error {
		var err error
		access, err = l.readAccess(call, refresh, previous)
		return err
	})
	if err != nil {
		return chatGPTAccess{}, err
	}
	if ctx.Err() != nil {
		return chatGPTAccess{}, errLoginPermission
	}
	return access, nil
}

type loginAccount struct {
	Account          *struct{ Type, PlanType string }
	UserID           string
	WorkspaceRouting *struct{ ChatGPTAccountID string }
}

func (l *LocalLogin) readAccess(call cliCall, refresh bool, previous string) (chatGPTAccess, error) {
	var owner loginAccount
	if err := call("account/read", map[string]bool{"refreshToken": false}, &owner); err != nil {
		return chatGPTAccess{}, err
	}
	if owner.Account == nil || owner.Account.Type != "chatgpt" {
		return chatGPTAccess{}, errSignIn
	}
	if owner.WorkspaceRouting == nil || owner.WorkspaceRouting.ChatGPTAccountID == "" {
		return chatGPTAccess{}, errLoginUnsupported
	}
	account := owner.WorkspaceRouting.ChatGPTAccountID
	l.mu.Lock()
	defer l.mu.Unlock()
	if previous != "" && account != previous || l.account != "" && (account != l.account || owner.UserID != l.user) {
		return chatGPTAccess{}, errLoginChanged
	}
	var status struct{ AuthMethod, AuthToken string }
	if err := call("getAuthStatus", map[string]bool{"includeToken": true, "refreshToken": refresh}, &status); err != nil {
		return chatGPTAccess{}, err
	}
	if status.AuthMethod != "chatgpt" || status.AuthToken == "" {
		return chatGPTAccess{}, errSignIn
	}
	// A refresh can also observe a concurrent account switch. Never send a
	// new account's credentials to an existing thread or its children.
	var current loginAccount
	if err := call("account/read", map[string]bool{"refreshToken": false}, &current); err != nil {
		return chatGPTAccess{}, err
	}
	if current.Account == nil || current.Account.Type != "chatgpt" || current.UserID != owner.UserID ||
		current.WorkspaceRouting == nil || current.WorkspaceRouting.ChatGPTAccountID != account {
		return chatGPTAccess{}, errLoginChanged
	}
	l.account, l.user = account, owner.UserID
	return chatGPTAccess{Token: status.AuthToken, Account: account, Plan: current.Account.PlanType}, nil
}

// Per process, never shared between the computer's login and a task's Codex.
// The transport is a private stdin pipe. Reject even a faulty CLI echoing
// login material back into task events, assistant output, or error details.
type sessionLogin struct {
	source    *LocalLogin
	ctx       context.Context
	binary    string
	sensitive [][]byte
}

func (l *sessionLogin) exposed(m rpcMessage) bool {
	for _, v := range l.sensitive {
		if bytes.Contains(m.Params, v) || bytes.Contains(m.Result, v) || bytes.Contains(m.Error, v) {
			return true
		}
	}
	return false
}

func (s *session) startLogin() (string, string, error) {
	l := s.login
	access, err := l.source.access(l.ctx, l.binary, false, "")
	if err != nil {
		return "failed", err.Error(), nil
	}
	l.sensitive = append(l.sensitive, []byte(access.Token))
	return "", "", s.call("account/login/start", struct {
		Type string `json:"type"`
		chatGPTAccess
	}{"chatgptAuthTokens", access}, "")
}

func (s *session) refreshLogin(m rpcMessage) error {
	var p struct{ Reason, PreviousAccountID string }
	l := s.login
	if l == nil || len(l.sensitive) == 0 || !s.stopAt.IsZero() || json.Unmarshal(m.Params, &p) != nil || p.Reason != "unauthorized" {
		return errLoginPermission
	}
	access, err := l.source.access(l.ctx, l.binary, true, p.PreviousAccountID)
	if err != nil {
		return err
	}
	l.sensitive = append(l.sensitive, []byte(access.Token))
	return s.write(map[string]any{"id": m.ID, "result": access})
}
