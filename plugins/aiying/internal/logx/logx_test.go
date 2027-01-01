package logx

import (
	"bytes"
	"strings"
	"testing"
)

func TestIsSensitiveKeyCoverage(t *testing.T) {
	sensitive := []string{
		"tg_api_hash",
		"api_hash",
		"apihash",
		"api-hash",
		"tg_session_string",
		"session_string",
		"session-string",
		"sessionstring",
		"session",
		"tg_proxy_url",
		"proxy_url",
		"proxyurl",
		"cloud115_cookie",
		"fbz_admin_api_token",
		"X-FBZ-Plugin-Token",
		"access_code",
		"accessCode",
	}
	for _, key := range sensitive {
		if !IsSensitiveKey(key) {
			t.Errorf("expected IsSensitiveKey(%q) == true", key)
		}
	}
	for _, key := range []string{"", "error_key", "library_id", "tmdb_id"} {
		if IsSensitiveKey(key) {
			t.Errorf("expected IsSensitiveKey(%q) == false", key)
		}
	}
}

func TestRedactInlineSecretsAndUpstreamExcerpt(t *testing.T) {
	gogramSess := "1BvX" + strings.Repeat("AbCdEf0123456789_-", 3)
	cases := []struct {
		name   string
		input  string
		secret string
	}{
		{
			name:   "json quoted api_hash",
			input:  `{"tg_api_hash": "deadbeef1234567890abcdef", "ok": true}`,
			secret: "deadbeef1234567890abcdef",
		},
		{
			name:   "escaped json api_hash",
			input:  `{\"tg_api_hash\": \"escapedHashSecret999\"}`,
			secret: "escapedHashSecret999",
		},
		{
			name:   "single quoted api_hash",
			input:  `{'api-hash': 'singleHashSecret888'}`,
			secret: "singleHashSecret888",
		},
		{
			name:   "kv api_hash",
			input:  `tg_api_hash=kvHashSecret777 other=ok`,
			secret: "kvHashSecret777",
		},
		{
			name:   "gogram session token",
			input:  "failed loading " + gogramSess + " from config",
			secret: gogramSess,
		},
		{
			name:   "empty username http proxy url",
			input:  "dial http://:mysecretpass@127.0.0.1:8080 failed",
			secret: "mysecretpass",
		},
		{
			name:   "empty username socks5 proxy url",
			input:  "dial socks5://:sockssecret99@127.0.0.1:1080 failed",
			secret: "sockssecret99",
		},
		{
			name:   "named user proxy url redacts both user and pass",
			input:  "dial http://alice:bobpass@127.0.0.1:8080 failed",
			secret: "alice",
		},
		{
			name:   "user-only proxy url redacts userinfo",
			input:  "dial http://onlyuser@127.0.0.1:8080 failed",
			secret: "onlyuser",
		},
		{
			name:   "accessCode inline json",
			input:  `{"accessCode": "xy99", "access_code": "zz88"}`,
			secret: "xy99",
		},
		{
			name:   "cloud115 cookie kv",
			input:  "cloud115_cookie=UID=1_A1_1; CID=secretcid; SEID=secretseid",
			secret: "secretseid",
		},
		{
			name:   "fbz admin token and plugin token",
			input:  "fbz_admin_api_token=adminTok123 X-FBZ-Plugin-Token: pluginTok456",
			secret: "adminTok123",
		},
		{
			name:   "plugin token header",
			input:  "X-FBZ-Plugin-Token: pluginTok456",
			secret: "pluginTok456",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := RedactInlineSecrets(tc.input)
			if strings.Contains(out, tc.secret) {
				t.Fatalf("RedactInlineSecrets leaked %q in %q", tc.secret, out)
			}
			if !strings.Contains(out, RedactedValue) {
				t.Fatalf("expected %q marker in %q", RedactedValue, out)
			}
		})
	}

	// UpstreamExcerpt redacts api_hash and gogram session too.
	excerpt := UpstreamExcerpt("err tg_api_hash: rawHash123456\nsession "+gogramSess, 200)
	if strings.Contains(excerpt, "rawHash123456") || strings.Contains(excerpt, gogramSess) {
		t.Fatalf("UpstreamExcerpt leaked secret: %q", excerpt)
	}
}

func TestRedactingHandlerMasksStructuredAttrs(t *testing.T) {
	var buf bytes.Buffer
	logger := New(Options{Writer: &buf, Format: "json"})
	logger.Info("config loaded",
		"tg_api_hash", "hash-secret-val",
		"tg_session_string", "1BvX"+strings.Repeat("Z", 40),
		"tg_proxy_url", "http://:proxypass@127.0.0.1:8080",
		"cloud115_cookie", "UID=1; CID=2; SEID=3",
		"fbz_admin_api_token", "admin-tok-val",
		"X-FBZ-Plugin-Token", "plugin-tok-val",
		"accessCode", "secret-code-1",
		"access_code", "secret-code-2",
		"nested", map[string]any{
			"api_hash":       "nested-hash-val",
			"session_string": "nested-sess-val",
			"proxy_url":      "socks5://:nestedpass@127.0.0.1:1080",
		},
	)
	out := buf.String()
	for _, leak := range []string{
		"hash-secret-val",
		"1BvX" + strings.Repeat("Z", 40),
		"proxypass",
		"SEID=3",
		"admin-tok-val",
		"plugin-tok-val",
		"secret-code-1",
		"secret-code-2",
		"nested-hash-val",
		"nested-sess-val",
		"nestedpass",
	} {
		if strings.Contains(out, leak) {
			t.Fatalf("structured log leaked %q: %s", leak, out)
		}
	}
}
