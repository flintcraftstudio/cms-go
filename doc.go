// Package cms reads a FlintCraft client's content (services, galleries and
// projects) from the FlintCraft CMS, the multi-tenant Payload instance at
// cms.flintcraftstudio.com.
//
// A site makes one Client at startup and calls it from its handlers:
//
//	cmsClient, err := cms.New(cms.Options{
//		BaseURL:  cfg.CMS.URL,      // https://cms.flintcraftstudio.com
//		Tenant:   cfg.CMS.Tenant,   // the client's tenant slug
//		CacheDir: cfg.CMS.CacheDir, // a volume, so content survives a restart
//		Log:      log,
//	})
//	mux.Handle("POST /_cms/revalidate", cmsClient.RevalidateHandler(cfg.CMS.WebhookSecret))
//
// # Stale on error
//
// The site must keep serving when the CMS is slow or down. Every response
// is cached in memory and in CacheDir. After the TTL, the next request
// refreshes it; if that fails, the old content is served and the error is
// logged, and the refresh is retried after RetryAfter. Only a site with no
// cached content at all (first start, empty CacheDir) returns
// ErrUnavailable.
//
// # Revalidation
//
// The CMS posts to /_cms/revalidate when content changes. RevalidateHandler
// checks the request's HMAC signature and marks the cache stale, so the next
// request fetches fresh content. It never deletes content: if the CMS is
// down by then, the old content is still served.
//
// Imports: the standard library only.
package cms
