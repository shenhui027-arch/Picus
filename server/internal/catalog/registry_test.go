package catalog

import (
	"errors"
	"strings"
	"testing"
)

func withRegistry(t *testing.T) {
	t.Helper()
	registryMu.Lock()
	saved := registry
	registry = nil
	registryMu.Unlock()
	t.Cleanup(func() {
		registryMu.Lock()
		registry = saved
		registryMu.Unlock()
	})
}

func TestActivateOnlyWhenEveryDomainIsValid(t *testing.T) {
	withRegistry(t)
	var active []string
	var roots []string
	ok := func(name string) func(string) (func(), error) {
		return func(root string) (func(), error) {
			roots = append(roots, root)
			return func() { active = append(active, name) }, nil
		}
	}
	broken := true
	Register(Domain{Name: "乙", Dir: "b", Build: ok("b")})
	Register(Domain{Name: "甲", Dir: "a", Build: ok("a")})
	Register(Domain{Name: "丙", Dir: "c", Build: func(string) (func(), error) {
		if broken {
			return nil, errors.New("坏了")
		}
		return nil, nil
	}})
	if names := Domains(); names[0].Dir != "a" || names[2].Dir != "c" {
		t.Fatalf("domains = %+v", names)
	}
	err := Activate("/site")
	if err == nil || !strings.Contains(err.Error(), "丙（c/）：坏了") || len(active) != 0 {
		t.Fatalf("err = %v, active = %v", err, active)
	}
	if err := Check("/site"); err == nil || len(active) != 0 {
		t.Fatalf("check err = %v, active = %v", err, active)
	}
	broken = false
	if err := Activate("/site"); err != nil || strings.Join(active, ",") != "a,b" {
		t.Fatalf("err = %v, active = %v", err, active)
	}
	if roots[0] != "/site" {
		t.Errorf("roots = %v", roots)
	}
}

func TestRegisterRejectsDuplicates(t *testing.T) {
	withRegistry(t)
	build := func(string) (func(), error) { return nil, nil }
	Register(Domain{Name: "甲", Dir: "a", Build: build})
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate dir must panic")
		}
	}()
	Register(Domain{Name: "乙", Dir: "a", Build: build})
}
