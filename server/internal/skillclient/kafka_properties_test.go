package skillclient

import (
	"crypto/tls"
	"strings"
	"testing"
)

func TestKafkaPropertiesAndJAAS(t *testing.T) {
	config := "! comment\nsecurity.protocol: SASL_SSL\nsasl.mechanism=SCRAM-SHA-256\n" +
		"sasl.jaas.config=org.apache.kafka.common.security.scram.ScramLoginModule required \\\n" +
		" username=\"u\\u0031\" password=\"p\\\\\\\"w\";\n" +
		"ssl.truststore.type=PEM\nssl.truststore.location=/client/ca\nssl.truststore.password=ignored\n" +
		"ssl.endpoint.identification.algorithm=\nssl.enabled.protocols=TLSv1.2,TLSv1.3\nretries=4\n"
	target := &Target{ClientConfig: []byte(config), ReadFile: func(name string) ([]byte, error) {
		if name != "/client/ca" {
			t.Fatalf("unexpected truststore %q", name)
		}
		return []byte("CA"), nil
	}}
	got, err := kafkaProperties(target)
	if err != nil {
		t.Fatal(err)
	}
	if got.sasl == nil || got.sasl.Name() != "SCRAM-SHA-256" || !got.chainOnly || got.mode != "verify" ||
		got.minVersion != tls.VersionTLS12 || got.maxVersion != tls.VersionTLS13 || string(got.ca) != "CA" ||
		len(target.Secrets()) != 2 || target.Secrets()[0] != "p\"w" {
		t.Fatal("unexpected Kafka settings")
	}
	values, err := javaProperties("x : a\\n\\t\\\\\\u4e2d\\uD83D\\uDE00\n")
	if err != nil || values["x"] != "a\n\t\\中😀" {
		t.Errorf("Java escapes: %q %v", values["x"], err)
	}
}

func TestKafkaPropertiesRefusesUnsupportedValues(t *testing.T) {
	for _, tc := range []struct{ config, want string }{
		{"bootstrap.servers=do-not-print", "bootstrap.servers"},
		{"ssl.truststore.type=JKS", "convert it to PEM"},
		{"sasl.mechanism=GSSAPI", "GSSAPI"},
		{"ssl.protocol=TLSv1.1", "TLSv1.2"},
		{"ssl.key.password=do-not-print", "decrypt the key"},
		{"security.protocol=SASL_SSL\nsasl.jaas.config=org.apache.kafka.common.security.scram.ScramLoginModule required username=\"u\" password=\"do-not-print\";", "does not match"},
	} {
		_, err := kafkaProperties(&Target{ClientConfig: []byte(tc.config)})
		requireKind(t, err, KindConfig)
		if strings.Contains(err.Error(), "do-not-print") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("unexpected diagnostic: %v", err)
		}
	}
	_, err := kafkaProperties(&Target{Username: "u"})
	requireKind(t, err, KindConfig)
}

