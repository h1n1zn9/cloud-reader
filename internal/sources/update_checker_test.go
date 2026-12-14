package sources

import (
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
