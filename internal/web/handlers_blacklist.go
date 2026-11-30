package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/shared/contract"
)

func (s *Server) monloaderBlacklist(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.pairedWith(monloader.App) {
		http.Error(w, "Pair MonLoader in Settings → Plugins to use its blacklist.", http.StatusConflict)
		return
	}
	if s.ml.Paused() {
		http.Error(w, "MonLoader is paused. Resume it in Settings → Plugins.", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	if r.Method == http.MethodGet {
		options, err := s.ml.BlacklistOptions(ctx, r.URL.Query().Get("tag"))
		if err != nil {
			blacklistPeerError(w, err)
			return
		}
		contract.WriteJSON(w, http.StatusOK, options)
		return
	}

	var req contract.BlacklistAddRequest
	if !contract.DecodeJSON(w, r, &req, 16<<10) {
		return
	}
	result, err := s.ml.AddBlacklistTag(ctx, req)
	if err != nil {
		blacklistPeerError(w, err)
		return
	}
	contract.WriteJSON(w, http.StatusOK, result)
}

func blacklistPeerError(w http.ResponseWriter, err error) {
	var status monloader.BlacklistStatusError
	switch {
	case errors.Is(err, monloader.ErrBlacklistUnsupported):
		http.Error(w, err.Error()+".", http.StatusNotImplemented)
	case errors.As(err, &status):
		switch int(status) {
		case http.StatusUnauthorized, http.StatusForbidden:
			http.Error(w, "MonLoader denied this operation. Check the paired token's permissions.", http.StatusForbidden)
		case http.StatusBadRequest:
			http.Error(w, "MonLoader rejected the tag or selected sites.", http.StatusBadRequest)
		case http.StatusConflict:
			http.Error(w, "MonLoader is not ready. Check Settings → Plugins.", http.StatusConflict)
		default:
			http.Error(w, "MonLoader could not complete the blacklist operation.", http.StatusBadGateway)
		}
	default:
		http.Error(w, "MonLoader is unavailable.", http.StatusBadGateway)
	}
}
