package library

import (
	"cloud-reader/internal/gdrive"
	"context"
	"errors"
	"testing"
)

type partialTree struct{}

func (partialTree) ListChildren(ctx context.Context, id string) ([]gdrive.FileMeta, error) {
	switch id {
	case "root":
		return []gdrive.FileMeta{{ID: "bad", Name: "bad", MimeType: gdrive.FolderMimeType}, {ID: "ok", Name: "ok", MimeType: gdrive.FolderMimeType}}, nil
	case "ok":
		return []gdrive.FileMeta{{ID: "new", Name: "new.epub"}}, ctx.Err()
	default:
		return nil, errors.New("denied")
	}
}
func TestPartialDriveScan(t *testing.T) {
	books, err := scanGDrive(context.Background(), partialTree{}, "root")
	if err == nil || len(books) != 1 || books[0].SourceID != "new" {
		t.Fatal(books, err)
	}
}
