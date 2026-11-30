package gallery

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
)

// BenchmarkThumbnailCorpus renders one full pass over an isolated sample.
// Set MONBOORU_FEAT_BENCH_SOURCE and MONBOORU_FEAT_BENCH_SIZE and use -benchtime=1x.
func BenchmarkThumbnailCorpus(b *testing.B) {
	source := os.Getenv("MONBOORU_FEAT_BENCH_SOURCE")
	if source == "" {
		b.Skip("no isolated thumbnail corpus supplied")
	}
	size, err := strconv.Atoi(os.Getenv("MONBOORU_FEAT_BENCH_SIZE"))
	if err != nil || !config.ValidThumbnailResolution(size) {
		b.Fatal("set MONBOORU_FEAT_BENCH_SIZE to a supported resolution")
	}
	type item struct{ path, kind string }
	var items []item
	entries, err := os.ReadDir(source)
	if err != nil {
		b.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(source, entry.Name())
		kind, err := MagicFileType(path)
		if err != nil {
			b.Fatal(err)
		}
		items = append(items, item{path: path, kind: kind})
	}
	if len(items) == 0 {
		b.Fatal("isolated corpus is empty")
	}
	dst := b.TempDir()
	b.ResetTimer()
	for range b.N {
		for i, item := range items {
			offset := ""
			if IsVideoType(item.kind) {
				offset = tenPercentOffset(item.path)
			}
			if err := writeCover(item.path, dst, int64(i+1), item.kind, offset, coverStamp{size: size}); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.StopTimer()
	var bytes int64
	for i := range items {
		info, err := os.Stat(ThumbnailPath(dst, int64(i+1)))
		if err != nil {
			b.Fatal(err)
		}
		bytes += info.Size()
	}
	b.ReportMetric(float64(len(items)), "covers/pass")
	b.ReportMetric(float64(bytes), "cache-bytes/pass")
	b.ReportMetric(float64(bytes)/float64(len(items)), "bytes/cover")
	b.ReportMetric(float64(b.N*len(items))/b.Elapsed().Seconds(), "covers/s")
}
