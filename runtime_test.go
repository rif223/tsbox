package tsbox

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRuntimeSelection: allow list, default, tenant rules and the image's runtime list (dev driver reads
// TSBOX_RUNTIME_SPEC), without starting a box.
func TestRuntimeSelection(t *testing.T) {
	spec := filepath.Join(t.TempDir(), "runtime.json")
	if err := os.WriteFile(spec, []byte(`{"default":"v8","runtimes":[{"name":"v8","argv":["/a"]},{"name":"quickjs","argv":["/b"]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TSBOX_RUNTIME_SPEC", spec)
	noImage := WithRootFS(t.TempDir()) // not the runtime list of an image installed on this machine
	mk := func(opts ...Option) *Engine {
		e, err := New(t.Context(), append([]Option{noImage, WithDeno("/bin/true"), WithInit("/bin/true"), WithStateDir(t.TempDir())}, opts...)...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close(t.Context()) })
		return e
	}
	resolve := func(e *Engine, rt string, labels map[string]string) (string, error) {
		drv, err := e.driverFor("dev")
		if err != nil {
			t.Skip(err)
		}
		s, err := e.resolveRuntime(BoxSpec{Name: "x", Driver: "dev", Runtime: rt, Labels: labels}, drv)
		return s.Runtime, err
	}

	off := mk()
	if rt, err := resolve(off, "", nil); err != nil || rt != "" {
		t.Errorf("without WithRuntimes: %q %v", rt, err)
	}
	if _, err := resolve(off, "quickjs", nil); !errors.Is(err, ErrRuntimeNotAllowed) {
		t.Errorf("without WithRuntimes a runtime must be refused: %v", err)
	}

	e := mk(WithRuntimes([]string{"quickjs", "v8"}, "v8"))
	if rt, err := resolve(e, "", nil); err != nil || rt != "v8" {
		t.Errorf("default: %q %v", rt, err)
	}
	if rt, err := resolve(e, "quickjs", nil); err != nil || rt != "quickjs" {
		t.Errorf("quickjs: %q %v", rt, err)
	}
	if _, err := resolve(e, "deno", nil); !errors.Is(err, ErrRuntimeNotAllowed) || !strings.Contains(err.Error(), "allowed: quickjs, v8") {
		t.Errorf("not allowed: %v", err)
	}
	if _, err := resolve(e, "BAD!", nil); err == nil {
		t.Error("invalid name accepted")
	}

	// allowed by the operator, but not in the image
	e2 := mk(WithRuntimes([]string{"v8", "hermes"}, ""))
	if _, err := resolve(e2, "hermes", nil); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("not installed: %v", err)
	}

	et := mk(WithRuntimes([]string{"quickjs", "v8"}, "v8"),
		WithTenantRuntimes("tenant", map[string][]string{"a": {"quickjs"}, "*": {"quickjs", "v8"}}))
	if rt, err := resolve(et, "", map[string]string{"tenant": "a"}); err != nil || rt != "quickjs" {
		t.Errorf("tenant a default: %q %v", rt, err)
	}
	if _, err := resolve(et, "v8", map[string]string{"tenant": "a"}); !errors.Is(err, ErrRuntimeNotAllowed) || !strings.Contains(err.Error(), `tenant "a"`) {
		t.Errorf("tenant a v8: %v", err)
	}
	if rt, err := resolve(et, "v8", map[string]string{"tenant": "b"}); err != nil || rt != "v8" {
		t.Errorf("tenant b (rule *): %q %v", rt, err)
	}

	for _, bad := range [][]Option{
		{WithRuntimes(nil, "")},
		{WithRuntimes([]string{"v8"}, "quickjs")},
		{WithRuntimes([]string{"v8"}, ""), WithTenantRuntimes("tenant", map[string][]string{"a": {"quickjs"}})},
	} {
		if _, err := New(t.Context(), append([]Option{WithDeno("/bin/true"), WithInit("/bin/true"), WithStateDir(t.TempDir())}, bad...)...); err == nil {
			t.Error("invalid runtime options accepted")
		}
	}

	infos := e.Runtimes()
	if len(infos) != 2 || !infos[0].Installed || !infos[0].Allowed || !infos[0].Default || infos[0].Name != "v8" {
		t.Errorf("Runtimes: %+v", infos)
	}
}
