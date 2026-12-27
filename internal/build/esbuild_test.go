package build

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEsbuildImports(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"main.ts": `import { add } from "./lib/math.ts";
import cfg from "./config.json" with { type: "json" };
import { sdk } from "@x/sdk";
const p = await import("./lib/plugin.ts");
const name = "plu" + "gin";
const q = await import("./lib/" + name + ".ts");
const r = await import(` + "`./plugins/${name}.ts`" + `);
const fs = await import("node:fs").catch(() => null);
console.log(add(2, 3) as number, cfg.name, sdk, p.hello("a"), q.hello("b"), r.id, fs);`,
		"lib/math.ts":       `export function add(a: number, b: number): number { return a + b; }`,
		"lib/plugin.ts":     `export function hello(w: string): string { return "hallo " + w; }`,
		"plugins/plugin.ts": `export const id = "PLUGIN-ID";`,
		"plugins/other.ts":  `export const id = "OTHER-ID";`,
		"config.json":       `{"name": "imptest"}`,
		"sdk/mod.ts":        `export const sdk: string = "SDK-OK";`,
	})
	out, inputs, err := esbuildBundle(filepath.Join(dir, "main.ts"),
		map[string]string{"@x/sdk": FileURL(filepath.Join(dir, "sdk/mod.ts"))}, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{"hallo ", "imptest", "SDK-OK", "PLUGIN-ID", "OTHER-ID", "sourceMappingURL=data:"} {
		if !strings.Contains(s, want) {
			t.Errorf("bundle lacks %q", want)
		}
	}
	if !strings.Contains(s, `import("node:fs")`) {
		t.Errorf("dynamic import of node:fs should stay in the bundle (it fails at run time)")
	}
	if strings.Contains(s, "as number") || strings.Contains(s, "await import(\"./") {
		t.Errorf("types or dynamic imports left in the bundle:\n%s", s)
	}
	if len(inputs) != 7 {
		t.Errorf("inputs = %v", inputs)
	}
}

func TestEsbuildRefuses(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	writeFiles(t, outside, map[string]string{"secret.ts": `export const s = "SECRET";`})
	cases := map[string]string{
		`import x from "npm:left-pad"; console.log(x);`:                                                      "remote, npm",
		`import x from "jsr:@std/path"; console.log(x);`:                                                     "remote, npm",
		`import x from "https://example.com/x.ts"; console.log(x);`:                                          "remote, npm",
		`import x from "node:fs"; console.log(x);`:                                                           "remote, npm",
		`import x from "lodash"; console.log(x);`:                                                            "not a dependency",
		`import { s } from "` + filepath.ToSlash(filepath.Join(outside, "secret.ts")) + `"; console.log(s);`: "outside the build context",
		`import { s } from "./link/secret.ts"; console.log(s);`:                                              "outside the build context",
		`import t from "./data.txt"; console.log(t);`:                                                        "unsupported file type",
		`const x: number = ;`:                                                                                "Unexpected",
	}
	writeFiles(t, dir, map[string]string{"data.txt": "x"})
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
	}
	for src, want := range cases {
		if runtime.GOOS == "windows" && strings.Contains(src, "./link/") {
			continue
		}
		writeFiles(t, dir, map[string]string{"main.ts": src})
		_, _, err := esbuildBundle(filepath.Join(dir, "main.ts"), nil, []string{dir})
		var be *Error
		if !errors.As(err, &be) || !strings.Contains(be.Output, want) {
			t.Errorf("%s: want error with %q, got %v", src, want, err)
		}
		if err != nil && strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: error shows the outside file", src)
		}
	}
}

func TestEsbuildHostBundle(t *testing.T) {
	dir, store := t.TempDir(), t.TempDir()
	writeFiles(t, dir, map[string]string{"main.ts": `import * as core from "@tsbox/core"; console.log(Object.keys(core).length as number);`})
	a, err := Bundle(t.Context(), Options{StoreDir: store, Esbuild: true, Toolchain: "esbuild " + EsbuildVersion}, filepath.Join(dir, "main.ts"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(a.Path)
	if !strings.Contains(string(b), "tsbox") || a.Cached {
		t.Fatalf("bundle %d bytes, cached %v", len(b), a.Cached)
	}
	a2, err := Bundle(t.Context(), Options{StoreDir: store, Esbuild: true, Toolchain: "esbuild " + EsbuildVersion}, filepath.Join(dir, "main.ts"))
	if err != nil || !a2.Cached || a2.SHA256 != a.SHA256 {
		t.Fatalf("second build: %+v %v", a2, err)
	}
}

// The store and the script's directory behind a symbolic link (as macOS's temporary directory): the build cache
// must recognize them.
func TestEsbuildCacheBehindSymlink(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	if err := os.Mkdir(filepath.Join(real, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, filepath.Join(link, "src"), map[string]string{"main.ts": `import "./b.ts";`, "b.ts": `console.log(1);`})
	o := Options{StoreDir: filepath.Join(link, "store"), Esbuild: true, Toolchain: "esbuild " + EsbuildVersion}
	for i, cached := range []bool{false, true} {
		a, err := Bundle(t.Context(), o, filepath.Join(link, "src", "main.ts"))
		if err != nil || a.Cached != cached {
			t.Fatalf("build %d: %+v %v", i, a, err)
		}
	}
}

func TestEsbuildHint(t *testing.T) {
	for msg, want := range map[string]string{
		`import "@tsbox/kv" is not a dependency (only files ...)`: "--sdk kv",
		`import "lodash" is not a dependency (only files ...)`:    "Module \"lodash\" is unknown",
	} {
		if h := hint(msg); !strings.Contains(h, want) {
			t.Errorf("%s: hint %q", msg, h)
		}
	}
}
