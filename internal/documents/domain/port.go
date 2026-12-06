package domain

import (
	"context"
	"io"
)

// Repository persists and retrieves documents.
type Repository interface {
	Create(ctx context.Context, document *Document) error
	FindByOwnerID(ctx context.Context, documentID DocumentID, ownerID int64) (Document, error)
	FindAllByOwnerID(ctx context.Context, ownerID int64) ([]Document, error)
	DeleteByOwnerID(ctx context.Context, documentID DocumentID, ownerID int64) error
}

// Storage stores document bytes outside the relational database.
type Storage interface {
	Put(ctx context.Context, key, contentType string, size int64, body io.Reader) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}
