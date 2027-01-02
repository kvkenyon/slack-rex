package store

import (
	"fmt"
	"path/filepath"
	"testing"
)

func channelLookupStore(t testing.TB) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.UpsertUsers([]User{
		{TeamID: "T1", ID: "U1", Name: "alice", DisplayName: "Alice"},
		{TeamID: "T2", ID: "U2", Name: "alice", DisplayName: "Allie"},
		{TeamID: "T2", ID: "U3", Name: "bob", DisplayName: "Robert"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChannels([]Channel{
		{TeamID: "T1", ID: "C1", Kind: "channel", Name: "eng"},
		{TeamID: "T1", ID: "D1", Kind: "dm", DMUserID: "U1"},
		{TeamID: "T2", ID: "G1", Kind: "mpim", Name: "mpdm-alice--bob-1"},
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func addDirectory(t testing.TB, s *Store, n int) {
	t.Helper()
	users := make([]User, n)
	for i := range users {
		id := fmt.Sprintf("EXTRA%d", i)
		users[i] = User{TeamID: "T1", ID: id, Name: id}
	}
	if err := s.UpsertUsers(users); err != nil {
		t.Fatal(err)
	}
}

func TestListChannelsSkipsUnrelatedDirectories(t *testing.T) {
	s := channelLookupStore(t)
	lookup := func() {
		ch, err := s.ResolveChannel("T1", "D1")
		if err != nil || ch.DisplayName != "@Alice" {
			t.Fatalf("DM: %q, %v", ch.DisplayName, err)
		}
	}
	// A group DM in T2 must not cause a directory scan for T1.
	before := testing.AllocsPerRun(3, lookup)
	addDirectory(t, s, 500)
	if after := testing.AllocsPerRun(3, lookup); after > 2*before {
		t.Fatalf("allocations per lookup grew from %.0f to %.0f", before, after)
	}
	for _, team := range []string{"T2", ""} {
		ch, err := s.ResolveChannel(team, "G1")
		if err != nil || ch.DisplayName != "Allie, Robert" {
			t.Fatalf("group DM (team %q): %q, %v", team, ch.DisplayName, err)
		}
	}
}

func BenchmarkResolveChannelLargeDirectory(b *testing.B) {
	s := channelLookupStore(b)
	addDirectory(b, s, 10000)
	b.ReportAllocs()
	for b.Loop() {
		ch, err := s.ResolveChannel("T1", "C1")
		if err != nil || ch.DisplayName != "#eng" {
			b.Fatalf("lookup: %q, %v", ch.DisplayName, err)
		}
	}
}
