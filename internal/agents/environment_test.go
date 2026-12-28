package agents

import (
	"maps"
	"strings"
	"testing"
)

func TestLaunchEnv(t *testing.T) {
	t.Setenv("ALL_PROXY", "http://not-an-input.invalid:1234")
	if env, err := ParseLaunchEnv(nil); err != nil || len(env) > 0 {
		t.Fatal("unexpected implicit environment")
	}
	args := []string{"TZ=Asia/Shanghai", "HTTP_PROXY=http://127.0.0.1:7890", "HTTPS_PROXY=https://[::1]:443/", "ALL_PROXY=socks5://proxy.example:1080", "NO_PROXY=localhost,127.0.0.1,::1,*.example.org,.private,10.0.0.0/8,[::1]:7890,local:443"}
	env, err := ParseLaunchEnv(args)
	if err != nil {
		t.Fatal(err)
	}
	want := LaunchEnv{}
	for _, s := range args {
		k, v, _ := strings.Cut(s, "=")
		want[k] = v
	}
	if !maps.Equal(env, want) {
		t.Error("changed a requested value")
	}
	for _, arg := range []string{"TZ=UTC", "TZ=Etc/GMT+3", "NO_PROXY=*", "NO_PROXY=localhost, ::1, 2001:db8::/32", "ALL_PROXY=socks5h://[::1]:1080"} {
		if _, err := ParseLaunchEnv([]string{arg}); err != nil {
			t.Errorf("%s: %v", arg, err)
		}
	}
}

func TestLaunchEnvRejectsInvalidAndSecretValues(t *testing.T) {
	const marker = "ONLY_FOR_VALIDATION"
	for _, arg := range []string{
		"", "ALL_PROXY", "TZ=", "=x", "TZ=../UTC", "TZ=/etc/localtime", "TZ=Earth/Invalid", "TZ=Local", "tz=UTC", "TZ=UTC\nX=bad", "TZ=A\x00B",
		"API_KEY=" + marker, "CODEX_APP_SERVER_WS_URL=" + marker, "HOME=/private/tmp", "DYLD_INSERT_LIBRARIES=x", "PATH=/tmp", "CODEX_HOME=x",
		"HTTP_PROXY=http://user:" + marker + "@example.invalid", "HTTPS_PROXY=http://" + marker + "@localhost",
		"HTTP_PROXY=http://@localhost", "ALL_PROXY=http://localhost/path", "HTTP_PROXY=127.0.0.1:7890", "HTTP_PROXY=http://", "ALL_PROXY=file:///etc/foo", "ALL_PROXY=http://localhost?key=" + marker,
		"HTTP_PROXY=http://localhost#" + marker, "HTTP_PROXY=http://%40localhost", "ALL_PROXY=http://[::1]:0", "HTTPS_PROXY=https://host:65536", "ALL_PROXY=socks5://host:", "HTTP_PROXY=http://test/../",
		"NO_PROXY=host,,other", "NO_PROXY=http://host", "NO_PROXY=user:" + marker + "@localhost", "NO_PROXY=host;echo", "NO_PROXY=127.0.0.1/33", "NO_PROXY=host:abc", "NO_PROXY=" + strings.Repeat("a", 8193),
	} {
		env, err := ParseLaunchEnv([]string{"HTTPS_PROXY=https://safe.example", arg})
		if err == nil || env != nil {
			t.Errorf("accepted test input %q", arg[:min(48, len(arg))])
			continue
		}
		if strings.Contains(err.Error(), marker) {
			t.Fatal("leaked value in diagnostic")
		}
		if name, v, ok := strings.Cut(arg, "="); ok {
			if (LaunchEnv{name: v}).Validate() == nil {
				t.Errorf("unsafe saved value for %q", name)
			}
		}
	}
	if _, err := ParseLaunchEnv([]string{"TZ=UTC", "TZ=UTC"}); err == nil {
		t.Error("duplicate key accepted")
	}
}
