package readiness

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jmylchreest/lobslaw/internal/github"
	lobslawv1 "github.com/jmylchreest/lobslaw/pkg/proto/lobslaw/v1"
)

func changed(names ...string) []github.ChangedFile {
	out := make([]github.ChangedFile, len(names))
	for i, n := range names {
		out[i] = github.ChangedFile{Filename: n, Status: "modified"}
	}
	return out
}

func input(files ...string) PlanInput {
	return PlanInput{Key: newScenario().snap.Key, Revision: 3, Files: changed(files...), RulesPaths: []string{"docs/RULES.md"}}
}

func TestPlanSlices(t *testing.T) {
	t.Run("one slice per perspective per file group", func(t *testing.T) {
		in := input("c.go", "a.go", "b.go")
		in.Slices = &lobslawv1.ReviewSlicePolicy{MaxFilesPerSlice: 2, Perspectives: []string{"tests", "security", "tests"}}
		plans, err := PlanSlices(in)
		if err != nil || len(plans) != 4 {
			t.Fatalf("%d plans, %v", len(plans), err)
		}
		if plans[0].Perspective != "security" || !slices.Equal(plans[0].Head, []string{"a.go", "b.go"}) || !slices.Equal(plans[1].Head, []string{"a.go", "b.go"}) || plans[1].Perspective != "tests" ||
			!slices.Equal(plans[2].Head, []string{"c.go"}) {
			t.Fatalf("%+v", plans)
		}
		ids := map[string]bool{}
		for _, p := range plans {
			ids[p.SliceID] = true
			if !slices.Equal(p.Rules, []string{"docs/RULES.md"}) || p.Revision != 3 || p.Validate() != nil {
				t.Fatalf("%+v", p)
			}
		}
		if len(ids) != 4 {
			t.Fatal("slice IDs collide")
		}
	})
	t.Run("deterministic whatever the input order", func(t *testing.T) {
		a, _ := PlanSlices(input("a.go", "b.go", "c.go"))
		b, _ := PlanSlices(input("c.go", "a.go", "b.go", "a.go"))
		if len(a) != 1 || len(b) != 1 || a[0].SliceID != b[0].SliceID {
			t.Fatalf("%v %v", a, b)
		}
	})
	t.Run("the revision keeps the ID and the attempt changes it", func(t *testing.T) {
		base, _ := PlanSlices(input("a.go"))
		rev := input("a.go")
		rev.Revision = 9
		retry := input("a.go")
		retry.Attempt = 1
		r1, _ := PlanSlices(rev)
		r2, _ := PlanSlices(retry)
		if base[0].SliceID != r1[0].SliceID || base[0].SliceID == r2[0].SliceID {
			t.Fatal("slice ID stability is wrong")
		}
	})
	t.Run("removed files are read at the base", func(t *testing.T) {
		in := input("a.go")
		in.Files = append(in.Files, github.ChangedFile{Filename: "gone.go", Status: "removed"})
		plans, err := PlanSlices(in)
		if err != nil || len(plans) != 2 || !slices.Equal(plans[0].Head, []string{"a.go"}) || !slices.Equal(plans[1].Base, []string{"gone.go"}) {
			t.Fatalf("%+v %v", plans, err)
		}
	})
	t.Run("no changed files still reads the rules", func(t *testing.T) {
		plans, err := PlanSlices(input())
		if err != nil || len(plans) != 1 || len(plans[0].Head) != 0 || len(plans[0].Rules) != 1 {
			t.Fatalf("%+v %v", plans, err)
		}
	})
	t.Run("a truncated file list has no plan", func(t *testing.T) {
		in := input("a.go")
		in.FilesTruncated = true
		if _, err := PlanSlices(in); !errors.Is(err, ErrPlanIncomplete) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("refusals", func(t *testing.T) {
		for name, mutate := range map[string]func(*PlanInput){
			"traversal":      func(in *PlanInput) { in.Files = changed("../x") },
			"absolute":       func(in *PlanInput) { in.Files = changed("/etc/passwd") },
			"control":        func(in *PlanInput) { in.Files = changed("a\nb") },
			"long path":      func(in *PlanInput) { in.Files = changed(strings.Repeat("a", maxPlanPathBytes+1)) },
			"bad rules":      func(in *PlanInput) { in.RulesPaths = []string{"a//b"} },
			"many rules":     func(in *PlanInput) { in.RulesPaths = make([]string, MaxRulesPaths+1) },
			"too many files": func(in *PlanInput) { in.Files = make([]github.ChangedFile, github.MaxChangedFiles+1) },
			"too many slices": func(in *PlanInput) {
				in.Slices = &lobslawv1.ReviewSlicePolicy{MaxFilesPerSlice: 1, Perspectives: []string{"a", "b", "c"}}
				in.Files = changed(manyFiles(90)...)
			},
		} {
			in := input("a.go")
			mutate(&in)
			if _, err := PlanSlices(in); err == nil {
				t.Errorf("%s accepted", name)
			}
		}
	})
}

func TestPlanSlicesRefusesPathsRedactionWouldHide(t *testing.T) {
	token := "ghp_" + strings.Repeat("A", 20)
	removed := input()
	removed.Files = []github.ChangedFile{{Filename: "old/" + token + ".go", Status: statusRemoved}}
	for _, tc := range []struct {
		name, side string
		in         PlanInput
	}{
		{"a token-shaped changed file", sideHead, input("src/" + token + ".go")},
		{"a path carrying the marker", sideHead, input("src/[redacted].go")},
		{"a token-shaped removed file", sideBase, removed},
		{"a token-shaped rules path", sideRules, PlanInput{Key: newScenario().snap.Key, RulesPaths: []string{"docs/" + token + ".md"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := PlanSlices(tc.in)
			if !errors.Is(err, ErrPlanUncoverable) || !strings.Contains(err.Error(), "a "+tc.side+" path") || strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "src/") {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestPlanErrorsNeverCarryARawCredential(t *testing.T) {
	token := "ghp_" + strings.Repeat("B", 20)
	_, err := PlanSlices(input("/" + token + ".go"))
	if !errors.Is(err, ErrPlanInvalid) || strings.Contains(err.Error(), token) || !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("PlanSlices: %v", err)
	}
	p := testPlan(t, []string{"a.go"}, nil, nil)
	p.Head = []string{"/" + token + ".go"}
	if err := p.Validate(); !errors.Is(err, ErrPlanInvalid) || strings.Contains(err.Error(), token) {
		t.Fatalf("Validate: %v", err)
	}
}

func manyFiles(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("pkg/f%03d.go", i)
	}
	return out
}

func TestPlanEncoding(t *testing.T) {
	plans, err := PlanSlices(input("a.go", "b.go"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := plans[0].Marshal()
	if err != nil {
		t.Fatal(err)
	}
	again, _ := plans[0].Marshal()
	if string(data) != string(again) {
		t.Fatal("encoding is not deterministic")
	}
	got, err := ParsePlan(data)
	if err != nil || got.SliceID != plans[0].SliceID || !slices.Equal(got.Head, plans[0].Head) || got.Key != plans[0].Key {
		t.Fatalf("%+v %v", got, err)
	}
	text := string(data)
	for name, bad := range map[string]string{
		"duplicate name":   strings.Replace(text, `"perspective"`, `"perspective":"x","perspective"`, 1),
		"unknown member":   strings.Replace(text, `{`, `{"admin":true,`, 1),
		"tampered path":    strings.Replace(text, "a.go", "z.go", 1),
		"tampered head":    strings.Replace(text, sha40(plans[0].Key.Head), sha40(headA), 1),
		"wrong version":    strings.Replace(text, `"v":1`, `"v":2`, 1),
		"truncated":        text[:len(text)/2],
		"oversize":         text + strings.Repeat(" ", maxPlanBytes),
		"not json":         "plan",
		"tampered rules":   strings.Replace(text, "docs/RULES.md", "docs/OTHER.md", 1),
		"tampered attempt": strings.Replace(text, `"attempt":0`, `"attempt":5`, 1),
	} {
		if _, err := ParsePlan([]byte(bad)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func sha40(s string) string { return `"` + s + `"` }
