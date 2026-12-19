package eventbus

import "testing"

func TestPublishDeliversToNamedAndCatchAllHandlers(t *testing.T) {
	bus := New()
	var received []string

	bus.Subscribe("task:status-changed", func(event Event) {
		received = append(received, "named:"+event.Payload.(string))
	})
	bus.SubscribeAll(func(event Event) {
		received = append(received, "all:"+event.Name)
	})

	bus.Publish("task:status-changed", "running")
	bus.Publish("diff:changed", "ignored by the named handler")

	expected := []string{"named:running", "all:task:status-changed", "all:diff:changed"}
	if len(received) != len(expected) {
		t.Fatalf("received %v, expected %v", received, expected)
	}
	for index := range expected {
		if received[index] != expected[index] {
			t.Fatalf("received %v, expected %v", received, expected)
		}
	}
}
