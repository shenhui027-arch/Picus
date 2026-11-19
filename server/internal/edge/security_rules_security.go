package edge

import "picus/internal/hostrules"

var secSecurityChecks = map[string]secCheckFunc{
	hostrules.SSHEmptyPasswords:     secSSHDConfig("PermitEmptyPasswords", "permit_empty_passwords"),
	hostrules.SSHRootLogin:          secSSHDConfig("PermitRootLogin", "permit_root_login"),
	hostrules.SSHPasswordAuth:       secSSHDConfig("PasswordAuthentication", "password_authentication"),
	hostrules.SSHAuthorizedKeys:     secAuthorizedKeys,
	hostrules.SSHBruteForce:         secSSHBruteForce,
	hostrules.SSHLoginAfterFailures: secSSHLoginAfterFailures,

	hostrules.AccountUID0:                 secAccountUID0,
	hostrules.AccountEmptyPassword:        secAccountEmptyPassword,
	hostrules.AccountLoginNew:             secAccountLoginNew,
	hostrules.AccountPasswordNeverExpires: secAccountPasswordNeverExpires,
	hostrules.SudoersRules:                secSudoersRules,
	hostrules.SudoersNOPASSWD:             secSudoersNOPASSWD,
	hostrules.SensitiveFilePermissions:    secSensitiveFilePermissions,
	hostrules.WorldWritableSystemFiles:    secWorldWritableSystemFiles,
	hostrules.SUIDFilesNew:                secSUIDFilesNew,
	hostrules.ListenPortsNew:              secListenPortsNew,
	hostrules.TelnetListening:             secTelnetListening,
	hostrules.RiskyServiceExposed:         secRiskyServiceExposed,
	hostrules.DockerAPIExposed:            secDockerAPIExposed,
	hostrules.CronEntriesNew:              secCronEntriesNew,
	hostrules.SystemdUnitsNew:             secSystemdUnitsNew,
	hostrules.RCLocalChanged:              secRCLocalChanged,
	hostrules.SELinuxDisabled:             secSELinuxDisabled,
	hostrules.ASLRDisabled:                secASLRDisabled,
	hostrules.NFSExportInsecure:           secNFSExportInsecure,
	hostrules.FTPAnonymous:                secFTPAnonymous,
}
