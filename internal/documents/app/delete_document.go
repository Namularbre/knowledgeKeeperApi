package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/Namularbre/knowledgeKeeperApi/internal/documents/domain"
)

type DeleteDocument struct {
	Repository domain.Repository
	Storage    domain.Storage
}

// Execute removes the object first, then its owner-scoped metadata row. S3
// DeleteObject is idempotent, so a retry can finish metadata deletion if the
// database operation fails after the object has been removed.
func (uc DeleteDocument) Execute(ctx context.Context, id domain.DocumentID, ownerID int64) error {
	if id < 1 || ownerID < 1 || uc.Repository == nil || uc.Storage == nil {
		return domain.ErrDocumentNotFound
	}
	document, err := uc.Repository.FindByOwnerID(ctx, id, ownerID)
	if err != nil {
		return err
	}
	if err := uc.Storage.Delete(ctx, document.StorageKey); err != nil {
		return errors.Join(ErrStorageFailure, fmt.Errorf("delete document object: %w", err))
	}
	if err := uc.Repository.DeleteByOwnerID(ctx, id, ownerID); err != nil {
		return fmt.Errorf("delete document metadata: %w", err)
	}
	return nil
}
