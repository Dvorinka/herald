package jmap

import (
	"context"
	"fmt"
)

// Poller pulls mail from a JMAP server into local storage with a
// store-before-cursor guarantee: the saved cursor (state token) only
// advances after every message in the page has been downloaded and
// handed to StoreMessage successfully. A mid-batch failure leaves the
// cursor untouched, so the next sync re-fetches the same page.
type Poller struct {
	Client       *Client
	MaxBytes     int64
	BatchSize    int
	MaxPages     int
	StoreMessage func(ctx context.Context, meta EmailMeta, raw []byte) error
	SaveCursor   func(ctx context.Context, state string) error
}

// SyncOnce runs one sync pass: bootstrap when cursor is empty (or the
// server reports cannotCalculateChanges), otherwise delta sync via
// Email/changes. It returns the next cursor, the number of messages
// ingested, and any error. On error the returned cursor is the last
// successfully saved cursor (the incoming cursor if none was saved).
func (p *Poller) SyncOnce(ctx context.Context, accountID, mailboxID, cursor string) (string, int, error) {
	if p.Client == nil {
		return cursor, 0, fmt.Errorf("jmap poller needs a client")
	}
	if cursor == "" {
		return p.bootstrap(ctx, accountID, mailboxID, cursor)
	}
	maxPages := p.MaxPages
	if maxPages <= 0 {
		maxPages = 10
	}
	batch := p.BatchSize
	if batch <= 0 {
		batch = 100
	}
	cur := cursor
	ingested := 0
	for page := 0; page < maxPages; page++ {
		res, err := p.Client.Changes(ctx, accountID, cur, batch)
		if err != nil {
			if IsCannotCalculateChanges(err) {
				next, n, berr := p.bootstrap(ctx, accountID, mailboxID, cur)
				if berr != nil {
					return cur, ingested, berr
				}
				return next, ingested + n, nil
			}
			return cur, ingested, err
		}
		n, err := p.ingest(ctx, accountID, res.Created)
		if err != nil {
			return cur, ingested + n, err
		}
		ingested += n
		// Every message in the page is stored; only now advance.
		if p.SaveCursor != nil {
			if err := p.SaveCursor(ctx, res.NewState); err != nil {
				return cur, ingested, err
			}
		}
		cur = res.NewState
		if !res.HasMoreChanges {
			break
		}
	}
	return cur, ingested, nil
}

func (p *Poller) bootstrap(ctx context.Context, accountID, mailboxID, cursor string) (string, int, error) {
	limit := p.BatchSize
	if limit <= 0 {
		limit = 50
	}
	ids, _, err := p.Client.QueryRecent(ctx, accountID, mailboxID, limit)
	if err != nil {
		return cursor, 0, err
	}
	if ids == nil {
		ids = []string{}
	}
	metas, state, err := p.Client.GetMetaWithState(ctx, accountID, ids)
	if err != nil {
		if len(ids) == 0 {
			if sess, serr := p.Client.DiscoverSession(ctx); serr == nil && sess.State != "" {
				state = sess.State
				metas = nil
				err = nil
			}
		}
		if err != nil {
			return cursor, 0, err
		}
	}
	if state == "" {
		if sess, serr := p.Client.DiscoverSession(ctx); serr == nil {
			state = sess.State
		}
	}
	ingested := 0
	for _, meta := range metas {
		raw, err := p.Client.DownloadRaw(ctx, accountID, meta.BlobID, p.MaxBytes)
		if err != nil {
			return cursor, ingested, err
		}
		if p.StoreMessage != nil {
			if err := p.StoreMessage(ctx, meta, raw); err != nil {
				return cursor, ingested, err
			}
		}
		ingested++
	}
	if p.SaveCursor != nil {
		if err := p.SaveCursor(ctx, state); err != nil {
			return cursor, ingested, err
		}
	}
	return state, ingested, nil
}

// ingest downloads and stores every created id, in server order.
// It returns how many were stored before any failure.
func (p *Poller) ingest(ctx context.Context, accountID string, created []string) (int, error) {
	if len(created) == 0 {
		return 0, nil
	}
	metas, _, err := p.Client.GetMetaWithState(ctx, accountID, created)
	if err != nil {
		return 0, err
	}
	ingested := 0
	for _, meta := range metas {
		raw, err := p.Client.DownloadRaw(ctx, accountID, meta.BlobID, p.MaxBytes)
		if err != nil {
			return ingested, err
		}
		if p.StoreMessage != nil {
			if err := p.StoreMessage(ctx, meta, raw); err != nil {
				return ingested, err
			}
		}
		ingested++
	}
	return ingested, nil
}
