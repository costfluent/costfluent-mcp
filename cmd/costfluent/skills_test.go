package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/costfluent/costfluent-mcp/internal/skills"
)

// The skills commands read the copy built into the binary: no token, and no request anywhere.
func TestSkillsCommandsNeedNoTokenAndListEverySkill(t *testing.T) {
	portal, requests := docsPortal(t, http.StatusOK)
	res := invokeDocs(t, portal, map[string]string{}, "list-skills")
	if res.code != exitOK {
		t.Fatalf("list-skills without a token: exit %d, %s", res.code, res.stderr)
	}
	var listed struct {
		Skills []skills.Skill `json:"skills"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &listed); err != nil {
		t.Fatalf("stdout is not the list: %v\n%s", err, res.stdout)
	}
	want, err := skills.List()
	if err != nil {
		t.Fatal(err)
	}
	var got, names []string
	for _, s := range listed.Skills {
		got = append(got, s.Name)
	}
	for _, s := range want {
		names = append(names, s.Name)
	}
	if !slices.Equal(got, names) || !slices.Contains(got, "recipes") {
		t.Fatalf("list-skills printed %v, want %v", got, names)
	}

	res = invokeDocs(t, portal, map[string]string{}, "get-skill", "--skill", "recipes", "--file", "references/weekly-services-pulse.md")
	if res.code != exitOK || !strings.Contains(res.stdout, "## Confirm before") {
		t.Fatalf("get-skill: exit %d, %.200s %s", res.code, res.stdout, res.stderr)
	}
	res = invokeDocs(t, portal, map[string]string{}, "get-skill", "--skill", "recipes", "--file", "../check-budget/SKILL.md")
	if res.code == exitOK {
		t.Errorf("get-skill read a file outside the skill: %.200s", res.stdout)
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("the skills commands made %d requests", n)
	}
}
