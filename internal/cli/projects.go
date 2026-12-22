package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
)

func (c *commandLine) projects(args []string) error {
	subcommand := ""
	if len(args) > 0 && (args[0] == "add" || args[0] == "update" || args[0] == "remove") {
		subcommand, args = args[0], args[1:]
	}
	values, flags := "", "json"
	if subcommand == "add" || subcommand == "update" {
		values = "name cwd additional-dir repo-key"
	}
	if subcommand == "update" {
		flags += " clear-add-dirs"
	}
	opts, err := parse(args, values, flags)
	if err != nil {
		return err
	}
	if opts.help {
		_, err := fmt.Fprint(c.out, commandHelp("projects"))
		return err
	}
	target := ""
	if subcommand == "update" || subcommand == "remove" {
		if len(opts.args) != 1 {
			return errors.New("Specify a project name or ID")
		}
		target = opts.args[0]
	} else if len(opts.args) != 0 {
		return errors.New("Unexpected arguments")
	}
	if err := c.openStore(); err != nil {
		return err
	}
	if subcommand == "" {
		projects, err := c.store.Projects()
		if err != nil {
			return err
		}
		if opts.flag("json") {
			return c.json(projects)
		}
		if len(projects) == 0 {
			_, err := fmt.Fprintln(c.out, "No projects")
			return err
		}
		for _, p := range projects {
			if err := c.projectTSV(p); err != nil {
				return err
			}
		}
		return nil
	}
	var project domain.Project
	input := domain.Project{
		Name: opts.get("name"), Cwd: opts.get("cwd"), RepoKey: opts.get("repo-key"),
	}
	if subcommand == "remove" {
		project, err = c.store.RemoveProject(target)
	} else {
		if opts.has("additional-dir") || opts.flag("clear-add-dirs") {
			dirs := opts.values["additional-dir"]
			if opts.flag("clear-add-dirs") {
				dirs = []string{}
			}
			input.AdditionalDirs = &dirs
		}
		project, err = c.store.SaveProject(target, input)
	}
	if err != nil {
		return err
	}
	if subcommand == "remove" {
		if opts.flag("json") {
			return c.json(map[string]any{"removed": true, "id": project.ID, "name": project.Name})
		}
		_, err := fmt.Fprintf(c.out, "removed: %s\t%s\n", project.ID, project.Name)
		return err
	}
	if opts.flag("json") {
		return c.json(project)
	}
	return c.projectTSV(project)
}

func (c *commandLine) projectTSV(p domain.Project) error {
	dirs := ""
	if p.AdditionalDirs != nil {
		dirs = strings.Join(*p.AdditionalDirs, ",")
	}
	_, err := fmt.Fprintf(c.out, "%s\t%s\t%s\t%s\n", p.ID, p.Name, p.Cwd, dirs)
	return err
}
