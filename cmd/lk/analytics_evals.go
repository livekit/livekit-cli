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
	"fmt"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v2/pkg/public"
	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v2/pkg/public/render"
	"github.com/livekit/livekit-cli/v2/pkg/util"
)

// The commands in this file read the results of a project's evals: the
// counts that the evals page of the dashboard shows, the sessions behind
// them, and one session's results. An eval is a set of criteria that LiveKit
// checks on each finished live session; a session label is the intent or the
// outcome that an LLM assigns to each finished session. `failure-patterns`
// groups the reasons that evals failed by meaning. `lk agent eval`
// (agent_eval.go) reads the evals and labels themselves.

// evalResultsRangeHelp says how the eval reads select sessions by time.
const evalResultsRangeHelp = "The range selects sessions by their end time, and the server rounds it out to whole " +
	"5-minute periods. It reads the 7 days before --end (default now), unless --since or --start sets the start. " +
	"Simulated sessions are left out."

// evalLabelFilterHelp describes --intent-id and --outcome-id.
const evalLabelFilterHelp = "--intent-id and --outcome-id take a label ID (LBL_...) that `lk agent eval label list` prints, " +
	"other for the sessions that no label matched, or unlabeled for the sessions that LiveKit didn't label."

// analyticsEvalsCommand reads a project's eval results.
var analyticsEvalsCommand = &cli.Command{
	Name:     "evals",
	Hidden:   true,
	Metadata: userAuthUnlisted,
	Usage:    "Print the results of a project's evals: how many sessions each passed and failed (requires --user-auth)",
	UsageText: "lk analytics evals [--since DURATION | --start TIME [--end TIME]] [--eval-id EVAL_ID ...] " +
		"[--agent-name NAME ...] [--intent-id ID ...] [--outcome-id ID ...]",
	Description: "Prints the counts that the evals page of the dashboard shows, each a number of sessions: the totals, " +
		"then one row for each eval, each version of an eval (a hash of the fields that change its scores), each agent, " +
		"and each error code. With one --eval-id it also prints the eval's criteria, the most failed first. " +
		"The pass rate is pass / (pass + fail). --json prints the API's response.\n\n" +
		evalResultsRangeHelp + " The range can be at most 60 days, the time LiveKit keeps eval results.\n\n" +
		evalLabelFilterHelp + "\n\n" +
		"`lk analytics eval-sessions` lists the sessions behind the counts.",
	Action: projectRead(evalFilterOptions, fetchEvalResults),
	Flags:  append([]cli.Flag{jsonFlag}, evalFilterFlags()...),
}

// analyticsLabelsCommand reads a project's session label results.
var analyticsLabelsCommand = &cli.Command{
	Name:     "labels",
	Hidden:   true,
	Metadata: userAuthUnlisted,
	Usage:    "Print how many of a project's sessions have each intent and outcome, and how their evals did (requires --user-auth)",
	UsageText: "lk analytics labels [--since DURATION | --start TIME [--end TIME]] [--eval-id EVAL_ID ...] " +
		"[--agent-name NAME ...] [--intent-id ID ...] [--outcome-id ID ...]",
	Description: "Prints one table of the intents and one of the outcomes, with the number and share of sessions " +
		"that have each; one of each pair of intent and outcome; and, for each label, the share of its sessions in " +
		"which an eval failed. --eval-id narrows only that last table. --json prints the API's response, with the results " +
		"of each eval for each label.\n\n" +
		evalResultsRangeHelp + " The range can be at most 60 days.\n\n" +
		evalLabelFilterHelp,
	Action: projectRead(evalFilterOptions, fetchSessionLabelResults),
	Flags:  append([]cli.Flag{jsonFlag}, evalFilterFlags()...),
}

// evalFilterFlags returns fresh instances of the flags that select the
// sessions of `analytics evals` and `analytics labels` (the --json flag is
// shared).
func evalFilterFlags() []cli.Flag {
	return append(append(timeRangeFlags("7d"),
		&cli.StringSliceFlag{
			Name:  "eval-id",
			Usage: "Print only the results of the eval `EVAL_ID`; repeatable, matches any (default every eval)",
		},
	), sessionFilterFlags()...)
}

// sessionFilterFlags returns fresh instances of the agent, intent and outcome
// filters that the eval results and eval sessions reads share.
func sessionFilterFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringSliceFlag{
			Name:  "agent-name",
			Usage: "Print only the sessions of the agent `NAME`; repeatable, matches any (default every agent)",
		},
		&cli.StringSliceFlag{
			Name:  "intent-id",
			Usage: "Print only the sessions with the intent `ID`, other or unlabeled; repeatable, matches any",
		},
		&cli.StringSliceFlag{
			Name:  "outcome-id",
			Usage: "Print only the sessions with the outcome `ID`, other or unlabeled; repeatable, matches any",
		},
	}
}

// evalFilterRead is what `analytics evals` or `analytics labels` reads, and
// whether it reads the default range, so an empty read can say how to read
// further back.
type evalFilterRead struct {
	public.EvalFilters
	defaultRange bool
}

// evalFilterOptions reads the eval filter flags. A bad range or a blank entry
// fails here, before the project lookup.
func evalFilterOptions(cmd *cli.Command) (evalFilterRead, error) {
	timeRange, err := timeRangeOptions(cmd)
	if err != nil {
		return evalFilterRead{}, err
	}
	f := public.EvalFilters{
		Range:      timeRange,
		AgentNames: cmd.StringSlice("agent-name"),
		EvalIDs:    cmd.StringSlice("eval-id"),
		IntentIDs:  cmd.StringSlice("intent-id"),
		OutcomeIDs: cmd.StringSlice("outcome-id"),
	}
	if err := f.Validate(); err != nil {
		return evalFilterRead{}, err
	}
	return evalFilterRead{EvalFilters: f, defaultRange: usesDefaultWindow(cmd)}, nil
}

// filtered reports whether the read selects only some sessions or evals.
func (r evalFilterRead) filtered() bool {
	return len(r.AgentNames) > 0 || len(r.EvalIDs) > 0 || len(r.IntentIDs) > 0 || len(r.OutcomeIDs) > 0
}

// emptyEvalReadReason explains a read with no results; what names them, such
// as "eval results".
func emptyEvalReadReason(r evalFilterRead, what string) string {
	switch {
	case r.filtered():
		return fmt.Sprintf("No %s in the range match the filters", what)
	case r.defaultRange:
		return fmt.Sprintf("No %s in the last 7 days — re-run with %s or %s to read further back (at most 60 days); "+
			"%s lists the project's evals", what, util.Accented("--since DURATION"), util.Accented("--start TIME"),
			util.Accented("lk agent eval list"))
	default:
		return fmt.Sprintf("No %s in the range", what)
	}
}

// fetchEvalResults reads a project's eval results and prints them, saying why
// when there are none.
func fetchEvalResults(ctx context.Context, client *public.Client, projectID string, r evalFilterRead, asJSON bool) error {
	resp, err := client.GetEvalResults(ctx, projectID, r.EvalFilters)
	if err != nil {
		return projectReadError(err, "eval results", projectReadAccess)
	}
	var empty string
	if countIsZero(util.Deref(resp.Summary).Sessions) && len(util.Deref(resp.Evals)) == 0 {
		empty = emptyEvalReadReason(r, "eval results")
	}
	return render.EvalResults(out, asJSON, *resp, empty)
}

// fetchSessionLabelResults reads a project's session label results and prints
// them, saying why when there are none.
func fetchSessionLabelResults(ctx context.Context, client *public.Client, projectID string, r evalFilterRead, asJSON bool) error {
	resp, err := client.GetSessionLabelResults(ctx, projectID, r.EvalFilters)
	if err != nil {
		return projectReadError(err, "session label results", projectReadAccess)
	}
	var empty string
	if len(util.Deref(resp.Intents)) == 0 && len(util.Deref(resp.Outcomes)) == 0 && len(util.Deref(resp.Totals)) == 0 {
		empty = emptyEvalReadReason(r, "labeled sessions")
	}
	return render.SessionLabelResults(out, asJSON, *resp, empty)
}

// countIsZero reports whether a 64-bit count, which the API sends as a
// decimal string and leaves out when it is 0, is 0.
func countIsZero(v *string) bool {
	s := util.Deref(v)
	return s == "" || s == "0"
}

// analyticsEvalSessionsCommand lists the sessions behind a project's eval
// results.
var analyticsEvalSessionsCommand = &cli.Command{
	Name:     "eval-sessions",
	Hidden:   true,
	Metadata: userAuthUnlisted,
	Usage:    "List the sessions that a project's evals scored, with their verdicts (requires --user-auth)",
	UsageText: "lk analytics eval-sessions [--since DURATION | --start TIME [--end TIME]] [--eval-id EVAL_ID " +
		"[--criterion-id ID]] [--verdict VERDICT] [--agent-name NAME ...] [--intent-id ID ...] [--outcome-id ID ...] " +
		"[--sort-order asc|desc] [--limit N]",
	Description: "Prints the agent jobs that LiveKit scored or labeled, newest first, one row for each eval result " +
		"of each job: when its session ended, the session, the agent, its intent and outcome, and the eval's verdict and score. " +
		"With --eval-id or --verdict, Detail lists the criteria that failed. With --criterion-id, it lists the sessions " +
		"in which the eval failed that criterion, and Detail has the criterion's answer and each judge's. " +
		"--json prints the jobs as the API sends them.\n\n" +
		evalResultsRangeHelp + " The range can be at most 30 days.\n\n" +
		evalLabelFilterHelp + "\n\n" +
		"`lk analytics session evals SESSION_ID` prints one session's results in full. " +
		"Reading the sessions requires being a project admin, since a judge's answer can quote the session.",
	Action: projectRead(evalSessionOptions, fetchEvalSessions),
	Flags:  append([]cli.Flag{jsonFlag}, evalSessionFlags()...),
}

// evalSessionFlags returns fresh instances of the eval sessions' own flags
// (the --json flag is shared).
func evalSessionFlags() []cli.Flag {
	flags := append(timeRangeFlags("7d"),
		&cli.StringFlag{
			Name:  "eval-id",
			Usage: "Print only the sessions that the eval `EVAL_ID` scored",
		},
		&cli.StringFlag{
			Name:  "verdict",
			Usage: "Print only the results with `VERDICT`: pass, fail, undecided, not-applicable or error",
		},
		&cli.StringFlag{
			Name:  "criterion-id",
			Usage: "Print only the sessions in which the eval in --eval-id failed the criterion `ID`; can't be used with --verdict",
		},
	)
	flags = append(flags, sessionFilterFlags()...)
	flags = append(flags, &cli.StringFlag{
		Name:  "sort-order",
		Usage: "Order by session end time: `ORDER` asc or desc, default desc",
	})
	return append(flags, readFlags("sessions")...)
}

// evalSessionRead is what `analytics eval-sessions` reads, and whether it
// reads the default range, so an empty read can say how to read further back.
type evalSessionRead struct {
	public.EvalSessionOptions
	defaultRange bool
}

// evalSessionOptions reads the eval sessions flags. A bad range, limit,
// verdict or sort order, a blank entry, or a criterion without its eval
// fails here, before the project lookup.
func evalSessionOptions(cmd *cli.Command) (evalSessionRead, error) {
	page, err := pageOptions(cmd)
	if err != nil {
		return evalSessionRead{}, err
	}
	timeRange, err := timeRangeOptions(cmd)
	if err != nil {
		return evalSessionRead{}, err
	}
	// A flag given with a blank ID is a filter the caller meant to set, so it
	// fails instead of reading every session.
	for _, name := range []string{"eval-id", "criterion-id"} {
		if cmd.IsSet(name) && strings.TrimSpace(cmd.String(name)) == "" {
			return evalSessionRead{}, fmt.Errorf("--%s must not be empty", name)
		}
	}
	opts := public.EvalSessionOptions{
		PageOptions: page,
		Range:       timeRange,
		EvalID:      strings.TrimSpace(cmd.String("eval-id")),
		Verdict:     cmd.String("verdict"),
		CriterionID: strings.TrimSpace(cmd.String("criterion-id")),
		AgentNames:  cmd.StringSlice("agent-name"),
		IntentIDs:   cmd.StringSlice("intent-id"),
		OutcomeIDs:  cmd.StringSlice("outcome-id"),
		SortOrder:   cmd.String("sort-order"),
	}
	if err := opts.Validate(); err != nil {
		return evalSessionRead{}, err
	}
	return evalSessionRead{EvalSessionOptions: opts, defaultRange: usesDefaultWindow(cmd)}, nil
}

// fetchEvalSessions reads the sessions that a project's evals scored, every
// page up to opts.Limit jobs, and prints them, saying why when there are none.
func fetchEvalSessions(ctx context.Context, client *public.Client, projectID string, opts evalSessionRead, asJSON bool) error {
	sessions, next, err := readPages(opts.PageOptions, func(o public.PageOptions) ([]oapi.LivekitPublicapiObservabilityV1EvalSession, string, error) {
		read := opts.EvalSessionOptions
		read.PageOptions = o
		return client.ListEvalSessions(ctx, projectID, read)
	})
	if err != nil {
		return projectReadError(err, "eval sessions", projectAdminAccess)
	}
	var names render.EvalSessionNames
	if !asJSON && len(sessions) > 0 {
		names = evalSessionNames(ctx, client, projectID)
	}
	return render.EvalSessions(out, asJSON, sessions, names, next, emptyEvalSessionsReason(opts))
}

// evalSessionNames reads the names of a project's labels and evals, deleted
// ones included because an old session can carry one. The eval sessions
// response has only the IDs. A failed read leaves its map nil, and the table
// then shows those IDs.
func evalSessionNames(ctx context.Context, client *public.Client, projectID string) render.EvalSessionNames {
	var names render.EvalSessionNames
	if labels, err := client.ListSessionLabels(ctx, projectID, public.SessionLabelListOptions{ShowDeleted: true}); err != nil {
		out.Status("The label names couldn't be read; the table shows the label IDs")
	} else {
		names.Labels = make(map[string]string, len(labels))
		for _, l := range labels {
			names.Labels[util.Deref(l.LabelId)] = util.Deref(l.Name)
		}
	}
	if evals, err := client.ListEvals(ctx, projectID, public.EvalListOptions{ShowDeleted: true}); err != nil {
		out.Status("The eval names couldn't be read; the table shows the eval IDs")
	} else {
		names.Evals = make(map[string]string, len(evals))
		for _, e := range evals {
			names.Evals[util.Deref(e.EvalId)] = util.Deref(e.Name)
		}
	}
	return names
}

// emptyEvalSessionsReason explains a read with no sessions.
func emptyEvalSessionsReason(opts evalSessionRead) string {
	filtered := opts.EvalID != "" || opts.Verdict != "" || len(opts.AgentNames) > 0 ||
		len(opts.IntentIDs) > 0 || len(opts.OutcomeIDs) > 0
	switch {
	case opts.Cursor != "":
		return "No more sessions"
	case filtered:
		return "No scored sessions in the range match the filters"
	case opts.defaultRange:
		return fmt.Sprintf("No scored sessions in the last 7 days — re-run with %s or %s to read further back (at most 30 days)",
			util.Accented("--since DURATION"), util.Accented("--start TIME"))
	default:
		return "No scored sessions in the range"
	}
}

// analyticsFailurePatternsCommand reads a project's failure patterns.
var analyticsFailurePatternsCommand = &cli.Command{
	Name:     "failure-patterns",
	Hidden:   true,
	Metadata: userAuthUnlisted,
	Usage:    "List a project's eval failures, grouped into patterns by the meaning of their reasons (requires --user-auth)",
	UsageText: "lk analytics failure-patterns [--since DURATION | --start TIME [--end TIME]] [--eval-id EVAL_ID ...] " +
		"[--eval-version VERSION ...] [--agent-name NAME ...] [--intent-id ID ...] [--outcome-id ID ...] " +
		"[--query TEXT] [--cause agent|eval] [--include-unpatterned]",
	Description: "Prints the failure patterns that the evals page of the dashboard shows, one row for each pattern, " +
		"the most failures first: its category, its name, what it blames, its failures in the range with the change " +
		"from the period of the same length before, its newest failure, and whether it is stale (no new failure joined it " +
		"for a long time). A failure is a criterion that failed in a failed eval, or a question that the judges could not " +
		"decide, with the reason that LiveKit wrote from the transcript. LiveKit groups the failures into patterns by the " +
		"meaning of their reasons once a day, so a newer failure has no pattern until the next update. " +
		"--json prints the API's response, with each pattern's newest failures.\n\n" +
		"--query keeps the failures whose reasons are closest in meaning to a search in natural language. " +
		"--cause agent or eval prints only the patterns that blame the agent (or the user or a tool) or the eval; " +
		"the totals still count every failure. --include-unpatterned also says how many failures have no pattern, " +
		"and --json then lists them.\n\n" +
		"The range selects failures by the end time of their session. It reads the 7 days before --end (default now), " +
		"unless --since or --start sets the start. The range can be at most 60 days.\n\n" +
		evalLabelFilterHelp + "\n\n" +
		"Reading the failure patterns requires being a project admin, since a failure reason can quote the session.",
	Action: projectRead(failurePatternOptions, fetchFailurePatterns),
	Flags:  append([]cli.Flag{jsonFlag}, failurePatternFlags()...),
}

// failurePatternFlags returns fresh instances of the failure patterns' own
// flags (the --json flag is shared).
func failurePatternFlags() []cli.Flag {
	flags := append(timeRangeFlags("7d"),
		&cli.StringSliceFlag{
			Name:  "eval-id",
			Usage: "Count only the failures of the eval `EVAL_ID`; repeatable, matches any (default every eval)",
		},
		&cli.StringSliceFlag{
			Name:  "eval-version",
			Usage: "Count only the failures of the eval version `VERSION`, the full hash in evalVersion of `lk analytics evals --json`; repeatable, matches any",
		},
	)
	flags = append(flags, sessionFilterFlags()...)
	return append(flags,
		&cli.StringFlag{
			Name:  "query",
			Usage: "Count only the failures whose reasons are closest in meaning to `TEXT`, such as \"the agent did not confirm the date\"",
		},
		&cli.StringFlag{
			Name:  "cause",
			Usage: "Print only the patterns that blame `CAUSE`: agent or eval",
		},
		&cli.BoolFlag{
			Name:  "include-unpatterned",
			Usage: "Also say how many failures have no pattern yet; --json lists them",
		},
	)
}

// failurePatternRead is what `analytics failure-patterns` reads, the cause
// that the patterns it prints must blame (empty for every pattern), and
// whether it reads the default range, so an empty read can say how to read
// further back.
type failurePatternRead struct {
	public.FailurePatternOptions
	cause        oapi.LivekitPublicapiObservabilityV1FailureCause
	defaultRange bool
}

// failurePatternOptions reads the failure patterns flags. A bad range or
// cause, or a blank entry, fails here, before the project lookup.
func failurePatternOptions(cmd *cli.Command) (failurePatternRead, error) {
	timeRange, err := timeRangeOptions(cmd)
	if err != nil {
		return failurePatternRead{}, err
	}
	var cause oapi.LivekitPublicapiObservabilityV1FailureCause
	switch strings.ToLower(strings.TrimSpace(cmd.String("cause"))) {
	case "":
	case "agent":
		cause = oapi.FAILURECAUSEAGENT
	case "eval":
		cause = oapi.FAILURECAUSEEVAL
	default:
		return failurePatternRead{}, fmt.Errorf("invalid cause %q (expected agent or eval)", cmd.String("cause"))
	}
	opts := public.FailurePatternOptions{
		Range:              timeRange,
		EvalIDs:            cmd.StringSlice("eval-id"),
		EvalVersions:       cmd.StringSlice("eval-version"),
		AgentNames:         cmd.StringSlice("agent-name"),
		IntentIDs:          cmd.StringSlice("intent-id"),
		OutcomeIDs:         cmd.StringSlice("outcome-id"),
		Query:              strings.TrimSpace(cmd.String("query")),
		IncludeUnpatterned: cmd.Bool("include-unpatterned"),
	}
	if err := opts.Validate(); err != nil {
		return failurePatternRead{}, err
	}
	return failurePatternRead{FailurePatternOptions: opts, cause: cause, defaultRange: usesDefaultWindow(cmd)}, nil
}

// fetchFailurePatterns reads a project's failure patterns, keeps the patterns
// that blame the cause in r, and prints them, saying why when there are none.
func fetchFailurePatterns(ctx context.Context, client *public.Client, projectID string, r failurePatternRead, asJSON bool) error {
	resp, err := client.ListFailurePatterns(ctx, projectID, r.FailurePatternOptions)
	if err != nil {
		return projectReadError(err, "failure patterns", projectAdminAccess)
	}
	if r.cause != "" {
		resp.Items = patternsWithCause(util.Deref(resp.Items), r.cause)
	}
	var empty string
	if len(util.Deref(resp.Items)) == 0 {
		empty = emptyFailurePatternsReason(r, util.Deref(resp.Unpatterned).Count)
	}
	return render.FailurePatterns(out, asJSON, *resp, r.IncludeUnpatterned, empty)
}

// patternsWithCause keeps the patterns that blame cause, and the categories
// that still have a pattern. The API has no cause filter, so the CLI filters.
func patternsWithCause(categories []oapi.LivekitPublicapiObservabilityV1FailurePatternCategory, cause oapi.LivekitPublicapiObservabilityV1FailureCause) *[]oapi.LivekitPublicapiObservabilityV1FailurePatternCategory {
	var kept []oapi.LivekitPublicapiObservabilityV1FailurePatternCategory
	for _, category := range categories {
		var patterns []oapi.LivekitPublicapiObservabilityV1FailurePattern
		for _, c := range util.Deref(category.Patterns) {
			if util.Deref(c.Cause) == cause {
				patterns = append(patterns, c)
			}
		}
		if len(patterns) > 0 {
			category.Patterns = &patterns
			kept = append(kept, category)
		}
	}
	return &kept
}

// emptyFailurePatternsReason explains a read with no patterns. unpatterned is
// the API's count of failures in the range that have no pattern yet. A cause
// or a filter that leaves no patterns still gives that count when
// --include-unpatterned asks for it, because the table and its summary don't
// print.
func emptyFailurePatternsReason(r failurePatternRead, unpatterned *string) string {
	filtered := r.Query != "" || len(r.EvalIDs) > 0 || len(r.EvalVersions) > 0 || len(r.AgentNames) > 0 ||
		len(r.IntentIDs) > 0 || len(r.OutcomeIDs) > 0
	var unpatternedNote string
	if r.IncludeUnpatterned && !countIsZero(unpatterned) {
		unpatternedNote = fmt.Sprintf("; %s failures have no pattern yet", util.Deref(unpatterned))
	}
	switch {
	case r.cause != "":
		return fmt.Sprintf("No failure patterns in the range blame the %s%s", render.FailureCauseName(&r.cause), unpatternedNote)
	case filtered:
		return "No failure patterns in the range match the filters" + unpatternedNote
	case !countIsZero(unpatterned):
		return fmt.Sprintf("No failure patterns in the range yet: %s failures have no pattern. LiveKit updates the "+
			"patterns once a day; %s lists the failures", util.Deref(unpatterned), util.Accented("--include-unpatterned --json"))
	case r.defaultRange:
		return fmt.Sprintf("No failure patterns in the last 7 days — re-run with %s or %s to read further back (at most 60 days)",
			util.Accented("--since DURATION"), util.Accented("--start TIME"))
	default:
		return "No failure patterns in the range"
	}
}

// fetchSessionEvals reads a session's eval results and prints them, saying
// why when there are none.
func fetchSessionEvals(ctx context.Context, client *public.Client, projectID, sessionID string, _ struct{}, asJSON bool) error {
	resp, err := client.GetSessionEvals(ctx, projectID, sessionID)
	if err != nil {
		return sessionReadError(err, projectID, sessionID, "eval results", projectAdminAccess)
	}
	empty := fmt.Sprintf("LiveKit hasn't scored or labeled session %s: it scores a session after its agent uploads "+
		"the session recording, and the judges can take minutes after the session ends, so read again later. "+
		"%s lists the evals and the agents they run on", sessionID, util.Accented("lk agent eval list"))
	return render.SessionEvals(out, asJSON, *resp, empty)
}
