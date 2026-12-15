package graphmail

import (
	"context"
	"fmt"
)

// Poller delta-syncs one Graph mailbox with a store-before-cursor
// guarantee: the delta token is saved only after a complete pass
// (every page's messages downloaded and handed to StoreMessage).
// A mid-pass failure leaves the cursor untouched, so the next pass
// replays the same delta; the store dedupes by content hash.
type Poller struct {
	Client       *Client
	User         string // mailbox user id or UPN; "me" when empty
	MaxBytes     int64
	MaxPages     int
	StoreMessage func(ctx context.Context, id string, raw []byte) error
	SaveCursor   func(ctx context.Context, state string) error
}

// SyncOnce runs one delta pass from cursor (a $deltatoken, empty
// for initial enumeration) and returns the new cursor, the number
// of messages ingested, and any error. On error the returned
// cursor is the incoming one (nothing was saved for this pass).
func (p *Poller) SyncOnce(ctx context.Context, cursor string) (string, int, error) {
	if p.StoreMessage == nil {
		return cursor, 0, fmt.Errorf("graphmail poller needs a StoreMessage callback")
	}
	if p.Client == nil {
		return cursor, 0, fmt.Errorf("graphmail poller needs a client")
	}
	user := p.User
	if user == "" {
		user = "me"
	}
	maxPages := p.MaxPages
	if maxPages <= 0 {
		maxPages = 10
	}
	ingested := 0
	nextURL := ""
	for page := 0; page < maxPages; page++ {
		res, err := p.Client.DeltaPage(ctx, user, cursor, nextURL)
		if err != nil {
			return cursor, ingested, err
		}
		for _, id := range res.IDs {
			raw, err := p.Client.DownloadRaw(ctx, user, id, p.MaxBytes)
			if err != nil {
				return cursor, ingested, err
			}
			if err := p.StoreMessage(ctx, id, raw); err != nil {
				return cursor, ingested, err
			}
			ingested++
		}
		if res.DeltaLink != "" {
			tok, err := DeltaToken(res.DeltaLink)
			if err != nil {
				return cursor, ingested, err
			}
			if p.SaveCursor != nil {
				if err := p.SaveCursor(ctx, tok); err != nil {
					return cursor, ingested, err
				}
			}
			return tok, ingested, nil
		}
		if res.NextLink == "" {
			return cursor, ingested, fmt.Errorf("graphmail delta page has neither nextLink nor deltaLink")
		}
		nextURL = res.NextLink
	}
	return cursor, ingested, fmt.Errorf("graphmail delta exceeded %d pages in one pass", maxPages)
}
