package build

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/rif223/tsbox/internal/fsutil"
)

// EsbuildVersion is the esbuild Go module tsbox is built with (go.mod); part of the build cache key.
const EsbuildVersion = "0.28.2"

// Bundling without Deno: esbuild as a Go library. It parses and bundles, it never runs code. Under gVisor and
// Firecracker it runs in the build sandbox (tsbox __bundle, the same sandbox deno bundle used), on the host
// (dev driver) in the daemon. Rules, the same as for deno bundle:
//   - imports: files (relative or absolute paths, file: URLs), JSON, @tsbox/core and the active SDKs (import
//     map); dynamic import() with a fixed path or a template pattern such as `./plugins/${name}.ts` is
//     resolved at build time and ends up in the bundle (the runtimes load no modules);
//   - refused: bare package names that are not in the import map, npm:, jsr:, node:, http(s):, data: and
//     every other URL scheme (a dynamic import() of one stays in the bundle and fails when it runs);
//   - with roots (the build sandbox: /src, /core, /sdk, /work) no file outside them is read, symbolic links
//     included.
//
// esbuild only strips types: there is no type check (Deno boxes keep deno bundle --check).

const maxSourceFile = 16 << 20

var schemeRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)

// esbuildBundle bundles entry. imports maps bare specifiers to file: URLs. roots (if any) are the only
// directories files may be read from. Returns the bundle (ESM, inline source map) and the files read.
func esbuildBundle(entry string, imports map[string]string, roots []string) ([]byte, []string, error) {
	var real []string
	for _, r := range roots {
		if p, err := filepath.EvalSymlinks(r); err == nil {
			real = append(real, p)
		}
	}
	var mu sync.Mutex
	var inputs []string
	plugin := api.Plugin{Name: "tsbox", Setup: func(b api.PluginBuild) {
		b.OnResolve(api.OnResolveOptions{Filter: ".*"}, func(a api.OnResolveArgs) (api.OnResolveResult, error) {
			p := a.Path
			if target, ok := imports[p]; ok {
				f, err := fromFileURL(target)
				return api.OnResolveResult{Path: f}, err
			}
			switch {
			case strings.HasPrefix(p, "file:"):
				f, err := fromFileURL(p)
				return api.OnResolveResult{Path: f}, err
			case filepath.IsAbs(p) || strings.HasPrefix(p, "./") || strings.HasPrefix(p, "../") || p == "." || p == "..":
				return api.OnResolveResult{}, nil // esbuild resolves it (extensions, directories); OnLoad checks it
			case a.Kind == api.ResolveJSDynamicImport:
				// import("npm:x") and the like stay in the bundle and fail when they run (the runtimes load no
				// modules), as with Deno: code may probe for optional modules.
				return api.OnResolveResult{Path: p, External: true}, nil
			case schemeRe.MatchString(p):
				return api.OnResolveResult{}, fmt.Errorf("import %q is not supported: remote, npm, jsr and node imports are disabled (only files of the script's directory, @tsbox/core and the active SDKs)", p)
			}
			return api.OnResolveResult{}, fmt.Errorf("import %q is not a dependency (only files of the script's directory, @tsbox/core and the active SDKs can be imported)", p)
		})
		b.OnLoad(api.OnLoadOptions{Filter: ".*", Namespace: "file"}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			loader, ok := loaderFor(a.Path)
			if !ok {
				return api.OnLoadResult{}, fmt.Errorf("%s: unsupported file type (.ts, .tsx, .mts, .js, .mjs, .jsx, .json)", filepath.Base(a.Path))
			}
			p, err := filepath.EvalSymlinks(a.Path)
			if err != nil {
				return api.OnLoadResult{}, err
			}
			if len(real) > 0 && !within(p, real) {
				return api.OnLoadResult{}, fmt.Errorf("%s is outside the build context", a.Path)
			}
			st, err := os.Stat(p)
			if err != nil {
				return api.OnLoadResult{}, err
			}
			if !st.Mode().IsRegular() || st.Size() > maxSourceFile {
				return api.OnLoadResult{}, fmt.Errorf("%s: not a regular file or larger than %d MiB", a.Path, maxSourceFile>>20)
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return api.OnLoadResult{}, err
			}
			mu.Lock()
			inputs = append(inputs, p)
			mu.Unlock()
			s := string(b)
			return api.OnLoadResult{Contents: &s, Loader: loader, ResolveDir: filepath.Dir(a.Path)}, nil
		})
	}}
	dir := filepath.Dir(entry)
	res := api.Build(api.BuildOptions{
		EntryPoints:       []string{entry},
		Outfile:           filepath.Join(dir, "out.js"),
		AbsWorkingDir:     dir,
		Bundle:            true,
		Write:             false,
		Format:            api.FormatESModule,
		Platform:          api.PlatformNeutral,
		Target:            api.ES2022,
		Sourcemap:         api.SourceMapInline,
		SourcesContent:    api.SourcesContentInclude,
		Charset:           api.CharsetUTF8,
		LogLevel:          api.LogLevelSilent,
		ResolveExtensions: []string{".ts", ".tsx", ".mts", ".js", ".mjs", ".jsx", ".json"},
		MainFields:        []string{},
		TsconfigRaw:       `{"compilerOptions":{"verbatimModuleSyntax":false}}`,
		Plugins:           []api.Plugin{plugin},
	})
	if len(res.Errors) > 0 {
		return nil, nil, &Error{Output: formatMessages(res.Errors, dir), Hint: hint(formatMessages(res.Errors, dir))}
	}
	if len(res.OutputFiles) != 1 {
		return nil, nil, fmt.Errorf("esbuild returned %d output files", len(res.OutputFiles))
	}
	sort.Strings(inputs)
	return res.OutputFiles[0].Contents, inputs, nil
}

func loaderFor(p string) (api.Loader, bool) {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".ts", ".mts", ".cts":
		return api.LoaderTS, true
	case ".tsx":
		return api.LoaderTSX, true
	case ".js", ".mjs", ".cjs":
		return api.LoaderJS, true
	case ".jsx":
		return api.LoaderJSX, true
	case ".json":
		return api.LoaderJSON, true
	}
	return api.LoaderNone, false
}

func formatMessages(msgs []api.Message, dir string) string {
	var b strings.Builder
	for _, m := range msgs {
		text := m.Text
		if m.PluginName != "" && m.Detail == nil {
			text = strings.TrimPrefix(text, "[plugin tsbox] ")
		}
		if l := m.Location; l != nil {
			f := l.File
			if r, err := filepath.Rel(dir, f); err == nil && !strings.HasPrefix(r, "..") {
				f = r
			}
			fmt.Fprintf(&b, "error: %s\n    at %s:%d:%d\n", text, filepath.ToSlash(f), l.Line, l.Column+1)
			if l.LineText != "" {
				fmt.Fprintf(&b, "    %s\n", strings.TrimSpace(l.LineText))
			}
		} else {
			fmt.Fprintf(&b, "error: %s\n", text)
		}
	}
	return b.String()
}

// fromFileURL turns a file: URL into a path (Windows: file:///C:/x → C:\x).
func fromFileURL(s string) (string, error) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") {
		return "", fmt.Errorf("invalid file URL %q", s)
	}
	p := u.Path
	if runtime.GOOS == "windows" && len(p) > 2 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p), nil
}

// esbuildHost builds on the host (dev driver): import map from coreDir and the SDKs, no root restriction (the
// dev driver runs scripts on the host anyway). Returns the artifact and the files read (for the build cache).
func esbuildHost(ctx context.Context, o Options, src, work, coreDir string) (Artifact, []string, error) {
	tmp, err := os.MkdirTemp(work, "e-")
	if err != nil {
		return Artifact{}, nil, err
	}
	defer fsutil.RemoveAll(tmp)
	imports := map[string]string{
		"@tsbox/core":        FileURL(filepath.Join(coreDir, "mod.ts")),
		"@tsbox/core/boot":   FileURL(filepath.Join(coreDir, "boot.ts")),
		"@tsbox/core/worker": FileURL(filepath.Join(coreDir, "worker.ts")),
	}
	for name, p := range o.Imports {
		abs, err := filepath.Abs(p)
		if err != nil {
			return Artifact{}, nil, err
		}
		imports[name] = FileURL(abs)
	}
	entry := filepath.Join(tmp, "entry.ts")
	entrySrc := entryFor(src, FileURL(src))
	if err := os.WriteFile(entry, []byte(entrySrc), 0o600); err != nil {
		return Artifact{}, nil, err
	}
	if o.Check != nil {
		cfg, err := writeCheck(*o.Check, entrySrc, imports, tmp, tmp)
		if err != nil {
			return Artifact{}, nil, err
		}
		if err := runCheck(ctx, *o.Check, cfg, filepath.Dir(src), tmp); err != nil {
			return Artifact{}, nil, err
		}
	}
	out, inputs, err := esbuildBundle(entry, imports, nil)
	if err != nil {
		var be *Error
		if errors.As(err, &be) {
			be.Output = strings.ReplaceAll(be.Output, filepath.ToSlash(tmp)+"/", "")
		}
		return Artifact{}, nil, err
	}
	out = fixSourceMap(out, func(s string) string {
		if strings.Contains(s, "://") {
			return s
		}
		p := filepath.Join(tmp, filepath.FromSlash(s))
		if p == entry {
			return "entry.ts"
		}
		return FileURL(p)
	})
	a, err := Store(o.StoreDir, out)
	return a, inputs, err
}

// BundleMain is "tsbox __bundle --import-map <file> [--root <dir>]... [--check <tsconfig> --tsc <tsc>
// --ts-version <v> --check-cwd <dir>] <entry>" in the build sandbox: the bundle goes to stdout, diagnostics to
// stderr (exit 1). With --check the script is type-checked first (typecheck.go).
func BundleMain(args []string) int {
	fs := flag.NewFlagSet("__bundle", flag.ContinueOnError)
	imap := fs.String("import-map", "", "import map (JSON, imports: specifier → file: URL)")
	check := fs.String("check", "", "tsconfig of the type check (written by the host)")
	tsc := fs.String("tsc", "", "tsc binary of the type check")
	tsVersion := fs.String("ts-version", "", "TypeScript version (messages)")
	checkCwd := fs.String("check-cwd", "/", "directory type errors are reported relative to")
	var roots multiFlag
	fs.Var(&roots, "root", "directory files may be read from (repeatable)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 || *imap == "" {
		fmt.Fprintln(os.Stderr, "usage: tsbox __bundle --import-map <file> [--root <dir>]... <entry>")
		return 2
	}
	var m struct {
		Imports map[string]string `json:"imports"`
	}
	b, err := os.ReadFile(*imap)
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "import map:", err)
		return 1
	}
	if *check != "" {
		if err := runCheck(context.Background(), TypeCheck{TSC: *tsc, Version: *tsVersion}, *check, *checkCwd, ""); err != nil {
			var be *Error
			if errors.As(err, &be) {
				fmt.Fprint(os.Stderr, be.Output)
			} else {
				fmt.Fprintln(os.Stderr, err)
			}
			return 1
		}
	}
	out, _, err := esbuildBundle(fs.Arg(0), m.Imports, roots)
	if err != nil {
		var be *Error
		if errors.As(err, &be) {
			fmt.Fprint(os.Stderr, be.Output)
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		return 1
	}
	if _, err := bytes.NewReader(out).WriteTo(os.Stdout); err != nil {
		return 1
	}
	return 0
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }
