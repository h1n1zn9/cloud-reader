package reader

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"

	"cloud-reader/internal/library"
)

type MangaPageInfo struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Size  uint64 `json:"size"`
}

func ListCBZPages(zc *ZipCache, book library.Book) ([]MangaPageInfo, []*zip.File, error) {
	arch, err := zc.OpenArchive(book)
	if err != nil {
		return nil, nil, err
	}
	defer arch.Release()
	pages, files := arch.CBZPages()
	return pages, files, nil
}

// ReadZipFileBytes reads a ZIP entry into memory with exact pre-allocation when size is known.
func ReadZipFileBytes(f *zip.File, maxBytes int64) ([]byte, string, error) {
	return (*CachedArchive)(nil).ReadEntryBytes(context.Background(), f, maxBytes)
}

func (a *CachedArchive) ReadEntryBytes(ctx context.Context, f *zip.File, maxBytes int64) ([]byte, string, error) {
	rc, err := a.openEntry(ctx, f)
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()

	if maxBytes <= 0 {
		maxBytes = 32 << 20
	}
	initCap := int64(4096)
	if f.UncompressedSize64 > 0 && f.UncompressedSize64 <= uint64(maxBytes) {
		initCap = int64(f.UncompressedSize64)
	}
	buf := bytes.NewBuffer(make([]byte, 0, initCap))
	if _, err := io.Copy(buf, io.LimitReader(rc, maxBytes)); err != nil {
		return nil, "", fmt.Errorf("read zip entry %s: %w", f.Name, err)
	}
	return buf.Bytes(), ContentTypeForName(f.Name), nil
}

// OpenZipFileStream opens a streaming reader for a ZIP entry so HTTP handlers can
// pipe large manga pages and EPUB illustrations directly to the client with 32 KB RAM.
func OpenZipFileStream(f *zip.File) (io.ReadCloser, string, int64, error) {
	return (*CachedArchive)(nil).OpenEntryStream(context.Background(), f)
}

func (a *CachedArchive) OpenEntryStream(ctx context.Context, f *zip.File) (io.ReadCloser, string, int64, error) {
	rc, err := a.openEntry(ctx, f)
	if err != nil {
		return nil, "", 0, err
	}
	size := int64(f.UncompressedSize64)
	return rc, ContentTypeForName(f.Name), size, nil
}
