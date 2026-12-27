package gvisor

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// The first builds of a daemon run in parallel and all install the tsbox binary: every one must get the
// complete copy.
func TestInstallInitParallel(t *testing.T) {
	var buf bytes.Buffer // a static ELF file: a header without program headers
	h := elf.Header64{Type: uint16(elf.ET_EXEC), Machine: uint16(elf.EM_X86_64), Version: uint32(elf.EV_CURRENT), Ehsize: 64, Phentsize: 56, Shentsize: 64}
	copy(h.Ident[:], elf.ELFMAG)
	h.Ident[elf.EI_CLASS], h.Ident[elf.EI_DATA], h.Ident[elf.EI_VERSION] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)
	if err := binary.Write(&buf, binary.LittleEndian, h); err != nil {
		t.Fatal(err)
	}
	buf.Write(bytes.Repeat([]byte("tsbox"), 2<<20))
	src := filepath.Join(t.TempDir(), "tsbox")
	if err := os.WriteFile(src, buf.Bytes(), 0o755); err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(buf.Bytes())
	for range 5 {
		d := &Driver{cfg: Config{StateDir: t.TempDir()}}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				dir, err := d.installInit(src)
				if err != nil {
					t.Error(err)
					return
				}
				b, err := os.ReadFile(filepath.Join(dir, "tsbox"))
				if err != nil || sha256.Sum256(b) != want {
					t.Errorf("incomplete copy: %d bytes, %v", len(b), err)
				}
			})
		}
		wg.Wait()
	}
}
