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
	"math"
	"sync"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/util"
	"github.com/livekit/livekit-cli/v3/pkg/wrapped"
)

// LiveKit Wrapped: a project's sessions and agent insights over a range,
// added up and played back as a show in the terminal.

const (
	// wrappedDefaultWindow is the range Wrapped reads without --since,
	// --start or --end, and wrappedMaxWindow the longest it reads: the most
	// that the agent insights cover in one read.
	wrappedDefaultWindow = 30 * 24 * time.Hour
	wrappedMaxWindow     = 30 * 24 * time.Hour
	// wrappedSessionPage is how many sessions one request asks for, the most
	// the API returns, and wrappedSessionCap how many Wrapped reads in all
	// before it stops and says so.
	wrappedSessionPage = 100
	wrappedSessionCap  = 5000
)

// wrappedMusic is the music of a show: the track that is built into lk, or
// the MP3 or WAV file at source, a URL or a path. With neither, the show
// has no music.
type wrappedMusic struct {
	builtin bool
	source  string
}

// wrappedMusicOf reads the music from --music: the built-in track when the
// flag and LK_WRAPPED_MUSIC aren't set, and none when either is set to
// nothing.
func wrappedMusicOf(cmd *cli.Command) wrappedMusic {
	if !cmd.IsSet("music") {
		return wrappedMusic{builtin: true}
	}
	return wrappedMusic{source: cmd.String("music")}
}

// analyticsWrappedCommand plays a project's LiveKit Wrapped.
var analyticsWrappedCommand = &cli.Command{
	Name:      "wrapped",
	Usage:     "Play LiveKit Wrapped: a project's sessions and agents, by the numbers",
	UsageText: "lk analytics wrapped [--since DURATION | --start TIME [--end TIME]] [--music URL] [--no-animation]",
	Description: "Adds up a project's sessions and agent insights over a range and plays them back as a show: " +
		"how many sessions ran and when, the turns the agents took, how fast they answered, " +
		"the busiest agents and the models behind them. The show moves on by itself; " +
		"the arrow keys move through it, space pauses it, b changes what moves behind it " +
		"(waveforms, data feeds or stars) and q leaves it. " +
		"When it ends, the numbers stay in the terminal as a card.\n\n" +
		"The show has music, on the default sound output: it plays from the splash to the end of the show, " +
		"with its spectrum along the bottom; m mutes it. " +
		"The last row says what is playing: the track and who made it, or where --music got it from. " +
		"--music plays an MP3 or a 16-bit WAV file, from a URL or a path, in place of the track that is built in: " +
		"it is fetched first. --music \"\" plays none. " +
		"Music that can't be fetched or played doesn't stop the show: a warning says why when it ends.\n\n" +
		"Without a terminal, in CI or with --no-animation, it prints only the card, and plays no music. " +
		"--json prints the numbers instead.\n\n" +
		"It reads the 30 days before --end (default now), unless --since or --start sets the start. " +
		"The range doesn't include --end, and can be at most 30 days. Days and hours are in local time. " +
		fmt.Sprintf("It reads at most the newest %d sessions of the range, and says so when there are more. ", wrappedSessionCap) +
		"The agent numbers leave out simulated sessions.",
	Action: playWrapped,
	Flags: append([]cli.Flag{
		jsonFlag,
		&cli.BoolFlag{
			Name:  "no-animation",
			Usage: "Print the card without playing the show",
		},
		&cli.StringFlag{
			Name:    "music",
			Usage:   "Play the MP3 or WAV file at `URL`, or at a path, during the show, in place of the built-in track; empty for no music",
			Sources: cli.EnvVars("LK_WRAPPED_MUSIC"),
		},
	}, timeRangeFlags("30d")...),
}

// playWrapped reads a project's Wrapped and plays it, or prints it. Like
// projectRead's actions, it refuses to run with an API key before checking
// anything else, then reads its range, so a bad flag fails before the project
// lookup.
func playWrapped(ctx context.Context, cmd *cli.Command) error {
	if err := requireUserAuth(cmd); err != nil {
		return err
	}
	start, end, err := wrappedRange(cmd)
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

	in := wrapped.Input{
		Project:   wrappedProjectName(user, projectID),
		ProjectID: projectID,
		Start:     start,
		End:       end,
		Location:  time.Local,
	}
	theme := wrapped.NewTheme(util.DarkBackground())

	// The show reads the numbers itself, behind its splash.
	if !cmd.Bool("json") && !cmd.Bool("no-animation") && isInteractive() {
		// The loader hands the music to the show, and here, where it is
		// stopped when the show is over, whether or not the show ever took it.
		var music struct {
			sync.Mutex
			player *wrapped.Player
		}
		show := wrapped.NewShow(theme, in.Location, func(ctx context.Context, report func(string, float64), play func(*wrapped.Player)) (wrapped.Loaded, error) {
			return loadWrapped(ctx, client, in, wrappedMusicOf(cmd), report, func(p *wrapped.Player) {
				music.Lock()
				music.player = p
				music.Unlock()
				play(p)
			})
		})
		err := show.Run()
		music.Lock()
		if music.player != nil {
			music.player.Stop()
		}
		music.Unlock()
		loaded, ok := show.Loaded()
		for _, note := range loaded.Notes {
			out.Warnf("%s", note)
		}
		switch {
		case show.Left():
			// The viewer left during the splash: nothing failed.
			return nil
		case err != nil:
			return err
		case !ok:
			return nil
		case loaded.Stats.Empty():
			out.Status(emptyWrappedReason(cmd))
			return nil
		}
		out.Result(wrapped.Card(loaded.Stats, theme, in.Location))
		return nil
	}

	var loaded wrapped.Loaded
	err = out.Await("Wrapping up your project…", ctx, func(ctx context.Context) error {
		var err error
		loaded, err = loadWrapped(ctx, client, in, wrappedMusic{}, func(string, float64) {}, nil)
		return err
	})
	if err != nil {
		return err
	}
	stats := loaded.Stats
	if cmd.Bool("json") {
		if err := util.PrintJSONTo(out.ResultWriter(), stats); err != nil {
			return err
		}
	}
	if stats.Empty() {
		// On stderr in both modes, so --json output stays parseable.
		out.Status(emptyWrappedReason(cmd))
		return nil
	}
	if !cmd.Bool("json") {
		out.Result(wrapped.Card(stats, theme, in.Location))
	}
	return nil
}

// loadWrapped reads what a Wrapped is made of. When music names any, it
// fetches that first, opens the sound output and hands play a player, so
// that the music plays while the rest is read: the sessions and the agent
// insights of in's range. It reports how far along it is. Music that can't
// be fetched or played is a note in the result, not an error.
func loadWrapped(ctx context.Context, client *public.Client, in wrapped.Input, music wrappedMusic, report func(stage string, share float64), play func(*wrapped.Player)) (wrapped.Loaded, error) {
	var loaded wrapped.Loaded
	// The shares of the whole that the reads start and end at. Without
	// music, the sessions start at nothing.
	musicEnd, sessionsEnd := 0.0, 0.8
	if music.builtin || music.source != "" {
		var (
			track *wrapped.Track
			err   error
			// failed begins the note that says the music couldn't play.
			failed = "Could not play the music"
		)
		if music.builtin {
			// Nothing to fetch: the track only has to be decoded.
			musicEnd = 0.15
			report("Tuning up", 0)
			track, err = wrapped.BuiltinTrack()
		} else {
			musicEnd = 0.35
			report("Fetching the music", 0)
			track, err = wrapped.FetchTrack(ctx, music.source, func(done, total int64) {
				if total > 0 {
					report("Fetching the music", musicEnd*0.95*float64(done)/float64(total))
				}
			})
			failed += " from " + music.source
		}
		switch {
		case ctx.Err() != nil:
			// The viewer left.
			return loaded, ctx.Err()
		case err != nil:
			loaded.Notes = append(loaded.Notes, fmt.Sprintf("%s: %v", failed, err))
		default:
			report("Tuning up", musicEnd*0.97)
			sink, err := openWrappedSink(track.Rate, track.Channels)
			if err != nil {
				loaded.Notes = append(loaded.Notes, fmt.Sprintf("Could not play the music: %v", err))
			} else {
				play(wrapped.NewPlayer(track, sink))
			}
		}
	}

	report("Reading your sessions", musicEnd)
	var err error
	in.Sessions, in.Truncated, err = readWrappedSessions(ctx, client, in.ProjectID, in.Start, in.End, func(pages int) {
		// How many pages there are isn't known until the last: each page
		// takes the bar half of the way that is left.
		report("Reading your sessions", musicEnd+(sessionsEnd-musicEnd)*(1-math.Pow(0.5, float64(pages))))
	})
	if err != nil {
		return loaded, cloudAPIError(err)
	}

	report("Reading your agents' insights", sessionsEnd)
	insights, err := client.GetAgentInsights(ctx, in.ProjectID, public.AgentInsightsOptions{
		Range: public.TimeRange{Start: in.Start, End: in.End},
	})
	if err != nil {
		return loaded, projectReadError(err, "agent insights", projectReadAccess)
	}
	in.Insights = *insights
	loaded.Stats = wrapped.Compute(in)

	report("Ready", 1)
	return loaded, nil
}

// wrappedRange reads the range of a Wrapped from --since, or else from
// --start and --end. Both ends are set here, from one read of the clock, so
// that the sessions and the agent insights cover the same range. A side that
// --start and --end leave unset is filled in: the end is now, and the start
// the default range before the end.
func wrappedRange(cmd *cli.Command) (start, end time.Time, err error) {
	if cmd.String("since") != "" {
		if start, end, err = sinceWindow(cmd); err != nil {
			return time.Time{}, time.Time{}, err
		}
	} else {
		r, err := timeRangeOptions(cmd)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		start, end = r.Start, r.End
		if end.IsZero() {
			end = analyticsNow()
		}
		if start.IsZero() {
			start = end.Add(-wrappedDefaultWindow)
		}
		if !start.Before(end) {
			return time.Time{}, time.Time{}, errors.New("--start must be in the past")
		}
	}
	if end.Sub(start) > wrappedMaxWindow {
		return time.Time{}, time.Time{}, errors.New("the range can be at most 30 days: pass a shorter --since, or a --start and an --end that are closer together")
	}
	return start, end, nil
}

// readWrappedSessions reads the sessions that started in the range, newest
// first, a page at a time, up to wrappedSessionCap of them. truncated is true
// when the range holds more. It calls read after each page, with how many
// pages it has read.
func readWrappedSessions(ctx context.Context, client *public.Client, projectID string, start, end time.Time, read func(pages int)) (sessions []oapi.LivekitPublicapiAnalyticsV1Session, truncated bool, err error) {
	opts := public.SessionListOptions{Limit: wrappedSessionPage, Start: start, End: end}
	for pages := 1; ; pages++ {
		page, next, err := client.ListProjectSessions(ctx, projectID, opts)
		if err != nil {
			return nil, false, err
		}
		sessions = append(sessions, page...)
		read(pages)
		if next == "" {
			return sessions, false, nil
		}
		// A cursor that doesn't move would read the same page forever.
		if len(sessions) >= wrappedSessionCap || next == opts.Cursor {
			return sessions[:min(len(sessions), wrappedSessionCap)], true, nil
		}
		opts.Cursor = next
	}
}

// wrappedProjectName is the name of the project in the user's project cache,
// or empty when the cache doesn't have it: the project was named by an ID
// that the user's list doesn't hold.
func wrappedProjectName(user *config.UserConfig, projectID string) string {
	if user == nil {
		return ""
	}
	for _, p := range user.Projects {
		if p.ProjectId == projectID {
			return p.Name
		}
	}
	return ""
}

// emptyWrappedReason explains a range with nothing to wrap.
func emptyWrappedReason(cmd *cli.Command) string {
	if usesDefaultWindow(cmd) {
		return "No sessions or agent data in the last 30 days, so there is nothing to wrap yet"
	}
	return "No sessions or agent data in the range, so there is nothing to wrap"
}
