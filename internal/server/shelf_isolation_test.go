package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"cloud-reader/internal/config"
	"cloud-reader/internal/library"
	"cloud-reader/internal/sources"
)

func TestHTTPPerUserBookshelfIsolation(t *testing.T) {
	dir := t.TempDir()
	store, err := library.NewStore(dir, dir+"/cache", 32)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	srcMgr, err := sources.NewManager(dir, "plugin-runner/runner.mjs")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer srcMgr.ShutdownRunner()

	cfg := &config.Config{DataDir: dir, CacheDir: dir + "/cache", AppTitle: "TestReader"}
	srv := New(cfg, nil, store, srcMgr, nil)
	h := srv.Handler()

	doReq := func(uid, method, path string, body any) *httptest.ResponseRecorder {
		var rBody *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rBody = bytes.NewReader(b)
		} else {
			rBody = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rBody)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if uid != "" {
			req.AddCookie(&http.Cookie{Name: "cr_uid", Value: uid})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	fav := sources.Favorite{
		Key:        "drive:book_shared",
		Kind:       "drive",
		BookID:     "book_shared",
		Name:       "My Favorite Novel",
		Categories: []string{"追更中"},
	}

	// Both User A and User B add the same book to their own shelves
	if rec := doReq("user_alice_1", http.MethodPost, "/api/favorites", fav); rec.Code != http.StatusOK {
		t.Fatalf("alice add fav status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doReq("user_bob_222", http.MethodPost, "/api/favorites", fav); rec.Code != http.StatusOK {
		t.Fatalf("bob add fav status=%d body=%s", rec.Code, rec.Body.String())
	}

	// User B removes the book from their shelf
	if rec := doReq("user_bob_222", http.MethodDelete, "/api/favorites?key=drive:book_shared", nil); rec.Code != http.StatusOK {
		t.Fatalf("bob delete fav status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Verify User B's bootstrap shows 0 favorites, while User A's bootstrap STILL has the book!
	var bootA, bootB struct {
		UserID     string             `json:"userId"`
		Favorites  []sources.Favorite `json:"favorites"`
		Categories []string           `json:"categories"`
	}
	recA := doReq("user_alice_1", http.MethodGet, "/api/bootstrap", nil)
	if recA.Code != http.StatusOK || json.Unmarshal(recA.Body.Bytes(), &bootA) != nil {
		t.Fatalf("alice bootstrap failed: code=%d", recA.Code)
	}
	if len(bootA.Favorites) != 1 || bootA.Favorites[0].Key != "drive:book_shared" {
		t.Fatalf("alice lost her book when bob deleted it! got %+v", bootA.Favorites)
	}

	recB := doReq("user_bob_222", http.MethodGet, "/api/bootstrap", nil)
	if recB.Code != http.StatusOK || json.Unmarshal(recB.Body.Bytes(), &bootB) != nil {
		t.Fatalf("bob bootstrap failed: code=%d", recB.Code)
	}
	if len(bootB.Favorites) != 0 {
		t.Fatalf("bob should have 0 favorites after delete, got %+v", bootB.Favorites)
	}

	// Verify profile switch returns the switched user's favorites & categories
	if rec := doReq("user_alice_1", http.MethodPost, "/api/categories", map[string]any{"categories": []string{"追更中", "Alice專屬"}}); rec.Code != http.StatusOK {
		t.Fatalf("alice save categories failed: %d", rec.Code)
	}
	recSwitch := doReq("user_bob_222", http.MethodPost, "/api/profile/switch", map[string]string{"userId": "user_alice_1"})
	if recSwitch.Code != http.StatusOK {
		t.Fatalf("profile switch failed: %d", recSwitch.Code)
	}
	var sw struct {
		UserID     string             `json:"userId"`
		Favorites  []sources.Favorite `json:"favorites"`
		Categories []string           `json:"categories"`
	}
	if err := json.Unmarshal(recSwitch.Body.Bytes(), &sw); err != nil {
		t.Fatalf("unmarshal switch: %v", err)
	}
	if sw.UserID != "user_alice_1" || len(sw.Favorites) != 1 || len(sw.Categories) != 2 || sw.Categories[1] != "Alice專屬" {
		t.Fatalf("profile switch returned unexpected shelf: %+v", sw)
	}
}
