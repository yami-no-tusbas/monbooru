package gallery

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConfigurableCoverDimensions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		w, h   int
		tw, th int
	}{
		{"portrait", 600, 1200, 256, 512},
		{"landscape", 1200, 600, 512, 256},
		{"square", 1200, 1200, 512, 512},
		{"small", 23, 14, 23, 14},
		{"extreme", 4000, 1, 512, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := createTestJPEG(t, dir, "input.jpg", tc.w, tc.h)
			dst := filepath.Join(dir, "thumbs")
			var limit atomic.Int32
			limit.Store(512)
			h := Handle{ThumbnailsPath: dst, ThumbnailLimit: &limit}
			if err := h.generateThumbnail(src, 1, "jpeg"); err != nil {
				t.Fatal(err)
			}
			if w, h := imageSize(t, ThumbnailPath(dst, 1), "jpeg"); w != tc.tw || h != tc.th {
				t.Fatalf("got %dx%d want %dx%d", w, h, tc.tw, tc.th)
			}
			if got := readCoverStamp(ThumbnailPath(dst, 1)); got.size != 512 {
				t.Fatalf("stamp = %+v", got)
			}
		})
	}
}

func TestConfigurableCoverFormats(t *testing.T) {
	for _, kind := range []string{"png", "gif", "webp", "avif", "jxl", "mp4", "webm", "cbz"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			t.Cleanup(func() { WaitPageThumbs(10 * time.Second) })
			path := filepath.Join(dir, "large."+kind)
			switch kind {
			case "png":
				createTestPNGFileSize(t, dir, filepath.Base(path), 640, 320)
			case "gif":
				createTestGIF(t, dir, filepath.Base(path), 640, 320)
			case "cbz":
				writeTestZip(t, dir, filepath.Base(path), map[string][]byte{
					"01.png": mustReadFile(t, createTestPNGFileSize(t, dir, "page.png", 640, 320)),
				})
			case "avif", "jxl":
				generateStill(t, path, 640, 320)
			default:
				if !FFmpegAvailable() {
					t.Skip("ffmpeg not available")
				}
				codec := map[string]string{"webp": "libwebp", "mp4": "libx264", "webm": "libvpx-vp9"}[kind]
				cmd := fixtureFFmpeg("-y", "-loglevel", "error", "-f", "lavfi",
					"-i", "testsrc2=size=640x320:rate=10:duration=0.2", "-frames:v", "1", "-c:v", codec, path)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Skipf("fixture encoder: %v: %s", err, out)
				}
			}
			var limit atomic.Int32
			h := Handle{ThumbnailsPath: filepath.Join(dir, "thumbs"), ThumbnailLimit: &limit}
			for i, size := range []int{512, 128} {
				limit.Store(int32(size))
				id := int64(i + 1)
				if err := h.generateThumbnail(path, id, kind); err != nil {
					t.Fatalf("%d px: %v", size, err)
				}
				w, height := imageSize(t, ThumbnailPath(h.ThumbnailsPath, id), "jpeg")
				if w != size || height != size/2 {
					t.Errorf("%d px: got %dx%d", size, w, height)
				}
			}
		})
	}
}

func TestConfigurableCoverConcurrentAndFailure(t *testing.T) {
	database, env, root := setupSyncTest(t)
	src := createTestJPEG(t, root, "small.jpg", 32, 33)
	h := boundHandle(database, env.boundary(), env.thumbnailsPath)
	img, _, err := Ingest(h, src, "")
	if err != nil {
		t.Fatal(err)
	}
	path := ThumbnailPath(h.ThumbnailsPath, img.ID)
	var wg sync.WaitGroup
	var rendered atomic.Int32
	for range 8 {
		wg.Go(func() {
			if generated, err := h.RefreshCover(context.Background(), img.ID, 512, 55); err != nil {
				t.Error(err)
			} else if generated {
				rendered.Add(1)
			}
		})
	}
	wg.Wait()
	if n := rendered.Load(); n != 1 {
		t.Fatalf("rendered %d times, want 1", n)
	}
	if got := readCoverStamp(path); got != (coverStamp{512, 55}) {
		t.Fatalf("stamp = %+v", got)
	}
	read := func(p string) []byte {
		t.Helper()
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	orig := read(src)
	good := read(path)
	// An already handled small source must be skipped in either mode.
	if err := os.Rename(src, src+".away"); err != nil {
		t.Fatal(err)
	}
	for _, pass := range []uint64{0, 55} {
		if _, err := h.RefreshCover(context.Background(), img.ID, 512, pass); err != nil {
			t.Fatalf("unnecessary regeneration: %v", err)
		}
	}
	if _, err := h.RefreshCover(context.Background(), img.ID, 256, 56); err == nil {
		t.Fatal("missing source should fail")
	}
	if !bytes.Equal(read(path), good) || !bytes.Equal(read(src+".away"), orig) {
		t.Fatal("failed regeneration changed existing data")
	}
	if entries, err := os.ReadDir(h.ThumbnailsPath); err != nil || len(entries) != 1 {
		t.Fatalf("left temporary work: %v, %v", entries, err)
	}
}

func TestConfigurableCoverFailedReplacement(t *testing.T) {
	dir := t.TempDir()
	src := createTestJPEG(t, dir, "small.jpg", 8, 8)
	dst := ThumbnailPath(dir, 1)
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(dst, "keep")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := Handle{ThumbnailsPath: dir}
	if err := h.generateThumbnail(src, 1, "jpeg"); err == nil {
		t.Fatal("expected replacement error")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".cover-work")); !os.IsNotExist(err) {
		t.Fatalf("workspace was not removed: %v", err)
	}
}
