package pcqueue

import "testing"

func TestQueuePreservesWork(t *testing.T) {
	q := NewManager(t.TempDir())
	for i := 0; i < 60; i++ {
		q.tasks = append(q.tasks, &Task{Status: "pending"})
	}
	first := q.tasks[0]
	q.tasks[23].Status = "done"
	if _, err := q.Enqueue(EnqueueRequest{URL: "https://example.org"}); err != nil {
		t.Fatal(err)
	}
	if len(q.tasks) != 60 || q.tasks[0] != first {
		t.Fatal("lost pending task")
	}
	if _, err := q.Enqueue(EnqueueRequest{URL: "https://example.org/2"}); err != nil {
		t.Fatal(err)
	}
	if len(q.tasks) != 61 {
		t.Fatal("active queue truncated")
	}
}
