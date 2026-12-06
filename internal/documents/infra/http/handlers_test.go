package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	authdomain "github.com/Namularbre/knowledgeKeeperApi/internal/auth/domain"
	authhttp "github.com/Namularbre/knowledgeKeeperApi/internal/auth/infra/http"
	"github.com/Namularbre/knowledgeKeeperApi/internal/documents/app"
	"github.com/Namularbre/knowledgeKeeperApi/internal/documents/domain"
)

type memoryRepository struct {
	documents map[domain.DocumentID]domain.Document
}

func newMemoryRepository() *memoryRepository {
	return &memoryRepository{documents: make(map[domain.DocumentID]domain.Document)}
}

func (r *memoryRepository) Create(_ context.Context, document *domain.Document) error {
	document.ID = domain.DocumentID(len(r.documents) + 1)
	document.CreatedAt = time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	r.documents[document.ID] = *document
	return nil
}

func (r *memoryRepository) FindByOwnerID(_ context.Context, id domain.DocumentID, ownerID int64) (domain.Document, error) {
	document, ok := r.documents[id]
	if !ok || document.OwnerID != ownerID {
		return domain.Document{}, domain.ErrDocumentNotFound
	}
	return document, nil
}

func (r *memoryRepository) FindAllByOwnerID(_ context.Context, ownerID int64) ([]domain.Document, error) {
	documents := make([]domain.Document, 0)
	for _, document := range r.documents {
		if document.OwnerID == ownerID {
			documents = append(documents, document)
		}
	}
	return documents, nil
}

func (r *memoryRepository) DeleteByOwnerID(_ context.Context, id domain.DocumentID, ownerID int64) error {
	if _, err := r.FindByOwnerID(context.Background(), id, ownerID); err != nil {
		return err
	}
	delete(r.documents, id)
	return nil
}

type memoryStorage struct {
	objects map[string][]byte
}

func newMemoryStorage() *memoryStorage {
	return &memoryStorage{objects: make(map[string][]byte)}
}

func (s *memoryStorage) Put(_ context.Context, key, _ string, _ int64, body io.Reader) error {
	content, err := io.ReadAll(body)
	if err == nil {
		s.objects[key] = content
	}
	return err
}

func (s *memoryStorage) Get(_ context.Context, key string) (io.ReadCloser, error) {
	content, ok := s.objects[key]
	if !ok {
		return nil, errors.New("object not found")
	}
	return io.NopCloser(bytes.NewReader(content)), nil
}

func (s *memoryStorage) Delete(_ context.Context, key string) error {
	delete(s.objects, key)
	return nil
}

type tokenIssuer struct{}

func (tokenIssuer) IssueAccessToken(int64, time.Time) (string, time.Time, error) {
	return "", time.Time{}, nil
}

func (tokenIssuer) ParseAccessToken(token string) (int64, error) {
	return strconv.ParseInt(token, 10, 64)
}

func (tokenIssuer) GenerateRefreshToken() (string, string, error) { return "", "", nil }
func (tokenIssuer) HashRefreshToken(string) string                { return "" }

var _ authdomain.TokenIssuer = tokenIssuer{}

func newTestMux() (*http.ServeMux, *memoryRepository, *memoryStorage) {
	repository := newMemoryRepository()
	storage := newMemoryStorage()
	handlers := Handlers{
		Upload: UploadHandler{
			UC:      app.AddDocument{Repository: repository, Storage: storage, MaxSize: 1024},
			MaxSize: 1024,
		},
		List:     ListHandler{UC: app.ListDocuments{Repository: repository}},
		Download: DownloadHandler{UC: app.DownloadDocument{Repository: repository, Storage: storage}},
		Delete:   DeleteHandler{UC: app.DeleteDocument{Repository: repository, Storage: storage}},
	}
	mux := http.NewServeMux()
	mux.Handle("POST /documents", authhttp.RequireBearer(tokenIssuer{}, handlers.Upload))
	mux.Handle("GET /documents", authhttp.RequireBearer(tokenIssuer{}, handlers.List))
	mux.Handle("GET /documents/{id}/download", authhttp.RequireBearer(tokenIssuer{}, handlers.Download))
	mux.Handle("DELETE /documents/{id}", authhttp.RequireBearer(tokenIssuer{}, handlers.Delete))
	return mux, repository, storage
}

func TestDocumentRoutesEnforceOwnerScope(t *testing.T) {
	mux, repository, storage := newTestMux()
	upload := newUploadRequest(t, "1", "Notes", "Example", "notes.txt", "hello")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, upload)
	if response.Code != http.StatusCreated {
		t.Fatalf("upload status = %d, body = %s", response.Code, response.Body.String())
	}
	var uploaded DocumentResponse
	if err := json.Unmarshal(response.Body.Bytes(), &uploaded); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(response.Body.String(), "storage_key") || strings.Contains(response.Body.String(), "object_key") {
		t.Fatal("storage key must not be included in the upload response")
	}
	otherName, _ := domain.NewDocumentName("Other user's document")
	repository.documents[99] = domain.Document{ID: 99, Name: otherName, OwnerID: 2}

	list := authenticatedRequest(http.MethodGet, "/documents", "1", nil)
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, list)
	if response.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", response.Code, response.Body.String())
	}
	var listed DocumentsResponse
	if err := json.Unmarshal(response.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Documents) != 1 || listed.Documents[0].ID != uploaded.ID {
		t.Fatalf("unexpected list response: %+v", listed)
	}

	for _, test := range []struct {
		method string
		path   string
	}{
		{method: http.MethodGet, path: "/documents/1/download"},
		{method: http.MethodDelete, path: "/documents/1"},
	} {
		t.Run(test.method+" other owner", func(t *testing.T) {
			request := authenticatedRequest(test.method, test.path, "2", nil)
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			if response.Code != http.StatusNotFound {
				t.Fatalf("status = %d, body = %s; want 404", response.Code, response.Body.String())
			}
		})
	}
	if len(repository.documents) != 2 || len(storage.objects) != 1 {
		t.Fatal("non-owner requests must not change document metadata or storage")
	}

	download := authenticatedRequest(http.MethodGet, "/documents/1/download", "1", nil)
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, download)
	if response.Code != http.StatusOK || response.Body.String() != "hello" {
		t.Fatalf("download status = %d, body = %q", response.Code, response.Body.String())
	}
	if response.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("download should set X-Content-Type-Options")
	}

	deleteRequest := authenticatedRequest(http.MethodDelete, "/documents/1", "1", nil)
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, deleteRequest)
	if response.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, body = %s", response.Code, response.Body.String())
	}
	if _, exists := repository.documents[domain.DocumentID(uploaded.ID)]; exists || len(storage.objects) != 0 {
		t.Fatal("owner deletion should remove the document metadata and stored object")
	}
	if _, exists := repository.documents[99]; !exists {
		t.Fatal("deleting one owner's document must not affect another owner's metadata")
	}
}

func TestDocumentRoutesRequireBearerToken(t *testing.T) {
	mux, _, _ := newTestMux()
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/documents", nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s; want 401", response.Code, response.Body.String())
	}
}

func TestUploadRejectsOversizeFile(t *testing.T) {
	mux, repository, storage := newTestMux()
	request := newUploadRequest(t, "1", "Large", "", "large.txt", strings.Repeat("a", 1025))
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, body = %s; want 413", response.Code, response.Body.String())
	}
	if len(repository.documents) != 0 || len(storage.objects) != 0 {
		t.Fatal("oversize uploads must not persist metadata or object content")
	}
}

func newUploadRequest(t *testing.T, ownerID, name, description, filename, content string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	file, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(file, content); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("name", name); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("description", description); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/documents", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+ownerID)
	return request
}

func authenticatedRequest(method, path, ownerID string, body io.Reader) *http.Request {
	request := httptest.NewRequest(method, path, body)
	request.Header.Set("Authorization", "Bearer "+ownerID)
	return request
}
