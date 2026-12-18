package watch

import "testing"

func TestWatchTracksChanges(t *testing.T) {
	w := New(1)
	if w.HasChanged() {
		t.Error("initial value should count as seen")
	}

	w.Send(2)
	w.Send(3) // latest value wins
	if !w.HasChanged() {
		t.Error("expected a pending change")
	}
	if got := w.Get(); got != 3 {
		t.Errorf("Get = %d, want 3", got)
	}
	if got := w.Take(); got != 3 || w.HasChanged() {
		t.Errorf("Take = %d, changed=%v", got, w.HasChanged())
	}
}

func TestWatchNotify(t *testing.T) {
	w := New(0)
	select {
	case <-w.Notify():
		t.Fatal("no notification before Send")
	default:
	}

	w.Send(1)
	w.Send(2) // coalesced into a single token, never blocks
	select {
	case <-w.Notify():
	default:
		t.Fatal("expected a notification after Send")
	}
	select {
	case <-w.Notify():
		t.Fatal("notifications should coalesce")
	default:
	}
}
