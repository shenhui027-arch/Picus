// Command fakeim is a local stand-in for the Feishu, DingTalk and WeCom servers.
// It is NOT a real IM platform: it implements just enough of each protocol (as specified for Picus's imbot
// connectors) to exercise them end to end without any real account, and records everything the bot sends.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

type config struct {
	Listen, PicusURL, PublicURL string

	FeishuAppID, FeishuSecret, FeishuVerify, FeishuKey string
	DingKey, DingSecret, DingRobot                     string
	WecomCorp, WecomAgent, WecomSecret                 string
	WecomToken, WecomAESKey                            string

	FeishuPing, DingPing int
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envInt(k string, d int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil && n > 0 {
		return n
	}
	return d
}

func loadConfig() config {
	var c config
	str := func(p *string, name, env, def, usage string) {
		flag.StringVar(p, name, envOr(env, def), usage+" (env "+env+")")
	}
	str(&c.Listen, "listen", "FAKEIM_LISTEN", ":8090", "listen address")
	str(&c.PicusURL, "picus", "FAKEIM_PICUS_URL", "http://picus:8080", "Picus base URL, used for HTTP callbacks")
	str(&c.PublicURL, "public", "FAKEIM_PUBLIC_URL", "http://fakeim:8090", "address this server calls itself, used in returned websocket URLs")
	// All of the following are fake values for local simulation only.
	str(&c.FeishuAppID, "feishu-app-id", "FAKEIM_FEISHU_APP_ID", "cli_fakeim0001", "Feishu app id")
	str(&c.FeishuSecret, "feishu-app-secret", "FAKEIM_FEISHU_APP_SECRET", "fake-feishu-secret", "Feishu app secret")
	str(&c.FeishuVerify, "feishu-verify-token", "FAKEIM_FEISHU_VERIFY_TOKEN", "fake-feishu-verify-token", "Feishu verification token")
	str(&c.FeishuKey, "feishu-encrypt-key", "FAKEIM_FEISHU_ENCRYPT_KEY", "fake-feishu-encrypt-key", "Feishu encrypt key")
	str(&c.DingKey, "dingtalk-app-key", "FAKEIM_DINGTALK_APP_KEY", "dingfakeim0001", "DingTalk app key (client id)")
	str(&c.DingSecret, "dingtalk-app-secret", "FAKEIM_DINGTALK_APP_SECRET", "fake-dingtalk-secret", "DingTalk app secret")
	str(&c.DingRobot, "dingtalk-robot-code", "FAKEIM_DINGTALK_ROBOT_CODE", "dingfakeim0001", "DingTalk robot code")
	str(&c.WecomCorp, "wecom-corp-id", "FAKEIM_WECOM_CORP_ID", "wwfakeim0000001", "WeCom corp id")
	str(&c.WecomAgent, "wecom-agent-id", "FAKEIM_WECOM_AGENT_ID", "1000002", "WeCom agent id")
	str(&c.WecomSecret, "wecom-secret", "FAKEIM_WECOM_SECRET", "fake-wecom-secret", "WeCom app secret")
	str(&c.WecomToken, "wecom-token", "FAKEIM_WECOM_TOKEN", "FakeWecomToken", "WeCom callback token")
	str(&c.WecomAESKey, "wecom-aes-key", "FAKEIM_WECOM_AES_KEY", "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFA", "WeCom EncodingAESKey (43 chars)")
	flag.IntVar(&c.FeishuPing, "feishu-ping", envInt("FAKEIM_FEISHU_PING", 30), "Feishu websocket PingInterval handed to the client, seconds")
	flag.IntVar(&c.DingPing, "dingtalk-ping", envInt("FAKEIM_DINGTALK_PING", 30), "seconds between DingTalk SYSTEM pings")
	flag.Parse()
	c.PicusURL = strings.TrimRight(c.PicusURL, "/")
	c.PublicURL = strings.TrimRight(c.PublicURL, "/")
	return c
}

type server struct {
	cfg    config
	st     *store
	tok    tokens
	fw     feishuWS
	dw     dingWS
	client *http.Client
}

func main() {
	s := &server{cfg: loadConfig(), st: newStore(), client: &http.Client{Timeout: 15 * time.Second}}
	s.fw.devices = map[string]bool{}
	s.dw.tickets = map[string]time.Time{}
	mux := http.NewServeMux()
	s.simRoutes(mux)
	s.feishuRoutes(mux)
	s.dingRoutes(mux)
	s.wecomRoutes(mux)
	srv := &http.Server{Addr: s.cfg.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("fakeim (simulated IM platforms, not real) listening on %s, Picus at %s, self address %s", s.cfg.Listen, s.cfg.PicusURL, s.cfg.PublicURL)
	log.Fatal(srv.ListenAndServe())
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// wsBase turns the self address into its websocket scheme.
func (s *server) wsBase() string {
	switch {
	case strings.HasPrefix(s.cfg.PublicURL, "https://"):
		return "wss://" + strings.TrimPrefix(s.cfg.PublicURL, "https://")
	case strings.HasPrefix(s.cfg.PublicURL, "http://"):
		return "ws://" + strings.TrimPrefix(s.cfg.PublicURL, "http://")
	}
	return "ws://" + s.cfg.PublicURL
}

func writeWS(c *websocket.Conn, typ websocket.MessageType, b []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return c.Write(ctx, typ, b)
}

var errNoConn = errors.New("no websocket connection from Picus (is the platform enabled in stream mode?)")

type httpReq struct {
	Path   string
	Query  string
	Header map[string]string
	Body   []byte
}

// delivery is what came back from pushing one inbound event to Picus.
type delivery struct {
	Status int    // HTTP status for callback deliveries
	Body   []byte // HTTP response body, or the decoded data of the websocket response frame
	Acked  bool
	Code   int // websocket response code
}

// doHTTP posts an inbound event to Picus's callback endpoint.
func (s *server) doHTTP(r *httpReq) (delivery, error) {
	u := s.cfg.PicusURL + r.Path
	if r.Query != "" {
		u += "?" + r.Query
	}
	req, err := http.NewRequest(http.MethodPost, u, bytes.NewReader(r.Body))
	if err != nil {
		return delivery{}, err
	}
	for k, v := range r.Header {
		req.Header.Set(k, v)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return delivery{}, fmt.Errorf("post to Picus failed: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return delivery{Status: resp.StatusCode, Body: b, Acked: resp.StatusCode/100 == 2, Code: resp.StatusCode}, nil
}

func validPlatform(p string) bool { return p == "feishu" || p == "dingtalk" || p == "wecom" }
