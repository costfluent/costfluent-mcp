package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
	"github.com/costfluent/costfluent-mcp/internal/skills"
)

var skillsTools = []string{"list_skills", "get_skill"}

// ungatedTools are the tools that need no capability, in registration order.
func ungatedTools() []string {
	return slices.Concat(docsTools, skillsTools)
}

// maxSkillTreeBytes bounds what the skills add to the binary and to an assistant that reads them
// all; a skill or card that pushes past it is too long for one read.
const maxSkillTreeBytes = 256 << 10

func skillsSession(t *testing.T) *mcp.ClientSession {
	t.Helper()
	_, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS, capabilities: []costfluent.Capability{costfluent.CapabilityViewBudgets}}})
	return session(t, srv.URL, tokenSecret)
}

func TestSkillsToolsListAndReadTheSkills(t *testing.T) {
	cs := skillsSession(t)
	res := call(t, cs, "list_skills", map[string]any{})
	if res.IsError {
		t.Fatalf("list_skills: %s", text(res))
	}
	var list ListSkillsResult
	decode(t, res, &list)
	want, err := skills.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Skills) != len(want) || len(want) == 0 {
		t.Fatalf("list_skills names %d skills, the package %d", len(list.Skills), len(want))
	}
	byName := map[string]skills.Skill{}
	for _, s := range list.Skills {
		byName[s.Name] = s
	}
	if !byName["recipes"].Writes || byName["check-budget"].Writes {
		t.Errorf("writes: recipes %v, check-budget %v; want true, false", byName["recipes"].Writes, byName["check-budget"].Writes)
	}
	if !slices.Contains(byName["recipes"].Files, "references/weekly-services-pulse.md") {
		t.Errorf("recipes lists %v without its cards", byName["recipes"].Files)
	}

	res = call(t, cs, "get_skill", map[string]any{"skill": "check-budget"})
	var main GetSkillResult
	decode(t, res, &main)
	if main.File != skills.Main || !strings.HasPrefix(main.Content, "---\nname: check-budget\n") {
		t.Errorf("get_skill without a file read %s: %.60q", main.File, main.Content)
	}
	res = call(t, cs, "get_skill", map[string]any{"skill": "recipes", "file": "references/weekly-services-pulse.md"})
	var card GetSkillResult
	decode(t, res, &card)
	if !strings.Contains(card.Content, "## Confirm before") {
		t.Errorf("get_skill read the card as %.80q", card.Content)
	}
}

func TestGetSkillReadsOnlyTheEmbeddedTree(t *testing.T) {
	cs := skillsSession(t)
	for _, args := range []map[string]any{
		{"skill": "no-such-skill"},
		{"skill": "../server"},
		{"skill": "check-budget", "file": "../recipes/SKILL.md"},
		{"skill": "check-budget", "file": "/etc/passwd"},
		{"skill": "check-budget", "file": "../../skills.go"},
		{"skill": "recipes", "file": "references/../../check-budget/SKILL.md"},
		{"skill": "check-budget", "file": "references\\..\\SKILL.md"},
		{"skill": "check-budget", "file": "references/weekly-services-pulse.md"},
		{"skill": "check-budget", "file": "https://example.test/SKILL.md"},
	} {
		res := call(t, cs, "get_skill", args)
		if !res.IsError {
			t.Errorf("get_skill %v succeeded: %.80s", args, text(res))
			continue
		}
		if !strings.Contains(text(res), "list_skills") && !strings.Contains(text(res), "without ..") {
			t.Errorf("get_skill %v refused without saying what to do: %s", args, text(res))
		}
	}
}

// A skill file travels twice in one answer, as structured content and as its text fallback, so
// each must fit the bound that keeps both within an assistant's tool result limit.
func TestSkillFilesFitOneResult(t *testing.T) {
	list, err := skills.List()
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, s := range list {
		for _, file := range s.Files {
			content, err := skills.Read(s.Name, file)
			if err != nil {
				t.Fatal(err)
			}
			total += len(content)
			encoded, err := json.Marshal(GetSkillResult{Skill: s.Name, File: file, Content: content})
			if err != nil {
				t.Fatal(err)
			}
			if len(encoded) > maxReportBytes {
				t.Errorf("%s/%s answers %d bytes, more than %d", s.Name, file, len(encoded), maxReportBytes)
			}
		}
	}
	encoded, err := json.Marshal(ListSkillsResult{Skills: list})
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > maxReportBytes {
		t.Errorf("list_skills answers %d bytes, more than %d", len(encoded), maxReportBytes)
	}
	if total > maxSkillTreeBytes {
		t.Errorf("the skills hold %d bytes, more than %d", total, maxSkillTreeBytes)
	}
}
