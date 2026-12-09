// Package profilememory defines the vocabulary for automatically learned preferences.
package profilememory

import (
	"maps"
	"slices"
	"strings"
)

type preference struct {
	phrases []string
	entry   string
}

var preferences = map[string]map[string]preference{
	"response_length": {
		"concise":  {[]string{"concise replies", "short replies", "brief replies", "concise answers"}, "User prefers concise replies."},
		"detailed": {[]string{"detailed replies", "detailed answers", "longer replies"}, "User prefers detailed replies."},
	},
	"summary_placement": {
		"first": {[]string{"a short summary before the details", "a summary first", "a summary before the details"}, "User prefers a short summary before details."},
		"last":  {[]string{"a summary at the end", "a summary after the details"}, "User prefers a summary after details."},
	},
	"formatting": {
		"bullets": {[]string{"bullet points", "bulleted lists"}, "User prefers bullet points where appropriate."},
		"prose":   {[]string{"prose", "paragraphs", "plain paragraphs"}, "User prefers prose where appropriate."},
	},
	"spelling": {
		"british":  {[]string{"british spelling", "uk spelling"}, "User prefers British spelling."},
		"american": {[]string{"american spelling", "us spelling"}, "User prefers American spelling."},
	},
	"units": {
		"metric":   {[]string{"metric units", "the metric system"}, "User prefers metric units."},
		"imperial": {[]string{"imperial units", "the imperial system"}, "User prefers imperial units."},
	},
}

// Fact only accepts a complete, standalone declaration from the original
// message. A substring in an example, qualification, or quotation is not
// enough. The model cannot invent a stored sentence or expand this vocabulary.
func Fact(text, field, value string) bool {
	_, ok := preferences[field][value]
	if !ok {
		return false
	}
	text = strings.TrimSpace(text)
	text = strings.ToLower(strings.TrimSuffix(text, "."))
	for _, prefix := range []string{"i prefer ", "i generally prefer ", "i usually prefer "} {
		if phrase, ok := strings.CutPrefix(text, prefix); ok {
			return slices.Contains(preferences[field][value].phrases, phrase)
		}
	}
	return false
}

func Entry(field, value string) string { return preferences[field][value].entry }

func Fields() []string { return slices.Sorted(maps.Keys(preferences)) }

func Values(field string) []string { return slices.Sorted(maps.Keys(preferences[field])) }

func Match(text string) bool {
	for field, values := range preferences {
		for value := range values {
			if Fact(text, field, value) {
				return true
			}
		}
	}
	return false
}

func Conflicts(evidence map[uint64]string, field, value string) bool {
	for alternative := range preferences[field] {
		if alternative == value {
			continue
		}
		for _, text := range evidence {
			if Fact(text, field, alternative) {
				return true
			}
		}
	}
	return false
}

// ManualOverlap conservatively gives recognizable manual guidance priority.
func ManualOverlap(entries []string, field string) bool {
	keywords := map[string][]string{
		"response_length":   {"concise", "brief", "terse", "verbose", "detailed", "length", "short", "long"},
		"summary_placement": {"summary", "summaries", "tldr", "tl;dr"},
		"formatting":        {"format", "list", "bullet", "prose", "paragraph", "markdown"},
		"spelling":          {"spell", "english", "locale"},
		"units":             {"unit", "metric", "imperial", "fahrenheit", "celsius"},
	}
	for _, entry := range entries {
		entry = strings.ToLower(entry)
		for _, word := range keywords[field] {
			if strings.Contains(entry, word) {
				return true
			}
		}
	}
	return false
}

func Entries(learned map[string]string) []string {
	return VisibleEntries(learned, nil)
}

func VisibleEntries(learned map[string]string, manual []string) []string {
	var entries []string
	for _, field := range Fields() {
		if entry := Entry(field, learned[field]); entry != "" && !ManualOverlap(manual, field) {
			entries = append(entries, entry)
		}
	}
	return entries
}
