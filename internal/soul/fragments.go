package soul

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/jmylchreest/lobslaw/pkg/promptgen"
)

// MaxFragments is the cap on stored anecdotal fragments. Beyond
// this the soul block dominates the system prompt + invites
// abuse via "fill the prompt with attacker-controlled text".
const MaxFragments = promptgen.MaxFragments

// MaxFragmentLength is the per-fragment character cap (after
// sanitisation). Long enough for "User supports Liverpool FC and
// prefers Earl Grey, brewed strong" — too short for anyone to
// stuff a paragraph of injection prose.
const MaxFragmentLength = promptgen.MaxFragmentLength

// SanitiseFragment trims, collapses whitespace, strips control
// characters and markdown fence markers. Returns the cleaned
// string OR an error if the input is empty after sanitisation,
// over the length cap, or contains characters we refuse outright.
func SanitiseFragment(in string) (string, error) {
	if in == "" {
		return "", errors.New("fragment empty")
	}
	out := promptgen.CleanFragment(in)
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
	if in == "" {
		return "", errors.New("name: fragment empty")
	}
	// Names are quoted labels, so preserve joiners rather than applying fragment normalisation.
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), unicode.IsSpace(r):
			return ' '
		case r == '`':
			return -1
		case unicode.Is(unicode.Cf, r) && r != '\u200c' && r != '\u200d':
			return -1
		default:
			// Reuse fragment bracket mapping so look-alikes reach the markdown rejection below.
			if mapped := promptgen.CleanFragment(string(r)); mapped == "(" || mapped == ")" {
				return rune(mapped[0])
			}
			return r
		}
	}, in)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if strings.TrimSpace(strings.NewReplacer("\u200c", "", "\u200d", "").Replace(cleaned)) == "" {
		return "", errors.New("name: fragment empty after sanitisation")
	}
	if strings.ContainsAny(cleaned, "*_~[](){}<>#|") {
		return "", errors.New("name contains markdown control characters")
	}
	if len(cleaned) > maxNameLen {
		return "", fmt.Errorf("name too long (%d chars, max %d)", len(cleaned), maxNameLen)
	}
	return cleaned, nil
}
