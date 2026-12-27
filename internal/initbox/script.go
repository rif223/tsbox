package initbox

import (
	"bufio"
	"errors"
	"io"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rif223/tsbox/internal/proto"
)

// scriptProc is a running script process.
type scriptProc struct {
	sid     string
	spec    proto.Start
	cmd     *exec.Cmd
	init    *initState
	started time.Time

	lastAlive atomic.Int64 // UnixNano of the last heartbeat; 0 = none yet
	queued    atomic.Int64 // bytes in queue
	qmu       sync.Mutex
	queue     [][]byte      // frames towards the script's stdin, in order
	wake      chan struct{} // signals writeStdin (capacity 1)
	pumps     sync.WaitGroup
	done      chan struct{}

	mu       sync.Mutex
	reason   string
	detail   string
	stats    proto.ProcStats
	closeOne sync.Once
}

// kill ends the process with a reason. The first reason wins.
func (p *scriptProc) kill(reason, detail string) {
	p.mu.Lock()
	if p.reason == "" {
		p.reason, p.detail = reason, detail
	}
	p.mu.Unlock()
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

// deliver queues a frame towards the script. If more than scriptQueueMax bytes wait, the script no longer
// keeps up reading: it is ended instead of blocking init or the host. Only bytes count, not frames: a script
// with many SDK calls in flight gets as many small replies at once (e.g. 400 rate_limited answers), and a
// frame limit (formerly 256) ended such scripts depending on how fast the pipe drained.
func (p *scriptProc) deliver(f *proto.Frame) {
	b, err := proto.Encode(f)
	if err != nil {
		return
	}
	select {
	case <-p.done:
		return
	default:
	}
	if p.queued.Add(int64(len(b))) > scriptQueueMax {
		p.queued.Add(-int64(len(b)))
		p.kill("backpressure", "script does not read its messages")
		return
	}
	p.qmu.Lock()
	p.queue = append(p.queue, b)
	p.qmu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *scriptProc) writeStdin(w io.WriteCloser) {
	defer w.Close()
	for {
		p.qmu.Lock()
		batch := p.queue
		p.queue = nil
		p.qmu.Unlock()
		if len(batch) == 0 {
			select {
			case <-p.done:
				return
			case <-p.wake:
			}
			continue
		}
		for i, b := range batch {
			_, err := w.Write(b)
			p.queued.Add(-int64(len(b)))
			if err != nil {
				for _, rest := range batch[i+1:] {
					p.queued.Add(-int64(len(rest)))
				}
				return
			}
		}
	}
}

func (p *scriptProc) pumpStdout(r io.Reader) {
	defer p.pumps.Done()
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		f, err := proto.Read(br)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				p.kill("protocol", "script wrote invalid bytes to stdout (e.g. bypassing Deno.stdout)")
			}
			return
		}
		if !proto.FromScript[f.T] {
			p.kill("protocol", "forbidden frame type "+f.T)
			return
		}
		if f.T == proto.TAlive {
			// Only the first heartbeat of a start reaches the host: it tells that @tsbox/core is up
			// (starting -> running) also for scripts that never log or log through an SDK.
			if p.lastAlive.Swap(time.Now().UnixNano()) != 0 {
				continue
			}
		}
		// Identity comes from the pipe, never from the frame.
		f.SID, f.SIDs = p.sid, nil
		p.init.out.send(f)
	}
}

func (p *scriptProc) pumpStderr(r io.Reader) {
	defer p.pumps.Done()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	sc.Split(scanLinesLimited)
	for sc.Scan() {
		if line := trimLine(sc.Text()); line != "" {
			p.init.out.send(&proto.Frame{T: proto.TLog, SID: p.sid, Level: "stderr", Msg: line})
		}
	}
	_, _ = io.Copy(io.Discard, r)
}

// scanLinesLimited splits at line ends, but after maxStderrLine bytes at the latest.
func scanLinesLimited(data []byte, atEOF bool) (int, []byte, error) {
	for i, c := range data {
		if c == '\n' {
			return i + 1, data[:i], nil
		}
		if i+1 >= maxStderrLine {
			return i + 1, data[:i+1], nil
		}
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

// hostPauseGap: the monitor ticks every monitorEvery; a much longer gap means the host was suspended or frozen.
const hostPauseGap = 5 * time.Second

// hostPaused reports whether the monitor did not run for a while. The gap is measured on both clocks,
// because the monotonic clock stops during suspend on some systems.
func hostPaused(now, lastTick time.Time) bool {
	return max(now.Sub(lastTick), now.Round(0).Sub(lastTick.Round(0))) > hostPauseGap
}

// watchdogExpired returns why a script counts as blocked, or "" if it does not. Time before notBefore
// does not count: that is the script's start or the end of a host pause, during which it could not
// send a heartbeat. lastAlive is the UnixNano of the last heartbeat, 0 if there was none yet.
func watchdogExpired(now, notBefore time.Time, lastAlive int64, wd time.Duration) string {
	if lastAlive == 0 {
		if now.Sub(notBefore) > wd+startupGrace {
			return "no heartbeat after the start"
		}
		return ""
	}
	since := time.Unix(0, lastAlive)
	if notBefore.After(since) {
		since = notBefore
	}
	if now.Sub(since) > wd {
		return "event loop blocked"
	}
	return ""
}

// monitor enforces watchdog, run time, RSS and threads and collects measurements.
func (p *scriptProc) monitor() {
	t := time.NewTicker(monitorEvery)
	defer t.Stop()
	first := true
	lastTick := time.Now()
	notBefore := p.started
	for {
		select {
		case <-p.done:
			return
		case <-t.C:
			now := time.Now() // not the tick's time: a tick from before a suspend may still be queued
			if hostPaused(now, lastTick) {
				notBefore = now
			}
			lastTick = now
			if p.spec.TimeoutMs > 0 && now.Sub(p.started) > time.Duration(p.spec.TimeoutMs)*time.Millisecond {
				p.kill("timeout", "run time limit reached")
				return
			}
			if wd := time.Duration(p.spec.WatchdogMs) * time.Millisecond; wd > 0 && len(p.spec.DebugExec) == 0 {
				if detail := watchdogExpired(now, notBefore, p.lastAlive.Load(), wd); detail != "" {
					p.kill("watchdog", detail)
					return
				}
			}
			pi, err := procInfo(p.cmd.Process.Pid)
			if err != nil {
				continue
			}
			rss := pi.private
			if !pi.hasPrivate {
				rss = max(pi.vmRSS-p.init.baseline, 0)
			}
			p.mu.Lock()
			p.stats = proto.ProcStats{SID: p.sid, RSS: rss, CPUNs: pi.cpu.Nanoseconds(), Threads: pi.threads}
			p.mu.Unlock()
			if first {
				// Send the first measurement to the host right away, not with the next pstats round (up to 5 s):
				// "tsbox stats" shows RSS and threads shortly after the start.
				first = false
				p.init.out.send(&proto.Frame{T: proto.TPStats, P: proto.Raw([]proto.ProcStats{p.lastStats()})})
			}
			if p.spec.RSSBytes > 0 && rss > p.spec.RSSBytes {
				p.kill("rss", "memory limit of the script exceeded")
				return
			}
			// With RLIMIT_NPROC (UID mode) the kernel limits; otherwise init measures.
			if p.spec.Threads > 0 && !p.init.uidMode && pi.threads > p.spec.Threads {
				p.kill("threads", "thread limit of the script exceeded")
				return
			}
		}
	}
}

func (p *scriptProc) lastStats() proto.ProcStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.stats
	st.SID = p.sid
	return st
}

// wait waits for the process to end and returns the exit frame.
func (p *scriptProc) wait() proto.Exit {
	// Drain the pipes first, then Wait (exec.Cmd closes them too early otherwise).
	p.pumps.Wait()
	err := p.cmd.Wait()
	p.closeOne.Do(func() { close(p.done) })
	e := proto.Exit{Code: p.cmd.ProcessState.ExitCode()}
	if sig := signalName(p.cmd.ProcessState); sig != "" {
		e.Signal = sig
	}
	p.mu.Lock()
	e.Reason, e.Detail = p.reason, p.detail
	p.mu.Unlock()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) && e.Detail == "" {
		e.Detail = err.Error()
	}
	return e
}
