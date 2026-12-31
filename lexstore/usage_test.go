package lexstore

import (
	"bytes"
	"testing"
)

func TestPrefixUpper(t *testing.T) {
	cases := []struct {
		in   string
		want []byte
	}{
		{"a", []byte("b")},
		{"ab", []byte("ac")},
		{"a\xff", []byte("b")},
		{"\xff\xff", nil},
		{"", nil},
	}
	for _, c := range cases {
		if got := prefixUpper(c.in); !bytes.Equal(got, c.want) {
			t.Errorf("prefixUpper(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestUsageReportsEveryPrefix(t *testing.T) {
	s := openT(t, Options{})
	u, err := s.Usage()
	if err != nil {
		t.Fatal(err)
	}
	if u.Path == "" {
		t.Error("Usage.Path is empty")
	}
	if len(u.Prefixes) != len(usagePrefixes) {
		t.Errorf("got %d prefixes, want %d", len(u.Prefixes), len(usagePrefixes))
	}
}
