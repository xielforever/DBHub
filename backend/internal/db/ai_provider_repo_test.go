package db

import (
	"errors"
	"testing"
)

func TestValidateAIProviderInput(t *testing.T) {
	base := AIProviderInput{
		ID: "deepseek", Label: "DeepSeek", BaseURL: "https://api.deepseek.com/v1",
		Model: "deepseek-flash", APIKey: "sk-test", TimeoutSeconds: 60, MaxTokens: 2000,
	}
	if err := validateAIProviderInput(normalizeAIProviderInput(base), true); err != nil {
		t.Fatalf("valid input rejected: %v", err)
	}

	cases := map[string]AIProviderInput{
		"http-endpoint":   {ID: "x", Label: "x", BaseURL: "http://api.example.com", Model: "m", APIKey: "k"},
		"credentials":     {ID: "x", Label: "x", BaseURL: "https://user:pass@api.example.com", Model: "m", APIKey: "k"},
		"query-string":    {ID: "x", Label: "x", BaseURL: "https://api.example.com?x=1", Model: "m", APIKey: "k"},
		"loopback":        {ID: "x", Label: "x", BaseURL: "https://127.0.0.1", Model: "m", APIKey: "k"},
		"metadata":        {ID: "x", Label: "x", BaseURL: "https://169.254.169.254", Model: "m", APIKey: "k"},
		"bad-id":          {ID: "Bad_ID", Label: "x", BaseURL: "https://api.example.com", Model: "m", APIKey: "k"},
		"missing-key":     {ID: "x", Label: "x", BaseURL: "https://api.example.com", Model: "m"},
		"timeout-too-low": {ID: "x", Label: "x", BaseURL: "https://api.example.com", Model: "m", APIKey: "k", TimeoutSeconds: 1},
	}
	for name, in := range cases {
		if err := validateAIProviderInput(normalizeAIProviderInput(in), true); err == nil {
			t.Fatalf("%s: expected validation error", name)
		}
	}
}

func TestMaskSecret(t *testing.T) {
	if got := maskSecret("sk-1234567890"); got != "••••7890" {
		t.Fatalf("unexpected mask: %q", got)
	}
	if got := maskSecret("abc"); got != "••••" {
		t.Fatalf("short secret should be fully masked: %q", got)
	}
}

func TestAIProviderErrorsAreDistinct(t *testing.T) {
	if errors.Is(ErrAIProviderNotFound, ErrAIProviderVersion) {
		t.Fatal("provider errors must be distinguishable")
	}
}
