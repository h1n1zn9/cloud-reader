package archiver

import (
	"cloud-reader/internal/config"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
