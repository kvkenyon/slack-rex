package daemon

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/kvkenyon/slack-rex/internal/store"
)

func TestCachedMessagesNeverFetchesHistoryOrUsers(t *testing.T) {
	d, st, _ := newTestDaemon(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("preview contacted Slack")
	}))
	for _, team := range []string{"T1", "T2"} {
		if err := st.UpsertMessage(store.Message{
			TeamID: team, ChannelID: "C1", TS: "1.0", UserID: "U12345678",
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, channel := range []string{"C1", "D1"} {
		raw, _ := json.Marshal(map[string]string{"team_id": "T1", "channel": channel})
		result, err := d.handleRPC(t.Context(), "cached_messages", raw)
		if err != nil {
			t.Fatal(err)
		}
		got := result.([]store.Message)
		if channel == "C1" && (len(got) != 1 || got[0].TeamID != "T1") {
			t.Fatalf("preview crossed workspace boundary: %+v", got)
		}
		if channel == "D1" && len(got) != 0 {
			t.Fatal("expected cache miss")
		}
	}
}
