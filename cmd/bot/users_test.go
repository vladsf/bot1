package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestSaveLoadUsersRoundTrip(t *testing.T) {
	dir := t.TempDir()
	usersFilePath = filepath.Join(dir, "users.json")

	want := User{Username: "alice", IsBot: false, CreatedAt: time.Now().UTC().Truncate(time.Second)}
	Users.Store(int64(42), want)

	saveUsers()

	// No temp file leftovers after a successful save
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "users.json" {
		t.Fatalf("unexpected directory contents: %v", entries)
	}

	// File must be valid JSON
	raw, err := os.ReadFile(usersFilePath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[int64]User
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("users.json is not valid JSON: %v", err)
	}

	// Round-trip through loadUsers
	Users = sync.Map{}
	loadUsers()
	got, ok := Users.Load(int64(42))
	if !ok {
		t.Fatal("user 42 not found after reload")
	}
	loaded := got.(User)
	if loaded.Username != want.Username || loaded.IsBot != want.IsBot {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", loaded, want)
	}
}
