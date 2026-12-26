package tsbox

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The type check declares the globals listed in runtimes/types/<runtime>-globals.txt (runtimes/types/gen.py).
// The list must match what the runtime really has: a missing name makes correct scripts fail the check, an
// extra one lets a script through that fails at run time. Runs with TSBOX_TEST_RUNTIME=v8 or quickjs.
func TestRuntimeGlobals(t *testing.T) {
	rt := os.Getenv("TSBOX_TEST_RUNTIME")
	if rt != "v8" && rt != "quickjs" {
		t.Skip("TSBOX_TEST_RUNTIME is not v8 or quickjs")
	}
	b, err := os.ReadFile(filepath.Join("runtimes", "types", rt+"-globals.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			want = append(want, l)
		}
	}
	e, rec := newEngine(t)
	if ex := lastExit(t, runToEnd(t, e, one(t, "scripts/globals.ts", nil), time.Minute)); ex.Reason != ReasonExit || ex.Code != 0 {
		t.Fatalf("exit %+v", ex)
	}
	var got []string
	for _, m := range rec.messages("main") {
		if l, ok := strings.CutPrefix(m, "GLOBALS "); ok {
			got = slices.DeleteFunc(strings.Split(l, ","), func(s string) bool { return s == "constructor" })
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		var extra, missing []string
		for _, n := range got {
			if !slices.Contains(want, n) {
				extra = append(extra, n)
			}
		}
		for _, n := range want {
			if !slices.Contains(got, n) {
				missing = append(missing, n)
			}
		}
		t.Fatalf("runtimes/types/%s-globals.txt is out of date: the runtime also has %v, lacks %v", rt, extra, missing)
	}
}

// A type error stops the build of a v8/quickjs box, also in the build sandbox of gVisor and Firecracker.
func TestTypeErrorStopsBuild(t *testing.T) {
	rt := os.Getenv("TSBOX_TEST_RUNTIME")
	if rt != "v8" && rt != "quickjs" {
		t.Skip("TSBOX_TEST_RUNTIME is not v8 or quickjs")
	}
	e, _ := newEngine(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, err := e.Run(ctx, one(t, "scripts/typeerror.ts", nil))
	if err == nil || !strings.Contains(err.Error(), "typeerror.ts(2,7): error TS2322") {
		t.Fatalf("want the type error TS2322 at typeerror.ts(2,7), got %v", err)
	}
}
