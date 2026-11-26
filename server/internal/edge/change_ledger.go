package edge

import (
	"errors"
	"time"

	"picus/internal/edgeproto"
)

// ChangeLedger is the Edge's one-time record of change operations: <StateDir>/change-ledger/
// <op id>.json, mode 0600, written with write-temp + fsync + rename + fsync(dir). An entry is
// created (Begin) before a change touches anything and finished (Finish) with the receipt; it is
// never rewritten after that. Entries are kept LedgerRetention after they finish and then deleted by
// Sweep, so a replay inside the platform's retry horizon always finds them; at most LedgerMax
// entries (the oldest finished ones go first; never an unfinished one).
type ChangeLedger struct {
	Dir string

	now func() time.Time // test seam
}

const (
	// LedgerRetention outlasts any approval window and the platform's unknown handling.
	LedgerRetention = 30 * 24 * time.Hour
	LedgerMax       = 4096
)

// LedgerEntry is one operation.
type LedgerEntry struct {
	OpID        string                   `json:"op_id"`
	Fingerprint string                   `json:"fingerprint"`
	Action      string                   `json:"action"`
	Params      map[string]string        `json:"params"`
	StartedAt   time.Time                `json:"started_at"`
	Before      *edgeproto.ChangeState   `json:"before,omitempty"`
	Receipt     *edgeproto.ChangeReceipt `json:"receipt,omitempty"` // nil until Finish
}

var (
	// ErrOpConflict: the OpID is known with another fingerprint.
	ErrOpConflict = errors.New("op_conflict")
)

// Begin records a new operation, or returns the existing entry of opID (existing = true) when its
// fingerprint matches; ErrOpConflict when it does not. Creation is exclusive (O_EXCL) so two
// concurrent Begin calls for one OpID cannot both create it.
func (l *ChangeLedger) Begin(opID, fingerprint, action string, params map[string]string) (entry LedgerEntry, existing bool, err error) {
	// TODO(codex): MkdirAll(Dir, 0700); open <op>.json O_CREATE|O_EXCL; on EEXIST read and compare.
	// params are stored with config.apply "fields" values replaced by their names only (no values on disk).
	return LedgerEntry{}, false, errors.New("TODO(codex): ledger Begin")
}

// Before stores the state read before writing (so change.op can show it after a crash).
func (l *ChangeLedger) SetBefore(opID string, before edgeproto.ChangeState) error {
	// TODO(codex): rewrite the unfinished entry atomically.
	return errors.New("TODO(codex): ledger SetBefore")
}

// Finish stores the receipt; a second Finish of the same OpID is an error and changes nothing.
func (l *ChangeLedger) Finish(opID string, receipt edgeproto.ChangeReceipt) error {
	// TODO(codex): atomic rewrite; refuse when Receipt already set.
	return errors.New("TODO(codex): ledger Finish")
}

// Forget deletes an unfinished entry that wrote nothing (the busy refusal), so the same OpID can
// be tried again.
func (l *ChangeLedger) Forget(opID string) error {
	// TODO(codex): only when Receipt == nil and Before == nil.
	return errors.New("TODO(codex): ledger Forget")
}

// Get returns the entry of opID, false when there is none.
func (l *ChangeLedger) Get(opID string) (LedgerEntry, bool, error) {
	// TODO(codex): read <op>.json; a corrupt file is an error (never "not seen").
	return LedgerEntry{}, false, errors.New("TODO(codex): ledger Get")
}

// Sweep deletes finished entries older than LedgerRetention and trims to LedgerMax.
func (l *ChangeLedger) Sweep() error {
	// TODO(codex): called on Edge start and hourly with sweepBackups.
	return nil
}
