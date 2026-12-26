package initbox

import (
	"io"
	"os/exec"
	"testing"
	"time"

	"github.com/rif223/tsbox/internal/proto"
)

// A script with many SDK calls in flight gets as many small replies at once: 400 parallel queue sends that the
// host refuses (rate_limited) arrive within microseconds. That is no backpressure: only bytes may count. The
// former frame limit of 256 ended such scripts ("script does not read its messages") whenever the pipe drained
// slower than the replies came, which made the trigger attack test "queue send flood" flaky.
func TestDeliverBurstOfSmallFrames(t *testing.T) {
	r, w := io.Pipe()
	p := &scriptProc{cmd: &exec.Cmd{}, wake: make(chan struct{}, 1), done: make(chan struct{})}
	defer close(p.done)
	go p.writeStdin(w)
	got := make(chan int)
	go func() { // a reader that starts late, as a script busy with its own work does
		time.Sleep(200 * time.Millisecond)
		n := 0
		for {
			if _, err := proto.Read(r); err != nil {
				break
			}
			n++
			if n == 1000 {
				break
			}
		}
		got <- n
	}()
	for i := range 1000 {
		p.deliver(&proto.Frame{T: proto.TRet, ID: uint64(i), P: []byte(`{"code":"rate_limited","message":"rate limit of queue.send (5/s)"}`)})
	}
	if p.reason != "" {
		t.Fatalf("killed after a burst of small frames: %s (%s)", p.reason, p.detail)
	}
	select {
	case n := <-got:
		if n != 1000 {
			t.Fatalf("script read %d of 1000 frames", n)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("frames did not arrive")
	}
}

// A script that reads nothing is still ended once scriptQueueMax bytes wait.
func TestDeliverStillLimitsBytes(t *testing.T) {
	_, w := io.Pipe() // never read
	p := &scriptProc{cmd: &exec.Cmd{}, wake: make(chan struct{}, 1), done: make(chan struct{})}
	defer close(p.done)
	go p.writeStdin(w)
	big := make([]byte, 64<<10)
	for i := range big {
		big[i] = 'x'
	}
	for range 2 * scriptQueueMax / len(big) {
		p.deliver(&proto.Frame{T: proto.TRet, P: []byte(`"` + string(big) + `"`)})
	}
	if p.reason != "backpressure" {
		t.Fatalf("reason %q, want backpressure", p.reason)
	}
}
