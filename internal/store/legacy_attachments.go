package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

const MaxAttachmentBytes int64 = 8 * 1024 * 1024 * 1024

const attachmentChunkSize = 1024 * 1024

type LegacyAttachment struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

func (s *Store) ListLegacyAttachments(ctx context.Context) ([]LegacyAttachment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, bytes, sha256 FROM legacy_attachments ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	attachments := []LegacyAttachment{}
	for rows.Next() {
		var a LegacyAttachment
		if err := rows.Scan(&a.ID, &a.Name, &a.Bytes, &a.SHA256); err != nil {
			return nil, err
		}
		attachments = append(attachments, a)
	}
	return attachments, rows.Err()
}

func (s *Store) GetLegacyAttachment(ctx context.Context, id string) (LegacyAttachment, error) {
	var a LegacyAttachment
	err := s.db.QueryRowContext(ctx, `SELECT id, name, bytes, sha256 FROM legacy_attachments WHERE id = ?`, id).
		Scan(&a.ID, &a.Name, &a.Bytes, &a.SHA256)
	return a, err
}

// PutLegacyAttachment must run in a store transaction. An identical attachment
// can be reused when restoring successive snapshots into the same store.
func (s *Store) PutLegacyAttachment(ctx context.Context, a LegacyAttachment, input io.Reader) (LegacyAttachment, bool, error) {
	if _, ok := s.db.(*sql.Tx); !ok {
		return LegacyAttachment{}, false, errors.New("store: attachment write requires a transaction")
	}
	if a.Bytes < 0 || a.Bytes > MaxAttachmentBytes {
		return LegacyAttachment{}, false, errors.New("store: attachment exceeds the size limit")
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO legacy_attachments(id, name, bytes, sha256) VALUES (?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`,
		a.ID, a.Name, a.Bytes, a.SHA256)
	if err != nil {
		return LegacyAttachment{}, false, err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return LegacyAttachment{}, false, err
	}
	if inserted == 0 {
		existing, err := s.GetLegacyAttachment(ctx, a.ID)
		if err != nil {
			return LegacyAttachment{}, false, err
		}
		if a != existing || a.SHA256 == "" {
			return LegacyAttachment{}, false, errors.New("store: conflicting attachment ID")
		}
		return a, false, nil
	}
	stmt, err := s.db.(*sql.Tx).PrepareContext(ctx, `INSERT INTO legacy_attachment_chunks(attachment_id, chunk_number, data) VALUES (?, ?, ?)`)
	if err != nil {
		return LegacyAttachment{}, false, err
	}
	defer stmt.Close()
	hash := sha256.New()
	buf := make([]byte, attachmentChunkSize)
	total := int64(0)
	source := io.LimitReader(input, a.Bytes+1)
	for chunk := 0; ; chunk++ {
		if err := ctx.Err(); err != nil {
			return LegacyAttachment{}, false, err
		}
		n, err := io.ReadFull(source, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return LegacyAttachment{}, false, err
		}
		total += int64(n)
		if total > a.Bytes {
			return LegacyAttachment{}, false, errors.New("store: attachment length changed while reading")
		}
		if n > 0 {
			_, _ = hash.Write(buf[:n])
			if _, writeErr := stmt.ExecContext(ctx, a.ID, chunk, buf[:n]); writeErr != nil {
				return LegacyAttachment{}, false, writeErr
			}
		}
		if err != nil {
			break
		}
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if total != a.Bytes || (a.SHA256 != "" && digest != a.SHA256) {
		return LegacyAttachment{}, false, errors.New("store: attachment length or checksum mismatch")
	}
	a.SHA256 = digest
	_, err = s.db.ExecContext(ctx, `UPDATE legacy_attachments SET sha256 = ? WHERE id = ?`, a.SHA256, a.ID)
	return a, true, err
}

// WriteLegacyAttachment streams attachment bytes in storage order.
func (s *Store) WriteLegacyAttachment(ctx context.Context, a LegacyAttachment, dst io.Writer) error {
	rows, err := s.db.QueryContext(ctx, `SELECT chunk_number, data FROM legacy_attachment_chunks WHERE attachment_id = ? ORDER BY chunk_number`, a.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	hash := sha256.New()
	output := io.MultiWriter(dst, hash)
	var total int64
	for expected := 0; rows.Next(); expected++ {
		var chunk int
		var data []byte
		if err := rows.Scan(&chunk, &data); err != nil {
			return err
		}
		if chunk != expected || len(data) == 0 || len(data) > attachmentChunkSize || int64(len(data)) > a.Bytes-total {
			return fmt.Errorf("store: invalid attachment chunk for %s", a.ID)
		}
		n, err := output.Write(data)
		if err != nil {
			return err
		}
		total += int64(n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if total != a.Bytes || hex.EncodeToString(hash.Sum(nil)) != a.SHA256 {
		return fmt.Errorf("store: attachment length or checksum mismatch for %s", a.ID)
	}
	return nil
}
