//go:build linux

package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/store"
	"github.com/saschazesiger/SocratesAgent/internal/termux"
)

// waitSubtitle waits until a chat's row passes ok, and returns it.
func (c *chatEnv) waitSubtitle(t *testing.T, id, what string, ok func(*store.Session) bool) *store.Session {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		row, err := c.store.GetSession(id)
		if err != nil {
			t.Fatal(err)
		}
		if ok(row) {
			return row
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: the subtitle is %q by %q, for %q", what, row.Subtitle, row.SubtitleSource, row.SubtitleFor)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func subtitleIs(line, by string) func(*store.Session) bool {
	return func(row *store.Session) bool { return row.Subtitle == line && row.SubtitleSource == by }
}

// A chat filed into Background is given a line under its name that says
// where it stands, and a new one each time its state changes; a line the
// person wrote stands until then and goes with it. Out of Background a chat
// has none, and none can be written.
func TestAChatInBackgroundSaysWhereItStands(t *testing.T) {
	c := newChatEnv(t, time.Hour)
	c.srv.subtitles.settle, c.srv.subtitles.settleBusy = 10*time.Millisecond, 10*time.Millisecond
	gw := c.withGateway(t)
	gw.always("Waiting for the next message")
	// Named by the person, so the namer asks for nothing but subtitles.
	code, body := c.post(t, "/api/chats", map[string]any{"client_id": "sub", "harness": "fake",
		"workdir_mode": "custom", "workdir": c.data, "title": "Watch the deploy"})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, body)
	}
	id := body["session"].(map[string]any)["id"].(string)
	c.send(t, id, "m1", "Watch the deploy of the API")
	c.waitJournal(t, id, 10*time.Second, "the first turn", turnsEnded(1))
	time.Sleep(100 * time.Millisecond)
	if row, _ := c.store.GetSession(id); row.Subtitle != "" || gw.count() != 0 {
		t.Fatalf("a chat in progress got a subtitle %q after %d calls", row.Subtitle, gw.count())
	}

	// Filed into Background: a line for the chat at rest.
	if res, body := c.do(t, c.client, "POST", "/api/sessions/"+id+"/file", `{"status":"background"}`); res.StatusCode != http.StatusOK {
		t.Fatalf("file: %d %v", res.StatusCode, body)
	}
	row := c.waitSubtitle(t, id, "filed", subtitleIs("Waiting for the next message", store.SubtitleAuto))
	if row.SubtitleFor != string(termux.StateIdle) {
		t.Fatalf("written for %q", row.SubtitleFor)
	}
	asked := gw.seen()[gw.count()-1].last()
	for _, want := range []string{"background job", "\"Watch the deploy\"", "finished its turn",
		"The first message:\nWatch the deploy of the API", "The latest exchange:"} {
		if !strings.Contains(asked, want) {
			t.Fatalf("the model was not told %q:\n%s", want, asked)
		}
	}

	// The person's own line, in its JSON too.
	res, answer := c.do(t, c.client, "PUT", "/api/sessions/"+id+"/subtitle", `{"subtitle":"  Ask Anna about   the keys "}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("set: %d %v", res.StatusCode, answer)
	}
	if s := answer["session"].(map[string]any); s["subtitle"] != "Ask Anna about the keys" || s["subtitle_source"] != "user" {
		t.Fatalf("answered %v", s)
	}

	// The chat works again: the person's line goes, and a new one comes
	// once it rests.
	gw.always("Deploy finished, two warnings left")
	c.send(t, id, "m2", "And now?")
	c.waitJournal(t, id, 10*time.Second, "the second turn", turnsEnded(2))
	c.waitSubtitle(t, id, "after the turn", subtitleIs("Deploy finished, two warnings left", store.SubtitleAuto))

	// Taken away by hand, it is written again.
	gw.always("Two warnings to look at")
	if res, body := c.do(t, c.client, "PUT", "/api/sessions/"+id+"/subtitle", `{"subtitle":""}`); res.StatusCode != http.StatusOK {
		t.Fatalf("clear: %d %v", res.StatusCode, body)
	}
	c.waitSubtitle(t, id, "cleared", subtitleIs("Two warnings to look at", store.SubtitleAuto))

	// A task that runs on puts the chat on the Recurring shelf, where its
	// line is the next run: no line about its state is asked for.
	task := store.Task{ID: "deploy-watch", Chat: id, Title: "Deploy watch", Instructions: "Check the deploy.", EveryS: 3600, State: store.TaskActive, NextRunAt: time.Now().Add(time.Hour).UnixMilli()}
	if err := c.store.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	calls := gw.count()
	if res, body := c.do(t, c.client, "PUT", "/api/sessions/"+id+"/subtitle", `{"subtitle":""}`); res.StatusCode != http.StatusOK {
		t.Fatalf("clear with a task: %d %v", res.StatusCode, body)
	}
	time.Sleep(300 * time.Millisecond)
	if row, _ := c.store.GetSession(id); row.Subtitle != "" || gw.count() != calls {
		t.Fatalf("a chat with a running task got a subtitle %q after %d calls", row.Subtitle, gw.count()-calls)
	}
	if err := c.store.DeleteTask(task.ID); err != nil {
		t.Fatal(err)
	}

	// Out of Background, none - and none can be set.
	if res, body := c.do(t, c.client, "POST", "/api/sessions/"+id+"/file", `{"status":"in_progress"}`); res.StatusCode != http.StatusOK {
		t.Fatalf("file: %d %v", res.StatusCode, body)
	}
	c.waitSubtitle(t, id, "in progress", subtitleIs("", ""))
	if res, _ := c.do(t, c.client, "PUT", "/api/sessions/"+id+"/subtitle", `{"subtitle":"x"}`); res.StatusCode != http.StatusConflict {
		t.Fatalf("a subtitle out of Background: %d", res.StatusCode)
	}
}

func TestCleanSubtitle(t *testing.T) {
	for in, want := range map[string]string{
		"\"Deploy finished, two warnings left.\"": "Deploy finished, two warnings left",
		"**Waiting** for CI\nmore":                "Waiting for CI",
		strings.Repeat("word ", 40):               strings.TrimSpace(strings.Repeat("word ", 18)) + "…",
	} {
		if got := cleanSubtitle(in); got != want {
			t.Errorf("cleanSubtitle(%q) = %q, want %q", in, got, want)
		}
	}
}
