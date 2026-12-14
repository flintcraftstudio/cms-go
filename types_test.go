package cms

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// The fixtures in testdata are real responses recorded from a local CMS
// seeded with `pnpm seed:content` (tenant fixture-roofing).

func decodeFixture[T any](t *testing.T, name string) []T {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Docs []T `json:"docs"`
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	return resp.Docs
}

func TestDecodeServices(t *testing.T) {
	services := decodeFixture[Service](t, "services.json")

	var got []string
	for _, s := range services {
		got = append(got, s.Slug)
	}
	if diff := cmp.Diff([]string{"roof-replacement", "gutters-and-guards"}, got); diff != "" {
		t.Errorf("service order (-want +got):\n%s", diff)
	}

	gallery := services[0].Gallery
	var captions []string
	for _, g := range gallery {
		captions = append(captions, g.Caption)
	}
	if diff := cmp.Diff([]string{"Day one: tear-off down to the deck", "Underlayment and ice shield", ""}, captions); diff != "" {
		t.Errorf("gallery captions (-want +got):\n%s", diff)
	}
	img := gallery[0].Image
	if img.IsZero() || img.Alt == "" || img.Width != 2400 || img.Height != 1600 {
		t.Errorf("gallery[0].Image = %+v, want a populated 2400x1600 image with alt text", img)
	}
	if diff := cmp.Diff([]string{"Tear-off", "Finished roofs"}, GalleryCategories(gallery)); diff != "" {
		t.Errorf("GalleryCategories (-want +got):\n%s", diff)
	}
	if len(services[1].Gallery) != 0 {
		t.Errorf("services[1].Gallery = %v, want empty", services[1].Gallery)
	}
}

func TestDecodeProjects(t *testing.T) {
	projects := decodeFixture[Project](t, "projects.json")
	if len(projects) != 2 {
		t.Fatalf("len(projects) = %d, want 2 (the draft must not be in the public API)", len(projects))
	}
	maple, gutter := projects[0], projects[1]

	if maple.Slug != "maple-street-reroof" || !cmp.Equal(maple.PreviousSlugs, []string{"maple-reroof"}) {
		t.Errorf("maple slug = %q, previous = %v", maple.Slug, maple.PreviousSlugs)
	}
	if want := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC); !maple.PublishedAt.Equal(want) {
		t.Errorf("maple.PublishedAt = %v, want %v", maple.PublishedAt, want)
	}
	var services []string
	for _, s := range maple.Services {
		services = append(services, s.Slug)
	}
	if diff := cmp.Diff([]string{"roof-replacement", "gutters-and-guards"}, services); diff != "" {
		t.Errorf("maple.Services (-want +got):\n%s", diff)
	}
	if maple.Location.Name != "Sarasota" || maple.Location.Region != "Sarasota County" || gutter.Location.ID != 0 {
		t.Errorf("Location = %+v (maple), %+v (gutter); want Sarasota and none", maple.Location, gutter.Location)
	}
	if want := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC); !maple.CompletedOn.Equal(want) || !gutter.CompletedOn.IsZero() {
		t.Errorf("CompletedOn = %v (maple), %v (gutter); want %v and zero", maple.CompletedOn, gutter.CompletedOn, want)
	}
	if diff := cmp.Diff(Scope{"Full tear-off to the deck", "Ice and water shield", "Architectural shingles"}, maple.Scope); diff != "" {
		t.Errorf("maple.Scope (-want +got):\n%s", diff)
	}
	var stages [][2]string
	for _, ph := range maple.Photos {
		if ph.Image.IsZero() {
			t.Errorf("photo %q has no populated image", ph.Caption)
		}
		stages = append(stages, [2]string{ph.Caption, ph.Stage})
	}
	want := [][2]string{
		{"The original roof, curling and leaking", StageBefore},
		{"Underlayment going down", StageDuring},
		{"Finished charcoal shingles", StageAfter},
	}
	if diff := cmp.Diff(want, stages); diff != "" {
		t.Errorf("maple.Photos (-want +got):\n%s", diff)
	}
	for _, want := range []string{"<h2>The problem</h2>", "<strong>curling</strong>", `rel="noopener noreferrer"`, `<figure><img src="`} {
		if !strings.Contains(string(maple.Body()), want) {
			t.Errorf("maple.Body() is missing %q", want)
		}
	}

	wantReview := Review{
		Quote:  "They tore off two layers in a day and left the yard cleaner than they found it.",
		Author: "Dana R.",
		Rating: 5,
		URL:    "https://maps.app.goo.gl/fixture",
	}
	if diff := cmp.Diff(wantReview, maple.Review); diff != "" {
		t.Errorf("maple.Review (-want +got):\n%s", diff)
	}
	if !gutter.Review.IsZero() || gutter.Review != (Review{}) {
		t.Errorf("gutter.Review = %+v, want zero (the CMS sends nulls)", gutter.Review)
	}

	// SEO fallbacks: maple overrides the title; gutter overrides nothing.
	if got := maple.SEOTitle(); got != "Maple Street Reroof | Fixture Roofing" {
		t.Errorf("maple.SEOTitle() = %q", got)
	}
	if got := maple.SEODescription(); got != maple.Summary {
		t.Errorf("maple.SEODescription() = %q, want the summary", got)
	}
	if got := gutter.SEOTitle(); got != "Gutter Guard Install" {
		t.Errorf("gutter.SEOTitle() = %q, want the title", got)
	}
	if got := gutter.ShareImage(); got.ID != gutter.Cover.ID || got.IsZero() {
		t.Errorf("gutter.ShareImage() = %+v, want the cover", got)
	}
}

func TestSrcSet(t *testing.T) {
	projects := decodeFixture[Project](t, "projects.json")
	big, small := projects[0].Cover, projects[1].Cover

	got := big.SrcSet()
	want := big.Sizes.Card.URL + " 800w, " + big.Sizes.Full.URL + " 1600w, " + big.URL + " 2400w"
	if got != want {
		t.Errorf("SrcSet() of a 2400w image = %q, want %q", got, want)
	}
	if big.Src() != big.Sizes.Card.URL {
		t.Errorf("Src() = %q, want the card size", big.Src())
	}
	// 600w: the CMS made no card or full size, so only the original.
	if got, want := small.SrcSet(), small.URL+" 600w"; got != want {
		t.Errorf("SrcSet() of a 600w image = %q, want %q", got, want)
	}
	if small.Src() != small.URL {
		t.Errorf("Src() of a 600w image = %q, want the original", small.Src())
	}
	if got := (Media{ID: 3}).SrcSet(); got != "" {
		t.Errorf("SrcSet() of an unpopulated image = %q, want empty", got)
	}
}

func TestUnpopulatedRelations(t *testing.T) {
	tests := []struct {
		name string
		json string
		want Project
	}{
		{"bare IDs", `{"cover": 7, "services": [3, 4], "location": 9, "photos": [{"image": 1}], "meta": {"image": null}}`,
			Project{Cover: Media{ID: 7}, Services: []ServiceRef{{ID: 3}, {ID: 4}}, Location: Location{ID: 9}, Photos: []ProjectPhoto{{Image: Media{ID: 1}}}}},
		{"nulls", `{"cover": null, "location": null, "publishedAt": null, "completedOn": null}`, Project{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got Project
			if err := json.Unmarshal([]byte(tt.json), &got); err != nil {
				t.Fatalf("Unmarshal(%s) = %v", tt.json, err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("Unmarshal(%s) (-want +got):\n%s", tt.json, diff)
			}
			if !got.Cover.IsZero() {
				t.Errorf("unpopulated Cover.IsZero() = false")
			}
		})
	}
	var m Media
	if err := json.Unmarshal([]byte(`"not-an-id"`), &m); err == nil {
		t.Errorf("Unmarshal of a string media = nil error, want one")
	}
}
