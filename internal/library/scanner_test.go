package library

import (
	"context"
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
