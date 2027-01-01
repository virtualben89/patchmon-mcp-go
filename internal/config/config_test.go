package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func set(t *testing.T, kv map[string]string) {
	t.Helper()
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		if strings.HasPrefix(k, "PATCHMON_") || strings.HasPrefix(k, "MCP_") {
			t.Setenv(k, "")
		}
	}
	base := map[string]string{"PATCHMON_URL": "https://patchmon.example.com/", "PATCHMON_TOKEN_KEY": "k", "PATCHMON_TOKEN_SECRET": "s"}
	for k, v := range kv {
		base[k] = v
	}
	for k, v := range base {
		t.Setenv(k, v)
	}
}

const tok = "0123456789abcdef0123"

func TestDefaultsAreReadOnly(t *testing.T) {
	set(t, nil)
	c, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !c.ReadOnly || c.AllowDelete || c.DryRun || c.Transport != "stdio" || c.URL != "https://patchmon.example.com" {
		t.Fatalf("%+v", c)
	}
}

func TestDeleteNeedsBothSwitches(t *testing.T) {
	set(t, map[string]string{"PATCHMON_READ_ONLY": "false", "PATCHMON_ALLOW_DELETE": "true"})
	if c, err := Load(nil); err != nil || !c.AllowDelete {
		t.Fatal(c, err)
	}
	set(t, map[string]string{"PATCHMON_READ_ONLY": "false"})
	if c, err := Load(nil); err != nil || c.AllowDelete {
		t.Fatal(c, err)
	}
}

func TestSecretFiles(t *testing.T) {
	f := filepath.Join(t.TempDir(), "s")
	if err := os.WriteFile(f, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	set(t, map[string]string{"PATCHMON_TOKEN_SECRET": "", "PATCHMON_TOKEN_SECRET_FILE": f})
	if c, err := Load(nil); err != nil || c.TokenSecret != "from-file" {
		t.Fatal(err)
	}
}

func TestRejected(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	http := func(extra map[string]string) map[string]string {
		m := map[string]string{"MCP_TRANSPORT": "http", "MCP_AUTH_TOKEN": tok}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"delete while read-only by default": {map[string]string{"PATCHMON_ALLOW_DELETE": "true"}, "PATCHMON_READ_ONLY"},
		"bad bool fails closed":             {map[string]string{"PATCHMON_READ_ONLY": "off"}, "PATCHMON_READ_ONLY"},
		"bad dry run":                       {map[string]string{"PATCHMON_DRY_RUN": "yes please"}, "PATCHMON_DRY_RUN"},
		"no url":                            {map[string]string{"PATCHMON_URL": ""}, "PATCHMON_URL"},
		"url scheme":                        {map[string]string{"PATCHMON_URL": "ftp://x"}, "PATCHMON_URL"},
		"url userinfo":                      {map[string]string{"PATCHMON_URL": "https://u:" + "hunter2" + "@x"}, "PATCHMON_URL"},
		"url query":                         {map[string]string{"PATCHMON_URL": "https://x?a=1"}, "PATCHMON_URL"},
		"no key":                            {map[string]string{"PATCHMON_TOKEN_KEY": ""}, "PATCHMON_TOKEN_KEY"},
		"key with colon":                    {map[string]string{"PATCHMON_TOKEN_KEY": "a:b"}, "PATCHMON_TOKEN_KEY"},
		"empty secret file":                 {map[string]string{"PATCHMON_TOKEN_SECRET_FILE": empty}, "PATCHMON_TOKEN_SECRET_FILE"},
		"empty auth token file":             {map[string]string{"MCP_AUTH_TOKEN_FILE": empty, "MCP_TRANSPORT": "http", "MCP_ALLOW_NO_AUTH": "true", "MCP_HTTP_ADDR": "127.0.0.1:1"}, "MCP_AUTH_TOKEN_FILE"},
		"timeout":                           {map[string]string{"PATCHMON_TIMEOUT": "0"}, "PATCHMON_TIMEOUT"},
		"http without token":                {map[string]string{"MCP_TRANSPORT": "http"}, "MCP_AUTH_TOKEN"},
		"short token":                       {http(map[string]string{"MCP_AUTH_TOKEN": "short"}), "16 characters"},
		"no auth on all interfaces":         {map[string]string{"MCP_TRANSPORT": "http", "MCP_ALLOW_NO_AUTH": "true"}, "loopback"},
		"no auth with delete":               {map[string]string{"MCP_TRANSPORT": "http", "MCP_ALLOW_NO_AUTH": "true", "MCP_HTTP_ADDR": "127.0.0.1:1", "PATCHMON_READ_ONLY": "false", "PATCHMON_ALLOW_DELETE": "true"}, "MCP_AUTH_TOKEN"},
		"path collision":                    {http(map[string]string{"MCP_HTTP_PATH": "/healthz"}), "MCP_HTTP_PATH"},
		"unknown transport":                 {map[string]string{"MCP_TRANSPORT": "ws"}, "transport"},
	} {
		t.Run(name, func(t *testing.T) {
			set(t, tc.env)
			_, err := Load(nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("secret in error: %v", err)
			}
		})
	}
}
