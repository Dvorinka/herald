package main

import (
	"context"
	"fmt"
	"io"

	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

// sealedColumn is one encrypted-at-rest column the rotation scans.
type sealedColumn struct {
	table  string
	column string
}

// sealedColumnsToRotate lists every sealed column rotated to the
// keyring's active key: DKIM keys, provider/sender credentials,
// inbound-source credentials, webhook signing secrets and TOTP.
// push_subscriptions.keys_encrypted is deliberately excluded: it is
// also sealed, but rotating subscription keys requires the
// subscription row owner semantics; it opens via the legacy keyring
// fallback until a follow-up extends this list.
var sealedColumnsToRotate = []sealedColumn{
	{"domains", "dkim_private_encrypted"},
	{"providers", "credentials_encrypted"},
	{"inbound_sources", "credentials_encrypted"},
	{"webhook_endpoints", "secret_encrypted"},
	{"webhook_endpoint_previous_secrets", "secret_encrypted"},
	{"users", "totp_secret_enc"},
	{"users", "totp_pending_enc"},
	{"sms_senders", "credentials_encrypted"},
	{"push_senders", "credentials_encrypted"},
}

// RotateStats summarises one rotation pass.
type RotateStats struct {
	Scanned int
	Rotated int
	Current int // already sealed with the active key
	Skipped int // empty/absent values
}

// runSecretsRotate re-encrypts every sealed value that is not already
// under the keyring's active key, using the old ciphertext as a
// compare-and-swap guard: if a row changed since it was scanned
// (zero-downtime online rotation while the instance keeps writing),
// the update matches zero rows and the value is left for the next,
// idempotent pass. dryRun only counts. Never logs key material or
// plaintext.
func runSecretsRotate(ctx context.Context, st *store.Store, keyring *secret.Keyring, dryRun bool, out io.Writer) (RotateStats, error) {
	var stats RotateStats
	if st == nil || keyring == nil {
		return stats, fmt.Errorf("secrets rotate: store and keyring are required")
	}
	if out == nil {
		out = io.Discard
	}
	pool := st.Pool()
	for _, sc := range sealedColumnsToRotate {
		// Table/column come from the fixed list above, never user input.
		rows, err := pool.Query(ctx, fmt.Sprintf(`SELECT id, %s FROM %s WHERE %s IS NOT NULL AND octet_length(%s) > 0`, sc.column, sc.table, sc.column, sc.column))
		if err != nil {
			return stats, fmt.Errorf("secrets rotate: scan %s.%s: %w", sc.table, sc.column, err)
		}
		type pending struct {
			id  string
			old []byte
		}
		var list []pending
		for rows.Next() {
			var p pending
			if err := rows.Scan(&p.id, &p.old); err != nil {
				rows.Close()
				return stats, fmt.Errorf("secrets rotate: scan %s.%s row: %w", sc.table, sc.column, err)
			}
			list = append(list, p)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return stats, fmt.Errorf("secrets rotate: scan %s.%s: %w", sc.table, sc.column, err)
		}
		rows.Close()

		for _, p := range list {
			stats.Scanned++
			if !keyring.NeedsRotation(p.old) {
				stats.Current++
				continue
			}
			plain, err := keyring.Open(p.old)
			if err != nil {
				return stats, fmt.Errorf("secrets rotate: %s.%s row %s cannot be opened with the configured keyring: %w", sc.table, sc.column, p.id, err)
			}
			if dryRun {
				stats.Rotated++
				continue
			}
			sealed, err := keyring.Seal(plain)
			if err != nil {
				return stats, fmt.Errorf("secrets rotate: seal %s.%s row %s: %w", sc.table, sc.column, p.id, err)
			}
			tag, err := pool.Exec(ctx,
				fmt.Sprintf(`UPDATE %s SET %s = $1 WHERE id = $2 AND %s = $3`, sc.table, sc.column, sc.column),
				sealed, p.id, p.old)
			if err != nil {
				return stats, fmt.Errorf("secrets rotate: update %s.%s row %s: %w", sc.table, sc.column, p.id, err)
			}
			if tag.RowsAffected() == 0 {
				// Changed under us (concurrent write): the next
				// idempotent pass picks it up under whatever key
				// the writer used.
				stats.Skipped++
				continue
			}
			stats.Rotated++
		}
		fmt.Fprintf(out, "%s.%s: scanned=%d cumulative_rotated=%d current=%d\n", sc.table, sc.column, len(list), stats.Rotated, stats.Current)
	}
	return stats, nil
}
