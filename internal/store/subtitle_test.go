package store

import (
	"path/filepath"
	"testing"
)

// A line the model wrote for a state the chat has left is not saved, and
// one the person wrote meanwhile is not replaced.
func TestASubtitleIsSavedOnlyForTheStateItWasWrittenFor(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	row := &Session{ID: "c1", Harness: "fake", Workdir: "/", WorkdirMode: WorkdirCustom,
		State: StateRunning, Kind: KindChat, Status: StatusBackground}
	if err := st.CreateSession(row); err != nil {
		t.Fatal(err)
	}
	if err := st.ResetSubtitle("c1", "busy"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAutoSubtitle("c1", "idle", "stale"); err == nil {
		t.Fatal("a line for another state was saved")
	}
	if err := st.SetUserSubtitle("c1", "mine", "busy"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAutoSubtitle("c1", "busy", "the model's"); err == nil {
		t.Fatal("the person's line was replaced")
	}
	if got, _ := st.GetSession("c1"); got.Subtitle != "mine" {
		t.Fatalf("subtitle %q", got.Subtitle)
	}
	if err := st.ResetSubtitle("c1", "idle"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAutoSubtitle("c1", "idle", "fresh"); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetSession("c1"); got.Subtitle != "fresh" || got.SubtitleSource != SubtitleAuto {
		t.Fatalf("subtitle %q by %q", got.Subtitle, got.SubtitleSource)
	}
}
