// Copyright 2022-2026 LiveKit, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

var (
	ProjectCommands = []*cli.Command{
		{
			Name:   "project",
			Usage:  "Add or remove projects and view existing project properties",
			Before: loadProjectConfig,
			Commands: []*cli.Command{
				{
					Name:      "add",
					Usage:     "Save a server URL and API key as a project, for --legacy-auth and self-hosted servers (to sign in to LiveKit Cloud, see `lk cloud auth`)",
					ArgsUsage: "[PROJECT_NAME]",
					Action:    addProject,
					Flags: []cli.Flag{
						&cli.StringFlag{
							Name:  "url",
							Usage: "WebSocket `URL` of the LiveKit server. If unset, the CLI asks for it. Required in non-interactive mode.",
						},
						&cli.StringFlag{
							Name:  "api-key",
							Usage: "Project API `KEY`. If unset, the CLI asks for it. Required in non-interactive mode.",
						},
						&cli.StringFlag{
							Name:  "api-secret",
							Usage: "Project API `SECRET`. If unset, the CLI asks for it. Required in non-interactive mode.",
						},
						&cli.BoolFlag{
							Name:  "default",
							Usage: "Set this project as the default.",
						},
					},
				},
				{
					Name:      "list",
					Usage:     "List all configured projects",
					UsageText: "lk project list [options]",
					Action:    listProjects,
					Flags:     []cli.Flag{jsonFlagWithUsage("Output as JSON, including each project's API key and secret.")},
				},
				{
					Name:      "get",
					Usage:     "Get a LiveKit Cloud project by ID",
					UsageText: "lk project get PROJECT_ID",
					ArgsUsage: "PROJECT_ID",
					Metadata:  userAuthOnly,
					Action:    getUserProject,
					Flags:     []cli.Flag{jsonFlag},
				},
				{
					Name:      "create",
					Usage:     "Create a new LiveKit Cloud project",
					UsageText: "lk project create PROJECT_NAME [--private] [--pinned-regions REGIONS] ...",
					ArgsUsage: "PROJECT_NAME",
					Metadata:  userAuthOnly,
					Action:    createUserProject,
					Flags:     append(projectSettingsFlags(true), jsonFlag),
				},
				{
					Name:      "update",
					Usage:     "Rename a LiveKit Cloud project or change its settings",
					UsageText: "lk project update PROJECT_ID [--name NEW_NAME] [--analytics=false] ...",
					ArgsUsage: "PROJECT_ID",
					Metadata:  userAuthOnly,
					Action:    updateUserProject,
					Flags: append([]cli.Flag{
						&cli.StringFlag{
							Name:  "name",
							Usage: "New project `NAME`.",
						},
					}, append(projectSettingsFlags(false), jsonFlag)...),
				},
				{
					Name:      "delete",
					Usage:     "Delete a LiveKit Cloud project",
					UsageText: "lk project delete PROJECT_ID",
					ArgsUsage: "PROJECT_ID",
					Metadata:  userAuthOnly,
					Action:    deleteUserProject,
					Flags:     []cli.Flag{jsonFlag},
				},
				{
					Name:      "remove",
					Usage:     "Remove an existing project from config",
					UsageText: "lk project remove PROJECT_NAME",
					ArgsUsage: "PROJECT_NAME",
					Action:    removeProject,
				},
				{
					Name:      "set-default",
					Usage:     "Set a project as default to use with other commands",
					UsageText: "lk project set-default PROJECT_NAME",
					ArgsUsage: "PROJECT_NAME",
					Action:    setDefaultProject,
				},
			},
		},
	}

	cliConfig      *config.CLIConfig
	defaultProject *config.ProjectConfig
	nameRegex      = regexp.MustCompile(`^[a-zA-Z0-9_\-]+$`)
	urlRegex       = regexp.MustCompile(`^(http|https|ws|wss)://[^\s/$.?#].[^\s]*$`)
)

func loadProjectConfig(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	conf, err := config.LoadOrCreate()
	if err != nil {
		return ctx, err
	}
	cliConfig = conf

	if cliConfig.DefaultProject != "" {
		for _, p := range cliConfig.Projects {
			if p.Name == cliConfig.DefaultProject {
				defaultProject = &p
				break
			}
		}
	}
	return ctx, nil
}

func addProject(ctx context.Context, cmd *cli.Command) error {
	p := config.ProjectConfig{}
	var err error
	var prompts []huh.Field

	// Name
	validateName := func(val string) error {
		if !nameRegex.MatchString(val) {
			return errors.New("name can only contain alphanumeric characters, dashes and underscores")
		}
		// cannot conflict with existing projects
		for _, p := range cliConfig.Projects {
			if p.Name == val {
				return errors.New("name already exists")
			}
		}
		return nil
	}

	if SkipPrompts(cmd) {
		p.Name = cmd.Args().Get(0)
		p.URL = cmd.String("url")
		p.APIKey = cmd.String("api-key")
		p.APISecret = cmd.String("api-secret")
		if p.Name == "" || p.URL == "" || p.APIKey == "" || p.APISecret == "" {
			return errors.New("non-interactive mode: provide project name as argument and --url, --api-key, --api-secret")
		}
		if err = validateName(p.Name); err != nil {
			return err
		}
		if _, err := url.Parse(p.URL); err != nil {
			return err
		}
		if len(p.APIKey) < 3 || len(p.APISecret) < 3 {
			return errors.New("api-key and api-secret must be at least 3 characters")
		}
		if cmd.Bool("default") || defaultProject == nil {
			cliConfig.DefaultProject = p.Name
		}
		cliConfig.Projects = append(cliConfig.Projects, p)
		if err = cliConfig.PersistIfNeeded(); err != nil {
			return err
		}
		listProjects(ctx, cmd)
		return nil
	}

	if p.Name = cmd.Args().Get(0); p.Name != "" {
		if err = validateName(p.Name); err != nil {
			return err
		}
		out.Statusf("  Project Name: %s", p.Name)
	} else {
		prompts = append(prompts, huh.NewInput().
			Title("Project Name").
			Placeholder("my-project").
			Prompt("").
			Validate(validateName).
			Value(&p.Name))
	}

	// URL
	validateURL := func(val string) error {
		if !urlRegex.MatchString(val) {
			return errors.New("URL must start with http[s]:// or ws[s]://")
		}
		_, err := url.Parse(val)
		return err
	}
	if p.URL = cmd.String("url"); p.URL != "" {
		if err = validateURL(p.URL); err != nil {
			return err
		}
		out.Statusf("  URL: %s", p.URL)
	} else {
		prompts = append(prompts, huh.NewInput().
			Title("Project URL").
			Placeholder("wss://my-project.livekit.cloud").
			Prompt("").
			Validate(validateURL).
			Value(&p.URL))
	}

	// API key
	validateKey := func(val string) error {
		if len(val) < 3 {
			return errors.New("value must be at least 3 characters")
		}
		return nil
	}
	if p.APIKey = cmd.String("api-key"); p.APIKey != "" {
		if err = validateKey(p.APIKey); err != nil {
			return err
		}
		out.Statusf("  API Key: %s", p.APIKey)
	} else {
		prompts = append(prompts, huh.NewInput().
			Title("API Key").
			Placeholder("APIxxxxxxxxxxxx").
			Prompt("").
			Validate(validateKey).
			Value(&p.APIKey))
	}

	// API Secret
	if p.APISecret = cmd.String("api-secret"); p.APISecret != "" {
		if err = validateKey(p.APISecret); err != nil {
			return err
		}
		out.Statusf("  API Secret: %s", p.APISecret)
	} else {
		prompts = append(prompts, huh.NewInput().
			Title("API Secret").
			Placeholder("****************************").
			Prompt("").
			Validate(validateKey).
			Value(&p.APISecret))
	}

	// if it's first project, make it default
	isDefault := false
	if cmd.Bool("default") || defaultProject == nil {
		isDefault = true
	} else if !cmd.IsSet("default") {
		prompts = append(prompts, util.Confirm().
			Title("Make this project default?").
			Value(&isDefault).
			WithTheme(util.FormTheme()))
	}

	if len(prompts) > 0 {
		var groups []*huh.Group
		for _, p := range prompts {
			groups = append(groups, huh.NewGroup(p))
		}
		err = huh.NewForm(groups...).
			WithTheme(util.FormTheme()).
			RunWithContext(ctx)
		if err != nil {
			return err
		}
	}

	if isDefault {
		cliConfig.DefaultProject = p.Name
	}

	cliConfig.Projects = append(cliConfig.Projects, p)

	// save config
	if err = cliConfig.PersistIfNeeded(); err != nil {
		return err
	}

	listProjects(ctx, cmd)

	return nil
}

func listProjects(ctx context.Context, cmd *cli.Command) error {
	if userAuthEnabled(cmd) {
		return listUserProjects(ctx, cmd)
	}

	if len(cliConfig.Projects) == 0 {
		out.Status("No API-key projects configured. Run `lk cloud auth` to sign in to LiveKit Cloud, or `lk project add` to save an API key.")
		return nil
	}

	baseStyle := util.Theme.Form.Base.Foreground(util.Fg).Padding(0, 1)
	headerStyle := baseStyle.Bold(true)
	selectedStyle := util.Theme.Focused.Title.Padding(0, 1)

	if cmd.Bool("json") {
		util.PrintJSON(cliConfig.Projects)
	} else {
		table := util.CreateTable().
			StyleFunc(func(row, col int) lipgloss.Style {
				switch {
				case row == table.HeaderRow:
					return headerStyle
				case cliConfig.Projects[row].Name == cliConfig.DefaultProject:
					return selectedStyle
				default:
					return baseStyle
				}
			}).
			Headers("Name", "Project ID", "URL", "API Key")
		for _, p := range cliConfig.Projects {
			var pName string
			if p.Name == cliConfig.DefaultProject {
				pName = "* " + p.Name
			} else {
				pName = "  " + p.Name
			}
			table.Row(pName, p.ProjectId, p.URL, p.APIKey)
		}
		out.Result(table)
	}

	return nil
}

// listUserProjects lists the projects accessible to the signed-in user via the
// Public API, for `lk project list` as a signed-in user.
//
// NOTE: it fetches live on each call. The per-user project cache
// (config.UserConfig.Projects) exists for project *resolution* by scoped
// commands and is populated there; a read-only list stays quiet and does not
// persist config.
func listUserProjects(ctx context.Context, cmd *cli.Command) error {
	conf, user, err := requireUserSession(cmd)
	if err != nil {
		return err
	}

	// Listing refreshes the per-user cache from the API.
	projects, entries, err := refreshUserProjectList(ctx, conf, user)
	if err != nil {
		return cloudAPIError(err)
	}
	items := render.ProjectItems(projects, projectAliases(entries))

	if cmd.Bool("json") {
		util.PrintJSON(items)
		return nil
	}
	if len(items) == 0 {
		out.Status("No projects found for this account.")
		return nil
	}
	var defaultID string
	if p := matchDefaultProject(conf, user); p != nil {
		defaultID = p.ProjectId
	}
	out.Result(render.ProjectTable(items, defaultID))
	return nil
}

// getUserProject implements `lk project get PROJECT_ID` (user auth only).
func getUserProject(ctx context.Context, cmd *cli.Command) error {
	if err := requireUserAuth(cmd); err != nil {
		return err
	}
	client, conf, user, err := newCloudAPIClient(cmd)
	if err != nil {
		return err
	}
	id, err := resolveProjectRef(ctx, cmd, conf, user, cmd.Args().First())
	if err != nil {
		return err
	}
	project, err := client.GetProject(ctx, id)
	if err != nil {
		return cloudAPIError(err)
	}
	return renderProject(cmd, *project)
}

// createUserProject implements `lk project create PROJECT_NAME` (user auth only).
func createUserProject(ctx context.Context, cmd *cli.Command) error {
	if err := requireUserAuth(cmd); err != nil {
		return err
	}
	name := cmd.Args().First()
	if name == "" {
		return errors.New("project name is required")
	}
	settings, err := projectSettingsFromFlags(cmd)
	if err != nil {
		return err
	}
	settings.Name = &name
	client, _, _, err := newCloudAPIClient(cmd)
	if err != nil {
		return err
	}
	project, err := client.CreateProject(ctx, settings)
	if err != nil {
		return cloudAPIError(err)
	}
	out.Statusf("Created project %s", util.Accented(util.Deref(project.Name)))
	return renderProject(cmd, *project)
}

// updateUserProject implements `lk project update PROJECT_ID [settings]` (user auth only).
func updateUserProject(ctx context.Context, cmd *cli.Command) error {
	if err := requireUserAuth(cmd); err != nil {
		return err
	}
	settings, err := projectUpdateFromFlags(cmd)
	if err != nil {
		return err
	}
	client, conf, user, err := newCloudAPIClient(cmd)
	if err != nil {
		return err
	}
	id, err := resolveProjectRef(ctx, cmd, conf, user, cmd.Args().First())
	if err != nil {
		return err
	}
	project, err := client.UpdateProject(ctx, id, settings)
	if err != nil {
		return cloudAPIError(err)
	}
	out.Statusf("Updated project %s", util.Accented(util.Deref(project.Id)))
	return renderProject(cmd, *project)
}

// deleteUserProject implements `lk project delete PROJECT_ID` (user auth only).
func deleteUserProject(ctx context.Context, cmd *cli.Command) error {
	if err := requireUserAuth(cmd); err != nil {
		return err
	}
	client, conf, user, err := newCloudAPIClient(cmd)
	if err != nil {
		return err
	}
	// Deleting acts only on a project named on this command line, by ref or
	// --subdomain (resolveProjectRef's steps 1 and 2). It never infers one
	// from LIVEKIT_URL, a livekit.toml or the default project: without a
	// name, the user always picks (and non-interactive mode errors unless the
	// account has exactly one project).
	var id string
	if ref := cmp.Or(cmd.Args().First(), cmd.String("project")); ref != "" || cmd.String("subdomain") != "" {
		id, err = resolveProjectRef(ctx, cmd, conf, user, ref)
	} else {
		ignoreEnvURL()
		id, err = pickUserProject(ctx, cmd, conf, user)
	}
	if err != nil {
		return err
	}

	if err := confirmDestroy(ctx, cmd, fmt.Sprintf("Delete project %s? This cannot be undone.", id),
		fmt.Sprintf("this deletes project %s, which can't be undone", id)); err != nil {
		return err
	}

	if err := client.DeleteProject(ctx, id); err != nil {
		return cloudAPIError(err)
	}

	return util.RenderAction(out, cmd.Bool("json"), "id", id, "deleted", fmt.Sprintf("Deleted project %s", util.Accented(id)))
}

// projectCacheEntries builds per-user cache entries for the given projects,
// assigning each a unique URL-safe alias derived from its name (deduplicated
// with a numeric suffix, in list order). Used both to populate the config cache
// and to render project listings, so the displayed alias matches the one stored
// for --project lookup.
func projectCacheEntries(projects []oapi.LivekitPublicapiProjectsV1Project) []config.UserProjectConfig {
	used := make(map[string]bool, len(projects))
	entries := make([]config.UserProjectConfig, len(projects))
	for i, p := range projects {
		base := projectAliasBase(p)
		alias := base
		for k := 2; alias != "" && used[alias]; k++ {
			alias = fmt.Sprintf("%s-%d", base, k)
		}
		if alias != "" {
			used[alias] = true
		}
		entries[i] = config.UserProjectConfig{
			ProjectId: util.Deref(p.Id),
			Name:      util.Deref(p.Name),
			Subdomain: util.Deref(p.Subdomain),
			URL:       util.Deref(p.Url),
			Alias:     alias,
		}
	}
	return entries
}

// projectAliasBase derives a project's base alias: the subdomain with its
// generated suffix stripped (as the old API-key flow did via util.URLSafeName),
// falling back to a slug of the display name when no subdomain is present.
func projectAliasBase(p oapi.LivekitPublicapiProjectsV1Project) string {
	if sub := util.Deref(p.Subdomain); sub != "" {
		if i := strings.LastIndex(sub, "-"); i > 0 {
			return sub[:i]
		}
		return sub
	}
	return util.Slugify(util.Deref(p.Name))
}

// projectAliases is the alias of each cache entry, in order.
func projectAliases(entries []config.UserProjectConfig) []string {
	aliases := make([]string, len(entries))
	for i, e := range entries {
		aliases[i] = e.Alias
	}
	return aliases
}

// projectItems pairs projects from the Public API with the aliases lk
// derives for them, as `lk project list` does, for printing.
func projectItems(projects []oapi.LivekitPublicapiProjectsV1Project) []render.ProjectItem {
	return render.ProjectItems(projects, projectAliases(projectCacheEntries(projects)))
}

// renderProject outputs a single Public API project: as JSON (--json), the
// project as the API sends it with its alias, or one field to a line.
func renderProject(cmd *cli.Command, project oapi.LivekitPublicapiProjectsV1Project) error {
	return render.Project(out, cmd.Bool("json"), projectItems([]oapi.LivekitPublicapiProjectsV1Project{project})[0])
}

// renderProjects outputs one page of Public API projects as JSON or a table,
// with the aliases that `lk project list` gives them. A non-empty nextCursor
// is surfaced for iteration (a util.Page in JSON; the next page's command in
// table mode).
func renderProjects(cmd *cli.Command, projects []oapi.LivekitPublicapiProjectsV1Project, nextCursor string) error {
	items := projectItems(projects)
	if cmd.Bool("json") {
		return util.PrintJSONTo(out.ResultWriter(), util.NewPage(items, nextCursor))
	}
	if len(items) == 0 {
		out.Status("No projects found.")
		return nil
	}
	out.Result(render.ProjectTable(items, ""))
	if nextCursor != "" {
		out.Statusf("More results available — next page: %s", util.NextPageHint(nextCursor))
	}
	return nil
}

func removeProject(ctx context.Context, cmd *cli.Command) error {
	if cmd.NArg() == 0 {
		_ = cli.ShowSubcommandHelp(cmd)
		return errors.New("project name is required")
	}
	name := cmd.Args().First()
	return cliConfig.RemoveProject(name)
}

func setDefaultProject(ctx context.Context, cmd *cli.Command) error {
	if cmd.NArg() == 0 {
		_ = cli.ShowSubcommandHelp(cmd)
		return errors.New("project name is required")
	}
	name := cmd.Args().First()
	if userAuthEnabled(cmd) {
		return setDefaultUserProject(ctx, cmd, name)
	}

	for _, p := range cliConfig.Projects {
		if p.Name != name {
			continue
		}

		cliConfig.DefaultProject = p.Name
		if err := cliConfig.PersistIfNeeded(); err != nil {
			return err
		}
		out.Statusf("Default project set to [%s]", util.Accented(p.Name))
		return nil
	}

	return config.ProjectNotFoundError(cliConfig.Projects)
}

// setDefaultUserProject implements `lk project set-default REF` for a signed-in user.
// REF resolves against the user's projects. default_project stays a single
// setting shared with API-key mode: it stores the name of a matching API-key
// project entry when one exists (so both modes agree), and the project id
// otherwise.
func setDefaultUserProject(ctx context.Context, cmd *cli.Command, ref string) error {
	conf, user, err := requireUserSession(cmd)
	if err != nil {
		return err
	}
	id, err := resolveProjectRef(ctx, cmd, conf, user, ref)
	if err != nil {
		return err
	}
	p := user.FindProject(id)
	if p == nil {
		return fmt.Errorf("project %q not found for %s", ref, userLabel(user))
	}

	setDefaultProjectEntry(conf, p)
	if err := conf.PersistIfNeeded(); err != nil {
		return err
	}
	out.Statusf("Default project set to [%s]", util.Accented(cmp.Or(p.Name, p.ProjectId)))
	return nil
}

// setDefaultProjectEntry makes p, one of a user's projects, the default
// project. default_project is a single setting shared with API-key mode: it
// holds the name of p's API-key project in the CLI config when there is one,
// so that both modes agree, and p's ID otherwise.
func setDefaultProjectEntry(conf *config.CLIConfig, p *config.UserProjectConfig) {
	conf.DefaultProject = p.ProjectId
	for _, lp := range conf.Projects {
		if lp.ProjectId == p.ProjectId {
			conf.DefaultProject = lp.Name
			break
		}
	}
}
