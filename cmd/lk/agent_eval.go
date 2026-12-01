// Copyright 2026 LiveKit, Inc.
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
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v2/pkg/public"
	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v2/pkg/public/render"
	"github.com/livekit/livekit-cli/v2/pkg/util"
)

// init appends `lk agent eval` to `lk agent`. It reads and changes a
// project's evals, its judge defaults and its session labels; the changes are
// in agent_eval_writes.go. Evals exist only on LiveKit Cloud,
// and only the Public API serves them, so every eval command requires
// --user-auth and calls pkg/public directly. Like the other Public-API-only
// groups, it is Hidden until a user signs in (see setUserAuthHidden). The
// results of the evals are under `lk analytics` (analytics_evals.go).
func init() {
	AgentCommands[0].Commands = append(AgentCommands[0].Commands, agentEvalCommand)
}

var agentEvalCommand = &cli.Command{
	Name:     "eval",
	Aliases:  []string{"evals"},
	Usage:    "Manage the evals that score your agents' sessions on LiveKit Cloud (requires --user-auth)",
	Hidden:   true,
	Metadata: userAuthOnly,
	Description: `An eval is a set of criteria that LiveKit checks on each finished live session
of a project's agents, to score the session. A rule or a code check decides
some criteria; an LLM judge answers the questions of the others.

An eval's definition has revisions and a draft. LiveKit scores sessions with
the live revision only; a draft scores nothing until it is published.

A session label is an intent (what the user wanted) or an outcome (how the
session ended) that an LLM assigns to each finished session. An eval can run
only on the sessions with a label.

EVAL_ID is the EVAL_ ID that list prints. The results of the evals are under
lk analytics: evals, eval-sessions, labels and session evals.

Reading evals and labels, and validate, require the READ role on the project;
changing them requires the WRITE role.`,
	Commands: append([]*cli.Command{
		{
			Name:      "list",
			Usage:     "List the evals of a project",
			UsageText: "lk agent eval list [--agent-name NAME] [--show-deleted]",
			Description: "Prints one row per eval, sorted by name: its live revision, whether it has a draft, " +
				"the agents its live revision runs on, and whether it asks an LLM judge. --json prints the evals as the API sends them.",
			Action: projectRead(evalListOptions, fetchEvals),
			Flags: []cli.Flag{
				jsonFlag,
				&cli.StringFlag{
					Name:  "agent-name",
					Usage: "List only the evals that run on the agent `NAME`, including the evals that run on every agent",
				},
				&cli.BoolFlag{
					Name:  "show-deleted",
					Usage: "Also list the deleted evals",
				},
			},
		},
		{
			Name:      "get",
			Usage:     "Print an eval and its definition",
			UsageText: "lk agent eval get EVAL_ID [--revision N | --draft]",
			Description: "Prints the eval and one version of its definition: by default the live revision, or the draft " +
				"when nothing is published. --json prints the API's response, with a revision's resolved definition: " +
				"the definition with the project's judge defaults when it was published, which LiveKit scores sessions with. " +
				"A deleted eval is still readable.",
			ArgsUsage: "EVAL_ID",
			Action:    evalAction(evalVersionOptions, fetchEval),
			Flags:     append([]cli.Flag{jsonFlag}, evalGetFlags()...),
		},
		{
			Name:      "history",
			Usage:     "Print the history of an eval",
			UsageText: "lk agent eval history EVAL_ID [--kind KIND ...] [--limit N]",
			Description: "Prints the eval's changes, newest first, one row each: each publish, rollback, delete and undelete, " +
				"and each change of its name or description. Changes Scores says whether a new revision scores sessions " +
				"differently from the one before it. --json prints the entries as the API sends them.",
			ArgsUsage: "EVAL_ID",
			Action:    evalAction(evalHistoryOptions, fetchEvalHistory),
			Flags: append([]cli.Flag{
				jsonFlag,
				&cli.StringSliceFlag{
					Name: "kind",
					Usage: "Print only the changes of `KIND`: published, rolled-back, deleted, undeleted or details-changed; " +
						"repeatable, matches any (default every kind)",
				},
			}, readFlags("entries")...),
		},
		{
			Name:      "diff",
			Usage:     "Print the changes between two versions of an eval's definition",
			UsageText: "lk agent eval diff EVAL_ID --from VERSION --to VERSION",
			Description: "Prints each field that changed, sorted by path: + for a field added, - for one removed, " +
				"~ for one changed. A VERSION is a revision number or draft. The definitions are compared as they were written, " +
				"without the project's judge defaults. --json prints the changes as the API sends them.",
			ArgsUsage: "EVAL_ID",
			Action:    evalAction(evalDiffOptions, fetchEvalDiff),
			Flags:     append([]cli.Flag{jsonFlag}, evalDiffFlags()...),
		},
		{
			Name:  "defaults",
			Usage: "Print the project's judge defaults and the judge models a definition can name",
			Description: "Each eval uses the judge defaults for the judge settings that its definition doesn't set. " +
				"A revision keeps the defaults it was published with. --json prints the API's response.",
			Action:   projectRead(noReadOptions, fetchEvalDefaults),
			Flags:    []cli.Flag{jsonFlag},
			Commands: []*cli.Command{evalDefaultsSetCommand},
		},
		{
			Name:  "label",
			Usage: "Manage the session labels of a project",
			Commands: append([]*cli.Command{
				{
					Name:      "list",
					Usage:     "List the session labels of a project",
					UsageText: "lk agent eval label list [--kind intent|outcome] [--show-deleted]",
					Description: "Prints one row per label, sorted by name: its kind, its rating (an outcome only), " +
						"the agents it applies to, and its description, which the LLM that assigns labels reads. " +
						"--json prints the labels as the API sends them.",
					Action: projectRead(sessionLabelListOptions, fetchSessionLabels),
					Flags: []cli.Flag{
						jsonFlag,
						&cli.StringFlag{
							Name:  "kind",
							Usage: "List only the labels of `KIND`: intent or outcome (default both)",
						},
						&cli.BoolFlag{
							Name:  "show-deleted",
							Usage: "Also list the deleted labels",
						},
					},
				},
				{
					Name:        "settings",
					Usage:       "Print the settings that decide which sessions LiveKit labels",
					Description: "--json prints the settings as the API sends them.",
					Action:      projectRead(noReadOptions, fetchSessionLabelSettings),
					Flags:       []cli.Flag{jsonFlag},
					Commands:    []*cli.Command{labelSettingsSetCommand},
				},
			}, labelWriteCommands...),
		},
	}, evalWriteCommands...),
}

// noReadOptions is the options reader of a read that takes no flags of its
// own.
func noReadOptions(*cli.Command) (struct{}, error) { return struct{}{}, nil }

// evalAction builds the action of a command that reads or changes one eval of
// a project, named by the EVAL_ID argument (see actionWithID).
func evalAction[O any](
	readOptions func(*cli.Command) (O, error),
	fetch func(ctx context.Context, client *public.Client, projectID, evalID string, opts O, asJSON bool) error,
) cli.ActionFunc {
	return actionWithID("eval ID", readOptions, fetch)
}

// actionWithID builds the action of a command on one item of a project, such
// as an eval, named by its first argument; idName names the argument in the
// error when it is missing. Like projectRead's, the action refuses to run
// without --user-auth before checking anything else, then reads the argument
// and the command's options, so a bad flag fails before the project lookup.
func actionWithID[O any](
	idName string,
	readOptions func(*cli.Command) (O, error),
	run func(ctx context.Context, client *public.Client, projectID, id string, opts O, asJSON bool) error,
) cli.ActionFunc {
	return func(ctx context.Context, cmd *cli.Command) error {
		if err := requireUserAuth(cmd); err != nil {
			return err
		}
		id, err := extractArg(cmd)
		if err != nil {
			_ = cli.ShowSubcommandHelp(cmd)
			return errors.New(idName + " is required")
		}
		opts, err := readOptions(cmd)
		if err != nil {
			return err
		}
		client, conf, user, err := requireCloudClient(cmd)
		if err != nil {
			return err
		}
		projectID, err := resolveProjectRef(ctx, cmd, conf, user, "")
		if err != nil {
			return err
		}
		return run(ctx, client, projectID, id, opts, cmd.Bool("json"))
	}
}

// evalReadError annotates an error from a read of one eval: an unknown eval,
// revision or draft names the eval and the project, and says where to find
// the eval IDs; any other error is annotated as readAPIError does.
func evalReadError(err error, projectID, evalID string) error {
	if public.IsNotFound(err) {
		return fmt.Errorf("%w (eval %s in project %s) — %s lists the project's evals",
			err, evalID, projectID, util.Accented("lk agent eval list"))
	}
	return readAPIError(err, "a project's evals", projectReadAccess)
}

// evalListOptions reads the eval list flags.
func evalListOptions(cmd *cli.Command) (public.EvalListOptions, error) {
	return public.EvalListOptions{
		AgentName:   strings.TrimSpace(cmd.String("agent-name")),
		ShowDeleted: cmd.Bool("show-deleted"),
	}, nil
}

// fetchEvals reads a project's evals and prints them, saying why when there
// are none.
func fetchEvals(ctx context.Context, client *public.Client, projectID string, opts public.EvalListOptions, asJSON bool) error {
	evals, err := client.ListEvals(ctx, projectID, opts)
	if err != nil {
		return readAPIError(err, "a project's evals", projectReadAccess)
	}
	empty := "The project has no evals"
	if opts.AgentName != "" {
		empty = fmt.Sprintf("No evals run on the agent %s", opts.AgentName)
	}
	return render.Evals(out, asJSON, evals, empty)
}

// evalGetFlags returns fresh instances of `eval get`'s own flags (the --json
// flag is shared), so a test can parse them more than once.
func evalGetFlags() []cli.Flag {
	return []cli.Flag{
		&cli.IntFlag{
			Name:        "revision",
			Usage:       "Print revision `N` instead of the live one",
			HideDefault: true,
		},
		&cli.BoolFlag{
			Name:  "draft",
			Usage: "Print the draft instead of the live revision",
		},
	}
}

// evalVersionOptions reads --revision and --draft, which name the version of
// a definition that `eval get` prints; neither names the live revision.
func evalVersionOptions(cmd *cli.Command) (public.EvalVersion, error) {
	revision := cmd.Int("revision")
	if cmd.IsSet("revision") && revision < 1 {
		return public.EvalVersion{}, errors.New("--revision must be 1 or more")
	}
	if cmd.IsSet("revision") && cmd.Bool("draft") {
		return public.EvalVersion{}, errors.New("--revision can't be used with --draft")
	}
	return public.EvalVersion{Revision: revision, Draft: cmd.Bool("draft")}, nil
}

// fetchEval reads an eval and one version of its definition, and prints them.
func fetchEval(ctx context.Context, client *public.Client, projectID, evalID string, version public.EvalVersion, asJSON bool) error {
	got, err := client.GetEval(ctx, projectID, evalID, version)
	if err != nil {
		return evalReadError(err, projectID, evalID)
	}
	return render.Eval(out, asJSON, *got)
}

// evalHistoryOptions reads the history flags. A bad limit or kind fails here,
// before the project lookup.
func evalHistoryOptions(cmd *cli.Command) (public.EvalHistoryOptions, error) {
	page, err := pageOptions(cmd)
	if err != nil {
		return public.EvalHistoryOptions{}, err
	}
	opts := public.EvalHistoryOptions{PageOptions: page, Kinds: cmd.StringSlice("kind")}
	return opts, opts.Validate()
}

// fetchEvalHistory reads an eval's history, every page up to opts.Limit
// entries, and prints it.
func fetchEvalHistory(ctx context.Context, client *public.Client, projectID, evalID string, opts public.EvalHistoryOptions, asJSON bool) error {
	entries, next, err := readPages(opts.PageOptions, func(o public.PageOptions) ([]oapi.LivekitPublicapiEvalsV1EvalHistoryEntry, string, error) {
		read := opts
		read.PageOptions = o
		return client.ListEvalHistory(ctx, projectID, evalID, read)
	})
	if err != nil {
		return evalReadError(err, projectID, evalID)
	}
	empty := "The eval has no history yet"
	switch {
	case opts.Cursor != "":
		empty = "No more history"
	case len(opts.Kinds) > 0:
		empty = "The eval has no changes of those kinds"
	}
	return render.EvalHistory(out, asJSON, entries, next, empty)
}

// evalDiff is the two versions that `eval diff` compares.
type evalDiff struct {
	from, to public.EvalVersion
}

// evalDiffFlags returns fresh instances of `eval diff`'s own flags (the
// --json flag is shared).
func evalDiffFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{
			Name:     "from",
			Usage:    "The older `VERSION`: a revision number or draft",
			Required: true,
		},
		&cli.StringFlag{
			Name:     "to",
			Usage:    "The newer `VERSION`: a revision number or draft",
			Required: true,
		},
	}
}

// evalDiffOptions reads --from and --to, each a revision number or draft.
func evalDiffOptions(cmd *cli.Command) (evalDiff, error) {
	from, err := public.ParseEvalVersion(cmd.String("from"))
	if err != nil {
		return evalDiff{}, fmt.Errorf("--from: %w", err)
	}
	to, err := public.ParseEvalVersion(cmd.String("to"))
	if err != nil {
		return evalDiff{}, fmt.Errorf("--to: %w", err)
	}
	return evalDiff{from: from, to: to}, nil
}

// fetchEvalDiff reads the changes between two versions of an eval's
// definition and prints them.
func fetchEvalDiff(ctx context.Context, client *public.Client, projectID, evalID string, diff evalDiff, asJSON bool) error {
	changes, err := client.DiffEvalRevisions(ctx, projectID, evalID, diff.from, diff.to)
	if err != nil {
		return evalReadError(err, projectID, evalID)
	}
	empty := fmt.Sprintf("Versions %s and %s of the definition are the same", diff.from, diff.to)
	return render.EvalDiff(out, asJSON, changes, empty)
}

// fetchEvalDefaults reads a project's judge defaults and prints them.
func fetchEvalDefaults(ctx context.Context, client *public.Client, projectID string, _ struct{}, asJSON bool) error {
	defaults, err := client.GetEvalDefaults(ctx, projectID)
	if err != nil {
		return readAPIError(err, "a project's judge defaults", projectReadAccess)
	}
	return render.EvalDefaults(out, asJSON, *defaults)
}

// sessionLabelListOptions reads the label list flags. A bad kind fails here,
// before the project lookup.
func sessionLabelListOptions(cmd *cli.Command) (public.SessionLabelListOptions, error) {
	opts := public.SessionLabelListOptions{Kind: cmd.String("kind"), ShowDeleted: cmd.Bool("show-deleted")}
	return opts, opts.Validate()
}

// fetchSessionLabels reads a project's session labels and prints them,
// saying why when there are none.
func fetchSessionLabels(ctx context.Context, client *public.Client, projectID string, opts public.SessionLabelListOptions, asJSON bool) error {
	labels, err := client.ListSessionLabels(ctx, projectID, opts)
	if err != nil {
		return readAPIError(err, "a project's session labels", projectReadAccess)
	}
	empty := "The project has no session labels, so LiveKit labels no sessions"
	if opts.Kind != "" {
		empty = fmt.Sprintf("The project has no %s labels", strings.ToLower(strings.TrimSpace(opts.Kind)))
	}
	return render.SessionLabels(out, asJSON, labels, empty)
}

// fetchSessionLabelSettings reads a project's session label settings and
// prints them.
func fetchSessionLabelSettings(ctx context.Context, client *public.Client, projectID string, _ struct{}, asJSON bool) error {
	settings, err := client.GetSessionLabelSettings(ctx, projectID)
	if err != nil {
		return readAPIError(err, "a project's session label settings", projectReadAccess)
	}
	return render.SessionLabelSettings(out, asJSON, *settings)
}
