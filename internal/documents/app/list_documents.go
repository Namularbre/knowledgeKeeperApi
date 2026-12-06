package app

import (
	"context"

	"github.com/Namularbre/knowledgeKeeperApi/internal/documents/domain"
)

type ListDocuments struct {
	Repository domain.Repository
}

func (uc ListDocuments) Execute(ctx context.Context, ownerID int64) ([]domain.Document, error) {
	if ownerID < 1 || uc.Repository == nil {
		return nil, ErrInvalidDocumentMetadata
	}
	documents, err := uc.Repository.FindAllByOwnerID(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if documents == nil {
		documents = []domain.Document{}
	}
	return documents, nil
}
