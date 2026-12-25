package pcqueue

import (
	"sync"
	"testing"

	"cloud-reader/internal/archiver"
)

func TestPCQueueLifecycleAndPersistence(t *testing.T) {
	dir := t.TempDir()
	q := NewManager(dir)

	task, err := q.Enqueue(EnqueueRequest{
		URL:    "https://tw.linovelib.com/novel/2979.html",
		Format: "epub",
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if task.Status != "pending" || task.ItemType != 2 || task.Format != "epub" {
		t.Fatalf("unexpected enqueued task: %+v", task)
	}

	claimed := q.ClaimNext("HomePC")
	if claimed == nil || claimed.ID != task.ID || claimed.Status != "running" {
		t.Fatalf("unexpected claimed task: %+v", claimed)
	}
	if online, name, _ := q.WorkerStatus(); !online || name != "HomePC" {
		t.Fatalf("expected worker HomePC online, got online=%v name=%q", online, name)
	}

	// Second claim should return nil while no pending tasks remain
	if second := q.ClaimNext("HomePC"); second != nil {
		t.Fatalf("expected nil on empty pending queue, got %+v", second)
	}

	if _, err := q.Report(task.ID, "running", 15, 30, 16, "下載中", "", "Silent Witch"); err != nil {
		t.Fatalf("Report running: %v", err)
	}
	if _, err := q.Report(task.ID, "done", 30, 30, 31, "上傳完成", "", "Silent Witch"); err != nil {
		t.Fatalf("Report: %v", err)
	}

	// Reload from disk and verify persistence + cursor
	q2 := NewManager(dir)
	list := q2.ListSlim()
	if len(list) != 1 || list[0].Status != "done" || list[0].BookName != "Silent Witch" || list[0].Cursor != 31 {
		t.Fatalf("unexpected reloaded list: %+v", list)
	}
}

func TestPCQueueImageStatsExecutedVsNotRun(t *testing.T) {
	q := NewManager(t.TempDir())
	task, err := q.Enqueue(EnqueueRequest{URL: "https://example.com/book", Format: "epub"})
	if err != nil {
		t.Fatal(err)
	}
	if task.ImageStats != nil {
		t.Fatal("new task stats must be nil (not executed)")
	}
	// Report without stats preserves nil.
	if _, err := q.Report(task.ID, "running", 1, 10, 2, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if got := q.ListSlim()[0].ImageStats; got != nil {
		t.Fatalf("absent stats must stay nil, got %+v", got)
	}
	// Executed with zero images is stored distinctly.
	ran := &archiver.ImageStats{Executed: true}
	if _, err := q.Report(task.ID, "running", 2, 10, 3, "", "", "", ran); err != nil {
		t.Fatal(err)
	}
	if got := q.ListSlim()[0].ImageStats; got == nil || !got.Executed || got.Expected != 0 {
		t.Fatalf("executed zero lost: %+v", got)
	}
	// Explicit not-executed must not erase executed stats.
	notRun := &archiver.ImageStats{Executed: false}
	if _, err := q.Report(task.ID, "running", 3, 10, 4, "", "", "", notRun); err != nil {
		t.Fatal(err)
	}
	if got := q.ListSlim()[0].ImageStats; got == nil || !got.Executed {
		t.Fatalf("not-executed erased executed stats: %+v", got)
	}
}

func TestPCQueueConcurrentReportList(t *testing.T) {
	q := NewManager(t.TempDir())
	task, err := q.Enqueue(EnqueueRequest{URL: "https://example.com/book", Format: "epub"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for k := 0; k < 50; k++ {
				st := &archiver.ImageStats{Executed: true, Expected: n, FailedChapters: []string{"c"}}
				_, _ = q.Report(task.ID, "running", k, 100, k+1, "", "", "", st)
				for _, listed := range q.ListSlim() {
					if listed.ImageStats != nil {
						listed.ImageStats.FailedChapters = append(listed.ImageStats.FailedChapters, "x")
					}
				}
			}
		}(i)
	}
	wg.Wait()
}
