package envsubst

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/helmfile/vals/pkg/config"
)

func newProvider(mustExist string) *provider {
	options := map[string]any{}
	if mustExist != "" {
		options["must_exist"] = mustExist
	}
	return New(config.Map(options))
}

func TestGetString(t *testing.T) {
	t.Setenv("VALS_TEST_SET", "bar")
	t.Setenv("VALS_TEST_EMPTY", "")

	tests := []struct {
		name      string
		mustExist string
		key       string
		want      string
		wantErr   string
	}{
		{name: "set", key: "$VALS_TEST_SET", want: "bar"},
		{name: "unset", key: "$VALS_TEST_UNSET", want: ""},
		{name: "unset with must_exist=false", mustExist: "false", key: "$VALS_TEST_UNSET", want: ""},
		{name: "set with must_exist", mustExist: "true", key: "$VALS_TEST_SET", want: "bar"},
		{name: "empty with must_exist", mustExist: "true", key: "$VALS_TEST_EMPTY", want: ""},
		{name: "default with must_exist", mustExist: "true", key: "${VALS_TEST_UNSET:-baz}", want: "baz"},
		{name: "unset with must_exist", mustExist: "true", key: "$VALS_TEST_UNSET", wantErr: "VALS_TEST_UNSET"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newProvider(tt.mustExist).GetString(tt.key)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestGetStringMap(t *testing.T) {
	t.Setenv("VALS_TEST_SET", "foo: bar")

	got, err := newProvider("true").GetStringMap("$VALS_TEST_SET")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"foo": "bar"}, got)

	got, err = newProvider("").GetStringMap("$VALS_TEST_UNSET")
	require.NoError(t, err)
	require.Empty(t, got)

	_, err = newProvider("true").GetStringMap("$VALS_TEST_UNSET")
	require.ErrorContains(t, err, "VALS_TEST_UNSET")
}
