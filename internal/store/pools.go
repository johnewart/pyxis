package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	gormsqlite "gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/plugin/dbresolver"
)

// WriterHoldFunc receives how long a transaction held the single writer and
// the code that opened it (file:line). Every other write waited behind it.
type WriterHoldFunc func(held time.Duration, caller string)

var writerHoldHook atomic.Pointer[WriterHoldFunc]

// SetWriterHoldHook sets the function told about every transaction's hold of
// the writer (nil: none). The host decides what to do with it - konstructd
// records it in its SQL metrics. It must be cheap: it runs on every commit.
func SetWriterHoldHook(fn WriterHoldFunc) {
	if fn == nil {
		writerHoldHook.Store(nil)
		return
	}
	writerHoldHook.Store(&fn)
}

// writerTx is a transaction on the writer: *sql.Tx, plus when it took the
// writer and who opened it, so its hold can be reported when it ends.
type writerTx struct {
	*sql.Tx
	start  time.Time
	caller string
	once   sync.Once
}

var (
	_ gorm.ConnPool         = (*writerTx)(nil)
	_ gorm.TxCommitter      = (*writerTx)(nil)
	_ gorm.ConnPoolBeginner = (*writerPool)(nil)
)

func (t *writerTx) Commit() error {
	err := t.Tx.Commit()
	t.released()
	return err
}

func (t *writerTx) Rollback() error {
	err := t.Tx.Rollback()
	t.released()
	return err
}

func (t *writerTx) released() {
	t.once.Do(func() {
		if fn := writerHoldHook.Load(); fn != nil {
			(*fn)(time.Since(t.start), t.caller)
		}
	})
}

// A file database gets ONE writer connection and a separate read-only pool.
//
// With one pool of 16 connections that all began transactions IMMEDIATE, a
// write waited inside SQLite's busy handler (up to busy_timeout) while
// holding a pooled connection, so a burst of writes - session events stream
// constantly - filled the pool, and a session insert or a plain read waited
// seconds for a connection (an 8 s INSERT INTO llmd_sessions was seen).
// Now writers queue in Go for the single writer connection, and reads go to
// their own pool, which in WAL mode never waits for the writer.
//
// Consequence for callers: inside db.Transaction(func(tx){...}) every
// statement MUST use tx. A write, raw SQL or nested Transaction on the outer
// handle waits for the connection the transaction holds; writerPool turns
// that deadlock into ErrWriterWait after writerWaitLimit instead of a hang.
// Every Transaction in this package was audited for it when the split was
// made; keep it so.

// ErrWriterWait: the single writer connection could not be had within
// writerWaitLimit. The usual cause is a statement on the outer handle from
// inside a db.Transaction callback.
var ErrWriterWait = errors.New("store: timed out waiting for the writer connection " +
	"(inside db.Transaction, use tx, not the outer handle)")

// writerWaitLimit bounds how long anything waits for the writer. It equals
// the busy timeout the old pool waited inside SQLite. A variable for tests.
var writerWaitLimit = 30 * time.Second

// readPoolSize is the read pool's size; the writer is always one connection.
const readPoolSize = 8

// dbresolver's settings for an explicit read or write clause.
const (
	resolverReadKey  = "gorm:db_resolver:read"
	resolverWriteKey = "gorm:db_resolver:write"
)

// writerPool is the writer's gorm ConnPool. Before each operation it checks
// that the connection can be had within writerWaitLimit (or the caller's
// earlier deadline), then runs the operation with the caller's context.
// Only the wait is bounded; a long statement or transaction is not cut.
type writerPool struct{ db *sql.DB }

var (
	_ gorm.ConnPool       = (*writerPool)(nil)
	_ gorm.GetDBConnector = (*writerPool)(nil)
)

func (p *writerPool) GetDBConn() (*sql.DB, error) { return p.db, nil }

func (p *writerPool) await(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	wctx, cancel := context.WithTimeout(ctx, writerWaitLimit)
	defer cancel()
	c, err := p.db.Conn(wctx)
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %w", ErrWriterWait, err)
		}
		return err
	}
	return c.Close()
}

func (p *writerPool) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	if err := p.await(ctx); err != nil {
		return nil, err
	}
	return p.db.PrepareContext(ctx, query)
}

func (p *writerPool) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if err := p.await(ctx); err != nil {
		return nil, err
	}
	return p.db.ExecContext(ctx, query, args...)
}

func (p *writerPool) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if err := p.await(ctx); err != nil {
		return nil, err
	}
	return p.db.QueryContext(ctx, query, args...)
}

// QueryRowContext has no error return; a failed wait is reported the way
// database/sql reports a cancelled query, through the row's Scan.
func (p *writerPool) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if err := p.await(ctx); err != nil {
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		return p.db.QueryRowContext(cctx, query, args...)
	}
	return p.db.QueryRowContext(ctx, query, args...)
}

// BeginTx is gorm.ConnPoolBeginner (not TxBeginner) so it can return a
// writerTx, which reports its hold of the writer when it ends.
func (p *writerPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	if err := p.await(ctx); err != nil {
		return nil, err
	}
	tx, err := p.db.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &writerTx{Tx: tx, start: time.Now(), caller: txCaller()}, nil
}

// txCaller is file:line of the code that called db.Transaction: the first
// frame outside gorm, database/sql and this pool.
func txCaller() string {
	pcs := make([]uintptr, 32)
	n := runtime.Callers(2, pcs)
	frames := runtime.CallersFrames(pcs[:n])
	for {
		f, more := frames.Next()
		skip := strings.Contains(f.File, "gorm.io/") ||
			strings.HasPrefix(f.Function, "database/sql.") ||
			strings.Contains(f.Function, "internal/store.(*writerPool)") ||
			strings.HasSuffix(f.Function, "internal/store.txCaller")
		if !skip && f.File != "" {
			return fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		if !more {
			return ""
		}
	}
}

// pinRawToWriter keeps raw SQL (Exec, Raw, Row, and Query with hand-written
// SQL) on the writer unless the caller asked for a reader: dbresolver would
// otherwise send a raw SELECT to the read pool, and some raw SQL here writes
// or must see the writer's state.
func pinRawToWriter(d *gorm.DB) {
	if d.Statement.SQL.Len() == 0 {
		return
	}
	if _, ok := d.Statement.Settings.Load(resolverReadKey); ok {
		return
	}
	d.Statement.Settings.Store(resolverWriteKey, true)
}

// readPools maps a handle's writer *sql.DB to its read pool, so Close and
// ReadPool can find it.
var readPools sync.Map

// ReadPool returns the handle's read pool, or nil when it has none (Postgres
// or an in-memory database). For diagnostics.
func ReadPool(db *gorm.DB) *sql.DB {
	w, err := db.DB()
	if err != nil {
		return nil
	}
	if r, ok := readPools.Load(w); ok {
		return r.(*sql.DB)
	}
	return nil
}

// Close closes the handle: its read pool, if any, then the writer. Use it
// instead of db.DB().Close(), which leaves the read pool open.
func Close(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	w, err := db.DB()
	if err != nil {
		return fmt.Errorf("close llmd database: %w", err)
	}
	var readErr error
	if r, ok := readPools.LoadAndDelete(w); ok {
		if err := r.(*sql.DB).Close(); err != nil {
			readErr = fmt.Errorf("close llmd read pool: %w", err)
		}
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("close llmd database: %w", err)
	}
	return readErr
}

// addDSNParams appends each param whose key the DSN does not already carry.
func addDSNParams(dsn string, params ...string) string {
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	for _, p := range params {
		key := p[:strings.Index(p, "=")+1]
		if strings.Contains(dsn, key) {
			continue
		}
		dsn += sep + p
		sep = "&"
	}
	return dsn
}

// readerDSN is the read pool's DSN: deferred transactions that never take the
// write lock, and query_only so a write can never reach it.
func readerDSN(dsn string) string {
	return addDSNParams(dsn, "_txlock=deferred", "_query_only=true")
}

// splitPools makes db's existing pool the single writer (wrapped in
// writerPool) and attaches a read pool through dbresolver.
func splitPools(db *gorm.DB, dsn string) error {
	w, err := db.DB()
	if err != nil {
		return err
	}
	w.SetMaxOpenConns(1)
	w.SetMaxIdleConns(1)
	w.SetConnMaxIdleTime(0)
	w.SetConnMaxLifetime(0)
	// Connect the writer first: its ConnectHook puts a new file into WAL,
	// which a query_only reader connection could not do.
	if err := w.Ping(); err != nil {
		return fmt.Errorf("connect writer: %w", err)
	}

	r, err := sql.Open(storeDriverName, readerDSN(dsn))
	if err != nil {
		return fmt.Errorf("open read pool: %w", err)
	}
	r.SetMaxOpenConns(readPoolSize)
	r.SetMaxIdleConns(readPoolSize)
	r.SetConnMaxIdleTime(0)
	r.SetConnMaxLifetime(0)
	closeReader := func(err error) error {
		if cerr := r.Close(); cerr != nil {
			return fmt.Errorf("%w (closing read pool: %v)", err, cerr)
		}
		return err
	}

	wp := &writerPool{db: w}
	db.ConnPool = wp
	db.Statement.ConnPool = wp

	cb := db.Callback()
	for _, reg := range []func() error{
		func() error { return cb.Raw().Before("*").Register("store:pin_raw", pinRawToWriter) },
		func() error { return cb.Row().Before("*").Register("store:pin_raw", pinRawToWriter) },
		func() error { return cb.Query().Before("*").Register("store:pin_raw", pinRawToWriter) },
	} {
		if err := reg(); err != nil {
			return closeReader(fmt.Errorf("pin raw SQL to writer: %w", err))
		}
	}
	if err := db.Use(dbresolver.Register(dbresolver.Config{
		Replicas: []gorm.Dialector{gormsqlite.New(gormsqlite.Config{Conn: r})},
	})); err != nil {
		return closeReader(fmt.Errorf("register read pool: %w", err))
	}
	readPools.Store(w, r)
	return nil
}
