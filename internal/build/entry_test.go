package build

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEntryFor(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "a.ts")
	worker := filepath.Join(dir, "b.ts")
	_ = os.WriteFile(plain, []byte("console.log(1); // export default in a comment\n"), 0o600)
	_ = os.WriteFile(worker, []byte("export default {\n  fetch() { return new Response(); },\n};\n"), 0o600)
	if e := entryFor(plain, "file:///a.ts"); strings.Contains(e, "worker") {
		t.Errorf("plain script got the worker entry: %s", e)
	}
	if e := entryFor(worker, "file:///b.ts"); !strings.Contains(e, "@tsbox/core/worker") || !strings.HasPrefix(e, `import "@tsbox/core/boot"`) {
		t.Errorf("worker entry: %s", e)
	}
}
