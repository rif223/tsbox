package tsbox

// JavaScript runtime per box. A box names its runtime like its driver
// (BoxSpec.Runtime); the operator decides which runtimes boxes may use (WithRuntimes, tsbox daemon
// --allow-runtime/--default-runtime, per tenant WithTenantRuntimes). The image (rootfs) lists the runtimes
// it contains in /etc/tsbox/runtime.json (package rtspec); tsbox-init starts the scripts with the chosen one.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rif223/tsbox/internal/build"
	"github.com/rif223/tsbox/internal/driver"
	"github.com/rif223/tsbox/internal/fsutil"
	"github.com/rif223/tsbox/internal/rtspec"
)

// ErrRuntimeNotAllowed: the box names a runtime the operator did not allow.
var ErrRuntimeNotAllowed = errors.New("runtime not allowed")

// RuntimeInfo describes a JavaScript runtime (Info.Runtimes, tsbox doctor).
type RuntimeInfo struct {
	Name      string   `json:"name"`
	Installed bool     `json:"installed"`         // in the image's runtime list
	Allowed   bool     `json:"allowed"`           // boxes may choose it
	Default   bool     `json:"default,omitempty"` // boxes without a runtime get it
	Missing   []string `json:"missing,omitempty"` // web platform features it does not provide
	// Tenants that may use it, if tenant rules exist (WithTenantRuntimes); "*" = tenants without own rule.
	Tenants []string `json:"tenants,omitempty"`
}

type runtimeConfig struct {
	set         bool
	allowed     []string
	def         string
	tenantLabel string
	tenant      map[string][]string
}

// WithRuntimes allows boxes to choose one of the runtimes (BoxSpec.Runtime); boxes without a runtime get
// def ("" = the first allowed one). Without this option a box may not name a runtime and gets the image's
// default.
func WithRuntimes(allowed []string, def string) Option {
	return func(c *config) {
		c.rt.set, c.rt.allowed, c.rt.def = true, slices.Clone(allowed), def
		if c.rt.def == "" && len(allowed) > 0 {
			c.rt.def = allowed[0]
		}
	}
}

// WithTenantRuntimes restricts the runtimes per tenant (value of the label; key "*" = every tenant without
// an own entry, and boxes without the label). Only runtimes that WithRuntimes allows count.
func WithTenantRuntimes(label string, m map[string][]string) Option {
	return func(c *config) { c.rt.tenantLabel, c.rt.tenant = label, m }
}

// validateRuntimeConfig checks the options once at New.
func validateRuntimeConfig(c runtimeConfig) error {
	for _, n := range c.allowed {
		if !rtspec.NamePattern.MatchString(n) {
			return fmt.Errorf("invalid runtime name %q", n)
		}
	}
	if c.set && len(c.allowed) == 0 {
		return errors.New("WithRuntimes: no runtime allowed")
	}
	if c.def != "" && !slices.Contains(c.allowed, c.def) {
		return fmt.Errorf("default runtime %q is not among the allowed ones (%s)", c.def, strings.Join(c.allowed, ", "))
	}
	if len(c.tenant) > 0 && c.tenantLabel == "" {
		return errors.New("tenant runtimes need a tenant label")
	}
	for t, l := range c.tenant {
		for _, n := range l {
			if !slices.Contains(c.allowed, n) {
				return fmt.Errorf("tenant %q: runtime %q is not allowed for the daemon (allowed: %s)", t, n, strings.Join(c.allowed, ", "))
			}
		}
	}
	return nil
}

// allowedFor returns the runtimes a box with these labels may use and its default.
func (c runtimeConfig) allowedFor(labels map[string]string) ([]string, string, string) {
	if len(c.tenant) == 0 {
		return c.allowed, c.def, ""
	}
	t := labels[c.tenantLabel]
	l, ok := c.tenant[t]
	who := fmt.Sprintf("tenant %q", t)
	if !ok || t == "" {
		l, ok = c.tenant["*"]
		who = fmt.Sprintf("tenant %q (rule *)", t)
	}
	if !ok {
		return c.allowed, c.def, ""
	}
	def := c.def
	if !slices.Contains(l, def) {
		def = ""
		if len(l) > 0 {
			def = l[0]
		}
	}
	return l, def, who
}

// resolveRuntime fills in the default runtime and refuses runtimes the operator did not allow or the image
// does not contain.
func (e *Engine) resolveRuntime(spec BoxSpec, drv driver.Driver) (BoxSpec, error) {
	c := e.cfg.rt
	if spec.Runtime != "" && !rtspec.NamePattern.MatchString(spec.Runtime) {
		return spec, fmt.Errorf("invalid runtime name %q", spec.Runtime)
	}
	if !c.set {
		if spec.Runtime != "" {
			return spec, fmt.Errorf("%w: runtime %q: this daemon offers no runtime choice (tsbox daemon --allow-runtime)", ErrRuntimeNotAllowed, spec.Runtime)
		}
		return spec, nil
	}
	allowed, def, who := c.allowedFor(spec.Labels)
	if spec.Runtime == "" {
		if def == "" {
			return spec, fmt.Errorf("%w: %s may use no runtime", ErrRuntimeNotAllowed, who)
		}
		spec.Runtime = def
	}
	if !slices.Contains(allowed, spec.Runtime) {
		if who == "" {
			who = "this daemon"
		}
		return spec, fmt.Errorf("%w: runtime %q is not allowed for %s (allowed: %s; tsbox daemon --allow-runtime)",
			ErrRuntimeNotAllowed, spec.Runtime, who, strings.Join(allowed, ", "))
	}
	f, err := e.imageRuntimes(drv, spec.Profile)
	if err != nil {
		return spec, err
	}
	if f != nil {
		if _, err := f.Select(spec.Runtime); err != nil {
			return spec, err
		}
	}
	return spec, nil
}

// imageRuntimes reads the runtime list of the image a box of drv/profile starts with (nil: unknown or no
// list; tsbox-init then decides).
func (e *Engine) imageRuntimes(drv driver.Driver, profile string) (*rtspec.File, error) {
	if drv != nil && drv.Name() == "dev" {
		if p := os.Getenv("TSBOX_RUNTIME_SPEC"); p != "" {
			return rtspec.Load(p)
		}
		return nil, nil
	}
	dir := ""
	if drv != nil {
		d, _, err := e.profileRootFS(drv, profile)
		if err != nil {
			return nil, err
		}
		dir = d
	}
	if dir == "" {
		dir = e.cfg.rootfs
	}
	if dir == "" {
		dir = "/var/lib/tsbox/rootfs"
	}
	return rtspec.Load(filepath.Join(dir, rtspec.ImagePath))
}

// Runtimes lists the runtimes of the default image (else of TSBOX_RUNTIME_SPEC) and the allowed ones
// (tsbox doctor).
func (e *Engine) Runtimes() []RuntimeInfo {
	var out []RuntimeInfo
	f, _ := e.imageRuntimes(nil, "")
	if p := os.Getenv("TSBOX_RUNTIME_SPEC"); f == nil && p != "" { // dev driver only
		f, _ = rtspec.Load(p)
	}
	c := e.cfg.rt
	idx := map[string]int{}
	add := func(n string) *RuntimeInfo {
		if i, ok := idx[n]; ok {
			return &out[i]
		}
		idx[n] = len(out)
		out = append(out, RuntimeInfo{Name: n})
		return &out[len(out)-1]
	}
	if f != nil {
		for _, r := range f.Runtimes {
			ri := add(r.Name)
			ri.Installed, ri.Missing = true, r.Missing
			if !c.set {
				ri.Allowed = r.Name == f.Default
				ri.Default = ri.Allowed
			}
		}
	}
	for _, n := range c.allowed {
		ri := add(n)
		ri.Allowed, ri.Default = true, n == c.def
	}
	for t, l := range c.tenant {
		for _, n := range l {
			ri := add(n)
			ri.Tenants = append(ri.Tenants, t)
		}
	}
	for i := range out {
		slices.Sort(out[i].Tenants)
	}
	return out
}

// runtimeOf is the runtime the scripts of a box run with: its own, else the image's default, "deno" for an image
// without runtime list.
func (e *Engine) runtimeOf(drv driver.Driver, spec BoxSpec) string {
	if spec.Runtime != "" {
		return spec.Runtime
	}
	f, err := e.imageRuntimes(drv, spec.Profile)
	if err != nil || f == nil {
		return "deno"
	}
	return f.Default
}

// runtimeKey extends the RSS baseline key: the baseline is a property of the runtime binary.
func runtimeKey(rt string) string {
	if rt == "" {
		return ""
	}
	return "|rt=" + rt
}

// typeCheck is the type check of the scripts of runtime rt built with drv (typecheck.go in internal/build), and
// its part of the build cache key: TypeScript version and the hash of the runtime's declarations. The checker
// comes from the image the build sandbox runs in (gvisor, firecracker: the default image); an image with a
// runtime list but without one is refused, so a v8/quickjs box is never built unchecked there. The dev driver
// checks when TSBOX_RUNTIME_SPEC names a checker and warns once otherwise.
func (e *Engine) typeCheck(drv driver.Driver, rt string) (*build.TypeCheck, string, error) {
	f, err := e.imageRuntimes(drv, "")
	if err != nil || f == nil {
		return nil, "", err // no runtime list: nothing to check against (dev with the host's Deno)
	}
	r, err := f.Select(rt)
	if err != nil {
		return nil, "", err
	}
	if f.TypeScript == nil || r.Types == "" {
		if drv != nil && drv.Name() == "dev" {
			e.noCheckWarn.Do(func() {
				e.cfg.logger.Warn("dev: TSBOX_RUNTIME_SPEC names no type checker (typescript, types): scripts are not type-checked")
			})
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("the image has no type checker for the runtime %s (typescript and types in %s): "+
			"rebuild it with the runtimes of this tsbox (make runtimes rootfs, tsbox setup --force --runtimes <dir>)", rt, rtspec.ImagePath)
	}
	host := r.Types // the declarations as the host reads them, for the cache key
	if drv != nil && drv.Name() != "dev" {
		dir, _, err := e.profileRootFS(drv, "")
		if err != nil {
			return nil, "", err
		}
		if dir == "" {
			dir = e.cfg.rootfs
		}
		host = filepath.Join(dir, r.Types)
	}
	sum, err := fsutil.FileSHA256(host)
	if err != nil {
		return nil, "", fmt.Errorf("type declarations of the runtime %s: %w", rt, err)
	}
	tc := &build.TypeCheck{TSC: f.TypeScript.TSC, Types: r.Types, Version: f.TypeScript.Version}
	return tc, " tsc " + tc.Version + " types " + sum[:16], nil
}
