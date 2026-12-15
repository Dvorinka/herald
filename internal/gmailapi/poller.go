package gmailapi

import (
	"context"
	"errors"
	"fmt"
	"strconv"
)

// Poller syncs one Gmail mailbox with a store-before-cursor
// guarantee: the saved cursor (a historyId) advances only after
// every message in the pass is downloaded and handed to
// StoreMessage. Bootstrap captures the profile historyId BEFORE
// listing recent messages, so arrivals during the listing are
// covered by the following history pass. An expired historyId
// (404 from history.list) re-bootstraps in the same pass.
type Poller struct {
	Client       *Client
	User         string // mailbox user id or "me" when empty
	MaxBytes     int64
	MaxPages     int
	StoreMessage func(ctx context.Context, id string, raw []byte) error
	SaveCursor   func(ctx context.Context, state string) error
}

// SyncOnce runs one sync pass from cursor (a historyId decimal
// string; empty bootstraps) and returns the new cursor, the
// number of messages ingested, and any error. On error the
// returned cursor is the incoming one (nothing saved this pass).
func (p *Poller) SyncOnce(ctx context.Context, cursor string) (string, int, error) {
	if p.StoreMessage == nil {
		return cursor, 0, fmt.Errorf("gmailapi poller needs a StoreMessage callback")
	}
	if p.Client == nil {
		return cursor, 0, fmt.Errorf("gmailapi poller needs a client")
	}
	user := p.User
	if user == "" {
		user = "me"
	}
	if cursor == "" {
		return p.bootstrap(ctx, user)
	}
	startID, err := strconv.ParseUint(cursor, 10, 64)
	if err != nil {
		return p.bootstrap(ctx, user)
	}
	ingested := 0
	pageToken := ""
	var latest uint64
	for page := 0; page < p.maxPages(); page++ {
		ids, histID, next, err := p.Client.HistoryPage(ctx, user, startID, pageToken, 100)
		if err != nil {
			var he *HTTPError
			if errors.As(err, &he) && he.StatusCode == 404 {
				// Cursor expired (history is retained ~7 days):
				// re-bootstrap instead of wedging forever.
				return p.bootstrap(ctx, user)
			}
			return cursor, ingested, err
		}
		latest = histID
		for _, id := range ids {
			raw, err := p.Client.DownloadRaw(ctx, user, id, p.MaxBytes)
			if err != nil {
				return cursor, ingested, err
			}
			if err := p.StoreMessage(ctx, id, raw); err != nil {
				return cursor, ingested, err
			}
			ingested++
		}
		if next == "" {
			break
		}
		pageToken = next
		if page == p.maxPages()-1 {
			return cursor, ingested, fmt.Errorf("gmailapi history exceeded %d pages in one pass", p.maxPages())
		}
	}
	state := strconv.FormatUint(latest, 10)
	if p.SaveCursor != nil {
		if err := p.SaveCursor(ctx, state); err != nil {
			return cursor, ingested, err
		}
	}
	return state, ingested, nil
}

func (p *Poller) maxPages() int {
	if p.MaxPages > 0 {
		return p.MaxPages
	}
	return 10
}

// bootstrap captures the current historyId first, then ingests one
// messages.list page set (bounded by maxPages), then saves the
// captured id — the following history pass covers anything that
// arrived during the listing.
func (p *Poller) bootstrap(ctx context.Context, user string) (string, int, error) {
	histID, err := p.Client.ProfileHistoryID(ctx, user)
	if err != nil {
		return "", 0, err
	}
	ingested := 0
	pageToken := ""
	for page := 0; page < p.maxPages(); page++ {
		ids, next, err := p.Client.ListPage(ctx, user, pageToken, 100)
		if err != nil {
			return "", ingested, err
		}
		for _, id := range ids {
			raw, err := p.Client.DownloadRaw(ctx, user, id, p.MaxBytes)
			if err != nil {
				return "", ingested, err
			}
			if err := p.StoreMessage(ctx, id, raw); err != nil {
				return "", ingested, err
			}
			ingested++
		}
		if next == "" {
			break
		}
		pageToken = next
		if page == p.maxPages()-1 {
			return "", ingested, fmt.Errorf("gmailapi bootstrap exceeded %d pages in one pass", p.maxPages())
		}
	}
	state := strconv.FormatUint(histID, 10)
	if p.SaveCursor != nil {
		if err := p.SaveCursor(ctx, state); err != nil {
			return "", ingested, err
		}
	}
	return state, ingested, nil
}
