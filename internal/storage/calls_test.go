package storage

import (
	"errors"
	"testing"
	"time"
)

func TestCallFlow(t *testing.T) {
	st := openTemp(t)
	const chat = int64(-700)
	st.EnsureChat(chat, 1)
	a, _, _ := st.RegisterPlayer(chat, 1, "Anna")
	b, _, _ := st.RegisterPlayer(chat, 2, "Bob")
	c, _, _ := st.RegisterPlayer(chat, 3, "Cid")
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)

	id, err := st.CreateCall(chat, b.ID, "medium", "hardcore", now.Add(30*time.Minute),
		[]int64{a.ID, b.ID, c.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateCall(chat, a.ID, "easy", "hardcore", now.Add(time.Hour), []int64{a.ID}); !errors.Is(err, ErrCallOpen) {
		t.Fatalf("second open call: want ErrCallOpen, got %v", err)
	}

	votes, _ := st.CallVotes(id)
	if len(votes) != 3 || votes[0].Player.ID != b.ID || votes[0].Answer != "yes" {
		t.Fatalf("caller first and already yes, got %+v", votes)
	}
	if CallReady(votes) {
		t.Fatal("not ready with two members silent")
	}

	stranger, _, _ := st.RegisterPlayer(chat, 4, "Dan")
	if ok, _ := st.VoteCall(id, stranger.ID, "yes"); ok {
		t.Error("a player who joined after the call is not a member")
	}
	for _, p := range []*Player{a, c} {
		if ok, err := st.VoteCall(id, p.ID, "yes"); !ok || err != nil {
			t.Fatalf("vote %s: %v %v", p.Name, ok, err)
		}
	}
	votes, _ = st.CallVotes(id)
	if !CallReady(votes) || len(CallWaiting(votes)) != 0 {
		t.Fatalf("all yes must be ready, got %+v", votes)
	}

	// Two last taps at once: only one starts the room.
	first, _ := st.SetCallStatus(id, "open", "started")
	second, _ := st.SetCallStatus(id, "open", "started")
	if !first || second {
		t.Fatalf("claim: first=%v second=%v", first, second)
	}
	if ok, _ := st.VoteCall(id, a.ID, "no"); ok {
		t.Error("a started call takes no more votes")
	}
	// A new call can open once the old one is not open.
	if _, err := st.CreateCall(chat, a.ID, "easy", "hardcore", now.Add(time.Hour), []int64{a.ID}); err != nil {
		t.Fatalf("call after a started one: %v", err)
	}
}

func TestExpireCalls(t *testing.T) {
	st := openTemp(t)
	const chat = int64(-701)
	st.EnsureChat(chat, 1)
	a, _, _ := st.RegisterPlayer(chat, 1, "Anna")
	b, _, _ := st.RegisterPlayer(chat, 2, "Bob")
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)
	id, _ := st.CreateCall(chat, a.ID, "medium", "hardcore", now.Add(30*time.Minute), []int64{a.ID, b.ID})

	if got, _ := st.ExpireCalls(now.Add(29 * time.Minute)); len(got) != 0 {
		t.Fatalf("too early, got %+v", got)
	}
	got, err := st.ExpireCalls(now.Add(30 * time.Minute))
	if err != nil || len(got) != 1 || got[0].ID != id || got[0].Status != "expired" {
		t.Fatalf("expire: %+v %v", got, err)
	}
	if again, _ := st.ExpireCalls(now.Add(time.Hour)); len(again) != 0 {
		t.Fatalf("expired once only, got %+v", again)
	}
	if open, _ := st.OpenCall(chat); open != nil {
		t.Fatalf("no open call after expiry, got %+v", open)
	}
}
