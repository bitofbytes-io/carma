package server

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/bitofbytes-io/carma/internal/middleware"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/bitofbytes-io/carma/internal/ui"
)

func (s *Server) base(request *http.Request, title string) (ui.PageData, error) {
	vehicles, err := s.store.ListVehicleNames(request.Context())
	return s.pageData(request, title, vehicles), err
}

func (s *Server) pageData(request *http.Request, title string, vehicles []model.Vehicle) ui.PageData {
	return ui.PageData{
		Title:          title,
		View:           request.URL.Query().Get("view"),
		MaxUploadBytes: s.cfg.MaxUploadBytes,
		Authenticated:  true,
		User:           middleware.User(request),
		NavVehicles:    vehicles,
		VINDecode:      s.vinDecoder != nil,
	}
}

func (s *Server) render(response http.ResponseWriter, status int, name string, data ui.PageData) {
	s.renderHTML(response, status, name, "base", data)
}

func (s *Server) renderNamed(response http.ResponseWriter, page, name string, data any) {
	s.renderHTML(response, http.StatusOK, page, name, data)
}

func (s *Server) renderHTML(response http.ResponseWriter, status int, page, name string, data any) {
	var body bytes.Buffer
	if err := s.ui.RenderNamed(&body, page, name, data); err != nil {
		s.fail(response, err)
		return
	}
	response.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Authenticated pages and their HTMX fragments share URLs.
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(status)
	if _, err := body.WriteTo(response); err != nil {
		slog.Error("write page", "page", page, "error", err)
	}
}

func (s *Server) fail(response http.ResponseWriter, err error) {
	slog.Error("request failed", "error", err)
	http.Error(response, "Something went wrong", http.StatusInternalServerError)
}

func isHTMX(request *http.Request) bool {
	// HTMX restores a history cache miss by replacing the entire body.
	return strings.EqualFold(request.Header.Get("HX-Request"), "true") &&
		!strings.EqualFold(request.Header.Get("HX-History-Restore-Request"), "true")
}

// redirectAfterPost answers a completed POST with a 303 redirect, or with an
// HX-Redirect for htmx-issued requests so the browser navigates to target.
func redirectAfterPost(response http.ResponseWriter, request *http.Request, target string) {
	if isHTMX(request) {
		response.Header().Set("HX-Redirect", target)
		response.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(response, request, target, http.StatusSeeOther) //nolint:gosec // G710: callers pass server-built or safeRedirectTarget-validated local paths
}

func (s *Server) parseMultipart(response http.ResponseWriter, request *http.Request, memory int64) error {
	limit := s.cfg.MaxMultipartBytes
	if limit <= 0 {
		limit = 128 << 20
	}
	request.Body = http.MaxBytesReader(response, request.Body, limit)
	return request.ParseMultipartForm(memory) //nolint:gosec // G120: the body is capped by http.MaxBytesReader above
}

func (s *Server) multipartError(response http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) || strings.Contains(strings.ToLower(err.Error()), "request body too large") {
		http.Error(response, "Multipart request exceeds the configured total limit", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(response, "Invalid multipart form", http.StatusBadRequest)
}

func (s *Server) notFound(response http.ResponseWriter, err error) {
	if errors.Is(err, repository.ErrNotFound) {
		http.Error(response, "Not found", 404)
	} else {
		s.fail(response, err)
	}
}

// today returns the current calendar date in the configured time zone.
func (s *Server) today() time.Time {
	_, today := s.nowAndToday()
	return today
}

// nowAndToday gives writes and their as-of queries the same calendar boundary.
func (s *Server) nowAndToday() (time.Time, time.Time) {
	now := s.now()
	return now, reminder.Today(now, s.cfg.Location)
}
