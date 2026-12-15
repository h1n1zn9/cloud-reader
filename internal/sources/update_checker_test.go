package sources

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFavoriteUpdateTrackingAndSeen(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir, "plugin-runner/runner.mjs")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.ShutdownRunner()

	fav := Favorite{
		Kind:       "online",
		SourceID:   1001,
		SourceName: "TestSrc",
		ItemType:   2,
		Name:       "Test Light Novel",
		Link:       "https://example.com/book/1",
		Categories: []string{"追更中"},
	}
	if err := mgr.SaveFavorite(fav); err != nil {
		t.Fatalf("SaveFavorite: %v", err)
	}
	key := "1001:https://example.com/book/1"

	// 1. Baseline check: should record 10 chapters without false-positive unread flood
	unread, err := mgr.UpdateFavoriteCheckResult(key, 10, "Ch 10")
	if err != nil {
		t.Fatalf("baseline check: %v", err)
	}
	if unread != 0 {
		t.Fatalf("expected 0 unread on baseline, got %d", unread)
	}

	// 2. Subsequent check with 3 new chapters
	unread, err = mgr.UpdateFavoriteCheckResult(key, 13, "Ch 13")
	if err != nil {
		t.Fatalf("update check: %v", err)
	}
	if unread != 3 {
		t.Fatalf("expected 3 unread, got %d", unread)
	}

	// 3. Re-saving favorite metadata (e.g., changing rating) must preserve unread tracking fields
	fav.Key = key
	fav.Rating = 5
	if err := mgr.SaveFavorite(fav); err != nil {
		t.Fatalf("SaveFavorite rating update: %v", err)
	}
	var got Favorite
	for _, f := range mgr.ListFavorites() {
		if f.Key == key {
			got = f
		}
	}
	if got.UnreadCount != 3 || got.TotalChapters != 13 || got.Rating != 5 {
		t.Fatalf("unexpected favorite after save: %+v", got)
	}

	// 4. Marking seen clears unread badge
	if err := mgr.MarkFavoriteSeen(key, 13, "Ch 13"); err != nil {
		t.Fatalf("MarkFavoriteSeen: %v", err)
	}
	for _, f := range mgr.ListFavorites() {
		if f.Key == key {
			got = f
		}
	}
	if got.UnreadCount != 0 || got.LastSeenChapters != 13 {
		t.Fatalf("expected unread=0 after seen, got %+v", got)
	}
}

func TestPerUserShelfIsolationAndLegacyMigration(t *testing.T) {
	dir := t.TempDir()
	// Pre-populate legacy global favorites & categories and one pre-existing user with state.json
	_ = os.WriteFile(filepath.Join(dir, "favorites.json"), []byte(`{
		"drive:book1": {"key":"drive:book1","kind":"drive","bookId":"book1","name":"Shared Legacy Book","categories":["追更中"]}
	}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "categories.json"), []byte(`["追更中","舊分類"]`), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "users", "existing_user_1"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "users", "existing_user_1", "state.json"), []byte(`{"progress":{}}`), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "users", "existing_user_2"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "users", "existing_user_2", "state.json"), []byte(`{"progress":{}}`), 0o644)

	mgr, err := NewManager(dir, "plugin-runner/runner.mjs")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.ShutdownRunner()

	// 1. Existing users seamlessly inherit an independent copy of legacy favorites & categories
	favs1 := mgr.ListUserFavorites("existing_user_1")
	favs2 := mgr.ListUserFavorites("existing_user_2")
	if len(favs1) != 1 || len(favs2) != 1 {
		t.Fatalf("expected both existing users to inherit 1 legacy favorite, got u1=%d u2=%d", len(favs1), len(favs2))
	}
	cats1 := mgr.GetUserCategories("existing_user_1")
	if len(cats1) != 2 || cats1[1] != "舊分類" {
		t.Fatalf("expected existing_user_1 to inherit legacy categories, got %v", cats1)
	}

	// 2. User 2 removes book1 from their shelf -> User 1 MUST keep book1!
	if err := mgr.DeleteUserFavorite("existing_user_2", "drive:book1"); err != nil {
		t.Fatalf("DeleteUserFavorite u2: %v", err)
	}
	if len(mgr.ListUserFavorites("existing_user_2")) != 0 {
		t.Fatalf("expected u2 shelf to be empty after delete")
	}
	if len(mgr.ListUserFavorites("existing_user_1")) != 1 {
		t.Fatalf("u1 shelf was affected by u2 delete!")
	}

	// 3. Brand-new user starts with empty shelf & default categories, and stays empty even after state.json is created & reloaded
	if len(mgr.ListUserFavorites("brand_new_user")) != 0 {
		t.Fatalf("brand_new_user should start with empty shelf")
	}
	_ = os.WriteFile(filepath.Join(dir, "users", "brand_new_user", "state.json"), []byte(`{"progress":{"b1":{"chapter":1}}}`), 0o644)

	// 4. Per-user categories isolation
	if err := mgr.SaveUserCategories("existing_user_2", []string{"我的漫畫"}); err != nil {
		t.Fatalf("SaveUserCategories u2: %v", err)
	}

	// 5. Reload manager from disk to verify persistence & isolation
	mgr2, err := NewManager(dir, "plugin-runner/runner.mjs")
	if err != nil {
		t.Fatalf("NewManager reload: %v", err)
	}
	defer mgr2.ShutdownRunner()

	if len(mgr2.ListUserFavorites("existing_user_1")) != 1 {
		t.Fatalf("after reload: u1 lost book1")
	}
	if len(mgr2.ListUserFavorites("existing_user_2")) != 0 {
		t.Fatalf("after reload: u2 regained deleted book1")
	}
	if len(mgr2.ListUserFavorites("brand_new_user")) != 0 {
		t.Fatalf("after reload: brand_new_user unexpectedly inherited legacy favorites")
	}
	if cats := mgr2.GetUserCategories("existing_user_1"); len(cats) != 2 || cats[1] != "舊分類" {
		t.Fatalf("after reload: u1 categories changed unexpectedly: %v", cats)
	}
	if cats := mgr2.GetUserCategories("existing_user_2"); len(cats) != 1 || cats[0] != "我的漫畫" {
		t.Fatalf("after reload: u2 categories not persisted: %v", cats)
	}

	// 6. Brand-new user explicitly imports legacy shelf
	nFav, nCat, err := mgr2.ImportLegacyShelf("brand_new_user")
	if err != nil {
		t.Fatalf("ImportLegacyShelf: %v", err)
	}
	if nFav != 1 || nCat != 1 {
		t.Fatalf("expected 1 fav & 1 new category imported, got fav=%d cat=%d", nFav, nCat)
	}
	if len(mgr2.ListUserFavorites("brand_new_user")) != 1 {
		t.Fatalf("brand_new_user should now have 1 favorite after explicit import")
	}
}
