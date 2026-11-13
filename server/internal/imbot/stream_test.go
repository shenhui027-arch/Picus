package imbot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/auth"
)

func feishuAt(address string) *feishu {
	return &feishu{client: &http.Client{Timeout: 5 * time.Second}, cfg: config{Platform: Feishu, Mode: modeStream, AppID: "cli_test",
		settings: settings{BaseURL: address}, credentials: credentials{AppSecret: "test-app-secret"}}}
}

// The request that opens the long connection carries the application secret in its body, so a
// 307 must not take it to another host.
func TestFeishuStreamDoesNotFollowARedirectToAnotherHost(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := feishuAt(origin.URL).run(ctx, nil, nil); err == nil {
		t.Fatal("a redirected connection came up")
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("the other host received %d requests", n)
	}
}

// The SDK reads the answer to that request to its end; an endless one is cut off and reported.
func TestFeishuStreamRefusesAnOversizedBootstrapAnswer(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/ws/endpoint") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"URL":"` + strings.Repeat("a", 2*connBodyLimit) + `"}}`))
	}))
	defer origin.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err := feishuAt(origin.URL).run(ctx, nil, nil)
	if code, _ := reasonOf(err); err == nil || code != reasonProtocol {
		t.Fatalf("an oversized answer ended with %v", err)
	}
}

// The long connection's frames have no size limit we can set, so it only goes to the official
// platform: a private deployment is told to use the callback, when saved and when loaded.
func TestFeishuStreamIsRefusedForACustomAddress(t *testing.T) {
	bot := New(nil, nil, Deps{}, nil)
	request := httptest.NewRequest(http.MethodPut, "/api/v1/imbot/platforms/feishu", strings.NewReader(
		`{"enabled":true,"mode":"stream","app_id":"cli_test","app_secret":"test-app-secret","base_url":"https://feishu.corp.example"}`))
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("platform", Feishu)
	recorder := httptest.NewRecorder()
	bot.updatePlatform(recorder, request, auth.User{Username: "admin", Role: "admin"})
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "imbot.stream_official_only") {
		t.Fatalf("saving it answered %d %s", recorder.Code, recorder.Body.String())
	}
	bot.apply(config{Platform: Feishu, Enabled: true, Mode: modeStream, AppID: "cli_test",
		settings: settings{BaseURL: "https://feishu.corp.example"}, credentials: credentials{AppSecret: "test-app-secret"}})
	if s := bot.statuses[Feishu]; s.State != "error" || s.Code != reasonStreamOfficialOnly || bot.running[Feishu] != nil {
		t.Fatalf("a stored one runs: %+v", s)
	}
	if !streamAllowed(config{Platform: Feishu, Mode: modeStream, settings: settings{BaseURL: "https://open.larksuite.com"}}, false) {
		t.Fatal("the official Lark address was refused")
	}
}
