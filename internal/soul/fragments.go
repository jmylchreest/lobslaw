package soul

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// MaxFragments is the cap on stored anecdotal fragments. Beyond
// this the soul block dominates the system prompt + invites
// abuse via "fill the prompt with attacker-controlled text".
const MaxFragments = 20

// MaxFragmentLength is the per-fragment character cap (after
// sanitisation). Long enough for "User supports Liverpool FC and
// prefers Earl Grey, brewed strong" — too short for anyone to
// stuff a paragraph of injection prose.
const MaxFragmentLength = 200

// SanitiseFragment trims, collapses whitespace, strips control
// characters and markdown fence markers. Returns the cleaned
// string OR an error if the input is empty after sanitisation,
// over the length cap, or contains characters we refuse outright.
func SanitiseFragment(in string) (string, error) {
	if in == "" {
		return "", errors.New("fragment empty")
	}
	var b strings.Builder
	b.Grow(len(in))
	prevSpace := true // collapse leading whitespace too
	for _, r := range in {
		switch {
		case r == '\r', r == '\n', r == '\t', r == '\v', r == '\f':
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
		case r == '`':
			// Backticks open code fences and inline-code spans —
			// both can break out of the bullet rendering. Drop.
		case unicode.IsControl(r):
			// All other control characters: drop.
		default:
			b.WriteRune(r)
			prevSpace = unicode.IsSpace(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "", errors.New("fragment empty after sanitisation")
	}
	if len(out) > MaxFragmentLength {
		return "", fmt.Errorf("fragment too long (%d chars, max %d)", len(out), MaxFragmentLength)
	}
	return out, nil
}

// SanitiseName cleans a name for soul.config.name. Stricter than
// fragments — names are short identifiers, no whitespace except
// single spaces, no markdown anywhere.
func SanitiseName(in string) (string, error) {
	const maxNameLen = 30
	cleaned, err := SanitiseFragment(in)
	if err != nil {
		return "", fmt.Errorf("name: %w", err)
	}
	if strings.ContainsAny(cleaned, "*_~[](){}<>#|") {
		return "", errors.New("name contains markdown control characters")
	}
	if len(cleaned) > maxNameLen {
		return "", fmt.Errorf("name too long (%d chars, max %d)", len(cleaned), maxNameLen)
	}
	return cleaned, nil
}
