package catalogedit

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"picus/internal/auth"
	"picus/internal/catalog"
)

func TestTryErrorResponse(t *testing.T) {
	dir := fmt.Sprintf("try-test-%d", fixtureSeq.Add(1))
	d := catalog.Domain{
		Name: dir, Dir: dir, Key: catalog.KeyField("id"),
		Build: func(string) (func(), error) { return nil, nil },
		Try: func(root string, input json.RawMessage) (any, error) {
			switch string(input) {
			case `"invalid"`:
				return nil, catalog.Errors{
					&catalog.FieldError{File: filepath.Join(root, dir, uiPath("test")), Path: "$.threshold", Message: "阈值无效"},
					catalog.Warn(catalog.FieldError{Path: "$.other", Message: "检查这个值"}),
				}
			case `"input"`:
				return nil, fmt.Errorf("wrapped: %w", &catalog.TryInputError{Field: "process", Message: "请填写进程名"})
			case `"timeout"`:
				return nil, fmt.Errorf("wrapped: %w", catalog.ErrTryTimeout)
			default:
				return nil, errors.New("unexpected try failure")
			}
		},
	}
	catalog.Register(d)
	s := New(nil, t.TempDir(), slog.Default())
	for _, tc := range []struct {
		input, code, message string
		status               int
	}{
		{"invalid", "catalog.invalid", "目录条目校验失败", http.StatusUnprocessableEntity},
		{"input", "catalog.try_input", "请填写进程名", http.StatusBadRequest},
		{"timeout", "catalog.try_timeout", "试运行超时", http.StatusGatewayTimeout},
		{"unexpected", "catalog.internal", "处理目录请求失败", http.StatusInternalServerError},
	} {
		t.Run(tc.input, func(t *testing.T) {
			body := fmt.Sprintf(`{"key":"test","value":{"id":"test"},"input":%q}`, tc.input)
			req := httptest.NewRequest(http.MethodPost, api+"/"+dir+"/try", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.SetPathValue("dir", dir)
			w := httptest.NewRecorder()
			s.try(w, req, auth.User{Role: "operator"})
			var reply struct {
				Code   string `json:"code"`
				Error  string `json:"error"`
				Params struct {
					Field    string  `json:"field"`
					Errors   []Issue `json:"errors"`
					Warnings []Issue `json:"warnings"`
				} `json:"params"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.status || reply.Code != tc.code || reply.Error != tc.message {
				t.Fatalf("response = %d %s", w.Code, w.Body.String())
			}
			switch tc.input {
			case "invalid":
				if issues := reply.Params.Errors; len(issues) != 1 || issues[0].Path != "$.threshold" ||
					issues[0].File != dir+"/"+uiPath("test") || len(reply.Params.Warnings) != 1 {
					t.Errorf("validation params = %+v", reply.Params)
				}
			case "input":
				if reply.Params.Field != "process" {
					t.Errorf("field = %q", reply.Params.Field)
				}
			}
		})
	}
}
