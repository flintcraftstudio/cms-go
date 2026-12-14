# cms-go

Go client for the FlintCraft CMS (`cms.flintcraftstudio.com`). A client site
uses it to read its own services, galleries and projects, and keeps serving
cached content when the CMS is down.

```go
import cms "github.com/flintcraftstudio/cms-go"

c, err := cms.New(cms.Options{
	BaseURL:  cfg.CMS.URL,
	Tenant:   cfg.CMS.Tenant,   // e.g. "acme-roofing"
	CacheDir: cfg.CMS.CacheDir, // on a volume, so a restart keeps content
	Log:      log,
})
mux.Handle("POST "+cms.RevalidatePath, c.RevalidateHandler(cfg.CMS.WebhookSecret))
```

- `Services`, `ServiceBySlug`, `Projects`, `ProjectsByService`, `ProjectBySlug`,
  `Locations`, `LocationBySlug`, `ProjectsByLocation`.
- Service galleries carry an optional `Category` (`GalleryCategories` lists
  them for filter tabs). Projects carry several `Services`, a `Location`,
  `CompletedOn`, a `Scope` list and `Photos` with a caption and an optional
  before/during/after `Stage`, and an optional customer `Review` (quote,
  author, 1-5 rating, link to the original; `Review.IsZero` when absent).
- `ErrNotFound` → 404. `*MovedError` (an old project slug) → 301 to its
  current slug. `ErrUnavailable` (CMS down, nothing cached yet) → 503.
- `Project.Body()` is the CMS's sanitized HTML, ready for templ.Raw.
- `Media.SrcSet()` / `Media.Src()` build responsive images.

Content is cached for `TTL` (5m). After that, a failed refresh serves the old
content, logs a warning and retries after `RetryAfter` (30s). The CMS signs
revalidate requests with the tenant's webhook secret (`X-CMS-Signature`,
HMAC-SHA256 over `<timestamp>.<body>`, 5-minute window).

## Fixtures

`testdata/*.json` are real responses from a local CMS seeded with
`pnpm seed:content` in flintcraft-cms. Re-record them after a schema change.

Standard library only; go-cmp in tests.
