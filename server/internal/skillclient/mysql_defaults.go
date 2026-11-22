package skillclient

import (
	"crypto/tls"
	"regexp"
	"strings"
)

type mysqlSettings struct {
	user, password, database string
	mode                     string
	identity                 bool
	ca                       []byte
	cert                     *tls.Certificate
}

var mysqlOptionName = regexp.MustCompile("^[a-z0-9_-]+$")

func mysqlDefaults(t *Target) (mysqlSettings, error) {
	config := mysqlSettings{user: t.Username, password: t.Password, database: t.Database, mode: t.TLS, ca: t.CA}
	var caPath, certPath, keyPath string
	modeSet, requireCA, verify := false, false, false
	active := false
	for line := range strings.SplitSeq(string(t.ClientConfig), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if strings.HasPrefix(line, "!include") {
			return config, Errorf(KindConfig, "client_config: include directives are not supported")
		}
		if strings.HasPrefix(line, "[") {
			end := strings.IndexByte(line, ']')
			active = end >= 0 && (line[1:end] == "client" || line[1:end] == "mysql")
			continue
		}
		if !active {
			continue
		}
		key, value, hasValue := strings.Cut(line, "=")
		key = strings.TrimSpace(strings.SplitN(strings.SplitN(key, "#", 2)[0], ";", 2)[0])
		if !mysqlOptionName.MatchString(key) {
			return config, Errorf(KindConfig, "client_config contains an invalid option name")
		}
		key = strings.ReplaceAll(key, "_", "-")
		key, loose := strings.CutPrefix(key, "loose-")
		// Endpoint selection is a safety boundary. Never use an option file's routing settings.
		switch key {
		case "host", "port", "socket", "protocol":
			continue
		case "user", "password", "database", "ssl-ca", "ssl-cert", "ssl-key", "ssl-mode",
			"ssl", "skip-ssl", "ssl-verify-server-cert":
		default:
			if loose {
				continue
			}
			return config, &Error{Kind: KindConfig, Msg: t.Sanitize("client_config: option \"" + key + "\" is not supported")}
		}
		value, err := mysqlOptionValue(value)
		if err != nil {
			return config, err
		}
		switch key {
		case "user":
			config.user = value
		case "password":
			config.password = value
			t.AddSecret(value)
		case "database":
			config.database = value
		case "ssl-ca":
			caPath = value
		case "ssl-cert":
			certPath = value
		case "ssl-key":
			keyPath = value
		case "ssl-mode":
			modeSet = true
			requireCA, config.identity = false, false
			switch strings.ToUpper(value) {
			case "DISABLED":
				config.mode = "disable"
			case "PREFERRED", "REQUIRED":
				// PREFERRED requires TLS here. There is no fallback to plaintext.
				config.mode = "skip-verify"
			case "VERIFY_CA":
				config.mode, requireCA = "verify", true
			case "VERIFY_IDENTITY":
				config.mode, config.identity = "verify", true
			default:
				return config, Errorf(KindConfig, "client_config: ssl-mode is not supported")
			}
		case "ssl", "skip-ssl", "ssl-verify-server-cert":
			if hasValue && value != "0" && value != "1" {
				return config, Errorf(KindConfig, "client_config: option %q requires 0 or 1", key)
			}
			enabled := value != "0"
			if !modeSet {
				switch key {
				case "ssl":
					config.mode = "disable"
					if enabled {
						config.mode = "skip-verify"
					}
				case "skip-ssl":
					if enabled {
						config.mode = "disable"
					}
				case "ssl-verify-server-cert":
					verify = enabled
					if !enabled && config.mode == "" {
						config.mode = "skip-verify"
					}
				}
			}
		}
	}
	if strings.ContainsRune(config.user, 0) || strings.ContainsRune(config.database, 0) {
		return config, Errorf(KindConfig, "client_config contains a NUL in a login field")
	}
	if requireCA && caPath == "" {
		return config, Errorf(KindConfig, "client_config: VERIFY_CA requires ssl-ca")
	}
	if caPath != "" {
		var err error
		config.ca, err = t.configFile(caPath)
		if err != nil {
			return config, err
		}
		if len(config.ca) == 0 {
			return config, Errorf(KindConfig, "client_config: ssl-ca is empty")
		}
	}
	if !modeSet && config.mode != "disable" && (verify || caPath != "") {
		config.mode, config.identity = "verify", verify
	}
	if certPath != "" || keyPath != "" {
		if certPath == "" || keyPath == "" {
			return config, Errorf(KindConfig, "client_config: ssl-cert and ssl-key must be set together")
		}
		cert, err := t.configFile(certPath)
		if err != nil {
			return config, err
		}
		key, err := t.configFile(keyPath)
		if err != nil {
			return config, err
		}
		pair, err := tls.X509KeyPair(cert, key)
		if err != nil {
			return config, Errorf(KindConfig, "client_config: invalid TLS certificate or key")
		}
		config.cert = &pair
		if config.mode == "" {
			config.mode = "verify"
		}
	}
	return config, nil
}

func mysqlOptionValue(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	var out strings.Builder
	quote := byte(0)
	if value[0] == '"' || value[0] == '\'' {
		quote, value = value[0], value[1:]
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if quote == 0 && (ch == '#' || ch == ';') {
			break
		}
		if quote != 0 && ch == quote {
			rest := strings.TrimSpace(value[i+1:])
			if rest != "" && rest[0] != '#' && rest[0] != ';' {
				break
			}
			return out.String(), nil
		}
		if ch == '\\' && i+1 < len(value) {
			i++
			ch = value[i]
			switch ch {
			case 'n':
				ch = '\n'
			case 't':
				ch = '\t'
			case 'r':
				ch = '\r'
			case 'b':
				ch = '\b'
			case 's':
				ch = ' '
			case '\\', '\'', '"', '#', ';':
			default:
				out.WriteByte('\\')
			}
		}
		out.WriteByte(ch)
	}
	if quote != 0 {
		return "", Errorf(KindConfig, "client_config contains an invalid quoted value")
	}
	return strings.TrimSpace(out.String()), nil
}

