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

package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/livekit/livekit-cli/v2/pkg/public"
	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v2/pkg/util"
)

// This file prints evals and session labels (`lk agent eval`) and their
// results (`lk analytics evals`, `eval-sessions`, `labels`,
// `failure-clusters` and `session evals`). Any project writer can name an eval or a label, and an
// LLM writes a judge's answer and a failure reason, so all of that text is
// untrusted and prints through oneLine.

var (
	evalHeaders         = []string{"Eval ID", "Name", "Live Revision", "Draft", "Agents", "Judge", "Updated"}
	evalHistoryHeaders  = []string{"When", "Change", "Revision", "Changes Scores", "Source", "By", "Message"}
	sessionLabelHeaders = []string{"Label ID", "Kind", "Name", "Rating", "Agents", "Description"}
	evalCountHeaders    = []string{"Pass", "Fail", "Undecided", "N/A", "Errors", "Pass Rate"}
)

// descriptionWidth is how much of a description a table row shows; --json
// has all of it.
const descriptionWidth = 60

// evalRow is an eval's list row. A deleted eval says so beside its name.
func evalRow(e oapi.LivekitPublicapiEvalsV1Eval) []string {
	name := dashText(e.Name)
	if e.Active != nil && !*e.Active {
		name += " (deleted)"
	}
	revision := "-"
	if n := util.Deref(e.PublishedRevision); n > 0 {
		revision = strconv.Itoa(n)
	}
	return []string{
		util.DashString(e.EvalId), name, revision, yesOrDash(e.HasDraft), agentList(e.Agents),
		yesOrDash(e.UsesJudge), util.FormatTime(e.UpdatedAt),
	}
}

// yesOrDash renders a flag for a table cell.
func yesOrDash(b *bool) string {
	if util.Deref(b) {
		return "yes"
	}
	return "-"
}

// agentList renders the agents an eval or a label applies to: "all" when the
// list is empty.
func agentList(agents *[]string) string {
	names := util.Deref(agents)
	if len(names) == 0 {
		return "all"
	}
	return oneLine(strings.Join(names, ", "))
}

// Evals prints a project's evals, one row each; --json prints the list.
func Evals(p *util.Printer, asJSON bool, evals []oapi.LivekitPublicapiEvalsV1Eval, empty string) error {
	return util.RenderList(p, asJSON, evals, empty, evalHeaders, evalRow)
}

// Eval prints an eval and one version of its definition: a few lines about
// the eval and the version, then the definition as indented JSON. --json
// prints the API's response, the resolved definition of a revision included.
func Eval(p *util.Printer, asJSON bool, got public.EvalWithVersion) error {
	if asJSON {
		return util.PrintJSONTo(p.ResultWriter(), got)
	}
	e := got.Eval
	p.Resultf("Eval:        %s (%s)\n", dashText(e.Name), util.Dash(util.Deref(e.EvalId)))
	if d := oneLine(util.Deref(e.Description)); d != "" {
		p.Resultf("Description: %s\n", d)
	}
	if e.Active != nil && !*e.Active {
		p.Result("Status:      deleted")
	}
	var definition json.RawMessage
	switch {
	case got.Revision != nil:
		r := got.Revision
		version := "revision " + strconv.Itoa(util.Deref(r.Revision))
		if util.Deref(r.Revision) == util.Deref(e.PublishedRevision) {
			version += " (live)"
		}
		if from := util.Deref(r.RestoredFrom); from > 0 {
			version += fmt.Sprintf(", a rollback to revision %d", from)
		}
		p.Resultf("Version:     %s\n", version)
		p.Resultf("Published:   %s by %s%s\n", util.FormatTime(r.PublishedAt), util.Dash(util.Deref(r.PublishedBy)), sourceSuffix(r.Source))
		if m := oneLine(util.Deref(r.Message)); m != "" {
			p.Resultf("Message:     %s\n", m)
		}
		definition = r.Definition
	case got.Draft != nil:
		d := got.Draft
		base := "nothing published"
		if n := util.Deref(d.BaseRevision); n > 0 {
			base = "based on revision " + strconv.Itoa(n)
		}
		p.Resultf("Version:     draft, %s\n", base)
		p.Resultf("Saved:       %s by %s\n", util.FormatTime(d.UpdatedAt), util.Dash(util.Deref(d.UpdatedBy)))
		definition = d.Definition
	}
	if util.Deref(e.HasDraft) && got.Draft == nil {
		p.Result("Draft:       yes, unpublished (read it with --draft)")
	}
	p.Result("Definition:")
	p.Result(indentJSON(definition))
	return nil
}

// sourceSuffix names the tool that made a change, as " (via dashboard)", or
// nothing when the API didn't say.
func sourceSuffix(s *oapi.LivekitPublicapiEvalsV1EvalSource) string {
	name := evalSourceName(s)
	if name == "-" {
		return ""
	}
	return " (via " + name + ")"
}

// evalSourceName names the tool that changed an eval or a label: dashboard,
// mcp or api.
func evalSourceName(s *oapi.LivekitPublicapiEvalsV1EvalSource) string {
	if s == nil || *s == oapi.EVALSOURCEUNSPECIFIED {
		return "-"
	}
	return strings.ToLower(strings.TrimPrefix(string(*s), "EVAL_SOURCE_"))
}

// indentJSON renders a JSON document indented by two spaces, or "{}" when
// there is none. JSON that doesn't parse prints as it came.
func indentJSON(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "{}"
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		return string(raw)
	}
	return buf.String()
}

// EvalHistory prints a page of an eval's history, one row per change, and a
// hint when there is more; --json prints the page. empty says why there is
// nothing, on stderr in both modes.
func EvalHistory(p *util.Printer, asJSON bool, entries []oapi.LivekitPublicapiEvalsV1EvalHistoryEntry, nextCursor, empty string) error {
	if asJSON {
		if err := util.PrintJSONTo(p.ResultWriter(), util.NewPage(entries, nextCursor)); err != nil {
			return err
		}
	} else if len(entries) > 0 {
		t := util.CreateTable().Headers(evalHistoryHeaders...)
		for _, e := range entries {
			revision := "-"
			if n := util.Deref(e.Revision); n > 0 {
				revision = strconv.Itoa(n)
			}
			change := historyKindName(e.Kind)
			if from := util.Deref(e.RestoredFrom); from > 0 {
				change += fmt.Sprintf(" to %d", from)
			}
			t.Row(util.FormatTime(e.OccurredAt), change, revision, yesOrDash(e.ChangesScores), evalSourceName(e.Source),
				util.DashString(e.ActorId), dashText(e.Message))
		}
		p.Result(t)
	}
	if len(entries) == 0 && nextCursor == "" && empty != "" {
		p.Status(empty)
	}
	if !asJSON {
		moreAvailable(p, "history", nextCursor)
	}
	return nil
}

// historyKindName names a kind of history entry as --kind takes it.
func historyKindName(k *oapi.LivekitPublicapiEvalsV1EvalHistoryKind) string {
	if k == nil || *k == oapi.EVALHISTORYKINDUNSPECIFIED {
		return "-"
	}
	return strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(string(*k), "EVAL_HISTORY_KIND_")), "_", "-")
}

// EvalDiff prints the fields that changed between two versions of a
// definition, one line each: "+ path: new" for a field added, "- path: old"
// for one removed, and "~ path: old -> new" for one changed. --json prints the
// changes. empty says why there are none, on stderr in both modes.
func EvalDiff(p *util.Printer, asJSON bool, changes []oapi.LivekitPublicapiEvalsV1EvalFieldChange, empty string) error {
	if asJSON {
		if changes == nil {
			changes = []oapi.LivekitPublicapiEvalsV1EvalFieldChange{}
		}
		if err := util.PrintJSONTo(p.ResultWriter(), map[string]any{"changes": changes}); err != nil {
			return err
		}
	}
	if len(changes) == 0 {
		p.Status(empty)
		return nil
	}
	if asJSON {
		return nil
	}
	for _, c := range changes {
		path := oneLine(util.Deref(c.Path))
		switch util.Deref(c.Kind) {
		case oapi.EVALFIELDCHANGEKINDADDED:
			p.Resultf("+ %s: %s\n", path, jsonValue(c.NewValue))
		case oapi.EVALFIELDCHANGEKINDREMOVED:
			p.Resultf("- %s: %s\n", path, jsonValue(c.OldValue))
		default:
			p.Resultf("~ %s: %s -> %s\n", path, jsonValue(c.OldValue), jsonValue(c.NewValue))
		}
	}
	return nil
}

// jsonValue renders a definition's value on one line, as compact JSON.
func jsonValue(v *oapi.GoogleProtobufValue) string {
	if v == nil {
		return "null"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "?"
	}
	return StripControls(string(b))
}

// EvalDefaults prints a project's judge defaults: who last changed them, the
// judge models a definition can name, and the defaults as indented JSON.
// --json prints the API's response.
func EvalDefaults(p *util.Printer, asJSON bool, d public.EvalDefaults) error {
	if asJSON {
		return util.PrintJSONTo(p.ResultWriter(), d)
	}
	if d.Defaults.UpdatedAt == nil {
		p.Result("Updated:      never; every unset field takes LiveKit's default")
	} else {
		p.Resultf("Updated:      %s by %s%s\n", util.FormatTime(d.Defaults.UpdatedAt), util.Dash(util.Deref(d.Defaults.UpdatedBy)), sourceSuffix(d.Defaults.UpdatedSource))
	}
	p.Resultf("Judge models: %s\n", util.Dash(strings.Join(d.JudgeModels, ", ")))
	p.Result("Defaults:")
	p.Result(indentJSON(d.Defaults.Definition))
	return nil
}

// sessionLabelRow is a label's list row. A deleted label says so beside its
// name.
func sessionLabelRow(l oapi.LivekitPublicapiEvalsV1SessionLabel) []string {
	name := dashText(l.Name)
	if l.Active != nil && !*l.Active {
		name += " (deleted)"
	}
	return []string{
		util.DashString(l.LabelId), labelKindName(l.Kind), name, ratingName(l.Rating), agentList(l.Agents),
		clip(oneLine(util.Deref(l.Description)), descriptionWidth),
	}
}

// labelKindName names a label's kind: intent or outcome.
func labelKindName(k *oapi.LivekitPublicapiEvalsV1SessionLabelKind) string {
	if k == nil || *k == oapi.SESSIONLABELKINDUNSPECIFIED {
		return "-"
	}
	return strings.ToLower(strings.TrimPrefix(string(*k), "SESSION_LABEL_KIND_"))
}

// ratingName names an outcome's rating: good, neutral or bad. An intent has
// none.
func ratingName(r *oapi.LivekitPublicapiEvalsV1SessionLabelRating) string {
	if r == nil || *r == oapi.SESSIONLABELRATINGUNSPECIFIED {
		return "-"
	}
	return strings.ToLower(strings.TrimPrefix(string(*r), "SESSION_LABEL_RATING_"))
}

// SessionLabels prints a project's session labels, one row each; --json
// prints the list.
func SessionLabels(p *util.Printer, asJSON bool, labels []oapi.LivekitPublicapiEvalsV1SessionLabel, empty string) error {
	return util.RenderList(p, asJSON, labels, empty, sessionLabelHeaders, sessionLabelRow)
}

// SessionLabelSettings prints the settings that decide which sessions LiveKit
// labels; --json prints them as the API sent them.
func SessionLabelSettings(p *util.Printer, asJSON bool, s oapi.LivekitPublicapiEvalsV1SessionLabelSettings) error {
	if asJSON {
		return util.PrintJSONTo(p.ResultWriter(), s)
	}
	threshold := "-"
	if s.ConfidenceThreshold != nil {
		threshold = strconv.FormatFloat(*s.ConfidenceThreshold, 'f', -1, 64)
	}
	minTurns := "-"
	if s.MinUserTurns != nil {
		minTurns = strconv.Itoa(*s.MinUserTurns)
	}
	minDuration := "no limit"
	if d := util.Deref(s.MinDuration); d != "" {
		minDuration = d
	}
	skipTags := "none"
	if tags := util.Deref(s.TagsNone); len(tags) > 0 {
		skipTags = oneLine(strings.Join(tags, ", "))
	}
	p.Resultf("Confidence threshold: %s\n", threshold)
	p.Resultf("Minimum duration:     %s\n", minDuration)
	p.Resultf("Minimum user turns:   %s\n", minTurns)
	p.Resultf("Skip sessions tagged: %s\n", skipTags)
	if s.UpdatedAt == nil {
		p.Result("Updated:              never; these are the defaults")
	} else {
		p.Resultf("Updated:              %s by %s%s\n", util.FormatTime(s.UpdatedAt), util.Dash(util.Deref(s.UpdatedBy)), sourceSuffix(s.UpdatedSource))
	}
	return nil
}

// verdictCounts are the counts of one row of results, as the API sends them:
// 64-bit decimal strings.
type verdictCounts struct {
	pass, fail, undecided, notApplicable, errors *string
}

// cells renders the counts and the pass rate: the share of decided results
// that passed, pass / (pass + fail).
func (c verdictCounts) cells() []string {
	return []string{
		formatCount(c.pass), formatCount(c.fail), formatCount(c.undecided), formatCount(c.notApplicable),
		formatCount(c.errors), passRate(countOf(c.pass), countOf(c.fail)),
	}
}

// passRate renders pass / (pass + fail) as a percentage, or a dash when
// nothing was decided.
func passRate(pass, fail int64) string {
	if pass+fail == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", float64(pass)*100/float64(pass+fail))
}

// EvalResults prints a project's eval results: a table of the totals, one of
// the evals, one of their versions, one of the criteria (only when the read
// named one eval), one of the agents, and one of the error codes. --json
// prints the API's response. empty says why there are no results, on stderr
// in both modes, and then no tables print.
func EvalResults(p *util.Printer, asJSON bool, resp oapi.LivekitPublicapiAnalyticsV1EvalResultsGetResponse, empty string) error {
	if asJSON {
		if err := util.PrintJSONTo(p.ResultWriter(), resp); err != nil {
			return err
		}
	}
	if empty != "" {
		p.Status(empty)
		return nil
	}
	if asJSON {
		return nil
	}

	s := util.Deref(resp.Summary)
	totals := util.CreateTable().Headers(append([]string{"Sessions", "Judged", "Failed"}, evalCountHeaders...)...)
	totals.Row(append([]string{formatCount(s.Sessions), formatCount(s.JudgedSessions), formatCount(s.FailedSessions)},
		verdictCounts{s.Pass, s.Fail, s.Undecided, s.NotApplicable, s.Errors}.cells()...)...)
	p.Result(totals)
	if prev := resp.PreviousSummary; prev != nil {
		p.Statusf("The period before: %s sessions, pass rate %s",
			formatCount(prev.Sessions), passRate(countOf(prev.Pass), countOf(prev.Fail)))
	}

	names := map[string]string{}
	if evals := util.Deref(resp.Evals); len(evals) > 0 {
		t := util.CreateTable().Headers(append([]string{"Eval ID", "Name"}, evalCountHeaders...)...)
		for _, e := range evals {
			name := dashText(e.Name)
			if util.Deref(e.Deleted) {
				name += " (deleted)"
			}
			names[util.Deref(e.EvalId)] = name
			t.Row(append([]string{util.DashString(e.EvalId), name},
				verdictCounts{e.Pass, e.Fail, e.Undecided, e.NotApplicable, e.Errors}.cells()...)...)
		}
		p.Result(t)
	}
	if util.Deref(resp.EvalNamesUnavailable) {
		p.Status("The eval names couldn't be read; the counts are complete")
	}

	if versions := util.Deref(resp.Versions); len(versions) > 0 {
		t := util.CreateTable().Headers(append([]string{"Eval", "Version", "First Session", "Last Session"}, evalCountHeaders...)...)
		for _, v := range versions {
			t.Row(append([]string{evalNameOrID(names, v.EvalId), shortVersion(v.EvalVersion), util.FormatTime(v.FirstEndedAt), util.FormatTime(v.LastEndedAt)},
				verdictCounts{v.Pass, v.Fail, v.Undecided, v.NotApplicable, v.Errors}.cells()...)...)
		}
		p.Result(t)
	}

	if criteria := util.Deref(resp.Criteria); len(criteria) > 0 {
		t := util.CreateTable().Headers(append([]string{"Criterion", "Failed In Failed Eval"}, evalCountHeaders...)...)
		for _, c := range criteria {
			t.Row(append([]string{dashText(c.CriterionId), formatCount(c.FailInFailedEval)},
				verdictCounts{c.Pass, c.Fail, c.Undecided, c.NotApplicable, c.Errors}.cells()...)...)
		}
		p.Result(t)
		if total := countOf(resp.CriteriaTotal); total > int64(len(criteria)) {
			p.Statusf("%d of %d criteria shown, the most failed first; --json has the same %d", len(criteria), total, len(criteria))
		}
	}

	if agents := util.Deref(resp.Agents); len(agents) > 0 {
		t := util.CreateTable().Headers(append([]string{"Agent", "Sessions"}, evalCountHeaders...)...)
		for _, a := range agents {
			t.Row(append([]string{dashText(a.AgentName), formatCount(a.Sessions)},
				verdictCounts{a.Pass, a.Fail, a.Undecided, a.NotApplicable, a.Errors}.cells()...)...)
		}
		p.Result(t)
	}

	if errs := util.Deref(resp.Errors); len(errs) > 0 {
		t := util.CreateTable().Headers("Eval", "Error", "Sessions")
		for _, e := range errs {
			t.Row(evalNameOrID(names, e.EvalId), dashText(e.ErrorCode), formatCount(e.Sessions))
		}
		p.Result(t)
	}
	return nil
}

// evalNameOrID names an eval by the name the results gave it, or by its ID.
func evalNameOrID(names map[string]string, id *string) string {
	if name, ok := names[util.Deref(id)]; ok && name != "-" {
		return name
	}
	return util.DashString(id)
}

// shortVersion shortens an eval version hash to its first 12 characters, as
// a git commit prints; --json has all of it.
func shortVersion(v *string) string {
	s := util.Deref(v)
	if len(s) > 12 {
		return s[:12]
	}
	return util.Dash(s)
}

// labelDisplay names a label for a table: its name and ID, "(other)" for
// sessions that no label matched, and "(unlabeled)" for sessions LiveKit
// didn't label.
func labelDisplay(id, name string) string {
	switch id {
	case "":
		return "(unlabeled)"
	case public.LabelOther:
		return "(other)"
	}
	if name == "" {
		return id
	}
	return oneLine(name) + " (" + id + ")"
}

// EvalSessionNames maps the IDs in an eval sessions table to names, because
// the eval sessions response carries only the IDs. A nil map leaves the IDs.
type EvalSessionNames struct {
	// Labels maps intent and outcome IDs (LBL_...) to their names.
	Labels map[string]string
	// Evals maps eval IDs (EVAL_...) to their names.
	Evals map[string]string
}

// evalNameWidth caps an eval's name in a table cell, since eval names can be
// long sentences.
const evalNameWidth = 30

// evalName renders an eval in a table cell by its name, cut to evalNameWidth.
// It falls back to the ID when names has no name for it.
func evalName(id string, names map[string]string) string {
	if name := oneLine(names[id]); name != "" {
		return clip(name, evalNameWidth)
	}
	return util.Dash(id)
}

// labelName renders a label in a table cell by its name alone, to keep the
// table narrow. It falls back to the ID when names has no name for it.
func labelName(id string, names map[string]string) string {
	if name := oneLine(names[id]); name != "" {
		return name
	}
	return labelDisplay(id, "")
}

// SessionLabelResults prints a project's session label results: a table of
// the intents, one of the outcomes, one of the intent and outcome pairs, and
// one of the share of each label's sessions in which an eval failed. --json
// prints the API's response, with the results of each eval for each label.
// empty says why there are none, on stderr in both modes, and then no tables
// print.
func SessionLabelResults(p *util.Printer, asJSON bool, resp oapi.LivekitPublicapiAnalyticsV1SessionLabelResultsGetResponse, empty string) error {
	if asJSON {
		if err := util.PrintJSONTo(p.ResultWriter(), resp); err != nil {
			return err
		}
	}
	if empty != "" {
		p.Status(empty)
		return nil
	}
	if asJSON {
		return nil
	}

	names := map[string]string{}
	for _, kind := range []struct {
		title  string
		counts []oapi.LivekitPublicapiAnalyticsV1SessionLabelCount
	}{
		{"Intent", util.Deref(resp.Intents)},
		{"Outcome", util.Deref(resp.Outcomes)},
	} {
		if len(kind.counts) == 0 {
			continue
		}
		t := util.CreateTable().Headers(kind.title, "Rating", "Sessions", "Share")
		for _, c := range kind.counts {
			id := util.Deref(c.LabelId)
			name := util.Deref(c.Name)
			if util.Deref(c.Deleted) && name != "" {
				name += " (deleted)"
			}
			names[id] = name
			t.Row(labelDisplay(id, name), ratingName(c.Rating), formatCount(c.Sessions), formatPercent(util.Deref(c.Share)))
		}
		p.Result(t)
	}
	if util.Deref(resp.LabelNamesUnavailable) {
		p.Status("The label names couldn't be read; the counts are complete")
	}

	if flows := util.Deref(resp.Flows); len(flows) > 0 {
		t := util.CreateTable().Headers("Intent", "Outcome", "Sessions")
		for _, f := range flows {
			intent, outcome := util.Deref(f.IntentId), util.Deref(f.OutcomeId)
			t.Row(labelDisplay(intent, names[intent]), labelDisplay(outcome, names[outcome]), formatCount(f.Sessions))
		}
		p.Result(t)
	}

	if totals := util.Deref(resp.Totals); len(totals) > 0 {
		t := util.CreateTable().Headers("Label", "Kind", "Sessions With Evals", "Decided", "Failed", "Failed Share")
		for _, l := range totals {
			id := util.Deref(l.LabelId)
			failed, decided := countOf(l.FailedSessions), countOf(l.DecidedSessions)
			share := "-"
			if decided > 0 {
				share = fmt.Sprintf("%.1f%%", float64(failed)*100/float64(decided))
			}
			t.Row(labelDisplay(id, names[id]), labelKindName(l.Kind), formatCount(l.Sessions), formatCount(l.DecidedSessions),
				formatCount(l.FailedSessions), share)
		}
		p.Result(t)
	}
	return nil
}

// verdictName names a verdict as --verdict takes it.
func verdictName(v *oapi.LivekitPublicapiObservabilityV1EvalVerdict) string {
	if v == nil || *v == oapi.EVALVERDICTUNSPECIFIED {
		return "-"
	}
	return strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(string(*v), "EVAL_VERDICT_")), "_", "-")
}

// formatScore renders a score from 0 to 1 with two decimals, or a dash when
// there is none.
func formatScore(s *float64) string {
	if s == nil {
		return "-"
	}
	return strconv.FormatFloat(*s, 'f', 2, 64)
}

// EvalSessions prints the agent jobs that LiveKit scored or labeled, one row
// for each eval result of each job (one row for a job it only labeled), and a
// hint when there are more; --json prints the jobs as a page. The Detail
// column holds the failed criteria, or with a criterion filter the criterion's
// answer and its judges' answers. empty says why there are none, on stderr in
// both modes. names holds the label and eval names the table shows in place
// of their IDs.
func EvalSessions(p *util.Printer, asJSON bool, sessions []oapi.LivekitPublicapiObservabilityV1EvalSession, names EvalSessionNames, nextCursor, empty string) error {
	if asJSON {
		if err := util.PrintJSONTo(p.ResultWriter(), util.NewPage(sessions, nextCursor)); err != nil {
			return err
		}
	} else if len(sessions) > 0 {
		t := util.CreateTable().Headers("Ended", "Session", "Agent", "Intent", "Outcome", "Eval", "Verdict", "Score", "Detail")
		for _, s := range sessions {
			lead := []string{
				util.FormatTime(s.EndedAt), util.DashString(s.SessionId), dashText(s.AgentName),
				labelName(util.Deref(s.IntentId), names.Labels), labelName(util.Deref(s.OutcomeId), names.Labels),
			}
			evals := util.Deref(s.Evals)
			if len(evals) == 0 {
				t.Row(append(lead, "-", "-", "-", "-")...)
				continue
			}
			for _, e := range evals {
				t.Row(append(lead, evalName(util.Deref(e.EvalId), names.Evals), verdictName(e.Verdict), formatScore(e.Score), evalSessionDetail(e))...)
			}
		}
		p.Result(t)
	}
	if len(sessions) == 0 && nextCursor == "" && empty != "" {
		p.Status(empty)
	}
	if !asJSON {
		moreAvailable(p, "sessions", nextCursor)
	}
	return nil
}

// evalSessionDetail explains one eval result of a job: its error code, the
// criterion's answer and its judges' answers, or the criteria it failed.
func evalSessionDetail(e oapi.LivekitPublicapiObservabilityV1EvalSessionResult) string {
	var parts []string
	if code := util.Deref(e.ErrorCode); code != "" {
		parts = append(parts, "error: "+oneLine(code))
	}
	if answer := util.Deref(e.CriterionAnswer); answer != "" {
		parts = append(parts, "answer: "+oneLine(answer))
	}
	if judges := util.Deref(e.JudgeAnswers); len(judges) > 0 {
		parts = append(parts, "judges: "+oneLine(strings.Join(judges, ", ")))
	}
	if failed := util.Deref(e.FailedCriterionIds); len(failed) > 0 {
		parts = append(parts, "failed: "+oneLine(strings.Join(failed, ", ")))
	}
	if len(parts) == 0 {
		return "-"
	}
	return clip(strings.Join(parts, "; "), descriptionWidth)
}

// FailureClusters prints a project's failure clusters, one row for each
// cluster in each category, the most failures first, then on stderr the
// failures in the range and, when showUnclustered is set, how many have no
// cluster. --json prints the API's response. empty says why there are no
// clusters, on stderr in both modes, and then no table prints.
func FailureClusters(p *util.Printer, asJSON bool, resp oapi.LivekitPublicapiObservabilityV1FailureClustersListResponse, showUnclustered bool, empty string) error {
	if asJSON {
		if err := util.PrintJSONTo(p.ResultWriter(), resp); err != nil {
			return err
		}
	}
	if empty != "" {
		p.Status(empty)
		return nil
	}
	if asJSON {
		return nil
	}

	t := util.CreateTable().Headers("Category", "Cluster", "Cause", "Failures", "Last Failure", "Stale")
	for _, category := range util.Deref(resp.Items) {
		categoryName := clip(oneLine(util.Deref(category.Name)), evalNameWidth)
		for _, c := range util.Deref(category.Clusters) {
			t.Row(util.Dash(categoryName), clip(dashText(c.Name), descriptionWidth), FailureCauseName(c.Cause),
				failureCountChange(c.FailureCount, c.PreviousFailureCount), util.FormatTime(c.LastFailureAt), yesOrDash(c.Stale))
		}
	}
	p.Result(t)

	p.Statusf("%s failures in the range, %s in the period before",
		formatCount(resp.FailureCount), formatCount(resp.PreviousFailureCount))
	if showUnclustered {
		p.Statusf("%s failures have no cluster yet; LiveKit updates the clusters once a day, and --json lists them",
			formatCount(util.Deref(resp.Unclustered).Count))
	}
	if util.Deref(resp.SearchTruncated) {
		p.Status("The query matched more failures than one search reads; the clusters count only the closest matches")
	}
	return nil
}

// FailureCauseName names what a failure cluster blames as --cause takes it:
// agent or eval, or a dash when the cause is unspecified.
func FailureCauseName(c *oapi.LivekitPublicapiObservabilityV1FailureCause) string {
	if c == nil || *c == oapi.FAILURECAUSEUNSPECIFIED {
		return "-"
	}
	return strings.ToLower(strings.TrimPrefix(string(*c), "FAILURE_CAUSE_"))
}

// failureCountChange renders a cluster's failures with the change from the
// period before, such as "12 (+3)". The API leaves the previous count unset
// when LiveKit did not cluster that whole period, and then there is no change
// to show.
func failureCountChange(count, previous *string) string {
	if previous == nil {
		return formatCount(count)
	}
	return fmt.Sprintf("%s (%+d)", formatCount(count), countOf(count)-countOf(previous))
}

// SessionEvals prints a session's eval results: for each eval on each agent
// job, a line with its verdict and score, then a table of its criteria, and
// under the table why each failed criterion failed. Then a table of each
// job's intent and outcome. --json prints the API's response. empty says why
// there are none, on stderr in both modes.
func SessionEvals(p *util.Printer, asJSON bool, resp oapi.LivekitPublicapiObservabilityV1SessionEvalsGetResponse, empty string) error {
	if asJSON {
		if err := util.PrintJSONTo(p.ResultWriter(), resp); err != nil {
			return err
		}
	}
	evals, labels := util.Deref(resp.Evals), util.Deref(resp.Labels)
	if len(evals) == 0 && len(labels) == 0 {
		p.Status(empty)
		return nil
	}
	if asJSON {
		return nil
	}
	for i, e := range evals {
		if i > 0 {
			// A blank line keeps the previous eval's failures apart from this heading.
			p.Result("")
		}
		p.Result(sessionEvalHeading(e))
		criteria := util.Deref(e.Criteria)
		if len(criteria) == 0 {
			continue
		}
		t := util.CreateTable().Headers("Criterion", "Kind", "Verdict", "Answer", "Points", "Judges")
		var reasons []string
		for _, c := range criteria {
			id := strings.Repeat("  ", util.Deref(c.Depth)) + util.Dash(oneLine(util.Deref(c.CriterionId)))
			t.Row(id, util.DashString(c.Kind), criterionVerdict(c), dashText(c.Answer), criterionPoints(c), judgeAnswers(c.Judges))
			if reason := oneLine(util.Deref(c.FailureReason)); reason != "" {
				reasons = append(reasons, failureBlock(util.Deref(c.CriterionId), reason, util.Deref(c.FailureExcerpt)))
			}
		}
		p.Result(t)
		for _, r := range reasons {
			p.Result("\n" + r)
		}
	}
	if util.Deref(resp.EvalNamesUnavailable) {
		p.Status("The current eval names couldn't be read; the names are the ones the evals had when LiveKit scored the session")
	}
	if len(labels) > 0 {
		if len(evals) > 0 {
			p.Result("")
		}
		t := util.CreateTable().Headers("Job", "Agent", "Intent", "Outcome")
		for _, l := range labels {
			t.Row(util.DashString(l.JobId), dashText(l.AgentName),
				labelDisplay(util.Deref(l.IntentId), util.Deref(l.IntentName)), labelDisplay(util.Deref(l.OutcomeId), util.Deref(l.OutcomeName)))
		}
		p.Result(t)
	}
	if util.Deref(resp.LabelNamesUnavailable) {
		p.Status("The label names couldn't be read")
	}
	return nil
}

// sessionEvalHeading is the line above an eval's criteria: its name, the job
// it scored, its revision, and its verdict with the score and the score that
// passes.
func sessionEvalHeading(e oapi.LivekitPublicapiObservabilityV1SessionEval) string {
	verdict := strings.ToUpper(verdictName(e.Verdict))
	if e.Score != nil {
		verdict += " " + formatScore(e.Score)
		if e.PassThreshold != nil {
			verdict += " (passes at " + formatScore(e.PassThreshold) + ")"
		}
	}
	if code := util.Deref(e.ErrorCode); code != "" {
		verdict += ": " + oneLine(code)
	}
	if n := util.Deref(e.UndecidedCount); n > 0 {
		verdict += fmt.Sprintf(", %d undecided", n)
	}
	agent := ""
	if name := oneLine(util.Deref(e.AgentName)); name != "" {
		agent = " on " + name
	}
	return fmt.Sprintf("%s (%s, revision %d)%s, job %s: %s",
		dashText(e.EvalName), util.Dash(util.Deref(e.EvalId)), util.Deref(e.EvalRevision),
		agent, util.Dash(util.Deref(e.JobId)), verdict)
}

// failureWidth is the column a failure reason wraps at, so a long reason
// stays readable instead of running to the terminal's edge.
const failureWidth = 80

// failureBlock renders why a criterion failed: a heading line, the judge's
// reason indented under it, and the transcript excerpt it cites quoted with
// "> ". The excerpt keeps the agent's text as written, markup included.
func failureBlock(criterionID, reason, excerpt string) string {
	lines := []string{oneLine(criterionID) + " failed:"}
	for _, l := range strings.Split(ansi.Wrap(reason, failureWidth-2, ""), "\n") {
		lines = append(lines, "  "+l)
	}
	if excerpt = oneLine(excerpt); excerpt != "" {
		for _, l := range strings.Split(ansi.Wrap(excerpt, failureWidth-4, ""), "\n") {
			lines = append(lines, "  > "+l)
		}
	}
	return strings.Join(lines, "\n")
}

// criterionVerdict renders a criterion's verdict, with the code that explains
// an undecided or not applicable one.
func criterionVerdict(c oapi.LivekitPublicapiObservabilityV1SessionEvalCriterion) string {
	v := verdictName(c.Verdict)
	if code := util.Deref(c.ReasonCode); code != "" {
		v += " (" + oneLine(code) + ")"
	}
	return v
}

// criterionPoints renders the points a criterion earned out of those it can
// earn, such as 2/3, or -/3 when it earned no decision.
func criterionPoints(c oapi.LivekitPublicapiObservabilityV1SessionEvalCriterion) string {
	earned := "-"
	if c.PointsEarned != nil {
		earned = strconv.FormatFloat(*c.PointsEarned, 'f', -1, 64)
	}
	return earned + "/" + strconv.FormatFloat(util.Deref(c.PointsPossible), 'f', -1, 64)
}

// judgeAnswers lists each judge's answer, or what it did instead, such as
// "refused".
func judgeAnswers(judges *[]oapi.LivekitPublicapiObservabilityV1EvalJudgeAnswer) string {
	var answers []string
	for _, j := range util.Deref(judges) {
		answer := util.Deref(j.Answer)
		if util.Deref(j.Outcome) != "answered" || answer == "" {
			answer = util.Deref(j.Outcome)
		}
		answers = append(answers, oneLine(answer))
	}
	if len(answers) == 0 {
		return "-"
	}
	return strings.Join(answers, ", ")
}

// EvalValidation prints a definition's violations, one line each as
// "path: what is wrong", or on stderr that the definition can be published.
// --json prints the API's response, with the definition the project's judge
// defaults complete.
func EvalValidation(p *util.Printer, asJSON bool, v public.EvalValidation) error {
	if asJSON {
		if v.Violations == nil {
			v.Violations = []oapi.LivekitPublicapiEvalsV1EvalViolation{}
		}
		return util.PrintJSONTo(p.ResultWriter(), v)
	}
	if len(v.Violations) == 0 {
		p.Status("The definition is valid, and can be published")
		return nil
	}
	for _, violation := range v.Violations {
		p.Result(oneLine(util.Deref(violation.Path)) + ": " + oneLine(util.Deref(violation.Message)))
	}
	return nil
}
