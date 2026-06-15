package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// Credential is the ciphertext-bearing row the worker loads to inject a secret
// into an outbound request (Sprint 11 / S11-04). The plaintext is obtained by
// decrypting EncryptedValue (internal/credentials.Decrypt).
type Credential struct {
	ID             uuid.UUID
	Type           string
	EncryptedValue []byte
}

// GetCredentialForWorkflowOwner loads a credential by id, but ONLY if it is
// owned by the same user who owns the given workflow. This enforces that a
// workflow can reference only its owner's credentials — a run can't decrypt
// another user's secret by guessing an id. Returns ErrNotFound otherwise.
func (s *Store) GetCredentialForWorkflowOwner(
	ctx context.Context, workflowID, credentialID uuid.UUID,
) (*Credential, error) {
	c := &Credential{}
	err := s.db.QueryRowContext(ctx, `
		SELECT c.id, c.type, c.encrypted_value
		  FROM credentials c
		  JOIN workflows w ON w.user_id = c.user_id
		 WHERE c.id = $1 AND w.id = $2`,
		credentialID, workflowID,
	).Scan(&c.ID, &c.Type, &c.EncryptedValue)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: load credential %s for workflow %s: %w", credentialID, workflowID, err)
	}
	return c, nil
}
