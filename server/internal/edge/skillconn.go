package edge

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"picus/internal/skilltool"
)

// connection is one entry of the owner's connections file.
type connection struct {
	Name         string `yaml:"name"`
	Component    string `yaml:"component"`
	Address      string `yaml:"address"`
	Username     string `yaml:"username,omitempty"`
	PasswordFile string `yaml:"password_file,omitempty"`
	ClientConfig string `yaml:"client_config,omitempty"`
	Database     string `yaml:"database,omitempty"`
	// TLS is how the client checks the server: "" (the component's default, see connect), "verify",
	// "skip-verify" or "disable". Only mysql, redis and postgres take it.
	TLS string `yaml:"tls,omitempty"`
	// CAFile is the CA (PEM) that signed the server's certificate; it implies TLS "verify" and goes
	// with "" or "verify" only.
	CAFile  string `yaml:"ca_file,omitempty"`
	Scripts bool   `yaml:"scripts,omitempty"`

	password    string     // The password actually used by this run, for output redaction.
	clientFiles []*os.File // The copies a different execution UID opens by descriptor.
}

var (
	skillConnName      = regexp.MustCompile("^[a-z0-9][a-z0-9._-]{0,63}$")
	skillConnComponent = regexp.MustCompile("^[a-z][a-z0-9_-]{0,31}$")
	skillConnHost      = regexp.MustCompile("^[A-Za-z0-9.-]+$")
	skillConnPort      = regexp.MustCompile("^[0-9]+$")
	skillConnUser      = regexp.MustCompile("^[!-~]{0,128}$")
	skillConnDatabase  = regexp.MustCompile("^[A-Za-z0-9_]{0,64}$")
)

const (
	skillConnMaxBytes  = 64 << 10
	skillConnMaxItems  = 100
	skillPasswordLimit = 1024
	skillTempPrefix    = "client-"
	skillTLSVerify     = "verify"
	skillTLSSkipVerify = "skip-verify"
	skillTLSDisable    = "disable"
)

// skillTLSComponents are the components whose host clients the Edge can tell how to check TLS.
var skillTLSComponents = []string{skilltool.ComponentMySQL, skilltool.ComponentRedis, skilltool.ComponentPostgres}

func protectedSkillFile(file string) (*os.File, error) {
	refuse := func(reason string) error {
		return fmt.Errorf("file %q: %s", file, reason)
	}
	if !filepath.IsAbs(file) {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, refuse("cannot resolve the working directory")
		}
		file = cwd + string(filepath.Separator) + file
	}
	if err := protectedSkillDirs(file, os.Geteuid()); err != nil {
		return nil, err
	}
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("file %q: %w", file, os.ErrNotExist)
	}
	if err != nil {
		return nil, refuse("cannot inspect")
	}
	check := func(info os.FileInfo) error {
		if !info.Mode().IsRegular() {
			return refuse("must be a regular file without a symlink")
		}
		uid := skillFileUID(info)
		if uid < 0 || (uid != 0 && uid != os.Geteuid()) {
			return refuse("owner must be root or the Edge user")
		}
		if info.Mode().Perm()&0o077 != 0 {
			return refuse("group and other permissions must be zero")
		}
		return nil
	}
	if err := check(info); err != nil {
		return nil, err
	}
	f, err := openSkillFile(file)
	if err != nil {
		return nil, refuse("cannot open securely")
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		f.Close()
		return nil, refuse("changed while opening")
	}
	if err := check(opened); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func protectedSkillDirs(file string, edgeUID int) error {
	dirs, _ := filepath.Split(file)
	dir := string(filepath.Separator)
	parts := strings.Split(dirs, dir)
	for _, part := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("directory %q: %w", dir, os.ErrNotExist)
		}
		if err != nil {
			return fmt.Errorf("directory %q: cannot inspect", dir)
		}
		switch uid := skillFileUID(info); {
		case info.Mode()&os.ModeSymlink != 0:
			return fmt.Errorf("directory %q: symlinks are not allowed", dir)
		case !info.IsDir():
			return fmt.Errorf("directory %q: must be a directory", dir)
		case uid < 0 || (uid != 0 && uid != edgeUID):
			return fmt.Errorf("directory %q: owner must be root or the Edge user", dir)
		case info.Mode().Perm()&0o022 != 0:
			return fmt.Errorf("directory %q: group and other write permissions are not allowed", dir)
		case info.Mode()&os.ModeSticky != 0:
			return fmt.Errorf("directory %q: sticky bit is not allowed", dir)
		}
	}
	return nil
}

// loadConnections reads the file anew on every call.
func loadConnections(file string) ([]connection, error) {
	if file == "" {
		return nil, nil
	}
	f, err := protectedSkillFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, skillConnMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("connections file %q: cannot read", file)
	}
	if len(data) > skillConnMaxBytes {
		return nil, fmt.Errorf("connections file %q: exceeds 64 KiB", file)
	}
	var fileData struct {
		Connections []connection `yaml:"connections"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&fileData); err != nil {
		// YAML diagnostics can quote a scalar from the file.
		return nil, fmt.Errorf("connections file %q: invalid YAML or unknown field", file)
	}
	if fileData.Connections == nil {
		return nil, fmt.Errorf("connections file %q: expected a connections list", file)
	}
	var next any
	if decoder.Decode(&next) != io.EOF {
		return nil, fmt.Errorf("connections file %q: expected one YAML document", file)
	}
	if err := checkConnections(file, fileData.Connections); err != nil {
		return nil, err
	}
	return fileData.Connections, nil
}

// checkConnections judges the entries of file as the Edge loads them.
func checkConnections(file string, all []connection) error {
	if len(all) > skillConnMaxItems {
		return fmt.Errorf("connections file %q: more than 100 entries", file)
	}
	seen := make(map[string]bool, len(all))
	for i, c := range all {
		field := ""
		switch {
		case !skillConnName.MatchString(c.Name) || seen[c.Name]:
			field = "name (invalid or duplicate)"
		case !skillConnComponent.MatchString(c.Component):
			field = "component"
		case !validSkillAddress(c.Address):
			field = "address"
		case !skillConnUser.MatchString(c.Username):
			field = "username"
		case !validSkillFilePath(c.PasswordFile):
			field = "password_file"
		case !validSkillFilePath(c.ClientConfig),
			// libpq ignores a password file others can read, and the copy a tool gets must be readable
			// by its own user: PostgreSQL takes password_file only.
			c.ClientConfig != "" && c.Component == skilltool.ComponentPostgres:
			field = "client_config"
		case !skillConnDatabase.MatchString(c.Database):
			field = "database"
		case c.TLS != "" && (!slices.Contains(skillTLSComponents, c.Component) ||
			c.TLS != skillTLSVerify && c.TLS != skillTLSSkipVerify && c.TLS != skillTLSDisable),
			c.Component == skilltool.ComponentMySQL && c.ClientConfig != "" && (c.TLS != "" || c.CAFile != ""):
			field = "tls"
		case !validSkillFilePath(c.CAFile),
			c.CAFile != "" && (!slices.Contains(skillTLSComponents, c.Component) || c.TLS == skillTLSSkipVerify || c.TLS == skillTLSDisable):
			field = "ca_file"
		}
		if field != "" {
			return fmt.Errorf("connections file %q: entry %d has invalid %s", file, i+1, field)
		}
		seen[c.Name] = true
	}
	return nil
}

func validSkillFilePath(file string) bool {
	return file == "" || (filepath.IsAbs(file) && !strings.ContainsAny(file, "\x00\r\n"))
}

func validSkillAddress(address string) bool {
	for endpoint := range strings.SplitSeq(address, ",") {
		host, port, err := net.SplitHostPort(endpoint)
		if err != nil || !skillConnPort.MatchString(port) {
			return false
		}
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return false
		}
		if strings.HasPrefix(endpoint, "[") {
			ip, err := netip.ParseAddr(host)
			if err != nil || !ip.Is6() || ip.Zone() != "" {
				return false
			}
		} else if !skillConnHost.MatchString(host) {
			return false
		}
	}
	return true
}

var defaultSkillAddresses = map[string]string{
	skilltool.ComponentKafka:     "127.0.0.1:9092",
	skilltool.ComponentZooKeeper: "127.0.0.1:2181",
	skilltool.ComponentRedis:     "127.0.0.1:6379",
	skilltool.ComponentMySQL:     "127.0.0.1:3306",
	skilltool.ComponentPostgres:  "127.0.0.1:5432",
}

// pickConnection applies the rule of SkillToolRunParams.Connection.
func pickConnection(all []connection, component, name string) (*connection, string, error) {
	if component == "" {
		return nil, "", nil
	}
	var match *connection
	for i := range all {
		c := &all[i]
		if c.Component != component || (name != "" && c.Name != name) {
			continue
		}
		if match != nil {
			return nil, "", errors.New("ambiguous_connection")
		}
		match = c
	}
	if match != nil {
		return match, match.Address, nil
	}
	if name != "" {
		return nil, "", errors.New("unknown_connection")
	}
	return nil, defaultSkillAddresses[component], nil
}

func skillPassword(conn *connection) (string, error) {
	if conn == nil || conn.PasswordFile == "" {
		return "", nil
	}
	f, err := protectedSkillFile(conn.PasswordFile)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, skillPasswordLimit+3))
	if err != nil {
		return "", fmt.Errorf("password_file %q: cannot read", conn.PasswordFile)
	}
	password := string(raw)
	if trimmed, ok := strings.CutSuffix(password, "\n"); ok {
		password = strings.TrimSuffix(trimmed, "\r")
	}
	if len(password) > skillPasswordLimit || strings.ContainsAny(password, "\r\n\x00") {
		return "", fmt.Errorf("password_file %q: must be at most 1024 bytes without a newline or NUL", conn.PasswordFile)
	}
	return password, nil
}

func skillPGOptions(seconds int) string {
	return "PGOPTIONS=-c default_transaction_read_only=on -c search_path=pg_catalog -c statement_timeout=" + strconv.Itoa(seconds*1000)
}

// connect prepares arguments, environment and temporary client files for a host run.
func connect(conn *connection, component, program, address, stateDir string) (args, env []string, cleanup func(), err error) {
	if conn == nil {
		conn = &connection{}
	}
	script := program == "sh"
	withCredentials := !script || conn.Scripts
	if withCredentials {
		conn.password, err = skillPassword(conn)
		if err != nil {
			return nil, nil, nil, err
		}
	}

	var files []*os.File
	cleanup = func() {
		for _, file := range files {
			file.Close()
		}
	}
	// A failed preparation also closes every file it created.
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	temp := func(source io.Reader) (string, error) {
		file, err := skillClientTemp(stateDir, source)
		if err != nil {
			return "", err
		}
		files = append(files, file)
		conn.clientFiles = files
		return "/proc/self/fd/" + strconv.Itoa(2+len(files)), nil
	}

	endpoint, _, _ := strings.Cut(address, ",")
	host, port, _ := net.SplitHostPort(endpoint)
	program = strings.TrimSuffix(program, ".sh")

	var clientConfig string
	if withCredentials && conn.ClientConfig != "" && (script || component != skilltool.ComponentRedis && component != skilltool.ComponentZooKeeper) {
		source, openErr := protectedSkillFile(conn.ClientConfig)
		if openErr != nil {
			return nil, nil, cleanup, openErr
		}
		defer source.Close()
		clientConfig, err = temp(source)
		if err != nil {
			return nil, nil, cleanup, err
		}
	}

	var caFile string
	if withCredentials && conn.CAFile != "" {
		source, openErr := protectedSkillFile(conn.CAFile)
		if openErr != nil {
			return nil, nil, cleanup, openErr
		}
		defer source.Close()
		caFile, err = temp(source)
		if err != nil {
			return nil, nil, cleanup, err
		}
	}

	var defaultsFile string
	switch component {
	case skilltool.ComponentRedis:
		if conn.password != "" {
			env = append(env, "REDISCLI_AUTH="+conn.password)
		}
		if !script && program == "redis-cli" {
			args = append(args, "-h", host, "-p", port)
			if conn.Username != "" {
				args = append(args, "--user", conn.Username)
			}
			switch {
			case caFile != "":
				args = append(args, "--tls", "--cacert", caFile)
			case conn.TLS == skillTLSVerify:
				args = append(args, "--tls")
			case conn.TLS == skillTLSSkipVerify:
				args = append(args, "--tls", "--insecure")
			}
		}
	case skilltool.ComponentPostgres:
		if script || program == "psql" {
			env = append(env, "PGHOST="+host, "PGPORT="+port, "PGCONNECT_TIMEOUT=5", skillPGOptions(skilltool.DefaultTimeout))
			if conn.Name != "" {
				database := conn.Database
				if database == "" {
					database = "postgres"
				}
				env = append(env, "PGDATABASE="+database)
				if withCredentials {
					env = append(env, "PGUSER="+conn.Username, "PGPASSWORD="+conn.password)
				}
				switch {
				case conn.TLS == skillTLSVerify || caFile != "":
					env = append(env, "PGSSLMODE=verify-ca")
				case conn.TLS == skillTLSSkipVerify:
					env = append(env, "PGSSLMODE=require")
				case conn.TLS == skillTLSDisable:
					env = append(env, "PGSSLMODE=disable")
				}
				if caFile != "" {
					env = append(env, "PGSSLROOTCERT="+caFile)
				}
			}
		}
	case skilltool.ComponentMySQL:
		if script || program == "mysql" || program == "mariadb" {
			defaultsFile = clientConfig
			if withCredentials && defaultsFile == "" && conn.Name != "" {
				if strings.ContainsAny(conn.Username+conn.password, "\r\n#") {
					return nil, nil, cleanup, errors.New("client defaults values must not contain newlines or #")
				}
				// Quote values so delimiters, quotes and escapes remain literal.
				escape := strings.NewReplacer("\\", "\\\\", "\"", "\\\"")
				defaults := fmt.Sprintf("[client]\nhost=\"%s\"\nport=\"%s\"\nuser=\"%s\"\npassword=\"%s\"\n",
					host, port, escape.Replace(conn.Username), escape.Replace(conn.password))
				switch conn.TLS {
				case "", skillTLSVerify:
					defaults += "loose-ssl-mode=VERIFY_CA\nloose-ssl-verify-server-cert=1\n"
				case skillTLSSkipVerify:
					defaults += "loose-ssl-mode=REQUIRED\nloose-ssl=1\nloose-ssl-verify-server-cert=0\n"
				case skillTLSDisable:
					defaults += "loose-ssl-mode=DISABLED\nloose-skip-ssl\n"
				}
				if caFile != "" {
					defaults += "ssl-ca=" + caFile + "\n"
				}
				defaultsFile, err = temp(strings.NewReader(defaults))
				if err != nil {
					return nil, nil, cleanup, err
				}
			}
			if !script {
				if defaultsFile != "" {
					args = append(args, "--defaults-extra-file="+defaultsFile)
				}
				if clientConfig != "" || defaultsFile == "" {
					args = append(args, "--host="+host, "--port="+port)
				}
			}
		}
	case skilltool.ComponentKafka:
		if !script && clientConfig != "" {
			args = append(args, "--command-config", clientConfig)
		}
	}
	if script {
		env = append(env, "PICUS_ADDRESS="+address, "PICUS_HOST="+host, "PICUS_PORT="+port,
			"PICUS_DATABASE="+conn.Database)
		if withCredentials {
			env = append(env, "PICUS_USERNAME="+conn.Username, "PICUS_PASSWORD="+conn.password, "PICUS_CLIENT_CONFIG="+clientConfig)
		}
		if defaultsFile != "" {
			env = append(env, "PICUS_MYSQL_DEFAULTS_FILE="+defaultsFile)
		}
	}
	return args, env, cleanup, nil
}

func skillTempDir(stateDir string) (string, error) {
	if stateDir == "" {
		return "", errors.New("skill tool state directory is not configured")
	}
	dir := filepath.Join(stateDir, "tooltmp")
	info, err := os.Lstat(dir)
	if err != nil {
		return dir, err
	}
	if !info.IsDir() || skillFileUID(info) != os.Geteuid() || info.Mode().Perm()&0o066 != 0 {
		return dir, errors.New("skill tool temporary directory must belong to the Edge and disallow group and other reads and writes")
	}
	if info.Mode()&(os.ModePerm|os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return dir, errors.New("cannot set skill tool temporary directory permissions")
		}
	}
	return dir, nil
}

func clearSkillToolTemp(stateDir string) error {
	dir, err := skillTempDir(stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), skillTempPrefix) && entry.Type().IsRegular() {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func skillClientTemp(stateDir string, source io.Reader) (*os.File, error) {
	dir, err := skillTempDir(stateDir)
	if errors.Is(err, os.ErrNotExist) {
		if err = os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, errors.New("cannot create skill tool temporary directory")
		}
		dir, err = skillTempDir(stateDir)
	}
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, skillTempPrefix)
	if err != nil {
		return nil, errors.New("cannot create a temporary client file")
	}
	name := f.Name()
	defer f.Close()
	unlinked := false
	defer func() {
		if !unlinked {
			os.Remove(name)
		}
	}()
	n, err := io.Copy(f, io.LimitReader(source, skillConnMaxBytes+1))
	if err != nil {
		return nil, errors.New("cannot copy a temporary client file")
	}
	if n > skillConnMaxBytes {
		return nil, errors.New("client configuration exceeds 64 KiB")
	}
	if err := f.Chmod(0o444); err != nil {
		return nil, errors.New("cannot set temporary client file permissions")
	}
	readOnly, err := openSkillFile(name)
	if err != nil {
		return nil, errors.New("cannot reopen a temporary client file read-only")
	}
	if err := os.Remove(name); err != nil {
		readOnly.Close()
		return nil, errors.New("cannot unlink a temporary client file")
	}
	unlinked = true
	return readOnly, nil
}
