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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

// The commands in this file change a project's evals, judge defaults and
// session labels (`lk agent eval`). Each needs the WRITE role on the project,
// except validate, which saves nothing.
//
// The commands that make LiveKit start judging or labeling sessions with an
// LLM ask first, as the Public API's MCP tools do: publish, rollback,
// undelete, and creating or undeleting a label. Discard asks too, since a
// discarded draft is gone. --yes skips the question; a run that can't ask
// fails and says to pass --yes.

// definitionFileFlagName is the flag that names a definition file.
const definitionFileFlagName = "file"

// definitionFileFlag returns a fresh --file flag for a command that sends a
// definition; what names the definition, such as "eval definition".
func definitionFileFlag(what string) *cli.StringFlag {
	return &cli.StringFlag{
		Name:     definitionFileFlagName,
		Aliases:  []string{"f"},
		Usage:    "`FILE` that holds the " + what + ", a JSON object, or - to read it from stdin",
		Required: true,
	}
}

// saveEtagFlag returns a fresh --etag flag for `eval save`. Save sends only
// what the flag gives, so it never replaces a draft that the caller didn't read.
func saveEtagFlag() *cli.StringFlag {
	return &cli.StringFlag{
		Name: "etag",
		Usage: "The draftEtag `ETAG` of the draft you read, as `get --draft --json` prints it; " +
			"leave it out only when the eval has no draft",
	}
}

// draftEtagFlag returns a fresh --etag flag for `eval publish` and `eval
// discard`, which act on the draft that their question shows.
func draftEtagFlag() *cli.StringFlag {
	return &cli.StringFlag{
		Name: "etag",
		Usage: "Act only if the draft is still the one with draftEtag `ETAG`, as `get --draft --json` or `save` prints it; " +
			"required with --yes (default the draft the question shows)",
	}
}

// definitionHelp says how to get a definition to edit, for the commands that
// take one.
const definitionHelp = "A definition is a JSON object, as `lk agent eval get EVAL_ID --json` prints it under " +
	"draft.definition or revision.definition. To change an eval, save its definition, edit it, check it, then save it as the draft " +
	"and publish. When the eval has a draft, pass the draftEtag you read to save, so that you don't replace someone else's change:\n\n" +
	"  lk agent eval get EVAL_ID --draft --json > draft.json\n" +
	"  jq .draft.definition draft.json > eval.json\n" +
	"  lk agent eval validate --file eval.json\n" +
	"  lk agent eval save EVAL_ID --file eval.json --etag \"$(jq -r .draft.draftEtag draft.json)\"\n" +
	"  lk agent eval publish EVAL_ID --message \"what changed\"\n\n" +
	"For an eval with no draft, read `lk agent eval get EVAL_ID --json` and its revision.definition, and leave out --etag."

// evalWriteCommands are the `lk agent eval` commands that change an eval.
var evalWriteCommands = []*cli.Command{
	{
		Name:      "validate",
		Usage:     "Check an eval definition without saving it",
		UsageText: "lk agent eval validate --file FILE",
		Description: "Prints each field of the definition that is wrong or missing, and fails when there is one; " +
			"a definition can be published only when it has none. --json prints the API's response: the definition with " +
			"the project's judge defaults applied, and the violations. It saves nothing, so it needs only the READ role.\n\n" +
			definitionHelp,
		Action: projectRead(definitionFileOption, validateEval),
		Flags:  []cli.Flag{jsonFlag, definitionFileFlag("eval definition")},
	},
	{
		Name:      "create",
		Usage:     "Create an eval, with a definition as its first draft",
		UsageText: "lk agent eval create --name NAME [--description TEXT] --file FILE",
		Description: "The eval scores nothing until you publish its draft with `lk agent eval publish`. " +
			"--json prints the new eval and its draft.\n\n" + definitionHelp,
		Action: projectRead(evalCreateOptions, createEval),
		Flags:  append([]cli.Flag{jsonFlag}, evalCreateFlags()...),
	},
	{
		Name:        "update",
		Usage:       "Rename an eval or change its description",
		UsageText:   "lk agent eval update EVAL_ID [--name NAME] [--description TEXT]",
		Description: "The change takes effect at once, and needs no publish. --json prints the eval.",
		ArgsUsage:   "EVAL_ID",
		Action:      evalAction(evalUpdateOptions, updateEval),
		Flags: []cli.Flag{
			jsonFlag,
			&cli.StringFlag{Name: "name", Usage: "New `NAME`"},
			&cli.StringFlag{Name: "description", Usage: "New description `TEXT`; an empty one clears it"},
		},
	},
	{
		Name:      "save",
		Usage:     "Save a definition as an eval's draft, replacing the draft there",
		UsageText: "lk agent eval save EVAL_ID --file FILE [--etag ETAG]",
		Description: "The draft scores nothing until you publish it. --json prints the saved draft, with its new draftEtag.\n\n" +
			definitionHelp,
		ArgsUsage: "EVAL_ID",
		Action:    evalAction(evalSaveOptions, saveEvalDraft),
		Flags:     []cli.Flag{jsonFlag, definitionFileFlag("eval definition"), saveEtagFlag()},
	},
	{
		Name:      "discard",
		Usage:     "Discard an eval's draft",
		UsageText: "lk agent eval discard EVAL_ID [--yes --etag ETAG]",
		Description: "The live revision doesn't change. It asks first, since the draft is gone after; --yes skips the question " +
			"and needs --etag, so that a script discards only the draft it read.",
		ArgsUsage: "EVAL_ID",
		Action:    evalAction(evalDiscardOptions, discardEvalDraft),
		Flags:     []cli.Flag{jsonFlag, draftEtagFlag()},
	},
	{
		Name:      "publish",
		Usage:     "Publish an eval's draft as its next revision, and make it live",
		UsageText: "lk agent eval publish EVAL_ID [--message TEXT] [--yes --etag ETAG] [--allow-stale-base]",
		Description: "From then on the eval scores every matching live session of the project, and each criterion " +
			"that asks an LLM judge runs one, which LiveKit pays for. It asks first; --yes skips the question and needs --etag, " +
			"so that a script publishes only the draft it read. " +
			"When the live revision changed after the draft was made, it refuses: compare the two with `lk agent eval diff`, " +
			"and pass --allow-stale-base to publish anyway. --json prints the eval and the new revision.",
		ArgsUsage: "EVAL_ID",
		Action:    evalAction(evalPublishOptions, publishEvalDraft),
		Flags: []cli.Flag{
			jsonFlag,
			&cli.StringFlag{Name: "message", Aliases: []string{"m"}, Usage: "`TEXT` for the eval's history, such as what changed"},
			draftEtagFlag(),
			&cli.BoolFlag{Name: "allow-stale-base", Usage: "Publish also when the live revision changed after the draft was made; the draft replaces those changes"},
		},
	},
	{
		Name:      "rollback",
		Usage:     "Make a copy of an older revision of an eval its next, live revision",
		UsageText: "lk agent eval rollback EVAL_ID --revision N [--message TEXT]",
		Description: "From then on the eval scores sessions with that definition. The older revision and the history " +
			"don't change. It asks first; --yes skips the question. --json prints the eval and the new revision.",
		ArgsUsage: "EVAL_ID",
		Action:    evalAction(evalRollbackOptions, rollbackEval),
		Flags: []cli.Flag{
			jsonFlag,
			&cli.IntFlag{Name: "revision", Usage: "Revision `N` to copy; it must not be the live one", Required: true},
			&cli.StringFlag{Name: "message", Aliases: []string{"m"}, Usage: "`TEXT` for the eval's history, such as why"},
		},
	},
	{
		Name:        "delete",
		Usage:       "Delete an eval",
		UsageText:   "lk agent eval delete EVAL_ID",
		Description: "LiveKit stops scoring sessions with it, and its past results stay. `lk agent eval undelete` brings it back. --json prints the eval.",
		ArgsUsage:   "EVAL_ID",
		Action:      evalAction(noReadOptions, deleteEval),
		Flags:       []cli.Flag{jsonFlag},
	},
	{
		Name:  "undelete",
		Usage: "Bring a deleted eval back",
		Description: "If it has a live revision, LiveKit scores sessions with it again, so it asks first; " +
			"--yes skips the question. --json prints the eval.",
		UsageText: "lk agent eval undelete EVAL_ID",
		ArgsUsage: "EVAL_ID",
		Action:    evalAction(yesOption, undeleteEval),
		Flags:     []cli.Flag{jsonFlag},
	},
}

// evalDefaultsSetCommand replaces a project's judge defaults.
var evalDefaultsSetCommand = &cli.Command{
	Name:      "set",
	Usage:     "Replace the project's judge defaults",
	UsageText: "lk agent eval defaults set --file FILE",
	Description: "A revision keeps the defaults it was published with, so the change reaches an eval at its next publish. " +
		"To change the defaults, save them, edit them and set them:\n\n" +
		"  lk agent eval defaults --json | jq .defaults.definition > defaults.json\n" +
		"  lk agent eval defaults set --file defaults.json\n\n" +
		"--json prints the new defaults.",
	Action: projectRead(definitionFileOption, setEvalDefaults),
	Flags:  []cli.Flag{jsonFlag, definitionFileFlag("judge defaults")},
}

// labelAction builds the action of a command on one session label, named by
// the LABEL_ID argument (see actionWithID).
func labelAction[O any](
	readOptions func(*cli.Command) (O, error),
	run func(ctx context.Context, client *public.Client, projectID, labelID string, opts O, asJSON bool) error,
) cli.ActionFunc {
	return actionWithID("label ID", readOptions, run)
}

// labelWriteCommands are the `lk agent eval label` commands that change a
// label.
var labelWriteCommands = []*cli.Command{
	{
		Name:      "create",
		Usage:     "Create a session label",
		UsageText: "lk agent eval label create --kind intent|outcome --name NAME --description TEXT [--agent NAME ...] [--rating good|neutral|bad]",
		Description: "LiveKit applies the label to the sessions that end from then on, with an LLM that reads its description, " +
			"which LiveKit pays for; the first label of a project turns labeling on. It asks first; --yes skips the question. " +
			"--json prints the new label.",
		Action: projectRead(labelCreateOptions, createSessionLabel),
		Flags: []cli.Flag{
			jsonFlag,
			&cli.StringFlag{Name: "kind", Usage: "`KIND` of label: intent (what the user wanted) or outcome (how the session ended)", Required: true},
			&cli.StringFlag{Name: "name", Usage: "`NAME` of the label, 1 to 64 characters, unique among the active labels of its kind", Required: true},
			&cli.StringFlag{Name: "description", Usage: "`TEXT` that says which sessions get the label, 1 to 500 characters", Required: true},
			&cli.StringSliceFlag{Name: "agent", Usage: "Apply the label only to the agent `NAME`; repeatable (default every agent)"},
			&cli.StringFlag{Name: "rating", Usage: "For an outcome: whether it is a `RATING` good, neutral or bad way to end (default neutral)"},
		},
	},
	{
		Name:      "update",
		Usage:     "Change a session label",
		UsageText: "lk agent eval label update LABEL_ID [--name NAME] [--description TEXT] [--agent NAME ... | --all-agents] [--rating RATING]",
		Description: "A flag you leave out doesn't change. The kind of a label doesn't change. The change applies to the sessions " +
			"that end after it; evals name a label by its ID, so a new name doesn't change them. --json prints the label.",
		ArgsUsage: "LABEL_ID",
		Action:    labelAction(labelUpdateOptions, updateSessionLabel),
		Flags:     append([]cli.Flag{jsonFlag}, labelUpdateFlags()...),
	},
	{
		Name:      "delete",
		Usage:     "Delete a session label",
		UsageText: "lk agent eval label delete LABEL_ID",
		Description: "LiveKit stops assigning it, and the labels it assigned to past sessions stay. A note lists the evals " +
			"that still run only on sessions with the label; fix those. `lk agent eval label undelete` brings it back with the same ID. " +
			"--json prints the label and those evals.",
		ArgsUsage: "LABEL_ID",
		Action:    labelAction(noReadOptions, deleteSessionLabel),
		Flags:     []cli.Flag{jsonFlag},
	},
	{
		Name:      "undelete",
		Usage:     "Bring a deleted session label back",
		UsageText: "lk agent eval label undelete LABEL_ID",
		Description: "It keeps its ID, so the evals that name it match it again. If it is the only label of its kind, " +
			"labeling turns back on, so it asks first; --yes skips the question. --json prints the label.",
		ArgsUsage: "LABEL_ID",
		Action:    labelAction(yesOption, undeleteSessionLabel),
		Flags:     []cli.Flag{jsonFlag},
	},
}

// labelSettingsSetCommand changes a project's session label settings.
var labelSettingsSetCommand = &cli.Command{
	Name:  "set",
	Usage: "Change the settings that decide which sessions LiveKit labels",
	UsageText: "lk agent eval label settings set [--confidence-threshold N] [--min-duration DURATION] " +
		"[--min-user-turns N] [--skip-tag TAG ... | --no-skip-tags]",
	Description: "It reads the settings, changes the ones you pass, and saves them all, so a setting you leave out " +
		"keeps its value. --json prints the settings in effect after the change.",
	Action: projectRead(labelSettingsOptions, setSessionLabelSettings),
	Flags:  append([]cli.Flag{jsonFlag}, labelSettingsFlags()...),
}

// evalCreateFlags returns fresh instances of `eval create`'s own flags (the
// --json flag is shared), so a test can parse them more than once.
func evalCreateFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: "name", Usage: "`NAME` of the eval, unique in the project", Required: true},
		&cli.StringFlag{Name: "description", Usage: "`TEXT` that describes the eval"},
		definitionFileFlag("eval definition"),
	}
}

// labelUpdateFlags returns fresh instances of `label update`'s own flags.
func labelUpdateFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: "name", Usage: "New `NAME`"},
		&cli.StringFlag{Name: "description", Usage: "New description `TEXT`"},
		&cli.StringSliceFlag{Name: "agent", Usage: "Apply the label only to the agent `NAME`, replacing the agents it has; repeatable"},
		&cli.BoolFlag{Name: "all-agents", Usage: "Apply the label to every agent"},
		&cli.StringFlag{Name: "rating", Usage: "For an outcome: new `RATING` good, neutral or bad"},
	}
}

// labelSettingsFlags returns fresh instances of `label settings set`'s own
// flags.
func labelSettingsFlags() []cli.Flag {
	return []cli.Flag{
		&cli.FloatFlag{Name: "confidence-threshold", HideDefault: true, Usage: "Lowest confidence `N`, above 0 and at most 1, at which the LLM keeps a label (default 0.7)"},
		&cli.StringFlag{Name: "min-duration", Usage: "Label only sessions of at least `DURATION`, a whole number with s, m or h, such as 30s; none removes the limit"},
		&cli.IntFlag{Name: "min-user-turns", HideDefault: true, Usage: "Label only sessions with at least `N` user turns (default 1)"},
		&cli.StringSliceFlag{Name: "skip-tag", Usage: "Don't label sessions with the tag `TAG`; repeatable, replaces the tags there"},
		&cli.BoolFlag{Name: "no-skip-tags", Usage: "Label sessions whatever their tags"},
	}
}

// readDefinitionFile reads a definition, a JSON object, from path, or from
// stdin when path is "-". It refuses what isn't a JSON object, naming the
// line and column of a syntax error, and a whole `get --json` response, whose
// definition is one level down.
func readDefinitionFile(path string) (json.RawMessage, error) {
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		var syntaxErr *json.SyntaxError
		if errors.As(err, &syntaxErr) {
			line, col := lineAndColumn(data, syntaxErr.Offset)
			return nil, fmt.Errorf("%s isn't valid JSON: %v, at line %d, column %d", path, err, line, col)
		}
		return nil, fmt.Errorf("%s must hold a JSON object: %w", path, err)
	}
	// Go decodes a JSON null into a nil map without an error.
	if fields == nil {
		return nil, fmt.Errorf("%s must hold a JSON object", path)
	}
	_, hasEval := fields["eval"]
	_, hasDraft := fields["draft"]
	_, hasRevision := fields["revision"]
	_, hasDefaults := fields["defaults"]
	if (hasEval && (hasDraft || hasRevision)) || hasDefaults {
		return nil, fmt.Errorf("%s holds a whole --json response; pass only its definition, such as "+
			"jq '.draft.definition // .revision.definition' or jq .defaults.definition", path)
	}
	return json.RawMessage(bytes.TrimSpace(data)), nil
}

// lineAndColumn finds the 1-based line and column of the byte a JSON syntax
// error is at. The error's offset counts the bytes read, that byte included.
func lineAndColumn(data []byte, offset int64) (line, col int) {
	pos := min(max(int(offset)-1, 0), len(data))
	before := data[:pos]
	line = bytes.Count(before, []byte("\n")) + 1
	col = pos - bytes.LastIndexByte(before, '\n')
	return line, col
}

// definitionFileOption reads the definition that --file names.
func definitionFileOption(cmd *cli.Command) (json.RawMessage, error) {
	return readDefinitionFile(cmd.String(definitionFileFlagName))
}

// yesOption reads --yes, for a command that asks before its change and has
// no other options.
func yesOption(cmd *cli.Command) (bool, error) {
	return cmd.Bool("yes"), nil
}

// evalWriteError annotates an error from a change to an eval: an unknown
// eval as evalReadError does, a stale draftEtag with how to recover, and a
// permission denial with the role it needs. Any other error lists the fields
// the API named, as cloudAPIError does.
func evalWriteError(err error, projectID, evalID string) error {
	switch {
	case public.IsNotFound(err):
		return evalReadError(err, projectID, evalID)
	case public.IsAborted(err):
		return fmt.Errorf("%w — the draft isn't the one you read (without --etag, the eval must have no draft): "+
			"read it with %s, and repeat your change with its draftEtag in --etag",
			err, util.Accented("lk agent eval get "+evalID+" --draft --json"))
	case public.IsPermissionDenied(err):
		return fmt.Errorf("%w — changing a project's evals requires the WRITE role", err)
	}
	return cloudAPIError(err)
}

// labelWriteError annotates an error from a change to a session label, as
// evalWriteError does for an eval.
func labelWriteError(err error, projectID, labelID string) error {
	switch {
	case public.IsNotFound(err):
		return fmt.Errorf("%w (label %s in project %s) — %s lists the project's labels",
			err, labelID, projectID, util.Accented("lk agent eval label list --show-deleted"))
	case public.IsPermissionDenied(err):
		return fmt.Errorf("%w — changing a project's session labels requires the WRITE role", err)
	}
	return cloudAPIError(err)
}

// validateEval checks a definition and prints its violations, failing when
// there are any.
func validateEval(ctx context.Context, client *public.Client, projectID string, definition json.RawMessage, asJSON bool) error {
	got, err := client.ValidateEval(ctx, projectID, definition)
	if err != nil {
		return readAPIError(err, "a project's evals", projectReadAccess)
	}
	if err := render.EvalValidation(out, asJSON, *got); err != nil {
		return err
	}
	if n := len(got.Violations); n > 0 {
		return fmt.Errorf("the definition has %d violation(s), so it can't be published", n)
	}
	return nil
}

// evalCreate is what `eval create` sends.
type evalCreate struct {
	name, description string
	definition        json.RawMessage
}

// evalCreateOptions reads the eval create flags and the definition file.
func evalCreateOptions(cmd *cli.Command) (evalCreate, error) {
	name := strings.TrimSpace(cmd.String("name"))
	if name == "" {
		return evalCreate{}, errors.New("--name must not be empty")
	}
	definition, err := definitionFileOption(cmd)
	if err != nil {
		return evalCreate{}, err
	}
	return evalCreate{name: name, description: cmd.String("description"), definition: definition}, nil
}

// createEval creates an eval and says how to publish it.
func createEval(ctx context.Context, client *public.Client, projectID string, c evalCreate, asJSON bool) error {
	got, err := client.CreateEval(ctx, projectID, c.name, c.description, c.definition)
	if public.IsNotFound(err) {
		// No eval exists yet, so NotFound is about the project.
		return projectReadError(err, "evals", projectReadAccess)
	}
	if err != nil {
		return evalWriteError(err, projectID, "")
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), got)
	}
	id := util.Deref(got.Eval.EvalId)
	out.Statusf("Created eval %s (%s). Its draft scores nothing until you publish it: %s",
		util.Accented(id), c.name, util.Accented("lk agent eval publish "+id))
	return nil
}

// evalUpdate is what `eval update` changes; a nil field stays.
type evalUpdate struct {
	name, description *string
}

// evalUpdateOptions reads --name and --description, each only when given.
func evalUpdateOptions(cmd *cli.Command) (evalUpdate, error) {
	var u evalUpdate
	if cmd.IsSet("name") {
		name := strings.TrimSpace(cmd.String("name"))
		if name == "" {
			return u, errors.New("--name must not be empty")
		}
		u.name = &name
	}
	if cmd.IsSet("description") {
		description := cmd.String("description")
		u.description = &description
	}
	if u.name == nil && u.description == nil {
		return u, errors.New("nothing to change: pass --name or --description")
	}
	return u, nil
}

// updateEval changes an eval's name or description.
func updateEval(ctx context.Context, client *public.Client, projectID, evalID string, u evalUpdate, asJSON bool) error {
	e, err := client.UpdateEval(ctx, projectID, evalID, u.name, u.description)
	if err != nil {
		return evalWriteError(err, projectID, evalID)
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), e)
	}
	out.Statusf("Updated eval %s (%s)", util.Accented(evalID), util.Deref(e.Name))
	return nil
}

// evalSave is what `eval save` sends.
type evalSave struct {
	definition json.RawMessage
	etag       string
}

// evalSaveOptions reads the definition file and --etag.
func evalSaveOptions(cmd *cli.Command) (evalSave, error) {
	definition, err := definitionFileOption(cmd)
	if err != nil {
		return evalSave{}, err
	}
	return evalSave{definition: definition, etag: strings.TrimSpace(cmd.String("etag"))}, nil
}

// evalDiscard is what `eval discard` sends, and whether --yes skips the
// question.
type evalDiscard struct {
	etag string
	yes  bool
}

// evalDiscardOptions reads --etag and --yes.
func evalDiscardOptions(cmd *cli.Command) (evalDiscard, error) {
	d := evalDiscard{etag: strings.TrimSpace(cmd.String("etag")), yes: cmd.Bool("yes")}
	if err := requireEtagWithYes(d.yes, d.etag); err != nil {
		return evalDiscard{}, err
	}
	return d, nil
}

// requireEtagWithYes refuses --yes without --etag on publish and discard. The
// question names the draft a person acts on; a script that skips it must name
// the draft it read, or it can act on a draft someone saved since.
func requireEtagWithYes(yes bool, etag string) error {
	if yes && etag == "" {
		return errors.New("--yes needs --etag, " + draftEtagHint)
	}
	return nil
}

// draftEtagHint says where a script finds the --etag that --yes needs.
const draftEtagHint = "the draftEtag of the draft you read, as `get --draft --json` prints it"

// confirmDraftAction asks as confirmAction does before publish or discard
// acts on a draft. A run that can't ask fails with refusal, and names both
// flags that requireEtagWithYes needs to skip the question, not --yes alone.
func confirmDraftAction(ctx context.Context, yes bool, title, description, refusal string) error {
	if !yes && !isInteractive() {
		return errors.New(refusal + "; re-run with --yes and --etag, " + draftEtagHint)
	}
	return confirmAction(ctx, yes, title, description, refusal)
}

// draftChange says when an eval's draft last changed and who changed it, for
// the question that publish or discard asks.
func draftChange(draft *public.EvalDraft) string {
	change := "The draft last changed " + util.FormatTime(draft.UpdatedAt)
	if by := util.Deref(draft.UpdatedBy); by != "" {
		change += ", by " + by
	}
	return change + "."
}

// currentDraft reads an eval and its draft: nil when the eval has none.
func currentDraft(ctx context.Context, client *public.Client, projectID, evalID string) (oapi.LivekitPublicapiEvalsV1Eval, *public.EvalDraft, error) {
	got, err := client.GetEval(ctx, projectID, evalID, public.EvalVersion{Draft: true})
	if err == nil {
		return got.Eval, got.Draft, nil
	}
	if !public.IsNotFound(err) {
		return oapi.LivekitPublicapiEvalsV1Eval{}, nil, err
	}
	// The eval has no draft, or doesn't exist: reading its live revision
	// tells which.
	live, err := client.GetEval(ctx, projectID, evalID, public.EvalVersion{})
	if err != nil {
		return oapi.LivekitPublicapiEvalsV1Eval{}, nil, err
	}
	return live.Eval, nil, nil
}

// saveEvalDraft saves a definition as an eval's draft. It sends the etag
// that --etag gave, empty without it, so the API refuses to replace a draft
// that the caller didn't read.
func saveEvalDraft(ctx context.Context, client *public.Client, projectID, evalID string, s evalSave, asJSON bool) error {
	draft, err := client.SaveEvalDraft(ctx, projectID, evalID, s.definition, s.etag)
	if err != nil {
		return evalWriteError(err, projectID, evalID)
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), draft)
	}
	out.Statusf("Saved the draft of eval %s, draftEtag %s. It scores nothing until you publish it: %s",
		util.Accented(evalID), util.Deref(draft.DraftEtag), util.Accented("lk agent eval publish "+evalID))
	return nil
}

// discardEvalDraft discards an eval's draft, once confirmed.
func discardEvalDraft(ctx context.Context, client *public.Client, projectID, evalID string, d evalDiscard, asJSON bool) error {
	e, draft, err := currentDraft(ctx, client, projectID, evalID)
	if err != nil {
		return evalWriteError(err, projectID, evalID)
	}
	if draft == nil {
		return fmt.Errorf("eval %s has no draft to discard", evalID)
	}
	etag := d.etag
	if etag == "" {
		etag = util.Deref(draft.DraftEtag)
	}
	if err := confirmDraftAction(ctx, d.yes, fmt.Sprintf("Discard the draft of %s (%s)?", util.Deref(e.Name), evalID),
		draftChange(draft)+" The live revision doesn't change. The draft can't be brought back.",
		fmt.Sprintf("discarding the draft of %s loses it", evalID)); err != nil {
		return err
	}
	if err := client.DiscardEvalDraft(ctx, projectID, evalID, etag); err != nil {
		return evalWriteError(err, projectID, evalID)
	}
	return util.RenderAction(out, asJSON, "evalId", evalID, "discarded", "Discarded the draft of eval "+evalID)
}

// evalPublish is what `eval publish` sends, and whether --yes skips the
// question.
type evalPublish struct {
	public.EvalPublishOptions
	yes bool
}

// evalPublishOptions reads the publish flags.
func evalPublishOptions(cmd *cli.Command) (evalPublish, error) {
	p := evalPublish{
		EvalPublishOptions: public.EvalPublishOptions{
			Etag:           strings.TrimSpace(cmd.String("etag")),
			Message:        cmd.String("message"),
			AllowStaleBase: cmd.Bool("allow-stale-base"),
		},
		yes: cmd.Bool("yes"),
	}
	if err := requireEtagWithYes(p.yes, p.Etag); err != nil {
		return evalPublish{}, err
	}
	return p, nil
}

// publishEvalDraft publishes an eval's draft, once confirmed. It reads the
// draft first, to name what it publishes and, without --etag, to publish the
// draft that the question showed.
func publishEvalDraft(ctx context.Context, client *public.Client, projectID, evalID string, p evalPublish, asJSON bool) error {
	e, draft, err := currentDraft(ctx, client, projectID, evalID)
	if err != nil {
		return evalWriteError(err, projectID, evalID)
	}
	if draft == nil {
		return fmt.Errorf("eval %s has no draft to publish — save one with %s",
			evalID, util.Accented("lk agent eval save "+evalID+" --file FILE"))
	}
	if p.Etag == "" {
		p.Etag = util.Deref(draft.DraftEtag)
	}
	next := util.Deref(e.PublishedRevision) + 1
	if err := confirmDraftAction(ctx, p.yes,
		fmt.Sprintf("Publish the draft of %s (%s) as revision %d?", util.Deref(e.Name), evalID, next),
		draftChange(draft)+" From now on it scores every matching live session of the project, and runs an LLM judge for each judged criterion.",
		fmt.Sprintf("publishing %s makes LiveKit score live sessions with it", evalID)); err != nil {
		return err
	}
	got, err := client.PublishEvalDraft(ctx, projectID, evalID, p.EvalPublishOptions)
	if err != nil {
		// A stale base is one FailedPrecondition among others, such as a deleted
		// eval, so the hint shows only when the draft's base is not live.
		staleBase := util.Deref(draft.BaseRevision) != util.Deref(e.PublishedRevision)
		if staleBase && public.IsFailedPrecondition(err) && len(public.FieldViolations(err)) == 0 {
			return fmt.Errorf("%w — compare them with %s, then re-run with --allow-stale-base to publish anyway",
				err, util.Accented(fmt.Sprintf("lk agent eval diff %s --from %d --to draft", evalID, util.Deref(e.PublishedRevision))))
		}
		return evalWriteError(err, projectID, evalID)
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), got)
	}
	out.Statusf("Published eval %s as revision %d; it now scores every matching live session",
		util.Accented(evalID), revisionNumber(got))
	return nil
}

// revisionNumber is the number of the revision a publish or rollback made.
func revisionNumber(got *public.EvalWithVersion) int {
	if got.Revision != nil {
		return util.Deref(got.Revision.Revision)
	}
	return util.Deref(got.Eval.PublishedRevision)
}

// evalRollback is what `eval rollback` sends, and whether --yes skips the
// question.
type evalRollback struct {
	revision int
	message  string
	yes      bool
}

// evalRollbackOptions reads the rollback flags.
func evalRollbackOptions(cmd *cli.Command) (evalRollback, error) {
	revision := cmd.Int("revision")
	if revision < 1 {
		return evalRollback{}, errors.New("--revision must be 1 or more")
	}
	return evalRollback{revision: revision, message: cmd.String("message"), yes: cmd.Bool("yes")}, nil
}

// rollbackEval makes a copy of an older revision the live one, once
// confirmed.
func rollbackEval(ctx context.Context, client *public.Client, projectID, evalID string, r evalRollback, asJSON bool) error {
	if err := confirmAction(ctx, r.yes,
		fmt.Sprintf("Roll eval %s back to revision %d?", evalID, r.revision),
		"A copy of that revision becomes the next, live revision, and scores every matching live session from now on.",
		fmt.Sprintf("rolling %s back changes how LiveKit scores live sessions", evalID)); err != nil {
		return err
	}
	got, err := client.RollbackEval(ctx, projectID, evalID, r.revision, r.message)
	if err != nil {
		return evalWriteError(err, projectID, evalID)
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), got)
	}
	out.Statusf("Rolled eval %s back: revision %d, a copy of revision %d, is live",
		util.Accented(evalID), revisionNumber(got), r.revision)
	return nil
}

// deleteEval deletes an eval, and says how to bring it back.
func deleteEval(ctx context.Context, client *public.Client, projectID, evalID string, _ struct{}, asJSON bool) error {
	e, err := client.DeleteEval(ctx, projectID, evalID)
	if err != nil {
		return evalWriteError(err, projectID, evalID)
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), e)
	}
	out.Statusf("Deleted eval %s (%s); its past results stay. %s brings it back",
		util.Accented(evalID), util.Deref(e.Name), util.Accented("lk agent eval undelete "+evalID))
	return nil
}

// undeleteEval brings a deleted eval back, once confirmed.
func undeleteEval(ctx context.Context, client *public.Client, projectID, evalID string, yes bool, asJSON bool) error {
	if err := confirmAction(ctx, yes, fmt.Sprintf("Undelete eval %s?", evalID),
		"If it has a live revision, it scores every matching live session again from now on.",
		fmt.Sprintf("undeleting %s makes LiveKit score live sessions with it again", evalID)); err != nil {
		return err
	}
	e, err := client.UndeleteEval(ctx, projectID, evalID)
	if err != nil {
		return evalWriteError(err, projectID, evalID)
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), e)
	}
	out.Statusf("Undeleted eval %s (%s)", util.Accented(evalID), util.Deref(e.Name))
	return nil
}

// setEvalDefaults replaces a project's judge defaults.
func setEvalDefaults(ctx context.Context, client *public.Client, projectID string, definition json.RawMessage, asJSON bool) error {
	got, err := client.UpdateEvalDefaults(ctx, projectID, definition)
	if err != nil {
		if public.IsPermissionDenied(err) {
			return fmt.Errorf("%w — changing a project's judge defaults requires the WRITE role", err)
		}
		return cloudAPIError(err)
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), got)
	}
	out.Status("Replaced the project's judge defaults; each eval uses them from its next publish")
	return nil
}

// labelCreate is what `label create` sends, and whether --yes skips the
// question.
type labelCreate struct {
	public.SessionLabelCreate
	yes bool
}

// labelCreateOptions reads the label create flags. A bad kind or rating, or
// a rating on an intent, fails here, before the project lookup.
func labelCreateOptions(cmd *cli.Command) (labelCreate, error) {
	l := public.SessionLabelCreate{
		Kind:        cmd.String("kind"),
		Name:        strings.TrimSpace(cmd.String("name")),
		Description: cmd.String("description"),
		Agents:      cmd.StringSlice("agent"),
		Rating:      cmd.String("rating"),
	}
	if err := l.Validate(); err != nil {
		return labelCreate{}, err
	}
	return labelCreate{SessionLabelCreate: l, yes: cmd.Bool("yes")}, nil
}

// createSessionLabel creates a session label, once confirmed.
func createSessionLabel(ctx context.Context, client *public.Client, projectID string, l labelCreate, asJSON bool) error {
	kind := strings.ToLower(strings.TrimSpace(l.Kind))
	if err := confirmAction(ctx, l.yes, fmt.Sprintf("Create the %s label %q?", kind, l.Name),
		"From now on an LLM labels each session that ends, using the label's description.",
		fmt.Sprintf("creating the %s label %q makes LiveKit label sessions with an LLM", kind, l.Name)); err != nil {
		return err
	}
	label, err := client.CreateSessionLabel(ctx, projectID, l.SessionLabelCreate)
	if public.IsNotFound(err) {
		// No label exists yet, so NotFound is about the project.
		return projectReadError(err, "session labels", projectReadAccess)
	}
	if err != nil {
		return labelWriteError(err, projectID, "")
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), label)
	}
	out.Statusf("Created the %s label %s (%s); it applies to the sessions that end from now on",
		kind, util.Accented(util.Deref(label.LabelId)), l.Name)
	return nil
}

// labelUpdateOptions reads the label update flags, each only when given.
func labelUpdateOptions(cmd *cli.Command) (public.SessionLabelUpdate, error) {
	var u public.SessionLabelUpdate
	if cmd.IsSet("name") {
		name := strings.TrimSpace(cmd.String("name"))
		u.Name = &name
	}
	if cmd.IsSet("description") {
		description := cmd.String("description")
		u.Description = &description
	}
	if cmd.IsSet("agent") && cmd.Bool("all-agents") {
		return u, errors.New("--agent can't be used with --all-agents")
	}
	if cmd.IsSet("agent") {
		agents := cmd.StringSlice("agent")
		u.Agents = &agents
	}
	if cmd.Bool("all-agents") {
		u.Agents = &[]string{}
	}
	if cmd.IsSet("rating") {
		rating := cmd.String("rating")
		u.Rating = &rating
	}
	return u, u.Validate()
}

// updateSessionLabel changes a session label.
func updateSessionLabel(ctx context.Context, client *public.Client, projectID, labelID string, u public.SessionLabelUpdate, asJSON bool) error {
	label, err := client.UpdateSessionLabel(ctx, projectID, labelID, u)
	if err != nil {
		return labelWriteError(err, projectID, labelID)
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), label)
	}
	out.Statusf("Updated label %s (%s); the change applies to the sessions that end from now on",
		util.Accented(labelID), util.Deref(label.Name))
	return nil
}

// deleteSessionLabel deletes a session label, and names the evals that still
// run only on sessions with it.
func deleteSessionLabel(ctx context.Context, client *public.Client, projectID, labelID string, _ struct{}, asJSON bool) error {
	resp, err := client.DeleteSessionLabel(ctx, projectID, labelID)
	if err != nil {
		return labelWriteError(err, projectID, labelID)
	}
	if asJSON {
		if err := util.PrintJSONTo(out.ResultWriter(), resp); err != nil {
			return err
		}
	} else {
		out.Statusf("Deleted label %s; %s brings it back", util.Accented(labelID),
			util.Accented("lk agent eval label undelete "+labelID))
	}
	if evals := util.Deref(resp.ReferencingEvals); len(evals) > 0 {
		names := make([]string, 0, len(evals))
		for _, e := range evals {
			names = append(names, fmt.Sprintf("%s (%s)", util.Deref(e.Name), util.Deref(e.EvalId)))
		}
		out.Warnf("These evals still run only on sessions with the label, so fix them: %s", strings.Join(names, ", "))
	}
	return nil
}

// undeleteSessionLabel brings a deleted session label back, once confirmed.
func undeleteSessionLabel(ctx context.Context, client *public.Client, projectID, labelID string, yes bool, asJSON bool) error {
	if err := confirmAction(ctx, yes, fmt.Sprintf("Undelete label %s?", labelID),
		"If it is the only label of its kind, an LLM labels each session that ends from now on again.",
		fmt.Sprintf("undeleting %s can turn LLM labeling back on", labelID)); err != nil {
		return err
	}
	label, err := client.UndeleteSessionLabel(ctx, projectID, labelID)
	if err != nil {
		return labelWriteError(err, projectID, labelID)
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), label)
	}
	out.Statusf("Undeleted label %s (%s)", util.Accented(labelID), util.Deref(label.Name))
	return nil
}

// labelSettingsChange is what `label settings set` changes: each field is
// nil when its flag wasn't given, so the setting keeps its value.
type labelSettingsChange struct {
	confidenceThreshold *float64
	minDuration         *string
	minUserTurns        *int
	skipTags            *[]string
}

// labelSettingsOptions reads the label settings flags, each only when given.
func labelSettingsOptions(cmd *cli.Command) (labelSettingsChange, error) {
	var c labelSettingsChange
	if cmd.IsSet("confidence-threshold") {
		v := cmd.Float("confidence-threshold")
		if v <= 0 || v > 1 {
			return c, errors.New("--confidence-threshold must be above 0 and at most 1")
		}
		c.confidenceThreshold = &v
	}
	if cmd.IsSet("min-duration") {
		v := strings.TrimSpace(cmd.String("min-duration"))
		if strings.EqualFold(v, "none") {
			v = ""
		}
		c.minDuration = &v
	}
	if cmd.IsSet("min-user-turns") {
		v := cmd.Int("min-user-turns")
		if v < 0 {
			return c, errors.New("--min-user-turns must not be negative")
		}
		c.minUserTurns = &v
	}
	if cmd.IsSet("skip-tag") && cmd.Bool("no-skip-tags") {
		return c, errors.New("--skip-tag can't be used with --no-skip-tags")
	}
	if cmd.IsSet("skip-tag") {
		tags := cmd.StringSlice("skip-tag")
		c.skipTags = &tags
	}
	if cmd.Bool("no-skip-tags") {
		c.skipTags = &[]string{}
	}
	if c == (labelSettingsChange{}) {
		return c, errors.New("nothing to change: pass a setting, such as --confidence-threshold")
	}
	return c, nil
}

// setSessionLabelSettings reads a project's label settings, applies the
// change, and saves them all: the API resets a setting left out.
func setSessionLabelSettings(ctx context.Context, client *public.Client, projectID string, c labelSettingsChange, asJSON bool) error {
	current, err := client.GetSessionLabelSettings(ctx, projectID)
	if err != nil {
		return readAPIError(err, "a project's session label settings", projectReadAccess)
	}
	s := *current
	if c.confidenceThreshold != nil {
		s.ConfidenceThreshold = c.confidenceThreshold
	}
	if c.minDuration != nil {
		s.MinDuration = c.minDuration
		if *c.minDuration == "" {
			s.MinDuration = nil
		}
	}
	if c.minUserTurns != nil {
		s.MinUserTurns = c.minUserTurns
	}
	if c.skipTags != nil {
		s.TagsNone = c.skipTags
	}
	updated, err := client.UpdateSessionLabelSettings(ctx, projectID, s)
	if err != nil {
		if public.IsPermissionDenied(err) {
			return fmt.Errorf("%w — changing a project's session label settings requires the WRITE role", err)
		}
		return cloudAPIError(err)
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), updated)
	}
	if err := render.SessionLabelSettings(out, false, *updated); err != nil {
		return err
	}
	out.Status("Saved the session label settings; they apply to the sessions that end from now on")
	return nil
}
