package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"jeviensaider/internal/model"
)

// ErrConfirmationUsed is returned when a confirmation link was already used.
var ErrConfirmationUsed = errors.New("confirmation link already used")

// CreateConfirmedEvent creates e from a confirmation link, identified by key,
// that is valid until expires. Each link creates at most one event, even if
// that event is deleted later: a second use returns ErrConfirmationUsed. The
// links that expired before now are forgotten.
func (s *Store) CreateConfirmedEvent(ctx context.Context, e *model.Event, key string, expires, now time.Time) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM confirmations WHERE expires_at < ?`, fmtTime(now.UTC())); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO confirmations (key, expires_at) VALUES (?, ?)`, key, fmtTime(expires.UTC()))
		if err != nil && strings.Contains(err.Error(), "UNIQUE") {
			return ErrConfirmationUsed
		}
		if err != nil {
			return err
		}
		return insertEvent(ctx, tx, e)
	})
}

// ConfirmationUsed reports whether the confirmation link identified by key
// was already used.
func (s *Store) ConfirmationUsed(ctx context.Context, key string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM confirmations WHERE key = ?`, key).Scan(&n)
	return n > 0, err
}
