package providerhttp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestRedactRemovesCredentialsButKeepsTheCause(t *testing.T) {
	cause := fmt.Errorf(`could not dial "wss://user:pa55word@connect.test/cdp?apiKey=KEY-123&x=1": %w {"connect_token":"tok-9","password": "hunter22"} a/b+c`, context.Canceled)
	err := Redact(cause, "a/b+c")
	for _, secret := range []string{"pa55word", "KEY-123", "tok-9", "hunter22", "a/b+c"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("%s kept in %s", secret, err)
		}
	}
	if !strings.Contains(err.Error(), "wss://connect.test/cdp") || !errors.Is(err, context.Canceled) || errors.Unwrap(err) != nil {
		t.Fatalf("lost diagnostics or exposed the cause: %v", err)
	}
	if plain := errors.New("quota exceeded"); Redact(plain, "a/b+c") != plain {
		t.Fatal("safe error was replaced")
	}
}

func TestProxySecretsFindsNestedCredentials(t *testing.T) {
	got := strings.Join(ProxySecrets("http://u:p1@h", []any{map[string]any{"username": "name", "password": "p2"}}), ",")
	for _, want := range []string{"p1", "p2", "name"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
}
