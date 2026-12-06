package onepassword

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/1password/onepassword-sdk-go"

	"github.com/helmfile/vals/pkg/api"
)

const (
	defaultCLITimeout   = 30 * time.Second
	defaultCLIWaitDelay = 5 * time.Second
)

type secretResolver func(ctx context.Context, reference string) (string, error)
type sdkClientFactory func(ctx context.Context, token string) (sdkClient, error)

// overview is a vault or an item: its ID and its title.
type overview struct {
	ID    string
	Title string
}

// field is an item's field or file, with the ID and title of its section, if
// any. Only plain fields keep their value.
type field struct {
	ID           string
	Title        string
	SectionID    string
	SectionTitle string
	Value        string
	Plain        bool
}

// plainFieldTypes are the field types whose value Resolve returns as stored.
// Others, such as dates or one-time passwords, are left to the SDK.
var plainFieldTypes = []onepassword.ItemFieldType{
	onepassword.ItemFieldTypeText,
	onepassword.ItemFieldTypeConcealed,
	onepassword.ItemFieldTypeURL,
	onepassword.ItemFieldTypeMenu,
}

// sdkClient is the part of the 1Password SDK the provider uses.
type sdkClient struct {
	resolve    secretResolver
	listVaults func(ctx context.Context) ([]overview, error)
	listItems  func(ctx context.Context, vaultID string) ([]overview, error)
	getItem    func(ctx context.Context, vaultID, itemID string) ([]field, error)
}
type commandExecutor func(ctx context.Context, name string, args []string) (stdout, stderr []byte, err error)

type provider struct {
	sdkClientFactory sdkClientFactory
	executor         commandExecutor
	// mu guards sdk, items, fields and vaults: vals shares a provider between callers.
	sdk        *sdkClient
	items      map[string][]overview // by vault ID
	fields     map[string][]field    // by "<vault ID>/<item ID>", nil if the fetch failed
	vaults     []overview
	cliTimeout time.Duration
	mu         sync.Mutex
}

// New creates a new 1Password provider.
func New(_ api.StaticConfig) *provider {
	return &provider{
		sdkClientFactory: defaultSDKClientFactory,
		executor:         defaultCommandExecutor,
		cliTimeout:       defaultCLITimeout,
		items:            map[string][]overview{},
		fields:           map[string][]field{},
	}
}

func defaultSDKClientFactory(ctx context.Context, token string) (sdkClient, error) {
	client, err := onepassword.NewClient(
		ctx,
		onepassword.WithServiceAccountToken(token),
		onepassword.WithIntegrationInfo("Vals op integration", "v1.0.0"),
	)
	if err != nil {
		return sdkClient{}, err
	}

	return sdkClient{
		resolve: resolverKeepingAlive(client, client.Secrets().Resolve),
		listVaults: func(ctx context.Context) ([]overview, error) {
			vaults, err := client.Vaults().List(ctx)
			if err != nil {
				return nil, err
			}
			list := make([]overview, 0, len(vaults))
			for _, v := range vaults {
				list = append(list, overview{ID: v.ID, Title: v.Title})
			}
			return list, nil
		},
		listItems: func(ctx context.Context, vaultID string) ([]overview, error) {
			items, err := client.Items().List(ctx, vaultID)
			if err != nil {
				return nil, err
			}
			list := make([]overview, 0, len(items))
			for _, i := range items {
				list = append(list, overview{ID: i.ID, Title: i.Title})
			}
			return list, nil
		},
		getItem: func(ctx context.Context, vaultID, itemID string) ([]field, error) {
			item, err := client.Items().Get(ctx, vaultID, itemID)
			if err != nil {
				return nil, err
			}
			sections := make(map[string]string, len(item.Sections))
			for _, s := range item.Sections {
				sections[s.ID] = s.Title
			}
			fields := make([]field, 0, len(item.Fields)+len(item.Files))
			for _, f := range item.Fields {
				ff := field{ID: f.ID, Title: f.Title}
				if f.SectionID != nil {
					ff.SectionID, ff.SectionTitle = *f.SectionID, sections[*f.SectionID]
				}
				if slices.Contains(plainFieldTypes, f.FieldType) {
					ff.Value, ff.Plain = f.Value, true
				}
				fields = append(fields, ff)
			}
			// Files are never served from here, but a reference to a name both a
			// field and a file carry is ambiguous.
			for _, f := range item.Files {
				fields = append(fields, field{ID: f.FieldID, Title: f.Attributes.Name, SectionID: f.SectionID, SectionTitle: sections[f.SectionID]})
			}
			return fields, nil
		},
	}, nil
}

// resolverKeepingAlive returns a resolver that calls resolve and keeps owner
// reachable for as long as the resolver is. The 1Password SDK releases a
// client's ID in its core from a finalizer on *onepassword.Client, and the
// Resolve method value does not reference that client, so without this the
// client could be collected between lookups and later ones would fail with
// "invalid client id".
func resolverKeepingAlive(owner any, resolve secretResolver) secretResolver {
	return func(ctx context.Context, reference string) (string, error) {
		defer runtime.KeepAlive(owner)
		return resolve(ctx, reference)
	}
}

func defaultCommandExecutor(ctx context.Context, name string, args []string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// Bound the time the I/O pipes may stay open after the process exits or
	// the context is canceled, so a grandchild process inheriting them cannot
	// make Run block forever and defeat the CLI timeout.
	cmd.WaitDelay = defaultCLIWaitDelay
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// Get secret string from 1Password.
func (p *provider) GetString(key string) (string, error) {
	ctx := context.Background()
	reference := fmt.Sprintf("op://%s", key)
	token := os.Getenv("OP_SERVICE_ACCOUNT_TOKEN")

	if token != "" {
		resolve, idReference, err := p.sdkReference(ctx, token, key)
		if err != nil {
			return "", err
		}
		// Items are fetched by ID, so only once names became IDs.
		if idReference != reference {
			if value, ok := p.cachedField(ctx, idReference); ok {
				return value, nil
			}
		}

		item, err := resolve(ctx, idReference)
		if err != nil {
			return "", fmt.Errorf("error retrieving item with 1Password SDK: %w", err)
		}
		return item, nil
	}

	return p.getStringWithCLI(reference)
}

// sdkReference returns the SDK's resolver, creating the client on first use,
// and the reference to give it, with vault and item names swapped for IDs.
func (p *provider) sdkReference(ctx context.Context, token, key string) (secretResolver, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sdk == nil {
		client, err := p.sdkClientFactory(ctx, token)
		if err != nil {
			return nil, "", fmt.Errorf("1Password SDK client initialization failed: %w", err)
		}
		p.sdk = &client
	}
	return p.sdk.resolve, "op://" + p.withIDs(ctx, key), nil
}

// cachedField returns the value of the field reference points to, from its
// item fetched once per provider, so that each item costs one request rather
// than one per reference. It reports false, and the SDK resolves the
// reference, unless exactly one plain field matches.
func (p *provider) cachedField(ctx context.Context, reference string) (string, bool) {
	parts := strings.Split(strings.TrimPrefix(reference, "op://"), "/")
	if len(parts) < 3 || len(parts) > 4 || slices.Contains(parts, "") || strings.Contains(reference, "?") {
		return "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	item := parts[0] + "/" + parts[1]
	fields, fetched := p.fields[item]
	if !fetched {
		fields, _ = p.sdk.getItem(ctx, parts[0], parts[1])
		p.fields[item] = fields
	}
	section, name := "", parts[len(parts)-1]
	if len(parts) == 4 {
		section = parts[2]
	}
	value, plain, n := "", false, 0
	for _, f := range fields {
		if matches(f.ID, f.Title, name) && (section == "" || matches(f.SectionID, f.SectionTitle, section)) {
			value, plain, n = f.Value, f.Plain, n+1
		}
	}
	return value, n == 1 && plain
}

// matches reports whether name is the ID, or the title regardless of case, as
// the SDK matches them.
func matches(id, title, name string) bool {
	return id == name || strings.EqualFold(title, name)
}

// withIDs swaps the vault and item names in key for their IDs. Given IDs, the
// SDK fetches the item directly; given names, it first lists every vault and
// every item of the vault, on each call. Anything it can't map is left as is.
func (p *provider) withIDs(ctx context.Context, key string) string {
	parts := strings.SplitN(key, "/", 3)
	if len(parts) < 3 {
		return key
	}
	if p.vaults == nil {
		vaults, err := p.sdk.listVaults(ctx)
		if err != nil {
			return key
		}
		p.vaults = vaults
	}
	vaultID, ok := idOf(p.vaults, parts[0])
	if !ok {
		return key
	}
	if _, listed := p.items[vaultID]; !listed {
		items, err := p.sdk.listItems(ctx, vaultID)
		if err != nil {
			return key
		}
		p.items[vaultID] = items
	}
	itemID, ok := idOf(p.items[vaultID], parts[1])
	if !ok {
		return key
	}
	return vaultID + "/" + itemID + "/" + parts[2]
}

// idOf returns the ID of the only entry titled title, ignoring case as the SDK
// does. With none, or several, or when title is also an entry's ID (the SDK
// accepts IDs too), it reports false: the SDK then gets the name and resolves
// it, or reports the problem, itself.
func idOf(list []overview, title string) (string, bool) {
	id := ""
	for _, o := range list {
		if o.ID == title {
			return "", false
		}
		if strings.EqualFold(o.Title, title) {
			if id != "" {
				return "", false
			}
			id = o.ID
		}
	}
	return id, id != ""
}

func (p *provider) getStringWithCLI(reference string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), p.cliTimeout)
	defer cancel()

	stdout, stderr, err := p.executor(ctx, "op", []string{"read", "--no-newline", "--force", reference})
	if err == nil {
		return string(stdout), nil
	}

	if errors.Is(err, exec.ErrNotFound) {
		return "", fmt.Errorf("1Password CLI executable %q was not found in PATH; install it from https://developer.1password.com/docs/cli/get-started", "op")
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("1Password CLI timed out after %s; authenticate with the desktop app or run %q before vals", p.cliTimeout, "op signin")
	}
	if stderr = bytes.TrimSpace(stderr); len(stderr) > 0 {
		return "", fmt.Errorf("1Password CLI command failed: %w (stderr: %s)", err, stderr)
	}

	return "", fmt.Errorf("1Password CLI command failed: %w; authenticate with the desktop app, run %q, or set OP_SERVICE_ACCOUNT_TOKEN for headless use", err, "op signin")
}

func (p *provider) GetStringMap(key string) (map[string]any, error) {
	return nil, fmt.Errorf("path fragment is not supported for 1password provider")
}
