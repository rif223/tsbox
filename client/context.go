package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/rif223/tsbox"
	"github.com/rif223/tsbox/internal/buildctx"
)

// UploadContexts uploads the directory of every script that names an Entry but no Context to tsboxd and sets
// its Context (tsbox.ScriptSpec.Context). The client reads the files with the rights of its user; tsboxd
// builds from the snapshot and never reads them by path. Create, Attach and Update call it. A directory the
// daemon already has (same content) is not sent again. Against a daemon without the contexts API (older
// tsbox) the specification stays as it was.
func (c *Client) UploadContexts(ctx context.Context, spec *tsbox.BoxSpec) error {
	done := map[string]string{} // directory -> hash
	for i := range spec.Scripts {
		sc := &spec.Scripts[i]
		if sc.Entry == "" || sc.Context != "" {
			continue
		}
		entry, err := filepath.Abs(sc.Entry)
		if err != nil {
			return err
		}
		dir := filepath.Dir(entry)
		h, ok := done[dir]
		if !ok {
			if h, err = c.uploadDir(ctx, dir); errors.Is(err, errNoContexts) {
				return nil
			} else if err != nil {
				return fmt.Errorf("script %q: %w", sc.Name, err)
			}
			done[dir] = h
		}
		sc.Entry, sc.Context = entry, h
	}
	return nil
}

var errNoContexts = errors.New("tsboxd has no contexts API")

func (c *Client) uploadDir(ctx context.Context, dir string) (string, error) {
	b, h, err := buildctx.Pack(dir)
	if err != nil {
		return "", err
	}
	resp, err := c.doRaw(ctx, http.MethodHead, "/contexts/"+h, nil)
	if err == nil {
		resp.Body.Close()
		return h, nil
	}
	var ae *Error
	if !errors.As(err, &ae) || ae.Status != http.StatusNotFound {
		return "", err
	}
	resp, err = c.doRaw(ctx, http.MethodPut, "/contexts/"+h, b)
	if errors.As(err, &ae) && (ae.Status == http.StatusNotFound || ae.Status == http.StatusMethodNotAllowed) {
		return "", errNoContexts
	}
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	return h, nil
}

// doRaw sends body as application/x-tar (or nothing) and maps error statuses like do.
func (c *Client) doRaw(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://tsboxd/v1"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/x-tar")
		req.ContentLength = int64(len(body))
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, responseError(resp)
	}
	return resp, nil
}

// RefreshContexts uploads the current content again for every script whose Entry still exists on this
// machine and reports whether a context changed. Scripts whose files are not here (a box created from
// elsewhere) keep their snapshot. The CLI calls it before start and update, so that edited files take effect.
func (c *Client) RefreshContexts(ctx context.Context, spec *tsbox.BoxSpec) (bool, error) {
	old := make([]string, len(spec.Scripts))
	for i := range spec.Scripts {
		sc := &spec.Scripts[i]
		old[i] = sc.Context
		if sc.Context != "" && filepath.IsAbs(sc.Entry) {
			if _, err := os.Stat(sc.Entry); err == nil {
				sc.Context = ""
			}
		}
	}
	if err := c.UploadContexts(ctx, spec); err != nil {
		return false, err
	}
	changed := false
	for i, sc := range spec.Scripts {
		if sc.Context == "" {
			sc.Context = old[i] // daemon without the contexts API
			spec.Scripts[i] = sc
		}
		changed = changed || sc.Context != old[i]
	}
	return changed, nil
}
