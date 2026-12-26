package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This optional exercise uses the same, locally installed Codex for both
// profiles. No model call, project, Hub, login URL or prompt is involved.
func TestNativeLocalLogin(t *testing.T) {
	home := os.Getenv("AGENTTETHER_TEST_CODEX_LOGIN_HOME")
	if home == "" {
		t.Skip("set AGENTTETHER_TEST_CODEX_LOGIN_HOME for the native login handshake")
	}
	binary, err := BinaryPath(os.Getenv("AGENTTETHER_TEST_CODEX_BINARY"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	access, err := (&LocalLogin{Home: home, Authorize: func(context.Context) error { return nil }}).access(ctx, binary, false, "")
	if err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	taskHome := filepath.Join(empty, ".codex")
	if err := os.Mkdir(taskHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", empty)
	t.Setenv("USERPROFILE", empty)
	t.Setenv("OPENAI_API_KEY", "")
	err = withLocalCLI(ctx, binary, taskHome, func(call cliCall) error {
		var before, after struct {
			Account          *struct{ Type string }
			WorkspaceRouting *struct{ ChatGPTAccountID string }
		}
		if e := call("account/read", map[string]bool{"refreshToken": false}, &before); e != nil {
			return e
		}
		if before.Account != nil {
			t.Fatal("expected task profile to start signed out")
		}
		var result struct{ Type string }
		if e := call("account/login/start", map[string]string{"type": "chatgptAuthTokens", "accessToken": access.Token, "chatgptAccountId": access.Account, "chatgptPlanType": access.Plan}, &result); e != nil {
			return e
		}
		if result.Type != "chatgptAuthTokens" {
			t.Fatal("wrong session mode")
		}
		if e := call("account/read", map[string]bool{"refreshToken": false}, &after); e != nil {
			return e
		}
		if after.Account == nil || after.Account.Type != "chatgpt" || after.WorkspaceRouting == nil || after.WorkspaceRouting.ChatGPTAccountID != access.Account {
			t.Fatal("expected the same account in isolated profile")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := filepath.WalkDir(empty, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if d.Name() == "auth.json" || bytes.Contains(b, []byte(access.Token)) {
			t.Error("task profile persisted login data")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	t.Log("Verified in-memory ChatGPT login with an independent task profile")
}

func TestLocalLoginBoundToMemberTurn(t *testing.T) {
	const initial = "active"
	login := &LocalLogin{}
	for _, tc := range []struct {
		name, account, user, previous, after string
		want                                 error
	}{
		{"initial", initial, "one", "", initial, nil},
		{"nested", initial, "one", "", initial, nil},
		{"renew", initial, "one", initial, initial, nil},
		{"different user", initial, "two", initial, initial, errLoginChanged},
		{"different workspace", "other", "one", "", "other", errLoginChanged},
		{"wrong prior account", initial, "one", "other", initial, errLoginChanged},
		{"changed on refresh", initial, "one", initial, "other", errLoginChanged},
		{"signed out", "", "one", "", "", errSignIn},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refresh := tc.previous != ""
			fetched := false
			call := func(method string, params, result any) error {
				var value any
				switch method {
				case "account/read":
					if tc.account == "" {
						return nil
					}
					id := tc.account
					if fetched {
						id = tc.after
					}
					value = map[string]any{"account": map[string]any{"type": "chatgpt", "planType": "plus"}, "workspaceRouting": map[string]string{"chatgptAccountId": id}, "userId": tc.user}
				case "getAuthStatus":
					opts := params.(map[string]bool)
					if fetched || !opts["includeToken"] || opts["refreshToken"] != refresh {
						t.Fatal("wrong credential request")
					}
					fetched = true
					value = map[string]string{"authMethod": "chatgpt", "authToken": "synthetic-access"}
				default:
					t.Fatal("unexpected local CLI method", method)
				}
				b, _ := json.Marshal(value)
				return json.Unmarshal(b, result)
			}
			got, err := login.readAccess(call, refresh, tc.previous)
			if !errors.Is(err, tc.want) || err != nil && got.Token != "" || err == nil && (got.Account != initial || got.Token != "synthetic-access") {
				t.Fatal("workspace binding mismatch", err)
			}
			if err != nil && tc.after == tc.account && fetched {
				t.Fatal("queried credentials despite mismatched identity")
			}
		})
	}
}

func TestLocalLoginRejectsRevocationAndEcho(t *testing.T) {
	calls := 0
	login := &LocalLogin{Home: t.TempDir(), Authorize: func(context.Context) error {
		calls++
		return errors.New("revoked")
	}}
	s := session{login: &sessionLogin{ctx: t.Context(), source: login}, write: func(any) error { t.Fatal("unexpected write"); return nil }}
	if kind, why, _ := s.startLogin(); kind != "failed" || why != errLoginPermission.Error() || calls != 1 {
		t.Fatal(kind, why, calls)
	}
	s.login.sensitive = [][]byte{[]byte("synthetic-access")}
	params := json.RawMessage(`{"reason":"unauthorized","previousAccountId":"active"}`)
	if err := s.refreshLogin(rpcMessage{ID: json.RawMessage("7"), Params: params}); !errors.Is(err, errLoginPermission) || calls != 2 {
		t.Fatal("refresh must reauthorize")
	}
	m := rpcMessage{Method: "item/agentMessage/delta", Params: json.RawMessage(`{"delta":"synthetic-access"}`)}
	if status, detail, err := s.handle(m); status != "failed" || strings.Contains(detail, "synthetic-access") || err != nil {
		t.Fatal("echoed credentials reached event handling")
	}
}
