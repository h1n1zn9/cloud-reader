package gdrive

import (
	"context"
	"errors"
	"io/fs"
	"testing"
)

func TestDriveClassification(t *testing.T) {
	err := driveReadError("list", 403, []byte(`{"error":{"errors":[{"reason":"sharingRateLimitExceeded"}]}}`))
	var api *APIError
	if !errors.As(err, &api) || api.Op != "list" || api.StatusCode != 403 || api.Reason != "sharingRateLimitExceeded" || IsBatchIsolatable(err) {
		t.Fatal(err)
	}
	missing := driveReadError("list", 404, nil)
	if !errors.Is(missing, fs.ErrNotExist) || !IsBatchIsolatable(missing) || IsBatchIsolatable(errors.Join(missing, context.DeadlineExceeded)) {
		t.Fatal(missing)
	}
}
