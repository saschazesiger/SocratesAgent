package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestSubagentsAreStoredChangedAndDeleted(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// A task's key sorts near and is no subagent.
	if err := st.CreateTask(&Task{ID: "t1", Chat: "c1", State: TaskActive}); err != nil {
		t.Fatal(err)
	}
	rev := st.Rev()
	a := &Subagent{ID: "sub_1", Chat: "c1", Child: "k1", Title: "Review", Harness: "codex", State: SubagentRunning, Jobs: 1}
	if err := st.CreateSubagent(a); err != nil {
		t.Fatal(err)
	}
	if st.Rev() == rev {
		t.Fatal("a new subagent did not move the revision")
	}
	if err := st.CreateSubagent(&Subagent{ID: "sub_1"}); err == nil {
		t.Fatal("a second subagent with the same id was taken")
	}
	list, err := st.ListSubagents()
	if err != nil || len(list) != 1 || list[0].ID != "sub_1" || !list[0].Running() {
		t.Fatalf("list %+v %v", list, err)
	}
	got, err := st.UpdateSubagent("sub_1", func(a *Subagent) error {
		a.State, a.Report = SubagentDone, "Found it."
		return nil
	})
	if err != nil || !got.Undelivered() || got.Report != "Found it." {
		t.Fatalf("update %+v %v", got, err)
	}
	stop := errors.New("no")
	if _, err := st.UpdateSubagent("sub_1", func(a *Subagent) error { a.Delivered = DeliveredTool; return stop }); !errors.Is(err, stop) {
		t.Fatalf("a refused change: %v", err)
	}
	if again, _ := st.GetSubagent("sub_1"); again.Delivered != "" {
		t.Fatal("a refused change was written")
	}
	if _, err := st.UpdateSubagent("nope", func(*Subagent) error { return nil }); !errors.Is(err, ErrSubagentGone) {
		t.Fatalf("a change to a missing subagent: %v", err)
	}
	if err := st.DeleteSubagent("sub_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSubagent("sub_1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
	if tasks, _ := st.ListTasks(); len(tasks) != 1 {
		t.Fatalf("the task went with the subagent: %v", tasks)
	}
}
