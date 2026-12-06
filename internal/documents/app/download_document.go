package app

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/Namularbre/knowledgeKeeperApi/internal/documents/domain"
)

type DownloadDocument struct {
	Repository domain.Repository
	Storage    domain.Storage
}

func (uc DownloadDocument) Execute(ctx context.Context, id domain.DocumentID, ownerID int64) (domain.Document, io.ReadCloser, error) {
	if id < 1 || ownerID < 1 || uc.Repository == nil || uc.Storage == nil {
		return domain.Document{}, nil, domain.ErrDocumentNotFound
	}
	document, err := uc.Repository.FindByOwnerID(ctx, id, ownerID)
	if err != nil {
		return domain.Document{}, nil, err
	}
	body, err := uc.Storage.Get(ctx, document.StorageKey)
	if err != nil {
		return domain.Document{}, nil, errors.Join(ErrStorageFailure, fmt.Errorf("get document object: %w", err))
	}
	return document, body, nil
}
