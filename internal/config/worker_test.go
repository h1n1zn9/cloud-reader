package config

import "testing"

func TestWorkerSecretIndependent(t *testing.T) {
	t.Setenv("APP_PASSWORD", "pw")
	t.Setenv("GDRIVE_UPLOAD_SECRET", "upload")
	t.Setenv("PC_WORKER_SECRET", "")
	if Load().PCWorkerSecret != "" {
		t.Fatal("worker secret inherited another credential")
	}
}
