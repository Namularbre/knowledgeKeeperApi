// Package http contains the HTTP adapters for document operations.
package http

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"mime"
	"net/http"
	"strconv"
	"time"

	authhttp "github.com/Namularbre/knowledgeKeeperApi/internal/auth/infra/http"
	"github.com/Namularbre/knowledgeKeeperApi/internal/documents/app"
	"github.com/Namularbre/knowledgeKeeperApi/internal/documents/domain"
)

const multipartOverheadLimit int64 = 1 << 20

type Handlers struct {
	Upload   UploadHandler
	List     ListHandler
	Download DownloadHandler
	Delete   DeleteHandler
}

type UploadHandler struct {
	UC      app.AddDocument
	MaxSize int64
}

type ListHandler struct {
	UC app.ListDocuments
}

type DownloadHandler struct {
	UC app.DownloadDocument
}

type DeleteHandler struct {
	UC app.DeleteDocument
}

type DocumentResponse struct {
	ID          int64     `json:"id" example:"1"`
	Name        string    `json:"name" example:"Lecture notes"`
	Description string    `json:"description" example:"Week one notes"`
	OwnerID     int64     `json:"owner_id" example:"42"`
	Filename    string    `json:"filename" example:"notes.txt"`
	ContentType string    `json:"content_type" example:"text/plain; charset=utf-8"`
	CreatedAt   time.Time `json:"created_at" example:"2026-01-02T15:04:05Z"`
}

type DocumentsResponse struct {
	Documents []DocumentResponse `json:"documents"`
}

type ErrorResponse struct {
	Error string `json:"error" example:"invalid_request"`
}

// Upload godoc
// @Summary      Upload a document
// @Description  Uploads a PDF, DOCX, or UTF-8 plain-text file owned by the authenticated user.
// @Tags         documents
// @Accept       multipart/form-data
// @Produce      json
// @Security     BearerAuth
// @Param        file         formData  file    true   "Document file"
// @Param        name         formData  string  true   "Document name (up to 200 characters)"
// @Param        description  formData  string  false  "Document description"
// @Success      201  {object}  DocumentResponse
// @Failure      400  {object}  ErrorResponse
// @Failure      401  {object}  ErrorResponse
// @Failure      413  {object}  ErrorResponse
// @Failure      502  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
// @Router       /documents [post]
func (h UploadHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	ownerID, ok := authenticatedUserID(w, r)
	if !ok {
		return
	}
	if h.MaxSize < 1 {
		writeError(w, http.StatusInternalServerError, "internal_error")
		return
	}

	maxRequestSize := h.MaxSize
	if maxRequestSize > math.MaxInt64-multipartOverheadLimit {
		maxRequestSize = math.MaxInt64
	} else {
		maxRequestSize += multipartOverheadLimit
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestSize)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "upload_too_large")
		} else {
			writeError(w, http.StatusBadRequest, "invalid_multipart_form")
		}
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "file_required")
		return
	}
	defer file.Close()
	if header.Size > h.MaxSize {
		writeError(w, http.StatusRequestEntityTooLarge, "upload_too_large")
		return
	}

	document, err := h.UC.Execute(r.Context(), app.AddDocumentInput{
		Name:        r.FormValue("name"),
		Description: r.FormValue("description"),
		Filename:    header.Filename,
		OwnerID:     ownerID,
		Size:        header.Size,
		File:        file,
	})
	if err != nil {
		writeUseCaseError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toDocumentResponse(document))
}

// List godoc
// @Summary      List owned documents
// @Description  Returns metadata for documents owned by the authenticated user.
// @Tags         documents
// @Produce      json
// @Security     BearerAuth
// @Success      200  {object}  DocumentsResponse
// @Failure      401  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
// @Router       /documents [get]
func (h ListHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	ownerID, ok := authenticatedUserID(w, r)
	if !ok {
		return
	}
	documents, err := h.UC.Execute(r.Context(), ownerID)
	if err != nil {
		writeUseCaseError(w, err)
		return
	}

	response := DocumentsResponse{Documents: make([]DocumentResponse, 0, len(documents))}
	for _, document := range documents {
		response.Documents = append(response.Documents, toDocumentResponse(document))
	}
	writeJSON(w, http.StatusOK, response)
}

// Download godoc
// @Summary      Download an owned document
// @Description  Streams the file to its owner. Documents owned by another user are reported as not found.
// @Tags         documents
// @Produce      application/octet-stream
// @Security     BearerAuth
// @Param        id  path      int64  true  "Document ID"
// @Success      200  {file}    file
// @Failure      401  {object}  ErrorResponse
// @Failure      404  {object}  ErrorResponse
// @Failure      502  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
// @Router       /documents/{id}/download [get]
func (h DownloadHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	ownerID, ok := authenticatedUserID(w, r)
	if !ok {
		return
	}
	id, ok := documentIDFromPath(w, r)
	if !ok {
		return
	}
	document, body, err := h.UC.Execute(r.Context(), id, ownerID)
	if err != nil {
		writeUseCaseError(w, err)
		return
	}
	defer body.Close()

	w.Header().Set("Content-Type", document.ContentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": document.Filename}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err := io.Copy(w, body); err != nil {
		log.Printf("document download stream failed (id=%d): %v", document.ID, err)
	}
}

// Delete godoc
// @Summary      Delete an owned document
// @Description  Deletes the document object and its metadata. Documents owned by another user are reported as not found.
// @Tags         documents
// @Produce      json
// @Security     BearerAuth
// @Param        id  path  int64  true  "Document ID"
// @Success      204  "Document deleted"
// @Failure      401  {object}  ErrorResponse
// @Failure      404  {object}  ErrorResponse
// @Failure      502  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
// @Router       /documents/{id} [delete]
func (h DeleteHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	ownerID, ok := authenticatedUserID(w, r)
	if !ok {
		return
	}
	id, ok := documentIDFromPath(w, r)
	if !ok {
		return
	}
	if err := h.UC.Execute(r.Context(), id, ownerID); err != nil {
		writeUseCaseError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func authenticatedUserID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	ownerID, ok := authhttp.UserIDFrom(r.Context())
	if !ok || ownerID < 1 {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return 0, false
	}
	return ownerID, true
}

func documentIDFromPath(w http.ResponseWriter, r *http.Request) (domain.DocumentID, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeError(w, http.StatusNotFound, "document_not_found")
		return 0, false
	}
	return domain.DocumentID(id), true
}

func toDocumentResponse(document domain.Document) DocumentResponse {
	return DocumentResponse{
		ID:          int64(document.ID),
		Name:        document.Name.String(),
		Description: document.Description,
		OwnerID:     document.OwnerID,
		Filename:    document.Filename,
		ContentType: document.ContentType,
		CreatedAt:   document.CreatedAt,
	}
}

func writeUseCaseError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrDocumentNotFound):
		writeError(w, http.StatusNotFound, "document_not_found")
	case errors.Is(err, app.ErrDocumentTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "upload_too_large")
	case errors.Is(err, app.ErrUnsupportedDocument):
		writeError(w, http.StatusBadRequest, "unsupported_or_malformed_file")
	case errors.Is(err, app.ErrInvalidDocumentMetadata):
		writeError(w, http.StatusBadRequest, "invalid_metadata")
	case errors.Is(err, app.ErrStorageFailure):
		writeError(w, http.StatusBadGateway, "storage_failure")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error")
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("write document response: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, ErrorResponse{Error: code})
}
