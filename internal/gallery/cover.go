package gallery

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/shared/fsx"
)

// A single cover renderer bounds concurrent full-size decodes, including
// imports. HTTP reads never acquire this lock.
var coverMu sync.Mutex

func thumbnailLimit(limit *atomic.Int32) int {
	if limit != nil {
		if size := int(limit.Load()); config.ValidThumbnailResolution(size) {
			return size
		}
	}
	return thumbMaxDim
}

func (h Handle) generateThumbnail(path string, id int64, fileType string) error {
	return writeThumbnails(path, h.ThumbnailsPath, id, fileType, false, h.ThumbnailLimit)
}

func (h Handle) RebuildThumbnail(path string, id int64, fileType string) error {
	return writeThumbnails(path, h.ThumbnailsPath, id, fileType, true, h.ThumbnailLimit)
}

type coverStamp struct {
	size int
	pass uint64
}

// A JPEG COM marker after SOI keeps the requested limit with the data it
// describes. Actual dimensions alone cannot distinguish small originals.
const coverMarker = "\xff\xd8\xff\xfe\x00\x11MBTR\x01"

func readCoverStamp(path string) coverStamp {
	f, err := fsx.OpenReplaceable(path)
	if err != nil {
		return coverStamp{}
	}
	defer f.Close()
	var head [21]byte
	n, _ := io.ReadFull(f, head[:])
	if n != len(head) || !bytes.Equal(head[:2], []byte(coverMarker[:2])) {
		return coverStamp{}
	}
	if !bytes.HasPrefix(head[:], []byte(coverMarker)) {
		return coverStamp{size: thumbMaxDim}
	}
	return coverStamp{int(binary.BigEndian.Uint16(head[11:13])), binary.BigEndian.Uint64(head[13:])}
}

// CachedThumbnailSize reports the JPEG dimensions, including for a cache
// containing files from several resolutions.
func CachedThumbnailSize(dir string, id int64) (int, int, bool) {
	f, err := fsx.OpenReplaceable(ThumbnailPath(dir, id))
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	info, err := jpeg.DecodeConfig(f)
	return info.Width, info.Height, err == nil
}

// RefreshCover rechecks the row and the file after acquiring the renderer,
// so a watcher or import that already generated the requested JPEG wins.
func (h Handle) RefreshCover(ctx context.Context, id int64, size int, pass uint64) (bool, error) {
	matches := func() bool {
		old := readCoverStamp(ThumbnailPath(h.ThumbnailsPath, id))
		return old.size == size && (pass == 0 || old.pass == pass)
	}
	if matches() {
		return false, nil
	}
	coverMu.Lock()
	defer coverMu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if matches() {
		return false, nil
	}
	var path, fileType string
	err := h.DB.Read.QueryRowContext(ctx, "SELECT canonical_path, file_type FROM images WHERE id = ? AND is_missing = 0", id).Scan(&path, &fileType)
	if err != nil {
		return false, err
	}
	if !NamedInside(h.GalleryPath, path) {
		return false, fmt.Errorf("image %d is outside the gallery", id)
	}
	offset := ""
	if IsVideoType(fileType) {
		offset = tenPercentOffset(path)
	}
	return true, writeCover(path, h.ThumbnailsPath, id, fileType, offset, coverStamp{size, pass})
}

func writeCover(src, dir string, id int64, fileType, offset string, stamp coverStamp) error {
	work := filepath.Join(dir, ".cover-work")
	// The only contents belong to the serialized renderer. A hard stop can
	// leave one workspace per cache, recovered on its next generation.
	if err := os.RemoveAll(work); err != nil {
		return err
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(work)
	rendered := filepath.Join(work, "rendered.jpg")
	if err := renderCover(src, rendered, fileType, offset, stamp.size); err != nil {
		return err
	}
	publish := filepath.Join(work, "publish.jpg")
	if err := stampCover(rendered, publish, stamp); err != nil {
		return err
	}
	return fsx.Replace(publish, ThumbnailPath(dir, id))
}

func renderCover(src, dst, fileType, offset string, size int) error {
	switch {
	case IsVideoType(fileType):
		return generateVideoThumb(src, dst, offset, size)
	case IsFFmpegStill(fileType):
		return renderStill(src, dst, size)
	case fileType == "cbz":
		archive, err := OpenManga(src)
		if err != nil {
			return err
		}
		defer archive.Close()
		return writeMangaPageThumb(archive, 0, dst, size)
	default:
		return writeImageThumb(src, dst, fileType, size)
	}
}

func stampCover(src, dst string, stamp coverStamp) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	var soi [2]byte
	if _, err := io.ReadFull(in, soi[:]); err != nil {
		return err
	}
	if !bytes.Equal(soi[:], []byte(coverMarker[:2])) {
		return fmt.Errorf("thumbnail encoder returned a non-JPEG file")
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	header := binary.BigEndian.AppendUint16([]byte(coverMarker), uint16(stamp.size))
	header = binary.BigEndian.AppendUint64(header, stamp.pass)
	if _, err = out.Write(header); err == nil {
		_, err = io.Copy(out, in)
	}
	closeErr := out.Close()
	if err != nil {
		return err
	}
	return closeErr
}
