package hostrules

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"picus/internal/catalog"
	"picus/internal/catalog/catalogtest"
)

func TestCatalogIDsAreFixed(t *testing.T) {
	want := map[string]string{
		"account_empty_password":         Security,
		"account_login_new":              Security,
		"account_password_never_expires": Security,
		"account_uid0":                   Security,
		"aslr_disabled":                  Security,
		"cron_entries_new":               Security,
		"docker_api_exposed":             Security,
		"ftp_anonymous":                  Security,
		"listen_ports_new":               Security,
		"nfs_export_insecure":            Security,
		"os_end_of_life":                 Security,
		"rc_local_changed":               Security,
		"risky_service_exposed":          Security,
		"selinux_disabled":               Security,
		"sensitive_file_permissions":     Security,
		"ssh_authorized_keys":            Security,
		"ssh_bruteforce":                 Security,
		"ssh_empty_passwords":            Security,
		"ssh_login_after_failures":       Security,
		"ssh_password_auth":              Security,
		"ssh_root_login":                 Security,
		"sudoers_nopasswd":               Security,
		"sudoers_rules":                  Security,
		"suid_files_new":                 Security,
		"systemd_units_new":              Security,
		"telnet_listening":               Security,
		"world_writable_system_files":    Security,
		"bond_degraded":                  Fault,
		"clock_unsynchronized":           Fault,
		"disk_io_errors":                 Fault,
		"disk_smart_failing":             Fault,
		"disk_space_low":                 Fault,
		"dns_resolver_missing":           Fault,
		"filesystem_read_only":           Fault,
		"fstab_not_mounted":              Fault,
		"hung_tasks":                     Fault,
		"inodes_low":                     Fault,
		"local_cert_expiring":            Fault,
		"network_errors":                 Fault,
		"nic_link_down":                  Fault,
		"oom_kill":                       Fault,
		"reboot_required":                Fault,
		"recent_core_dumps":              Fault,
		"systemd_units_failed":           Fault,
		"zombie_processes":               Fault,
		"conntrack_high":                 Anomaly,
		"cpu_runaway_process":            Anomaly,
		"cpu_usage_high":                 Anomaly,
		"deleted_files_holding_space":    Anomaly,
		"disk_fill_in_24h":               Anomaly,
		"file_descriptors_high":          Anomaly,
		"large_file_growing":             Anomaly,
		"load_exceeds_cores":             Anomaly,
		"log_dir_large":                  Anomaly,
		"memory_hog_process":             Anomaly,
		"memory_usage_high":              Anomaly,
		"pid_usage_high":                 Anomaly,
		"time_wait_exhaustion":           Anomaly,
		"cron_download_exec":             Malware,
		"deleted_executable":             Malware,
		"hidden_process":                 Malware,
		"hidden_temp_executable":         Malware,
		"kernel_module_unsigned":         Malware,
		"ld_preload_set":                 Malware,
		"miner_process":                  Malware,
		"reverse_shell":                  Malware,
		"rootkit_traces":                 Malware,
		"system_binary_modified":         Malware,
		"temp_dir_process":               Malware,
		"webshell_file":                  Malware,
	}
	got := make(map[string]string)
	for _, r := range Builtin() {
		if _, exists := got[r.ID]; exists {
			t.Errorf("duplicate built-in ID %q", r.ID)
		}
		got[r.ID] = r.Category
		if want[r.ID] != r.Category {
			t.Errorf("%s: category %q, want %q", r.ID, got[r.ID], want[r.ID])
		}
	}
	if !maps.Equal(got, want) {
		for id := range want {
			if _, exists := got[id]; !exists {
				t.Errorf("missing built-in ID %q", id)
			}
		}
		t.Fatalf("built-in IDs differ from the fixed set: got %d, want %d", len(got), len(want))
	}
	constants := []string{
		SSHEmptyPasswords, SSHRootLogin, SSHPasswordAuth, SSHAuthorizedKeys,
		SSHBruteForce, SSHLoginAfterFailures, AccountUID0, AccountEmptyPassword,
		AccountLoginNew, AccountPasswordNeverExpires, SudoersRules, SudoersNOPASSWD,
		SensitiveFilePermissions, WorldWritableSystemFiles, SUIDFilesNew, ListenPortsNew,
		TelnetListening, RiskyServiceExposed, DockerAPIExposed, OSEndOfLife,
		CronEntriesNew, SystemdUnitsNew, RCLocalChanged, SELinuxDisabled,
		ASLRDisabled, NFSExportInsecure, FTPAnonymous,
		InodesLow, DiskSpaceLow, NetworkErrors, OOMKill,
		FilesystemReadOnly, ClockUnsynchronized, SystemdUnitsFailed, ZombieProcesses,
		DiskSMARTFailing, DiskIOErrors, HungTasks, RecentCoreDumps,
		LocalCertExpiring, FstabNotMounted, RebootRequired, DNSResolverMissing,
		NICLinkDown, BondDegraded,
		CPUUsageHigh, MemoryUsageHigh, DiskFillIn24h, FileDescriptorsHigh,
		ConntrackHigh, LogDirLarge, LargeFileGrowing, DeletedFilesHoldingSpace,
		LoadExceedsCores, CPURunawayProcess, MemoryHogProcess, PIDUsageHigh,
		TimeWaitExhaustion,
		MinerProcess, ReverseShell, TempDirProcess, DeletedExecutable,
		LDPreloadSet, HiddenProcess, SystemBinaryModified, WebshellFile,
		CronDownloadExec, HiddenTempExecutable, KernelModuleUnsigned, RootkitTraces,
	}
	if len(constants) != len(want) {
		t.Fatalf("got %d ID constants, want %d", len(constants), len(want))
	}
	seen := make(map[string]bool)
	for _, id := range constants {
		if got[id] == "" || seen[id] {
			t.Errorf("missing or repeated ID constant %q", id)
		}
		seen[id] = true
	}
}

func TestBuiltinSamples(t *testing.T) {
	files, err := catalog.Load[Check](embedFS, checksPattern)
	if err != nil || len(files) == 0 {
		t.Fatalf("load built-in checks: %v (%d files)", err, len(files))
	}
	for _, file := range files {
		r, ok := Lookup(file.Value.ID)
		if !ok {
			t.Fatalf("missing rule %q", file.Value.ID)
		}
		catalogtest.RunSamples(t, []catalog.File[Check]{file}, func(c Check) []Sample { return c.Samples }, func(s Sample) error {
			return checkSample(r, s)
		})
	}

	eol, err := loadBuiltinEOL()
	if err != nil {
		t.Fatal(err)
	}
	r, ok := Lookup(OSEndOfLife)
	if !ok || r.Facts == nil || r.Scanned() {
		t.Fatal("os_end_of_life is not a platform rule")
	}
	for _, file := range eol {
		entry := []catalog.File[EOLPlatform]{{Name: file.Where(), Value: file.Value}}
		catalogtest.RunSamples(t, entry, func(e EOLPlatform) []EOLSample { return e.Samples }, func(s EOLSample) error {
			if err := checkEOLSample(file.Value.Platform, s, r.Facts); err != nil {
				return err
			}
			for _, alias := range file.Value.Aliases {
				if err := checkEOLSample(alias, s, r.Facts); err != nil {
					return fmt.Errorf("%s: %w", alias, err)
				}
			}
			return nil
		})
	}
}

func TestCatalogIsWellFormed(t *testing.T) {
	lastCategory, lastID := -1, ""
	for _, r := range Builtin() {
		category := slices.Index(Categories, r.Category)
		if category < lastCategory || category == lastCategory && r.ID <= lastID {
			t.Errorf("rule out of order: %s/%s", r.Category, r.ID)
		}
		lastCategory, lastID = category, r.ID
		if category < 0 || !validLevel(r.Level) || r.Kind != Detect && r.Kind != Inventory {
			t.Errorf("%s: category %q level %q kind %q", r.ID, r.Category, r.Level, r.Kind)
		}
		if r.Title == "" || r.Fix == "" || len(r.Requires) == 0 {
			t.Errorf("%s: needs a title, a fix and its requirements", r.ID)
		}
		if r.Judge != nil && r.Levels != nil || r.CatalogSource != "builtin" || r.Tuned() {
			t.Errorf("%s: invalid built-in severity or site state", r.ID)
		}
		switch {
		case r.CoveredBy != "":
			if r.Source != SourceAlert || r.Scanned() || r.Facts != nil || r.Judge != nil || r.Levels != nil || r.CostMS != 0 {
				t.Errorf("%s: an alert-covered rule has no evaluation of its own", r.ID)
			}
		case r.Facts != nil:
			if r.Source != SourceFacts || r.Scanned() {
				t.Errorf("%s: a facts rule is evaluated on the platform", r.ID)
			}
		default:
			if !r.Scanned() || r.Source == SourceAlert || r.Source == SourceFacts || r.CostMS <= 0 {
				t.Errorf("%s: an Edge rule reads the host and has a cost", r.ID)
			}
		}
		for i, param := range r.Params {
			if param.Name == "" || i > 0 && r.Params[i-1].Name >= param.Name || !inRange(param.Default, param.Range) {
				t.Errorf("%s: invalid parameter %v", r.ID, param)
			}
		}
	}
}

// A rule covered by an alert rule names one the bundled Prometheus loads: the top of
// deploy/config/rules. The opt-in pack (rules/pack) does not count, a default install lacks it.
func TestCoveredRulesNameShippedAlerts(t *testing.T) {
	var text strings.Builder
	files, _ := filepath.Glob(filepath.Join("..", "..", "..", "deploy", "config", "rules", "*.yml"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		text.Write(b)
	}
	if text.Len() == 0 {
		t.Skip("alert rules not found")
	}
	for _, r := range All() {
		if r.CoveredBy != "" && !strings.Contains(text.String(), "alert: "+r.CoveredBy+"\n") {
			t.Errorf("%s: no alert rule %s", r.ID, r.CoveredBy)
		}
	}
}

type localeText struct {
	Title, Desc, Fix string
	Params           map[string]string
}

func loadLocale(t *testing.T, lang, category string) map[string]localeText {
	t.Helper()
	// The locales live in the repository's web tree. A copy of server/ alone (a step that takes
	// only the Go module) has nothing to compare against, so it skips; in the repository a missing
	// locale file still fails.
	locales := filepath.Join("..", "..", "..", "web", "src", "locales")
	if _, err := os.Stat(locales); errors.Is(err, fs.ErrNotExist) {
		t.Skipf("没有 %s（只拷贝了 server 目录），跳过与界面文案的比对", locales)
	}
	name := "hostRules" + strings.ToUpper(category[:1]) + category[1:] + ".json"
	data, err := os.ReadFile(filepath.Join(locales, lang, name))
	if err != nil {
		t.Fatalf("%s/%s: %v", lang, name, err)
	}
	var texts map[string]localeText
	if err := json.Unmarshal(data, &texts); err != nil {
		t.Fatalf("%s/%s: %v", lang, name, err)
	}
	return texts
}

func TestCatalogMatchesLocales(t *testing.T) {
	rules := Builtin()
	for _, lang := range []string{"zh-CN", "en", "zh-TW"} {
		for _, category := range Categories {
			texts := loadLocale(t, lang, category)
			for _, r := range rules {
				if r.Category != category {
					continue
				}
				entry := texts[r.ID]
				if strings.TrimSpace(entry.Title) == "" || strings.TrimSpace(entry.Desc) == "" || strings.TrimSpace(entry.Fix) == "" {
					t.Errorf("%s: %s needs title, desc and fix", lang, r.ID)
				}
				params := r.CheckParams()
				for name := range params {
					if strings.TrimSpace(entry.Params[name]) == "" {
						t.Errorf("%s: %s.params.%s is missing or empty", lang, r.ID, name)
					}
				}
				for name := range entry.Params {
					if _, exists := params[name]; !exists {
						t.Errorf("%s: unknown %s.params.%s", lang, r.ID, name)
					}
				}
				delete(texts, r.ID)
			}
			for id := range texts {
				t.Errorf("%s/%s: unknown check %s", lang, category, id)
			}
		}
	}
}

var update = flag.Bool("update", false, "从 zh-CN locale 刷新 text_zh.yaml")

func TestTextMatchesLocales(t *testing.T) {
	const path = "text_zh.yaml"
	const header = "# 生成文件，勿手改。源：web/src/locales/zh-CN/hostRules*.json；刷新：go test ./internal/hostrules -run TestTextMatchesLocales -update\n"

	texts := make(map[string]localeText)
	for _, category := range Categories {
		maps.Copy(texts, loadLocale(t, "zh-CN", category))
	}
	var quoted bytes.Buffer
	encoder := json.NewEncoder(&quoted)
	encoder.SetEscapeHTML(false)
	quote := func(s string) string {
		t.Helper()
		quoted.Reset()
		if err := encoder.Encode(s); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSuffix(quoted.String(), "\n")
	}
	var expected bytes.Buffer
	expected.WriteString(header)
	for _, id := range slices.Sorted(maps.Keys(texts)) {
		text := texts[id]
		fmt.Fprintf(&expected, "%s: {title: %s, fix: %s}\n", id, quote(text.Title), quote(text.Fix))
	}
	if *update {
		if err := os.WriteFile(path, expected.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	actual, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(expected.Bytes(), actual) {
		t.Fatal("text_zh.yaml 与 zh-CN locale 不一致，请运行 go test ./internal/hostrules -run TestTextMatchesLocales -update")
	}
}
