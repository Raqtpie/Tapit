package display

import (
	"strings"
	"testing"
)

func TestOrdinaryLogLines(t *testing.T) {
	hash := strings.Repeat("12abcdef", 5)
	for _, line := range []string{
		hash, strings.ToUpper(hash), strings.Repeat("abc123de", 8), "git log --oneline " + hash,
		"ok  example.org/v2/integration/public/tokenizer  0.17s",
		"workspace/v3/components/module2/feature/src/users/Check.tsx:20:6",
		"test run aaaaaaaa-1111-2222-aaaa-bbbbbbbbbbbb",
		"src/auth/token.go: build passed, 312 tokens processed",
		"Password validation succeeded. No credentials found.",
		"process.env.NODE_ENV", "https://example.invalid/users/source",
		"POST /api/v1/services/ui 200 OK", "2026-12-24T12:00:00Z task-repo-build-12345",
		`C:\work\src\main.go:20: error`, "/work/build/source.go:7: warning",
	} {
		if got := Output(line); got != line {
			t.Errorf("lost %q", line)
		}
	}
	for _, name := range []string{"src/auth/token.go", "src/env.ts", "v3/long-workspace-directory-name/src/check.py", "lib/" + hash + "/source.h"} {
		if !SafePath(name) {
			t.Errorf("unexpectedly blocked %q", name)
		}
	}
}

func TestMaskOnlyAffectedLines(t *testing.T) {
	hash := strings.Repeat("12abcdef", 5)
	for _, secret := range []string{
		"password = synthetic", "Authorization: Bearer synthetic", "ApiKey='synthetic'",
		"access_token=" + hash, `{"client_secret":"synthetic"}`, "Cookie: session=synthetic",
		"ghp_synthetic12345", "sk-proj-synthetic12345", "https://user:synthetic@example.invalid/",
		"../private/file", "keys/id_ed25519", "cat .env.local", "a/client.pem",
	} {
		s := "start\r\n" + secret + "\r\n" + hash + "\nfinished"
		want := "start\r\n[redacted]\r\n" + hash + "\nfinished"
		if got := Output(s); got != want || Output(got) != got || SafeText(s) {
			t.Errorf("wrong excerpt for %q", secret)
		}
	}
	for original, want := range map[string]string{
		"/Users/example/src/app.go:1":   "[home]/src/app.go:1",
		"at /home/example/src/file:10":  "at [home]/src/file:10",
		`C:\Users\example\repo\file.ts`: `[home]\repo\file.ts`,
	} {
		if got := Output(original); got != want || Output(got) != got {
			t.Errorf("bad path masking %q -> %q", original, got)
		}
	}
}

func TestPrivateEnvelopesAndMultilineValues(t *testing.T) {
	for _, s := range []string{
		"<thinking>\nsynthetic\n</thinking>", "<|analysis|>synthetic", "<USER_REQUEST>synthetic",
		`{"type":"tool_use","id":"synthetic"}`, `{"type":"redacted_thinking","content":"synthetic"}`,
		`{"toolCall":{"args":{"input":"synthetic"}}}`, `{"commandLine":"synthetic"}`,
		"raw_args: synthetic", "argumentsJson: synthetic", "reasoning_content=synthetic", "thinkingSignature: synthetic",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nsynthetic\n-----END OPENSSH PRIVATE KEY-----",
		"api_key:\n  synthetic", "password = 'first\nsynthetic'", "token: |\n  synthetic",
	} {
		if got := Output("ok\n" + s + "\nend"); got != "" {
			t.Errorf("private or ambiguous sample accepted for %q", s)
		}
	}
}

func TestProtectedFilesHaveNoAutomaticPreview(t *testing.T) {
	for _, name := range []string{".env.local", ".ssh/config", ".azure/tokens", ".docker/data", ".aws/config", ".kube/config",
		".git/config", ".claude/help", ".tapit/home", ".gnupg/data", ".npmrc", ".pypirc", ".netrc", "Keychains/item",
		"Cookies", "Login Data", "auth.json", "credentials.db", "id_rsa", "id_ecdsa", "id_ed25519", "key.pem", "file.KEY", "item.keychain-db"} {
		if !PrivateFile("/work/"+name) || SafePath("work/"+name) {
			t.Errorf("unprotected file %q", name)
		}
	}
	for _, name := range []string{"config/token.json", "secrets.json", "cache.db", ".codex/config.toml"} {
		if PrivateFile("/work/"+name) || SafePath("work/"+name) {
			t.Errorf("preview policy changed download filter for %q", name)
		}
	}
}

func TestCommandToolSpelling(t *testing.T) {
	for _, name := range []string{"printenv", "/usr/bin/printenv", "C:\\bin\\printenv.exe", "/usr/bin/curl https://example.org"} {
		if Command(name) != "" {
			t.Fatalf("unexpected private tool excerpt for %s", name)
		}
	}
	if s := "/usr/bin/git log --oneline"; Command(s) != s {
		t.Fatal("ordinary tool path lost")
	}
}
