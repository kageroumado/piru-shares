package store

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	day  = int64(86400)
	idle = 30 * day
	// t0 is 2025-12-07 09:33:20 UTC, nine and a half hours into its day.
	t0 = int64(1_765_100_000)
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func blob(size int, fill byte) []byte {
	b := bytes.Repeat([]byte{fill}, size)
	b[0] = 0x01
	return b
}

func hash(fill byte) (h [32]byte) {
	for i := range h {
		h[i] = fill
	}
	return h
}

func changes(t *testing.T, s *Store) int64 {
	t.Helper()
	n, err := s.Changes()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFilesArePrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Create("AAAAAAAAAAAAAAAA", blob(4125, 1), hash(1), t0, t0+day, idle); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("data directory mode %v, %v; want 0700", info.Mode().Perm(), err)
	}
	for _, name := range []string{"shares.db", "shares.db-wal", "shares.db-shm"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v, want 0600", name, info.Mode().Perm())
		}
	}
}

func TestPragmas(t *testing.T) {
	s := open(t)
	for pragma, want := range map[string]string{
		"journal_mode": "wal", "auto_vacuum": "2", "secure_delete": "1", "synchronous": "1",
		"user_version": fmt.Sprint(schemaVersion),
	} {
		var got string
		if err := s.db.QueryRow("PRAGMA " + pragma).Scan(&got); err != nil || got != want {
			t.Errorf("PRAGMA %s = %q, %v; want %q", pragma, got, err, want)
		}
	}
}

// A data directory written by this release opens again with its rows, and one from a later
// release is refused.
func TestReopenAndNewerSchema(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Create("AAAAAAAAAAAAAAAA", blob(4125, 7), hash(1), t0, 0, idle); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	sh, ok, err := s.Get("AAAAAAAAAAAAAAAA", t0, idle)
	if err != nil || !ok || !bytes.Equal(sh.Blob, blob(4125, 7)) || !sh.Indefinite {
		t.Fatalf("after reopening: %+v, %v, %v", sh.Indefinite, ok, err)
	}
	if _, err := s.db.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion+1)); err != nil {
		t.Fatal(err)
	}
	s.Close()

	if s, err = Open(dir); err == nil {
		s.Close()
		t.Fatal("a database from a newer release was opened")
	} else if !strings.Contains(err.Error(), "newer") {
		t.Fatalf("the refusal does not say why: %v", err)
	}
}

func TestCreateGetUpdateDelete(t *testing.T) {
	s := open(t)
	id := "AAECAwQFBgcICQoL"
	if _, ok, err := s.Get(id, t0, idle); ok || err != nil {
		t.Fatalf("an id never created: %v, %v", ok, err)
	}
	if err := s.Create(id, blob(4125, 1), hash(1), t0, t0+3600, idle); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(id, blob(4125, 2), hash(2), t0+1, t0+3600, idle); !errors.Is(err, ErrExists) {
		t.Fatalf("a second create: %v, want ErrExists", err)
	}
	sh, ok, err := s.Get(id, t0+10, idle)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if !bytes.Equal(sh.Blob, blob(4125, 1)) || sh.UpdatedHour != HourOf(t0) || sh.ExpiresAt != t0+3600 || sh.Indefinite || sh.LastViewedDay != DayOf(t0) {
		t.Fatalf("read back %+v", sh)
	}
	meta, ok, err := s.Meta(id, t0+10, idle)
	if err != nil || !ok || meta.ManageHash != hash(1) || meta.Size != 4125 {
		t.Fatalf("meta %+v, %v, %v", meta, ok, err)
	}

	// Another token changes nothing.
	if _, ok, err := s.Update(id, hash(9), blob(16413, 3), t0+20, false, 0, idle); ok || err != nil {
		t.Fatalf("an update with another token: %v, %v", ok, err)
	}
	if ok, err := s.Delete(id, hash(9), t0+20, idle); ok || err != nil {
		t.Fatalf("a delete with another token: %v, %v", ok, err)
	}
	// The owner's update keeps the expiry unless it names one.
	if _, ok, err := s.Update(id, hash(1), blob(16413, 3), t0+20, false, 0, idle); !ok || err != nil {
		t.Fatalf("the owner's update: %v, %v", ok, err)
	}
	sh, _, _ = s.Get(id, t0+30, idle)
	if !bytes.Equal(sh.Blob, blob(16413, 3)) || sh.UpdatedHour != HourOf(t0+20) || sh.ExpiresAt != t0+3600 {
		t.Fatalf("after the update %d bytes, updated %d, expires %d", len(sh.Blob), sh.UpdatedHour, sh.ExpiresAt)
	}
	if meta, _, _ := s.Meta(id, t0+30, idle); meta.Size != 16413 {
		t.Fatalf("size after the update: %d", meta.Size)
	}
	if _, ok, err := s.Update(id, hash(1), blob(4125, 4), t0+40, true, 0, idle); !ok || err != nil {
		t.Fatalf("an update to idle-ended: %v, %v", ok, err)
	}
	if sh, _, _ = s.Get(id, t0+40, idle); !sh.Indefinite {
		t.Fatal("the share did not become idle-ended")
	}
	if _, ok, err := s.Update(id, hash(1), blob(4125, 5), t0+50, true, t0+7200, idle); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if sh, _, _ = s.Get(id, t0+50, idle); sh.Indefinite || sh.ExpiresAt != t0+7200 {
		t.Fatalf("after naming an expiry: %+v", sh.ExpiresAt)
	}

	if ok, err := s.Delete(id, hash(1), t0+60, idle); !ok || err != nil {
		t.Fatalf("the owner's delete: %v, %v", ok, err)
	}
	if _, ok, _ := s.Get(id, t0+60, idle); ok {
		t.Fatal("the share answers after its delete")
	}
	if ok, _ := s.Delete(id, hash(1), t0+60, idle); ok {
		t.Fatal("a second delete removed something")
	}
	if err := s.Create(id, blob(4125, 6), hash(6), t0+70, 0, idle); err != nil {
		t.Fatalf("a create over a deleted id: %v", err)
	}
}

// A share stops answering the second it ends, before the janitor has removed its row, and its
// id can then be created again.
func TestEndedSharesAreAbsent(t *testing.T) {
	s := open(t)
	timed, idler := "AAAAAAAAAAAAAAAA", "BBBBBBBBBBBBBBBB"
	if err := s.Create(timed, blob(4125, 1), hash(1), t0, t0+3600, idle); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(idler, blob(4125, 2), hash(2), t0, 0, idle); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Get(timed, t0+3599, idle); !ok {
		t.Fatal("gone a second before its expiry")
	}
	if _, ok, _ := s.Get(timed, t0+3600, idle); ok {
		t.Fatal("answers at its expiry")
	}
	// An idle-ended share lasts until idle seconds past the midnight that began its last day.
	end := DayOf(t0) + idle
	if _, ok, _ := s.Get(idler, end-1, idle); !ok {
		t.Fatal("gone a second before its idle end")
	}
	for name, try := range map[string]func() bool{
		"Get":    func() bool { _, ok, _ := s.Get(idler, end, idle); return ok },
		"Meta":   func() bool { _, ok, _ := s.Meta(idler, end, idle); return ok },
		"Update": func() bool { _, ok, _ := s.Update(idler, hash(2), blob(4125, 3), end, false, 0, idle); return ok },
		"Delete": func() bool { ok, _ := s.Delete(idler, hash(2), end, idle); return ok },
	} {
		if try() {
			t.Errorf("%s reached a share at its idle end", name)
		}
	}
	// Both rows are still in the file, and both ids can be taken again.
	if tot, _ := s.Totals(); tot.Shares != 2 {
		t.Fatalf("%d rows, want the two ended ones", tot.Shares)
	}
	if err := s.Create(timed, blob(4125, 4), hash(4), end, end+3600, idle); err != nil {
		t.Fatalf("a create over an expired row: %v", err)
	}
	if err := s.Create(idler, blob(4125, 5), hash(5), end, 0, idle); err != nil {
		t.Fatalf("a create over an idle-ended row: %v", err)
	}
	if m, ok, _ := s.Meta(idler, end, idle); !ok || m.ManageHash != hash(5) {
		t.Fatal("the new share does not carry the new token's hash")
	}
}

// A view moves the day forward once, and writes nothing on the same day or for a share with a
// fixed expiry.
func TestViewedWritesOncePerDay(t *testing.T) {
	s := open(t)
	idler, timed := "AAAAAAAAAAAAAAAA", "BBBBBBBBBBBBBBBB"
	_ = s.Create(idler, blob(4125, 1), hash(1), t0, 0, idle)
	_ = s.Create(timed, blob(4125, 2), hash(2), t0, t0+90*day, idle)
	before := changes(t, s)
	for i := 0; i < 5; i++ {
		if wrote, err := s.Viewed(idler, DayOf(t0)); wrote || err != nil {
			t.Fatalf("a view on the day of creation wrote: %v, %v", wrote, err)
		}
	}
	if got := changes(t, s); got != before {
		t.Fatalf("%d rows changed by views on the same day", got-before)
	}
	next := DayOf(t0) + day
	if wrote, err := s.Viewed(idler, next); !wrote || err != nil {
		t.Fatalf("the first view of the next day: %v, %v", wrote, err)
	}
	if wrote, _ := s.Viewed(idler, next); wrote {
		t.Fatal("a second view of the next day wrote")
	}
	if wrote, _ := s.Viewed(idler, DayOf(t0)); wrote {
		t.Fatal("a view dated earlier moved the day back")
	}
	if wrote, _ := s.Viewed(timed, next); wrote {
		t.Fatal("a view of a share with a fixed expiry wrote")
	}
	if got := changes(t, s); got != before+1 {
		t.Fatalf("%d rows changed, want 1", got-before)
	}
	if sh, _, _ := s.Get(idler, next, idle); sh.LastViewedDay != next {
		t.Fatalf("last viewed day %d, want %d", sh.LastViewedDay, next)
	}
	if sh, _, _ := s.Get(timed, next, idle); sh.LastViewedDay != DayOf(t0) {
		t.Fatal("a fixed-expiry share's day moved")
	}
	// The view pushed the idle end out by a day.
	if _, ok, _ := s.Get(idler, DayOf(t0)+idle, idle); !ok {
		t.Fatal("the view did not extend the share")
	}
	if _, ok, _ := s.Get(idler, next+idle, idle); ok {
		t.Fatal("the share outlived its extended idle end")
	}
}

// An owner's update counts as a view.
func TestUpdateRefreshesTheDay(t *testing.T) {
	s := open(t)
	id := "AAAAAAAAAAAAAAAA"
	_ = s.Create(id, blob(4125, 1), hash(1), t0, 0, idle)
	later := t0 + 20*day
	if _, ok, err := s.Update(id, hash(1), blob(4125, 2), later, false, 0, idle); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if sh, _, _ := s.Get(id, later, idle); sh.LastViewedDay != DayOf(later) {
		t.Fatalf("last viewed day %d after an update, want %d", sh.LastViewedDay, DayOf(later))
	}
	if _, ok, _ := s.Get(id, t0+40*day, idle); !ok {
		t.Fatal("the update did not extend the share")
	}
}

// Expire removes what has ended and nothing else, however many rows that is.
func TestExpire(t *testing.T) {
	s := open(t)
	n := 2*batchSize + 7
	for i := 0; i < n; i++ {
		if err := s.Create(fmt.Sprintf("timed-%010d", i), blob(4125, 1), hash(1), t0, t0+3600, idle); err != nil {
			t.Fatal(err)
		}
		if err := s.Create(fmt.Sprintf("idler-%010d", i), blob(4125, 2), hash(2), t0, 0, idle); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Create("keeps-timed-0000", blob(4125, 3), hash(3), t0, t0+90*day, idle)
	_ = s.Create("keeps-idler-0000", blob(4125, 4), hash(4), t0+10*day, 0, idle)

	if e, err := s.Expire(t0+3599, idle); err != nil || e.Timed+e.Idle != 0 {
		t.Fatalf("before anything ended: %+v, %v", e, err)
	}
	e, err := s.Expire(t0+3600, idle)
	if err != nil || e.Timed != int64(n) || e.Idle != 0 {
		t.Fatalf("at the expiry: %+v, %v; want %d timed", e, err, n)
	}
	e, err = s.Expire(DayOf(t0)+idle-1, idle)
	if err != nil || e.Idle != 0 {
		t.Fatalf("a second before the idle end: %+v, %v", e, err)
	}
	e, err = s.Expire(DayOf(t0)+idle, idle)
	if err != nil || e.Idle != int64(n) || e.Timed != 0 {
		t.Fatalf("at the idle end: %+v, %v; want %d idle", e, err, n)
	}
	tot, _ := s.Totals()
	if tot.Shares != 2 || tot.Indefinite != 1 {
		t.Fatalf("%d shares (%d idle-ended) left, want the two that have not ended", tot.Shares, tot.Indefinite)
	}
}

func TestHours(t *testing.T) {
	const hour = int64(1_798_380_000) // 2026-12-27 14:00:00 UTC
	if hour%3600 != 0 || DayOf(hour) != hour-14*3600 {
		t.Fatal("the test's hour is not 14:00:00 of its day")
	}
	for _, c := range []struct{ t, of, after int64 }{
		{hour, hour, hour},
		{hour + 1, hour, hour + 3600},
		{hour + 37*60 + 12, hour, hour + 3600},
		{hour + 3599, hour, hour + 3600},
		{hour + 3600, hour + 3600, hour + 3600},
	} {
		if got := HourOf(c.t); got != c.of {
			t.Errorf("HourOf(%d) = %d, want %d", c.t, got, c.of)
		}
		if got := HourAfter(c.t); got != c.after {
			t.Errorf("HourAfter(%d) = %d, want %d", c.t, got, c.after)
		}
	}
}

// Of the second a share is created or replaced, the row keeps the day and the hour.
func TestWriteTimesAreCoarse(t *testing.T) {
	s := open(t)
	const (
		midnight = int64(1_798_329_600)            // 2026-12-27 00:00:00 UTC
		made     = midnight + 14*3600 + 37*60 + 12 // 14:37:12
		replaced = midnight + 16*3600 + 5*60 + 59  // 16:05:59
	)
	id := "AAECAwQFBgcICQoL"
	if err := s.Create(id, blob(4125, 1), hash(1), made, HourAfter(made+day), idle); err != nil {
		t.Fatal(err)
	}
	row := func() (createdDay, updatedHour, lastViewedDay int64) {
		t.Helper()
		if err := s.db.QueryRow(`SELECT created_day, updated_hour, last_viewed_day FROM shares WHERE id = ?`, id).
			Scan(&createdDay, &updatedHour, &lastViewedDay); err != nil {
			t.Fatal(err)
		}
		return
	}
	if d, h, v := row(); d != midnight || h != midnight+14*3600 || v != midnight {
		t.Fatalf("after a create at 14:37:12: created_day %d, updated_hour %d, last_viewed_day %d", d, h, v)
	}
	if sh, _, _ := s.Get(id, made+1, idle); sh.UpdatedHour != midnight+14*3600 {
		t.Fatalf("read back as updated at %d, want 14:00:00", sh.UpdatedHour)
	}
	sh, ok, err := s.Update(id, hash(1), blob(4125, 2), replaced, false, 0, idle)
	if err != nil || !ok || sh.UpdatedHour != midnight+16*3600 {
		t.Fatalf("an update at 16:05:59: %+v, %v, %v", sh, ok, err)
	}
	if d, h, v := row(); d != midnight || h != midnight+16*3600 || v != midnight {
		t.Fatalf("after an update at 16:05:59: created_day %d, updated_hour %d, last_viewed_day %d", d, h, v)
	}

	// A share made in the day's last second belongs to that day, and the totals say days.
	late := "BBBBBBBBBBBBBBBB"
	if err := s.Create(late, blob(4125, 3), hash(3), midnight+3*day-1, 0, idle); err != nil {
		t.Fatal(err)
	}
	tot, err := s.Totals()
	if err != nil || tot.OldestDay != midnight || tot.NewestDay != midnight+2*day {
		t.Fatalf("totals: oldest %d, newest %d, %v", tot.OldestDay, tot.NewestDay, err)
	}
	// No column of any row holds the second of a write.
	rows, err := s.db.Query(`SELECT created_day % 86400, updated_hour % 3600, last_viewed_day % 86400 FROM shares`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var d, h, v int64
		if err := rows.Scan(&d, &h, &v); err != nil || d != 0 || h != 0 || v != 0 {
			t.Fatalf("a row holds a finer time: %d, %d, %d, %v", d, h, v, err)
		}
	}
}

// Deleting returns the file's pages: what a share held does not stay counted, or readable.
func TestDeletedBlobsLeaveTheFile(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	empty, _ := s.Used()
	marker := bytes.Repeat([]byte("piru-shares-marker-"), 3451)[:65565]
	marker[0] = 0x01
	for i := 0; i < 8; i++ {
		if err := s.Create(fmt.Sprintf("marked-%09d", i), marker, hash(1), t0, t0+60, idle); err != nil {
			t.Fatal(err)
		}
	}
	full, _ := s.Used()
	// A row keeps its first few KB in the table's own page, already counted, so a blob adds a
	// little under its length.
	if full-empty < 8*60000 {
		t.Fatalf("eight blobs took %d bytes of pages", full-empty)
	}
	if _, err := s.Expire(t0+60, idle); err != nil {
		t.Fatal(err)
	}
	if after, _ := s.Used(); after != empty {
		t.Fatalf("%d bytes still counted after the shares went, %d when empty", after, empty)
	}
	for _, name := range []string{fileName, fileName + "-wal"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("piru-shares-marker-")) {
			t.Fatalf("a deleted blob's bytes are still in %s after the janitor's pass", name)
		}
	}
}

// A share its owner deletes leaves the write-ahead log at the next janitor pass, though the pass
// itself removes nothing.
func TestARevokedBlobLeavesTheLogAtTheNextPass(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	marker := bytes.Repeat([]byte("piru-shares-revoked-"), 3300)[:65565]
	marker[0] = 0x01
	if err := s.Create("revokedrevoked00", marker, hash(1), t0, 0, idle); err != nil {
		t.Fatal(err)
	}
	if gone, err := s.Delete("revokedrevoked00", hash(1), t0, idle); err != nil || !gone {
		t.Fatalf("delete: %v, %v", gone, err)
	}
	wal := filepath.Join(dir, fileName+"-wal")
	if raw, _ := os.ReadFile(wal); !bytes.Contains(raw, []byte("piru-shares-revoked-")) {
		t.Skip("the log no longer held the blob before the pass; nothing to show")
	}
	if e, err := s.Expire(t0, idle); err != nil || e.Timed+e.Idle != 0 {
		t.Fatalf("expire: %+v, %v", e, err)
	}
	for _, name := range []string{fileName, fileName + "-wal"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("piru-shares-revoked-")) {
			t.Fatalf("a revoked blob's bytes are still in %s after the janitor's pass", name)
		}
	}
}

func TestTotals(t *testing.T) {
	s := open(t)
	if tot, err := s.Totals(); err != nil || tot.Shares != 0 || tot.OldestDay != 0 || tot.NewestDay != 0 || len(tot.BySize) != 0 {
		t.Fatalf("an empty store: %+v, %v", tot, err)
	}
	_ = s.Create("AAAAAAAAAAAAAAAA", blob(4125, 1), hash(1), t0, 0, idle)
	_ = s.Create("BBBBBBBBBBBBBBBB", blob(4125, 1), hash(1), t0+2*day, t0+9*day, idle)
	_ = s.Create("CCCCCCCCCCCCCCCC", blob(65565, 1), hash(1), t0+5*day, 0, idle)
	tot, err := s.Totals()
	if err != nil {
		t.Fatal(err)
	}
	if tot.Shares != 3 || tot.Indefinite != 2 || tot.Bytes != 2*4125+65565 {
		t.Errorf("totals %+v", tot)
	}
	if tot.BySize[4125] != 2 || tot.BySize[65565] != 1 || len(tot.BySize) != 2 {
		t.Errorf("by size %v", tot.BySize)
	}
	if tot.OldestDay != DayOf(t0) || tot.NewestDay != DayOf(t0+5*day) || tot.OldestDay%day != 0 {
		t.Errorf("oldest %d, newest %d", tot.OldestDay, tot.NewestDay)
	}
}

func TestRemove(t *testing.T) {
	s := open(t)
	_ = s.Create("AAAAAAAAAAAAAAAA", blob(4125, 1), hash(1), t0, t0+60, idle)
	if was, err := s.Remove("BBBBBBBBBBBBBBBB", t0, idle); was || err != nil {
		t.Fatalf("removing an id that is not there: %v, %v", was, err)
	}
	if was, err := s.Remove("AAAAAAAAAAAAAAAA", t0, idle); !was || err != nil {
		t.Fatalf("removing a live share: %v, %v", was, err)
	}
	if _, ok, _ := s.Get("AAAAAAAAAAAAAAAA", t0, idle); ok {
		t.Fatal("the share answers after its removal")
	}
	_ = s.Create("CCCCCCCCCCCCCCCC", blob(4125, 1), hash(1), t0, t0+60, idle)
	if was, _ := s.Remove("CCCCCCCCCCCCCCCC", t0+60, idle); was {
		t.Fatal("removing an ended share reported a live one")
	}
	if tot, _ := s.Totals(); tot.Shares != 0 {
		t.Fatalf("%d rows left", tot.Shares)
	}
}

// The columns a request is checked against sit before the blob, so reading them never walks a
// blob's pages.
func TestBlobIsTheLastColumn(t *testing.T) {
	s := open(t)
	rows, err := s.db.Query(`SELECT name FROM pragma_table_info('shares') ORDER BY cid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	want := "id size_bytes manage_hash created_day updated_hour expires_at last_viewed_day blob"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("columns %q, want %q", got, want)
	}
	var plan string
	for _, q := range []string{
		`EXPLAIN QUERY PLAN SELECT rowid FROM shares WHERE expires_at IS NOT NULL AND expires_at <= 1`,
		`EXPLAIN QUERY PLAN SELECT rowid FROM shares WHERE expires_at IS NULL AND last_viewed_day <= 1`,
	} {
		var a, b, c sql.NullInt64
		if err := s.db.QueryRow(q).Scan(&a, &b, &c, &plan); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plan, "idx_shares_") {
			t.Errorf("the janitor's query scans the table: %s", plan)
		}
	}
}
