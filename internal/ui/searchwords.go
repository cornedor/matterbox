package ui

import (
	"regexp"
	"strings"
	"time"
	"unicode"
)

// SearchWords is the text of a search taken apart: what must and must not be in
// a message, who wrote it and when.
type SearchWords struct {
	Words   []string // each as the start of a word
	Phrases []string // "exact words"
	Not     []string // -word or -"exact words"
	From    []string // usernames, without the @
	After   int64    // from this moment on (unix ms); 0 is no limit
	Before  int64    // up to, not including, this moment
	// BadDate is a date that can't be read, as it was typed.
	BadDate string
}

var (
	filterRe = regexp.MustCompile(`(?i)(^|\s)(from|before|after|on):("[^"]*"|\S+)`)
	phraseRe = regexp.MustCompile(`(^|\s)(-?)"([^"]+)"`)
)

// SplitSearch reads the text of a SearchQuery. Dates are days in now's zone.
func SplitSearch(text string, now time.Time) SearchWords {
	var w SearchWords
	// The phrases first: what is between quotes is words, not a filter.
	text = phraseRe.ReplaceAllStringFunc(text, func(m string) string {
		p := phraseRe.FindStringSubmatch(m)
		switch {
		case !hasWord(p[3]):
		case p[2] == "-":
			w.Not = append(w.Not, p[3])
		default:
			w.Phrases = append(w.Phrases, p[3])
		}
		return " "
	})
	text = filterRe.ReplaceAllStringFunc(text, func(m string) string {
		key, val, _ := strings.Cut(strings.TrimSpace(m), ":")
		val = strings.Trim(val, `"`)
		key = strings.ToLower(key)
		if key == "from" {
			w.From = append(w.From, strings.ToLower(strings.TrimPrefix(val, "@")))
			return " "
		}
		day, ok := searchDay(val, now)
		if !ok {
			w.BadDate = val
			return " "
		}
		next := day.AddDate(0, 0, 1)
		if key == "after" {
			w.After = next.UnixMilli()
		}
		if key == "before" {
			w.Before = day.UnixMilli()
		}
		if key == "on" {
			w.After, w.Before = day.UnixMilli(), next.UnixMilli()
		}
		return " "
	})
	for _, f := range strings.Fields(text) {
		if !hasWord(f) {
			continue
		}
		if rest, ok := strings.CutPrefix(f, "-"); ok && rest != "" && !strings.HasPrefix(rest, "-") {
			w.Not = append(w.Not, rest)
		} else {
			w.Words = append(w.Words, f)
		}
	}
	return w
}

// hasWord tells whether the index has anything of s: it keeps letters and digits,
// and asking for a "&" or an emoji as well would leave nothing.
func hasWord(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) })
}

func searchDay(s string, now time.Time) (time.Time, bool) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch strings.ToLower(s) {
	case "today":
		return today, true
	case "yesterday":
		return today.AddDate(0, 0, -1), true
	}
	d, err := time.ParseInLocation(time.DateOnly, s, now.Location())
	return d, err == nil
}
