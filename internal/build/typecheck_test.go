package build

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// testTypeCheck is the checker of out/runtimes (runtimes/build.sh typescript) or of TSBOX_TEST_TYPESCRIPT.
func testTypeCheck(t *testing.T, rt string) *TypeCheck {
	t.Helper()
	dir := os.Getenv("TSBOX_TEST_TYPESCRIPT")
	if dir == "" {
		_, file, _, _ := runtime.Caller(0)
		dir = filepath.Join(filepath.Dir(file), "..", "..", "out", "runtimes", "typescript")
	}
	tc := &TypeCheck{TSC: filepath.Join(dir, "tsc"), Types: filepath.Join(dir, rt+".d.ts"), Version: "test"}
	if runtime.GOOS == "windows" {
		tc.TSC += ".exe"
	}
	if _, err := os.Stat(tc.TSC); err != nil {
		t.Skip("no tsc (runtimes/build.sh typescript or TSBOX_TEST_TYPESCRIPT)")
	}
	return tc
}

func TestTypeCheck(t *testing.T) {
	for _, rt := range []string{"v8", "quickjs"} {
		tc := testTypeCheck(t, rt)
		cases := []struct {
			name, src string
			want      string // "" = builds; otherwise part of the diagnostics
			hint      string
		}{
			{"ok", "import { script } from \"@tsbox/core\";\nimport cfg from \"./cfg.json\" with { type: \"json\" };\nconsole.log(script.name, cfg.n + 1, new URL(\"https://x\").host);\n", "", ""},
			{"worker", "export default { fetch(req: Request): Response { return new Response(req.url); } };\n", "", ""},
			{"type error", "const n: number = \"one\";\nconsole.log(n);\n", "main.ts(1,7): error TS2322", "type-checked with TypeScript"},
			{"Deno", "console.log(Deno.version);\n", "Cannot find name 'Deno'", "--runtime deno"},
			{"fetch", "await fetch(\"https://example.com\");\n", "Cannot find name 'fetch'", "--sdk http"},
			{"web worker global the runtime lacks", "console.log(indexedDB);\n", "Cannot find name 'indexedDB'", ""},
		}
		for _, c := range cases {
			t.Run(rt+"/"+c.name, func(t *testing.T) {
				dir := t.TempDir()
				src := filepath.Join(dir, "main.ts")
				if err := os.WriteFile(src, []byte(c.src), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "cfg.json"), []byte(`{"n": 1}`), 0o644); err != nil {
					t.Fatal(err)
				}
				_, err := Bundle(context.Background(), Options{StoreDir: filepath.Join(dir, "store"), Esbuild: true, Check: tc, NoCache: true}, src)
				if c.want == "" {
					if err != nil {
						t.Fatalf("build failed: %v", err)
					}
					return
				}
				var be *Error
				if !errors.As(err, &be) || !strings.Contains(be.Output, c.want) {
					t.Fatalf("want a type error with %q, got %v", c.want, err)
				}
				if strings.Contains(be.Output, filepath.ToSlash(dir)) {
					t.Errorf("diagnostics contain the build directory: %s", be.Output)
				}
				if c.hint != "" && !strings.Contains(be.Hint, c.hint) {
					t.Errorf("hint %q, want %q", be.Hint, c.hint)
				}
			})
		}
	}
}
