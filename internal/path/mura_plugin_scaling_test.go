package path

import "testing"

func TestMuraPluginTagsStrayQuoteRecovery(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  []string
	}{
		{
			name:  "stray_single_quote_before_close",
			input: `<a '><b id="1">`,
			want:  []string{"a", "b"},
		},
		{
			name:  "stray_double_quote_at_eof",
			input: `<a attr="><b id='1'>`,
			want:  []string{"a", "b"},
		},
		{
			name:  "paired_quotes_spanning_gt",
			input: `<a attr="x>y"><b id="1">`,
			want:  []string{"a", "b"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tags := muraPluginTags(tc.input)
			if len(tags) != len(tc.want) {
				t.Fatalf("muraPluginTags(%q) got %d tags (%+v), want %d", tc.input, len(tags), tags, len(tc.want))
			}

			for i, w := range tc.want {
				if tags[i].name != w {
					t.Fatalf("tag[%d].name = %q, want %q", i, tags[i].name, w)
				}
			}
		})
	}
}
