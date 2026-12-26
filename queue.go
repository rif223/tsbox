package tsbox

// Queues of the trigger prototype: durable per namespace (tenant, project or box) under <state>/queues,
// one file per message, at-least-once delivery to the one consumer box of a queue, retries with
// exponential backoff, dead letter queue, limits on size, length and rate.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rif223/tsbox/sdk"
)

const (
	queueMaxMsg       = 128 << 10 // body of one message (JSON)
	queueMaxSendBatch = 100
	queueMaxSendBytes = 256 << 10
	queueMaxLen       = 10000    // messages per queue
	queueMaxNSBytes   = 64 << 20 // all queues of a namespace
	queueMaxDelay     = 12 * time.Hour
	queueMaxBackoff   = 15 * time.Minute
)

type qmsg struct {
	ID        string          `json:"id"`
	Body      json.RawMessage `json:"body"`
	Attempts  int             `json:"attempts"`
	Enqueued  int64           `json:"enqueued"`  // UnixMilli
	NotBefore int64           `json:"notBefore"` // UnixMilli
}

type qqueue struct {
	dir      string
	ready    []*qmsg // sorted by NotBefore, ID
	inflight map[string]*qmsg
}

type nsState struct {
	loaded bool
	bytes  int64
	queues map[string]*qqueue
}

// queueStore belongs to the engine.
type queueStore struct {
	mu   sync.Mutex
	root string
	seq  uint64
	ns   map[string]*nsState
	kick chan struct{}
}

type queueIn struct {
	Body         json.RawMessage `json:"body"`
	DelaySeconds int             `json:"delaySeconds"`
}

type queueAck struct {
	Batch   string   `json:"batch"`
	OK      bool     `json:"ok"`
	Error   string   `json:"error"`
	Acks    []string `json:"acks"`
	Retries []struct {
		ID           string `json:"id"`
		DelaySeconds int    `json:"delaySeconds"`
	} `json:"retries"`
}

type queueBatch struct {
	id       string
	queue    string
	msgs     []*qmsg
	deadline time.Time
}

func (st *queueStore) nsLocked(ns string) *nsState {
	if st.ns == nil {
		st.ns = map[string]*nsState{}
	}
	n := st.ns[ns]
	if n == nil {
		n = &nsState{queues: map[string]*qqueue{}}
		st.ns[ns] = n
	}
	if !n.loaded {
		n.loaded = true
		dirs, _ := os.ReadDir(filepath.Join(st.root, ns))
		for _, d := range dirs {
			if !d.IsDir() || !queuePattern.MatchString(d.Name()) {
				continue
			}
			q := st.queueLocked(ns, d.Name())
			files, _ := os.ReadDir(q.dir)
			for _, f := range files {
				if !strings.HasSuffix(f.Name(), ".json") {
					continue
				}
				raw, err := os.ReadFile(filepath.Join(q.dir, f.Name()))
				var m qmsg
				if err != nil || json.Unmarshal(raw, &m) != nil || m.ID+".json" != f.Name() {
					continue
				}
				n.bytes += int64(len(m.Body))
				q.ready = append(q.ready, &m)
			}
			sortReady(q)
		}
	}
	return n
}

func (st *queueStore) queueLocked(ns, name string) *qqueue {
	n := st.ns[ns]
	q := n.queues[name]
	if q == nil {
		q = &qqueue{dir: filepath.Join(st.root, ns, name), inflight: map[string]*qmsg{}}
		n.queues[name] = q
	}
	return q
}

func sortReady(q *qqueue) {
	sort.Slice(q.ready, func(i, j int) bool {
		a, b := q.ready[i], q.ready[j]
		if a.NotBefore != b.NotBefore {
			return a.NotBefore < b.NotBefore
		}
		return a.ID < b.ID
	})
}

// writeMsg stores a message durably (write, fsync, rename).
func writeMsg(dir string, m *qmsg) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, _ := json.Marshal(m)
	tmp := filepath.Join(dir, "."+m.ID+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, m.ID+".json"))
}

func (e *Engine) queueSend(b *Box, queue string, in []queueIn) (any, error) {
	if b.spec.Triggers == nil || b.spec.Triggers.Queues == nil || !containsStr(b.spec.Triggers.Queues.Produce, queue) {
		return nil, sdk.Errorf(sdk.PermissionDenied, "queue %q is not in this box's produce list (tsbox.json triggers.queues.produce)", queue)
	}
	if len(in) == 0 || len(in) > queueMaxSendBatch {
		return nil, sdk.Errorf(sdk.InvalidArgument, "1 to %d messages per send", queueMaxSendBatch)
	}
	total := 0
	for _, m := range in {
		if len(m.Body) == 0 || !json.Valid(m.Body) {
			return nil, sdk.Errorf(sdk.InvalidArgument, "message body must be JSON")
		}
		if len(m.Body) > queueMaxMsg {
			return nil, sdk.Errorf(sdk.TooLarge, "message larger than %d KiB", queueMaxMsg>>10)
		}
		if m.DelaySeconds < 0 || time.Duration(m.DelaySeconds)*time.Second > queueMaxDelay {
			return nil, sdk.Errorf(sdk.InvalidArgument, "delaySeconds outside [0, %d]", int(queueMaxDelay.Seconds()))
		}
		total += len(m.Body)
	}
	if total > queueMaxSendBatch<<20 || total > queueMaxSendBytes {
		return nil, sdk.Errorf(sdk.TooLarge, "batch larger than %d KiB", queueMaxSendBytes>>10)
	}
	ns := e.queueNS(b.spec)
	st := &e.queues
	st.mu.Lock()
	defer st.mu.Unlock()
	n := st.nsLocked(ns)
	q := st.queueLocked(ns, queue)
	if len(q.ready)+len(q.inflight)+len(in) > queueMaxLen {
		return nil, sdk.Errorf(sdk.QuotaExceeded, "queue %s is full (%d messages)", queue, queueMaxLen)
	}
	if n.bytes+int64(total) > queueMaxNSBytes {
		return nil, sdk.Errorf(sdk.QuotaExceeded, "the queues of this tenant/project hold %d MiB already", queueMaxNSBytes>>20)
	}
	now := time.Now()
	ids := make([]string, 0, len(in))
	for _, m := range in {
		st.seq++
		msg := &qmsg{ID: fmt.Sprintf("%016x%08x", now.UnixNano(), st.seq), Body: append(json.RawMessage(nil), m.Body...),
			Enqueued: now.UnixMilli(), NotBefore: now.Add(time.Duration(m.DelaySeconds) * time.Second).UnixMilli()}
		if err := writeMsg(q.dir, msg); err != nil {
			return nil, sdk.Errorf(sdk.Internal, "storing the message failed")
		}
		n.bytes += int64(len(msg.Body))
		q.ready = append(q.ready, msg)
		ids = append(ids, msg.ID)
	}
	sortReady(q)
	select {
	case st.kick <- struct{}{}:
	default:
	}
	return map[string]any{"ids": ids}, nil
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func durOr(s string, def time.Duration) time.Duration {
	if s == "" {
		return def
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return def
	}
	return d
}

// queueTick delivers ready messages to the consumer box (one batch per queue in flight).
func (e *Engine) queueTick(b *Box, now time.Time) {
	if b.spec.Triggers == nil || b.spec.Triggers.Queues == nil || len(b.spec.Triggers.Queues.Consume) == 0 {
		return
	}
	t := b.trigState()
	ns := e.queueNS(b.spec)
	st := &e.queues
	for _, c := range b.spec.Triggers.Queues.Consume {
		t.mu.Lock()
		bt := t.batches[c.Queue]
		t.mu.Unlock()
		if bt != nil {
			if now.After(bt.deadline) {
				e.triggerLog(b, "warn", fmt.Sprintf("queue %s: batch %s not acknowledged in time, retrying", c.Queue, bt.id))
				_, _ = e.queueAckBatch(b, queueAck{Batch: bt.id, OK: false, Error: "timeout"})
			}
			continue
		}
		st.mu.Lock()
		n := st.nsLocked(ns)
		_ = n
		q := st.queueLocked(ns, c.Queue)
		ready := len(q.ready) > 0 && q.ready[0].NotBefore <= now.UnixMilli()
		st.mu.Unlock()
		if !ready {
			continue
		}
		b.mu.Lock()
		running := b.state == BoxRunning
		b.mu.Unlock()
		if !running {
			if b.wakeable() {
				go func() { _ = e.wake(context.Background(), b) }()
			}
			continue
		}
		sid, ok := b.waitSubscribed(context.Background(), triggersSDK, "queue", 0)
		if !ok {
			continue
		}
		st.mu.Lock()
		var msgs []*qmsg
		for len(q.ready) > 0 && len(msgs) < c.MaxBatch && q.ready[0].NotBefore <= now.UnixMilli() {
			m := q.ready[0]
			q.ready = q.ready[1:]
			m.Attempts++
			q.inflight[m.ID] = m
			msgs = append(msgs, m)
		}
		st.seq++
		id := fmt.Sprintf("q%x-%d", now.UnixNano(), st.seq)
		st.mu.Unlock()
		out := make([]map[string]any, 0, len(msgs))
		for _, m := range msgs {
			out = append(out, map[string]any{"id": m.ID, "body": m.Body, "attempts": m.Attempts, "timestamp": m.Enqueued})
		}
		bt = &queueBatch{id: id, queue: c.Queue, msgs: msgs, deadline: now.Add(durOr(c.Timeout, 30*time.Second))}
		t.mu.Lock()
		t.batches[c.Queue] = bt
		t.stats.QueueDelivered += uint64(len(msgs))
		t.mu.Unlock()
		t.inflight.Add(1)
		t.touch()
		if n, err := b.Emit(triggersSDK, "queue", map[string]any{"batch": id, "queue": c.Queue, "messages": out}, sid); err != nil || n == 0 {
			// not delivered: back to ready without counting the attempt
			for _, m := range msgs {
				m.Attempts--
			}
			_, _ = e.queueAckBatch(b, queueAck{Batch: id, OK: false, Error: "undeliverable"})
		}
	}
}

// queueAckBatch ends a batch: acked messages are deleted, retried ones and (if the handler failed) all
// others go back with backoff or to the dead letter queue.
func (e *Engine) queueAckBatch(b *Box, a queueAck) (any, error) {
	t := b.trigState()
	t.mu.Lock()
	var bt *queueBatch
	for _, x := range t.batches {
		if x.id == a.Batch {
			bt = x
		}
	}
	if bt == nil {
		t.mu.Unlock()
		return nil, sdk.Errorf(sdk.NotFound, "no queue batch %q in flight", a.Batch)
	}
	delete(t.batches, bt.queue)
	t.mu.Unlock()
	t.inflight.Add(-1)
	t.touch()
	var c QueueConsumer
	for _, x := range b.spec.Triggers.Queues.Consume {
		if x.Queue == bt.queue {
			c = x
		}
	}
	acked := map[string]bool{}
	for _, id := range a.Acks {
		acked[id] = true
	}
	retry := map[string]int{}
	for _, r := range a.Retries {
		retry[r.ID] = max(-1, min(r.DelaySeconds, int(queueMaxDelay.Seconds()))) // -1 = backoff
	}
	ns := e.queueNS(b.spec)
	st := &e.queues
	st.mu.Lock()
	defer st.mu.Unlock()
	n := st.nsLocked(ns)
	q := st.queueLocked(ns, bt.queue)
	now := time.Now()
	var nAck, nRetry, nDead uint64
	undeliverable := a.Error == "undeliverable"
	for _, m := range bt.msgs {
		delete(q.inflight, m.ID)
		d, explicit := retry[m.ID]
		if !explicit && (acked[m.ID] || a.OK) {
			_ = os.Remove(filepath.Join(q.dir, m.ID+".json"))
			n.bytes -= int64(len(m.Body))
			nAck++
			continue
		}
		if !undeliverable && m.Attempts > *c.MaxRetries {
			_ = os.Remove(filepath.Join(q.dir, m.ID+".json"))
			n.bytes -= int64(len(m.Body))
			nDead++
			if c.DeadLetter != "" {
				dq := st.queueLocked(ns, c.DeadLetter)
				dm := &qmsg{ID: m.ID, Body: m.Body, Enqueued: m.Enqueued, NotBefore: now.UnixMilli()}
				if len(dq.ready)+len(dq.inflight) < queueMaxLen && writeMsg(dq.dir, dm) == nil {
					dq.ready = append(dq.ready, dm)
					sortReady(dq)
					n.bytes += int64(len(m.Body))
					e.triggerLog(b, "warn", fmt.Sprintf("queue %s: message %s moved to %s after %d attempts", bt.queue, m.ID, c.DeadLetter, m.Attempts))
					continue
				}
			}
			e.triggerLog(b, "warn", fmt.Sprintf("queue %s: message %s dropped after %d attempts (no dead letter queue)", bt.queue, m.ID, m.Attempts))
			continue
		}
		if !explicit || d < 0 {
			base := durOr(c.RetryDelay, 2*time.Second)
			back := base << max(0, min(m.Attempts-1, 20))
			d = int(min(back, queueMaxBackoff) / time.Second)
		}
		if undeliverable {
			d = 0
		}
		m.NotBefore = now.Add(time.Duration(d) * time.Second).UnixMilli()
		_ = writeMsg(q.dir, m)
		q.ready = append(q.ready, m)
		nRetry++
	}
	sortReady(q)
	t.mu.Lock()
	t.stats.QueueAcked += nAck
	if !undeliverable {
		t.stats.QueueRetried += nRetry
	}
	t.stats.QueueDead += nDead
	t.mu.Unlock()
	return map[string]any{}, nil
}

// QueueInfo describes a queue (Engine.Queues).
type QueueInfo struct {
	Namespace string `json:"namespace"`
	Queue     string `json:"queue"`
	Ready     int    `json:"ready"`
	InFlight  int    `json:"inFlight"`
}

// Queues lists the queues of the namespace of a box.
func (e *Engine) Queues(b *Box) []QueueInfo {
	ns := e.queueNS(b.spec)
	st := &e.queues
	st.mu.Lock()
	defer st.mu.Unlock()
	n := st.nsLocked(ns)
	var out []QueueInfo
	for name, q := range n.queues {
		out = append(out, QueueInfo{Namespace: ns, Queue: name, Ready: len(q.ready), InFlight: len(q.inflight)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Queue < out[j].Queue })
	return out
}
