package repository

import (
	"context"
	"errors"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (p *Postgres) GetAttachment(ctx context.Context, id uuid.UUID) (model.Attachment, error) {
	var attachment model.Attachment
	err := p.pool.QueryRow(ctx, `SELECT id,record_id,original_filename,content_type,byte_size,storage_key,created_at
		FROM attachments
		WHERE id=$1`, id).Scan(
		&attachment.ID, &attachment.RecordID, &attachment.OriginalFilename,
		&attachment.ContentType, &attachment.ByteSize, &attachment.StorageKey,
		&attachment.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Attachment{}, ErrNotFound
	}
	return attachment, err
}

func (p *Postgres) AddAttachments(ctx context.Context, recordID uuid.UUID, attachments []model.Attachment) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err = insertAttachments(ctx, tx, recordID, attachments); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// insertAttachments saves the attachments for record recordID within tx.
func insertAttachments(ctx context.Context, tx pgx.Tx, recordID uuid.UUID, attachments []model.Attachment) error {
	for _, attachment := range attachments {
		if _, err := tx.Exec(
			ctx, `INSERT INTO attachments(id,record_id,original_filename,content_type,byte_size,storage_key,created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7)`, attachment.ID,
			recordID, attachment.OriginalFilename, attachment.ContentType,
			attachment.ByteSize, attachment.StorageKey, attachment.CreatedAt,
		); err != nil {
			return err
		}
	}
	return nil
}

func (p *Postgres) DeleteAttachment(ctx context.Context, id uuid.UUID) (uuid.UUID, string, error) {
	var key string
	var recordID uuid.UUID
	err := p.pool.QueryRow(ctx, `DELETE FROM attachments WHERE id=$1 RETURNING record_id,storage_key`, id).Scan(&recordID, &key)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return recordID, key, err
}
