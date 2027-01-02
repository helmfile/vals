package doppler

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/helmfile/vals/pkg/config"
	"github.com/helmfile/vals/pkg/log"
)

// newTestProvider returns a provider for a server where the value of FOO in
// each config is "<project>/<config>".
func newTestProvider(t *testing.T) *provider {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value := r.URL.Query().Get("project") + "/" + r.URL.Query().Get("config")
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"secrets": {"FOO": {"raw": %q, "computed": %q}}}`, value, value)
	}))
	t.Cleanup(server.Close)

	return New(log.New(log.Config{Output: io.Discard}), config.MapConfig{M: map[string]any{
		"address": server.URL,
		"token":   "dp.st.test",
		"project": "default-project",
		"config":  "default-config",
	}})
}

func TestGetStringMap(t *testing.T) {
	for key, want := range map[string]string{
		"":                       "default-project/default-config",
		"//":                     "default-project/default-config",
		"MyProject/development/": "MyProject/development",
		"MyProject/development":  "MyProject/development",
		"MyProject//":            "MyProject/default-config",
	} {
		t.Run(key, func(t *testing.T) {
			got, err := newTestProvider(t).GetStringMap(key)
			if err != nil {
				t.Fatal(err)
			}
			if got["FOO"] != want {
				t.Errorf("GetStringMap(%q): got the secrets of %q, want those of %q", key, got["FOO"], want)
			}
		})
	}
}

// A provider is shared by all the refs with the same options.
func TestGetStringDoesNotAffectLaterRefs(t *testing.T) {
	p := newTestProvider(t)

	for _, tc := range []struct{ key, want string }{
		{"MyProject/development/FOO", "MyProject/development"},
		{"//FOO", "default-project/default-config"},
	} {
		got, err := p.GetString(tc.key)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("GetString(%q): got the secret of %q, want the one of %q", tc.key, got, tc.want)
		}
	}
}
