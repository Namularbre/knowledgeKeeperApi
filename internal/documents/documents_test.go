package documents

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"
	"testing"
)

type testRepo struct{ err error }

func (r testRepo) Create(context.Context, *Document) error       { return r.err }
func (r testRepo) Find(context.Context, int64) (Document, error) { return Document{}, sql.ErrNoRows }

type testStorage struct {
	putErr  error
	deleted bool
}

func (s *testStorage) Put(context.Context, string, string, []byte) error { return s.putErr }
func (s *testStorage) Get(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("x")), nil
}
func (s *testStorage) Delete(context.Context, string) error { s.deleted = true; return nil }
func TestUploadCleanup(t *testing.T) {
	store := &testStorage{}
	svc := Service{Repo: testRepo{err: errors.New("db")}, Storage: store}
	if svc.Upload(context.Background(), &Document{}, []byte("x")) == nil || !store.deleted {
		t.Fatal("failed insert must delete object")
	}
	store = &testStorage{putErr: errors.New("s3")}
	svc.Storage = store
	if svc.Upload(context.Background(), &Document{}, nil) == nil || store.deleted {
		t.Fatal("failed put must not delete object")
	}
}
func TestValidate(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       bool
	}{{"a.txt", "hello", true}, {"a.txt", "hello\x00", false}, {"a.pdf", "%PDF-1.7\n%%EOF", true}, {"a.pdf", "hello", false}, {"a.docx", "not zip", false}, {"a.doc", "hello", false}} {
		_, ok := validate(tc.name, []byte(tc.body))
		if ok != tc.want {
			t.Errorf("%s: got %v", tc.name, ok)
		}
	}
}
