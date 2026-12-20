package vault

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/helmfile/vals/pkg/config"
	"github.com/helmfile/vals/pkg/log"
)

// fakeVault is a minimal Vault HTTP stub that counts KV-version preflights and
// secret reads so tests can assert how many API calls (and therefore token
// uses) a provider makes.
type fakeVault struct {
	server *httptest.Server
	data   map[string]any

	mountPath string
	version   string // "1" or "2"

	preflights atomic.Int64
	reads      atomic.Int64
}

func newFakeVault(t *testing.T, mountPath, version string, data map[string]any) *fakeVault {
	t.Helper()
	fv := &fakeVault{mountPath: mountPath, version: version, data: data}
	fv.server = httptest.NewServer(http.HandlerFunc(fv.handle))
	t.Cleanup(fv.server.Close)
	return fv
}

func (fv *fakeVault) handle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)

	if strings.HasPrefix(r.URL.Path, "/v1/sys/internal/ui/mounts/") {
		fv.preflights.Add(1)
		_ = enc.Encode(map[string]any{
			"data": map[string]any{
				"path":    fv.mountPath,
				"options": map[string]any{"version": fv.version},
			},
		})
		return
	}

	// Anything else is a secret read. KV v2 nests the payload under data.data.
	fv.reads.Add(1)
	payload := fv.data
	if fv.version == "2" {
		payload = map[string]any{"data": fv.data}
	}
	_ = enc.Encode(map[string]any{"data": payload})
}

func newTestProvider(t *testing.T, addr string) *provider {
	t.Helper()
	// Avoid picking up a developer's real token file/agent during tests.
	t.Setenv("VAULT_TOKEN", "test-token")
	cfg := config.MapConfig{M: map[string]any{
		"address":     addr,
		"auth_method": "token",
		"token_env":   "VAULT_TOKEN",
	}}
	return New(log.New(log.Config{Output: nil}), cfg)
}

// TestGetStringMap_ConcurrentDedup asserts that a burst of concurrent callers
// for the same path collapses to a single preflight and a single read, which is
// the whole point of the singleflight wiring (#1204).
func TestGetStringMap_ConcurrentDedup(t *testing.T) {
	fv := newFakeVault(t, "secret/", "2", map[string]any{"foo": "bar"})
	p := newTestProvider(t, fv.server.URL)

	const n = 20
	var wg sync.WaitGroup
	errs := make([]error, n)
	results := make([]map[string]any, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = p.GetStringMap("secret/myapp")
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d failed: %v", i, err)
		}
		if results[i]["foo"] != "bar" {
			t.Fatalf("caller %d got %v, want foo=bar", i, results[i])
		}
	}

	if got := fv.preflights.Load(); got != 1 {
		t.Errorf("preflights = %d, want 1", got)
	}
	if got := fv.reads.Load(); got != 1 {
		t.Errorf("reads = %d, want 1", got)
	}
}

// TestGetStringMap_ReturnsIndependentCopies guards against returning the shared
// singleflight map by reference: mutating one caller's result must not leak into
// another read.
func TestGetStringMap_ReturnsIndependentCopies(t *testing.T) {
	fv := newFakeVault(t, "secret/", "2", map[string]any{"foo": "bar"})
	p := newTestProvider(t, fv.server.URL)

	first, err := p.GetStringMap("secret/myapp")
	if err != nil {
		t.Fatal(err)
	}
	first["foo"] = "mutated"

	second, err := p.GetStringMap("secret/myapp")
	if err != nil {
		t.Fatal(err)
	}
	if second["foo"] != "bar" {
		t.Errorf("second read returned mutated value %q, want bar", second["foo"])
	}
}

// TestPreflightCachedPerMount asserts that sibling secrets under the same mount
// reuse a single KV-version preflight, while each read still hits Vault (no
// stale secret caching).
func TestPreflightCachedPerMount(t *testing.T) {
	fv := newFakeVault(t, "secret/", "2", map[string]any{"foo": "bar"})
	p := newTestProvider(t, fv.server.URL)

	if _, err := p.GetStringMap("secret/app1"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.GetStringMap("secret/app2"); err != nil {
		t.Fatal(err)
	}

	if got := fv.preflights.Load(); got != 1 {
		t.Errorf("preflights = %d, want 1 (one per mount)", got)
	}
	if got := fv.reads.Load(); got != 2 {
		t.Errorf("reads = %d, want 2 (reads are not cached)", got)
	}
}

// TestLookupKVVersion_SiblingMountPrefix locks in the segment-safe prefix match:
// a cached mount must serve its own children and root but never a textually
// prefixed but distinct mount (secret/ vs secretv2/).
func TestLookupKVVersion_SiblingMountPrefix(t *testing.T) {
	p := newTestProvider(t, "http://127.0.0.1:8200")
	p.kvVersionCache["secret/"] = kvVersionResult{mountPath: "secret/", v2: true}

	cases := []struct {
		key      string
		describe string
		wantOK   bool
		wantV2   bool
	}{
		{"secret/app", "child of mount", true, true},
		{"secret", "mount root", true, true},
		{"secretv2/app", "distinct mount sharing textual prefix", false, false},
		{"other/app", "unrelated mount", false, false},
	}
	for _, tc := range cases {
		res, ok := p.lookupKVVersion(tc.key)
		if ok != tc.wantOK {
			t.Errorf("%s: lookupKVVersion(%q) ok = %v, want %v", tc.describe, tc.key, ok, tc.wantOK)
			continue
		}
		if ok && res.v2 != tc.wantV2 {
			t.Errorf("%s: lookupKVVersion(%q) v2 = %v, want %v", tc.describe, tc.key, res.v2, tc.wantV2)
		}
	}
}

// TestPreflightNormalizesMountWithoutSlash proves the cache key is normalized to
// a trailing slash on insert: a mount reported without one still lets sibling
// secrets reuse a single preflight via the segment-safe prefix match.
func TestPreflightNormalizesMountWithoutSlash(t *testing.T) {
	fv := newFakeVault(t, "secret", "2", map[string]any{"foo": "bar"})
	p := newTestProvider(t, fv.server.URL)

	if _, err := p.GetStringMap("secret/app1"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.GetStringMap("secret/app2"); err != nil {
		t.Fatal(err)
	}

	if got := fv.preflights.Load(); got != 1 {
		t.Errorf("preflights = %d, want 1 (mount normalized to trailing slash)", got)
	}
}

func TestGetString(t *testing.T) {
	fv := newFakeVault(t, "secret/", "2", map[string]any{"username": "alice"})
	p := newTestProvider(t, fv.server.URL)

	got, err := p.GetString("secret/myapp/username")
	if err != nil {
		t.Fatal(err)
	}
	if got != "alice" {
		t.Errorf("GetString = %q, want alice", got)
	}
}

func TestGetStringMap_KVv1(t *testing.T) {
	fv := newFakeVault(t, "kv/", "1", map[string]any{"foo": "bar"})
	p := newTestProvider(t, fv.server.URL)

	got, err := p.GetStringMap("kv/myapp")
	if err != nil {
		t.Fatal(err)
	}
	if got["foo"] != "bar" {
		t.Errorf("GetStringMap = %v, want foo=bar", got)
	}
}

// TestTokenHelper asserts how the token is resolved with the token auth method:
// VAULT_TOKEN and VAULT_TOKEN_FILE win over the external token helper configured
// in the Vault CLI config file, which wins over the ~/.vault-token file.
func TestTokenHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake token helper is a shell script")
	}

	const (
		envAddr   = "http://env.example.com:8200"
		paramAddr = "http://param.example.com:8200"
	)

	// The fake helper answers with a token derived from the address it is given.
	echoHelper := "#!/bin/sh\n[ \"$1\" = get ] && echo \"token-for-$VAULT_ADDR\"\n"

	tests := []struct {
		name       string
		helper     string // script of the external token helper, if any
		helperPath string // name of a token helper declared in the CLI config but never written, if any
		config     string // content of the Vault CLI config file, when not derived from helper or helperPath
		address    string // address parameter
		token      string // VAULT_TOKEN
		tokenFile  string // content of ~/.vault-token, if any
		want       string
		wantErr    string
		noAddress  bool // leave VAULT_ADDR unset too, so that no address is known
		envFile    bool // point VAULT_TOKEN_FILE to a file holding "file-token"
	}{
		{
			name:      "no helper",
			tokenFile: "home-token",
			want:      "home-token",
		},
		{
			name: "no helper, no token",
			want: "",
		},
		{
			name:      "config file that is not a Vault CLI config is ignored",
			config:    "vault_password_file = \"~/.vault_pass\"\n",
			tokenFile: "home-token",
			want:      "home-token",
		},
		{
			name:       "missing helper binary is ignored",
			helperPath: "missing-helper",
			tokenFile:  "home-token",
			want:       "home-token",
		},
		{
			name:   "helper with address from environment",
			helper: echoHelper,
			want:   "token-for-" + envAddr,
		},
		{
			name:    "helper with address from parameter",
			helper:  echoHelper,
			address: paramAddr,
			want:    "token-for-" + paramAddr,
		},
		{
			name:      "helper without any address",
			helper:    echoHelper,
			noAddress: true,
			want:      "token-for-",
		},
		{
			name:      "helper takes precedence over home token file",
			helper:    echoHelper,
			tokenFile: "home-token",
			want:      "token-for-" + envAddr,
		},
		{
			name:      "helper without token falls back to home token file",
			helper:    "#!/bin/sh\n",
			tokenFile: "home-token",
			want:      "home-token",
		},
		{
			name:   "VAULT_TOKEN takes precedence over helper",
			helper: echoHelper,
			token:  "env-token",
			want:   "env-token",
		},
		{
			name:    "VAULT_TOKEN_FILE takes precedence over helper",
			helper:  echoHelper,
			envFile: true,
			want:    "file-token",
		},
		{
			name:    "failing helper",
			helper:  "#!/bin/sh\necho boom >&2\nexit 1\n",
			wantErr: "boom",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, content string, perm os.FileMode) string {
				t.Helper()
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, []byte(content), perm); err != nil {
					t.Fatal(err)
				}
				return path
			}

			// Avoid picking up a developer's real token, token file or helper.
			wantAddrEnv := envAddr
			if tt.noAddress {
				wantAddrEnv = ""
			}
			t.Setenv("HOME", dir)
			t.Setenv("VAULT_ADDR", wantAddrEnv)
			t.Setenv("VAULT_TOKEN", tt.token)
			t.Setenv("VAULT_TOKEN_FILE", "")
			t.Setenv("VAULT_CONFIG_PATH", filepath.Join(dir, "config"))

			cliConfig := tt.config
			switch {
			case tt.helper != "":
				cliConfig = "token_helper = \"" + write("helper", tt.helper, 0o700) + "\"\n"
			case tt.helperPath != "":
				cliConfig = "token_helper = \"" + filepath.Join(dir, tt.helperPath) + "\"\n"
			}
			if cliConfig != "" {
				write("config", cliConfig, 0o600)
			}
			if tt.tokenFile != "" {
				write(".vault-token", tt.tokenFile, 0o600)
			}
			if tt.envFile {
				t.Setenv("VAULT_TOKEN_FILE", write("token-file", "file-token", 0o600))
			}

			// The auth method is pinned so that VAULT_AUTH_METHOD from the
			// environment can't route the test away from the token lookup.
			cfg := config.MapConfig{M: map[string]any{"auth_method": "token"}}
			if tt.address != "" {
				cfg.M["address"] = tt.address
			}
			p := New(log.New(log.Config{Output: nil}), cfg)

			cli, err := p.ensureClient()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ensureClient error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := cli.Token(); got != tt.want {
				t.Errorf("token = %q, want %q", got, tt.want)
			}
			if got := os.Getenv("VAULT_ADDR"); got != wantAddrEnv {
				t.Errorf("VAULT_ADDR = %q, want it left untouched as %q", got, wantAddrEnv)
			}
		})
	}
}
