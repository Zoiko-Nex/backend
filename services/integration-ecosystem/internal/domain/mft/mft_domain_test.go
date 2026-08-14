package mft

import (
	"testing"
)

func TestSanitizeCSVCell(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"=SUM(A1:A10)", "'=SUM(A1:A10)"},
		{"+100", "'+100"},
		{"-50", "'-50"},
		{"@cmd", "'@cmd"},
		{"Normal Text", "Normal Text"},
		{"", ""},
	}

	for _, tt := range tests {
		got := SanitizeCSVCell(tt.input)
		if got != tt.expected {
			t.Errorf("SanitizeCSVCell(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

func TestCheckXXEProtection(t *testing.T) {
	validXML := `<request><item>test</item></request>`
	xxeXML := `<!DOCTYPE foo [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><foo>&xxe;</foo>`

	if err := CheckXXEProtection(validXML); err != nil {
		t.Errorf("CheckXXEProtection(validXML) unexpectedly failed: %v", err)
	}

	if err := CheckXXEProtection(xxeXML); err == nil {
		t.Errorf("CheckXXEProtection(xxeXML) expected error for XXE payload, got nil")
	}
}

func TestCheckDecompressionRatio(t *testing.T) {
	err := CheckDecompressionRatio(10, 2000, 100) // 200:1 ratio > 100:1 max
	if err == nil {
		t.Errorf("CheckDecompressionRatio expected error for decompression bomb, got nil")
	}

	errOk := CheckDecompressionRatio(10, 500, 100) // 50:1 ratio <= 100:1 max
	if errOk != nil {
		t.Errorf("CheckDecompressionRatio unexpectedly failed: %v", errOk)
	}
}
