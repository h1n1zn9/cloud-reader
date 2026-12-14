package pcqueue

import "testing"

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
