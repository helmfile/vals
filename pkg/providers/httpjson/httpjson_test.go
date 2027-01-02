package httpjson

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/helmfile/vals/pkg/config"
	"github.com/helmfile/vals/pkg/log"
)

func Test_GetString_concurrent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"value": %q}`, r.URL.Path)
	}))
	defer server.Close()

	host := strings.TrimPrefix(server.URL, "http://")
	p := New(log.New(log.Config{Output: io.Discard}), config.Map(map[string]any{
		"insecure": "true",
	}))

	var wg sync.WaitGroup
	for i := range 100 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			path := fmt.Sprintf("/doc-%d", i%10)
			got, err := p.GetString(fmt.Sprintf("httpjson://%s%s#/value", host, path))
			if err != nil {
				t.Errorf("GetString(%q): %v", path, err)
				return
			}
			if got != path {
				t.Errorf("GetString(%q): want %q, got %q", path, path, got)
			}
		}(i)
	}
	wg.Wait()

	if len(p.docs) != 10 {
		t.Errorf("expected 10 cached documents, got %d", len(p.docs))
	}
}

func Test_GetString_valueTypes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{
			"string": "chartify",
			"emptyString": "",
			"integer": 42,
			"id": 251296379,
			"bool": true,
			"strings": ["a", "b"],
			"mixed": ["a", 1, false],
			"emptyList": [],
			"emptyObject": {},
			"objects": [{"name": "a"}, {"name": "b"}]
		}`)
	}))
	defer server.Close()

	tests := []struct {
		key        string
		floatAsInt string
		want       string
		wantErr    string
	}{
		{key: "string", want: "chartify"},
		{key: "emptyString", want: ""},
		{key: "integer", want: "42"},
		{key: "id", want: "2.51296379e+08"},
		{key: "id", floatAsInt: "true", want: "251296379"},
		{key: "bool", want: "true"},
		{key: "strings", want: "a,b"},
		{key: "mixed", want: "a,1,false"},
		{key: "emptyList", wantErr: "is an empty object or array"},
		{key: "emptyObject", wantErr: "is an empty object or array"},
		{key: "objects", wantErr: "please use a more granular query"},
	}

	host := strings.TrimPrefix(server.URL, "http://")
	for _, tt := range tests {
		t.Run(tt.key+tt.floatAsInt, func(t *testing.T) {
			p := New(log.New(log.Config{Output: io.Discard}), config.Map(map[string]any{
				"insecure":   "true",
				"floatAsInt": tt.floatAsInt,
			}))
			got, err := p.GetString(fmt.Sprintf("httpjson://%s/#/%s", host, tt.key))
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("want error containing %q, got %v", tt.wantErr, err)
			}
			if tt.wantErr != "" {
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("want %q, got %q", tt.want, got)
			}
		})
	}
}
