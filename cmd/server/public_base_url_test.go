package main

import (
	"context"
	"strings"
	"testing"
)

func TestServeRejectsInvalidPublicBaseURLFlagAndEnv(t *testing.T) {
	err := serve(context.Background(), []string{"-public-base-url", "https://atoms.example.com?preview=1"})
	if err == nil || !strings.Contains(err.Error(), "public-base-url") {
		t.Fatalf("expected fail-fast error for invalid -public-base-url, got %v", err)
	}

	t.Setenv("PUBLIC_BASE_URL", "ftp://atoms.example.com")
	err = serve(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "public-base-url") {
		t.Fatalf("expected fail-fast error for invalid PUBLIC_BASE_URL, got %v", err)
	}
}
