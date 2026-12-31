package ops

import (
	"bytes"
	"cloud-reader/internal/guard"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cloud-reader/internal/config"
)

func TestBackupExportExcludesSecretsAndRestoresCleanly(t *testing.T) {
	dir := t.TempDir()
	// Write both safe user files (including per-user cookie progress) and sensitive files that MUST NEVER be exported
	_ = os.WriteFile(filepath.Join(dir, "favorites.json"), []byte(`{"1:a":{"name":"Book A"}}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "categories.json"), []byte(`["追更中","神作"]`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "descriptions.json"), []byte(`{"a":"note"}`), 0600)
	_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"progress":{"b1":{"chapter":3}}}`), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "users", "alice_001"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "users", "alice_001", "state.json"), []byte(`{"progress":{"b1":{"chapter":5,"chapterPositions":{"5":0.66}}}}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "users", "alice_001", "favorites.json"), []byte(`{"drive:b1":{"key":"drive:b1","kind":"drive","bookId":"b1","name":"Alice Book"}}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "users", "alice_001", "categories.json"), []byte(`["追更中","Alice最愛"]`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "source_prefs.json"), []byte(`{"1":{"_cookie":"SECRET_COOKIE"}}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".env"), []byte(`APP_PASSWORD=supersecret`), 0o644)

	cfg := &config.Config{DataDir: dir, AppVersion: "2.0.0"}
	restoredCalled := false
	mgr := NewManager(cfg, func() { restoredCalled = true })
	defer mgr.Close()

	blob, count, err := mgr.ExportSnapshot()
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if count != 7 {
		t.Fatalf("expected 7 exported files (including per-user state/favorites/categories), got %d", count)
	}

	var snap Snapshot
	if err := json.Unmarshal(blob, &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if _, ok := snap.Files["users/alice_001/state.json"]; !ok {
		t.Fatalf("per-user cookie progress users/alice_001/state.json missing from snapshot")
	}
	if _, ok := snap.Files["users/alice_001/favorites.json"]; !ok {
		t.Fatalf("per-user favorites users/alice_001/favorites.json missing from snapshot")
	}
	if _, ok := snap.Files["users/alice_001/categories.json"]; !ok {
		t.Fatalf("per-user categories users/alice_001/categories.json missing from snapshot")
	}
	if _, leaked := snap.Files["source_prefs.json"]; leaked {
		t.Fatalf("SECURITY: source_prefs.json leaked into backup!")
	}
	if _, leaked := snap.Files[".env"]; leaked {
		t.Fatalf("SECURITY: .env leaked into backup!")
	}

	// Restore into a fresh directory and verify malicious filenames are ignored
	dir2 := t.TempDir()
	snap.Files["../evil.txt"] = json.RawMessage(`"nope"`)
	snap.Files["users/../../evil/state.json"] = json.RawMessage(`{}`)
	snap.Files["source_prefs.json"] = json.RawMessage(`{"1":{"_cookie":"injected"}}`)
	tampered, _ := json.Marshal(snap)

	mgr2 := NewManager(&config.Config{DataDir: dir2, AppVersion: "2.0.0"}, func() { restoredCalled = true })
	defer mgr2.Close()

	n, err := mgr2.RestoreSnapshot(tampered)
	if err != nil {
		t.Fatalf("RestoreSnapshot: %v", err)
	}
	if b, e := os.ReadFile(filepath.Join(dir2, "descriptions.json")); e != nil || !bytes.Contains(b, []byte("note")) {
		t.Fatal(e)
	}
	if n != 7 || !restoredCalled {
		t.Fatalf("expected 7 restored files & callback fired, got n=%d called=%v", n, restoredCalled)
	}
	if _, err := os.Stat(filepath.Join(dir2, "source_prefs.json")); !os.IsNotExist(err) {
		t.Fatalf("SECURITY: unallowed file source_prefs.json was written during restore")
	}
	if _, err := os.Stat(filepath.Join(dir2, "users", "alice_001", "state.json")); err != nil {
		t.Fatalf("per-user state.json missing after restore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir2, "users", "alice_001", "favorites.json")); err != nil {
		t.Fatalf("per-user favorites.json missing after restore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir2, "users", "alice_001", "categories.json")); err != nil {
		t.Fatalf("per-user categories.json missing after restore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir2, "favorites.json")); err != nil {
		t.Fatalf("favorites.json missing after restore: %v", err)
	}
}

func TestEmptyBackupSkipsUpload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected upload") }))
	defer srv.Close()
	m := NewManager(&config.Config{DataDir: t.TempDir(), GDriveUploadURL: srv.URL, GDriveFolderID: "folder"}, nil)
	defer m.Close()
	if err := m.BackupToDrive(context.Background()); err == nil || !strings.Contains(err.Error(), "備份內容為空") {
		t.Fatalf("got %v", err)
	}
}

func TestRestoreSchemaBeforeWrites(t *testing.T) {
	dir := t.TempDir()
	called := false
	m := NewManager(&config.Config{DataDir: dir}, func() { called = true })
	p := filepath.Join(dir, "favorites.json")
	if err := os.WriteFile(p, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`"descriptions.json":{"a":4}`, `"favorites.json":123`, `"state.json":null`, `"archive_history.json":[]`, `"users/alice01/categories.json":{}`, `"sources_repos.json":[1]`} {
		if _, err := m.RestoreSnapshot([]byte(`{"files":{"categories.json":[],` + bad + `}}`)); err == nil || called {
			t.Fatal(bad)
		}
		if _, err := os.Stat(filepath.Join(dir, "categories.json")); !os.IsNotExist(err) {
			t.Fatal("partial write")
		}
		if b, _ := os.ReadFile(p); string(b) != "{}" {
			t.Fatal(string(b))
		}
	}
}

func TestRestoreWriteRollback(t *testing.T) {
	dir := t.TempDir()
	paths := []string{}
	files := map[string]json.RawMessage{}
	for _, name := range []string{"categories.json", "favorites.json", "state.json"} {
		p := filepath.Join(dir, name)
		paths = append(paths, p)
		files[name] = json.RawMessage("{}")
	}
	files["categories.json"] = json.RawMessage("[]")
	if err := os.WriteFile(paths[0], []byte(`["old"]`), 0600); err != nil {
		t.Fatal(err)
	}
	writes := 0
	fail := errors.New("disk full")
	called := false
	m := NewManager(&config.Config{DataDir: dir}, func() { called = true })
	data, err := json.Marshal(Snapshot{Files: files})
	if err != nil {
		t.Fatal(err)
	}
	count, err := m.restoreSnapshot(data, func(p string, r io.Reader) error {
		writes++
		if writes == 3 {
			return fail
		}
		return guard.Write(p, r)
	})
	if called || count != 0 || !errors.Is(err, fail) {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(paths[0]); string(b) != `["old"]` {
		t.Fatal(string(b))
	}
	for _, p := range paths[1:] {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal(p)
		}
	}
}

func TestBackupSizeLimit(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(&config.Config{DataDir: dir}, nil)
	raw := []byte(`"` + strings.Repeat("x", MaxBackupBytes-2) + `"`)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if out, _, err := m.ExportSnapshot(); out != nil || !errors.Is(err, ErrBackupTooLarge) {
		t.Fatal(err)
	}
	if err := m.BackupToDrive(context.Background()); !errors.Is(err, ErrBackupTooLarge) || m.BackupStatus().LastError == "" {
		t.Fatal(err)
	}
	if _, err := m.RestoreSnapshot(append(raw, ' ')); !errors.Is(err, ErrBackupTooLarge) {
		t.Fatal(err)
	}
}
