package domain

import (
	"errors"
	"time"
)

type DocumentID int64

type Document struct {
	ID          DocumentID
	Name        DocumentName
	Description string
	OwnerID     int64
	Filename    string
	ContentType string
	StorageKey  string
	CreatedAt   time.Time
}

var ErrDocumentNotFound = errors.New("document not found")
