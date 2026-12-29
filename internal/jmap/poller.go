package jmap

import (
	"context"
	"fmt"
	"sort"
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
// server reports cannotCalculateChanges), otherwise delta sync.
// Account-wide syncs use Email/changes; mailbox-scoped syncs use
// Email/queryChanges so the delta is restricted to that mailbox.
// It returns the next cursor, the number of messages ingested, and
// any error. On error the returned cursor is the last successfully
// saved cursor (the incoming cursor if none was saved).
func (p *Poller) SyncOnce(ctx context.Context, accountID, mailboxID, cursor string) (string, int, error) {
	if p.StoreMessage == nil {
		return cursor, 0, fmt.Errorf("jmap poller needs a StoreMessage callback")
	}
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
		if mailboxID != "" {
			res, err := p.Client.QueryChanges(ctx, accountID, mailboxID, cur, batch)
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
			// Ingest in query-index order (stable, so servers that
			// omit indexes keep their returned order).
			addedEntries := append([]QueryChange{}, res.Added...)
			sort.SliceStable(addedEntries, func(i, j int) bool { return addedEntries[i].Index < addedEntries[j].Index })
			added := make([]string, 0, len(addedEntries))
			for _, a := range addedEntries {
				added = append(added, a.ID)
			}
			n, err := p.ingest(ctx, accountID, added)
			if err != nil {
				return cur, ingested + n, err
			}
			ingested += n
			// Every message in the page is stored; only now advance.
			if p.SaveCursor != nil {
				if err := p.SaveCursor(ctx, res.NewQueryState); err != nil {
					return cur, ingested, err
				}
			}
			cur = res.NewQueryState
			if !res.HasMoreChanges {
				break
			}
			continue
		}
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
	batch := p.BatchSize
	if batch <= 0 {
		batch = 50
	}
	// Account-wide bootstrap must capture the Email state BEFORE
	// Email/query runs: mail arriving between the query and a later
	// Email/get is then never skipped, because the next
	// Email/changes(sinceState: stateBefore) picks it up. Mailbox
	// bootstrap instead saves page 0's queryState, so queryChanges
	// deltas cover that mailbox from exactly that query snapshot.
	var stateBefore string
	if mailboxID == "" {
		_, state, err := p.Client.GetMetaWithState(ctx, accountID, []string{})
		if err != nil {
			return cursor, 0, err
		}
		stateBefore = state
		if stateBefore == "" {
			if sess, serr := p.Client.DiscoverSession(ctx); serr == nil {
				stateBefore = sess.State
			}
		}
	}
	maxPages := p.MaxPages
	if maxPages <= 0 {
		maxPages = 100
	}
	position := 0
	ingested := 0
	firstQueryState := ""
	firstPage := true
	for page := 0; page < maxPages; page++ {
		res, err := p.Client.QueryPage(ctx, accountID, mailboxID, position, batch)
		if err != nil {
			return cursor, ingested, err
		}
		if firstPage {
			firstQueryState = res.QueryState
			firstPage = false
		}
		n, err := p.ingest(ctx, accountID, res.IDs)
		if err != nil {
			return cursor, ingested + n, err
		}
		ingested += n
		position += len(res.IDs)
		if len(res.IDs) == 0 || len(res.IDs) < batch || (res.Total > 0 && position >= res.Total) {
			break
		}
	}
	finalState := firstQueryState
	if mailboxID == "" {
		finalState = stateBefore
	}
	if p.SaveCursor != nil {
		if err := p.SaveCursor(ctx, finalState); err != nil {
			return cursor, ingested, err
		}
	}
	return finalState, ingested, nil
}

// ingest downloads and stores every id, in the given order. It
// returns how many were stored before any failure.
func (p *Poller) ingest(ctx context.Context, accountID string, created []string) (int, error) {
	if p.StoreMessage == nil {
		return 0, fmt.Errorf("jmap poller needs a StoreMessage callback")
	}
	if len(created) == 0 {
		return 0, nil
	}
	metas, _, err := p.Client.GetMetaWithState(ctx, accountID, created)
	if err != nil {
		return 0, err
	}
	byID := make(map[string]EmailMeta, len(metas))
	for _, m := range metas {
		byID[m.ID] = m
	}
	ingested := 0
	for i, id := range created {
		meta, ok := byID[id]
		if !ok {
			// Tolerate servers/fakes that answer Email/get positionally
			// rather than echoing the requested id.
			if i >= len(metas) {
				continue
			}
			meta = metas[i]
		}
		raw, err := p.Client.DownloadRaw(ctx, accountID, meta.BlobID, p.MaxBytes)
		if err != nil {
			return ingested, err
		}
		if err := p.StoreMessage(ctx, meta, raw); err != nil {
			return ingested, err
		}
		ingested++
	}
	return ingested, nil
}
