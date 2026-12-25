package archiver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// stagedFile is one fully-built output waiting in a staging directory.
// Nothing is delivered to its final destination until the whole volume
// (all chapters + images) has been built and validated, so a missing
// image or other failure never exposes a partial book.
type stagedFile struct {
	local    string // path inside the staging dir
	subPath  string // destination sub-path (slash-separated)
	filename string
	mime     string
}

type stagingArea struct {
	dir   string
	files []stagedFile
	seq   int
}

func newStagingArea(tag string) (*stagingArea, error) {
	dir, err := os.MkdirTemp("", "cr_stage_"+sanitizeStageTag(tag)+"_")
	if err != nil {
		return nil, err
	}
	return &stagingArea{dir: dir}, nil
}

func sanitizeStageTag(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "job"
	}
	return b.String()
}

// cleanup removes the staging directory and everything in it. Safe to
// call multiple times; intended as a defer on every exit path.
func (s *stagingArea) cleanup() {
	if s != nil && s.dir != "" {
		_ = os.RemoveAll(s.dir)
		s.dir = ""
		s.files = nil
	}
}

// write stores data in staging and queues it for commit.
func (s *stagingArea) write(data []byte, subPath, filename, mime string) error {
	s.seq++
	local := filepath.Join(s.dir, fmt.Sprintf("%04d_%s", s.seq, safeFileName(filename)))
	if err := os.WriteFile(local, data, 0o644); err != nil {
		return err
	}
	s.files = append(s.files, stagedFile{local: local, subPath: subPath, filename: filename, mime: mime})
	return nil
}

// adopt moves an already-built file (e.g. a validated EPUB tmp file)
// into staging and queues it for commit.
func (s *stagingArea) adopt(srcPath, subPath, filename, mime string) error {
	s.seq++
	local := filepath.Join(s.dir, fmt.Sprintf("%04d_%s", s.seq, safeFileName(filename)))
	if err := os.Rename(srcPath, local); err != nil {
		// Cross-filesystem: copy then remove the original.
		if cerr := copyFile(srcPath, local); cerr != nil {
			return cerr
		}
		_ = os.Remove(srcPath)
	}
	s.files = append(s.files, stagedFile{local: local, subPath: subPath, filename: filename, mime: mime})
	return nil
}

// deliverFunc delivers one staged file and returns the local destination
// path when it landed on local disk ("" for remote upload).
type deliverFunc func(f stagedFile) (localDst string, err error)

// commit delivers every staged file. On failure it removes local files
// delivered by this commit and restores any pre-existing local files
// they overwrote, so the destination is left as it was. Remote uploads
// already completed cannot be rolled back (the Apps Script bridge has
// no delete); validation happens before commit to minimise that window.
func (s *stagingArea) commit(deliver deliverFunc, localDstFor func(f stagedFile) string) error {
	type delivered struct {
		dst    string
		backup string // staged copy of the overwritten file, "" if none
	}
	var done []delivered
	rollback := func() {
		for i := len(done) - 1; i >= 0; i-- {
			d := done[i]
			if d.dst == "" {
				continue
			}
			_ = os.Remove(d.dst)
			if d.backup != "" {
				_ = copyFile(d.backup, d.dst)
			}
		}
	}
	for _, f := range s.files {
		var backup string
		if localDstFor != nil {
			if dst := localDstFor(f); dst != "" {
				if _, err := os.Stat(dst); err == nil {
					backup = filepath.Join(s.dir, fmt.Sprintf("backup_%s", safeFileName(f.filename)))
					if err := copyFile(dst, backup); err != nil {
						rollback()
						return fmt.Errorf("staging backup %s: %w", f.filename, err)
					}
				}
			}
		}
		localDst, err := deliver(f)
		if err != nil {
			rollback()
			return err
		}
		done = append(done, delivered{dst: localDst, backup: backup})
	}
	return nil
}

// commitToManager commits via Manager.deliverFileResult.
func (s *stagingArea) commitToManager(ctx context.Context, m *Manager, j *Job) error {
	return s.commit(
		func(f stagedFile) (string, error) {
			return m.deliverFileResult(ctx, j, f.local, f.subPath, f.filename, f.mime)
		},
		func(f stagedFile) string {
			return filepath.Join(m.archive, filepath.FromSlash(f.subPath), f.filename)
		},
	)
}
