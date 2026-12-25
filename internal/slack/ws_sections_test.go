package slack

import "testing"

func TestSectionPreferenceEvents(t *testing.T) {
	var events []StreamEvent
	stream := NewStream(NewClient("T1", "test", "test"), func(e StreamEvent) { events = append(events, e) }, nil)
	stream.handleRawFrame(t.Context(), []byte(`{"type":"pref_change","name":"unrelated"}`))
	if len(events) != 0 {
		t.Fatal("unrelated preference triggered a refresh")
	}
	for _, name := range []string{"channel_sections", "channel_sort", "sidebar_behavior", "filter_dormant_channels"} {
		events = nil
		stream.handleRawFrame(t.Context(), []byte(`{"type":"pref_change","name":"`+name+`","value":"ignored"}`))
		if len(events) != 1 || events[0].Type != "sections_changed" || events[0].TeamID != "T1" {
			t.Errorf("%s: got %v", name, events)
		}
	}
}
