package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRemoteMarkRequiresConfirmAndCleanPath(t *testing.T) {
	t.Setenv("PCS_HOME", t.TempDir())
	f := &remoteFolders{}
	if _, err := f.mark(context.Background(), json.RawMessage(`{"path":"x"}`)); err == nil || !strings.Contains(err.Error(), "confirm") {
		t.Fatalf("unconfirmed mark: %v", err)
	}
	if _, err := f.mark(context.Background(), json.RawMessage(`{"path":"a/../b","confirm":true}`)); err == nil {
		t.Fatal("escaping path accepted")
	}
}

func TestRemoteFoldersNeedsSignIn(t *testing.T) {
	t.Setenv("PCS_HOME", t.TempDir())
	f := &remoteFolders{}
	if _, err := f.list(context.Background(), json.RawMessage(`{"path":""}`)); err == nil {
		t.Fatal("listing without credentials succeeded")
	}
	if _, err := f.list(context.Background(), json.RawMessage(`{"path":".."}`)); err == nil {
		t.Fatal("bad path accepted")
	}
}

func TestRemoteMkdirRequiresConfirmAndCleanPath(t *testing.T) {
	t.Setenv("PCS_HOME", t.TempDir())
	f := &remoteFolders{}
	if _, err := f.mkdir(context.Background(), json.RawMessage(`{"parent":"","name":"x"}`)); err == nil || !strings.Contains(err.Error(), "confirm") {
		t.Fatalf("unconfirmed mkdir: %v", err)
	}
	if _, err := f.mkdir(context.Background(), json.RawMessage(`{"parent":"a/../b","name":"x","confirm":true}`)); err == nil {
		t.Fatal("escaping parent accepted")
	}
	if _, err := f.mkdir(context.Background(), json.RawMessage(`{"parent":"","name":"x","confirm":true}`)); err == nil {
		t.Fatal("created a folder without credentials")
	}
}
