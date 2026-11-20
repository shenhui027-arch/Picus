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

func TestCatalogWarnings(t *testing.T) {
	withRegistry(t)
	active := 0
	warning := errors.New("门槛低于定级阶梯")
	failure := errors.New("阶梯无效")
	mixed := false
	Register(Domain{Name: "测试域", Dir: "test", Build: func(string) (func(), error) {
		activate := func() { active++ }
		if mixed {
			return activate, Errors{Warn(warning), failure}
		}
		return activate, Warn(warning)
	}})

	warnings, err := CheckWithWarnings("/site")
	if err != nil || len(warnings) != 1 || warnings[0].Error() != "测试域（test/）：门槛低于定级阶梯" || !errors.Is(warnings[0], warning) || active != 0 {
		t.Fatalf("校验结果：错误 %v，警告 %v，激活次数 %d", err, warnings, active)
	}
	warnings, err = ActivateWithWarnings("/site")
	if err != nil || len(warnings) != 1 || active != 1 {
		t.Fatalf("激活结果：错误 %v，警告 %v，激活次数 %d", err, warnings, active)
	}

	mixed = true
	warnings, err = ActivateWithWarnings("/site")
	if !errors.Is(err, failure) || errors.Is(err, warning) || len(warnings) != 1 || !errors.Is(warnings[0], warning) || active != 1 {
		t.Fatalf("警告与错误并存时的激活结果：错误 %v，警告 %v，激活次数 %d", err, warnings, active)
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
