package onepassword

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/helmfile/vals/pkg/config"
)

func TestGetStringPrefersSDKWhenServiceAccountTokenIsSet(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "test-service-account-token")

	p := New(config.MapConfig{})
	p.sdkClientFactory = func(_ context.Context, token string) (sdkClient, error) {
		if token != "test-service-account-token" {
			t.Fatalf("token = %q, want test token", token)
		}
		return resolverOnly(func(_ context.Context, reference string) (string, error) {
			if reference != "op://vault/item/password" {
				t.Fatalf("reference = %q, want op://vault/item/password", reference)
			}
			return "sdk value", nil
		}), nil
	}
	p.executor = func(context.Context, string, []string) ([]byte, []byte, error) {
		t.Fatal("CLI executor called when service account token was set")
		return nil, nil, nil
	}

	got, err := p.GetString("vault/item/password")
	if err != nil {
		t.Fatalf("GetString() error = %v", err)
	}
	if got != "sdk value" {
		t.Fatalf("GetString() = %q, want %q", got, "sdk value")
	}
}

func TestGetStringDoesNotFallBackWhenSDKClientInitializationFails(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "test-service-account-token")

	p := New(config.MapConfig{})
	p.sdkClientFactory = func(context.Context, string) (sdkClient, error) {
		return sdkClient{}, errors.New("SDK client initialization failed")
	}
	p.executor = func(context.Context, string, []string) ([]byte, []byte, error) {
		t.Fatal("CLI executor called after SDK client initialization failure")
		return nil, nil, nil
	}

	_, err := p.GetString("vault/item/password")
	if err == nil || !strings.Contains(err.Error(), "SDK client initialization failed") {
		t.Fatalf("GetString() error = %v, want SDK client initialization error", err)
	}
}

func TestGetStringDoesNotFallBackWhenSDKResolveFails(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "test-service-account-token")

	p := New(config.MapConfig{})
	p.sdkClientFactory = func(context.Context, string) (sdkClient, error) {
		return resolverOnly(func(context.Context, string) (string, error) {
			return "", errors.New("SDK authentication failed")
		}), nil
	}
	p.executor = func(context.Context, string, []string) ([]byte, []byte, error) {
		t.Fatal("CLI executor called after SDK resolve failure")
		return nil, nil, nil
	}

	_, err := p.GetString("vault/item/password")
	if err == nil || !strings.Contains(err.Error(), "SDK authentication failed") {
		t.Fatalf("GetString() error = %v, want SDK resolve error", err)
	}
}

func TestGetStringReusesSDKClientAcrossCalls(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "test-service-account-token")

	factoryCalls := 0
	p := New(config.MapConfig{})
	p.sdkClientFactory = func(context.Context, string) (sdkClient, error) {
		factoryCalls++
		return resolverOnly(func(context.Context, string) (string, error) {
			return "sdk value", nil
		}), nil
	}

	for i := 1; i <= 2; i++ {
		got, err := p.GetString("vault/item/password")
		if err != nil {
			t.Fatalf("GetString() call %d error = %v", i, err)
		}
		if got != "sdk value" {
			t.Fatalf("GetString() call %d = %q, want %q", i, got, "sdk value")
		}
	}
	if factoryCalls != 1 {
		t.Fatalf("sdkClientFactory called %d times, want 1", factoryCalls)
	}
}

func TestGetStringUsesCLIWithoutServiceAccountToken(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "")

	var gotName string
	var gotArgs []string
	p := New(config.MapConfig{})
	p.executor = func(_ context.Context, name string, args []string) ([]byte, []byte, error) {
		gotName = name
		gotArgs = append([]string(nil), args...)
		return []byte("  value with whitespace\n\n"), nil, nil
	}

	got, err := p.GetString("vault/item/section/field")
	if err != nil {
		t.Fatalf("GetString() error = %v", err)
	}
	if gotName != "op" {
		t.Errorf("command = %q, want op", gotName)
	}
	wantArgs := []string{"read", "--no-newline", "--force", "op://vault/item/section/field"}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Errorf("args = %#v, want %#v", gotArgs, wantArgs)
	}
	if got != "  value with whitespace\n\n" {
		t.Errorf("GetString() = %q, want exact command output", got)
	}
}

func TestGetStringCLIMissingExecutable(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "")

	p := New(config.MapConfig{})
	p.executor = func(context.Context, string, []string) ([]byte, []byte, error) {
		return nil, nil, &exec.Error{Name: "op", Err: exec.ErrNotFound}
	}

	_, err := p.GetString("vault/item/password")
	if err == nil {
		t.Fatal("GetString() error = nil, want missing executable error")
	}
	if got := err.Error(); !strings.Contains(got, `1Password CLI executable "op" was not found in PATH`) {
		t.Fatalf("GetString() error = %q, want actionable missing executable error", got)
	}
}

func TestGetStringCLIFailureIncludesStderrWithoutLeakingStdout(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "")

	const stdoutSecret = "secret stdout that must not leak"
	const stderrDiagnostic = "  vault permission denied\n"
	p := New(config.MapConfig{})
	p.executor = func(context.Context, string, []string) ([]byte, []byte, error) {
		return []byte(stdoutSecret), []byte(stderrDiagnostic), errors.New("exit status 1")
	}

	_, err := p.GetString("vault/item/password")
	if err == nil {
		t.Fatal("GetString() error = nil, want command error")
	}
	got := err.Error()
	if strings.Contains(got, stdoutSecret) {
		t.Fatalf("GetString() error leaked stdout: %q", got)
	}
	if !strings.Contains(got, "(stderr: "+strings.TrimSpace(stderrDiagnostic)+")") {
		t.Fatalf("GetString() error = %q, want trimmed stderr diagnostic", got)
	}
}

func TestGetStringCLIFailureWithoutStderrProvidesGuidance(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "")

	const stdoutSecret = "secret stdout that must not leak"
	p := New(config.MapConfig{})
	p.executor = func(context.Context, string, []string) ([]byte, []byte, error) {
		return []byte(stdoutSecret), []byte(" \n"), errors.New("exit status 1")
	}

	_, err := p.GetString("vault/item/password")
	if err == nil {
		t.Fatal("GetString() error = nil, want command error")
	}
	got := err.Error()
	if strings.Contains(got, stdoutSecret) {
		t.Fatalf("GetString() error leaked stdout: %q", got)
	}
	if !strings.Contains(got, `run "op signin"`) || !strings.Contains(got, "OP_SERVICE_ACCOUNT_TOKEN") {
		t.Fatalf("GetString() error = %q, want actionable authentication guidance", got)
	}
}

func TestGetStringCLITimeout(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "")

	p := New(config.MapConfig{})
	p.cliTimeout = time.Millisecond
	p.executor = func(ctx context.Context, _ string, _ []string) ([]byte, []byte, error) {
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}

	_, err := p.GetString("vault/item/password")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("GetString() error = %v, want timeout error", err)
	}
}

func TestResolverKeepingAliveKeepsOwnerReachable(t *testing.T) {
	collected := make(chan struct{})
	newOwner := func() any {
		owner := new([64]byte)
		runtime.SetFinalizer(owner, func(*[64]byte) { close(collected) })
		return owner
	}

	resolver := resolverKeepingAlive(newOwner(), func(context.Context, string) (string, error) {
		return "sdk value", nil
	})

	for range 5 {
		runtime.GC()
		select {
		case <-collected:
			t.Fatal("owner was collected while the resolver was still in use")
		case <-time.After(10 * time.Millisecond):
		}
	}

	got, err := resolver(context.Background(), "op://vault/item/password")
	if err != nil {
		t.Fatalf("resolver() error = %v", err)
	}
	if got != "sdk value" {
		t.Fatalf("resolver() = %q, want %q", got, "sdk value")
	}
}

// resolverOnly is an SDK client with nothing to list: references reach
// resolve unchanged.
func resolverOnly(resolve secretResolver) sdkClient {
	return sdkClient{
		resolve:    resolve,
		listVaults: func(context.Context) ([]overview, error) { return nil, nil },
		listItems:  func(context.Context, string) ([]overview, error) { return nil, nil },
	}
}

// fakeSDK stands in for the 1Password SDK: it resolves only the references it
// knows, and counts the listing calls. It is safe for concurrent use.
type fakeSDK struct {
	items      map[string][]overview // by vault ID
	values     map[string]string     // by full reference
	fields     map[string][]field    // by "<vault ID>/<item ID>"
	resolved   []string
	vaults     []overview
	itemGets   int
	itemLists  int
	vaultLists int
	mu         sync.Mutex
}

func (f *fakeSDK) factory(context.Context, string) (sdkClient, error) {
	return sdkClient{
		resolve: func(_ context.Context, reference string) (string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.resolved = append(f.resolved, reference)
			if v, ok := f.values[reference]; ok {
				return v, nil
			}
			return "", errors.New("no item matched the secret reference")
		},
		listVaults: func(context.Context) ([]overview, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.vaultLists++
			return f.vaults, nil
		},
		listItems: func(_ context.Context, vaultID string) ([]overview, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.itemLists++
			return f.items[vaultID], nil
		},
		getItem: func(_ context.Context, vaultID, itemID string) ([]field, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.itemGets++
			if fields, ok := f.fields[vaultID+"/"+itemID]; ok {
				return fields, nil
			}
			return nil, errors.New("item not found")
		},
	}, nil
}

func TestGetStringFetchesEachItemOnce(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "test-service-account-token")

	sdk := &fakeSDK{
		vaults: []overview{{ID: "v1", Title: "vault"}},
		items:  map[string][]overview{"v1": {{ID: "i1", Title: "item"}, {ID: "i2", Title: "other"}}},
		fields: map[string][]field{
			"v1/i1": {
				{ID: "f1", Title: "username", Value: "user", Plain: true},
				{ID: "f2", Title: "password", Value: "pass", SectionID: "s1", SectionTitle: "db", Plain: true},
			},
			"v1/i2": {{ID: "f3", Title: "url", Value: "https://example.com", Plain: true}},
		},
	}
	p := New(config.MapConfig{})
	p.sdkClientFactory = sdk.factory

	for key, want := range map[string]string{
		"vault/item/username":    "user",
		"vault/item/f1":          "user",
		"vault/item/DB/password": "pass",
		"vault/item/s1/password": "pass",
		"vault/item/password":    "pass",
		"vault/other/url":        "https://example.com",
	} {
		got, err := p.GetString(key)
		if err != nil || got != want {
			t.Fatalf("GetString(%q) = %q, %v; want %q", key, got, err, want)
		}
	}
	if sdk.itemGets != 2 || len(sdk.resolved) != 0 {
		t.Fatalf("fetched items %d times and resolved %q, want 2 fetches and no Resolve", sdk.itemGets, sdk.resolved)
	}
}

// The SDK matches vault and item titles regardless of case, so the provider
// does too.
func TestGetStringResolvesNamesToIDsListingEachVaultOnce(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "test-service-account-token")

	sdk := &fakeSDK{
		vaults: []overview{{ID: "v1", Title: "Vault"}},
		items:  map[string][]overview{"v1": {{ID: "i1", Title: "Item"}, {ID: "i2", Title: "other"}}},
		values: map[string]string{
			"op://v1/i1/username": "user",
			"op://v1/i1/password": "pass",
			"op://v1/i2/token":    "token",
		},
	}
	p := New(config.MapConfig{})
	p.sdkClientFactory = sdk.factory

	for key, want := range map[string]string{
		"vault/item/username": "user",
		"vault/item/password": "pass",
		"vault/other/token":   "token",
	} {
		got, err := p.GetString(key)
		if err != nil {
			t.Fatalf("GetString(%q) error = %v", key, err)
		}
		if got != want {
			t.Fatalf("GetString(%q) = %q, want %q", key, got, want)
		}
	}
	if sdk.vaultLists != 1 || sdk.itemLists != 1 || sdk.itemGets != 2 {
		t.Fatalf("listed vaults %d times and items %d times and fetched items %d times, want once, once and twice (failed fetches are not retried)", sdk.vaultLists, sdk.itemLists, sdk.itemGets)
	}
}

func TestGetStringLeavesAmbiguousNamesToTheSDK(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "test-service-account-token")

	sdk := &fakeSDK{
		vaults: []overview{{ID: "v1", Title: "vault"}},
		// i3 is titled with i1's ID: the SDK accepts IDs too, so "i1" is ambiguous.
		items: map[string][]overview{"v1": {{ID: "i1", Title: "item"}, {ID: "i2", Title: "ITEM"}, {ID: "i3", Title: "i1"}}},
	}
	p := New(config.MapConfig{})
	p.sdkClientFactory = sdk.factory

	for _, key := range []string{"vault/item/password", "vault/i1/password"} {
		if _, err := p.GetString(key); err == nil {
			t.Fatalf("GetString(%q) error = nil, want the SDK's error for an ambiguous item", key)
		}
	}
	if want := []string{"op://vault/item/password", "op://vault/i1/password"}; !reflect.DeepEqual(sdk.resolved, want) {
		t.Fatalf("SDK resolved %q, want the references unchanged: %q", sdk.resolved, want)
	}
}

func TestGetStringLeavesOtherFieldsToTheSDK(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "test-service-account-token")

	sdk := &fakeSDK{
		vaults: []overview{{ID: "v1", Title: "vault"}},
		items:  map[string][]overview{"v1": {{ID: "i1", Title: "item"}}},
		fields: map[string][]field{"v1/i1": {
			{ID: "f1", Title: "token", Value: "a", SectionTitle: "one", Plain: true},
			{ID: "f2", Title: "token", Value: "b", SectionTitle: "two", Plain: true},
			{ID: "f3", Title: "expires"}, // a date: not plain
			{ID: "f4", Title: "", Value: "untitled", Plain: true},
		}},
	}
	p := New(config.MapConfig{})
	p.sdkClientFactory = sdk.factory

	var want []string
	for _, rest := range []string{"token", "expires", "missing", "", "three/token"} {
		_, _ = p.GetString("vault/item/" + rest)
		want = append(want, "op://v1/i1/"+rest)
	}
	if !reflect.DeepEqual(sdk.resolved, want) || sdk.itemGets != 1 {
		t.Fatalf("SDK resolved %q after %d item fetches, want %q after one", sdk.resolved, sdk.itemGets, want)
	}
}

// vals shares one provider between callers, and some evaluate concurrently.
func TestGetStringIsSafeForConcurrentCallers(t *testing.T) {
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "test-service-account-token")

	sdk := &fakeSDK{
		vaults: []overview{{ID: "v1", Title: "vault"}},
		items:  map[string][]overview{"v1": {{ID: "i1", Title: "item"}}},
		fields: map[string][]field{"v1/i1": {{ID: "f1", Title: "password", Value: "sdk value", Plain: true}}},
	}
	p := New(config.MapConfig{})
	p.sdkClientFactory = sdk.factory

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if got, err := p.GetString("vault/item/password"); err != nil || got != "sdk value" {
				t.Errorf("GetString() = %q, %v; want %q", got, err, "sdk value")
			}
		})
	}
	wg.Wait()
}
