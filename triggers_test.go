package tsbox

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func trigEngine(t *testing.T, opts ...Option) *Engine {
	t.Helper()
	e, err := New(t.Context(), append([]Option{WithDeno("/bin/true"), WithInit("/bin/true"), WithStateDir(t.TempDir())}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close(t.Context()) })
	return e
}

func TestValidateTriggers(t *testing.T) {
	ok := BoxSpec{Name: "a", HTTP: &HTTPSpec{Hosts: []string{"API.Example.com", "*.x.example"}, IdleTimeout: "5m"},
		Triggers: &TriggerSpec{Cron: []string{"*/5 * * * *", "@every 2m"}, Queues: &QueueSpec{Produce: []string{"jobs"},
			Consume: []QueueConsumer{{Queue: "jobs", DeadLetter: "dlq"}}}}}
	if err := validateTriggers(&ok); err != nil {
		t.Fatal(err)
	}
	if ok.HTTP.Hosts[0] != "api.example.com" || ok.HTTP.Routes[0] != "/" || !ok.Expose {
		t.Errorf("not normalized: %+v", ok.HTTP)
	}
	c := ok.Triggers.Queues.Consume[0]
	if c.MaxBatch != 10 || *c.MaxRetries != 3 {
		t.Errorf("consumer defaults: %+v", c)
	}
	var sdks []string
	for _, u := range ok.SDKs {
		sdks = append(sdks, u.Name)
	}
	if strings.Join(sdks, ",") != "triggers,serve" {
		t.Errorf("SDKs: %v", sdks)
	}
	bad := []BoxSpec{
		{HTTP: &HTTPSpec{Hosts: []string{"a.example:8080"}}},
		{HTTP: &HTTPSpec{Hosts: []string{"a..example"}}},
		{HTTP: &HTTPSpec{Routes: []string{"/a/../b"}}},
		{HTTP: &HTTPSpec{Routes: []string{"/a//b"}}},
		{HTTP: &HTTPSpec{Routes: []string{"/a%2fb"}}},
		{HTTP: &HTTPSpec{Routes: []string{"api"}}},
		{HTTP: &HTTPSpec{IdleTimeout: "1ms"}},
		{Triggers: &TriggerSpec{Cron: []string{"@every 10s"}}},
		{Triggers: &TriggerSpec{Cron: []string{"* * * * * *"}}},
		{Triggers: &TriggerSpec{Cron: make([]string, 9)}},
		{Triggers: &TriggerSpec{Queues: &QueueSpec{Produce: []string{"../x"}}}},
		{Triggers: &TriggerSpec{Queues: &QueueSpec{Consume: []QueueConsumer{{Queue: "a"}, {Queue: "a"}}}}},
		{Triggers: &TriggerSpec{Queues: &QueueSpec{Consume: []QueueConsumer{{Queue: "a", DeadLetter: "a"}}}}},
		{Triggers: &TriggerSpec{Queues: &QueueSpec{Consume: []QueueConsumer{{Queue: "a", MaxBatch: 101}}}}},
	}
	for i, s := range bad {
		if err := validateTriggers(&s); err == nil {
			t.Errorf("bad spec %d accepted", i)
		}
	}
}

func TestRouteFor(t *testing.T) {
	e := trigEngine(t)
	add := func(name string, h *HTTPSpec) {
		s := BoxSpec{Name: name, HTTP: h}
		if err := validateTriggers(&s); err != nil {
			t.Fatal(err)
		}
		e.mu.Lock()
		if err := e.checkClaimsLocked(s); err != nil {
			e.mu.Unlock()
			t.Fatalf("%s: %v", name, err)
		}
		e.boxes[name] = newBox(e, s, nil)
		e.mu.Unlock()
	}
	add("site", &HTTPSpec{Hosts: []string{"a.example"}})
	add("api", &HTTPSpec{Hosts: []string{"a.example"}, Routes: []string{"/api/"}})
	add("wild", &HTTPSpec{Hosts: []string{"*.a.example"}})
	add("path", &HTTPSpec{Routes: []string{"/hook"}})
	cases := []struct{ host, path, box string }{
		{"a.example", "/", "site"}, {"a.example", "/api/x", "api"}, {"a.example", "/apix", "site"},
		{"x.a.example", "/", "wild"}, {"other.example", "/hook/1", "path"}, {"other.example", "/hookx", ""},
		{"a.example", "/hook", "site"}, // the host belongs to boxes: host-less routes do not apply
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "http://"+c.host+c.path, nil)
		b, _, bad := e.routeFor(c.host, r)
		got := ""
		if b != nil {
			got = b.spec.Name
		}
		if bad != "" || got != c.box {
			t.Errorf("%s%s: %q %q, want %q", c.host, c.path, got, bad, c.box)
		}
	}
	for _, p := range []string{"/api/../x", "/a//b", "/a%2Fb"} {
		r := httptest.NewRequest("GET", "http://a.example"+p, nil)
		if _, _, bad := e.routeFor("a.example", r); bad == "" {
			t.Errorf("%s accepted", p)
		}
	}
	// conflicts
	s := BoxSpec{Name: "dup", HTTP: &HTTPSpec{Hosts: []string{"a.example"}, Routes: []string{"/api/"}}}
	_ = validateTriggers(&s)
	e.mu.Lock()
	err := e.checkClaimsLocked(s)
	e.mu.Unlock()
	if !errors.Is(err, ErrTriggerConflict) {
		t.Errorf("duplicate route: %v", err)
	}
	if normHost("A.Example.:8080") != "a.example" {
		t.Error("normHost")
	}
}

func TestTenantHosts(t *testing.T) {
	e := trigEngine(t, WithTenantQuotas("tenant", func(string) Quota { return Quota{} }),
		WithTenantHTTPHosts(map[string][]string{"a": {"*.a.example", "a.example"}, "*": {"*.shared.example"}}))
	try := func(tenant string, hosts ...string) error {
		s := BoxSpec{Name: "x" + tenant, Labels: map[string]string{"tenant": tenant}, HTTP: &HTTPSpec{Hosts: hosts}}
		_ = validateTriggers(&s)
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.checkClaimsLocked(s)
	}
	if err := try("a", "www.a.example", "a.example"); err != nil {
		t.Error(err)
	}
	if err := try("b", "www.a.example"); !errors.Is(err, ErrTriggerConflict) {
		t.Errorf("tenant b on a's host: %v", err)
	}
	if err := try("b", "b.shared.example"); err != nil {
		t.Error(err)
	}
	if err := try("a"); err == nil {
		t.Error("http without hosts accepted although rules exist")
	}
}

func TestQueueStore(t *testing.T) {
	e := trigEngine(t)
	mk := func(name, project string, q *QueueSpec) *Box {
		s := BoxSpec{Name: name, Labels: map[string]string{labelProjectName: project}, Triggers: &TriggerSpec{Queues: q}}
		if err := validateTriggers(&s); err != nil {
			t.Fatal(err)
		}
		return newBox(e, s, nil)
	}
	one := 1
	prod := mk("prod", "p1", &QueueSpec{Produce: []string{"jobs"}})
	cons := mk("cons", "p1", &QueueSpec{Consume: []QueueConsumer{{Queue: "jobs", MaxRetries: &one, RetryDelay: "1s", DeadLetter: "dlq"}}})
	other := mk("other", "p2", &QueueSpec{Produce: []string{"jobs"}})
	msg := func(v string) []queueIn { return []queueIn{{Body: json.RawMessage(v)}} }
	if _, err := e.queueSend(prod, "secret", msg(`1`)); err == nil {
		t.Error("send to a queue outside the produce list")
	}
	if _, err := e.queueSend(prod, "jobs", []queueIn{{Body: json.RawMessage(`"` + strings.Repeat("x", queueMaxMsg) + `"`)}}); err == nil {
		t.Error("oversized message accepted")
	}
	if _, err := e.queueSend(prod, "jobs", msg(`{bad`)); err == nil {
		t.Error("invalid JSON accepted")
	}
	for _, v := range []string{`"a"`, `"b"`} {
		if _, err := e.queueSend(prod, "jobs", msg(v)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.queueSend(other, "jobs", msg(`"foreign"`)); err != nil {
		t.Fatal(err)
	}
	ns := e.queueNS(cons.spec)
	files, _ := os.ReadDir(filepath.Join(e.queues.root, ns, "jobs"))
	if len(files) != 2 {
		t.Fatalf("%d message files in the consumer's namespace (other project must not mix in)", len(files))
	}
	// deliver by hand (queueTick needs a running box): take both, ack "a", fail the rest
	st := &e.queues
	st.mu.Lock()
	q := st.queueLocked(ns, "jobs")
	msgs := q.ready
	q.ready = nil
	for _, m := range msgs {
		m.Attempts++
		q.inflight[m.ID] = m
	}
	st.mu.Unlock()
	cons.trig.batches["jobs"] = &queueBatch{id: "b1", queue: "jobs", msgs: msgs, deadline: time.Now().Add(time.Minute)}
	cons.trig.inflight.Add(1)
	if _, err := e.queueAckBatch(cons, queueAck{Batch: "b1", OK: false, Acks: []string{msgs[0].ID}}); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	if len(q.ready) != 1 || q.ready[0].Attempts != 1 || q.ready[0].NotBefore <= time.Now().UnixMilli() {
		t.Errorf("retry with backoff expected: %+v", q.ready)
	}
	m := q.ready[0]
	q.ready = nil
	m.Attempts++
	q.inflight[m.ID] = m
	st.mu.Unlock()
	cons.trig.batches["jobs"] = &queueBatch{id: "b2", queue: "jobs", msgs: []*qmsg{m}, deadline: time.Now().Add(time.Minute)}
	cons.trig.inflight.Add(1)
	if _, err := e.queueAckBatch(cons, queueAck{Batch: "b2", OK: false}); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	dq := st.queueLocked(ns, "dlq")
	if len(q.ready) != 0 || len(dq.ready) != 1 || string(dq.ready[0].Body) != `"b"` {
		t.Errorf("dead letter expected: jobs %d, dlq %+v", len(q.ready), dq.ready)
	}
	st.mu.Unlock()
	if s := cons.trig.stats; s.QueueAcked != 1 || s.QueueRetried != 1 || s.QueueDead != 1 {
		t.Errorf("stats %+v", s)
	}
	// durable: a fresh engine on the same state reads the dead letter message back
	e2, err := New(t.Context(), WithDeno("/bin/true"), WithInit("/bin/true"), WithStateDir(e.cfg.stateDir))
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Close(t.Context())
	e2.queues.mu.Lock()
	n := e2.queues.nsLocked(ns)
	got := len(n.queues["dlq"].ready)
	e2.queues.mu.Unlock()
	if got != 1 {
		t.Errorf("after restart: %d messages in dlq", got)
	}
}

// Create publishes a box before its build ends; a trigger that starts it then must wait for the build (it
// would otherwise start scripts without artifacts: exit reason "integrity").
func TestStartWaitsForBuild(t *testing.T) {
	e := trigEngine(t)
	b := newBox(e, BoxSpec{Name: "b"}, nil)
	b.built = make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := b.Start(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Start during the build: %v", err)
	}
	b.mu.Lock()
	st := b.state
	b.mu.Unlock()
	if st == BoxStarting || st == BoxRunning {
		t.Fatalf("box %s while building", st)
	}
	b.buildErr = errors.New("boom")
	close(b.built)
	if err := b.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "build failed: boom") {
		t.Fatalf("Start after a failed build: %v", err)
	}
}
