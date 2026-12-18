package server

import (
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bitofbytes-io/carma/internal/assets"
	"github.com/bitofbytes-io/carma/internal/metrics"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *Server) addAttachments(response http.ResponseWriter, request *http.Request) {
	record, err := s.recordByID(request)
	if err != nil {
		s.notFound(response, err)
		return
	}
	if err = s.parseMultipart(response, request, 16<<20); err != nil {
		s.multipartError(response, err)
		return
	}
	attachments, err := s.saveUploads(request, record.ID)
	if err != nil {
		if msg := s.rejectReceipts(response, request, attachments, err); msg != "" {
			http.Error(response, msg, 400)
		}
		return
	}
	if len(attachments) == 0 {
		http.Error(response, "Choose at least one receipt", 400)
		return
	}
	if err = s.store.AddAttachments(request.Context(), record.ID, attachments); err != nil {
		s.countReceipts(metrics.ResultFailure, attachments)
		deferUploadCleanup(record.ID, attachments, err)
		s.fail(response, err)
		return
	}
	s.countReceipts(metrics.ResultSuccess, attachments)
	http.Redirect(response, request, "/records/"+record.ID.String(), http.StatusSeeOther)
}

func (s *Server) saveUploads(request *http.Request, recordID uuid.UUID) ([]model.Attachment, error) {
	if request.MultipartForm == nil {
		return nil, nil
	}
	var attachments []model.Attachment
	for _, header := range request.MultipartForm.File["receipts"] {
		file, err := header.Open()
		if err != nil {
			s.metrics.Upload(uploadReceipt, metrics.ResultFailure)
			return attachments, err
		}
		object, err := s.assets.Save(request.Context(), file, s.cfg.MaxUploadBytes)
		_ = file.Close()
		if err != nil {
			s.metrics.Upload(uploadReceipt, uploadResult(err))
			return attachments, fmt.Errorf("%s: %w", safeFilename(header.Filename), err)
		}
		attachments = append(attachments, model.Attachment{
			ID:               uuid.New(),
			RecordID:         recordID,
			OriginalFilename: safeFilename(header.Filename),
			ContentType:      object.ContentType,
			ByteSize:         object.Size,
			StorageKey:       object.Key,
			CreatedAt:        s.now(),
		})
	}
	return attachments, nil
}

const (
	uploadReceipt      = "receipt"
	uploadVehiclePhoto = "vehicle_photo"
)

// Reject a partially staged batch before any database write. Only expose
// messages for known validation errors to the client.
func (s *Server) rejectReceipts(w http.ResponseWriter, r *http.Request, attachments []model.Attachment, err error) string {
	s.countReceipts(metrics.ResultRejected, attachments)
	for _, a := range attachments {
		s.deleteAsset(r, a.StorageKey)
	}
	switch {
	case errors.Is(err, assets.ErrUnsupported):
		return "Unsupported receipt format. Choose a PDF, JPEG, PNG, WebP or HEIC file."
	case errors.Is(err, assets.ErrTooLarge):
		return "A receipt exceeds the upload limit."
	default:
		s.fail(w, err)
		return ""
	}
}

// uploadResult classifies an assets.Save outcome for the uploads metric.
func uploadResult(err error) string {
	switch {
	case err == nil:
		return metrics.ResultSuccess
	case errors.Is(err, assets.ErrTooLarge), errors.Is(err, assets.ErrUnsupported):
		return metrics.ResultRejected
	default:
		return metrics.ResultFailure
	}
}

func (s *Server) attachment(response http.ResponseWriter, request *http.Request) {
	id, err := uuid.Parse(chi.URLParam(request, "attachmentID"))
	if err != nil {
		http.NotFound(response, request)
		return
	}
	attachment, err := s.store.GetAttachment(request.Context(), id)
	if err != nil {
		s.notFound(response, err)
		return
	}
	s.serveObject(response, request, attachment.StorageKey, attachment.OriginalFilename, attachment.ContentType)
}

func (s *Server) deleteAttachment(response http.ResponseWriter, request *http.Request) {
	id, err := uuid.Parse(chi.URLParam(request, "attachmentID"))
	if err != nil {
		http.NotFound(response, request)
		return
	}
	recordID, key, err := s.store.DeleteAttachment(request.Context(), id)
	if err != nil {
		s.notFound(response, err)
		return
	}
	s.deleteAsset(request, key)
	redirectAfterPost(response, request, "/records/"+recordID.String())
}

func (s *Server) serveObject(response http.ResponseWriter, request *http.Request, key, name, contentType string) {
	file, err := s.assets.Open(request.Context(), key)
	if errors.Is(err, os.ErrNotExist) {
		http.NotFound(response, request)
		return
	}
	if err != nil {
		s.fail(response, err)
		return
	}
	defer func() { _ = file.Close() }()
	response.Header().Set("Content-Type", contentType)
	response.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": safeFilename(name)}))
	http.ServeContent(response, request, name, time.Time{}, file)
}

func (s *Server) deleteAsset(request *http.Request, key string) {
	if err := s.assets.Delete(request.Context(), key); err != nil {
		slog.Warn("asset cleanup deferred", "key", key, "error", err)
	}
}

// deferUploadCleanup keeps receipts saved for a failed write. The write may
// have committed even when its result was not received, so orphan cleanup
// checks references before pruning retained uploads.
func deferUploadCleanup(recordID uuid.UUID, attachments []model.Attachment, err error) {
	for _, a := range attachments {
		slog.Warn("receipt cleanup deferred", "record_id", recordID, "storage_key", a.StorageKey, "error", err)
	}
}

func safeFilename(value string) string {
	value = filepath.Base(strings.ReplaceAll(value, "\\", "/"))
	value = strings.Map(func(character rune) rune {
		if character < 32 || character == 127 {
			return -1
		}
		return character
	}, value)
	if strings.TrimSpace(value) == "" {
		return "receipt"
	}
	return value
}

func contentTypeForKey(key string) string {
	switch strings.ToLower(filepath.Ext(key)) {
	case ".jpg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".heic":
		return "image/heic"
	default:
		return "application/octet-stream"
	}
}

func (s *Server) countReceipts(result string, attachments []model.Attachment) {
	for range attachments {
		s.metrics.Upload(uploadReceipt, result)
	}
}
