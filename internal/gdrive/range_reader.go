package gdrive

import (
	"context"
	"io"
	"sync"
	"time"
)

const (
	defaultChunkSize = 64 * 1024 // 64 KB chunks: ideal for ZIP Central Directory + entry headers
	maxCachedChunks  = 24        // ~1.5 MB max RAM per open ZIP file
)

type chunkCall struct {
	done chan struct{}
	data []byte
	err  error
}

// RangeReaderAt implements io.ReaderAt over Google Drive HTTP Range requests.
// Opening a 300 MB CBZ or EPUB only fetches ~64 KB from the tail of the file!
// Uses per-chunk singleflight deduplication and true LRU eviction so hot ZIP
// Central Directory chunks stay resident under concurrent mobile requests.
type RangeReaderAt struct {
	client *Client
	fileID string
	size   int64

	mu       sync.Mutex
	chunks   map[int64][]byte
	order    []int64
	inflight map[int64]*chunkCall
}

func NewRangeReaderAt(client *Client, fileID string, size int64) *RangeReaderAt {
	return &RangeReaderAt{
		client:   client,
		fileID:   fileID,
		size:     size,
		chunks:   make(map[int64][]byte, maxCachedChunks),
		inflight: make(map[int64]*chunkCall),
	}
}

func (r *RangeReaderAt) Size() int64 {
	return r.size
}

func (r *RangeReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, io.ErrUnexpectedEOF
	}
	if off >= r.size {
		return 0, io.EOF
	}

	want := len(p)
	if off+int64(want) > r.size {
		want = int(r.size - off)
	}

	// For large sequential reads (e.g. fetching a full 400KB manga page inside CBZ),
	// bypass small chunking and do one single direct HTTP Range request!
	if want > defaultChunkSize*2 {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		data, err := r.client.FetchRange(ctx, r.fileID, off, off+int64(want)-1)
		if err != nil {
			return 0, err
		}
		n := copy(p, data)
		if n < len(p) && off+int64(n) >= r.size {
			return n, io.EOF
		}
		if n < len(p) {
			return n, io.ErrUnexpectedEOF
		}
		return n, nil
	}

	totalRead := 0
	for totalRead < want {
		curOff := off + int64(totalRead)
		chunkIdx := curOff / defaultChunkSize
		chunkStart := chunkIdx * defaultChunkSize
		chunkData, err := r.getChunk(chunkIdx, chunkStart)
		if err != nil {
			return totalRead, err
		}

		inChunk := int(curOff - chunkStart)
		if inChunk >= len(chunkData) {
			break
		}
		n := copy(p[totalRead:want], chunkData[inChunk:])
		totalRead += n
		if n == 0 {
			break
		}
	}

	if totalRead < len(p) && off+int64(totalRead) >= r.size {
		return totalRead, io.EOF
	}
	if totalRead < len(p) {
		return totalRead, io.ErrUnexpectedEOF
	}
	return totalRead, nil
}

func (r *RangeReaderAt) touchLocked(chunkIdx int64) {
	n := len(r.order)
	if n > 0 && r.order[n-1] == chunkIdx {
		return
	}
	for i, k := range r.order {
		if k == chunkIdx {
			copy(r.order[i:], r.order[i+1:])
			r.order[n-1] = chunkIdx
			return
		}
	}
}

func (r *RangeReaderAt) getChunk(chunkIdx, chunkStart int64) ([]byte, error) {
	r.mu.Lock()
	if data, ok := r.chunks[chunkIdx]; ok {
		r.touchLocked(chunkIdx)
		r.mu.Unlock()
		return data, nil
	}
	if call, ok := r.inflight[chunkIdx]; ok {
		r.mu.Unlock()
		<-call.done
		return call.data, call.err
	}
	call := &chunkCall{done: make(chan struct{})}
	r.inflight[chunkIdx] = call
	r.mu.Unlock()

	chunkEnd := chunkStart + defaultChunkSize - 1
	if chunkEnd >= r.size {
		chunkEnd = r.size - 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	data, err := r.client.FetchRange(ctx, r.fileID, chunkStart, chunkEnd)
	cancel()

	r.mu.Lock()
	if err == nil {
		if _, exists := r.chunks[chunkIdx]; !exists {
			if len(r.order) >= maxCachedChunks {
				evict := r.order[0]
				copy(r.order, r.order[1:])
				r.order = r.order[:len(r.order)-1]
				delete(r.chunks, evict)
			}
			r.chunks[chunkIdx] = data
			r.order = append(r.order, chunkIdx)
		} else {
			r.touchLocked(chunkIdx)
		}
	}
	call.data = data
	call.err = err
	delete(r.inflight, chunkIdx)
	close(call.done)
	r.mu.Unlock()
	return data, err
}
