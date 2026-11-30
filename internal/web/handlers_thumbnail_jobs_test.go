package web

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/jobs"
	"github.com/monbooru/monbooru/internal/models"
)

func TestThumbnailResolutionSettingsAndCache(t *testing.T) {
	s := newTestServer(t)
	cx := s.active()
	initial := do(s, "GET", "/settings")
	mustCode(t, initial, http.StatusOK)
	wantIn(t, initial.Body.String(), `value="300" selected`)
	assertSize := func(id int64, w, h int) {
		t.Helper()
		if dw, dh, ok := gallery.CachedThumbnailSize(cx.ThumbnailsPath, id); !ok || dw != w || dh != h {
			t.Fatalf("image %d thumbnail = %dx%d, valid %v, want %dx%d", id, dw, dh, ok, w, h)
		}
	}
	ingest := func(name string, w, h int) int64 {
		t.Helper()
		var pngBytes bytes.Buffer
		if err := png.Encode(&pngBytes, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(cx.GalleryPath, name)
		mustWriteFile(t, path, pngBytes.Bytes(), 0o644)
		img, _, err := gallery.Ingest(cx.Handle, path, "")
		if err != nil {
			t.Fatal(err)
		}
		return img.ID
	}

	id := ingest("legacy.png", 800, 600)
	thumb := gallery.ThumbnailPath(cx.ThumbnailsPath, id)
	// Plant an unmarked JPEG at the historical cache location.
	var legacy bytes.Buffer
	if err := jpeg.Encode(&legacy, image.NewGray(image.Rect(0, 0, 300, 225)), nil); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, thumb, legacy.Bytes(), 0o644)
	uri := fmt.Sprintf("/thumbnails/%s/%d.jpg", cx.Name, id)
	get := func(etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, uri, nil)
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	old := get("")
	mustCode(t, old, http.StatusOK)
	etag := old.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	mustCode(t, get(etag), http.StatusNotModified)

	change := func(size, message string) {
		t.Helper()
		w := postForm(t, s, "/settings/thumbnails/resolution", url.Values{"thumbnail_resolution": {size}})
		wantIn(t, w.Body.String(), message)
	}
	change("513", "Choose one")
	change("512", "Saved")
	cfg, err := config.LoadWithDefaults(s.configPath, nil)
	if err != nil || cfg.Gallery.ThumbnailResolution != 512 {
		t.Fatalf("setting failed to persist: %+v, %v", cfg, err)
	}
	assertSize(id, 300, 225)
	if s.jobs.Get() != nil {
		t.Fatal("saving launched a job")
	}
	fresh := ingest("fresh.png", 600, 800)
	assertSize(fresh, 384, 512)
	small := ingest("small.png", 10, 9)
	assertSize(small, 10, 9)
	smallPath := gallery.ThumbnailPath(cx.ThumbnailsPath, small)
	smallBefore, err := os.Stat(smallPath)
	if err != nil {
		t.Fatal(err)
	}

	act := func(action, confirmation string) string {
		t.Helper()
		w := postForm(t, s, "/settings/thumbnails/job", url.Values{
			"gallery": {cx.Name}, "action": {action}, "confirm": {confirmation},
		})
		mustCode(t, w, http.StatusOK)
		return w.Body.String()
	}
	wantIn(t, act("full", ""), "confirm the full")
	if err := s.jobs.Start(models.JobTypeAutotag); err != nil {
		t.Fatal(err)
	}
	wantIn(t, act("progressive", ""), "already running")
	s.jobs.Complete("test auto-tagger finished")
	wantIn(t, act("progressive", ""), "Running")
	drainJob(t, s)
	assertSize(id, 512, 384)
	if info, err := os.Stat(smallPath); err != nil || !info.ModTime().Equal(smallBefore.ModTime()) {
		t.Fatalf("progressive run rewrote already current small file: %v", err)
	}
	reloaded := get(etag)
	mustCode(t, reloaded, http.StatusOK)
	if reloaded.Header().Get("ETag") == etag {
		t.Fatal("replacement did not invalidate old ETag")
	}

	change("128", "Saved")
	wantIn(t, act("full", "128"), "Running")
	drainJob(t, s)
	assertSize(id, 128, 96)
	assertSize(fresh, 96, 128)
	assertSize(small, 10, 9)
	p, err := loadThumbnailCheckpoint(cx)
	if err != nil || p.Processed != 3 || p.Failed != 0 || p.Finished != "Completed" {
		t.Fatalf("completed checkpoint: %+v, %v", p, err)
	}
	if info, err := os.Stat(smallPath); err != nil || info.ModTime().Equal(smallBefore.ModTime()) {
		t.Fatalf("full run did not replace small JPEG: %v", err)
	}
}

func TestThumbnailJobPauseResumeAndCancel(t *testing.T) {
	s := newTestServer(t)
	cx := s.active()
	for i := range 18 {
		seedImage(t, s, fmt.Sprintf("image-%d.png", i), 10+i, 10)
	}
	act := func(s *Server, action string) string {
		t.Helper()
		w := postForm(t, s, "/settings/thumbnails/job", url.Values{
			"gallery": {cx.Name}, "action": {action}, "confirm": {"300"},
		})
		mustCode(t, w, http.StatusOK)
		return w.Body.String()
	}
	wantIn(t, act(s, "full"), "Running")
	wantIn(t, act(s, "pause"), "Stopping")
	drainJob(t, s)
	p, err := loadThumbnailCheckpoint(cx)
	if err != nil || p.Finished != "" {
		t.Fatalf("paused checkpoint: %+v, %v", p, err)
	}
	cfg := s.cfgSnapshot()
	s.Close()
	restarted, err := NewServer(cfg, s.configPath, jobs.NewManager(), Desktop{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restarted.Close)
	wantIn(t, do(restarted, "GET", "/settings/thumbnails/job").Body.String(), "Paused")
	wantIn(t, act(restarted, "resume"), "Running")
	drainJob(t, restarted)
	p, err = loadThumbnailCheckpoint(restarted.active())
	if err != nil || p.Processed != 18 || p.Finished != "Completed" {
		t.Fatalf("resumed checkpoint: %+v, %v", p, err)
	}
	wantIn(t, act(restarted, "full"), "Running")
	wantIn(t, act(restarted, "cancel"), "Stopping")
	drainJob(t, restarted)
	p, err = loadThumbnailCheckpoint(restarted.active())
	if err != nil || p.Finished != "Cancelled" {
		t.Fatalf("cancelled checkpoint: %+v, %v", p, err)
	}
}
