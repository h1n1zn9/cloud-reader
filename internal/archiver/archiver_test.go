package archiver

import (
	"cloud-reader/internal/config"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestStrictCloudDelivery(t *testing.T) {
	for _, status := range []int{503, 200} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			w.WriteHeader(status)
			io.WriteString(w, `{"ok":true,"success":true}`)
		}))
		defer srv.Close()
		dir := t.TempDir()
		m := Manager{cfg: &config.Config{GDriveUploadURL: srv.URL, GDriveFolderID: "folder"}, archive: dir, httpClient: srv.Client()}
		src := filepath.Join(dir, "tmp")
		if e := os.WriteFile(src, []byte("test"), 0600); e != nil {
			t.Fatal(e)
		}
		j := new(Job)
		_, e := m.deliverFileResult(context.Background(), j, src, "", "out", "text/plain")
		if (e != nil) != (status == 503) || status == 200 && j.Destination != "gdrive" {
			t.Fatal(status, e, j.Destination)
		}
		if _, err := os.Stat(filepath.Join(dir, "out")); !os.IsNotExist(err) {
			t.Fatal("local fallback")
		}
	}
}

func TestArchiveQueueLimits(t *testing.T) {
	m := localNovelManager(t)
	m.queue = make(chan jobTask, 1)
	for i := range 25 {
		id := strconv.Itoa(i)
		j := &Job{ID: id, Status: "running"}
		if i == 4 || i == 7 {
			j.Status = "done"
		}
		m.jobs = append(m.jobs, j)
		m.jobMap[id] = j
	}
	got, err := m.Start(StartRequest{SourceID: m.srcMgr.ListSources()[0].ID, BookName: "Test", Chapters: make([]ChapterInput, 81), ItemType: 1})
	if err != nil || got.Total != 80 || !strings.Contains(got.PartialNote, "80/81") || m.jobMap["4"] != nil || m.jobMap["0"] == nil || m.jobMap["7"] == nil || got == m.jobMap[got.ID] {
		t.Fatal(got, err)
	}
}
func TestSafeNameLimits(t *testing.T) {
	for _, n := range []string{"CON", "prn.txt", "Aux", "NUL", "com1", "LPT9.ext"} {
		if SafeFileName(n) != "_"+n {
			t.Error(n)
		}
	}
	for _, c := range []string{"a", "書", "😀"} {
		s := strings.Repeat(c, 70)
		a := SafeFileName(s + "a")
		if len(a) > 180 || len([]rune(a)) > 70 || a == SafeFileName(s+"b") || a != SafeFileName(s+"a") {
			t.Error(a)
		}
	}
}

func TestStageSameNameRollback(t *testing.T) {
	stage := stagingArea{dir: t.TempDir()}
	root := t.TempDir()
	dest := func(f stagedFile) string { return filepath.Join(root, f.subPath, f.filename) }
	for _, sub := range []string{"one", "two", "fail"} {
		f := stagedFile{subPath: sub, filename: "same.jpg"}
		stage.files = append(stage.files, f)
		if err := os.Mkdir(filepath.Dir(dest(f)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest(f), []byte(sub), 0600); err != nil {
			t.Fatal(err)
		}
	}
	err := stage.commit(func(f stagedFile) (string, error) {
		if f.subPath == "fail" {
			return "", io.ErrUnexpectedEOF
		}
		return dest(f), os.WriteFile(dest(f), []byte("new"), 0600)
	}, dest)
	if err == nil {
		t.Fatal("expected rollback")
	}
	for _, f := range stage.files {
		if raw, err := os.ReadFile(dest(f)); err != nil || string(raw) != f.subPath {
			t.Fatal(f, err)
		}
	}
}
