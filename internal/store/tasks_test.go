package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestTasksAreStoredChangedAndDeleted(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if list, err := st.ListTasks(); err != nil || len(list) != 0 {
		t.Fatalf("an empty store lists %v %v", list, err)
	}
	// A board's key sorts beside the tasks' and is no task.
	if _, err := st.SaveBoard("/x", []byte(`{}`), 0); err != nil {
		t.Fatal(err)
	}
	rev := st.Rev()
	task := &Task{ID: "t1", Chat: "c1", Title: "Watch", Instructions: "Look", EveryS: 3600, State: TaskActive, NextRunAt: 5}
	if err := st.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	if st.Rev() == rev {
		t.Fatal("a new task did not move the revision: the lists would not learn of it")
	}
	if err := st.CreateTask(&Task{ID: "t1"}); err == nil {
		t.Fatal("a second task with the same id was taken")
	}
	if err := st.CreateTask(&Task{ID: "t2", Chat: "c2", State: TaskPaused}); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListTasks()
	if err != nil || len(list) != 2 || list[0].ID != "t1" || list[1].ID != "t2" {
		t.Fatalf("list %+v %v", list, err)
	}
	got, err := st.UpdateTask("t1", func(t *Task) error {
		t.Run = &TaskRun{N: 1, Chat: "r1", StartedAt: 10}
		t.AddPost("news", 11)
		return nil
	})
	if err != nil || got.Run == nil || got.Run.Posted != 1 || got.Posted != 1 || len(got.Posts) != 1 {
		t.Fatalf("update %+v %v", got, err)
	}
	// A change that fails changes nothing.
	if _, err := st.UpdateTask("t1", func(t *Task) error { t.Title = "no"; return errors.New("refused") }); err == nil {
		t.Fatal("a failed change went through")
	}
	if again, _ := st.GetTask("t1"); again.Title != "Watch" || again.Run == nil {
		t.Fatalf("after a failed change %+v", again)
	}
	if _, err := st.UpdateTask("gone", func(*Task) error { return nil }); !errors.Is(err, ErrTaskGone) {
		t.Fatalf("a change to a missing task: %v", err)
	}
	if err := st.DeleteTask("t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetTask("t1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a deleted task: %v", err)
	}
}

func TestTaskHistoryAndPostsStayBounded(t *testing.T) {
	var task Task
	for i := 1; i <= TaskHistory+5; i++ {
		task.Run = &TaskRun{N: i, Chat: fmt.Sprint("r", i)}
		task.AddPost(fmt.Sprint("post ", i), int64(i))
		if r := task.Finish(RunCompleted, "ok", "", int64(i)); r == nil || r.N != i {
			t.Fatalf("run %d finished as %+v", i, r)
		}
	}
	if len(task.History) != TaskHistory || task.History[0].N != 6 || task.History[TaskHistory-1].N != TaskHistory+5 {
		t.Fatalf("history %d, first %d", len(task.History), task.History[0].N)
	}
	if len(task.Posts) != TaskPosts || task.Posts[TaskPosts-1].Run != TaskHistory+5 || task.Posted != TaskHistory+5 {
		t.Fatalf("posts %+v, %d in all", task.Posts, task.Posted)
	}
	if task.Finish(RunCompleted, "", "", 0) != nil {
		t.Fatal("a task with no run going on finished one")
	}
}
