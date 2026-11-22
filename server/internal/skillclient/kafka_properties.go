package skillclient

import (
	"crypto/tls"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/twmb/franz-go/pkg/sasl"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"
)

type kafkaSettings struct {
	mode       string
	ca         []byte
	chainOnly  bool
	minVersion uint16
	maxVersion uint16
	cert       *tls.Certificate
	sasl       sasl.Mechanism
}

var kafkaPropertiesAllowed = map[string]bool{
	"security.protocol": true, "sasl.mechanism": true, "sasl.jaas.config": true,
	"ssl.truststore.type": true, "ssl.truststore.location": true, "ssl.truststore.certificates": true, "ssl.truststore.password": true,
	"ssl.keystore.type": true, "ssl.keystore.location": true, "ssl.keystore.certificate.chain": true, "ssl.keystore.key": true,
	"ssl.keystore.password": true, "ssl.key.password": true, "ssl.endpoint.identification.algorithm": true,
	"ssl.protocol": true, "ssl.enabled.protocols": true,
	"client.id": true, "request.timeout.ms": true, "default.api.timeout.ms": true, "retries": true,
	"retry.backoff.ms": true, "metadata.max.age.ms": true, "connections.max.idle.ms": true,
	"reconnect.backoff.ms": true, "reconnect.backoff.max.ms": true,
	"socket.connection.setup.timeout.ms": true, "socket.connection.setup.timeout.max.ms": true,
}

func kafkaProperties(t *Target) (kafkaSettings, error) {
	settings := kafkaSettings{mode: t.TLS, ca: t.CA}
	if t.ClientConfig == nil {
		if t.Username != "" || t.Password != "" {
			return settings, Errorf(KindConfig, "kafka credentials need sasl.mechanism in client_config")
		}
		return settings, nil
	}

	props, err := javaProperties(string(t.ClientConfig))
	if err != nil {
		return settings, err
	}
	username, password := t.Username, t.Password
	module := ""
	if value, ok := props["sasl.jaas.config"]; ok {
		module, username, password, err = kafkaJAAS(value)
		if err != nil {
			return settings, err
		}
		t.AddSecret(password)
	}
	for _, key := range []string{"ssl.truststore.password", "ssl.keystore.password", "ssl.key.password"} {
		t.AddSecret(props[key])
	}
	for key := range props {
		if !kafkaPropertiesAllowed[key] {
			return settings, &Error{Kind: KindConfig, Msg: t.Sanitize(fmt.Sprintf("client_config: property %q is not supported", key))}
		}
	}

	protocol := strings.ToUpper(props["security.protocol"])
	switch protocol {
	case "", "PLAINTEXT", "SASL_PLAINTEXT":
		settings.mode = "disable"
	case "SSL", "SASL_SSL":
		settings.mode = "verify"
	default:
		return settings, Errorf(KindConfig, "security.protocol is not supported")
	}
	mechanism := strings.ToUpper(props["sasl.mechanism"])
	switch mechanism {
	case "", "PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512":
	case "GSSAPI", "OAUTHBEARER":
		return settings, Errorf(KindConfig, "sasl.mechanism %s is not supported", mechanism)
	default:
		return settings, Errorf(KindConfig, "sasl.mechanism is not supported")
	}
	if strings.HasPrefix(protocol, "SASL_") {
		switch mechanism {
		case "", "PLAIN":
			if module != "" && module != "org.apache.kafka.common.security.plain.PlainLoginModule" {
				return settings, Errorf(KindConfig, "JAAS module does not match sasl.mechanism")
			}
			settings.sasl = plain.Auth{User: username, Pass: password}.AsMechanism()
		case "SCRAM-SHA-256", "SCRAM-SHA-512":
			if module != "" && module != "org.apache.kafka.common.security.scram.ScramLoginModule" {
				return settings, Errorf(KindConfig, "JAAS module does not match sasl.mechanism")
			}
			auth := scram.Auth{User: username, Pass: password}
			if mechanism == "SCRAM-SHA-256" {
				settings.sasl = auth.AsSha256Mechanism()
			} else {
				settings.sasl = auth.AsSha512Mechanism()
			}
		}
	} else if module != "" || username != "" || password != "" {
		return settings, Errorf(KindConfig, "Kafka credentials require a SASL security.protocol")
	}

	for _, key := range []string{"ssl.truststore.type", "ssl.keystore.type"} {
		switch strings.ToUpper(props[key]) {
		case "", "PEM":
		case "JKS", "PKCS12":
			return settings, Errorf(KindConfig, "%s requires PEM; convert it to PEM, e.g. keytool -exportcert -rfc", key)
		default:
			return settings, Errorf(KindConfig, "%s is not supported", key)
		}
	}
	if algorithm, ok := props["ssl.endpoint.identification.algorithm"]; ok {
		if algorithm != "" && !strings.EqualFold(algorithm, "https") {
			return settings, Errorf(KindConfig, "ssl.endpoint.identification.algorithm is not supported")
		}
		settings.chainOnly = algorithm == ""
	}
	if protocol := props["ssl.protocol"]; protocol != "" {
		version, err := kafkaTLSVersion(protocol)
		if err != nil {
			return settings, err
		}
		settings.minVersion = version
	}
	if enabled := props["ssl.enabled.protocols"]; enabled != "" {
		low, high := uint16(tls.VersionTLS13), uint16(tls.VersionTLS12)
		for _, protocol := range strings.Split(enabled, ",") {
			version, err := kafkaTLSVersion(strings.TrimSpace(protocol))
			if err != nil {
				return settings, err
			}
			low, high = min(low, version), max(high, version)
		}
		settings.minVersion = max(settings.minVersion, low)
		settings.maxVersion = high
		if settings.minVersion > settings.maxVersion {
			return settings, Errorf(KindConfig, "ssl.protocol conflicts with ssl.enabled.protocols")
		}
	}
	ca := props["ssl.truststore.certificates"]
	if file := props["ssl.truststore.location"]; file != "" {
		if ca != "" {
			return settings, Errorf(KindConfig, "truststore location conflicts with inline certificates")
		}
		data, err := t.configFile(file)
		if err != nil {
			return settings, err
		}
		if len(data) == 0 {
			return settings, Errorf(KindConfig, "truststore contains no PEM certificate")
		}
		ca = string(data)
	}
	if ca != "" {
		settings.ca = []byte(ca)
	}
	chain, key := props["ssl.keystore.certificate.chain"], props["ssl.keystore.key"]
	if file := props["ssl.keystore.location"]; file != "" {
		if chain != "" || key != "" {
			return settings, Errorf(KindConfig, "keystore location conflicts with an inline certificate or key")
		}
		pem, err := t.configFile(file)
		if err != nil {
			return settings, err
		}
		chain, key = string(pem), string(pem)
		if chain == "" {
			return settings, Errorf(KindConfig, "keystore is empty")
		}
	}
	if props["ssl.key.password"] != "" || strings.Contains(key, "ENCRYPTED") {
		return settings, Errorf(KindConfig, "encrypted private keys are not supported; decrypt the key first")
	}
	if chain != "" || key != "" {
		pair, err := tls.X509KeyPair([]byte(chain), []byte(key))
		if err != nil {
			return settings, Errorf(KindConfig, "client_config: invalid TLS certificate or key")
		}
		settings.cert = &pair
	}
	return settings, nil
}

func kafkaTLSVersion(version string) (uint16, error) {
	switch version {
	case "TLSv1.2":
		return tls.VersionTLS12, nil
	case "TLSv1.3":
		return tls.VersionTLS13, nil
	default:
		return 0, Errorf(KindConfig, "Kafka TLS versions must be TLSv1.2 or TLSv1.3")
	}
}

func javaProperties(data string) (map[string]string, error) {
	props := make(map[string]string)
	var logical strings.Builder
	continuing := false
	for line := range strings.SplitSeq(strings.ReplaceAll(strings.ReplaceAll(data, "\r\n", "\n"), "\r", "\n"), "\n") {
		line = strings.TrimLeft(line, " \t\f")
		if !continuing && (line == "" || line[0] == '#' || line[0] == '!') {
			continue
		}
		slashes := len(line) - len(strings.TrimRight(line, "\\"))
		continuing = slashes%2 == 1
		if continuing {
			logical.WriteString(line[:len(line)-1])
			continue
		}
		logical.WriteString(line)
		raw := logical.String()
		logical.Reset()
		i := 0
		for i < len(raw) && !strings.ContainsRune("=:\t \f", rune(raw[i])) {
			if raw[i] == '\\' && i+1 < len(raw) {
				i++
			}
			i++
		}
		key, value := raw[:i], strings.TrimLeft(raw[i:], " \t\f")
		if len(value) > 0 && (value[0] == '=' || value[0] == ':') {
			value = strings.TrimLeft(value[1:], " \t\f")
		}
		key, err := javaUnescape(key)
		if err != nil {
			return nil, err
		}
		value, err = javaUnescape(value)
		if err != nil {
			return nil, err
		}
		props[key] = value
	}
	if continuing {
		return nil, Errorf(KindConfig, "client_config ends in an unfinished continuation")
	}
	return props, nil
}

func javaUnescape(value string) (string, error) {
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch == '\\' && i+1 < len(value) {
			i++
			ch = value[i]
			switch ch {
			case 'n':
				ch = '\n'
			case 'r':
				ch = '\r'
			case 't':
				ch = '\t'
			case 'f':
				ch = '\f'
			case 'u':
				r := rune(0)
				if i+4 < len(value) {
					n, err := strconv.ParseUint(value[i+1:i+5], 16, 16)
					if err == nil {
						r, i = rune(n), i+4
						if i+6 < len(value) && utf16.IsSurrogate(r) && value[i+1:i+3] == "\\u" {
							low, err := strconv.ParseUint(value[i+3:i+7], 16, 16)
							if err == nil {
								r, i = utf16.DecodeRune(r, rune(low)), i+6
							}
						}
						out.WriteRune(r)
						continue
					}
				}
				return "", Errorf(KindConfig, "client_config contains an invalid Unicode escape")
			}
		}
		out.WriteByte(ch)
	}
	return out.String(), nil
}

var jaasPrefix = regexp.MustCompile("^([A-Za-z0-9_.]+)[[:space:]]+required[[:space:]]+")
var jaasOption = regexp.MustCompile("^(username|password)[[:space:]]*=[[:space:]]*\"((?:[^\"\\\\]|\\\\.)*)\"")

func kafkaJAAS(value string) (module, user, pass string, err error) {
	value = strings.TrimSpace(value)
	prefix := jaasPrefix.FindStringSubmatch(value)
	bad := Errorf(KindConfig, "client_config contains an unsupported JAAS stanza")
	if prefix == nil {
		return "", "", "", bad
	}
	values := make(map[string]string)
	remaining, ok := strings.CutSuffix(strings.TrimSpace(value[len(prefix[0]):]), ";")
	if !ok {
		return "", "", "", bad
	}
	for remaining = strings.TrimSpace(remaining); remaining != ""; remaining = strings.TrimSpace(remaining) {
		fields := jaasOption.FindStringSubmatch(remaining)
		if fields == nil {
			return "", "", "", bad
		}
		if _, exists := values[fields[1]]; exists {
			return "", "", "", bad
		}
		decoded, err := javaUnescape(fields[2])
		if err != nil {
			return "", "", "", bad
		}
		values[fields[1]] = decoded
		remaining = remaining[len(fields[0]):]
	}
	if len(values) != 2 {
		return "", "", "", bad
	}
	return prefix[1], values["username"], values["password"], nil
}

