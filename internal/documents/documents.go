package documents

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	authhttp "github.com/Namularbre/knowledgeKeeperApi/internal/auth/infra/http"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type Document struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	OwnerID     int64  `json:"owner_id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Key         string `json:"-"`
}
type Repository interface {
	Create(context.Context, *Document) error
	Find(context.Context, int64) (Document, error)
}
type Storage interface {
	Put(context.Context, string, string, []byte) error
	Get(context.Context, string) (io.ReadCloser, error)
	Delete(context.Context, string) error
}
type Service struct {
	Repo    Repository
	Storage Storage
	MaxSize int64
}

func (s Service) Upload(ctx context.Context, d *Document, b []byte) error {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	d.Key = hex.EncodeToString(key)
	if err := s.Storage.Put(ctx, d.Key, d.ContentType, b); err != nil {
		return err
	}
	if err := s.Repo.Create(ctx, d); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if cleanupErr := s.Storage.Delete(cleanupCtx, d.Key); cleanupErr != nil {
			return errors.Join(err, fmt.Errorf("cleanup object: %w", cleanupErr))
		}
		return err
	}
	return nil
}
func (s Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.URL.Path == "/documents" {
		s.upload(w, r)
		return
	}
	if r.Method == http.MethodGet && r.PathValue("id") != "" {
		s.download(w, r)
		return
	}
	http.Error(w, "method not allowed", 405)
}
func (s Service) upload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, s.MaxSize+1024*1024)
	if err := r.ParseMultipartForm(s.MaxSize); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "upload too large", 413)
		} else {
			http.Error(w, "invalid multipart form", 400)
		}
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, h, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "file required", 400)
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, s.MaxSize+1))
	if err != nil {
		http.Error(w, "invalid file", 400)
		return
	}
	if int64(len(b)) > s.MaxSize {
		http.Error(w, "upload too large", 413)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	desc := r.FormValue("description")
	if name == "" || len(name) > 255 || len(desc) > 65535 {
		http.Error(w, "invalid metadata", 400)
		return
	}
	ct, ok := validate(h.Filename, b)
	if !ok {
		http.Error(w, "unsupported or malformed file", 400)
		return
	}
	owner, ok := authhttp.UserIDFrom(r.Context())
	if !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	d := Document{Name: name, Description: desc, OwnerID: owner, Filename: filepath.Base(strings.ReplaceAll(h.Filename, "\\", "/")), ContentType: ct}
	if err = s.Upload(r.Context(), &d, b); err != nil {
		http.Error(w, "upload failed", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(201)
	json.NewEncoder(w).Encode(d)
}
func validate(filename string, b []byte) (string, bool) {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".pdf":
		return "application/pdf", bytes.HasPrefix(b, []byte("%PDF-")) && bytes.Contains(b, []byte("%%EOF"))
	case ".txt":
		return "text/plain; charset=utf-8", utf8.Valid(b) && !bytes.ContainsRune(b, 0)
	case ".docx":
		z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			return "", false
		}
		content, doc := false, false
		for _, f := range z.File {
			if f.Name == "[Content_Types].xml" {
				content = true
			}
			if f.Name == "word/document.xml" {
				doc = true
			}
		}
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document", content && doc
	}
	return "", false
}
func (s Service) download(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.Error(w, "document not found", 404)
		return
	}
	d, err := s.Repo.Find(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "document not found", 404)
		return
	}
	if err != nil {
		http.Error(w, "database failure", 500)
		return
	}
	body, err := s.Storage.Get(r.Context(), d.Key)
	if err != nil {
		http.Error(w, "storage failure", 502)
		return
	}
	defer body.Close()
	w.Header().Set("Content-Type", d.ContentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": d.Filename}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	io.Copy(w, body)
}

type SQLRepo struct{ DB *sql.DB }

func (r SQLRepo) Create(ctx context.Context, d *Document) error {
	res, err := r.DB.ExecContext(ctx, "INSERT INTO documents (name, description, owner_id, filename, content_type, object_key) VALUES (?, ?, ?, ?, ?, ?)", d.Name, d.Description, d.OwnerID, d.Filename, d.ContentType, d.Key)
	if err != nil {
		return err
	}
	d.ID, err = res.LastInsertId()
	return err
}
func (r SQLRepo) Find(ctx context.Context, id int64) (Document, error) {
	var d Document
	err := r.DB.QueryRowContext(ctx, "SELECT id,name,description,owner_id,filename,content_type,object_key FROM documents WHERE id=?", id).Scan(&d.ID, &d.Name, &d.Description, &d.OwnerID, &d.Filename, &d.ContentType, &d.Key)
	return d, err
}

type S3Storage struct {
	Client *s3.Client
	Bucket string
}

func (s S3Storage) Put(ctx context.Context, key, ct string, b []byte) error {
	_, err := s.Client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(s.Bucket), Key: aws.String(key), ContentType: aws.String(ct), Body: bytes.NewReader(b)})
	return err
}
func (s S3Storage) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	out, err := s.Client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.Bucket), Key: aws.String(key)})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}
func (s S3Storage) Delete(ctx context.Context, key string) error {
	_, err := s.Client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.Bucket), Key: aws.String(key)})
	return err
}
