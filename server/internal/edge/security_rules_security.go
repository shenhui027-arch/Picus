package edge

import "picus/internal/hostrules"

var secSecurityChecks = map[string]secCheckFunc{
	hostrules.SSHEmptyPasswords:     secSSHDConfig("PermitEmptyPasswords", "permit_empty_passwords"),
	hostrules.SSHRootLogin:          secSSHDConfig("PermitRootLogin", "permit_root_login"),
	hostrules.SSHPasswordAuth:       secSSHDConfig("PasswordAuthentication", "password_authentication"),
	hostrules.SSHAuthorizedKeys:     secAuthorizedKeys,
	hostrules.SSHBruteForce:         secSSHBruteForce,
	hostrules.SSHLoginAfterFailures: secSSHLoginAfterFailures,
}
