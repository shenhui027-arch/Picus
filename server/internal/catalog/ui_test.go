package catalog

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLoadSiteUILayer(t *testing.T) {
	withRegistry(t)
	Register(Domain{Name: "界面测试", Dir: "defs", Key: KeyField("name"), Build: func(string) (func(), error) { return nil, nil }})
	root := writeSite(t, map[string]string{
		"defs/99-manual.yaml": "name: z\n",
		"defs/ui/b.yml":       "name: b\n",
		"defs/ui/a.yaml":      "name: a\n",
		"defs/ui/.temp.yaml":  "- name: ignored\n",
	})
	items, err := LoadSite[testDocument](root, "defs")
	if err != nil || len(items) != 3 {
		t.Fatalf("items = %+v, err = %v", items, err)
	}
	got := []string{}
	for _, i := range items {
		got = append(got, i.Layer+":"+i.Value.Name)
	}
	if strings.Join(got, ",") != "file:z,ui:a,ui:b" {
		t.Fatalf("order = %v", got)
	}
}

func TestLoadSiteRejectsBadUIFiles(t *testing.T) {
	withRegistry(t)
	Register(Domain{Name: "界面校验", Dir: "defs", Key: KeyField("name"), Build: func(string) (func(), error) { return nil, nil }})
	root := writeSite(t, map[string]string{
		"defs/ui/a.yaml": "name: other\n",
		"defs/ui/b.yaml": "- name: b\n",
	})
	_, err := LoadSite[testDocument](root, "defs")
	var issues Errors
	if !errors.As(err, &issues) || len(issues) != 2 {
		t.Fatalf("issues = %v", err)
	}
	for i, want := range []struct{ file, path string }{{"a.yaml", "$.name"}, {"b.yaml", "$"}} {
		var field FieldError
		if !errors.As(issues[i], &field) || filepath.Base(field.File) != want.file || field.Path != want.path {
			t.Errorf("problem %d = %v", i, issues[i])
		}
	}
}

func TestFileName(t *testing.T) {
	for _, tc := range []struct{ key, want string }{
		{"abc-DEF_10", "abc-DEF_10"}, {".x.y", "%2Ex.y"}, {"..", "%2E."},
		{"中文/a\\b %", "%E4%B8%AD%E6%96%87%2Fa%5Cb%20%25"},
	} {
		if got := FileName(tc.key); got != tc.want {
			t.Errorf("FileName(%q) = %q, want %q", tc.key, got, tc.want)
		}
	}
}

func TestActivationActor(t *testing.T) {
	const dir = "activation-actor-test"
	defer states.Delete(dir)
	var events []Activation
	OnActivate(dir, func(a Activation) { events = append(events, a) })
	unlock := Lock(dir)
	ActivatedBy(dir, "alice", nil, nil)
	Activated(dir, nil, nil)
	unlock()
	want := []Activation{{Dir: dir, Actor: "alice"}, {Dir: dir}}
	if !slices.Equal(events, want) {
		t.Fatalf("activations = %+v, want %+v", events, want)
	}
}

func TestReloadKeepsActiveValueOnFailure(t *testing.T) {
	withRegistry(t)
	const dir = "reload-ui-test"
	value, active := 1, 0
	failure := errors.New("目录无效")
	Register(Domain{Name: "重载测试", Dir: dir, Build: func(string) (func(), error) {
		if value == 2 {
			return nil, failure
		}
		snapshot := value
		return func() { active = snapshot }, Warn(errors.New("提醒"))
	}})
	callbacks := []int{}
	OnActivate(dir, func(Activation) { callbacks = append(callbacks, active) })
	OnActivate(dir, func(Activation) { callbacks = append(callbacks, -active) })
	if err := Activate(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	loadedAt := Status(dir).LoadedAt
	value = 2
	if _, err := Reload("", dir); !errors.Is(err, failure) {
		t.Fatalf("reload error = %v", err)
	}
	status := Status(dir)
	if active != 1 || len(callbacks) != 2 || status.LastError != failure.Error() ||
		status.LastErrorAt.IsZero() || !status.LoadedAt.Equal(loadedAt) {
		t.Fatalf("active = %d, callbacks = %v, status = %+v", active, callbacks, status)
	}
	value = 3
	if warnings, err := Reload("", dir); err != nil || len(warnings) != 1 {
		t.Fatalf("reload warnings = %v, err = %v", warnings, err)
	}
	status = Status(dir)
	if active != 3 || len(callbacks) != 4 || callbacks[0] != 1 || callbacks[1] != -1 ||
		callbacks[2] != 3 || callbacks[3] != -3 || status.LastError != "" || !status.LastErrorAt.IsZero() ||
		status.LoadedAt.IsZero() || len(status.Warnings) != 1 {
		t.Fatalf("active = %d, callbacks = %v, status = %+v", active, callbacks, status)
	}
}

func TestReloadPublishFailureKeepsNewValue(t *testing.T) {
	withRegistry(t)
	const dir = "reload-publish-test"
	value, active, published := 1, 0, 0
	var publishErr error
	Register(Domain{
		Name: "发布测试", Dir: dir,
		Build: func(string) (func(), error) {
			snapshot := value
			return func() { active = snapshot }, nil
		},
		Publish: func(ctx context.Context) error {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 15*time.Second || ctx.Err() != nil {
				t.Errorf("publish context deadline = %v, err = %v", deadline, ctx.Err())
			}
			published = active
			return publishErr
		},
	})
	root := t.TempDir()
	if err := Activate(root); err != nil || active != 1 || published != 0 {
		t.Fatalf("activate = %v, active = %d, published = %d", err, active, published)
	}
	value, publishErr = 2, errors.New("外部服务未接受新值")
	if _, err := Reload(root, dir); !errors.Is(err, publishErr) || !IsPublishFailure(err) {
		t.Fatalf("reload error = %v", err)
	}
	status := Status(dir)
	if active != 2 || published != 2 || status.LastError != "发布失败："+publishErr.Error() || status.LastErrorAt.IsZero() {
		t.Fatalf("active = %d, published = %d, status = %+v", active, published, status)
	}
	value, publishErr = 3, nil
	if _, err := Reload(root, dir); err != nil || active != 3 || published != 3 || Status(dir).LastError != "" {
		t.Fatalf("reload = %v, active = %d, published = %d, status = %+v", err, active, published, Status(dir))
	}
}
