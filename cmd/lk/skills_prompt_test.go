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
	"os"
	"path/filepath"
	"testing"

	"charm.land/huh/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/skills"
)

func TestSkillsOfferFor(t *testing.T) {
	// base is an interactive first run of an ordinary command on a machine with
	// a coding agent and no LiveKit skills.
	base := skillsOfferInput{command: "room", leaf: "lk room list", agentsDetected: true, interactive: true}
	cases := []struct {
		name   string
		modify func(*skillsOfferInput)
		want   skillsOffer
	}{
		{"asks on the first interactive run", func(*skillsOfferInput) {}, skillsOfferPrompt},
		{"asks once", func(in *skillsOfferInput) { in.alreadyAsked = true }, skillsOfferNone},
		{"hints without a terminal or with --yes", func(in *skillsOfferInput) { in.interactive = false }, skillsOfferHint},
		{"stops hinting once the prompt was answered", func(in *skillsOfferInput) { in.interactive, in.alreadyAsked = false, true }, skillsOfferNone},
		{"stays quiet once installed", func(in *skillsOfferInput) { in.installed = true }, skillsOfferNone},
		{"stays quiet with no coding agents", func(in *skillsOfferInput) { in.agentsDetected = false }, skillsOfferNone},
		{"honors the opt-out", func(in *skillsOfferInput) { in.optedOut, in.interactive = true, false }, skillsOfferNone},
		{"stays quiet in CI", func(in *skillsOfferInput) { in.ci, in.interactive = true, false }, skillsOfferNone},
		{"stays quiet with --quiet", func(in *skillsOfferInput) { in.quiet = true }, skillsOfferNone},
		{"stays quiet with --json", func(in *skillsOfferInput) { in.json, in.interactive = true, false }, skillsOfferNone},
		{"skips bare lk", func(in *skillsOfferInput) { in.command, in.leaf = "", "lk" }, skillsOfferNone},
		{"skips help and version", func(in *skillsOfferInput) { in.helpOrVersion = true }, skillsOfferNone},
		{"skips the skills commands", func(in *skillsOfferInput) { in.command, in.leaf = "skills", "lk skills install" }, skillsOfferNone},
		{"skips completion", func(in *skillsOfferInput) { in.command = "generate-fish-completion" }, skillsOfferNone},
		{"leaves agent init to its own offer", func(in *skillsOfferInput) { in.command, in.leaf = "agent", "lk agent init" }, skillsOfferNone},
		{"offers before other agent commands", func(in *skillsOfferInput) { in.command, in.leaf = "agent", "lk agent deploy" }, skillsOfferPrompt},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := base
			c.modify(&in)
			assert.Equal(t, c.want, skillsOfferFor(in))
		})
	}
}

func TestAnswerSkillsPrompt(t *testing.T) {
	t.Run("yes is remembered and installs", func(t *testing.T) {
		assert.Equal(t, skillsPromptAnswer{remember: true, install: true}, answerSkillsPrompt(nil, true))
	})
	t.Run("no is remembered", func(t *testing.T) {
		assert.Equal(t, skillsPromptAnswer{remember: true}, answerSkillsPrompt(nil, false))
	})
	t.Run("Ctrl+C cancels the command and asks again next time", func(t *testing.T) {
		a := answerSkillsPrompt(huh.ErrUserAborted, true)
		assert.ErrorIs(t, a.stop, huh.ErrUserAborted)
		assert.False(t, a.remember)
		assert.False(t, a.install)
	})
	t.Run("a prompt that fails to show asks again next time", func(t *testing.T) {
		assert.Equal(t, skillsPromptAnswer{}, answerSkillsPrompt(errors.New("no tty"), true))
	})
}

func TestLiveKitSkillsInstalled(t *testing.T) {
	writeSkill := func(t *testing.T, dir, name, author string) {
		t.Helper()
		p := filepath.Join(dir, name, "SKILL.md")
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		body := "---\nname: " + name + "\ndescription: x\nmetadata:\n  author: " + author + "\n---\n"
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	newEnv := func(t *testing.T) *skills.Env {
		return &skills.Env{Home: t.TempDir(), Root: t.TempDir(), Getenv: func(string) string { return "" }}
	}

	t.Run("none", func(t *testing.T) {
		assert.False(t, liveKitSkillsInstalled(newEnv(t)))
	})
	t.Run("someone else's skill", func(t *testing.T) {
		env := newEnv(t)
		writeSkill(t, filepath.Join(env.Home, ".claude", "skills"), "other-skill", "someone")
		assert.False(t, liveKitSkillsInstalled(env))
	})
	t.Run("global", func(t *testing.T) {
		env := newEnv(t)
		writeSkill(t, filepath.Join(env.Home, ".claude", "skills"), "building-livekit-agents", "livekit")
		assert.True(t, liveKitSkillsInstalled(env))
	})
	t.Run("project", func(t *testing.T) {
		env := newEnv(t)
		writeSkill(t, filepath.Join(env.Root, ".agents", "skills"), "building-livekit-agents", "livekit")
		assert.True(t, liveKitSkillsInstalled(env))
	})
}

func TestLeafCommand(t *testing.T) {
	var got string
	app := &cli.Command{
		Name: "lk",
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			got = leafCommand(cmd).FullName()
			return ctx, nil
		},
		Commands: []*cli.Command{{
			Name:     "agent",
			Aliases:  []string{"a"},
			Commands: []*cli.Command{{Name: "init", Flags: []cli.Flag{&cli.BoolFlag{Name: "json"}}, Action: func(context.Context, *cli.Command) error { return nil }}},
		}},
	}
	require.NoError(t, app.Run(context.Background(), []string{"lk", "a", "init", "--json", "my-agent"}))
	assert.Equal(t, "lk agent init", got)
}

// The skills prompt comes after the prompt that asks a 2.x machine whether to
// sign in or keep its API keys, in the same run. Saving its answer keeps what
// that prompt saved, which the config loaded at startup doesn't have.
func TestRememberSkillsPromptedKeepsWhatWasSavedSinceStartup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".livekit"), 0o700))
	path := filepath.Join(home, ".livekit", "cli-config.yaml")
	const keys = "projects:\n  - name: one\n    url: ws://one.test\n    api_key: APIone\n    api_secret: one\n"
	require.NoError(t, os.WriteFile(path, []byte(keys), 0o600))

	for name, saved := range map[string]string{
		"kept API keys": "auth_mode: legacy\n",
		"signed in":     "default_user: u_1\nusers:\n  - id: u_1\n    email: dev@example.com\n    session_token: st_1\n",
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(path, []byte(keys+saved), 0o600))
			want, err := config.LoadOrCreate()
			require.NoError(t, err)

			require.NoError(t, rememberSkillsPrompted())

			got, err := config.LoadOrCreate()
			require.NoError(t, err)
			assert.True(t, got.SkillsPrompted)
			got.SkillsPrompted = false
			assert.Equal(t, want.AuthMode, got.AuthMode)
			assert.Equal(t, want.DefaultUser, got.DefaultUser)
			assert.ElementsMatch(t, want.Users, got.Users)
			assert.Equal(t, want.Projects, got.Projects)
		})
	}
}
