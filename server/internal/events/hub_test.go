package events_test

import (
	"testing"

	"github.com/varrovox/varrovox/server/internal/events"
)

func TestHubCloseSafeUnsubscribe(t *testing.T) {
	hub := events.NewHub()
	ch := hub.Subscribe()
	hub.Close()
	if _, ok := <-ch; ok {
		t.Fatal("expected subscriber channel to be closed on Hub.Close()")
	}
	// Must not panic when called after Close.
	hub.Unsubscribe(ch)
	hub.Publish("job_updated", map[string]string{"id": "x"})
	ch2 := hub.Subscribe()
	if _, ok := <-ch2; ok {
		t.Fatal("expected late subscribe after Close to return closed channel")
	}
}
