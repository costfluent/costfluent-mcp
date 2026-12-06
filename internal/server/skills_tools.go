package server

import (
	"context"

	"github.com/costfluent/costfluent-mcp/internal/skills"
)

// skillsText ends a skills tool's description with what it reads and what it sends.
func skillsText(description string) string {
	return description + " Needs no capability: it reads the skills built into this server and sends nothing anywhere."
}

// ListSkillsInput takes nothing: every skill is listed.
type ListSkillsInput struct{}

// ListSkillsResult is every skill the server carries.
type ListSkillsResult struct {
	Skills []skills.Skill `json:"skills"`
}

// GetSkillInput names a skill and one of its files.
type GetSkillInput struct {
	Skill string `json:"skill" jsonschema:"the skill's name, as list_skills names it, such as check-budget or recipes"`
	File  string `json:"file,omitempty" jsonschema:"one of the skill's files list_skills names, such as references/weekly-services-pulse.md; its SKILL.md when omitted"`
}

// GetSkillResult is one file of a skill.
type GetSkillResult struct {
	Skill   string `json:"skill"`
	File    string `json:"file"`
	Content string `json:"content" jsonschema:"the file's markdown"`
}

func (h *handlers) listSkills(_ context.Context, _ ListSkillsInput) (ListSkillsResult, error) {
	list, err := skills.List()
	return ListSkillsResult{Skills: list}, err
}

func (h *handlers) getSkill(_ context.Context, in GetSkillInput) (GetSkillResult, error) {
	file := in.File
	if file == "" {
		file = skills.Main
	}
	content, err := skills.Read(in.Skill, file)
	if err != nil {
		return GetSkillResult{}, err
	}
	return GetSkillResult{Skill: in.Skill, File: file, Content: content}, nil
}
