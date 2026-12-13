package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
)

func TestOnlineHubJoinAndSync(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	dir := t.TempDir()
	const identity = "https://standby-private.example.test"
	const standbyWeb = "https://standby.example.test"
	const standbyWorker = "https://standby.example.test:8443"
	const standbyLAN = "https://192.168.1.20:8443"
	web := httptest.NewUnstartedServer(nil)
	t.Cleanup(web.Close)
	primaryURL := "https://" + web.Listener.Addr().String()
	const adminOrigin = "https://primary-private.example.test"

	makeHub := func(name, origin string) (*hub.Server, string) {
		t.Helper()
		token := protocol.Token()
		server, err := hub.New(filepath.Join(dir, name+".db"), origin, token)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { server.Close() })
		return server, token
	}
	primary, adminToken := makeHub("primary", adminOrigin)
	standby, standbyToken := makeHub("standby", identity)
	secret := protocol.Token()
	options := hub.ClusterOptions{Node: protocol.HomeHub, Key: secret, WorkerIdentity: identity,
		HomeWorker: primaryURL, HomeWeb: primaryURL, OfficeWorker: standbyWorker, OfficeWeb: standbyWeb, OfficeLAN: standbyLAN}
	if err := primary.ConfigureCluster(ctx, options); err != nil {
		t.Fatal(err)
	}
	if err := primary.ConfigureWorkerNetwork(protocol.WorkerEndpoints{Tunnel: primaryURL}, nil); err != nil {
		t.Fatal(err)
	}
	assets := t.TempDir()
	if err := os.WriteFile(filepath.Join(assets, "index.html"), []byte("<html>Hub</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := primary.ServeWeb(assets); err != nil {
		t.Fatal(err)
	}
	handler, err := primary.EnableMobileWeb(primaryURL)
	if err != nil {
		t.Fatal(err)
	}
	web.Config.Handler = handler
	web.StartTLS()

	api := func(handler http.Handler, method, path, admin string, cookie *http.Cookie, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, admin+path, strings.NewReader(body)).WithContext(ctx)
		if method != "GET" {
			req.Header.Set("Origin", admin)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	adminSession := func(handler http.Handler, origin, token string) *http.Cookie {
		resp := api(handler, "POST", "/v1/app/login", origin, nil, `{"token":"`+token+`"}`)
		if resp.Code != http.StatusCreated || len(resp.Result().Cookies()) != 1 {
			t.Fatalf("admin login at %s: HTTP %d", origin, resp.Code)
		}
		return resp.Result().Cookies()[0]
	}
	primaryAdmin := adminSession(primary.Handler(), adminOrigin, adminToken)
	standbyAdmin := adminSession(standby.Handler(), identity, standbyToken)
	const path = "/v1/app/hub-pair/enrollment"
	single := api(standby.Handler(), "POST", path, identity, standbyAdmin, `{"action":"open"}`)
	if single.Code != http.StatusNotFound {
		t.Fatalf("single Hub exposed pairing: HTTP %d", single.Code)
	}
	public := api(handler, "GET", path, primaryURL, primaryAdmin, "")
	if public.Code != http.StatusNotFound {
		t.Fatalf("public entry exposed admin route: HTTP %d", public.Code)
	}
	request := protocol.HubJoinRequest{HubJoinNode: protocol.HubJoinNode{
		Name: "Mac mini fixture", Identity: identity, Web: standbyWeb, Worker: standbyWorker, LAN: standbyLAN}}
	closed, err := joinPost(ctx, web.Client(), primaryURL+protocol.HubJoinRequestRoute, request, nil)
	if closed != http.StatusGone || err == nil {
		t.Fatalf("closed window was accessible: HTTP %d", closed)
	}
	anon := api(primary.Handler(), "POST", path, adminOrigin, nil, `{"action":"open"}`)
	if anon.Code != http.StatusUnauthorized {
		t.Fatalf("opened pairing without admin: HTTP %d", anon.Code)
	}
	open := api(primary.Handler(), "POST", path, adminOrigin, primaryAdmin, `{"action":"open"}`)
	if open.Code != http.StatusOK {
		t.Fatalf("open pairing: %d", open.Code)
	}
	wrong := request
	wrong.Web = "https://different-standby.example.test"
	wrong.PublicKey = protocol.Token()
	if code, _ := joinPost(ctx, web.Client(), primaryURL+protocol.HubJoinRequestRoute, wrong, nil); code != http.StatusBadRequest {
		t.Fatalf("different standby was accepted: HTTP %d", code)
	}

	type result struct {
		grant protocol.HubJoinGrant
		err   error
	}
	finish := make(chan result, 1)
	go func() {
		grant, err := joinPrimary(ctx, web.Client(), primaryURL, request, io.Discard)
		finish <- result{grant, err}
	}()
	type pending struct{ ID, Code string }
	var item pending
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(15 * time.Millisecond) {
		resp := api(primary.Handler(), "GET", path, adminOrigin, primaryAdmin, "")
		var state struct{ Pending []pending }
		if err := json.Unmarshal(resp.Body.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		if len(state.Pending) == 1 {
			item = state.Pending[0]
			break
		}
	}
	if len(item.Code) != 6 {
		t.Fatal("standby request did not appear")
	}
	approval := func(code string) int {
		payload, _ := json.Marshal(map[string]string{"action": "approve", "id": item.ID, "code": code})
		return api(primary.Handler(), "POST", path, adminOrigin, primaryAdmin, string(payload)).Code
	}
	if approval(item.Code+"0") != http.StatusBadRequest {
		t.Fatal("wrong code authorized a standby")
	}
	noProof := protocol.HubJoinClaim{ID: item.ID, Proof: item.Code}
	if status, _ := joinPost(ctx, web.Client(), primaryURL+protocol.HubJoinClaimRoute, noProof, nil); status != http.StatusUnauthorized {
		t.Fatal("short code was usable as a machine credential")
	}
	select {
	case <-finish:
		t.Fatal("standby obtained settings before approval")
	default:
	}
	if approval(item.Code) != http.StatusOK {
		t.Fatal("matching code did not authorize the standby")
	}
	if status, _ := joinPost(ctx, web.Client(), primaryURL+protocol.HubJoinClaimRoute, noProof, nil); status != http.StatusUnauthorized {
		t.Fatal("an unbound caller obtained the grant")
	}
	var grant protocol.HubJoinGrant
	select {
	case r := <-finish:
		if r.err != nil {
			t.Fatal(r.err)
		}
		grant = r.grant
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if grant.Key != secret {
		t.Fatal("existing pair key was not preserved")
	}

	options.Node, options.Key = protocol.OfficeHub, grant.Key
	options.PeerCA = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: web.Certificate().Raw})
	if err := standby.ConfigureCluster(ctx, options); err != nil {
		t.Fatal(err)
	}
	go standby.RunCluster(ctx)
	waitFor := func(check func() bool) {
		t.Helper()
		for ctx.Err() == nil {
			if check() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("synchronization did not converge")
	}
	waitFor(func() bool {
		res := api(standby.Handler(), "GET", "/v1/app/spaces", identity, standbyAdmin, "")
		return readJoinProfile(ctx, web.Client(), primaryURL).LastSyncAt > 0 &&
			bytes.Contains(res.Body.Bytes(), []byte(`"editable":true`))
	})
	create := api(standby.Handler(), "POST", "/v1/app/spaces", identity, standbyAdmin, `{"id":"space-join-fixture","name":"Join fixture from standby"}`)
	if create.Code != http.StatusCreated {
		t.Fatalf("existing standby login could not create a space: HTTP %d %s", create.Code, create.Body.String())
	}
	var space struct{ ID string }
	if err := json.Unmarshal(create.Body.Bytes(), &space); err != nil || space.ID == "" {
		t.Fatalf("created space had no ID: %v", err)
	}
	spaces := "/v1/app/spaces"
	waitFor(func() bool {
		return bytes.Contains(api(primary.Handler(), "GET", spaces, adminOrigin, primaryAdmin, "").Body.Bytes(), []byte(space.ID))
	})
	change := api(primary.Handler(), "PATCH", spaces+"/"+url.PathEscape(space.ID), adminOrigin, primaryAdmin, `{"name":"Join fixture renamed by primary"}`)
	if change.Code != http.StatusNoContent && change.Code != http.StatusOK {
		t.Fatalf("primary could not rename replicated space: HTTP %d %s", change.Code, change.Body.String())
	}
	waitFor(func() bool {
		return bytes.Contains(api(standby.Handler(), "GET", spaces, identity, standbyAdmin, "").Body.Bytes(), []byte("Join fixture renamed by primary"))
	})
	if api(primary.Handler(), "POST", path, adminOrigin, primaryAdmin, `{"action":"open"}`).Code != http.StatusConflict {
		t.Fatal("the primary reopened enrollment with a connected standby")
	}
}
