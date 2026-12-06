package sql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Namularbre/knowledgeKeeperApi/internal/documents/domain"
)

type MySQLRepository struct {
	db *sql.DB
}

func NewMySQLRepository(db *sql.DB) *MySQLRepository {
	return &MySQLRepository{db: db}
}

func (r *MySQLRepository) Create(ctx context.Context, document *domain.Document) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin document insert: %w", err)
	}
	defer tx.Rollback()

	result, err := tx.ExecContext(ctx, `
		INSERT INTO documents (name, description, owner_id, filename, content_type, object_key)
		VALUES (?, ?, ?, ?, ?, ?)
	`, document.Name.String(), document.Description, document.OwnerID, document.Filename, document.ContentType, document.StorageKey)
	if err != nil {
		return fmt.Errorf("insert document: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return fmt.Errorf("document last insert id: %w", err)
	}

	created, err := scanDocument(tx.QueryRowContext(ctx, `
		SELECT id, name, description, owner_id, filename, content_type, object_key, created_at
		FROM documents WHERE id = ? AND owner_id = ?
	`, id, document.OwnerID))
	if err != nil {
		return fmt.Errorf("read inserted document: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit document insert: %w", err)
	}
	*document = created
	return nil
}

func (r *MySQLRepository) FindByOwnerID(ctx context.Context, documentID domain.DocumentID, ownerID int64) (domain.Document, error) {
	return scanDocument(r.db.QueryRowContext(ctx, `
		SELECT id, name, description, owner_id, filename, content_type, object_key, created_at
		FROM documents WHERE id = ? AND owner_id = ?
	`, documentID, ownerID))
}

func (r *MySQLRepository) FindAllByOwnerID(ctx context.Context, ownerID int64) ([]domain.Document, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, name, description, owner_id, filename, content_type, object_key, created_at
		FROM documents WHERE owner_id = ? ORDER BY created_at DESC, id DESC
	`, ownerID)
	if err != nil {
		return nil, fmt.Errorf("query documents: %w", err)
	}
	defer rows.Close()

	documents := make([]domain.Document, 0)
	for rows.Next() {
		document, err := scanDocument(rows)
		if err != nil {
			return nil, err
		}
		documents = append(documents, document)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate documents: %w", err)
	}
	return documents, nil
}

func (r *MySQLRepository) DeleteByOwnerID(ctx context.Context, documentID domain.DocumentID, ownerID int64) error {
	result, err := r.db.ExecContext(ctx, `DELETE FROM documents WHERE id = ? AND owner_id = ?`, documentID, ownerID)
	if err != nil {
		return fmt.Errorf("delete document: %w", err)
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("document delete rows affected: %w", err)
	}
	if deleted == 0 {
		return domain.ErrDocumentNotFound
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanDocument(row rowScanner) (domain.Document, error) {
	var document domain.Document
	var name string
	err := row.Scan(
		&document.ID,
		&name,
		&document.Description,
		&document.OwnerID,
		&document.Filename,
		&document.ContentType,
		&document.StorageKey,
		&document.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Document{}, domain.ErrDocumentNotFound
	}
	if err != nil {
		return domain.Document{}, fmt.Errorf("scan document: %w", err)
	}
	document.Name, err = domain.NewDocumentName(name)
	if err != nil {
		return domain.Document{}, fmt.Errorf("invalid stored document name: %w", err)
	}
	return document, nil
}

var _ domain.Repository = (*MySQLRepository)(nil)
