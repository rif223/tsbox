package main

// JavaScript runtime per box (rtbench multi-runtime prototype): daemon options and doctor output.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/rif223/tsbox"
	"github.com/rif223/tsbox/manifest"
)

// splitList splits "a,b" or "a+b" into names (empty elements dropped).
func splitList(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '+' || r == ' ' }) {
		out = append(out, p)
	}
	return out
}

// runtimeOptions turns --allow-runtime, --default-runtime and --tenant-runtime into engine options.
func runtimeOptions(allow, def, tenantLabel string, tenant []string) ([]tsbox.Option, error) {
	allowed := splitList(allow)
	if len(allowed) == 0 {
		if def != "" || len(tenant) > 0 {
			return nil, fmt.Errorf("--default-runtime and --tenant-runtime need --allow-runtime")
		}
		return nil, nil
	}
	if def != "" && !slices.Contains(allowed, def) {
		return nil, fmt.Errorf("--default-runtime %q is not among --allow-runtime (%s)", def, strings.Join(allowed, ", "))
	}
	opts := []tsbox.Option{tsbox.WithRuntimes(allowed, def)}
	if len(tenant) > 0 {
		if tenantLabel == "" {
			return nil, fmt.Errorf("--tenant-runtime needs --tenant-label (and --tenant-quota)")
		}
		m := map[string][]string{}
		for _, t := range tenant {
			k, v, ok := strings.Cut(t, "=")
			if !ok || k == "" {
				return nil, fmt.Errorf("--tenant-runtime %q: expected tenant=rt[+rt...]", t)
			}
			if _, dup := m[k]; dup {
				return nil, fmt.Errorf("--tenant-runtime: tenant %q given twice", k)
			}
			m[k] = splitList(v)
			for _, n := range m[k] {
				if !slices.Contains(allowed, n) {
					return nil, fmt.Errorf("--tenant-runtime %s: runtime %q is not among --allow-runtime (%s)", t, n, strings.Join(allowed, ", "))
				}
			}
		}
		opts = append(opts, tsbox.WithTenantRuntimes(tenantLabel, m))
	}
	return opts, nil
}

// doctorRuntime prints one runtime of the daemon.
func doctorRuntime(c *checker, r tsbox.RuntimeInfo) {
	var notes []string
	if r.Default {
		notes = append(notes, "default")
	}
	if len(r.Tenants) > 0 {
		notes = append(notes, "tenants "+strings.Join(r.Tenants, ","))
	}
	if len(r.Missing) > 0 {
		notes = append(notes, "without "+strings.Join(r.Missing, ", "))
	}
	note := ""
	if len(notes) > 0 {
		note = " (" + strings.Join(notes, "; ") + ")"
	}
	switch {
	case r.Allowed && r.Installed:
		c.ok("runtime "+r.Name, "allowed"+note)
	case r.Allowed:
		c.warn("runtime "+r.Name, "allowed, but not in the image"+note)
	default:
		c.ok("runtime "+r.Name, "installed, not allowed (tsbox daemon --allow-runtime)"+note)
	}
}

// triggerOptions turns --http-tenant-rate and --tenant-http-host into engine options.
func triggerOptions(rate, tenantLabel string, hosts []string) ([]tsbox.Option, error) {
	var opts []tsbox.Option
	if rate != "" {
		r, err := manifest.ParseRate(rate)
		if err != nil || r <= 0 {
			return nil, fmt.Errorf("--http-tenant-rate %q: e.g. 100/s", rate)
		}
		if tenantLabel == "" {
			return nil, fmt.Errorf("--http-tenant-rate needs --tenant-label (and --tenant-quota)")
		}
		opts = append(opts, tsbox.WithHTTPTenantRate(r, max(1, int(2*r))))
	}
	if len(hosts) > 0 {
		if tenantLabel == "" {
			return nil, fmt.Errorf("--tenant-http-host needs --tenant-label (and --tenant-quota)")
		}
		m := map[string][]string{}
		for _, h := range hosts {
			k, v, ok := strings.Cut(h, "=")
			if !ok || k == "" || v == "" {
				return nil, fmt.Errorf("--tenant-http-host %q: expected tenant=pattern[+pattern...]", h)
			}
			m[k] = append(m[k], strings.Split(strings.ToLower(v), "+")...)
		}
		opts = append(opts, tsbox.WithTenantHTTPHosts(m))
	}
	return opts, nil
}

// wsOptions turns --ws-max-conns-per-ip and --ws-tenant-conns into an engine option.
func wsOptions(perIP int, tenantLabel string, plans []string) ([]tsbox.Option, error) {
	if perIP < 0 {
		return nil, fmt.Errorf("--ws-max-conns-per-ip must not be negative")
	}
	var m map[string]int
	if len(plans) > 0 {
		if tenantLabel == "" {
			return nil, fmt.Errorf("--ws-tenant-conns needs --tenant-label")
		}
		m = map[string]int{}
		for _, p := range plans {
			k, v, ok := strings.Cut(p, "=")
			n, err := strconv.Atoi(v)
			if !ok || k == "" || err != nil || n < 0 {
				return nil, fmt.Errorf("--ws-tenant-conns %q: expected tenant=N", p)
			}
			m[k] = n
		}
	}
	return []tsbox.Option{tsbox.WithWebSocketLimits(perIP, m)}, nil
}
