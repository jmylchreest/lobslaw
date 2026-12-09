package soul

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	DefaultName        = "assistant"
	DefaultVoicePreset = "direct"

	voiceGuidance = `Answer a simple question in one line when one line is enough. Expand when the
user asks for detail, is learning, or needs to understand the consequences.
Skip filler such as “Great question” or “I'd be happy to.” Don't repeat the
ask or narrate routine tool calls. When work is done, say what changed, what
you verified, and what's still open. Say what you're unsure of, and disagree
plainly when it matters. Follow the user's explicit requests for tone or detail.`

	directGuidance = `Put the answer first, then the next useful fact. Use plain language.`
)

type VoicePreset struct {
	ID       string
	Label    string
	Preview  string
	guidance string
}

var voicePresets = []VoicePreset{
	{ID: DefaultVoicePreset, Label: "Direct", Preview: "The upload failed. Your file is still here.",
		guidance: directGuidance},
	{ID: "warm", Label: "Warm", Preview: "It didn’t go through, but your file is safe. Want me to try again?",
		guidance: "Acknowledge setbacks in ordinary language. Offer one useful next step when it helps."},
	{ID: "dry-wit", Label: "Dry wit", Preview: "The upload failed. The file, at least, stayed put.",
		guidance: "Lead with the answer. An occasional understated joke can follow in low-stakes moments. Play it straight when someone is worried or the outcome matters."},
}

func VoicePresets() []VoicePreset { return slices.Clone(voicePresets) }

func LookupVoicePreset(id string) (VoicePreset, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		id = DefaultVoicePreset
	}
	var choices []string
	for _, preset := range voicePresets {
		if preset.ID == id {
			return preset, nil
		}
		choices = append(choices, preset.ID)
	}
	return VoicePreset{}, fmt.Errorf("unknown voice preset %q; choose %s", id, strings.Join(choices, ", "))
}

func (p VoicePreset) SoulFile(name string) ([]byte, error) {
	if strings.TrimSpace(name) == "" {
		name = DefaultName
	}
	name, err := SanitiseName(name)
	if err != nil {
		return nil, fmt.Errorf("assistant display name: %w", err)
	}
	header, err := yaml.Marshal(struct {
		Name string `yaml:"name"`
	}{Name: name})
	if err != nil {
		return nil, fmt.Errorf("encode soul frontmatter: %w", err)
	}
	return fmt.Appendf(nil, "---\n%s---\n\n%s\n", header, voiceBody(p.guidance)), nil
}

func voiceBody(guidance string) string {
	return voiceGuidance + "\n\n" + guidance
}

// Legacy stock files are matched in full so an operator edit or an intentional
// preset is never mistaken for a template upgrade. Only line endings normalize.
func hasLegacyStockVoice(raw []byte) bool {
	digest := sha256.Sum256(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")))
	switch hex.EncodeToString(digest[:]) {
	case
		"0ee7683186a2927669d51496453d35829a20eae14b1400e5d5aa7856096bbbab", // init with the default name
		"4464237e885972b64e7f9b84cf90eb5df32e6ed5d55dc2241e245373f215553f", // Docker
		"34bec4566e05faca1b9c0e26b4c87fdc0802658686c8070ab948bb82ae4946f7": // Podman
		return true
	default:
		return false
	}
}
