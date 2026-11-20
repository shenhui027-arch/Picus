package hostrules

import (
	"path"
	"strings"

	"picus/internal/edgeproto"
)

// Security rule IDs.
const (
	SSHEmptyPasswords     = "ssh_empty_passwords"
	SSHRootLogin          = "ssh_root_login"
	SSHPasswordAuth       = "ssh_password_auth"
	SSHAuthorizedKeys     = "ssh_authorized_keys"
	SSHBruteForce         = "ssh_bruteforce"
	SSHLoginAfterFailures = "ssh_login_after_failures"

	AccountUID0                 = "account_uid0"
	AccountEmptyPassword        = "account_empty_password"
	AccountLoginNew             = "account_login_new"
	AccountPasswordNeverExpires = "account_password_never_expires"
	SudoersRules                = "sudoers_rules"
	SudoersNOPASSWD             = "sudoers_nopasswd"
	SensitiveFilePermissions    = "sensitive_file_permissions"
	WorldWritableSystemFiles    = "world_writable_system_files"
	SUIDFilesNew                = "suid_files_new"
	ListenPortsNew              = "listen_ports_new"
	TelnetListening             = "telnet_listening"
	RiskyServiceExposed         = "risky_service_exposed"
	DockerAPIExposed            = "docker_api_exposed"
	OSEndOfLife                 = "os_end_of_life"
	CronEntriesNew              = "cron_entries_new"
	SystemdUnitsNew             = "systemd_units_new"
	RCLocalChanged              = "rc_local_changed"
	SELinuxDisabled             = "selinux_disabled"
	ASLRDisabled                = "aslr_disabled"
	NFSExportInsecure           = "nfs_export_insecure"
	FTPAnonymous                = "ftp_anonymous"
)

func judgeSSHRootLogin(_ string, item edgeproto.SecurityItem) (string, bool) {
	if item.Attrs["value"] == "yes" && item.Attrs["password_auth"] == "yes" {
		return Medium, true
	}
	return Low, true
}

func judgeSSHAuthorizedKeys(change string, _ edgeproto.SecurityItem) (string, bool) {
	if change == ChangeNew {
		return High, true
	}
	return Medium, true
}

func judgeSUIDFilesNew(change string, item edgeproto.SecurityItem) (string, bool) {
	if change == ChangeNew {
		if item.Attrs["temp"] == "true" {
			return Critical, true
		}
		return High, true
	}
	return Medium, true
}

func judgeListenPortsNew(change string, _ edgeproto.SecurityItem) (string, bool) {
	if change == ChangeNew {
		return Medium, true
	}
	return Low, true
}

func judgeCronEntriesNew(change string, _ edgeproto.SecurityItem) (string, bool) {
	if change == ChangeNew {
		return High, true
	}
	return Medium, true
}

func judgeSystemdUnitsNew(change string, item edgeproto.SecurityItem) (string, bool) {
	if change == ChangeNew {
		cmd := strings.TrimLeft(strings.TrimSpace(item.Attrs["exec"]), "-@:+!|\"' 	")
		if fields := strings.Fields(cmd); len(fields) != 0 {
			exe := path.Clean(strings.TrimRight(fields[0], "\"'"))
			if strings.HasPrefix(exe, "/tmp/") || strings.HasPrefix(exe, "/var/tmp/") || strings.HasPrefix(exe, "/dev/shm/") {
				return High, true
			}
		}
	}
	return Medium, true
}
