package vals

import (
	"bytes"
	"crypto/md5"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/helmfile/vals/pkg/config"
	"github.com/helmfile/vals/pkg/stringmapprovider"
	"github.com/helmfile/vals/pkg/stringprovider"
)

func TestExec(t *testing.T) {
	t.Setenv("VALS_DISABLED_PROVIDERS", "exec")
	dir := t.TempDir()

	// should evaluate to "x: baz"
	data := []byte("x: ref+echo://foo/bar/baz#/foo/bar")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "input.yaml"), data, 0o644))

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}

	c := ExecConfig{
		StreamYAML: dir,
		Stdout:     stdout,
		Stderr:     stderr,
	}

	err := Exec(map[string]any{}, []string{"cat"}, c)
	require.NoError(t, err)

	require.Equal(t, "x: baz\n", stdout.String())
}

func TestEnv(t *testing.T) {
	input := make(map[string]any)

	input["var1"] = "ref+echo://value"
	input["var2"] = "ref+echo://val;ue"
	input["var3"] = "ref+echo://val'ue"
	input["var4"] = "ref+echo://'value"

	expected := []string{
		"var1=value",
		"var2=val;ue",
		"var3=val'ue",
		"var4='value",
	}

	got, err := Env(input)
	require.NoError(t, err)

	sort.Strings(got)
	require.Equal(t, expected, got)
}

func TestQuotedEnv(t *testing.T) {
	input := make(map[string]any)

	input["var1"] = "ref+echo://value"
	input["var2"] = "ref+echo://val;ue"
	input["var3"] = "ref+echo://val'ue"
	input["var4"] = "ref+echo://'value"

	expected := []string{
		"var1=value",
		`var2='val;ue'`,
		`var3='val'"'"'ue'`,
		`var4=''"'"'value'`,
	}

	got, err := QuotedEnv(input)
	require.NoError(t, err)

	sort.Strings(got)
	require.Equal(t, expected, got)
}

func TestGetExecProvider(t *testing.T) {
	testCases := []struct {
		code     string
		expected string
	}{
		{"ref+exec://echo/hello", "hello"},
		{"ref+exec://echo/hello world", "hello world"},
		{"ref+exec://printf/hello?trim=false", "hello"},
	}

	for _, tc := range testCases {
		t.Run(tc.code, func(t *testing.T) {
			t.Parallel()
			got, err := Get(tc.code, Options{})
			require.NoError(t, err)
			require.Equal(t, tc.expected, got)
		})
	}
}

func TestDisabledProviders(t *testing.T) {
	r, err := New(Options{})
	require.NoError(t, err)

	t.Run("disabled exec does not run commands", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("exec fixture uses a POSIX shell")
		}

		dir := t.TempDir()
		script := filepath.Join(dir, "write-sentinel")
		sentinel := filepath.Join(dir, "invoked")
		t.Setenv("VALS_TEST_EXEC_SENTINEL", sentinel)
		require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\nprintf invoked > \"$VALS_TEST_EXEC_SENTINEL\"\n"), 0o700))
		uri := url.URL{Scheme: "exec", Path: script}
		ref := "ref+" + uri.String()

		t.Setenv("VALS_DISABLED_PROVIDERS", "")
		_, err := Get(ref, Options{})
		require.NoError(t, err)
		require.FileExists(t, sentinel)
		require.NoError(t, os.Remove(sentinel))

		t.Setenv("VALS_DISABLED_PROVIDERS", " , ExEc , unknown, ")
		_, err = r.Get(ref)
		require.NoFileExists(t, sentinel)
		require.ErrorContains(t, err, `provider "exec" is disabled by VALS_DISABLED_PROVIDERS`)
	})

	t.Run("unlisted providers remain enabled", func(t *testing.T) {
		t.Setenv("VALS_DISABLED_PROVIDERS", "exec")
		got, err := r.Get("ref+echo://allowed/value")
		require.NoError(t, err)
		require.Equal(t, "allowed/value", got)
	})

	t.Run("cached values", func(t *testing.T) {
		t.Setenv("VALS_DISABLED_PROVIDERS", "")
		for _, ref := range []string{
			"ref+echo://scalar/value",
			"ref+echo://document/key/value#/document/key",
		} {
			_, err := r.Get(ref)
			require.NoError(t, err)
		}

		t.Setenv("VALS_DISABLED_PROVIDERS", "echo")
		for _, ref := range []string{
			"ref+echo://scalar/value",
			"ref+echo://document/key/value#/document/key",
			"ref+echo://document/key/value#/document",
		} {
			_, err := r.Get(ref)
			require.ErrorContains(t, err, `provider "echo" is disabled by VALS_DISABLED_PROVIDERS`, ref)
		}
	})
}

func TestDisabledProviderFactories(t *testing.T) {
	t.Setenv("VALS_DISABLED_PROVIDERS", "exec")
	provider := config.Map(map[string]any{KeyName: ProviderExec})
	t.Run("string", func(t *testing.T) {
		_, err := stringprovider.New(nil, provider, "")
		require.ErrorContains(t, err, `provider "exec" is disabled by VALS_DISABLED_PROVIDERS`)
	})
	t.Run("string map", func(t *testing.T) {
		_, err := stringmapprovider.New(nil, provider, "")
		require.ErrorContains(t, err, `provider "exec" is disabled by VALS_DISABLED_PROVIDERS`)
	})
}

func TestEvalNodes(t *testing.T) {
	testCases := []struct {
		yamlDocs string
		expected string
	}{
		{`apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
---
apiVersion: v1
data:
  username: ref+echo://secrets.enc.yaml
kind: Secret
`, `apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
---
apiVersion: v1
data:
  username: secrets.enc.yaml
kind: Secret
`},
		{`foo: ref+echo://foo/bar
bar: ref+echo://foo/bar#/foo
`, `bar: bar
foo: foo/bar
`},
		{`bar: ref+echo://foo/bar#/foo
foo: ref+echo://foo/bar`, `bar: bar
foo: foo/bar
`},
		{`- ref+echo://first
- [ref+echo://second, 2]
- foo: ref+echo://third
- null
`, `- first
- - second
  - 2
- foo: third
- null
`},
	}

	for idx, testCase := range testCases {
		t.Run(strconv.Itoa(idx), func(t *testing.T) {
			t.Parallel()
			tmpFile, err := os.CreateTemp("", "secrets.yaml")
			defer os.Remove(tmpFile.Name())
			require.NoError(t, err)
			_, err = tmpFile.WriteString(testCase.yamlDocs)
			require.NoError(t, err)

			input, err := Inputs(tmpFile.Name())
			require.NoError(t, err)
			nodes, err := EvalNodes(input, Options{})
			require.NoError(t, err)
			buf := new(strings.Builder)

			err = Output(buf, "", nodes)
			require.NoError(t, err)

			require.Equal(t, testCase.expected, buf.String())
		})
	}
}

func TestGet(t *testing.T) {
	testCases := []struct {
		code     string
		expected string
	}{
		{"ref+echo://foo/bar", "foo/bar"},
		{"ref+echo://foo/bar#/foo", "bar"},
		{"ref+echo://foo/bar ref+echo://foo/bar#/foo", "foo/bar bar"},
		{"ref+echo://foo/bar#/foo ref+echo://foo/bar", "bar foo/bar"},
	}

	for idx, testCase := range testCases {
		t.Run(strconv.Itoa(idx), func(t *testing.T) {
			t.Parallel()
			got, err := Get(testCase.code, Options{})
			require.NoError(t, err)
			require.Equal(t, testCase.expected, got)
		})
	}
}

// TestGetExcludeSecret covers Options.ExcludeSecret (the --exclude-secret flag):
// secretref+<uri> must be left as-is while every ref+<uri> in the same string is replaced.
func TestGetExcludeSecret(t *testing.T) {
	testCases := []struct {
		code     string
		expected string
	}{
		{"secretref+echo://secret/value", "secretref+echo://secret/value"},
		{"ref+echo://public/value", "public/value"},
		{"secretref+echo://secret/value ref+echo://public/value", "secretref+echo://secret/value public/value"},
		{"ref+echo://public/value secretref+echo://secret/value", "public/value secretref+echo://secret/value"},
		{
			"secretref+echo://secret/value ref+echo://public/value secretref+echo://secret/value",
			"secretref+echo://secret/value public/value secretref+echo://secret/value",
		},
	}

	for idx, testCase := range testCases {
		t.Run(strconv.Itoa(idx), func(t *testing.T) {
			t.Parallel()
			got, err := Get(testCase.code, Options{ExcludeSecret: true})
			require.NoError(t, err)
			require.Equal(t, testCase.expected, got)
		})
	}
}

func TestFlatten(t *testing.T) {
	testCases := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "plain text with refs",
			input:    "The secret is ref+echo://mysecret\n",
			expected: "The secret is mysecret\n",
		},
		{
			name:     "JSONC-like with comments",
			input:    "{\n  \"key\": \"ref+echo://hello\"\n  // this is a comment\n}\n",
			expected: "{\n  \"key\": \"hello\"\n  // this is a comment\n}\n",
		},
		{
			name:     "JSON5-like with trailing comma and unquoted keys",
			input:    "{\n  key: \"ref+echo://value\",\n  other: 123,\n}\n",
			expected: "{\n  key: \"value\",\n  other: 123,\n}\n",
		},
		{
			name:     "multiple refs on different lines",
			input:    "line1: ref+echo://first\nline2: ref+echo://second\nline3: ref+echo://third\n",
			expected: "line1: first\nline2: second\nline3: third\n",
		},
		{
			name:     "no refs passthrough",
			input:    "just some plain text\nwith multiple lines\nand no refs at all\n",
			expected: "just some plain text\nwith multiple lines\nand no refs at all\n",
		},
		{
			name:     "ref embedded in larger string",
			input:    "prefix-ref+echo://middle-suffix\n",
			expected: "prefix-middle-suffix\n",
		},
		{
			name:     "ref with fragment",
			input:    "value is ref+echo://foo/bar#/foo\n",
			expected: "value is bar\n",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Integration test: write to file, read via TextInput, resolve via Get
			dir := t.TempDir()
			path := filepath.Join(dir, "input.txt")
			require.NoError(t, os.WriteFile(path, []byte(tc.input), 0o644))

			text, err := TextInput(path)
			require.NoError(t, err)
			require.Equal(t, tc.input, text)

			got, err := Get(text, Options{})
			require.NoError(t, err)
			require.Equal(t, tc.expected, got)
		})
	}
}

func TestGetNested(t *testing.T) {
	testCases := []struct {
		envVars  map[string]string
		name     string
		code     string
		expected string
	}{
		{nil, "nested echo", "ref+echo://ref+echo://inner/value", "inner/value"},
		{nil, "triple nested echo", "ref+echo://ref+echo://ref+echo://deep/value", "deep/value"},
		{nil, "non-nested unchanged", "ref+echo://simple/value", "simple/value"},
		{map[string]string{"TEST_NESTED_VAR": "resolved"}, "nested envsubst in echo", "ref+echo://ref+envsubst://$TEST_NESTED_VAR/path", "resolved/path"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.envVars {
				t.Setenv(k, v)
			}
			got, err := Get(tc.code, Options{})
			require.NoError(t, err)
			require.Equal(t, tc.expected, got)
		})
	}
}

func TestTextInput(t *testing.T) {
	t.Run("read file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "test.txt")
		content := "hello ref+echo://world\n// comment\n"
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

		got, err := TextInput(path)
		require.NoError(t, err)
		require.Equal(t, content, got)
	})

	t.Run("read from stdin", func(t *testing.T) {
		content := "line1=ref+echo://value1\nline2=ref+echo://value2\n"

		r, w, err := os.Pipe()
		require.NoError(t, err)

		origStdin := os.Stdin
		os.Stdin = r
		defer func() { os.Stdin = origStdin }()

		_, err = w.WriteString(content)
		require.NoError(t, err)
		w.Close()

		got, err := TextInput("-")
		require.NoError(t, err)
		require.Equal(t, content, got)
	})

	t.Run("directory returns error", func(t *testing.T) {
		dir := t.TempDir()
		_, err := TextInput(dir)
		require.Error(t, err)
		require.Contains(t, err.Error(), "does not support directories")
	})

	t.Run("empty string returns error", func(t *testing.T) {
		_, err := TextInput("")
		require.Error(t, err)
		require.Contains(t, err.Error(), "No file specified")
	})

	t.Run("nonexistent file returns error", func(t *testing.T) {
		_, err := TextInput("/nonexistent/path/file.txt")
		require.Error(t, err)
	})
}

func TestEvalNested(t *testing.T) {
	t.Setenv("TEST_NESTED_VAR", "resolved")

	template := map[string]any{
		"key1": "ref+echo://ref+echo://inner/value",
		"key2": "ref+echo://simple/value",
		"key3": "ref+echo://ref+envsubst://$TEST_NESTED_VAR/path",
	}

	got, err := Eval(template)
	require.NoError(t, err)
	require.Equal(t, "inner/value", got["key1"])
	require.Equal(t, "simple/value", got["key2"])
	require.Equal(t, "resolved/path", got["key3"])
}

func TestEvalNodesWithDictionaries(t *testing.T) {
	yamlDocs := `- entry: first
  username: ref+echo://secrets.enc.yaml
- entry: second
  username: ref+echo://secrets.enc.yaml
`

	expected := `- entry: first
  username: secrets.enc.yaml
- entry: second
  username: secrets.enc.yaml
`

	tmpFile, err := os.CreateTemp("", "secrets.yaml")
	defer os.Remove(tmpFile.Name())
	require.NoError(t, err)

	_, err = tmpFile.WriteString(yamlDocs)
	require.NoError(t, err)

	input, err := Inputs(tmpFile.Name())
	require.NoError(t, err)

	nodes, err := EvalNodes(input, Options{})
	require.NoError(t, err)
	buf := new(strings.Builder)

	err = Output(buf, "", nodes)
	require.NoError(t, err)

	require.Equal(t, expected, buf.String())
}

func TestEvalNodesWithTime(t *testing.T) {
	yamlDocs := `
date: 2025-01-01
datet_in_list:
  - from: 2025-01-01
datetime: 2025-01-01T12:34:56Z
datetime_millis: 2025-01-01T12:34:56.789Z
datetime_offset: 2025-01-01T12:34:56+01:00
`

	expected := `date: "2025-01-01"
datet_in_list:
  - from: "2025-01-01"
datetime: "2025-01-01T12:34:56Z"
datetime_millis: "2025-01-01T12:34:56.789Z"
datetime_offset: "2025-01-01T12:34:56+01:00"
`

	tmpFile, err := os.CreateTemp("", "secrets.yaml")
	defer os.Remove(tmpFile.Name())
	require.NoError(t, err)

	_, err = tmpFile.WriteString(yamlDocs)
	require.NoError(t, err)

	input, err := Inputs(tmpFile.Name())
	require.NoError(t, err)

	nodes, err := EvalNodes(input, Options{})
	require.NoError(t, err)
	buf := new(strings.Builder)

	err = Output(buf, "", nodes)
	require.NoError(t, err)

	require.Equal(t, expected, buf.String())
}

func TestEvalNodesTypes(t *testing.T) {
	tmpDir := t.TempDir()

	createTmpFile := func(t *testing.T, dir, name, content string) string {
		tmpFilePath := filepath.Join(dir, name)
		err := os.WriteFile(tmpFilePath, []byte(content), 0o600)
		require.NoError(t, err)
		return tmpFilePath
	}

	secretYaml := `
bool: true
int: 42
string: "It's a string"
float: 3.14
nested:
  a: 1
  b: two
list:
  - xx
  - yy
`
	secretsFile := createTmpFile(t, tmpDir, "secrets.yaml", secretYaml)

	replacer := strings.NewReplacer("{file-ref}", "ref+file://"+secretsFile)
	inputYaml := replacer.Replace(`
bool_value: {file-ref}#/bool
int_value: {file-ref}#/int
string_value: {file-ref}#/string
float_value: {file-ref}#/float
nested_value: {file-ref}#/nested
list_value: {file-ref}#/list
`)
	inputFile := createTmpFile(t, tmpDir, "input.yaml", inputYaml)

	// EvalNodes re-encodes the document as a map, so top-level keys are emitted
	// in sorted order. Non-string values (float, nested map, list) are preserved
	// with their native YAML types.
	expected := `bool_value: true
float_value: 3.14
int_value: 42
list_value:
  - xx
  - yy
nested_value:
  a: 1
  b: two
string_value: It's a string
`

	input, err := Inputs(inputFile)
	require.NoError(t, err)

	nodes, err := EvalNodes(input, Options{})
	require.NoError(t, err)
	buf := new(strings.Builder)

	err = Output(buf, "", nodes)
	require.NoError(t, err)

	require.Equal(t, expected, buf.String())
}

type mockProvider struct {
	getStringFunc    func(string) (string, error)
	getStringMapFunc func(string) (map[string]any, error)
}

func (m *mockProvider) GetString(key string) (string, error) {
	if m.getStringFunc != nil {
		return m.getStringFunc(key)
	}
	return "", nil
}

func (m *mockProvider) GetStringMap(key string) (map[string]any, error) {
	if m.getStringMapFunc != nil {
		return m.getStringMapFunc(key)
	}
	return nil, nil
}

func TestARNFragmentExtractionWithMockProvider(t *testing.T) {
	r, err := New(Options{})
	require.NoError(t, err)

	hash := fmt.Sprintf("%x", md5.Sum([]byte("echo")))

	arn := "arn:aws:secretsmanager:us-east-1:123456789012:secret:/myteam/mydoc"

	mock := &mockProvider{
		getStringMapFunc: func(key string) (map[string]any, error) {
			if key != arn {
				t.Fatalf("unexpected key passed to provider.GetStringMap: %q", key)
			}
			return map[string]any{
				"myteam": map[string]any{
					"mydoc": "mydoc",
				},
			}, nil
		},
	}

	r.providers[hash] = mock

	res, err := r.Get("ref+echo://" + arn + "#/myteam/mydoc")
	require.NoError(t, err)
	require.Equal(t, "mydoc", res)
}

func TestARNBasedURIParsing(t *testing.T) {
	testCases := []struct {
		name        string
		input       string
		expected    string
		checkResult bool
	}{
		{
			name:        "Simple echo ARN format",
			input:       "ref+echo://arn:aws:secretsmanager:us-east-1:123456789012:secret:/demo/app/database",
			expected:    "arn:aws:secretsmanager:us-east-1:123456789012:secret:/demo/app/database",
			checkResult: true,
		},
		{
			name:        "ARN with query params",
			input:       "ref+echo://arn:aws:secretsmanager:us-east-1:123456789012:secret:/demo/app/database?region=us-east-1",
			expected:    "arn:aws:secretsmanager:us-east-1:123456789012:secret:/demo/app/database",
			checkResult: true,
		},
		{
			name:        "ARN with aws-cn partition",
			input:       "ref+echo://arn:aws-cn:secretsmanager:cn-north-1:123456789012:secret:/demo/app/database",
			expected:    "arn:aws-cn:secretsmanager:cn-north-1:123456789012:secret:/demo/app/database",
			checkResult: true,
		},
		{
			name:        "ARN with aws-us-gov partition",
			input:       "ref+echo://arn:aws-us-gov:secretsmanager:us-gov-west-1:123456789012:secret:/demo/app/database",
			expected:    "arn:aws-us-gov:secretsmanager:us-gov-west-1:123456789012:secret:/demo/app/database",
			checkResult: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := Get(tc.input, Options{})
			require.NoError(t, err, "Failed to parse ARN-based URI: %s", tc.input)
			if tc.checkResult {
				require.Equal(t, tc.expected, result)
			}
		})
	}
}

func TestARNBasedURIParsingWithFragment(t *testing.T) {
	r, err := New(Options{})
	require.NoError(t, err)

	hash := fmt.Sprintf("%x", md5.Sum([]byte("echo")))

	arn := "arn:aws:secretsmanager:us-east-1:123456789012:secret:/demo/app/database"

	mock := &mockProvider{
		getStringMapFunc: func(key string) (map[string]any, error) {
			if key != arn {
				t.Fatalf("unexpected key passed to provider.GetStringMap: %q", key)
			}
			return map[string]any{
				"demo": map[string]any{
					"app": map[string]any{
						"database": "db-secret-value",
					},
				},
			}, nil
		},
	}

	r.providers[hash] = mock

	res, err := r.Get("ref+echo://" + arn + "#/demo/app/database")
	require.NoError(t, err)
	require.Equal(t, "db-secret-value", res)
}

func TestARNBasedURIParsingWithQueryAndFragment(t *testing.T) {
	r, err := New(Options{})
	require.NoError(t, err)

	hash := fmt.Sprintf("%x", md5.Sum([]byte("echoregion=us-east-1")))

	arn := "arn:aws:secretsmanager:us-east-1:123456789012:secret:/demo/app/database"

	mock := &mockProvider{
		getStringMapFunc: func(key string) (map[string]any, error) {
			if key != arn {
				t.Fatalf("unexpected key passed to provider.GetStringMap: %q", key)
			}
			return map[string]any{
				"demo": map[string]any{
					"app": map[string]any{
						"database": "db-secret-value",
					},
				},
			}, nil
		},
	}

	r.providers[hash] = mock

	res, err := r.Get("ref+echo://" + arn + "?region=us-east-1#/demo/app/database")
	require.NoError(t, err)
	require.Equal(t, "db-secret-value", res)
}
