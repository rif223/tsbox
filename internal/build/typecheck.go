package build

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Type check of v8/quickjs boxes: esbuild only strips types, so before bundling tsc of TypeScript 7 (a static
// Go binary, pinned in runtimes/versions.env, installed in the image at /opt/tsbox/typescript) checks the
// script, with the settings deno bundle --check had: strict, every file a module, imports as the bundle
// resolves them (relative files, JSON, @tsbox/core and the active SDKs). The globals are those the runtime
// really has (runtimes/types: TypeScript's web worker declarations without the globals the runtime lacks), so
// Deno.*, fetch without an SDK or indexedDB fail here instead of at run time. A script's own tsconfig.json is
// not read. Like the build itself the check runs in the build sandbox under gVisor and Firecracker.

// TypeCheck names the checker (paths as seen by the build: in the sandbox or on the host).
type TypeCheck struct {
	TSC     string // the tsc binary; its lib files lie next to it
	Types   string // declarations of the runtime's globals
	Version string // TypeScript version (messages, build cache key)
}

// typeCheckTimeout bounds one check (tsc needs well under a second for a typical script).
const typeCheckTimeout = 2 * time.Minute

var fileURLSpec = regexp.MustCompile(`"(file://[^"]+)"`)

// tsDiag matches a diagnostic of tsc (--pretty false): file(line,col): error TS1234: ...
var tsDiag = regexp.MustCompile(`\(\d+,\d+\): error TS\d+:`)

// writeCheck writes the check's entry and tsconfig into hostDir and returns the tsconfig's path as the checker
// sees it (seenDir: hostDir in the build sandbox, or hostDir itself). entry is the generated build entry,
// imports maps specifiers to file: URLs (both as the checker sees them).
func writeCheck(tc TypeCheck, entry string, imports map[string]string, hostDir, seenDir string) (string, error) {
	var convErr error
	entry = fileURLSpec.ReplaceAllStringFunc(entry, func(m string) string { // tsc resolves paths, not file: URLs
		p, err := fromFileURL(m[1 : len(m)-1])
		if err != nil {
			convErr = err
		}
		b, _ := json.Marshal(filepath.ToSlash(p))
		return string(b)
	})
	if convErr != nil {
		return "", convErr
	}
	paths := map[string][]string{}
	for spec, u := range imports {
		p, err := fromFileURL(u)
		if err != nil {
			return "", err
		}
		paths[spec] = []string{filepath.ToSlash(p)}
	}
	if err := os.WriteFile(filepath.Join(hostDir, "check.ts"), []byte(entry), 0o644); err != nil {
		return "", err
	}
	seen := func(name string) string { return strings.TrimSuffix(filepath.ToSlash(seenDir), "/") + "/" + name }
	cfg := map[string]any{
		"compilerOptions": map[string]any{
			"strict": true, "noEmit": true, "target": "esnext", "module": "esnext", "moduleResolution": "bundler",
			"moduleDetection": "force", "allowImportingTsExtensions": true, "resolveJsonModule": true,
			"allowJs": true, "checkJs": false, "skipLibCheck": true, "types": []string{}, "lib": []string{"esnext"},
			"noErrorTruncation": true, "paths": paths,
		},
		"files": []string{seen("check.ts"), filepath.ToSlash(tc.Types)},
	}
	b, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(hostDir, "tsconfig.check.json"), b, 0o644); err != nil {
		return "", err
	}
	return seen("tsconfig.check.json"), nil
}

// runCheck runs tsc on tsconfig in cwd (diagnostics are relative to it); strip is removed from the output.
func runCheck(ctx context.Context, tc TypeCheck, tsconfig, cwd, strip string) error {
	ctx, cancel := context.WithTimeout(ctx, typeCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, tc.TSC, "-p", tsconfig, "--pretty", "false")
	cmd.Dir = cwd
	cmd.Env = []string{"PATH=/usr/bin:/bin", "NO_COLOR=1"}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("type check aborted after %v", typeCheckTimeout)
	}
	var ee *exec.ExitError
	text := strings.TrimSpace(out.String())
	if !errors.As(err, &ee) || text == "" {
		return fmt.Errorf("type check (tsc %s): %w %s", tc.Version, err, text)
	}
	if strip != "" {
		text = strings.ReplaceAll(text, strings.TrimSuffix(filepath.ToSlash(strip), "/")+"/", "")
	}
	return &Error{Output: text + "\n", Hint: typeHint(text, tc)}
}

// typeHint explains the most common type errors of scripts moved from Deno.
func typeHint(text string, tc TypeCheck) string {
	switch {
	case strings.Contains(text, "Cannot find name 'Deno'"):
		return "Deno.* exists only in boxes of the runtime deno (--runtime deno). v8 and quickjs have @tsbox/core, " +
			"the SDKs and web APIs."
	case strings.Contains(text, "Cannot find name 'fetch'"):
		return "There is no global fetch in v8 and quickjs boxes: network access goes through an SDK (--sdk http)."
	}
	return fmt.Sprintf("Type error in the script: v8 and quickjs boxes are type-checked with TypeScript %s "+
		"against the APIs of their runtime (tsbox check shows the errors without starting).", tc.Version)
}
