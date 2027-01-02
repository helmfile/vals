package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"testing"

	"go.yaml.in/yaml/v4"
)

func TestKsDecode(t *testing.T) {
	in := `data:
  foo: Rk9P
stringData:
  bar: BAR
kind: Secret
`
	outExpected := `stringData:
  bar: BAR
  foo: FOO
kind: Secret
`
	var inNode yaml.Node
	if err := yaml.Unmarshal([]byte(in), &inNode); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	outNode, err := KsDecode(inNode)
	if err != nil {
		t.Fatalf("ksdecode: %v", err)
	}

	buf := &bytes.Buffer{}
	encoder := yaml.NewEncoder(buf)
	encoder.SetIndent(2)

	if err := encoder.Encode(outNode); err != nil {
		t.Fatalf("marshal: %v", err)
	}

	outActual := buf.String()

	if outActual != outExpected {
		t.Errorf("unexpected out: expected=%s, got=%s", outExpected, outActual)
	}
}

func TestKsEncode(t *testing.T) {
	in := `stringData:
  foo: FOO
kind: Secret
`
	outExpected := `data:
  foo: Rk9P
kind: Secret
`
	var inNode yaml.Node
	if err := yaml.Unmarshal([]byte(in), &inNode); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	outNode, err := KsEncode(inNode)
	if err != nil {
		t.Fatalf("ksdecode: %v", err)
	}

	buf := &bytes.Buffer{}
	encoder := yaml.NewEncoder(buf)
	encoder.SetIndent(2)

	if err := encoder.Encode(outNode); err != nil {
		t.Fatalf("marshal: %v", err)
	}

	outActual := buf.String()

	if outActual != outExpected {
		t.Errorf("unexpected out: expected=%s, got=%s", outExpected, outActual)
	}
}

func TestExecExitCode(t *testing.T) {
	if script := os.Getenv("TEST_EXEC_SCRIPT"); script != "" {
		os.Args = []string{"vals", "exec", "--", "sh", "-c", script}
		main()
		return
	}

	cases := map[string]struct {
		stderr string
		code   int
	}{
		"exit 2":        {"exit status 2\n", 2},
		"kill -TERM $$": {"signal: terminated\n", 1},
	}
	for script, c := range cases {
		// main calls os.Exit, so run it in a copy of the test binary.
		cmd := exec.Command(os.Args[0], "-test.run=^TestExecExitCode$")
		cmd.Env = append(os.Environ(), "TEST_EXEC_SCRIPT="+script)
		stderr := &bytes.Buffer{}
		cmd.Stderr = stderr
		err := cmd.Run()

		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != c.code || stderr.String() != c.stderr {
			t.Errorf("%s: expected status %d and stderr %q, got: %v, %q", script, c.code, c.stderr, err, stderr)
		}
	}
}
