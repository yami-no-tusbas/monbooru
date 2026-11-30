package config

import (
	"fmt"
	"testing"
)

func TestThumbnailResolutionTOML(t *testing.T) {
	if got := Default().Gallery.ThumbnailResolution; got != 300 {
		t.Fatalf("default = %d", got)
	}
	path := writeConfig(t, baseTOML)
	if got := mustLoad(t, path).Gallery.ThumbnailResolution; got != 300 {
		t.Fatalf("legacy TOML = %d", got)
	}
	for _, size := range []int{128, 256, 300, 384, 512, 768, 1024, -1, 0, 511, 1025} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			want := size
			if size < 128 || size == 511 || size > 1024 {
				want = 300
			}
			path := writeConfig(t, baseTOML+fmt.Sprintf("\n[gallery]\nthumbnail_resolution = %d\n", size))
			cfg := mustLoad(t, path)
			if cfg.Gallery.ThumbnailResolution != want {
				t.Fatalf("load = %d, want %d", cfg.Gallery.ThumbnailResolution, want)
			}
			if err := Save(cfg, path); err != nil {
				t.Fatal(err)
			}
			if got := mustLoad(t, path).Gallery.ThumbnailResolution; got != want {
				t.Fatalf("reload = %d, want %d", got, want)
			}
		})
	}
}
