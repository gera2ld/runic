package db

import (
	"os"
	"testing"
)

func TestGetHistoryByIDs(t *testing.T) {
	tmpFile := "test_history.db"
	defer os.Remove(tmpFile)

	db, err := Open(tmpFile)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	id1, _ := db.InsertHistory("action1", "log1")
	db.InsertHistory("action2", "log2")
	id3, _ := db.InsertHistory("action3", "log3")

	entries, err := db.GetHistoryByIDs([]int64{id1, id3})
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}

	// Should be ordered by ID DESC
	if entries[0].ID != id3 || entries[1].ID != id1 {
		t.Errorf("expected IDs %d, %d; got %d, %d", id3, id1, entries[0].ID, entries[1].ID)
	}
}

func TestMarkStaleRunning(t *testing.T) {
	db, err := Open(t.TempDir() + "/runic.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	stale, _ := db.InsertHistory("a", "log1")
	done, _ := db.InsertHistory("b", "log2")
	db.UpdateHistory(done, "SUCCESS", 10)

	n, err := db.MarkStaleRunning()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected 1 row updated, got %d", n)
	}
	if e, _ := db.GetHistoryByID(stale); e.Status != "INTERRUPTED" {
		t.Errorf("stale run: expected INTERRUPTED, got %s", e.Status)
	}
	if e, _ := db.GetHistoryByID(done); e.Status != "SUCCESS" {
		t.Errorf("finished run: expected SUCCESS untouched, got %s", e.Status)
	}
}
