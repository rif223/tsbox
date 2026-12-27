// Package rtspec reads the runtime list of a box image .
//
// /etc/tsbox/runtime.json in the rootfs (or the file of TSBOX_RUNTIME_SPEC for the dev driver) names the
// JavaScript runtimes the image contains. Two forms are accepted:
//
//	{"name": "v8", "argv": [...], ...}                                  one runtime (older images)
//	{"default": "v8", "runtimes": [{"name": "v8", ...}, {"name": "quickjs", ...}]}
//
// tsbox-init picks one by name (--runtime); tsboxd reads the same file to validate boxes and for doctor.
package rtspec

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// ImagePath is the runtime list inside a box image.
const ImagePath = "/etc/tsbox/runtime.json"

// NamePattern are valid runtime names (they end up on the init command line).
var NamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,31}$`)

// Runtime is one JavaScript runtime of an image. Placeholders in Argv: {artifact}, {sid}, {params} (the
// element is dropped without parameters), {heapMiB}.
type Runtime struct {
	Name      string   `json:"name"`
	Argv      []string `json:"argv"`
	Env       []string `json:"env,omitempty"`
	Calibrate []string `json:"calibrate,omitempty"` // idle process of about 1.5 s for the RSS baseline
	// Builtin "deno": the image's Deno (/usr/local/bin/deno) with tsbox's own command line; Argv stays empty.
	Builtin string `json:"builtin,omitempty"`
	// Missing lists web platform features this runtime does not provide (informational: doctor, error hints).
	Missing []string `json:"missing,omitempty"`
	// Types are the declarations of the runtime's globals (runtimes/types): with File.TypeScript the scripts
	// of the runtime are type-checked against them.
	Types string `json:"types,omitempty"`
}

// TypeScript is the type checker of an image: tsc of TypeScript 7 (a static binary, its lib files next to it).
type TypeScript struct {
	TSC     string `json:"tsc"`
	Version string `json:"version"`
}

// File is the runtime list of an image.
type File struct {
	Default    string      `json:"default,omitempty"`
	Runtimes   []Runtime   `json:"runtimes"`
	TypeScript *TypeScript `json:"typescript,omitempty"`
}

// Load reads a runtime list. A missing file is (nil, nil): the image only has Deno.
func Load(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return Parse(path, b)
}

// Parse decodes a runtime list (either form) and validates it.
func Parse(path string, b []byte) (*File, error) {
	var f File
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(b, &probe); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, list := probe["runtimes"]; list {
		if err := json.Unmarshal(b, &f); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	} else {
		var r Runtime
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		f = File{Default: r.Name, Runtimes: []Runtime{r}}
	}
	if len(f.Runtimes) == 0 {
		return nil, fmt.Errorf("%s: no runtimes", path)
	}
	seen := map[string]bool{}
	for _, r := range f.Runtimes {
		if !NamePattern.MatchString(r.Name) {
			return nil, fmt.Errorf("%s: invalid runtime name %q", path, r.Name)
		}
		if seen[r.Name] {
			return nil, fmt.Errorf("%s: runtime %q listed twice", path, r.Name)
		}
		seen[r.Name] = true
		switch {
		case r.Builtin != "" && r.Builtin != "deno":
			return nil, fmt.Errorf("%s: runtime %q: unknown builtin %q (only deno)", path, r.Name, r.Builtin)
		case r.Builtin != "" && len(r.Argv) > 0:
			return nil, fmt.Errorf("%s: runtime %q: builtin and argv exclude each other", path, r.Name)
		case r.Builtin == "" && len(r.Argv) == 0:
			return nil, fmt.Errorf("%s: runtime %q: argv is empty", path, r.Name)
		}
	}
	if t := f.TypeScript; t != nil && (t.TSC == "" || t.Version == "") {
		return nil, fmt.Errorf("%s: typescript needs tsc and version", path)
	}
	if f.Default == "" {
		f.Default = f.Runtimes[0].Name
	}
	if !seen[f.Default] {
		return nil, fmt.Errorf("%s: default runtime %q is not in the list", path, f.Default)
	}
	return &f, nil
}

// Names lists the runtimes in file order.
func (f *File) Names() []string {
	var n []string
	for _, r := range f.Runtimes {
		n = append(n, r.Name)
	}
	return n
}

// Get returns a runtime by name (nil if missing).
func (f *File) Get(name string) *Runtime {
	for i := range f.Runtimes {
		if f.Runtimes[i].Name == name {
			return &f.Runtimes[i]
		}
	}
	return nil
}

// Select returns the runtime name ("" = the default) or an error naming the installed ones.
func (f *File) Select(name string) (*Runtime, error) {
	if name == "" {
		name = f.Default
	}
	if r := f.Get(name); r != nil {
		return r, nil
	}
	return nil, fmt.Errorf("runtime %q is not installed in this image (installed: %s)", name, strings.Join(f.Names(), ", "))
}
