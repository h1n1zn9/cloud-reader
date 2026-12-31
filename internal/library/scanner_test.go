package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"cloud-reader/internal/gdrive"
)

func mustWriteFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

type fakeGDriveLister struct{ children map[string][]gdrive.FileMeta }

func (f *fakeGDriveLister) ListChildren(ctx context.Context, folderID string) ([]gdrive.FileMeta, error) {
	return f.children[folderID], nil
}

func TestIsAudioExt(t *testing.T) {
	for name, want := range map[string]bool{"01.m4a": true, "t.MP3": true, "c.Aac": true, "v.WAV": true, "b.m4b": true, "cover.jpg": false, "n.epub": false, "metadata.json": false} {
		if got := IsAudioExt(name); got != want {
			t.Errorf("IsAudioExt(%q)=%v want %v", name, got, want)
		}
	}
}

func TestScanLocalAudiobook(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "有聲書", "無職轉生")
	mustWriteFile(t, filepath.Join(dir, "ch10.m4a"), "1234567890")
	mustWriteFile(t, filepath.Join(dir, "ch2.m4a"), "12345")
	mustWriteFile(t, filepath.Join(dir, "ch1.M4A"), "123")
	mustWriteFile(t, filepath.Join(dir, "cover.jpg"), "cover")
	mustWriteFile(t, filepath.Join(dir, "extra.png"), "extra")
	mustWriteFile(t, filepath.Join(dir, "metadata.json"), `{}`)
	books, err := ScanLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("want 1 book, got %d %+v", len(books), books)
	}
	b := books[0]
	if b.Type != "audiobook" || b.Format != "audio-folder" || b.Title != "無職轉生" || b.FolderPath != "有聲書" || b.PageCount != 3 || b.Size != 18 {
		t.Fatalf("bad book %+v", b)
	}
	want := []string{"ch1.M4A", "ch2.m4a", "ch10.m4a"}
	for i, w := range want {
		if b.AudioFiles[i].Name != w {
			t.Errorf("order[%d]=%q want %q", i, b.AudioFiles[i].Name, w)
		}
	}
	if b.AssetFiles["cover"] != filepath.Join(dir, "cover.jpg") || b.AssetFiles["metadata.json"] != filepath.Join(dir, "metadata.json") {
		t.Errorf("assets %+v", b.AssetFiles)
	}
}

func TestScanLocalAudiobookKeepsMangaNovel(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, "AudioBook1", "10.mp3"), "aaaa")
	mustWriteFile(t, filepath.Join(root, "AudioBook1", "2.mp3"), "bb")
	mustWriteFile(t, filepath.Join(root, "AudioBook1", "01.jpg"), "img")
	mustWriteFile(t, filepath.Join(root, "漫畫", "第一卷", "2.jpg"), "p2")
	mustWriteFile(t, filepath.Join(root, "小說", "test.epub"), "epub")
	books, err := ScanLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 3 {
		t.Fatalf("want 3, got %d %+v", len(books), books)
	}
}

func TestScanGDriveAudiobook(t *testing.T) {
	lister := &fakeGDriveLister{children: map[string][]gdrive.FileMeta{
		"root": {{ID: "cat", Name: "有聲書", MimeType: gdrive.FolderMimeType}, {ID: "mg", Name: "普通漫畫", MimeType: gdrive.FolderMimeType}},
		"cat":  {{ID: "book", Name: "刀劍神域", MimeType: gdrive.FolderMimeType}},
		"book": {{ID: "a10", Name: "ep10.m4b", Size: 1000}, {ID: "a2", Name: "ep2.m4a", Size: 200}, {ID: "a1", Name: "ep1.M4A", Size: 100}, {ID: "img", Name: "Folder.png", Size: 80}, {ID: "meta", Name: "metadata.json", Size: 30}},
		"mg":   {{ID: "m1", Name: "01.jpg", Size: 60}, {ID: "m2", Name: "02.jpg", Size: 60}},
	}}
	books, err := scanGDrive(context.Background(), lister, "root")
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 2 {
		t.Fatalf("want 2, got %d %+v", len(books), books)
	}
	for _, b := range books {
		if b.Type == "audiobook" {
			if b.Title != "刀劍神域" || b.FolderPath != "有聲書" || b.PageCount != 3 || b.Size != 1300 || b.AssetFiles["cover"] != "img" || b.AssetFiles["metadata.json"] != "meta" {
				t.Fatalf("bad audiobook %+v", b)
			}
			if b.AudioFiles[0].Name != "ep1.M4A" || b.AudioFiles[2].Name != "ep10.m4b" {
				t.Errorf("order %+v", b.AudioFiles)
			}
		}
	}
}

type changeTree struct {
	*fakeGDriveLister
	batches               [][]string
	single, starts, polls int
	fail, truncated       bool
	changes               []gdrive.ChangeMeta
}

func (f *changeTree) ListChildren(ctx context.Context, id string) ([]gdrive.FileMeta, error) {
	f.single++
	return f.children[id], nil
}
func (f *changeTree) ListChildrenBatch(ctx context.Context, ids []string) (map[string][]gdrive.FileMeta, error) {
	f.batches = append(f.batches, ids)
	if f.fail && len(ids) > 1 {
		return nil, &gdrive.APIError{StatusCode: 400}
	}
	result := map[string][]gdrive.FileMeta{}
	for _, id := range ids {
		result[id] = f.children[id]
	}
	return result, nil
}
func (f *changeTree) GetStartPageToken(context.Context) (string, error) {
	f.starts++
	return "start", nil
}
func (f *changeTree) ListChanges(context.Context, string, int) ([]gdrive.ChangeMeta, string, bool, error) {
	f.polls++
	return f.changes, fmt.Sprint(f.polls), f.truncated, nil
}
func driveFixture() *changeTree {
	return &changeTree{fakeGDriveLister: &fakeGDriveLister{children: map[string][]gdrive.FileMeta{
		"root": {{ID: "a", Name: "A", MimeType: gdrive.FolderMimeType}, {ID: "b", Name: "B", MimeType: gdrive.FolderMimeType}},
		"a":    {{ID: "one", Name: "one.epub"}},
		"b":    {{ID: "two", Name: "two.txt"}},
	}}}
}
func TestDriveBatchFallback(t *testing.T) {
	for _, fail := range []bool{false, true} {
		f := driveFixture()
		f.fail = fail
		books, err := scanGDrive(t.Context(), f, "root")
		if err != nil || len(books) != 2 || len(f.batches) != 2 || len(f.batches[1]) != 2 || fail != (f.single == 2) {
			t.Fatal(books, err, f)
		}
	}
}
func TestDriveChangesCache(t *testing.T) {
	f := driveFixture()
	s := &GDriveScanner{client: f, rootFolderID: "root"}
	scan := func(n int) {
		t.Helper()
		books, err := s.Scan(t.Context(), false)
		if err != nil || len(books) != n {
			t.Fatal(books, err)
		}
	}
	scan(2)
	scan(2)
	if f.starts != 1 || f.polls != 1 || len(f.batches) != 2 || s.pageToken != "1" {
		t.Fatal(f)
	}
	f.changes = []gdrive.ChangeMeta{{FileID: "outside", File: &gdrive.FileMeta{Parents: []string{"other"}}}}
	scan(2)
	if len(f.batches) != 2 || s.pageToken != "2" {
		t.Fatal(f)
	}
	f.children["a"] = append(f.children["a"], gdrive.FileMeta{ID: "sub", Name: "sub", MimeType: gdrive.FolderMimeType})
	f.children["sub"] = []gdrive.FileMeta{{ID: "three", Name: "3.epub"}}
	f.changes = []gdrive.ChangeMeta{{FileID: "sub", File: &gdrive.FileMeta{Parents: []string{"a"}}}}
	scan(3)
	if fmt.Sprint(f.batches[2:]) != "[[a] [sub]]" {
		t.Fatal(f.batches)
	}
	f.children["a"] = nil
	f.changes = []gdrive.ChangeMeta{{FileID: "sub", Removed: true}}
	scan(1)
	if s.folders["sub"] != nil || s.fileToParent["three"] != "" || len(f.batches) != 5 {
		t.Fatal(f)
	}
	f.truncated = true
	scan(1)
	if f.starts != 2 {
		t.Fatal(f)
	}
}
func TestDepthTenImageFolder(t *testing.T) {
	f := driveFixture()
	for i := 0; i < 10; i++ {
		f.children[fmt.Sprint(i)] = []gdrive.FileMeta{{ID: fmt.Sprint(i + 1), Name: "folder", MimeType: gdrive.FolderMimeType}}
	}
	f.children["10"] = []gdrive.FileMeta{{ID: "md", Name: "1.md"}, {ID: "img", Name: "images", MimeType: gdrive.FolderMimeType}}
	f.children["img"] = []gdrive.FileMeta{{ID: "asset", Name: "1.jpg"}}
	books, err := scanGDrive(t.Context(), f, "0")
	if err != nil || len(books) != 1 || books[0].AssetFiles["images/1.jpg"] != "asset" {
		t.Fatal(books, err)
	}
}

type failedBatch struct {
	*changeTree
	failure error
}

func (f failedBatch) ListChildrenBatch(context.Context, []string) (map[string][]gdrive.FileMeta, error) {
	return nil, f.failure
}
func TestBatchErrors(t *testing.T) {
	for _, e := range []*gdrive.APIError{{StatusCode: 400}, {StatusCode: 404}, {StatusCode: 403, Reason: "forbidden"}, {StatusCode: 403, Reason: "userRateLimitExceeded"}, {StatusCode: 403, Reason: "dailyLimitExceeded"}, {StatusCode: 429}, {StatusCode: 503}, {StatusCode: 401}} {
		f := failedBatch{driveFixture(), e}
		err := newDriveTree().fetch(t.Context(), f, []string{"a", "b"})
		isolated := e.StatusCode == 400 || e.StatusCode == 404 || e.Reason == "forbidden"
		if (err == nil) != isolated || isolated != (f.single == 2) {
			t.Error(e, err, f.single)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ScanLocalContext(ctx, t.TempDir()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !IsImageExt("a.svg") || !IsAudioExt("a.ogg") || !IsAudioExt("a.flac") || !IsAudioExt("a.opus") {
		t.Fatal("formats")
	}
}

func TestIncrementalQuotaStops(t *testing.T) {
	f := driveFixture()
	s := &GDriveScanner{client: f, rootFolderID: "root"}
	if _, err := s.Scan(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	f.changes = []gdrive.ChangeMeta{{FileID: "one", File: &gdrive.FileMeta{Parents: []string{"a"}}}}
	s.client = failedBatch{f, &gdrive.APIError{StatusCode: 429}}
	if _, err := s.Scan(t.Context(), false); err == nil || f.starts != 1 || f.single != 0 {
		t.Fatal(err, f.starts, f.single)
	}
}
