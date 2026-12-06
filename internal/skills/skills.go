// Package skills serves the Costfluent agent skills from a copy built into the binary, so an
// assistant connected only to the MCP server reads them with nothing to install.
// data/ is a generated copy of the published Costfluent agent skills; never edit it here.
package skills

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

//go:embed data
var data embed.FS

// root is the folder of data that holds one folder per skill.
const root = "data"

// Main is the file every skill has: its frontmatter and its instructions.
const Main = "SKILL.md"

// name is a skill folder's name as the Agent Skills standard writes one.
var name = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// Errors Read returns; each names what the caller can do instead.
var (
	ErrUnknownSkill = errors.New("no such skill; list_skills names them")
	ErrBadPath      = errors.New("file must be a path inside the skill, such as SKILL.md or references/<name>.md, without .. or a leading /")
	ErrUnknownFile  = errors.New("the skill has no such file; list_skills names its files")
)

// Skill is one skill as list_skills names it.
type Skill struct {
	Name        string   `json:"name" jsonschema:"the skill's name, which get_skill takes"`
	Description string   `json:"description" jsonschema:"what the skill does and when to use it"`
	Writes      bool     `json:"writes,omitempty" jsonschema:"true when the skill saves something in Costfluent after the user agrees"`
	Files       []string `json:"files" jsonschema:"the skill's files, SKILL.md first, each a path get_skill reads"`
}

// List returns every skill, by name, with its description, whether it writes and its files.
func List() ([]Skill, error) {
	entries, err := fs.ReadDir(data, root)
	if err != nil {
		return nil, err
	}
	var skills []Skill
	for _, entry := range entries {
		if !entry.IsDir() || !name.MatchString(entry.Name()) {
			continue
		}
		skill, err := load(entry.Name())
		if err != nil {
			return nil, err
		}
		skills = append(skills, skill)
	}
	return skills, nil
}

func load(skill string) (Skill, error) {
	main, err := fs.ReadFile(data, path.Join(root, skill, Main))
	if err != nil {
		return Skill{}, fmt.Errorf("skill %s: %w", skill, err)
	}
	s := Skill{Name: skill}
	s.Description, s.Writes = frontmatter(string(main))
	err = fs.WalkDir(data, path.Join(root, skill), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		s.Files = append(s.Files, strings.TrimPrefix(p, path.Join(root, skill)+"/"))
		return nil
	})
	if err != nil {
		return Skill{}, err
	}
	// SKILL.md first, then the rest in path order, as WalkDir returns them.
	slices.SortStableFunc(s.Files, func(a, b string) int {
		switch {
		case a == Main:
			return -1
		case b == Main:
			return 1
		}
		return 0
	})
	return s, nil
}

// frontmatter reads the description and the metadata writes flag of a SKILL.md: one line each, the
// form every published skill keeps.
func frontmatter(text string) (description string, writes bool) {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", false
	}
	inMetadata := false
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			break
		}
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		key, value, _ := strings.Cut(strings.TrimSpace(line), ":")
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch {
		case !indented && key == "description":
			description = value
		case !indented:
			inMetadata = key == "metadata"
		case inMetadata && key == "writes":
			writes = value == "true"
		}
	}
	return description, writes
}

// Read returns a file of a skill, its SKILL.md when file is empty. It reads only the skill's own
// files in the built-in copy: an unknown skill, a path leaving the skill and a file the skill does
// not hold are refused.
func Read(skill, file string) (string, error) {
	if !name.MatchString(skill) {
		return "", ErrUnknownSkill
	}
	if info, err := fs.Stat(data, path.Join(root, skill)); err != nil || !info.IsDir() {
		return "", ErrUnknownSkill
	}
	if file == "" {
		file = Main
	}
	// fs.ValidPath refuses a leading /, a .. or . element and an empty one; a backslash is a
	// separator on Windows, where a client may have written the path.
	if strings.Contains(file, "\\") || !fs.ValidPath(file) {
		return "", ErrBadPath
	}
	content, err := fs.ReadFile(data, path.Join(root, skill, file))
	if err != nil {
		return "", ErrUnknownFile
	}
	return string(content), nil
}
