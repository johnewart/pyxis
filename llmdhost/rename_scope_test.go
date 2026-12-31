package llmdhost

import (
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestRenameScopeRenamesChildrenAndIsIdempotent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE things (id INTEGER, scope_id TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE other (id INTEGER, name TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	for i, s := range []string{"old", "old/child", "oldish", "keep"} {
		if err := db.Exec("INSERT INTO things VALUES (?, ?)", i, s).Error; err != nil {
			t.Fatal(err)
		}
	}
	h := &Host{db: db}
	n, err := h.RenameScope("old", "new", "/")
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("changed = %d, want 2", n)
	}
	var got []string
	db.Raw("SELECT scope_id FROM things ORDER BY id").Scan(&got)
	want := []string{"new", "new/child", "oldish", "keep"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("row %d = %q, want %q", i, got[i], want[i])
		}
	}
	n, err = h.RenameScope("old", "new", "/")
	if err != nil || n != 0 {
		t.Fatalf("second run = %d, %v; want 0, nil", n, err)
	}
}
