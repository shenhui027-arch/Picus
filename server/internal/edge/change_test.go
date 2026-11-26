package edge

import "testing"

// Refusals before anything is written; each case names the code change.run answers.
func TestChangeRunRefusals(t *testing.T) {
	t.Skip("TODO(codex): table like TestRunActionRefusals over ChangeExecutor.Run: actions off -> actions_disabled; bad op id -> " +
		"op_invalid; service.restart -> change_only is not it: not ChangeOnly -> unknown_action; missing runtime param -> " +
		"invalid_params:artifact; other steps -> catalog_mismatch; package not granted -> package_not_allowed; config field not " +
		"granted -> field_not_allowed; unit not granted -> unit_not_allowed; NotAfter + skew passed -> approval_expired (过期). " +
		"Each: no helper call, ledger entry refused (or none before Begin).")
}

// 重放：the same op id runs once; a repeat returns the stored receipt with Replayed and calls nothing.
func TestChangeRunReplaySameOpIDOnce(t *testing.T) {
	t.Skip("TODO(codex): fake helper counting calls; two Run calls with one op id -> one helper call, second receipt Replayed and " +
		"equal; same op id with other params -> op_conflict; two concurrent Run calls -> one runs, the other busy or replayed.")
}

// 下发前与 Edge 侧双重复核：the Edge re-reads the state and refuses on drift.
func TestChangeRunPreconditions(t *testing.T) {
	t.Skip("TODO(codex): installed version not from_version -> precondition:source_version; config digest not the baseline -> " +
		"precondition:config_baseline; unit gone -> precondition:unit; terminal open -> precondition:terminal_open. Nothing written.")
}

// An Edge that died after the ledger entry answers change.op with unknown, never with not_seen.
func TestChangeOpAfterCrash(t *testing.T) {
	t.Skip("TODO(codex): Begin then drop the executor; Op -> ChangeUnknown with Before; unknown op id -> ChangeNotSeen; running -> " +
		"ChangeInProgress; finished -> stored receipt Replayed.")
}

func TestChangeLedger(t *testing.T) {
	t.Skip("TODO(codex): Begin exclusive; Finish once; Forget only unfinished-without-before; Get of a corrupt file errors; Sweep " +
		"keeps unfinished entries and trims finished ones past LedgerRetention / LedgerMax; config.apply field values never on disk.")
}

// 核对后只恢复指定点：config.restore writes only the files of that backup id, only when they are still what the apply left.
func TestConfigRestoreOnlyTheGivenPoint(t *testing.T) {
	t.Skip("TODO(codex): two restore points of one file; restore of the older id writes the older content only; a file whose " +
		"digest is neither expect -> precondition:config_baseline, nothing written; expired point -> backup_expired; owner and " +
		"mode kept; symlinked target or parent refused.")
}

func TestApplyFieldsEditors(t *testing.T) {
	t.Skip("TODO(codex): properties last occurrence replaced / appended; redis one occurrence replaced, two -> field_multi, " +
		"absent appended; nginx main-context directive replaced, inside a block -> field_unsupported, absent -> field_absent; " +
		"comments and blank lines byte for byte.")
}

func TestPackageSwitchUsesOnlyPreplacedFiles(t *testing.T) {
	t.Skip("TODO(codex): fake package dir: digest mismatch -> artifact_missing; matching digest, other metadata -> artifact_mismatch; " +
		"group-writable or symlink -> artifact_unsafe; dry run touching a second package -> transaction_scope; argv per manager is " +
		"fixed (no repository, no option from params); already at to_version -> AlreadyAt without running the manager.")
}

func TestBackupSweep(t *testing.T) {
	t.Skip("TODO(codex): sweepBackups deletes points whose receipt expired (默认 7 天 from BackupRetentionDays), keeps the rest, " +
		"deletes receipt-less directories older than a day.")
}

func TestBinaryProbesOnlyFromTable(t *testing.T) {
	t.Skip("TODO(codex): a binary probe whose (path, args) is not in binaryProbes -> unsupported, nothing run.")
}
