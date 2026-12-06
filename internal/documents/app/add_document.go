package app

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Namularbre/knowledgeKeeperApi/internal/documents/domain"
)

const maxDescriptionBytes = 65535

var (
	ErrInvalidDocumentMetadata = errors.New("invalid document metadata")
	ErrDocumentTooLarge        = errors.New("document exceeds configured size limit")
	ErrUnsupportedDocument     = errors.New("unsupported or malformed document")
	ErrStorageFailure          = errors.New("document storage failure")
)

// UploadFile is a seekable and random-access file, as provided by multipart.File.
// It allows content validation without copying large uploads into memory.
type UploadFile interface {
	io.Reader
	io.ReaderAt
	io.Seeker
}

type AddDocumentInput struct {
	Name        string
	Description string
	Filename    string
	OwnerID     int64
	Size        int64
	File        UploadFile
}

// AddDocument validates and stores the object before inserting its metadata.
// If the database insert fails, it makes a best-effort attempt to remove the
// object so the two stores do not accumulate orphaned files.
type AddDocument struct {
	Repository domain.Repository
	Storage    domain.Storage
	MaxSize    int64
}

func (uc AddDocument) Execute(ctx context.Context, input AddDocumentInput) (domain.Document, error) {
	if input.OwnerID < 1 || input.File == nil || uc.Repository == nil || uc.Storage == nil || uc.MaxSize < 1 {
		return domain.Document{}, ErrInvalidDocumentMetadata
	}
	if input.Size < 0 || input.Size > uc.MaxSize {
		return domain.Document{}, ErrDocumentTooLarge
	}

	name, err := domain.NewDocumentName(input.Name)
	if err != nil {
		return domain.Document{}, fmt.Errorf("%w: %v", ErrInvalidDocumentMetadata, err)
	}
	if !utf8.ValidString(input.Description) || len(input.Description) > maxDescriptionBytes {
		return domain.Document{}, ErrInvalidDocumentMetadata
	}

	filename, err := cleanFilename(input.Filename)
	if err != nil {
		return domain.Document{}, err
	}
	contentType, err := validateDocumentFile(filename, input.File, input.Size)
	if err != nil {
		return domain.Document{}, err
	}
	if _, err := input.File.Seek(0, io.SeekStart); err != nil {
		return domain.Document{}, fmt.Errorf("%w: cannot rewind uploaded file", ErrInvalidDocumentMetadata)
	}

	keyBytes := make([]byte, 32)
	if _, err := rand.Read(keyBytes); err != nil {
		return domain.Document{}, fmt.Errorf("generate document key: %w", err)
	}
	document := domain.Document{
		Name:        name,
		Description: input.Description,
		OwnerID:     input.OwnerID,
		Filename:    filename,
		ContentType: contentType,
		StorageKey:  hex.EncodeToString(keyBytes),
	}

	if err := uc.Storage.Put(ctx, document.StorageKey, document.ContentType, input.Size, input.File); err != nil {
		return domain.Document{}, errors.Join(ErrStorageFailure, fmt.Errorf("put document object: %w", err))
	}
	if err := uc.Repository.Create(ctx, &document); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if cleanupErr := uc.Storage.Delete(cleanupCtx, document.StorageKey); cleanupErr != nil {
			return domain.Document{}, errors.Join(
				fmt.Errorf("persist document metadata: %w", err),
				fmt.Errorf("cleanup uploaded object: %w", cleanupErr),
			)
		}
		return domain.Document{}, fmt.Errorf("persist document metadata: %w", err)
	}

	return document, nil
}

func cleanFilename(raw string) (string, error) {
	filename := strings.TrimSpace(path.Base(strings.ReplaceAll(raw, "\\", "/")))
	if filename == "" || filename == "." || filename == "/" || !utf8.ValidString(filename) || utf8.RuneCountInString(filename) > 255 {
		return "", ErrInvalidDocumentMetadata
	}
	for _, char := range filename {
		if unicode.IsControl(char) {
			return "", ErrInvalidDocumentMetadata
		}
	}
	return filename, nil
}

func validateDocumentFile(filename string, file io.ReaderAt, size int64) (string, error) {
	switch strings.ToLower(path.Ext(filename)) {
	case ".pdf":
		var header [5]byte
		n, err := file.ReadAt(header[:], 0)
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("read PDF header: %w", err)
		}
		if n != len(header) || string(header[:]) != "%PDF-" || !containsAt(file, size, []byte("%%EOF")) {
			return "", ErrUnsupportedDocument
		}
		return "application/pdf", nil
	case ".txt":
		reader := bufio.NewReader(io.NewSectionReader(file, 0, size))
		for {
			char, width, err := reader.ReadRune()
			if errors.Is(err, io.EOF) {
				return "text/plain; charset=utf-8", nil
			}
			if err != nil || char == 0 || (char == utf8.RuneError && width == 1) {
				return "", ErrUnsupportedDocument
			}
		}
	case ".docx":
		archive, err := zip.NewReader(file, size)
		if err != nil {
			return "", ErrUnsupportedDocument
		}
		contentTypes, documentXML := false, false
		for _, entry := range archive.File {
			switch entry.Name {
			case "[Content_Types].xml":
				contentTypes = true
			case "word/document.xml":
				documentXML = true
			}
		}
		if !contentTypes || !documentXML {
			return "", ErrUnsupportedDocument
		}
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document", nil
	default:
		return "", ErrUnsupportedDocument
	}
}

func containsAt(file io.ReaderAt, size int64, needle []byte) bool {
	if size <= 0 || len(needle) == 0 {
		return false
	}
	reader := io.NewSectionReader(file, 0, size)
	buffer := make([]byte, 32*1024)
	var overlap []byte
	for {
		count, err := reader.Read(buffer)
		if count > 0 {
			chunk := make([]byte, len(overlap)+count)
			copy(chunk, overlap)
			copy(chunk[len(overlap):], buffer[:count])
			if bytes.Contains(chunk, needle) {
				return true
			}
			keep := len(needle) - 1
			if keep > len(chunk) {
				keep = len(chunk)
			}
			overlap = append(overlap[:0], chunk[len(chunk)-keep:]...)
		}
		if err != nil {
			return false
		}
		if count == 0 {
			return false
		}
	}
}
