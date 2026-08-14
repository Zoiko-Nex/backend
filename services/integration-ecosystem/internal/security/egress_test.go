package security

import (
	"testing"
)

func TestEgressValidator_ValidateTarget(t *testing.T) {
	validator := NewEgressValidator([]string{"internal-vault.service.local"})

	tests := []struct {
		name      string
		targetURL string
		wantErr   bool
	}{
		{
			name:      "Valid Public HTTPS Target",
			targetURL: "https://api.stripe.com/v1/charges",
			wantErr:   false,
		},
		{
			name:      "Loopback IP 127.0.0.1 (SSRF Forbidden)",
			targetURL: "http://127.0.0.1:8080/internal/metrics",
			wantErr:   true,
		},
		{
			name:      "AWS Metadata IP 169.254.169.254 (SSRF Forbidden)",
			targetURL: "http://169.254.169.254/latest/meta-data/",
			wantErr:   true,
		},
		{
			name:      "Private RFC1918 10.0.0.1 (SSRF Forbidden)",
			targetURL: "http://10.0.0.1/admin",
			wantErr:   true,
		},
		{
			name:      "Allowed Private Host Exception",
			targetURL: "http://internal-vault.service.local/v1/secrets",
			wantErr:   false,
		},
		{
			name:      "Unsupported Scheme (ftp)",
			targetURL: "ftp://example.com/file",
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validator.ValidateTarget(tt.targetURL)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateTarget(%s) error = %v, wantErr %v", tt.targetURL, err, tt.wantErr)
			}
		})
	}
}
