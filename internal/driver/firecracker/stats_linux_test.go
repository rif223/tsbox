//go:build linux

package firecracker

import (
	"bufio"
	"errors"
	"strings"
	"testing"
)

func TestReadStatsLine(t *testing.T) {
	ok := `{"memoryCurrent":1,"memoryPeak":2,"oomKills":0,"pids":3,"cpuUsageNs":4}` + "\n"
	r := bufio.NewReaderSize(strings.NewReader(ok+ok), maxStatsLine)
	for i := 0; i < 2; i++ {
		if line, err := readStatsLine(r); err != nil || string(line) != ok {
			t.Fatalf("answer %d: %q, %v", i, line, err)
		}
	}
	// A guest that never ends its line must not grow the reader beyond its buffer.
	r = bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 10*maxStatsLine)), maxStatsLine)
	if _, err := readStatsLine(r); !errors.Is(err, errStatsTooLong) {
		t.Fatalf("endless line: %v, want errStatsTooLong", err)
	}
}
