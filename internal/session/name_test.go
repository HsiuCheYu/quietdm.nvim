package session

import "testing"

func TestNamePrefersAliasThenNetworkNameThenLocalpart(t *testing.T) {
	s := &Session{opts: Options{Aliases: map[string]string{"@a:x": "m.chen"}}}
	cases := []struct{ id, net, want string }{
		{"@a:x", "Alice Chen", "m.chen"},        // the user's alias always wins
		{"@b:x", "  Bob Lin  ", "Bob Lin"},      // then the name the network shows
		{"@instagram_99:x", "", "instagram_99"}, // then the localpart
	}
	for _, c := range cases {
		if got := s.name(c.id, c.net); got != c.want {
			t.Errorf("name(%q,%q) = %q, want %q", c.id, c.net, got, c.want)
		}
	}
}
