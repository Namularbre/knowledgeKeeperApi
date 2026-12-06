package app

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Namularbre/knowledgeKeeperApi/internal/documents/domain"
)

type testRepository struct {
	documents map[domain.DocumentID]domain.Document
	createErr error
	deleteErr error
}

func newTestRepository() *testRepository {
	return &testRepository{documents: make(map[domain.DocumentID]domain.Document)}
}

func (r *testRepository) Create(_ context.Context, document *domain.Document) error {
	if r.createErr != nil {
		return r.createErr
	}
	document.ID = domain.DocumentID(len(r.documents) + 1)
	document.CreatedAt = time.Now().UTC()
	r.documents[document.ID] = *document
	return nil
}

func (r *testRepository) FindByOwnerID(_ context.Context, id domain.DocumentID, ownerID int64) (domain.Document, error) {
	document, ok := r.documents[id]
	if !ok || document.OwnerID != ownerID {
		return domain.Document{}, domain.ErrDocumentNotFound
	}
	return document, nil
}

func (r *testRepository) FindAllByOwnerID(_ context.Context, ownerID int64) ([]domain.Document, error) {
	documents := make([]domain.Document, 0)
	for _, document := range r.documents {
		if document.OwnerID == ownerID {
			documents = append(documents, document)
		}
	}
	return documents, nil
}

func (r *testRepository) DeleteByOwnerID(_ context.Context, id domain.DocumentID, ownerID int64) error {
	if r.deleteErr != nil {
		return r.deleteErr
	}
	if _, err := r.FindByOwnerID(context.Background(), id, ownerID); err != nil {
		return err
	}
	delete(r.documents, id)
	return nil
}

type testStorage struct {
	objects   map[string][]byte
	putErr    error
	getErr    error
	deleteErr error
	deleted   bool
}

func newTestStorage() *testStorage {
	return &testStorage{objects: make(map[string][]byte)}
}

func (s *testStorage) Put(_ context.Context, key, _ string, size int64, body io.Reader) error {
	if s.putErr != nil {
		return s.putErr
	}
	content, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	if int64(len(content)) != size {
		return errors.New("unexpected object size")
	}
	s.objects[key] = content
	return nil
}

func (s *testStorage) Get(_ context.Context, key string) (io.ReadCloser, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	content, ok := s.objects[key]
	if !ok {
		return nil, errors.New("object not found")
	}
	return io.NopCloser(bytes.NewReader(content)), nil
}

func (s *testStorage) Delete(_ context.Context, key string) error {
	s.deleted = true
	if s.deleteErr != nil {
		return s.deleteErr
	}
	delete(s.objects, key)
	return nil
}

func TestAddDocumentPersistsObjectAndMetadata(t *testing.T) {
	repository := newTestRepository()
	storage := newTestStorage()
	useCase := AddDocument{Repository: repository, Storage: storage, MaxSize: 1024}

	input := validInput("notes.txt", "hello")
	input.Name = " Notes "
	input.Filename = `C:\private\notes.txt`
	document, err := useCase.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if document.Name.String() != "Notes" || document.Filename != "notes.txt" || document.ContentType != "text/plain; charset=utf-8" {
		t.Fatalf("unexpected document metadata: %+v", document)
	}
	if len(document.StorageKey) != 64 {
		t.Fatalf("expected a 64-character opaque storage key, got %q", document.StorageKey)
	}
	if string(storage.objects[document.StorageKey]) != "hello" {
		t.Fatal("uploaded content was not stored")
	}
	if _, ok := repository.documents[document.ID]; !ok {
		t.Fatal("document metadata was not persisted")
	}
}

func TestAddDocumentCleansUpObjectWhenRepositoryFails(t *testing.T) {
	repository := newTestRepository()
	repository.createErr = errors.New("database unavailable")
	storage := newTestStorage()
	useCase := AddDocument{Repository: repository, Storage: storage, MaxSize: 1024}

	if _, err := useCase.Execute(context.Background(), validInput("notes.txt", "hello")); err == nil {
		t.Fatal("expected repository failure")
	}
	if !storage.deleted || len(storage.objects) != 0 {
		t.Fatal("failed metadata insert should clean up the uploaded object")
	}
}

func TestAddDocumentDoesNotDeleteWhenPutFails(t *testing.T) {
	storage := newTestStorage()
	storage.putErr = errors.New("storage unavailable")
	useCase := AddDocument{Repository: newTestRepository(), Storage: storage, MaxSize: 1024}

	if _, err := useCase.Execute(context.Background(), validInput("notes.txt", "hello")); !errors.Is(err, ErrStorageFailure) {
		t.Fatalf("expected storage failure, got %v", err)
	}
	if storage.deleted {
		t.Fatal("must not delete an object when the put operation failed")
	}
}

func TestAddDocumentRejectsOversizeBeforeStorage(t *testing.T) {
	storage := newTestStorage()
	useCase := AddDocument{Repository: newTestRepository(), Storage: storage, MaxSize: 4}

	if _, err := useCase.Execute(context.Background(), validInput("notes.txt", "hello")); !errors.Is(err, ErrDocumentTooLarge) {
		t.Fatalf("expected document-too-large error, got %v", err)
	}
	if len(storage.objects) != 0 {
		t.Fatal("oversize file should not be stored")
	}
}

func TestDeleteDocumentCanBeRetriedAfterMetadataFailure(t *testing.T) {
	repository := newTestRepository()
	storage := newTestStorage()
	upload := AddDocument{Repository: repository, Storage: storage, MaxSize: 1024}
	document, err := upload.Execute(context.Background(), validInput("notes.txt", "hello"))
	if err != nil {
		t.Fatal(err)
	}

	repository.deleteErr = errors.New("database unavailable")
	remove := DeleteDocument{Repository: repository, Storage: storage}
	if err := remove.Execute(context.Background(), document.ID, document.OwnerID); err == nil {
		t.Fatal("expected metadata deletion failure")
	}
	if _, exists := storage.objects[document.StorageKey]; exists {
		t.Fatal("object should be deleted before attempting metadata removal")
	}
	if _, exists := repository.documents[document.ID]; !exists {
		t.Fatal("failed metadata removal should leave the row available for a retry")
	}

	repository.deleteErr = nil
	if err := remove.Execute(context.Background(), document.ID, document.OwnerID); err != nil {
		t.Fatalf("retry should finish deletion: %v", err)
	}
	if len(repository.documents) != 0 {
		t.Fatal("retry should remove the metadata row")
	}
}

func TestValidateDocumentFile(t *testing.T) {
	validDocx := makeDocx(t)
	for i, test := range []struct {
		filename string
		content  []byte
		wantType string
		wantErr  bool
	}{
		{filename: "notes.txt", content: []byte("hello"), wantType: "text/plain; charset=utf-8"},
		{filename: "notes.txt", content: []byte("hello\x00"), wantErr: true},
		{filename: "notes.txt", content: []byte{0xff}, wantErr: true},
		{filename: "notes.pdf", content: []byte("%PDF-1.7\n%%EOF"), wantType: "application/pdf"},
		{filename: "notes.pdf", content: []byte("not a pdf"), wantErr: true},
		{filename: "notes.docx", content: validDocx, wantType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
		{filename: "notes.docx", content: []byte("not a zip"), wantErr: true},
		{filename: "notes.doc", content: []byte("legacy Word"), wantErr: true},
	} {
		t.Run(test.filename+"/"+strconv.Itoa(i), func(t *testing.T) {
			contentType, err := validateDocumentFile(test.filename, bytes.NewReader(test.content), int64(len(test.content)))
			if test.wantErr {
				if err == nil {
					t.Fatal("expected validation error")
				}
				return
			}
			if err != nil || contentType != test.wantType {
				t.Fatalf("got content type %q and error %v, want %q", contentType, err, test.wantType)
			}
		})
	}
}

func validInput(filename, content string) AddDocumentInput {
	return AddDocumentInput{
		Name:        "Notes",
		Description: "Example",
		Filename:    filename,
		OwnerID:     1,
		Size:        int64(len(content)),
		File:        bytes.NewReader([]byte(content)),
	}
}

func makeDocx(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for _, filename := range []string{"[Content_Types].xml", "word/document.xml"} {
		entry, err := archive.Create(filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, "<document/>"); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.Clone(buffer.Bytes())
}

func TestContainsAtFindsAcrossBufferBoundary(t *testing.T) {
	content := strings.Repeat("a", 32*1024-2) + "%%EOF"
	if !containsAt(bytes.NewReader([]byte(content)), int64(len(content)), []byte("%%EOF")) {
		t.Fatal("expected marker crossing read boundary to be found")
	}
}
