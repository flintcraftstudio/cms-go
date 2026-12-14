package cms

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"strconv"
	"strings"
	"time"
)

// Media is an uploaded image. URLs point at the public media domain, not
// the CMS. A relationship the API didn't populate (or a deleted image) has
// only an ID, and IsZero reports true.
type Media struct {
	ID       int    `json:"id"`
	Alt      string `json:"alt"`
	URL      string `json:"url"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	MimeType string `json:"mimeType"`
	Sizes    struct {
		// Thumb is a 400x300 crop, for small cards and admin lists.
		Thumb ImageSize `json:"thumb"`
		// Card is 800 wide, proportional.
		Card ImageSize `json:"card"`
		// Full is 1600 wide, proportional.
		Full ImageSize `json:"full"`
	} `json:"sizes"`
}

// ImageSize is one generated size of a Media. URL is empty when the CMS
// didn't generate it, because the original was smaller.
type ImageSize struct {
	URL      string `json:"url"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	MimeType string `json:"mimeType"`
}

// IsZero reports whether m has no image to show: unpopulated, deleted, or
// missing its URL or dimensions.
func (m Media) IsZero() bool {
	return m.URL == "" || m.Width == 0 || m.Height == 0
}

// SrcSet returns an srcset of the proportional sizes and the original,
// smallest first, e.g. "…-800x533.webp 800w, …-1600x1067.webp 1600w, ….jpg 2560w".
// Thumb is left out because it is a crop with a different aspect ratio.
func (m Media) SrcSet() string {
	if m.IsZero() {
		return ""
	}
	var parts []string
	for _, s := range []ImageSize{m.Sizes.Card, m.Sizes.Full} {
		if s.URL != "" && s.Width > 0 && s.Width < m.Width {
			parts = append(parts, s.URL+" "+strconv.Itoa(s.Width)+"w")
		}
	}
	parts = append(parts, m.URL+" "+strconv.Itoa(m.Width)+"w")
	return strings.Join(parts, ", ")
}

// Src returns the smallest proportional size, for an img's src fallback.
func (m Media) Src() string {
	if m.Sizes.Card.URL != "" && m.Sizes.Card.Width < m.Width {
		return m.Sizes.Card.URL
	}
	return m.URL
}

// UnmarshalJSON accepts a populated object, a bare ID or null.
func (m *Media) UnmarshalJSON(b []byte) error {
	id, ok, err := bareID(b)
	if err != nil {
		return fmt.Errorf("cms: media: %w", err)
	}
	if ok {
		*m = Media{ID: id}
		return nil
	}
	type plain Media
	return json.Unmarshal(b, (*plain)(m))
}

// GalleryImage is one photo in a service's gallery, in the order the client
// set in the CMS. Category is optional; sites can group photos under filter
// tabs by it.
type GalleryImage struct {
	Image    Media  `json:"image"`
	Caption  string `json:"caption"`
	Category string `json:"category"`
}

// GalleryCategories returns the distinct non-empty categories in gallery, in
// the order they first appear.
func GalleryCategories(gallery []GalleryImage) []string {
	var out []string
	seen := map[string]bool{}
	for _, g := range gallery {
		if g.Category != "" && !seen[g.Category] {
			seen[g.Category] = true
			out = append(out, g.Category)
		}
	}
	return out
}

// Location is a place the client works, e.g. Sarasota. Only ID is set when
// the API didn't populate it.
type Location struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Slug   string `json:"slug"`
	Region string `json:"region"`
}

// UnmarshalJSON accepts a populated object, a bare ID or null.
func (l *Location) UnmarshalJSON(b []byte) error {
	id, ok, err := bareID(b)
	if err != nil {
		return fmt.Errorf("cms: location: %w", err)
	}
	if ok {
		*l = Location{ID: id}
		return nil
	}
	type plain Location
	return json.Unmarshal(b, (*plain)(l))
}

// Photo stages. A ProjectPhoto's Stage is one of these, or empty.
const (
	StageBefore = "before"
	StageDuring = "during"
	StageAfter  = "after"
)

// ProjectPhoto is one photo of a project, in the order the client set.
type ProjectPhoto struct {
	Image   Media  `json:"image"`
	Caption string `json:"caption"`
	// Stage is StageBefore, StageDuring, StageAfter or empty.
	Stage string `json:"stage"`
}

// Scope is a project's list of what the job included, one item per entry.
type Scope []string

// UnmarshalJSON reads the CMS's [{"item": "..."}] rows.
func (sc *Scope) UnmarshalJSON(b []byte) error {
	var rows []struct {
		Item string `json:"item"`
	}
	if err := json.Unmarshal(b, &rows); err != nil {
		return fmt.Errorf("cms: scope: %w", err)
	}
	*sc = nil
	for _, r := range rows {
		*sc = append(*sc, r.Item)
	}
	return nil
}

// Service is one of the client's services, with its gallery.
type Service struct {
	ID      int            `json:"id"`
	Title   string         `json:"title"`
	Slug    string         `json:"slug"`
	Gallery []GalleryImage `json:"gallery"`
}

// ServiceRef is the service a project belongs to. Only ID is set when the
// API didn't populate it.
type ServiceRef struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	Slug  string `json:"slug"`
}

// UnmarshalJSON accepts a populated object, a bare ID or null.
func (s *ServiceRef) UnmarshalJSON(b []byte) error {
	id, ok, err := bareID(b)
	if err != nil {
		return fmt.Errorf("cms: service: %w", err)
	}
	if ok {
		*s = ServiceRef{ID: id}
		return nil
	}
	type plain ServiceRef
	return json.Unmarshal(b, (*plain)(s))
}

// Meta is a project's optional search and sharing overrides. Empty fields
// mean "use the title, summary or cover" (see Project.SEOTitle and friends).
type Meta struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Image       Media  `json:"image"`
}

// Review is the customer's review of a project, copied from where it was
// posted. The CMS requires an Author whenever there is a Quote. Rating is
// 1-5, or 0 when the review has none. URL is the original review, http(s)
// only, or empty.
type Review struct {
	Quote  string `json:"quote"`
	Author string `json:"author"`
	Rating int    `json:"rating"`
	URL    string `json:"url"`
}

// IsZero reports whether there is no review to show.
func (r Review) IsZero() bool { return strings.TrimSpace(r.Quote) == "" }

// Project is a published project. Drafts never reach the public API.
type Project struct {
	ID      int    `json:"id"`
	Title   string `json:"title"`
	Slug    string `json:"slug"`
	Summary string `json:"summary"`
	// BodyHTML is clean HTML the CMS rendered from the rich text: h2-h3,
	// p, strong, em, ul/ol/li, a, br and figure/img with alt, width,
	// height and srcset. Text is escaped and links are restricted to
	// http(s), mailto, tel and site-relative URLs, so it is safe to render
	// as is (see Body).
	BodyHTML string `json:"bodyHTML"`
	Cover    Media  `json:"cover"`
	// Photos are the project's photos, in the order the client set.
	Photos []ProjectPhoto `json:"photos"`
	// Services are every service the project shows off.
	Services []ServiceRef `json:"services"`
	// Location is zero (ID 0) when none is set.
	Location Location `json:"location"`
	// CompletedOn is the month the job was finished; zero when not set.
	CompletedOn time.Time `json:"completedOn"`
	Scope       Scope     `json:"scope"`
	// PublishedAt is zero for a project published without a date.
	PublishedAt time.Time `json:"publishedAt"`
	// PreviousSlugs are old slugs that should 301 to Slug.
	PreviousSlugs []string `json:"previousSlugs"`
	Meta          Meta     `json:"meta"`
	// Review is zero (see Review.IsZero) when the project has none.
	Review Review `json:"review"`
}

// Body returns BodyHTML as trusted HTML for html/template or templ.Raw.
// The CMS sanitizes it (see BodyHTML).
func (p Project) Body() template.HTML {
	return template.HTML(p.BodyHTML) // sanitized by the CMS, see BodyHTML
}

// SEOTitle returns the meta title, or the project title.
func (p Project) SEOTitle() string {
	if p.Meta.Title != "" {
		return p.Meta.Title
	}
	return p.Title
}

// SEODescription returns the meta description, or the summary.
func (p Project) SEODescription() string {
	if p.Meta.Description != "" {
		return p.Meta.Description
	}
	return p.Summary
}

// HasService reports whether the project is linked to the service with id.
func (p Project) HasService(id int) bool {
	for _, s := range p.Services {
		if s.ID == id {
			return true
		}
	}
	return false
}

// ShareImage returns the meta image, or the cover. It is zero when neither
// is set.
func (p Project) ShareImage() Media {
	if !p.Meta.Image.IsZero() {
		return p.Meta.Image
	}
	return p.Cover
}

// bareID reports whether b is a bare numeric ID, or null (ok with id 0).
func bareID(b []byte) (id int, ok bool, err error) {
	b = bytes.TrimSpace(b)
	if bytes.Equal(b, []byte("null")) {
		return 0, true, nil
	}
	if len(b) == 0 || b[0] == '{' {
		return 0, false, nil
	}
	n, err := strconv.Atoi(string(bytes.Trim(b, `"`)))
	if err != nil {
		return 0, false, fmt.Errorf("unexpected value %.40s", b)
	}
	return n, true, nil
}
