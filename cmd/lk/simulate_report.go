// Copyright 2025 LiveKit, Inc.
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
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/livekit/protocol/livekit"
	agent "github.com/livekit/protocol/livekit/agent"
)

// simLog is the single source of the plain-text simulation output, shared by
// the CI mode (terminal) and the TUI's runReporter (report file).
type simLog struct {
	out        io.Writer
	info       io.Writer
	prevStatus livekit.SimulationRun_Status
	prevDone   int
	quotaNote  string
}

// inGitHubActions reports whether the run is a step of a GitHub Actions
// workflow, whose log folds the lines between ::group:: and ::endgroup::
// and reads ::error:: as an annotation. Anywhere else, in another CI, a pipe
// or a coding agent's shell, those markers are noise in the report.
func inGitHubActions() bool { return os.Getenv("GITHUB_ACTIONS") != "" }

// beginGroup starts a section of the report under title: a group that the
// log of GitHub Actions folds, and elsewhere a line with the title.
func beginGroup(w io.Writer, title string) {
	if inGitHubActions() {
		title = "::group::" + title
	}
	fmt.Fprintln(w, title)
}

// endGroup ends the section that beginGroup started.
func endGroup(w io.Writer) {
	if inGitHubActions() {
		fmt.Fprintln(w, "::endgroup::")
	}
}

func newSimLog(out, info io.Writer) *simLog {
	return &simLog{out: out, info: info, prevStatus: livekit.SimulationRun_Status(-1)}
}

func (l *simLog) BeginSetup()    { beginGroup(l.out, "Setup") }
func (l *simLog) EndSetup()      { endGroup(l.out) }
func (l *simLog) StartingAgent() { fmt.Fprintln(l.info, "Starting agent...") }
func (l *simLog) WaitingForRegister() {
	fmt.Fprintln(l.info, "Waiting for agent to register...")
}

func (l *simLog) AgentRegistered(d time.Duration) {
	fmt.Fprintf(l.out, "✓ Agent registered (%s)\n", d.Round(time.Millisecond))
}

func (l *simLog) SetupFailed(err error) {
	fmt.Fprintf(l.out, "✗ %v\n", err)
}

func (l *simLog) SimulationCreated(d time.Duration) {
	fmt.Fprintf(l.out, "✓ Simulation created (%s)\n", d.Round(time.Millisecond))
}

func (l *simLog) SourceUploaded(d time.Duration) {
	fmt.Fprintf(l.out, "✓ Source uploaded (%s)\n", d.Round(time.Millisecond))
}

func (l *simLog) ScenariosLoaded(g *livekit.ScenarioGroup, path string) {
	name := g.GetName()
	if name == "" {
		name = "scenarios"
	}
	fmt.Fprintf(l.out, "✓ Loaded %d scenarios from %s (%q)\n", len(g.GetScenarios()), path, name)
}

func (l *simLog) ConfigWarning(msg string) {
	fmt.Fprintf(l.out, "⚠ %s\n", msg)
}

func (l *simLog) QuotaExceeded(desc string, suggested int) {
	l.quotaNote = fmt.Sprintf(
		"This run hit the project's %s (inference 429s). Try re-running with --concurrency %d.",
		desc, suggested)
	fmt.Fprintf(l.info, "⚠ %s\n", l.quotaNote)
}

func (l *simLog) RunCreated(runID, dashboardURL string) {
	fmt.Fprintln(l.out)
	fmt.Fprintf(l.out, "Run:       %s\n", runID)
	if dashboardURL != "" {
		fmt.Fprintf(l.out, "Dashboard: %s\n", dashboardURL)
	}
	fmt.Fprintln(l.out)
}

func (l *simLog) RunUpdate(run *livekit.SimulationRun, configuredN int32) {
	_, done, _, _ := simulationJobCounts(run)
	switch run.Status {
	case livekit.SimulationRun_STATUS_GENERATING:
		if l.prevStatus != run.Status {
			n := configuredN
			if run.GetNumSimulations() > 0 {
				n = run.GetNumSimulations()
			}
			fmt.Fprintf(l.info, "Generating %d scenarios...\n", n)
		}
	case livekit.SimulationRun_STATUS_RUNNING:
		if l.prevStatus != run.Status {
			if desc := run.GetAgentDescription(); desc != "" {
				fmt.Fprintf(l.out, "Agent: %s\n\n", desc)
			}
		}
		if done != l.prevDone {
			fmt.Fprintf(l.info, "Running simulations... %d/%d completed\n", done, len(run.Jobs))
			l.prevDone = done
		}
	case livekit.SimulationRun_STATUS_SUMMARIZING:
		if l.prevStatus != run.Status {
			fmt.Fprintln(l.info, "Summarizing...")
		}
	}
	l.prevStatus = run.Status
}

func (l *simLog) BrokenAgent() {
	fmt.Fprintln(l.info, "The agent is failing to run jobs; cancelling the run.")
}

func (l *simLog) Results(run *livekit.SimulationRun, ap *AgentProcess) {
	writeRunResults(l.out, run, ap)
	if l.quotaNote != "" {
		fmt.Fprintf(l.out, "\n⚠ %s\n", l.quotaNote)
	}
}

func writeBrokenAgentNote(w io.Writer, ap *AgentProcess) {
	fmt.Fprintln(w)
	fmt.Fprintln(w, "The agent failed to run the simulations. It most likely errored on job")
	fmt.Fprintln(w, "startup (missing model file, bad dependency, etc.). Recent agent output:")
	for _, line := range agentErrorContext(ap) {
		fmt.Fprintf(w, "  %s\n", line)
	}
}

// asciiWriter keeps the report file free of special characters without
// forking the simLog strings.
type asciiWriter struct{ w io.Writer }

var asciiGlyphs = strings.NewReplacer(
	"✓", "[ok]",
	"✗", "[x]",
	"⏺", "[~]",
	"●", "*",
	"⚠", "[!]",
)

func (a asciiWriter) Write(p []byte) (int, error) {
	_, err := io.WriteString(a.w, asciiGlyphs.Replace(string(p)))
	return len(p), err
}

// writeRunResults writes the per-job results and the run summary, with GitHub
// group markers (a useful delimiter outside GitHub too).
func writeRunResults(w io.Writer, run *livekit.SimulationRun, ap *AgentProcess) {
	if run == nil {
		return
	}
	summary := decodeRunSummary(run)

	if run.Status == livekit.SimulationRun_STATUS_FAILED && len(run.Jobs) == 0 {
		fmt.Fprintf(w, "✗ Simulation failed: %s\n", run.Error)
		return
	}

	for i, job := range sortedJobs(run) {
		icon := "⏺"
		switch job.Status {
		case livekit.SimulationRun_Job_STATUS_COMPLETED:
			icon = "✓"
		case livekit.SimulationRun_Job_STATUS_FAILED:
			icon = "✗"
		}

		label := job.Label
		if label == "" {
			label = fmt.Sprintf("Job %d", i+1)
		}
		label += sampleSuffix(run, job)

		beginGroup(w, fmt.Sprintf("%s %s (%s)", icon, label, job.Id))

		if job.Instructions != "" {
			fmt.Fprintln(w, "Instructions:")
			for line := range strings.SplitSeq(job.Instructions, "\n") {
				fmt.Fprintf(w, "  %s\n", line)
			}
		}

		if job.AgentExpectations != "" {
			fmt.Fprintln(w, "Expected:")
			for line := range strings.SplitSeq(job.AgentExpectations, "\n") {
				fmt.Fprintf(w, "  %s\n", line)
			}
		}

		if job.Error != "" {
			if job.Status == livekit.SimulationRun_Job_STATUS_COMPLETED {
				fmt.Fprintf(w, "Result: %s\n", job.Error)
			} else {
				fmt.Fprintf(w, "Error: %s\n", job.Error)
			}
		}

		if summary != nil && summary.ChatHistory != nil {
			writeChatHistory(w, summary.ChatHistory[job.Id])
		}

		if ap != nil && job.RoomName != "" {
			logs := ap.RecentRoomLogs(0, job.RoomName)
			if len(logs) > 0 {
				fmt.Fprintln(w, "Logs:")
				for _, line := range logs {
					fmt.Fprintf(w, "  %s\n", ansiEscapeRe.ReplaceAllString(line, ""))
				}
			}
		}

		endGroup(w)

		// The annotation that GitHub Actions shows on the run. Elsewhere the
		// job's heading and its lines already say that it failed, and why.
		if job.Status == livekit.SimulationRun_Job_STATUS_FAILED && inGitHubActions() {
			firstLine, _, _ := strings.Cut(job.Error, "\n")
			fmt.Fprintf(w, "::error::Job %d failed: %s\n", i+1, firstLine)
		}
	}

	if summary != nil {
		writeRunSummary(w, run, summary)
	} else {
		msg := "The summary for this run is not available"
		if run.Error != "" {
			msg = run.Error
		}
		fmt.Fprintln(w)
		fmt.Fprintln(w, "⚠ "+msg)
	}

	if warning := personaModelFallbackWarning(run); warning != "" {
		fmt.Fprintf(w, "\n⚠ %s\n", warning)
	}
}

// personaModelFallbackWarning reports when any finished job played with a
// different caller model than selected for that job (falling back to the run's
// persona_model for older jobs without a per-job selection). Empty when every
// job used its selected model or when job metrics predate persona_model.
func personaModelFallbackWarning(run *livekit.SimulationRun) string {
	if run == nil {
		return ""
	}
	runDefault := run.GetPersonaModel()
	var switched int
	var expected, actual string
	multipleExpected, multipleActual := false, false
	for _, job := range run.GetJobs() {
		selected := job.GetPersonaModel()
		if selected == "" {
			selected = runDefault
		}
		got := job.GetMetrics().GetPersonaModel()
		if selected == "" || got == "" || got == selected {
			continue
		}
		switched++
		if expected == "" {
			expected = selected
		} else if expected != selected {
			multipleExpected = true
		}
		if actual == "" {
			actual = got
		} else if actual != got {
			multipleActual = true
		}
	}
	if switched == 0 {
		return ""
	}
	target := actual
	if multipleActual {
		target = "another model"
	}
	requested := expected
	if multipleExpected {
		requested = "the requested model"
	}
	singular, plural := "scenario", "scenarios"
	if runSamples(run) > 1 {
		singular, plural = "sample", "samples"
	}
	total := len(run.GetJobs())
	if switched == total {
		if total == 1 {
			return fmt.Sprintf("1 %s used %s instead of %s.", singular, target, requested)
		}
		return fmt.Sprintf("All %d %s used %s instead of %s.", total, plural, target, requested)
	}
	if switched == 1 {
		return fmt.Sprintf("1 of %d %s used %s instead of %s.", total, plural, target, requested)
	}
	return fmt.Sprintf("%d of %d %s used %s instead of %s.", switched, total, plural, target, requested)
}

func writeRunSummary(w io.Writer, run *livekit.SimulationRun, summary *livekit.SimulationRunSummary) {
	total, _, passed, failed := simulationJobCounts(run)

	fmt.Fprintln(w)
	beginGroup(w, "Summary")
	fmt.Fprintf(w, "%d total, %d passed, %d failed\n", total, passed, failed)
	if line := passRateLine(run); line != "" {
		fmt.Fprintln(w, line)
	}

	if summary.GoingWell != "" {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Going well:")
		for line := range strings.SplitSeq(stripSummaryRefs(summary.GoingWell), "\n") {
			fmt.Fprintf(w, "  %s\n", line)
		}
	}

	if summary.ToImprove != "" {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "To improve:")
		for line := range strings.SplitSeq(stripSummaryRefs(summary.ToImprove), "\n") {
			fmt.Fprintf(w, "  %s\n", line)
		}
	}

	if len(summary.Issues) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Issues:")
		for i, issue := range summary.Issues {
			fmt.Fprintf(w, "  %d. %s\n", i+1, stripSummaryRefs(issue.Description))
			if issue.Suggestion != "" {
				fmt.Fprintf(w, "     Suggestion: %s\n", stripSummaryRefs(issue.Suggestion))
			}
		}
	}

	endGroup(w)
}

func writeChatHistory(w io.Writer, chatCtx *agent.ChatContext) {
	if chatCtx == nil || len(chatCtx.Items) == 0 {
		return
	}
	fmt.Fprintln(w, "Transcript:")
	for _, item := range chatCtx.Items {
		switch v := item.Item.(type) {
		case *agent.ChatContext_ChatItem_Message:
			msg := v.Message
			text := chatMessageText(msg)
			if text == "" {
				continue
			}
			switch msg.Role {
			case agent.ChatRole_USER:
				fmt.Fprintf(w, "  ● You\n")
			case agent.ChatRole_ASSISTANT:
				fmt.Fprintf(w, "  ● Agent\n")
			default:
				fmt.Fprintf(w, "  ● %s\n", msg.Role)
			}
			for tl := range strings.SplitSeq(text, "\n") {
				fmt.Fprintf(w, "    %s\n", tl)
			}
		case *agent.ChatContext_ChatItem_FunctionCall:
			fc := v.FunctionCall
			fmt.Fprintf(w, "  [call] %s(%s)\n", fc.Name, fc.Arguments)
		case *agent.ChatContext_ChatItem_FunctionCallOutput:
			fco := v.FunctionCallOutput
			label := "output"
			if fco.IsError {
				label = "error"
			}
			fmt.Fprintf(w, "  [%s] %s -> %s\n", label, fco.Name, fco.Output)
		case *agent.ChatContext_ChatItem_AgentHandoff:
			h := v.AgentHandoff
			fmt.Fprintf(w, "  [handoff] -> %s\n", h.NewAgentId)
		}
	}
}

// runReporter writes the simLog to a temp file so TUI runs leave the same
// record the non-TUI mode prints.
type runReporter struct {
	*simLog
	f *os.File
}

func newRunReporter() *runReporter {
	f, err := os.CreateTemp("", "lk-simulate-report-*.txt")
	if err != nil {
		return &runReporter{simLog: newSimLog(io.Discard, io.Discard)}
	}
	w := asciiWriter{f}
	return &runReporter{simLog: newSimLog(w, w), f: f}
}

func (r *runReporter) Finish(run *livekit.SimulationRun, ap *AgentProcess, brokenAgent bool, dashboardURL string) string {
	if r.f == nil {
		return ""
	}
	if run != nil {
		r.Results(run, ap)
	}
	if brokenAgent && ap != nil {
		writeBrokenAgentNote(r.info, ap)
	}
	if ap != nil && ap.LogPath != "" {
		fmt.Fprintf(r.info, "Agent logs: %s\n", ap.LogPath)
	}
	if dashboardURL != "" {
		fmt.Fprintf(r.info, "Dashboard:  %s\n", dashboardURL)
	}
	r.f.Close()
	return r.f.Name()
}
