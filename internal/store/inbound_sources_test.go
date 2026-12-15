package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func createLeaseSource(t *testing.T, s *store.Store) (string, store.InboundSource) {
	t.Helper()
	ctx := context.Background()
	project, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	src, err := s.CreateInboundSource(ctx, store.InboundSource{
		ProjectID: project.ID, Name: "mailbox", Type: store.InboundSourceIMAP, Enabled: true,
		CredentialsEncrypted: []byte("sealed-original"),
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	return project.ID, src
}

// An expired lease fences both renewal and the rotated-refresh write:
// expiry alone (same owner, same generation) must be enough, because
// a paused replica can wake after its TTL with both still matching.
func TestIMAPLeaseExpiredCannotRenewOrWriteRotatedRefresh(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID, src := createLeaseSource(t, s)

	gen, ok, err := s.AcquireIMAPLease(ctx, src.ID, "owner-a", time.Minute)
	if err != nil || !ok {
		t.Fatalf("acquire ok=%v err=%v", ok, err)
	}
	fresh, err := s.GetInboundSource(ctx, projectID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE inbound_sources SET lease_until = now() - interval '1 second' WHERE id = $1`, src.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.RenewIMAPLease(ctx, src.ID, "owner-a", gen, time.Minute); err != nil || ok {
		t.Fatalf("renew expired lease ok=%v err=%v, want fenced out", ok, err)
	}
	updated, err := s.UpdateIMAPRefreshTokenFenced(ctx, src.ID, "owner-a", gen, fresh.CredVersion, []byte("stale-rotated"))
	if err != nil || updated {
		t.Fatalf("fenced write on expired lease updated=%v err=%v, want fenced out", updated, err)
	}
	after, err := s.GetInboundSource(ctx, projectID, src.ID)
	if err != nil || string(after.CredentialsEncrypted) != "sealed-original" {
		t.Fatalf("expired-lease write landed: %q err=%v", after.CredentialsEncrypted, err)
	}

	// Takeover: the old owner stays fenced even with a current version.
	gen2, ok, err := s.AcquireIMAPLease(ctx, src.ID, "owner-b", time.Minute)
	if err != nil || !ok {
		t.Fatalf("takeover acquire ok=%v err=%v", ok, err)
	}
	updated, err = s.UpdateIMAPRefreshTokenFenced(ctx, src.ID, "owner-a", gen2, after.CredVersion, []byte("stale-rotated"))
	if err != nil || updated {
		t.Fatalf("wrong-owner fenced write updated=%v err=%v, want fenced out", updated, err)
	}
	updated, err = s.UpdateIMAPRefreshTokenFenced(ctx, src.ID, "owner-b", gen2, after.CredVersion, []byte("sealed-rotated"))
	if err != nil || !updated {
		t.Fatalf("holder fenced write updated=%v err=%v, want landed", updated, err)
	}

	// Expiry fences the new holder too, generation and version intact.
	cur, err := s.GetInboundSource(ctx, projectID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE inbound_sources SET lease_until = now() - interval '1 second' WHERE id = $1`, src.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.RenewIMAPLease(ctx, src.ID, "owner-b", gen2, time.Minute); err != nil || ok {
		t.Fatalf("renew after expiry ok=%v err=%v, want fenced out", ok, err)
	}
	updated, err = s.UpdateIMAPRefreshTokenFenced(ctx, src.ID, "owner-b", gen2, cur.CredVersion, []byte("stale-rotated"))
	if err != nil || updated {
		t.Fatalf("fenced write after expiry updated=%v err=%v, want fenced out", updated, err)
	}
	final, err := s.GetInboundSource(ctx, projectID, src.ID)
	if err != nil || string(final.CredentialsEncrypted) != "sealed-rotated" {
		t.Fatalf("post-expiry write landed: %q err=%v", final.CredentialsEncrypted, err)
	}
}

// A credentials-free update leaves the blob and cred_version untouched
// (a name-only PATCH can never clobber a rotated refresh token), a
// credential update fences on the version the caller read, and a
// retry against the fresh version lands cleanly.
func TestInboundSourceUpdateWithoutCredentialsLeavesCredsAndVersion(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	projectID, src := createLeaseSource(t, s)

	fresh, err := s.GetInboundSource(ctx, projectID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	renamed := fresh
	renamed.Name = "renamed"
	renamed.CredentialsEncrypted = []byte("must-not-be-written")
	out, err := s.UpdateInboundSourceWithOptions(ctx, projectID, renamed, store.EventActor{}, store.UpdateInboundSourceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Name != "renamed" || out.CredVersion != fresh.CredVersion {
		t.Fatalf("name-only update = %+v, want renamed at cred_version %d", out, fresh.CredVersion)
	}
	stored, err := s.GetInboundSource(ctx, projectID, src.ID)
	if err != nil || string(stored.CredentialsEncrypted) != "sealed-original" || stored.CredVersion != fresh.CredVersion {
		t.Fatalf("name-only update touched credentials/version: %q v%d err=%v", stored.CredentialsEncrypted, stored.CredVersion, err)
	}

	// Credential update at the read version lands and bumps it.
	rotated := stored
	rotated.CredentialsEncrypted = []byte("sealed-rotated")
	out, err = s.UpdateInboundSourceWithOptions(ctx, projectID, rotated, store.EventActor{}, store.UpdateInboundSourceOptions{
		UpdateCredentials:   true,
		ExpectedCredVersion: stored.CredVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.CredVersion != stored.CredVersion+1 || string(out.CredentialsEncrypted) != "sealed-rotated" {
		t.Fatalf("credential update = %+v", out)
	}

	// The same write at the now-stale version conflicts instead of
	// clobbering the rotated credentials.
	stale := out
	stale.CredentialsEncrypted = []byte("sealed-stale-clobber")
	if _, err := s.UpdateInboundSourceWithOptions(ctx, projectID, stale, store.EventActor{}, store.UpdateInboundSourceOptions{
		UpdateCredentials:   true,
		ExpectedCredVersion: stored.CredVersion,
	}); !errors.Is(err, store.ErrCredConflict) {
		t.Fatalf("stale credential update err = %v, want ErrCredConflict", err)
	}
	cur, err := s.GetInboundSource(ctx, projectID, src.ID)
	if err != nil || string(cur.CredentialsEncrypted) != "sealed-rotated" {
		t.Fatalf("stale write clobbered rotated credentials: %q err=%v", cur.CredentialsEncrypted, err)
	}

	// The retry a handler performs after ErrCredConflict — re-read,
	// then write against the fresh version — lands cleanly.
	retry := cur
	retry.CredentialsEncrypted = []byte("sealed-after-retry")
	out, err = s.UpdateInboundSourceWithOptions(ctx, projectID, retry, store.EventActor{}, store.UpdateInboundSourceOptions{
		UpdateCredentials:   true,
		ExpectedCredVersion: cur.CredVersion,
	})
	if err != nil || out.CredVersion != cur.CredVersion+1 || string(out.CredentialsEncrypted) != "sealed-after-retry" {
		t.Fatalf("retry update = %+v err=%v", out, err)
	}

	// A credential update against a missing row is ErrNotFound, not a
	// conflict.
	ghost := cur
	ghost.ID = "src_doesnotexist"
	if _, err := s.UpdateInboundSourceWithOptions(ctx, projectID, ghost, store.EventActor{}, store.UpdateInboundSourceOptions{
		UpdateCredentials:   true,
		ExpectedCredVersion: cur.CredVersion,
	}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing-row credential update err = %v, want ErrNotFound", err)
	}
}
