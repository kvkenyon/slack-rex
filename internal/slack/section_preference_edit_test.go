package slack

import (
	"context"
	"net/url"
	"testing"
)

func TestSectionPreferenceMerge(t *testing.T) {
	c := sectionWriter(t,
		sectionExchange{"users.prefs.get", url.Values{}, `{"ok":true,"prefs":{"sidebar_behavior":"hide_read_channels_unless_starred","channel_sections":{"S1":{"c":"1","future":{"nested":9007199254740993},"sort":"priority"},"unknown":{"a":true}}}}`},
		sectionExchange{"users.prefs.set", url.Values{"name": {"channel_sections"}, "value": {`{"S1":{"c":"1","future":{"nested":9007199254740993},"sidebar":"hid","sort":"default"},"unknown":{"a":true}}`}}, `{"ok":true}`},
		sectionExchange{"users.prefs.get", url.Values{}, `{"ok":true,"prefs":{"sidebar_behavior":"hide_read_channels_unless_starred","channel_sections":{"unknown":{"a":true},"S1":{"future":{"nested":9007199254740993},"sort":"default","sidebar":"hid","c":"1"}}}}`})
	if err := c.SetSectionPreferences(context.Background(), Section{ID: "S1", Type: "standard"}, "alphabetical", "unread"); err != nil {
		t.Fatal(err)
	}
}

func TestSectionPreferenceLostFields(t *testing.T) {
	c := sectionWriter(t,
		sectionExchange{"users.prefs.get", url.Values{}, `{"ok":true,"prefs":{"sidebar_behavior":"hide_read_channels_unless_starred","channel_sections":{"S1":{"c":"1","future":{"nested":9007199254740993},"sort":"priority"},"unknown":{"a":true}}}}`},
		sectionExchange{"users.prefs.set", url.Values{"name": {"channel_sections"}, "value": {`{"S1":{"c":"1","future":{"nested":9007199254740993},"sidebar":"hid","sort":"default"},"unknown":{"a":true}}`}}, `{"ok":true}`},
		sectionExchange{"users.prefs.get", url.Values{}, `{"ok":true,"prefs":{"sidebar_behavior":"hide_read_channels_unless_starred","channel_sections":{"S1":{"sort":"default","sidebar":"hid"}}}}`})
	if err := c.SetSectionPreferences(context.Background(), Section{ID: "S1", Type: "standard"}, "alphabetical", "unread"); err != ErrSectionWriteUncertain {
		t.Fatal(err)
	}
}

func TestSectionPreferenceFailedWriteIsNotReplayed(t *testing.T) {
	c := sectionWriter(t,
		sectionExchange{"users.prefs.get", url.Values{}, `{"ok":true,"prefs":{"channel_sections":"{}"}}`},
		sectionExchange{"users.prefs.set", url.Values{"name": {"channel_sections"}, "value": {`{"S1":{"sort":"recent"}}`}}, ""},
		sectionExchange{"users.prefs.get", url.Values{}, `{"ok":true,"prefs":{"channel_sections":{}}}`})
	if err := c.SetSectionPreferences(context.Background(), Section{ID: "S1", Type: "standard"}, "recent", ""); err != ErrSectionWriteUncertain {
		t.Fatal(err)
	}
}

func TestInheritedDefaultDoesNotConfirmPreference(t *testing.T) {
	const inherited = `{"ok":true,"prefs":{"channel_sections":{}}}`
	c := sectionWriter(t,
		sectionExchange{"users.prefs.get", url.Values{}, inherited},
		sectionExchange{"users.prefs.set", url.Values{"name": {"channel_sections"}, "value": {`{"S1":{"sort":"default"}}`}}, `{"ok":true}`},
		sectionExchange{"users.prefs.get", url.Values{}, inherited})
	if err := c.SetSectionPreferences(context.Background(), Section{ID: "S1", Type: "standard"}, "alphabetical", ""); err != ErrSectionWriteUncertain {
		t.Fatal(err)
	}
}

func TestSectionPreferenceRefusesUnsafeMerge(t *testing.T) {
	for _, tc := range []struct{ prefs, filter string }{
		{`{"channel_sections":{},"sidebar_behavior":"hide_read_channels"}`, "mentions"},
		{`{"channel_sections":{"S1":null}}`, ""},
		{`{"channel_sections":null}`, ""},
		{`{}`, ""},
	} {
		c := sectionWriter(t, sectionExchange{"users.prefs.get", url.Values{}, `{"ok":true,"prefs":` + tc.prefs + `}`})
		err := c.SetSectionPreferences(context.Background(), Section{ID: "S1", Type: "standard"}, "priority", tc.filter)
		if err == nil || tc.filter != "" && err.Error() != "enable per-section filters in Slack first" {
			t.Fatal(err)
		}
	}
}
