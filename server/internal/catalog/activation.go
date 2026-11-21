package catalog

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"
)

// DomainStatus describes the last successful load and the last failed reload, if any.
type DomainStatus struct {
	LoadedAt    time.Time
	Warnings    []string
	LastError   string
	LastErrorAt time.Time
}

// Activation is one committed activation, as OnActivate subscribers see it.
type Activation struct {
	Dir   string
	Actor string // who committed it: the editor's user name; "" for a load or a reload from the site files
}

type domainState struct {
	lock     sync.Mutex
	mu       sync.Mutex
	status   DomainStatus
	active   func()
	onActive []func(Activation)
}

var states sync.Map

func stateFor(dir string) *domainState {
	state, _ := states.LoadOrStore(dir, &domainState{})
	return state.(*domainState)
}

// Lock serializes builds and writes for one domain. The returned function unlocks it.
func Lock(dir string) func() {
	state := stateFor(dir)
	state.lock.Lock()
	return state.lock.Unlock
}

// OnActivate subscribes to successful activations. Callbacks run synchronously in order under
// the domain lock. They must not reacquire that lock and must start a goroutine for slow work.
func OnActivate(dir string, fn func(Activation)) {
	state := stateFor(dir)
	state.mu.Lock()
	defer state.mu.Unlock()
	state.onActive = append(state.onActive, fn)
}

// Status returns a snapshot of the domain's load state.
func Status(dir string) DomainStatus {
	state := stateFor(dir)
	state.mu.Lock()
	defer state.mu.Unlock()
	status := state.status
	status.Warnings = slices.Clone(status.Warnings)
	return status
}

// ActiveSnapshot returns the latest committed activation for use when reverting a write.
func ActiveSnapshot(dir string) func() {
	state := stateFor(dir)
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.active
}

// Activated records an activation without an editor, such as a load from site files.
func Activated(dir string, activate func(), warnings Errors) {
	ActivatedBy(dir, "", activate, warnings)
}

// ActivatedBy records an activation and notifies subscribers. The caller holds Lock and has
// already activated the value and committed any accompanying changes.
func ActivatedBy(dir, actor string, activate func(), warnings Errors) {
	recordActivation(dir, actor, activate, warnings, nil)
}

func recordActivation(dir, actor string, activate func(), warnings Errors, publishErr error) {
	state := stateFor(dir)
	status := DomainStatus{LoadedAt: time.Now(), Warnings: make([]string, 0, len(warnings))}
	for _, warning := range warnings {
		status.Warnings = append(status.Warnings, warning.Error())
	}
	if publishErr != nil {
		status.LastError = "发布失败：" + publishErr.Error()
		status.LastErrorAt = time.Now()
	}
	state.mu.Lock()
	state.status, state.active = status, activate
	callbacks := slices.Clone(state.onActive)
	state.mu.Unlock()
	for _, fn := range callbacks {
		fn(Activation{Dir: dir, Actor: actor})
	}
}

// PublishActive sends the active value to the domain's external consumer.
func (d Domain) PublishActive(ctx context.Context) error {
	if d.Publish == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := d.Publish(ctx); err != nil {
		return publishFailure{err}
	}
	return nil
}

// Reload builds, activates and publishes only dir. A build failure preserves the old value.
// A publish failure keeps the new value active and is recorded in Status.
func Reload(root, dir string) (warnings Errors, err error) {
	unlock := Lock(dir)
	defer unlock()
	return ReloadLocked(root, dir)
}

// ReloadLocked is Reload for a caller that already holds the domain lock.
func ReloadLocked(root, dir string) (warnings Errors, err error) {
	d, ok := Lookup(dir)
	if !ok {
		return nil, fmt.Errorf("没有目录类别 %q", dir)
	}
	activate, buildErr := d.Build(root)
	problems, warnings := SplitIssues(buildErr)
	if err := problems.Err(); err != nil {
		state := stateFor(dir)
		state.mu.Lock()
		state.status.LastError, state.status.LastErrorAt = err.Error(), time.Now()
		state.mu.Unlock()
		return warnings, err
	}
	if activate != nil {
		activate()
	}
	publishErr := d.PublishActive(context.Background())
	recordActivation(dir, "", activate, warnings, publishErr)
	return warnings, publishErr
}
