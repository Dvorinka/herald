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

// PatchInboundSource serialises concurrent updates under the row
// lock: a credential update that starts while a host-only patch is
// mid-transaction waits, then merges onto the fresh row (seeing the
// new host) instead of reverting it with a stale read. A name-only
// patch via PatchInboundSource leaves the credential blob and
// cred_version byte-identical.
func TestInboundSourcePatchSerializesConcurrentUpdates(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	projectID, src := createLeaseSource(t, s)
	before, err := s.GetInboundSource(ctx, projectID, src.ID)
	if err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	hostDone := make(chan error, 1)
	go func() {
		_, err := s.PatchInboundSource(ctx, projectID, src.ID, store.EventActor{}, func(cur store.InboundSource) (store.InboundSource, bool, error) {
			host := "imap2.example.com"
			cur.Host = &host
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
			return cur, false, nil
		})
		hostDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("host patch never entered its transaction")
	}

	hostSeen := make(chan string, 1)
	credDone := make(chan error, 1)
	go func() {
		_, err := s.PatchInboundSource(ctx, projectID, src.ID, store.EventActor{}, func(cur store.InboundSource) (store.InboundSource, bool, error) {
			host := ""
			if cur.Host != nil {
				host = *cur.Host
			}
			select {
			case hostSeen <- host:
			default:
			}
			cur.CredentialsEncrypted = []byte("sealed-rotated")
			return cur, true, nil
		})
		credDone <- err
	}()
	// The credential patch must still be waiting on the row lock:
	// its mutate (which runs on the locked fresh row) cannot have
	// run while the host patch holds the transaction open.
	time.Sleep(300 * time.Millisecond)
	select {
	case host := <-hostSeen:
		t.Fatalf("credential mutate ran before the host patch committed (saw host %q)", host)
	default:
	}
	close(release)
	if err := <-hostDone; err != nil {
		t.Fatalf("host patch: %v", err)
	}
	select {
	case host := <-hostSeen:
		if host != "imap2.example.com" {
			t.Fatalf("credential patch saw host %q, want the host patch's fresh row", host)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("credential patch never ran after the host patch committed")
	}
	if err := <-credDone; err != nil {
		t.Fatalf("credential patch: %v", err)
	}

	after, err := s.GetInboundSource(ctx, projectID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Host == nil || *after.Host != "imap2.example.com" {
		t.Fatalf("host after serialised patches = %v, want imap2.example.com (credential patch reverted it)", after.Host)
	}
	if string(after.CredentialsEncrypted) != "sealed-rotated" {
		t.Fatalf("credentials after serialised patches = %q, want the rotated blob", after.CredentialsEncrypted)
	}
	if after.CredVersion != before.CredVersion+1 {
		t.Fatalf("cred_version = %d, want %d (only the credential patch bumps it)", after.CredVersion, before.CredVersion+1)
	}

	// Name-only via PatchInboundSource: the blob and version stay
	// byte-identical even though mutate carries a garbage blob.
	renamed, err := s.PatchInboundSource(ctx, projectID, src.ID, store.EventActor{}, func(cur store.InboundSource) (store.InboundSource, bool, error) {
		cur.Name = "renamed"
		cur.CredentialsEncrypted = []byte("must-not-be-written")
		return cur, false, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Name != "renamed" || renamed.CredVersion != after.CredVersion || string(renamed.CredentialsEncrypted) != string(after.CredentialsEncrypted) {
		t.Fatalf("name-only patch = %+v, want renamed with untouched credentials at cred_version %d", renamed, after.CredVersion)
	}
	stored, err := s.GetInboundSource(ctx, projectID, src.ID)
	if err != nil || string(stored.CredentialsEncrypted) != "sealed-rotated" || stored.CredVersion != after.CredVersion {
		t.Fatalf("name-only patch touched credentials/version: %q v%d err=%v", stored.CredentialsEncrypted, stored.CredVersion, err)
	}

	// Missing rows are ErrNotFound, and a mutate error rolls back
	// without writing.
	if _, err := s.PatchInboundSource(ctx, projectID, "src_doesnotexist", store.EventActor{}, func(cur store.InboundSource) (store.InboundSource, bool, error) {
		return cur, false, nil
	}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("patch missing row err = %v, want ErrNotFound", err)
	}
	mutateErr := errors.New("mutate failed (test)")
	if _, err := s.PatchInboundSource(ctx, projectID, src.ID, store.EventActor{}, func(cur store.InboundSource) (store.InboundSource, bool, error) {
		cur.Name = "must-not-land"
		return cur, false, mutateErr
	}); !errors.Is(err, mutateErr) {
		t.Fatalf("patch mutate err = %v, want the mutate error", err)
	}
	stored, err = s.GetInboundSource(ctx, projectID, src.ID)
	if err != nil || stored.Name != "renamed" {
		t.Fatalf("failed mutate landed anyway: %+v err=%v", stored, err)
	}
}
