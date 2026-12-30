// Package store keeps the share server's state in one SQLite file: one row per share, holding
// its sealed blob, the hash of its manage token and when it ends.
//
// Every method runs on a single connection, so each call is serialized with every other and a
// transaction never waits on a sibling. Times are unix seconds supplied by the caller, which is
// how tests drive expiry with a fake clock.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // pure-Go driver, registered as "sqlite"
)

// Store is the share server's persistent state.
type Store struct {
	db *sql.DB
}

// A share ends in one of two ways. With expires_at set it ends at that second. With expires_at
// NULL it ends once nobody has opened it for the idle time: last_viewed_day is the midnight
// (UTC) that began the day it was last opened or updated, and no finer time of a view is kept.
//
// The times of a write are kept coarsely: the day a share was made and the hour its blob was
// last replaced. The sealed session says when it was published to the hour, and the row says
// no more than that. The server gives expires_at as a whole hour for the same reason
// (HourAfter).
//
// The blob is the last column: SQLite lays a row's columns out in order and spills a long row
// into a chain of overflow pages, so a column behind the blob could be read only by walking the
// whole chain.
const schema = `
CREATE TABLE shares (
	id              TEXT PRIMARY KEY,   -- 16 base64url characters
	size_bytes      INTEGER NOT NULL,   -- the blob's length
	manage_hash     BLOB NOT NULL,      -- SHA-256 of the manage token, 32 bytes
	created_day     INTEGER NOT NULL,   -- unix seconds of a UTC midnight
	updated_hour    INTEGER NOT NULL,   -- unix seconds of a whole UTC hour
	expires_at      INTEGER,            -- unix seconds; NULL for a share that ends when idle
	last_viewed_day INTEGER NOT NULL,   -- unix seconds of a UTC midnight
	blob            BLOB NOT NULL       -- the wire blob: version, nonce, ciphertext, tag
);
CREATE INDEX idx_shares_expires ON shares(expires_at) WHERE expires_at IS NOT NULL;
CREATE INDEX idx_shares_idle ON shares(last_viewed_day) WHERE expires_at IS NULL;
`

// schemaVersion is stored in PRAGMA user_version once the file has the current schema.
const schemaVersion = 1

// walLimit is what a checkpointed WAL file is truncated back to.
const walLimit = 16 << 20

// fileName is the database's name inside the data directory.
const fileName = "shares.db"

// Open opens (creating if needed) shares.db inside dir. The directory is created with mode 0700
// and the database with mode 0600; the write-ahead log and its index take the database's mode.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("store: data dir: %w", err)
	}
	path := filepath.Join(dir, fileName)
	// Created here, and empty, so the file never exists with the mode SQLite would give it.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("store: create: %w", err)
	}
	f.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, fmt.Errorf("store: chmod: %w", err)
	}
	// secure_delete zeroes freed pages, so a deleted or expired blob does not linger in the file.
	// auto_vacuum must come before anything creates a table, or SQLite ignores it until a VACUUM.
	dsn := "file:" + path +
		"?_pragma=auto_vacuum(INCREMENTAL)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_pragma=busy_timeout(5000)" +
		"&_pragma=secure_delete(1)" +
		"&_pragma=journal_size_limit(" + fmt.Sprint(walLimit) + ")" +
		"&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: schema: %w", err)
	}
	return s, nil
}

// migrate brings the file to schemaVersion in one transaction. A file written by a later
// release is refused: this one does not know what its rows mean.
func (s *Store) migrate() error {
	return s.tx(func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
			return err
		}
		if version > schemaVersion {
			return fmt.Errorf("the database has schema version %d and this release knows up to %d: it was written by a newer piru-shares", version, schemaVersion)
		}
		if version < 1 {
			if _, err := tx.Exec(schema); err != nil {
				return err
			}
		}
		_, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion))
		return err
	})
}

// Close checkpoints and closes the database.
func (s *Store) Close() error {
	_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	return s.db.Close()
}

func (s *Store) tx(fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Used is the bytes of database pages holding data: the file's size less its free pages.
func (s *Store) Used() (int64, error) {
	var n int64
	err := s.db.QueryRow(`SELECT (p.page_count - f.freelist_count) * z.page_size
		FROM pragma_page_count() AS p, pragma_freelist_count() AS f, pragma_page_size() AS z`).Scan(&n)
	return n, err
}

// Changes counts the rows this process has inserted, updated or deleted since it opened the
// file. Tests use it to show that a request wrote nothing.
func (s *Store) Changes() (int64, error) {
	var n int64
	err := s.db.QueryRow(`SELECT total_changes()`).Scan(&n)
	return n, err
}

// live is the condition under which a share still answers at second now, given the idle time.
// Its three placeholders are idle, now, now.
const live = `((expires_at IS NULL AND last_viewed_day + ? > ?) OR expires_at > ?)`

// ended is the opposite of live, with the same placeholders.
const ended = `((expires_at IS NULL AND last_viewed_day + ? <= ?) OR expires_at <= ?)`

// Share is one share as a reader gets it.
type Share struct {
	Blob          []byte
	UpdatedHour   int64 // the whole hour (UTC) in which the blob was last written
	ExpiresAt     int64 // meaningful when Indefinite is false
	Indefinite    bool  // ends when idle
	LastViewedDay int64
}

// Meta is what an owner's request is checked against before its body is read.
type Meta struct {
	ManageHash [32]byte
	Size       int64
}

// ErrExists reports a create for an id that is taken.
var ErrExists = errors.New("store: id exists")

// DayOf is the midnight (UTC) that began the day of second t.
func DayOf(t int64) int64 { return t - t%86400 }

// HourOf is the whole hour (UTC) that second t falls in.
func HourOf(t int64) int64 { return t - t%3600 }

// HourAfter is the first whole hour (UTC) at or after second t. A share whose end is rounded
// up to it lives its whole lifetime, and its end says when it was written to the hour.
func HourAfter(t int64) int64 { return HourOf(t + 3599) }

// Create stores a new share written at second now, of which the row keeps the day and the
// hour. expires is the second it ends, or 0 for one that ends once idle for idle seconds. A row
// for the same id that has ended and still awaits the janitor is replaced; a live one gives
// ErrExists.
func (s *Store) Create(id string, blob []byte, manageHash [32]byte, now, expires, idle int64) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM shares WHERE id = ? AND `+ended, id, idle, now, now); err != nil {
			return err
		}
		res, err := tx.Exec(`INSERT INTO shares
			(id, blob, size_bytes, manage_hash, created_day, updated_hour, expires_at, last_viewed_day)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			id, blob, len(blob), manageHash[:], DayOf(now), HourOf(now), nullable(expires), DayOf(now))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrExists
		}
		return nil
	})
}

func nullable(expires int64) any {
	if expires == 0 {
		return nil
	}
	return expires
}

// Get reads a live share. A share that has ended is absent whether or not the janitor has
// removed its row.
func (s *Store) Get(id string, now, idle int64) (Share, bool, error) {
	var sh Share
	var expires sql.NullInt64
	err := s.db.QueryRow(`SELECT blob, updated_hour, expires_at, last_viewed_day FROM shares
		WHERE id = ? AND `+live, id, idle, now, now).Scan(&sh.Blob, &sh.UpdatedHour, &expires, &sh.LastViewedDay)
	if errors.Is(err, sql.ErrNoRows) {
		return Share{}, false, nil
	}
	if err != nil {
		return Share{}, false, err
	}
	sh.ExpiresAt, sh.Indefinite = expires.Int64, !expires.Valid
	return sh, true, nil
}

// Meta reads a live share's manage hash and size without its blob.
func (s *Store) Meta(id string, now, idle int64) (Meta, bool, error) {
	var m Meta
	var hash []byte
	err := s.db.QueryRow(`SELECT manage_hash, size_bytes FROM shares WHERE id = ? AND `+live,
		id, idle, now, now).Scan(&hash, &m.Size)
	if errors.Is(err, sql.ErrNoRows) {
		return Meta{}, false, nil
	}
	if err != nil {
		return Meta{}, false, err
	}
	if len(hash) != len(m.ManageHash) {
		return Meta{}, false, fmt.Errorf("store: a manage hash of %d bytes", len(hash))
	}
	copy(m.ManageHash[:], hash)
	return m, true, nil
}

// Viewed records that an idle-ended share was opened on day (a UTC midnight). It writes only
// when the row holds an earlier day, so a share costs at most one write a day however often it
// is opened, and it reports whether it wrote.
func (s *Store) Viewed(id string, day int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE shares SET last_viewed_day = ?
		WHERE id = ? AND expires_at IS NULL AND last_viewed_day < ?`, day, id, day)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Update replaces a live share's blob for the holder of manageHash and counts as a view. Of
// the second it happens, now, the row keeps the hour. With
// setExpiry the share's end becomes expires (0 for idle-ended); without, it stays what it was.
// It returns the share as it now is, without its blob, and false when no live share has this id
// and hash.
func (s *Store) Update(id string, manageHash [32]byte, blob []byte, now int64, setExpiry bool, expires, idle int64) (Share, bool, error) {
	set, args := ``, []any{blob, len(blob), HourOf(now), DayOf(now)}
	if setExpiry {
		set, args = `, expires_at = ?`, append(args, nullable(expires))
	}
	args = append(args, id, manageHash[:], idle, now, now)
	sh := Share{UpdatedHour: HourOf(now), LastViewedDay: DayOf(now)}
	var end sql.NullInt64
	err := s.db.QueryRow(`UPDATE shares SET blob = ?, size_bytes = ?, updated_hour = ?, last_viewed_day = ?`+set+`
		WHERE id = ? AND manage_hash = ? AND `+live+` RETURNING expires_at`, args...).Scan(&end)
	if errors.Is(err, sql.ErrNoRows) {
		return Share{}, false, nil
	}
	if err != nil {
		return Share{}, false, err
	}
	sh.ExpiresAt, sh.Indefinite = end.Int64, !end.Valid
	return sh, true, nil
}

// Delete removes a live share for the holder of manageHash, reporting whether one went.
func (s *Store) Delete(id string, manageHash [32]byte, now, idle int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM shares WHERE id = ? AND manage_hash = ? AND `+live,
		id, manageHash[:], idle, now, now)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Remove deletes the row for id whoever holds its token, reporting whether a live share went.
// It is the operator's takedown.
func (s *Store) Remove(id string, now, idle int64) (bool, error) {
	var wasLive bool
	err := s.tx(func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT COUNT(*) > 0 FROM shares WHERE id = ? AND `+live,
			id, idle, now, now).Scan(&wasLive); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM shares WHERE id = ?`, id)
		return err
	})
	return wasLive, err
}

// batchSize bounds the rows one janitor transaction deletes. With secure_delete zeroing each
// freed page, 64 of the largest blobs is about 4 MiB of writes per transaction.
const batchSize = 64

// vacuumPages bounds how many free pages one Expire pass hands back to the file system.
const vacuumPages = 4096

// Expired counts what one Expire pass removed.
type Expired struct {
	Timed int64 // shares past their expiry
	Idle  int64 // idle-ended shares nobody opened for the idle time
}

// Expire deletes the shares that have ended, in transactions of at most batchSize rows so the
// pass never holds the connection for long, returns up to vacuumPages free pages to the file
// system, and empties the write-ahead log.
//
// The log holds the page images of every write since the last checkpoint, a deleted blob's
// among them, and a checkpoint alone leaves its bytes in place for later writes to overwrite.
// Truncating it is what takes a blob deleted since the previous pass, by its owner, the operator
// or its end, off the disk.
//
// The log is truncated whatever came before it: a blob its owner deleted since the last pass
// leaves the disk even when this pass's own deletes fail.
func (s *Store) Expire(now, idle int64) (Expired, error) {
	var e Expired
	err := s.expire(&e, now, idle)
	return e, errors.Join(err, s.truncateLog())
}

func (s *Store) expire(e *Expired, now, idle int64) error {
	var err error
	if e.Timed, err = s.deleteBatched(`expires_at IS NOT NULL AND expires_at <= ?`, now); err != nil {
		return err
	}
	if e.Idle, err = s.deleteBatched(`expires_at IS NULL AND last_viewed_day <= ?`, now-idle); err != nil {
		return err
	}
	_, err = s.db.Exec(fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, vacuumPages))
	return err
}

// truncateLog checkpoints the write-ahead log into the database and truncates it to nothing.
// Every call runs on the one connection, so no reader holds the log open.
func (s *Store) truncateLog() error {
	var busy, frames, checkpointed int
	if err := s.db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &checkpointed); err != nil {
		return err
	}
	if busy != 0 {
		return errors.New("store: the write-ahead log could not be checkpointed")
	}
	return nil
}

// deleteBatched deletes the shares matching where in transactions of at most batchSize,
// releasing the connection between them, and returns how many went.
func (s *Store) deleteBatched(where string, args ...any) (int64, error) {
	var total int64
	for {
		res, err := s.db.Exec(`DELETE FROM shares WHERE rowid IN (SELECT rowid FROM shares WHERE `+where+
			fmt.Sprintf(` LIMIT %d)`, batchSize), args...)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < batchSize {
			return total, nil
		}
	}
}

// Totals are aggregate counts: nothing in them names a share.
type Totals struct {
	Shares     int64 // rows, those that ended and await the janitor included
	Indefinite int64 // of them, idle-ended
	Bytes      int64 // the blobs' lengths, summed
	// BySize counts shares per blob length.
	BySize map[int64]int64
	// OldestDay and NewestDay are the UTC midnights of the earliest and latest creation, which
	// is as fine as a row records it; both are 0 when there is no share.
	OldestDay, NewestDay int64
}

// Totals counts what the store holds, from the columns beside the blobs.
func (s *Store) Totals() (Totals, error) {
	t := Totals{BySize: map[int64]int64{}}
	var oldest, newest sql.NullInt64
	err := s.db.QueryRow(`SELECT COUNT(*), COUNT(*) FILTER (WHERE expires_at IS NULL),
		COALESCE(SUM(size_bytes), 0), MIN(created_day), MAX(created_day) FROM shares`).
		Scan(&t.Shares, &t.Indefinite, &t.Bytes, &oldest, &newest)
	if err != nil {
		return t, err
	}
	if oldest.Valid {
		t.OldestDay, t.NewestDay = oldest.Int64, newest.Int64
	}
	rows, err := s.db.Query(`SELECT size_bytes, COUNT(*) FROM shares GROUP BY size_bytes`)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var size, n int64
		if err := rows.Scan(&size, &n); err != nil {
			return t, err
		}
		t.BySize[size] = n
	}
	return t, rows.Err()
}
