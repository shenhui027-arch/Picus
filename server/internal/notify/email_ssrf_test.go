package notify

import (
	"context"
	"errors"
	"testing"
)

func TestSendEmailBlocksMetadataAndUnspecifiedAddresses(t *testing.T) {
	cases := []struct {
		host     string
		security string
	}{
		{"169.254.169.254", "none"},
		{"169.254.169.254", "tls"},
		{"100.100.100.200", "none"},
		{"100.100.100.200", "tls"},
		{"0.0.0.0", "none"},
		{"0.0.0.0", "tls"},
		{"::", "none"},
		{"fe80::1", "none"},
	}
	for _, tc := range cases {
		t.Run(tc.host+"_"+tc.security, func(t *testing.T) {
			err := sendEmail(context.Background(), emailSettings{
				Host:       tc.host,
				Port:       25,
				Security:   tc.security,
				From:       "alerts@example.com",
				Recipients: []string{"ops@example.com"},
			}, "", "ops@example.com", mailMessage{
				Subject: "test",
				Text:    "hello",
				HTML:    "<p>hello</p>",
			})
			if err == nil {
				t.Fatalf("expected SSRF block for %s (%s), got nil", tc.host, tc.security)
			}
			var failure *DeliveryFailure
			if !errors.As(err, &failure) {
				t.Fatalf("expected *DeliveryFailure, got %T: %v", err, err)
			}
			if failure.Code != "notify.delivery_smtp_failed" || failure.Params["stage"] != "connect" {
				t.Fatalf("unexpected delivery failure: %+v", failure)
			}
		})
	}
}
