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
		{"a/", []byte("a0")},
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
	put(t, s, "sp", "a.go", UpsertOptions{}, sym("a.go", "Foo", "func Foo() {}"))
	u, err := s.Usage()
	if err != nil {
		t.Fatal(err)
	}
	if u.Path == "" {
		t.Error("Usage.Path is empty")
	}
	if len(u.Prefixes) != len(usagePrefixes) {
		t.Fatalf("got %d prefixes, want %d", len(u.Prefixes), len(usagePrefixes))
	}
	for i, p := range u.Prefixes {
		if p.Label != usagePrefixes[i].label {
			t.Errorf("label %d = %q, want %q", i, p.Label, usagePrefixes[i].label)
		}
	}
}
