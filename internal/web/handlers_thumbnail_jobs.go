package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/db"
	"github.com/monbooru/monbooru/internal/library"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/shared/fsx"
	"github.com/monbooru/monbooru/internal/shared/logx"
)

const thumbnailBatch = 32
const thumbnailJobDelay = 10 * time.Millisecond

type thumbnailCheckpoint struct {
	Mode        string
	Size        int
	Pass        uint64
	Initialized bool
	HighID      int64
	Cursor      int64
	Total       int
	Processed   int
	Failed      int
	LastError   string
	Problem     string
	Finished    string
}

func thumbnailCheckpointPath(cx *library.Gallery) string {
	return filepath.Join(cx.ThumbnailsPath, ".thumbnail-rebuild.json")
}

func loadThumbnailCheckpoint(cx *library.Gallery) (thumbnailCheckpoint, error) {
	var p thumbnailCheckpoint
	raw, err := os.ReadFile(thumbnailCheckpointPath(cx))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return p, nil
	case err != nil:
		return p, err
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return thumbnailCheckpoint{}, err
	}
	if (p.Mode != "progressive" && p.Mode != "full") || !config.ValidThumbnailResolution(p.Size) {
		return thumbnailCheckpoint{}, fmt.Errorf("invalid thumbnail checkpoint")
	}
	return p, nil
}

func saveThumbnailCheckpoint(cx *library.Gallery, p thumbnailCheckpoint) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	path := thumbnailCheckpointPath(cx)
	staged := path + ".next"
	f, err := os.OpenFile(staged, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	if err := fsx.Replace(staged, path); err != nil {
		return err
	}
	fsx.SyncDir(cx.ThumbnailsPath)
	return nil
}

type thumbnailJobs struct {
	mu     sync.Mutex
	active *thumbnailRun
}

type thumbnailRun struct {
	gallery    string
	cancel     context.CancelFunc
	cancelling bool
	stopping   bool
	checkpoint thumbnailCheckpoint
}

func (run *thumbnailRun) stop(cancel bool) {
	run.stopping = true
	run.cancelling = run.cancelling || cancel
	run.cancel()
}

type thumbnailJobView struct {
	Gallery    string
	Size       int
	Running    bool
	Stopping   bool
	CanResume  bool
	CanDiscard bool
	Status     string
	Remaining  int
	Checkpoint thumbnailCheckpoint
	Error      string
}

func (s *Server) thumbnailJobView(cx *library.Gallery, size int) thumbnailJobView {
	s.thumbnailJobs.mu.Lock()
	defer s.thumbnailJobs.mu.Unlock()
	return s.thumbnailJobViewLocked(cx, size)
}

func (s *Server) thumbnailJobViewLocked(cx *library.Gallery, size int) thumbnailJobView {
	view := thumbnailJobView{Size: size}
	if cx == nil {
		return view
	}
	view.Gallery = cx.Name
	if run := s.thumbnailJobs.active; run != nil && run.gallery == cx.Name {
		view.Running = true
		view.Stopping = run.stopping
		view.Checkpoint = run.checkpoint
		view.Status = "Running"
		if run.stopping {
			view.Status = "Stopping after the current thumbnail"
		}
	} else {
		p, err := loadThumbnailCheckpoint(cx)
		view.Checkpoint = p
		if err != nil {
			view.Error = err.Error()
			view.CanDiscard = true
		} else if p.Mode != "" {
			view.Status = p.Finished
			view.Error = p.Problem
			if p.Finished == "" {
				view.Status = "Paused"
				view.CanResume = p.Size == size
				view.CanDiscard = true
			}
		}
	}
	if view.Checkpoint.Finished != "Completed" {
		view.Remaining = max(view.Checkpoint.Total-view.Checkpoint.Processed, 0)
	}
	return view
}

func (s *Server) thumbnailResolutionPost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	size, err := strconv.Atoi(r.FormValue("thumbnail_resolution"))
	if err != nil || !config.ValidThumbnailResolution(size) {
		writeInlineFlash(w, "err", "Choose one of the listed thumbnail resolutions.")
		return
	}
	s.thumbnailJobs.mu.Lock()
	defer s.thumbnailJobs.mu.Unlock()
	if s.thumbnailJobs.active != nil {
		writeInlineFlash(w, "err", "Pause or cancel the running thumbnail task before changing resolution.")
		return
	}
	if err := s.withConfig(func(cfg *config.Config) error {
		cfg.Gallery.ThumbnailResolution = size
		return nil
	}); err != nil {
		writeInlineFlash(w, "err", err.Error())
		return
	}
	writeInlineFlash(w, "ok", fmt.Sprintf("Saved. Future gallery thumbnails use up to %d px.", size))
}

func (s *Server) thumbnailJobGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s.renderTemplate(w, "partials/thumbnail_job.html", s.thumbnailJobView(s.active(), s.cfgSnapshot().Gallery.ThumbnailResolution))
}

func (s *Server) thumbnailJobPost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	s.thumbnailJobs.mu.Lock()
	defer s.thumbnailJobs.mu.Unlock()
	size := s.cfgSnapshot().Gallery.ThumbnailResolution
	cx := s.active()
	err := s.thumbnailJobAction(cx, size, r.FormValue("action"), r.FormValue("confirm"), r.FormValue("gallery"))
	view := s.thumbnailJobViewLocked(cx, size)
	if err != nil {
		view.Error = err.Error()
	}
	s.renderTemplate(w, "partials/thumbnail_job.html", view)
}

// The caller holds thumbnailJobs.mu and the gallery-set read lock.
func (s *Server) thumbnailJobAction(cx *library.Gallery, size int, action, confirmation, requestedGallery string) error {
	if cx == nil || cx.Name != requestedGallery {
		return fmt.Errorf("the active gallery changed; review the task for the current gallery")
	}
	if run := s.thumbnailJobs.active; run != nil {
		if run.gallery == cx.Name && (action == "pause" || action == "cancel") {
			run.stop(action == "cancel")
			return nil
		}
		return fmt.Errorf("a thumbnail task is already running")
	}
	p, err := loadThumbnailCheckpoint(cx)
	if action == "cancel" {
		if err != nil {
			return os.Remove(thumbnailCheckpointPath(cx))
		}
		if p.Mode == "" || p.Finished != "" {
			return fmt.Errorf("there is no paused thumbnail task")
		}
		p.Finished = "Cancelled"
		return saveThumbnailCheckpoint(cx, p)
	}
	if err != nil {
		return err
	}
	if cx.Degraded {
		return fmt.Errorf("the gallery path is unreadable")
	}
	switch action {
	case "progressive", "full":
		if p.Mode != "" && p.Finished == "" {
			return fmt.Errorf("resume or cancel the paused thumbnail task first")
		}
		p = thumbnailCheckpoint{Mode: action, Size: size}
		if action == "full" {
			if confirmation != strconv.Itoa(size) {
				return fmt.Errorf("confirm the full thumbnail rebuild at the current resolution")
			}
			p.Pass = uint64(time.Now().UnixNano())
		}
	case "resume":
		if p.Mode == "" || p.Finished != "" || p.Size != size {
			return fmt.Errorf("there is no paused task for the current resolution")
		}
	default:
		return fmt.Errorf("unknown thumbnail action")
	}
	p.Problem = ""
	if err := s.jobs.Start(models.JobTypeRebuildThumbs, cx.Name); err != nil {
		return err
	}
	if err := saveThumbnailCheckpoint(cx, p); err != nil {
		s.jobs.Fail(err.Error())
		return err
	}
	ctx, cancel := context.WithCancel(s.jobs.Context())
	run := &thumbnailRun{gallery: cx.Name, cancel: cancel, checkpoint: p}
	s.thumbnailJobs.active = run
	go s.runThumbnailJob(ctx, cx, run, p)
	return nil
}

func (s *Server) runThumbnailJob(ctx context.Context, cx *library.Gallery, run *thumbnailRun, p thumbnailCheckpoint) {
	defer run.cancel()
	err := s.processThumbnailJob(ctx, cx, run, &p)
	s.thumbnailJobs.mu.Lock()
	defer s.thumbnailJobs.mu.Unlock()
	switch {
	case run.cancelling:
		p.Finished = "Cancelled"
	case err == nil:
		p.Finished = "Completed"
	case ctx.Err() == nil:
		p.Problem = err.Error()
	}
	if saveErr := saveThumbnailCheckpoint(cx, p); saveErr != nil {
		s.jobs.Fail(saveErr.Error())
	} else if err != nil && ctx.Err() == nil {
		s.jobs.Fail(err.Error())
	} else {
		status := p.Finished
		if status == "" {
			status = "Paused"
		}
		s.jobs.Complete(fmt.Sprintf("[%s] %s (%d/%d processed, %d failed).", cx.Name, status, p.Processed, p.Total, p.Failed))
	}
	s.thumbnailJobs.active = nil
}

func (s *Server) processThumbnailJob(ctx context.Context, cx *library.Gallery, run *thumbnailRun, p *thumbnailCheckpoint) error {
	if !p.Initialized {
		err := cx.DB.Read.QueryRowContext(ctx, "SELECT count(*), coalesce(max(id), 0) FROM images WHERE is_missing = 0").Scan(&p.Total, &p.HighID)
		if err != nil {
			return err
		}
		p.Initialized = true
		if err := saveThumbnailCheckpoint(cx, *p); err != nil {
			return err
		}
	}
	for ctx.Err() == nil {
		ids, err := db.QueryIDsContext(ctx, cx.DB.Read,
			"SELECT id FROM images WHERE id > ? AND id <= ? AND is_missing = 0 ORDER BY id LIMIT ?",
			p.Cursor, p.HighID, thumbnailBatch)
		if err != nil || len(ids) == 0 {
			return err
		}
		for _, id := range ids {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			generated, err := cx.RefreshCover(ctx, id, p.Size, p.Pass)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				p.Failed++
				message, _, _ := strings.Cut(err.Error(), "\n")
				p.LastError = fmt.Sprintf("Image %d: %s", id, message)
				logx.Warnf("thumbnail task in %q, image %d: %v", cx.Name, id, err)
			}
			p.Cursor = id
			p.Processed++
			s.thumbnailJobs.mu.Lock()
			run.checkpoint = *p
			s.thumbnailJobs.mu.Unlock()
			s.jobs.Update(p.Processed, p.Total, fmt.Sprintf("[%s] Gallery thumbnails (%d failed)", cx.Name, p.Failed))
			if !generated {
				continue
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(thumbnailJobDelay):
			}
		}
		if err := saveThumbnailCheckpoint(cx, *p); err != nil {
			return err
		}
	}
	return ctx.Err()
}
