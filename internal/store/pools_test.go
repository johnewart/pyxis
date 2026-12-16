package store

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/plugin/dbresolver"
)

type poolProbe struct {
	ID int64 `gorm:"primaryKey"`
	N  int64
}

func (poolProbe) TableName() string { return "pool_probe" }

func openPoolStore(t *testing.T) *gorm.DB {
	t.Helper()
	db := openFileStore(t)
	if err := db.AutoMigrate(&poolProbe{}); err != nil {
		t.Fatal(err)
	}
	return db
}

// A file database has a single writer connection and a read pool.
func TestFileDatabaseHasOneWriterAndAReadPool(t *testing.T) {
	db := openPoolStore(t)
	w, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if got := w.Stats().MaxOpenConnections; got != 1 {
		t.Errorf("writer max open = %d, want 1", got)
	}
	r := ReadPool(db)
	if r == nil {
		t.Fatal("no read pool")
	}
	if got := r.Stats().MaxOpenConnections; got != readPoolSize {
		t.Errorf("read pool max open = %d, want %d", got, readPoolSize)
	}
	// The read pool cannot write.
	if err := db.Clauses(dbresolver.Read).Exec("INSERT INTO pool_probe (id, n) VALUES (1, 1)").Error; err == nil {
		t.Error("an insert on the read pool succeeded; it must be query_only")
	}
	if err := db.Exec("INSERT INTO pool_probe (id, n) VALUES (1, 1)").Error; err != nil {
		t.Errorf("insert on the writer: %v", err)
	}
}

// The reason for the split: primary-key reads do not wait while a write
// transaction holds the writer.
func TestReadsDoNotWaitForTheWriter(t *testing.T) {
	db := openPoolStore(t)
	if err := db.Create(&poolProbe{ID: 1, N: 1}).Error; err != nil {
		t.Fatal(err)
	}
	holding, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&poolProbe{ID: 2, N: 2}).Error; err != nil {
				return err
			}
			close(holding)
			<-release
			return nil
		})
	}()
	<-holding
	var wg sync.WaitGroup
	slow := make(chan time.Duration, 50)
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			start := time.Now()
			var p poolProbe
			if err := db.Take(&p, 1).Error; err != nil {
				t.Errorf("read: %v", err)
				return
			}
			if d := time.Since(start); d > 500*time.Millisecond {
				slow <- d
			}
		}()
	}
	wg.Wait()
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	close(slow)
	for d := range slow {
		t.Errorf("a read took %v while the writer was held", d)
	}
}

// A statement on the outer handle inside a transaction cannot get the writer
// the transaction holds: it fails with ErrWriterWait instead of hanging.
func TestOuterHandleInsideTransactionFailsInsteadOfHanging(t *testing.T) {
	db := openPoolStore(t)
	old := writerWaitLimit
	writerWaitLimit = 200 * time.Millisecond
	t.Cleanup(func() { writerWaitLimit = old })

	err := db.Transaction(func(tx *gorm.DB) error {
		return db.Create(&poolProbe{ID: 9, N: 9}).Error
	})
	if !errors.Is(err, ErrWriterWait) {
		t.Fatalf("err = %v, want ErrWriterWait", err)
	}
}

// Every transaction's hold of the writer reaches the hook, with how long it
// held it and the code that opened it.
func TestWriterHoldHookGetsHoldAndCaller(t *testing.T) {
	db := openPoolStore(t)
	type hold struct {
		held   time.Duration
		caller string
	}
	got := make(chan hold, 4)
	SetWriterHoldHook(func(held time.Duration, caller string) { got <- hold{held, caller} })
	t.Cleanup(func() { SetWriterHoldHook(nil) })

	if err := db.Transaction(func(tx *gorm.DB) error {
		time.Sleep(30 * time.Millisecond)
		return tx.Create(&poolProbe{ID: 5, N: 5}).Error
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case h := <-got:
		if h.held < 30*time.Millisecond {
			t.Errorf("held = %v, want >= 30ms", h.held)
		}
		if !strings.Contains(h.caller, "pools_test.go") {
			t.Errorf("caller = %q, want this test file", h.caller)
		}
	default:
		t.Fatal("hook not called")
	}
}

// Close closes the read pool as well as the writer.
func TestCloseClosesTheReadPool(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "llmd.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	r := ReadPool(db)
	if r == nil {
		t.Fatal("no read pool")
	}
	if err := Close(db); err != nil {
		t.Fatal(err)
	}
	if err := r.Ping(); err == nil {
		t.Error("read pool still open after Close")
	}
	if ReadPool(db) != nil {
		t.Error("ReadPool still reports a pool after Close")
	}
}
