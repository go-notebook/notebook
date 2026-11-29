package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func profile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cover.out")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func runGate(t *testing.T, args ...string) (out, errs string, err error) {
	t.Helper()
	var o, e bytes.Buffer
	cmd := RootCmd()
	cmd.SetOut(&o)
	cmd.SetErr(&e)
	cmd.SetArgs(args)
	err = cmd.Execute()
	return o.String(), e.String(), err
}

func TestGatePasses(t *testing.T) {
	// The same block twice (two test binaries): covered by either.
	p := profile(t, "mode: atomic\na.go:1.1,2.2 3 0\na.go:1.1,2.2 3 5\nb.go:3.1,4.2 1 1\n")
	out, errs, err := runGate(t, p)
	if err != nil || out != "coverage: 100.000% (4 of 4 statements)\n" || errs != "" {
		t.Errorf("%v %q %q", err, out, errs)
	}
}

// One statement in 4000 is 99.975%, which `go tool cover` rounds to 100.0%.
func TestGateSeesWhatRoundingHides(t *testing.T) {
	out, errs, err := runGate(t, profile(t, "mode: atomic\nmissed.go:9.1,9.9 1 0\nok.go:1.1,2.2 3999 1\n"))
	if err == nil || !strings.Contains(out, "coverage: 99.975% (3999 of 4000 statements)") ||
		errs != "uncovered: missed.go:9.1,9.9 (1 statements)\n" || !strings.Contains(err.Error(), "1 uncovered blocks, 1 statements") {
		t.Errorf("%v %q %q", err, out, errs)
	}
}

func TestGateEmptyProfileIsNotAPass(t *testing.T) {
	_, errs, err := runGate(t, profile(t, ""))
	if err == nil || !strings.Contains(errs, "empty") {
		t.Errorf("%v %q", err, errs)
	}
	// A mode line and no block: nothing to cover, 100% of nothing.
	out, _, err := runGate(t, profile(t, "mode: set\n"))
	if err != nil || out != "coverage: 100.000% (0 of 0 statements)\n" {
		t.Errorf("%v %q", err, out)
	}
}

func TestGateRefusesWhatItCannotRead(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"many", "mode: set\na.go:1.1,2.2 1 1 1\n", "has a bad count"},
		{"no fields", "mode: set\nnothing\n", "is not a block"},
		{"no mode", "a.go:1.1,2.2 1 1\n", "line 1:"},
		{"statements", "mode: set\na.go:1.1,2.2 x 1\n", "has a bad count"},
		{"count", "mode: set\na.go:1.1,2.2 1 y\n", "has a bad count"},
		{"negative", "mode: set\na.go:1.1,2.2 1 -1\n", "has a bad count"},
		{"neg stmts", "mode: set\na.go:1.1,2.2 -1 1\n", "has a bad count"},
		{"few fields", "mode: set\na.go:1.1,2.2 1\n", `line 2: "a.go:1.1,2.2 1" is not a block`},
	} {
		if _, errs, err := runGate(t, profile(t, tc.body)); err == nil || !strings.HasPrefix(errs, "covgate: ") || !strings.Contains(errs, tc.want) {
			t.Errorf("%s: %v %q", tc.name, err, errs)
		}
	}
	if _, errs, err := runGate(t, filepath.Join(t.TempDir(), "absent")); err == nil || !strings.HasPrefix(errs, "covgate: open ") || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("absent: %v %q", err, errs)
	}
	if _, _, err := runGate(t); err == nil {
		t.Error("no argument")
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errors.New("disk fell over") }

func TestGateReadError(t *testing.T) {
	var o, e bytes.Buffer
	if err := gate(brokenReader{}, &o, &e); err == nil || !strings.Contains(e.String(), "disk fell over") {
		t.Errorf("%v %q", err, e.String())
	}
}

func TestMain_(t *testing.T) {
	var code []int
	old := osExit
	osExit = func(c int) { code = append(code, c) }
	defer func() { osExit = old }()
	oldArgs := os.Args
	defer func() { os.Args = oldArgs }()

	os.Args = []string{"covgate", profile(t, "mode: set\na.go:1.1,2.2 1 1\n")}
	main()
	if len(code) != 0 {
		t.Errorf("a covered profile exited %v", code)
	}
	os.Args = []string{"covgate", profile(t, "mode: set\na.go:1.1,2.2 1 0\n")}
	main()
	if len(code) != 1 || code[0] != 1 {
		t.Errorf("an uncovered profile exited %v", code)
	}
}
