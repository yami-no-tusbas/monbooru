package web

import (
	"bytes"
	"fmt"
	"image/color"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestTagSuggest_TargetParam(t *testing.T) {
	srv := newTestServer(t)
	cx := srv.active()
	for _, name := range []string{"sword", "shield"} {
		if _, err := cx.TagSvc.GetOrCreateTag(name, 1); err != nil {
			t.Fatalf("create tag %q: %v", name, err)
		}
	}
	w := do(srv, "GET", "/internal/tags/suggest?target=swo")
	body := w.Body.String()
	wantIn(t, body, "sword")
	wantNotIn(t, body, "shield")
}

var tagFieldRe = regexp.MustCompile(`<input([^>]*)>\s*<div id="[^"]*" class="suggest-dropdown tag-suggest-dropdown">`)

func TestTagsFieldsAskTheTagSuggestRoute(t *testing.T) {
	srv := newTestServer(t)
	image := seedImage(t, srv, "fields.png", 10, 10)
	tag := mustTag(t, srv.tagSvc(), "field_tag", srv.active().GeneralCategoryID)
	seen := map[string]bool{}
	for _, page := range []string{"/", "/tags", "/images/" + strconv.FormatInt(image, 10), fmt.Sprintf("/tags/%d", tag.ID)} {
		w := do(srv, "GET", page)
		if w.Code != http.StatusOK {
			t.Fatalf("%s = %d", page, w.Code)
		}
		for _, m := range tagFieldRe.FindAllStringSubmatch(w.Body.String(), -1) {
			id := regexp.MustCompile(`id="([^"]*)"`).FindStringSubmatch(m[1])
			if id == nil {
				t.Fatalf("%s: a tag field with no id: %s", page, m[1])
			}
			seen[id[1]] = true
			if !strings.Contains(m[1], `hx-get="`+tagSuggestRoute+`"`) {
				t.Errorf("%s: %s asks elsewhere: %s", page, id[1], m[1])
			}
		}
	}
	for _, id := range []string{"tag-input", "batch-tag-input", "batch-strip-input", "batch-imply-target", "tag-create-name", "tag-reject-name",
		"batch-alias-canon", "alias-create-canon", "detail-alias-canon", "implied-by-add-input", "implication-add-input"} {
		if !seen[id] {
			t.Errorf("no page rendered the tag field %s", id)
		}
	}
}

func TestTagSuggest_AnEmptyWordListsNothing(t *testing.T) {
	srv := newTestServer(t)
	if _, err := srv.active().TagSvc.GetOrCreateTag("sword", 1); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"tag=", "q=", "target=", ""} {
		w := do(srv, "GET", "/internal/tags/suggest?"+query)
		wantCode(t, w, http.StatusNoContent)
		wantNotIn(t, w.Body.String(), "sword")
	}
}

func TestTagSuggest_TheCreateDialogLeavesOutRatings(t *testing.T) {
	srv := newTestServer(t)
	if _, err := srv.active().TagSvc.GetOrCreateTag("questline", srv.active().GeneralCategoryID); err != nil {
		t.Fatal(err)
	}
	body := do(srv, "GET", "/internal/tags/suggest?name=ques").Body.String()
	wantIn(t, body, `data-tag-name="questline"`)
	wantNotIn(t, body, "rating:questionable")
	wantNotIn(t, do(srv, "GET", "/internal/tags/suggest?name=rating:ques").Body.String(), "questionable")
	wantIn(t, do(srv, "GET", "/internal/tags/suggest?tag=ques").Body.String(), "rating:questionable")
}

func TestTagSuggest_CanonicalInputQualifiesAnAmbiguousGeneralName(t *testing.T) {
	srv := newTestServer(t)
	cx := srv.active()
	speciesID := categoryIDByName(t, srv, "species")
	for _, catID := range []int64{cx.GeneralCategoryID, speciesID} {
		if _, err := cx.TagSvc.GetOrCreateTag("cat", catID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := cx.TagSvc.GetOrCreateTag("catfish", cx.GeneralCategoryID); err != nil {
		t.Fatal(err)
	}

	canonical := do(srv, "GET", "/internal/tags/suggest?canonical_id=ca").Body.String()
	wantIn(t, canonical, `data-tag-name="general:cat"`)
	wantIn(t, canonical, `data-tag-name="species:cat"`)
	wantIn(t, canonical, `data-tag-name="catfish"`)

	wantIn(t, do(srv, "GET", "/internal/tags/suggest?tag=ca").Body.String(), `data-tag-name="cat"`)
}

func TestSuggest_AnAliasRowWritesItsTag(t *testing.T) {
	srv := newTestServer(t)
	cx := srv.active()
	id := insertTestImage(t, srv)
	reimu := mustTag(t, cx.TagSvc, "hakurei_reimu", categoryIDByName(t, srv, "character"))
	mustAddTag(t, cx.TagSvc, id, reimu.ID, false, nil)
	if _, err := cx.TagSvc.CreateAlias("shrine_maiden", cx.GeneralCategoryID, reimu.ID); err != nil {
		t.Fatal(err)
	}

	const pick = `data-tag-name="character:hakurei_reimu"`
	for _, path := range []string{
		"/internal/search/suggest?q=shrine",
		"/internal/search/suggest?q=-shrine",
		"/internal/search/suggest?q=character:shrine",
		"/internal/search/suggest?q=system:character:shrine",

		"/internal/tags/suggest?tag=shrine",
		"/internal/tags/suggest?tag=general:shrine",
		"/internal/tags/suggest?canonical_id=shrine",
	} {
		body := do(srv, "GET", path).Body.String()
		wantIn(t, body, pick)
		wantIn(t, body, "shrine_maiden →")
		if n := strings.Count(body, "data-tag-name="); n != 1 {
			t.Errorf("%s: %d rows, want 1", path, n)
		}
	}
	for _, path := range []string{
		"/internal/search/suggest?q=character:hakurei_reimu+shrine",
		"/internal/search/suggest?q=general:shrine",
		"/internal/search/suggest?q=system:general:shrine",
		"/internal/tags/suggest?name=shrine",
	} {
		wantNotIn(t, do(srv, "GET", path).Body.String(), "hakurei_reimu")
	}
	wantNotIn(t, do(srv, "GET", "/internal/search/suggest?q=hakurei").Body.String(), "→")

	generalTag := mustTag(t, cx.TagSvc, "companion", cx.GeneralCategoryID)
	mustAddTag(t, cx.TagSvc, id, generalTag.ID, false, nil)
	if _, err := cx.TagSvc.CreateAlias("sidekick", cx.GeneralCategoryID, generalTag.ID); err != nil {
		t.Fatal(err)
	}
	body := do(srv, "GET", "/internal/search/suggest?q=general:side").Body.String()
	wantIn(t, body, `data-tag-name="general:companion"`)
}

func TestLabelSuggest_CaseBoundary(t *testing.T) {
	srv := newTestServer(t)
	cx := srv.active()
	sites := []string{"Zoo_lions", "zebra_herd", "Foo_Bar", "fooBaz", "Az_one", "aZ_two", "\u00c9bauches_a", "\u00c9T\u00c9_b"}
	for i, site := range sites {
		p := filepath.Join(cx.GalleryPath, fmt.Sprintf("f%d.png", i))
		mustWriteFile(t, p, tinyPNG(t, 8, 8, color.RGBA{byte(i + 1), 0, 0, 255}), 0o644)
		rec, _ := mustIngest(t, cx.DB, cx.GalleryPath, cx.ThumbnailsPath, p, "")
		mustExec(t, cx.DB.Write, `INSERT INTO image_sources (image_id, site, post_id, url) VALUES (?, ?, '', '')`, rec.ID, site)
	}
	body := func(prefix string) string {
		w := do(srv, "GET", "/internal/source/suggest?prefix="+url.QueryEscape(prefix))
		return w.Body.String()
	}
	for _, tc := range []struct{ prefix, want string }{
		{"zoo", "Zoo_lions"},
		{"ZEBRA", "zebra_herd"},
		{"foo", "Foo_Bar"},
		{"foo", "fooBaz"},
		{"az", "Az_one"},
		{"AZ", "aZ_two"},
		{"Z", "zebra_herd"},
		{"z", "Zoo_lions"},
		{"\u00c9b", "\u00c9bauches_a"},
		{"\u00c9t", "\u00c9T\u00c9_b"},
	} {
		if got := body(tc.prefix); !strings.Contains(got, tc.want) {
			t.Errorf("prefix %q: %q missing from suggestions:\n%s", tc.prefix, tc.want, got)
		}
	}
}

func TestNameSuggestKeepsANonASCIICapital(t *testing.T) {
	srv := newTestServer(t)
	seedImage(t, srv, "\u00c9t\u00e9.png", 8, 8)
	w := do(srv, "GET", "/internal/search/suggest?q="+url.QueryEscape("name:\u00c9t"))
	if !strings.Contains(w.Body.String(), "\u00c9t\u00e9.png") {
		t.Errorf("name:\u00c9t suggests %q, want the stored basename", w.Body.String())
	}
}

func TestSystemSuggestKeepsTheCaseOfFreeTextValues(t *testing.T) {
	srv := newTestServer(t)
	id := insertTestImage(t, srv)
	mustExec(t, srv.db().Write, `INSERT INTO sd_metadata (image_id, prompt, sampler) VALUES (?, 'a cat', 'DPM++ 2M')`, id)

	for _, q := range []string{"sampler:D", "system:sampler:D", `system:sampler:"D`} {
		w := do(srv, "GET", "/internal/search/suggest?q="+url.QueryEscape(q))
		if !strings.Contains(w.Body.String(), "DPM&#43;&#43; 2M") {
			t.Errorf("%s: %d %q, want the sampler listed", q, w.Code, w.Body.String())
		}
	}
}

func TestTagSuggest_LogsAFailedRead(t *testing.T) {
	srv := newTestServer(t)
	var buf bytes.Buffer
	out := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(out) })
	if err := srv.db().Close(); err != nil {
		t.Fatal(err)
	}
	do(srv, "GET", tagSuggestRoute+"?tag=artist:us")
	if !strings.Contains(buf.String(), "tag suggest:") {
		t.Errorf("the failed read left no line: %q", buf.String())
	}
}

func TestSearchSuggestScopesAliasesByCanonicalCategory(t *testing.T) {
	srv := newTestServer(t)
	svc := srv.tagSvc()
	first := insertBareImage(t, srv, "first.png", "png", "first")
	second := insertBareImage(t, srv, "second.png", "png", "second")
	archived := insertBareImage(t, srv, "archived.png", "png", "archived")
	mustExec(t, srv.db().Write, "UPDATE images SET is_inbox = 1 WHERE id IN (?, ?)", first, second)
	mustExec(t, srv.db().Write, "UPDATE images SET is_inbox = 0 WHERE id = ?", archived)

	rowPattern := regexp.MustCompile(`(?s)data-tag-name="([^"]+)"[^>]*>.*?<span class="suggest-count">([0-9]+)</span>`)
	meta := categoryIDByName(t, srv, "meta")
	for _, category := range []string{"copyright", "character", "artist"} {
		t.Run(category, func(t *testing.T) {
			catID := categoryIDByName(t, srv, category)
			popular := mustTag(t, svc, "popular", catID)
			for _, id := range []int64{first, second, archived} {
				mustAddTag(t, svc, id, popular.ID, false, nil)
			}
			inboxOnly := mustTag(t, svc, "inbox_only", catID)
			mustAddTag(t, svc, first, inboxOnly.ID, false, nil)
			archivedOnly := mustTag(t, svc, "archived_only", catID)
			mustAddTag(t, svc, archived, archivedOnly.ID, false, nil)
			if _, err := svc.CreateAlias(category+"_lookup", meta, popular.ID); err != nil {
				t.Fatal(err)
			}

			// More out-of-category aliases than either candidate limit.
			for i := 0; i < 26; i++ {
				name := fmt.Sprintf("%s_noise_%02d", category, i)
				tag := mustTag(t, svc, name, meta)
				for _, id := range []int64{first, second, archived} {
					mustAddTag(t, svc, id, tag.ID, false, nil)
				}
				if _, err := svc.CreateAlias(name, catID, tag.ID); err != nil {
					t.Fatal(err)
				}
			}

			for _, tc := range []struct {
				query      string
				want       []string
				wantCounts []string
			}{
				{category + ":", []string{"popular", "archived_only", "inbox_only"}, []string{"3", "1", "1"}},
				{"inbox:true " + category + ":", []string{"popular", "inbox_only"}, []string{"2", "1"}},
				{category + ":lookup", []string{"popular"}, []string{"3"}},
				{"inbox:true " + category + ":" + category + "_l", []string{"popular"}, []string{"2"}},
			} {
				body := do(srv, "GET", "/internal/search/suggest?q="+url.QueryEscape(tc.query)).Body.String()
				rows := rowPattern.FindAllStringSubmatch(body, -1)
				if len(rows) != len(tc.want) {
					t.Errorf("%q returned %d suggestions, want %d: %s", tc.query, len(rows), len(tc.want), body)
					continue
				}
				for i, row := range rows {
					if want := category + ":" + tc.want[i]; row[1] != want {
						t.Errorf("%q row %d = %q, want %q", tc.query, i, row[1], want)
					}
					if row[2] != tc.wantCounts[i] {
						t.Errorf("%q row %d count = %s, want %s", tc.query, i, row[2], tc.wantCounts[i])
					}
				}
				if len(tc.want) == 1 {
					wantIn(t, body, category+"_lookup →")
				}
			}
		})
	}
}
