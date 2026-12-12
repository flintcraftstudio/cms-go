package cms

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeCMS serves the recorded fixtures, counts calls per path, and fails or
// stalls on cue.
type fakeCMS struct {
	srv   *httptest.Server
	calls atomic.Int32
	mu    sync.Mutex
	fail  int    // status to answer instead of the fixture, 0 for none
	body  []byte // body to answer instead of the fixture, nil for none
	delay time.Duration
	t     *testing.T
}

func newFakeCMS(t *testing.T) *fakeCMS {
	t.Helper()
	f := &fakeCMS{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeCMS) serve(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	f.mu.Lock()
	fail, body, delay := f.fail, f.body, f.delay
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	q := r.URL.Query()
	if q.Get("where[tenant.slug][equals]") != "fixture-roofing" || q.Get("depth") != "1" || q.Get("pagination") != "false" {
		f.t.Errorf("request %s: missing tenant filter, depth or pagination", r.URL)
	}
	if fail != 0 {
		http.Error(w, "upstream says no, secret-ish details", fail)
		return
	}
	if body != nil {
		_, _ = w.Write(body)
		return
	}
	name := map[string]string{"/api/services": "services.json", "/api/projects": "projects.json", "/api/locations": "locations.json"}[r.URL.Path]
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		f.t.Errorf("unexpected path %s", r.URL.Path)
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(b)
}

func (f *fakeCMS) set(fn func(f *fakeCMS)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// clock is a settable time for Options.Now.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// logBuffer collects log lines for checks.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}
func (l *logBuffer) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.buf.String() }

type setup struct {
	cms   *fakeCMS
	clock *clock
	log   *logBuffer
	dir   string
}

func newSetup(t *testing.T) *setup {
	t.Helper()
	return &setup{
		cms:   newFakeCMS(t),
		clock: &clock{now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)},
		log:   &logBuffer{},
		dir:   t.TempDir(),
	}
}

// client returns a Client on s's fake CMS, clock and cache dir. A second
// call simulates a site restart.
func (s *setup) client(t *testing.T) *Client {
	t.Helper()
	c, err := New(Options{
		BaseURL:    s.cms.srv.URL,
		Tenant:     "fixture-roofing",
		CacheDir:   s.dir,
		TTL:        5 * time.Minute,
		RetryAfter: 30 * time.Second,
		Log:        slog.New(slog.NewJSONHandler(s.log, nil)),
		Now:        s.clock.Now,
	})
	if err != nil {
		t.Fatalf("New() = %v", err)
	}
	return c
}

func TestLookups(t *testing.T) {
	s := newSetup(t)
	c := s.client(t)
	ctx := t.Context()

	svc, err := c.ServiceBySlug(ctx, "roof-replacement")
	if err != nil || svc.Title != "Roof Replacement" {
		t.Fatalf("ServiceBySlug(roof-replacement) = %+v, %v", svc, err)
	}
	projects, err := c.ProjectsByService(ctx, svc.ID)
	if err != nil || len(projects) != 1 || projects[0].Slug != "maple-street-reroof" {
		t.Errorf("ProjectsByService(%d) = %d projects, %v; want maple-street-reroof only", svc.ID, len(projects), err)
	}
	gutters, _ := c.ServiceBySlug(ctx, "gutters-and-guards")
	if projects, _ := c.ProjectsByService(ctx, gutters.ID); len(projects) != 2 {
		t.Errorf("ProjectsByService(gutters) = %d projects, want 2 (maple lists both services)", len(projects))
	}
	locations, err := c.Locations(ctx)
	if err != nil || len(locations) != 2 || locations[0].Slug != "sarasota" {
		t.Fatalf("Locations() = %+v, %v; want sarasota first of 2", locations, err)
	}
	sarasota, err := c.LocationBySlug(ctx, "sarasota")
	if err != nil {
		t.Fatalf("LocationBySlug(sarasota) = %v", err)
	}
	if projects, _ := c.ProjectsByLocation(ctx, sarasota.ID); len(projects) != 1 || projects[0].Slug != "maple-street-reroof" {
		t.Errorf("ProjectsByLocation(sarasota) = %d projects, want maple-street-reroof only", len(projects))
	}
	if _, err := c.LocationBySlug(ctx, "nowhere"); !errors.Is(err, ErrNotFound) {
		t.Errorf("LocationBySlug(nowhere) = %v, want ErrNotFound", err)
	}

	tests := []struct {
		name      string
		slug      string
		wantSlug  string
		wantErr   error
		wantMoved string
	}{
		{name: "current slug", slug: "maple-street-reroof", wantSlug: "maple-street-reroof"},
		{name: "previous slug", slug: "maple-reroof", wantMoved: "maple-street-reroof"},
		{name: "unknown", slug: "nope", wantErr: ErrNotFound},
		{name: "draft is not public", slug: "unfinished-draft", wantErr: ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := c.ProjectBySlug(ctx, tt.slug)
			var moved *MovedError
			switch {
			case tt.wantMoved != "":
				if !errors.As(err, &moved) || moved.Slug != tt.wantMoved {
					t.Errorf("ProjectBySlug(%q) = %v, want MovedError{%q}", tt.slug, err, tt.wantMoved)
				}
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("ProjectBySlug(%q) = %v, want %v", tt.slug, err, tt.wantErr)
				}
			default:
				if err != nil || p.Slug != tt.wantSlug {
					t.Errorf("ProjectBySlug(%q) = %q, %v; want %q", tt.slug, p.Slug, err, tt.wantSlug)
				}
			}
		})
	}
	if _, err := c.ServiceBySlug(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ServiceBySlug(nope) = %v, want ErrNotFound", err)
	}
	// Three cached responses served every lookup above.
	if got := s.cms.calls.Load(); got != 3 {
		t.Errorf("CMS calls = %d, want 3 (services, projects and locations, once each)", got)
	}
}

func TestStaleOnError(t *testing.T) {
	s := newSetup(t)
	ctx := t.Context()
	c := s.client(t)
	if _, err := c.Projects(ctx); err != nil {
		t.Fatalf("first Projects() = %v", err)
	}

	// The CMS goes down.
	s.cms.set(func(f *fakeCMS) { f.fail = http.StatusBadGateway })

	s.clock.Add(4 * time.Minute) // within the TTL: no call
	before := s.cms.calls.Load()
	mustHaveProjects(t, c)
	if s.cms.calls.Load() != before {
		t.Errorf("a fresh cache called the CMS")
	}

	s.clock.Add(2 * time.Minute) // past the TTL: one failed refresh, stale content served
	mustHaveProjects(t, c)
	if got := s.cms.calls.Load() - before; got != 1 {
		t.Errorf("refresh calls after the TTL = %d, want 1", got)
	}
	if log := s.log.String(); !strings.Contains(log, "serving stale content") || !strings.Contains(log, "status 502") {
		t.Errorf("log = %s, want a stale-content warning with the status", log)
	}
	if strings.Contains(s.log.String(), "secret-ish") {
		t.Errorf("log contains the upstream response body")
	}

	mustHaveProjects(t, c) // backing off: no call
	s.clock.Add(31 * time.Second)
	mustHaveProjects(t, c) // retried once
	if got := s.cms.calls.Load() - before; got != 2 {
		t.Errorf("calls after RetryAfter = %d, want 2", got)
	}

	// The site restarts while the CMS is still down: content from disk.
	restarted := s.client(t)
	mustHaveProjects(t, restarted)

	// The CMS comes back: the next refresh replaces the content.
	s.cms.set(func(f *fakeCMS) { f.fail = 0 })
	s.clock.Add(time.Minute)
	mustHaveProjects(t, restarted)
	if _, due := restarted.projects.snapshot(s.clock.Now()); due {
		t.Errorf("after a successful refresh the cache is still due")
	}
}

func TestColdStartWithCMSDown(t *testing.T) {
	s := newSetup(t)
	s.cms.set(func(f *fakeCMS) { f.fail = http.StatusServiceUnavailable })
	c := s.client(t)
	if _, err := c.Services(t.Context()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Services() with nothing cached and the CMS down = %v, want ErrUnavailable", err)
	}
}

func TestBadResponseKeepsGoodContent(t *testing.T) {
	tests := []struct {
		name string
		body []byte
	}{
		{"not JSON", []byte("<html>proxy error</html>")},
		{"no docs", []byte(`{"errors":[{"message":"x"}]}`)},
		{"docs not a list", []byte(`{"docs":null}`)},
		{"too large", append(append([]byte(`{"docs":["`), bytes.Repeat([]byte("x"), maxResponseBytes)...), []byte(`"]}`)...)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSetup(t)
			c := s.client(t)
			mustHaveProjects(t, c)
			s.cms.set(func(f *fakeCMS) { f.body = tt.body })
			s.clock.Add(6 * time.Minute)
			mustHaveProjects(t, c)
			if !strings.Contains(s.log.String(), "serving stale content") {
				t.Errorf("log = %s, want a stale-content warning", s.log.String())
			}
		})
	}
}

func TestRevalidateRefetches(t *testing.T) {
	s := newSetup(t)
	c := s.client(t)
	mustHaveProjects(t, c)
	before := s.cms.calls.Load()
	c.Revalidate()
	mustHaveProjects(t, c)
	if got := s.cms.calls.Load() - before; got != 1 {
		t.Errorf("calls after Revalidate = %d, want 1", got)
	}
	// Revalidate never drops content: with the CMS down it is still served.
	s.cms.set(func(f *fakeCMS) { f.fail = http.StatusInternalServerError })
	c.Revalidate()
	mustHaveProjects(t, c)
}

func TestOneFetchForConcurrentColdRequests(t *testing.T) {
	s := newSetup(t)
	s.cms.set(func(f *fakeCMS) { f.delay = 100 * time.Millisecond })
	c := s.client(t)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := c.Services(t.Context()); err != nil {
				t.Errorf("Services() = %v", err)
			}
		})
	}
	wg.Wait()
	if got := s.cms.calls.Load(); got != 1 {
		t.Errorf("CMS calls for 20 concurrent cold requests = %d, want 1", got)
	}
}

func TestSlowRefreshDoesNotQueueVisitors(t *testing.T) {
	s := newSetup(t)
	c := s.client(t)
	mustHaveProjects(t, c)
	s.clock.Add(6 * time.Minute)
	s.cms.set(func(f *fakeCMS) { f.delay = 500 * time.Millisecond })

	// One visitor triggers the slow refresh...
	done := make(chan struct{})
	go func() { defer close(done); mustHaveProjects(t, c) }()
	time.Sleep(50 * time.Millisecond)
	// ...and others are served the cached content at once.
	start := time.Now()
	mustHaveProjects(t, c)
	if waited := time.Since(start); waited > 100*time.Millisecond {
		t.Errorf("a second visitor waited %s for the refresh", waited)
	}
	<-done
}

func TestCanceledVisitorKeepsContentAndDoesNotBackOff(t *testing.T) {
	s := newSetup(t)
	c := s.client(t)
	mustHaveProjects(t, c)
	s.clock.Add(6 * time.Minute)
	s.cms.set(func(f *fakeCMS) { f.delay = time.Second })

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Projects(ctx); err != nil {
		t.Errorf("Projects(canceled) = %v, want the cached content", err)
	}
	if _, due := c.projects.snapshot(s.clock.Now()); !due {
		t.Errorf("a visitor who left put the cache into back-off")
	}
}

func TestCacheFileForAnotherTenantIsIgnored(t *testing.T) {
	s := newSetup(t)
	mustHaveProjects(t, s.client(t))
	c, err := New(Options{BaseURL: s.cms.srv.URL, Tenant: "someone-else", CacheDir: s.dir, Now: s.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	if body, _ := c.projects.snapshot(s.clock.Now()); body != nil {
		t.Errorf("a cache file written for fixture-roofing was loaded for someone-else")
	}
}

func TestNewValidates(t *testing.T) {
	for _, opts := range []Options{{Tenant: "x"}, {BaseURL: "not a url", Tenant: "x"}, {BaseURL: "https://cms.test"}} {
		if _, err := New(opts); err == nil {
			t.Errorf("New(%+v) = nil error, want one", opts)
		}
	}
}

func mustHaveProjects(t *testing.T, c *Client) {
	t.Helper()
	projects, err := c.Projects(t.Context())
	if err != nil || len(projects) != 2 {
		t.Fatalf("Projects() = %d projects, %v; want the 2 fixture projects", len(projects), err)
	}
}
