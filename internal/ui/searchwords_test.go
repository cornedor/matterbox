package ui

import (
	"reflect"
	"testing"
	"time"
)

func TestSplitSearch(t *testing.T) {
	now := time.Date(2026, 3, 10, 15, 0, 0, 0, time.UTC)
	day := func(d int) int64 { return time.Date(2026, 3, d, 0, 0, 0, 0, time.UTC).UnixMilli() }
	for in, want := range map[string]SearchWords{
		"zebra crossing":                  {Words: []string{"zebra", "crossing"}},
		`"zebra crossing" now`:            {Words: []string{"now"}, Phrases: []string{"zebra crossing"}},
		`zebra -painted -"on the wall"`:   {Words: []string{"zebra"}, Not: []string{"on the wall", "painted"}},
		"from:@Robin zebra from:mira":     {Words: []string{"zebra"}, From: []string{"robin", "mira"}},
		"after:2026-03-01 before:today x": {Words: []string{"x"}, After: day(2), Before: day(10)},
		"on:yesterday":                    {After: day(9), Before: day(10)},
		"before:tomorrowish x":            {Words: []string{"x"}, BadDate: "tomorrowish"},
		"rm --force - well-known":         {Words: []string{"rm", "--force", "well-known"}},
		`zebra & 🎉 -! "?!" -"--"`:         {Words: []string{"zebra"}},
		`"a from:bob b" "c d" from:mira`:  {Phrases: []string{"a from:bob b", "c d"}, From: []string{"mira"}},
		`from:"mira" -"x y"`:              {From: []string{"mira"}, Not: []string{"x y"}},
		`half "open`:                      {Words: []string{"half", `"open`}},
	} {
		if got := SplitSearch(in, now); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", in, got, want)
		}
	}
}
