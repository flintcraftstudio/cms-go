package cms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// ErrNotFound means the tenant has no published service or project with
// that slug. Sites answer 404.
var ErrNotFound = errors.New("cms: not found")

// ErrUnavailable means the CMS couldn't be reached and nothing is cached
// yet (first start, empty cache directory). Sites answer 503.
var ErrUnavailable = errors.New("cms: unavailable")

// MovedError means the slug asked for is an old slug of a project that now
// lives at Slug. Sites answer 301 to the project's current URL.
type MovedError struct {
	// Slug is the project's current slug.
	Slug string
}

// Error describes the move.
func (e *MovedError) Error() string { return "cms: moved to " + e.Slug }

// Defaults for Options fields left zero.
const (
	DefaultTTL        = 5 * time.Minute
	DefaultRetryAfter = 30 * time.Second
	DefaultTimeout    = 5 * time.Second
)

// maxResponseBytes caps one API response. A tenant's whole catalogue is
// well under this; a proxy error page or a broken upstream must not fill
// memory.
const maxResponseBytes = 16 << 20

// Options configure a Client. BaseURL and Tenant are required.
type Options struct {
	// BaseURL is the CMS origin, e.g. https://cms.flintcraftstudio.com.
	BaseURL string
	// Tenant is the client's tenant slug, e.g. "acme-roofing".
	Tenant string
	// CacheDir persists responses so a restart during a CMS outage still
	// has content. Empty means memory only.
	CacheDir string
	// TTL is how long a response is served before it is refreshed.
	TTL time.Duration
	// RetryAfter is how long stale content is served after a failed
	// refresh before trying again, so an outage costs one slow request per
	// RetryAfter rather than one per visitor.
	RetryAfter time.Duration
	// HTTP is the client for CMS calls. Leave nil for one with
	// DefaultTimeout. Never pass http.DefaultClient, which has no timeout.
	HTTP *http.Client
	// Log receives a warning each time stale content is served after a
	// failed refresh. Leave nil to discard.
	Log *slog.Logger
	// Now is the clock, for tests. Leave nil for time.Now.
	Now func() time.Time
}

// Client reads one tenant's published content. It is safe for concurrent
// use. Make one per site at startup.
type Client struct {
	baseURL    string
	tenant     string
	cacheDir   string
	ttl        time.Duration
	retryAfter time.Duration
	http       *http.Client
	log        *slog.Logger
	now        func() time.Time

	services  *entry
	projects  *entry
	locations *entry
}

// entry is one cached API response.
type entry struct {
	name  string // file name in CacheDir, and the log key
	query url.Values
	path  string // API path, e.g. /api/services

	refresh sync.Mutex // one fetch at a time

	mu        sync.RWMutex
	body      []byte    // last good response; nil until the first success
	fetchedAt time.Time // when body was fetched
	nextTry   time.Time // don't fetch before this (fresh, or backing off)
}

// New returns a Client for opts, loading any content persisted in
// CacheDir. It doesn't call the CMS: the first request does.
func New(opts Options) (*Client, error) {
	base := strings.TrimRight(opts.BaseURL, "/")
	if _, err := url.ParseRequestURI(base); err != nil || base == "" {
		return nil, fmt.Errorf("cms: base URL %q: invalid", opts.BaseURL)
	}
	if opts.Tenant == "" {
		return nil, errors.New("cms: tenant is required")
	}
	c := &Client{
		baseURL:    base,
		tenant:     opts.Tenant,
		cacheDir:   opts.CacheDir,
		ttl:        or(opts.TTL, DefaultTTL),
		retryAfter: or(opts.RetryAfter, DefaultRetryAfter),
		http:       opts.HTTP,
		log:        opts.Log,
		now:        opts.Now,
	}
	if c.http == nil {
		c.http = &http.Client{Timeout: DefaultTimeout}
	}
	if c.log == nil {
		c.log = slog.New(slog.DiscardHandler)
	}
	if c.now == nil {
		c.now = time.Now
	}

	tenant := url.Values{"where[tenant.slug][equals]": {opts.Tenant}, "depth": {"1"}, "pagination": {"false"}}
	c.services = &entry{name: "services", path: "/api/services", query: with(tenant, "sort", "_order")}
	c.projects = &entry{name: "projects", path: "/api/projects", query: with(tenant, "sort", "-publishedAt")}
	c.locations = &entry{name: "locations", path: "/api/locations", query: with(tenant, "sort", "_order")}

	if c.cacheDir != "" {
		if err := os.MkdirAll(c.cacheDir, 0o750); err != nil {
			return nil, fmt.Errorf("cms: cache dir: %w", err)
		}
		for _, e := range c.entries() {
			if err := c.load(e); err != nil {
				// A missing or corrupt file only means a cold start.
				c.log.Warn("cms: ignoring cached content", "cache", e.name, "error", err)
			}
		}
	}
	return c, nil
}

// Services returns the tenant's services in the order set in the CMS.
// The error is ErrUnavailable when the CMS is down and nothing is cached.
func (c *Client) Services(ctx context.Context) ([]Service, error) {
	var resp struct {
		Docs []Service `json:"docs"`
	}
	if err := c.get(ctx, c.services, &resp); err != nil {
		return nil, err
	}
	return resp.Docs, nil
}

// ServiceBySlug returns the service with slug. The error is ErrNotFound
// when there is none, or ErrUnavailable (see Services).
func (c *Client) ServiceBySlug(ctx context.Context, slug string) (Service, error) {
	services, err := c.Services(ctx)
	if err != nil {
		return Service{}, err
	}
	for _, s := range services {
		if s.Slug == slug {
			return s, nil
		}
	}
	return Service{}, fmt.Errorf("cms: service %q: %w", slug, ErrNotFound)
}

// Projects returns the tenant's published projects, newest first. The
// error is ErrUnavailable when the CMS is down and nothing is cached.
func (c *Client) Projects(ctx context.Context) ([]Project, error) {
	var resp struct {
		Docs []Project `json:"docs"`
	}
	if err := c.get(ctx, c.projects, &resp); err != nil {
		return nil, err
	}
	return resp.Docs, nil
}

// ProjectsByService returns the published projects linked to the service
// with serviceID (among others), newest first, or ErrUnavailable (see
// Projects).
func (c *Client) ProjectsByService(ctx context.Context, serviceID int) ([]Project, error) {
	projects, err := c.Projects(ctx)
	if err != nil {
		return nil, err
	}
	var out []Project
	for _, p := range projects {
		if p.HasService(serviceID) {
			out = append(out, p)
		}
	}
	return out, nil
}

// Locations returns the tenant's locations in the order set in the CMS.
// The error is ErrUnavailable when the CMS is down and nothing is cached.
func (c *Client) Locations(ctx context.Context) ([]Location, error) {
	var resp struct {
		Docs []Location `json:"docs"`
	}
	if err := c.get(ctx, c.locations, &resp); err != nil {
		return nil, err
	}
	return resp.Docs, nil
}

// LocationBySlug returns the location with slug. The error is ErrNotFound
// when there is none, or ErrUnavailable (see Locations).
func (c *Client) LocationBySlug(ctx context.Context, slug string) (Location, error) {
	locations, err := c.Locations(ctx)
	if err != nil {
		return Location{}, err
	}
	for _, l := range locations {
		if l.Slug == slug {
			return l, nil
		}
	}
	return Location{}, fmt.Errorf("cms: location %q: %w", slug, ErrNotFound)
}

// ProjectsByLocation returns the published projects at the location with
// locationID, newest first, or ErrUnavailable (see Projects).
func (c *Client) ProjectsByLocation(ctx context.Context, locationID int) ([]Project, error) {
	projects, err := c.Projects(ctx)
	if err != nil {
		return nil, err
	}
	var out []Project
	for _, p := range projects {
		if p.Location.ID == locationID {
			out = append(out, p)
		}
	}
	return out, nil
}

func (c *Client) entries() []*entry { return []*entry{c.services, c.projects, c.locations} }

// ProjectBySlug returns the published project with slug. When slug is one
// of a project's previous slugs, the error is a *MovedError naming its
// current slug. Otherwise the error is ErrNotFound when there is no such
// project, or ErrUnavailable (see Projects).
func (c *Client) ProjectBySlug(ctx context.Context, slug string) (Project, error) {
	projects, err := c.Projects(ctx)
	if err != nil {
		return Project{}, err
	}
	for _, p := range projects {
		if p.Slug == slug {
			return p, nil
		}
	}
	for _, p := range projects {
		if slices.Contains(p.PreviousSlugs, slug) {
			return Project{}, &MovedError{Slug: p.Slug}
		}
	}
	return Project{}, fmt.Errorf("cms: project %q: %w", slug, ErrNotFound)
}

// Revalidate marks all cached content stale, so the next request fetches
// fresh content. Content is kept: if that fetch fails, it is still served.
func (c *Client) Revalidate() {
	for _, e := range c.entries() {
		e.mu.Lock()
		e.nextTry = time.Time{}
		e.mu.Unlock()
	}
}

// get decodes e's response into v, refreshing it first when it is due.
func (c *Client) get(ctx context.Context, e *entry, v any) error {
	body, err := c.body(ctx, e)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("cms: %s: decode: %w", e.name, err)
	}
	return nil
}

// body returns e's response: the cached one while it is fresh, a new one
// when a refresh succeeds, and the cached one again when it fails.
func (c *Client) body(ctx context.Context, e *entry) ([]byte, error) {
	if body, due := e.snapshot(c.now()); !due {
		return body, nil
	}
	if body, _ := e.snapshot(c.now()); body != nil {
		// Someone is already refreshing: serve what we have rather than
		// queue every visitor behind a slow CMS.
		if !e.refresh.TryLock() {
			return body, nil
		}
	} else {
		e.refresh.Lock() // nothing to serve yet: wait for the fetch
	}
	defer e.refresh.Unlock()

	// Another request may have refreshed while we waited for the lock.
	if body, due := e.snapshot(c.now()); !due {
		return body, nil
	}

	fresh, err := c.fetch(ctx, e)
	now := c.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil {
		e.body, e.fetchedAt, e.nextTry = fresh, now, now.Add(c.ttl)
		if perr := c.persist(e); perr != nil {
			c.log.WarnContext(ctx, "cms: persist cache", "cache", e.name, "error", perr)
		}
		return fresh, nil
	}
	if errors.Is(err, context.Canceled) {
		// The visitor left: not the CMS's fault, so don't back off.
		if e.body != nil {
			return e.body, nil
		}
		return nil, err
	}
	e.nextTry = now.Add(c.retryAfter)
	if e.body == nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	c.log.WarnContext(ctx, "cms: serving stale content",
		"cache", e.name, "age", now.Sub(e.fetchedAt).Round(time.Second).String(), "error", err)
	return e.body, nil
}

// snapshot returns the cached body and whether a refresh is due.
func (e *entry) snapshot(now time.Time) (body []byte, due bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.body, e.body == nil || !now.Before(e.nextTry)
}

// fetch calls the CMS for e. The error never contains the response body.
func (c *Client) fetch(ctx context.Context, e *entry) ([]byte, error) {
	u := c.baseURL + e.path + "?" + e.query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("cms: %s: %w", e.name, err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cms: %s: %w", e.name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := readLimited(resp.Body, maxResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("cms: %s: %w", e.name, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cms: %s: status %d", e.name, resp.StatusCode)
	}
	// Check the shape before it replaces good content.
	var probe struct {
		Docs json.RawMessage `json:"docs"`
	}
	if err := json.Unmarshal(body, &probe); err != nil || len(probe.Docs) == 0 || probe.Docs[0] != '[' {
		return nil, fmt.Errorf("cms: %s: response has no docs list", e.name)
	}
	return body, nil
}

// cacheFile is the persisted form of an entry.
type cacheFile struct {
	Tenant    string          `json:"tenant"`
	FetchedAt time.Time       `json:"fetchedAt"`
	Body      json.RawMessage `json:"body"`
}

// load reads e from CacheDir. Content from a file is due for a refresh
// when its TTL has passed, like content fetched in this process.
func (c *Client) load(e *entry) error {
	b, err := os.ReadFile(filepath.Join(c.cacheDir, e.name+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var f cacheFile
	if err := json.Unmarshal(b, &f); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	if f.Tenant != c.tenant {
		return fmt.Errorf("file is for tenant %q", f.Tenant)
	}
	e.body, e.fetchedAt, e.nextTry = f.Body, f.FetchedAt, f.FetchedAt.Add(c.ttl)
	return nil
}

// persist writes e to CacheDir atomically: a crash mid-write leaves the
// previous file, never a truncated one. The caller holds e.mu.
func (c *Client) persist(e *entry) error {
	if c.cacheDir == "" {
		return nil
	}
	b, err := json.Marshal(cacheFile{Tenant: c.tenant, FetchedAt: e.fetchedAt, Body: e.body})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.cacheDir, e.name+".*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // no-op after the rename
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(c.cacheDir, e.name+".json"))
}

// readLimited reads all of r, up to limit bytes. More than that is an
// error rather than a silently cut-off body that fails to decode.
func readLimited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("response larger than %d bytes", limit)
	}
	return b, nil
}

func or(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func with(v url.Values, key, value string) url.Values {
	out := url.Values{}
	for k, vs := range v {
		out[k] = append([]string(nil), vs...)
	}
	out.Set(key, value)
	return out
}
