package knovia

import "database/sql"

// Task 40 supplies the transactional account-notice and health-event writers.
// The caller owns tx and rolls back both the mutation and any queued work.
func identityNotice(tx *sql.Tx, userID int64, kind, providerKey, providerName string) error {
	return nil
}
func identityProviderHealth(tx *sql.Tx, key, name string, healthy bool) error { return nil }
