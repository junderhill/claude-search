package main

import (
	"reflect"
	"testing"
)

func TestParseSelection(t *testing.T) {
	cases := []struct {
		in      string
		max     int
		want    []int
		wantOK  bool
	}{
		{"1", 5, []int{1}, true},
		{"3", 5, []int{3}, true},
		{"1,3,5", 5, []int{1, 3, 5}, true},
		{"1, 2, 3", 5, []int{1, 2, 3}, true},
		{"a", 4, []int{1, 2, 3, 4}, true},
		{"all", 3, []int{1, 2, 3}, true},
		// Out of range.
		{"6", 5, nil, false},
		{"0", 5, nil, false},
		// Duplicate.
		{"1,1", 5, nil, false},
		// Free text — should NOT parse as selection.
		{"how", 5, nil, false},
		{"How is X?", 5, nil, false},
		{"3 reasons why", 5, nil, false},
		// Empty.
		{"", 5, nil, false},
		// Mixed nonsense.
		{"1,foo", 5, nil, false},
	}
	for _, c := range cases {
		got, ok := parseSelection(c.in, c.max)
		if ok != c.wantOK {
			t.Errorf("parseSelection(%q,%d) ok=%v want %v", c.in, c.max, ok, c.wantOK)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("parseSelection(%q,%d) got %v want %v", c.in, c.max, got, c.want)
		}
	}
}
