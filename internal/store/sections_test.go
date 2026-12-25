package store

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestPersonalSectionsSurviveRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	layouts := map[string][]Section{
		"T1": {{ID: "S1", Type: "standard", Name: "Focus", Emoji: "leaf", Sort: "recent", Filter: "unread", ChannelIDs: []string{"C1", "C2"}}, {ID: "S2", Type: "standard", Name: "Empty", ChannelIDs: []string{}}},
		"T2": {{ID: "S1", Type: "standard", Name: "Focus", ChannelIDs: []string{"C1"}}},
	}
	for team, want := range layouts {
		if err := st.ReplaceSections(team, "U1", want); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for team, want := range layouts {
		if got, err := st.Sections(team, "U1"); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %+v, %v", team, got, err)
		}
	}
	if got, err := st.Sections("T1", "U2"); err != nil || got != nil {
		t.Fatalf("different account: %+v, %v", got, err)
	}
}
