package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/session"
)

func TestMonLoaderBlacklistIntegration(t *testing.T) {
	srv := newTestServer(t)
	const endpoint = "/internal/monloader/blacklist"
	const peerToken = "synthetic-paired-token"
	mustCode(t, do(srv, "GET", endpoint+"?tag=unchanged"), http.StatusConflict)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+peerToken {
			t.Error("paired token was not sent to MonLoader")
		}
		if r.URL.Path != "/api/v1/blacklist" {
			t.Errorf("peer path = %s", r.URL.Path)
		}
		if r.Method == http.MethodGet {
			switch r.URL.Query().Get("tag") {
			case "old":
				w.WriteHeader(http.StatusNotFound)
			case "denied":
				w.WriteHeader(http.StatusForbidden)
			case "original_alias":
				contract.WriteJSON(w, 200, contract.BlacklistOptions{
					Sites: []contract.BlacklistSite{{ID: "gelbooru", Name: "Gelbooru"}},
				})
			case "unknown":
				w.WriteHeader(http.StatusBadRequest)
			default:
				t.Errorf("unexpected tag spelling: %q", r.URL.Query().Get("tag"))
				w.WriteHeader(http.StatusBadRequest)
			}
			return
		}
		var request contract.BlacklistAddRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Tag != "original_alias" ||
			request.Global || len(request.Sites) != 1 || request.Sites[0] != "gelbooru" {
			t.Errorf("peer got %+v (%v)", request, err)
		}
		contract.WriteJSON(w, 200, contract.BlacklistAddResult{Added: []string{"gelbooru"}, Present: []string{}})
	}))

	pairPeer(srv, "monloader")
	srv.cfg.Monloader.APIURL = stub.URL
	srv.cfg.Monloader.APIToken = peerToken
	tag := mustTag(t, srv.active().TagSvc, "original_alias", srv.active().GeneralCategoryID)
	page := do(srv, "GET", fmt.Sprintf("/tags/%d", tag.ID))
	mustCode(t, page, http.StatusOK)
	for _, value := range []string{`data-blacklist-tag="original_alias"`, "Add to MonLoader blacklist"} {
		if !strings.Contains(page.Body.String(), value) {
			t.Errorf("tag page lacks %q", value)
		}
	}
	if strings.Contains(page.Body.String(), peerToken) {
		t.Fatal("peer token exposed in tag page")
	}

	for tag, status := range map[string]int{"original_alias": 200, "old": 501, "denied": 403, "unknown": 400} {
		w := do(srv, "GET", endpoint+"?tag="+tag)
		mustCode(t, w, status)
		if strings.Contains(w.Body.String(), peerToken) {
			t.Fatal("peer token exposed in proxy response")
		}
	}
	post := func(csrf string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", endpoint, strings.NewReader(`{"tag":"original_alias","sites":["gelbooru"]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		return w
	}
	mustCode(t, post(""), http.StatusForbidden)
	mustCode(t, post(srv.sessions.CSRFToken(session.Anon)), http.StatusOK)
	after, err := srv.active().TagSvc.GetTag(tag.ID)
	if err != nil || after.Name != tag.Name || after.CategoryID != tag.CategoryID {
		t.Fatalf("local tag changed: %+v %v", after, err)
	}
	stub.Close()
	mustCode(t, do(srv, "GET", endpoint+"?tag=original_alias"), http.StatusBadGateway)
}
