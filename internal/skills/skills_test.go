package skills

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"
)

func TestEveryEmbeddedSkillIsListed(t *testing.T) {
	skills, err := List()
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]Skill{}
	for _, s := range skills {
		listed[s.Name] = s
	}
	folders, err := fs.ReadDir(data, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) == 0 {
		t.Fatal("no skill is embedded; data/ must hold the agent skills")
	}
	for _, folder := range folders {
		s, ok := listed[folder.Name()]
		if !ok {
			t.Errorf("%s is embedded but not listed", folder.Name())
			continue
		}
		if s.Description == "" {
			t.Errorf("%s has no description", s.Name)
		}
		if len(s.Files) == 0 || s.Files[0] != Main {
			t.Errorf("%s lists %v; want %s first", s.Name, s.Files, Main)
		}
		var embedded []string
		_ = fs.WalkDir(data, path.Join(root, s.Name), func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				embedded = append(embedded, strings.TrimPrefix(p, path.Join(root, s.Name)+"/"))
			}
			return err
		})
		got := slices.Clone(s.Files)
		slices.Sort(got)
		slices.Sort(embedded)
		if !slices.Equal(got, embedded) {
			t.Errorf("%s lists files %v, embeds %v", s.Name, got, embedded)
		}
		for _, file := range s.Files {
			if _, err := Read(s.Name, file); err != nil {
				t.Errorf("Read(%s, %s): %v", s.Name, file, err)
			}
		}
	}
	if len(skills) != len(folders) {
		t.Errorf("listed %d skills for %d folders", len(skills), len(folders))
	}
}

func TestListSaysWhichSkillsWrite(t *testing.T) {
	skills, err := List()
	if err != nil {
		t.Fatal(err)
	}
	writes := map[string]bool{}
	for _, s := range skills {
		writes[s.Name] = s.Writes
	}
	for name, want := range map[string]bool{"check-budget": false, "investigate-cost-change": false, "build-cost-report": true, "recipes": true} {
		if got, ok := writes[name]; !ok || got != want {
			t.Errorf("%s writes = %v (listed %v), want %v", name, got, ok, want)
		}
	}
}

func TestReadReadsOnlyTheSkillsOwnFiles(t *testing.T) {
	main, err := Read("check-budget", "")
	if err != nil || !strings.HasPrefix(main, "---\nname: check-budget\n") {
		t.Fatalf("Read(check-budget, \"\") = %.40q, %v; want its SKILL.md", main, err)
	}
	if card, err := Read("recipes", "references/weekly-services-pulse.md"); err != nil || !strings.Contains(card, "## Tools") {
		t.Fatalf("a recipe card: %.40q, %v", card, err)
	}
	for _, tc := range []struct {
		skill, file string
		want        error
	}{
		{"no-such-skill", "", ErrUnknownSkill},
		{"../skills", "", ErrUnknownSkill},
		{"Check-Budget", "", ErrUnknownSkill},
		{"", "", ErrUnknownSkill},
		{"check-budget", "../recipes/SKILL.md", ErrBadPath},
		{"check-budget", "/etc/passwd", ErrBadPath},
		{"check-budget", "./SKILL.md", ErrBadPath},
		{"check-budget", "references\\..\\..\\recipes\\SKILL.md", ErrBadPath},
		{"recipes", "references/../../check-budget/SKILL.md", ErrBadPath},
		{"check-budget", "references/weekly-services-pulse.md", ErrUnknownFile},
		{"recipes", "references", ErrUnknownFile},
		{"recipes", "skills.go", ErrUnknownFile},
	} {
		if _, err := Read(tc.skill, tc.file); !errors.Is(err, tc.want) {
			t.Errorf("Read(%q, %q) = %v, want %v", tc.skill, tc.file, err, tc.want)
		}
	}
}

func TestFrontmatterReadsDescriptionAndWrites(t *testing.T) {
	for _, tc := range []struct {
		text, description string
		writes            bool
	}{
		{"---\nname: a\ndescription: Does a.\nmetadata:\n  writes: \"true\"\n---\nbody", "Does a.", true},
		{"---\nname: a\ndescription: Does a.\nmetadata:\n  author: \"x\"\n---\nwrites: \"true\"", "Does a.", false},
		{"---\nwrites: \"true\"\ndescription: Does a.\n---\n", "Does a.", false},
		{"no frontmatter", "", false},
	} {
		description, writes := frontmatter(tc.text)
		if description != tc.description || writes != tc.writes {
			t.Errorf("frontmatter(%q) = %q, %v; want %q, %v", tc.text, description, writes, tc.description, tc.writes)
		}
	}
}
