// Copyright 2024 LiveKit, Inc.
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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/pkg/browser"
	"github.com/urfave/cli/v3"

	authutil "github.com/livekit/livekit-cli/v3/pkg/auth"
	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/util"
	"github.com/livekit/protocol/auth"
)

type ClaimAccessKeyResponse struct {
	Key         string
	Secret      string
	ProjectId   string
	ProjectName string
	OwnerId     string
	Description string
	URL         string
}

type ClaimCliSessionResponse struct {
	Session struct {
		Id           string `json:"id"`
		SessionToken string `json:"session_token"`
		UserId       string `json:"user_id"`
		Expires      int64  `json:"expires"`
		DeviceName   string `json:"device_name"`
		IsRestricted bool   `json:"is_restricted"`
	}
	User struct {
		Id        string `json:"id"`
		Email     string `json:"email"`
		Name      string `json:"name"`
		CreatedAt int64  `json:"created_at"`
	}
}

const (
	createTokenEndpoint     = "/cli/auth"
	claimKeyEndpoint        = "/cli/claim"
	claimSessionEndpoint    = "/cli/claim-session"
	confirmUserAuthEndpoint = "/cli/claim"
	confirmAuthEndpoint     = "/cli/confirm-auth"
	revokeKeyEndpoint       = "/cli/revoke"
)

var (
	revoke        bool
	timeout       int = 60 * 15
	interval      int = 4
	authClient    AuthClient
	CloudCommands = []*cli.Command{
		{
			Name:  "cloud",
			Usage: "Interact with LiveKit Cloud services",
			Commands: []*cli.Command{
				{
					Name:  "auth",
					Usage: "Sign in to LiveKit Cloud",
					Description: `Signs you in to LiveKit Cloud: lk prints a link, and you approve the sign-in
in a browser. Later commands then act as you, on the projects you can access.
Without a terminal (in a script, or run by a coding agent) lk still prints the
link and waits for a person to open it.

With --legacy-auth, lk instead claims an API key for one project and saves it
in the CLI config, as lk cloud auth did before LiveKit CLI 3. Only a project
admin can claim a key.`,
					Before: initAuth,
					Action: handleAuth,
					Flags: []cli.Flag{
						&cli.BoolFlag{
							Name:  "no-browser",
							Usage: "Print the sign-in link without opening the default browser",
						},
						&cli.BoolFlag{
							Name:        "revoke",
							Aliases:     []string{"R"},
							Usage:       "Sign out: revoke the session of the user selected with --user, or the default user, and remove them from the CLI. Access tokens that lk already fetched for that session stay valid until they expire. With --legacy-auth, revoke an API key that lk cloud auth --legacy-auth claimed instead, for the project selected with --project or the default project, and remove that project from the CLI.",
							Destination: &revoke,
						},
						&cli.StringFlag{
							Name:  "project",
							Usage: "After signing in, make `PROJECT` (its name or ID) the default project that later commands act on. It doesn't affect the sign-in itself. With --legacy-auth --revoke, the project whose API key to revoke.",
						},
						&cli.IntFlag{
							Name:        "timeout",
							Aliases:     []string{"t"},
							Usage:       "Number of `SECONDS` to attempt authentication before giving up.",
							Destination: &timeout,
							Value:       60 * 15,
						},
						&cli.IntFlag{
							Name:        "poll-interval",
							Aliases:     []string{"i"},
							Usage:       "Number of `SECONDS` between poll requests while waiting.",
							Destination: &interval,
							Value:       4,
						},
					},
				},
				{
					Name:      "whoami",
					Usage:     "Show the signed-in LiveKit Cloud user",
					UsageText: "lk cloud whoami",
					Metadata:  userAuthOnly,
					Action:    cloudWhoami,
					Flags:     []cli.Flag{jsonFlag},
				},
			},
		},
	}
)

// openBrowser opens a sign-in page in the user's browser. The tests replace
// it, so that running them opens nothing.
var openBrowser = browser.OpenURL

type VerificationToken struct {
	Identifier string
	Token      string
	Expires    int64
	DeviceName string
}

type AuthClient struct {
	client            *http.Client
	baseURL           string
	verificationToken VerificationToken
}

func (a *AuthClient) GetVerificationToken(deviceName string) (*VerificationToken, error) {
	reqURL, err := url.Parse(a.baseURL + createTokenEndpoint)
	if err != nil {
		return nil, err
	}

	params := url.Values{}
	params.Add("device_name", deviceName)
	reqURL.RawQuery = params.Encode()

	resp, err := a.client.Post(reqURL.String(), "application/json", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}

	err = json.NewDecoder(resp.Body).Decode(&a.verificationToken)
	if err != nil {
		return nil, err
	}

	return &a.verificationToken, nil
}

func (a *AuthClient) ClaimCliKey(ctx context.Context) (*ClaimAccessKeyResponse, error) {
	if a.verificationToken.Token == "" || time.Now().Unix() > a.verificationToken.Expires {
		return nil, errors.New("session expired")
	}

	reqURL, err := url.Parse(a.baseURL + claimKeyEndpoint)
	if err != nil {
		return nil, err
	}

	params := url.Values{}
	params.Add("t", a.verificationToken.Token)
	reqURL.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(ctx, "POST", reqURL.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.client.Do(req)
	if resp != nil && resp.StatusCode == 404 {
		return nil, errors.New("access denied")
	}
	if err != nil {
		return nil, err
	}

	if resp.StatusCode == http.StatusUnauthorized {
		// Not yet approved
		return nil, nil
	}

	ak := &ClaimAccessKeyResponse{}
	err = json.NewDecoder(resp.Body).Decode(&ak)
	if err != nil {
		return nil, err
	}

	return ak, nil
}

// ClaimCliSession polls the session claim endpoint for the
// sign-in flow. It mirrors ClaimCliKey: 401 means "not yet approved"
// (returns nil, nil so the caller keeps polling), 404 means access was denied,
// and 200 returns the claimed session.
func (a *AuthClient) ClaimCliSession(ctx context.Context) (*ClaimCliSessionResponse, error) {
	if a.verificationToken.Token == "" || time.Now().Unix() > a.verificationToken.Expires {
		return nil, errors.New("session expired")
	}

	reqURL, err := url.Parse(a.baseURL + claimSessionEndpoint)
	if err != nil {
		return nil, err
	}

	params := url.Values{}
	params.Add("t", a.verificationToken.Token)
	reqURL.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(ctx, "POST", reqURL.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.client.Do(req)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return nil, errors.New("access denied")
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		// Not yet approved
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected response claiming session (HTTP %d)", resp.StatusCode)
	}

	session := &ClaimCliSessionResponse{}
	if err := json.NewDecoder(resp.Body).Decode(session); err != nil {
		return nil, err
	}
	// A 200 does not guarantee a usable body: JSON decoding leaves any absent field
	// at its zero value (Go struct fields aren't "required"), so a blank/partial
	// response would otherwise persist a broken, tokenless user. Validate the
	// essentials — a session token, and a user identity to key the config by —
	// before returning.
	if session.Session.SessionToken == "" {
		return nil, errors.New("server returned a session without a token")
	}
	if session.User.Id == "" && session.User.Email == "" {
		return nil, errors.New("server returned a session without a user identity")
	}

	return session, nil
}

func (a *AuthClient) Deauthenticate(ctx context.Context, projectName, token string) error {
	reqURL, err := url.Parse(a.baseURL + revokeKeyEndpoint)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, "DELETE", reqURL.String(), nil)
	req.Header = authutil.NewHeaderWithToken(token)
	if err != nil {
		return err
	}

	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return errors.New("access denied")
	}
	return cliConfig.RemoveProject(projectName)
}

func NewAuthClient(client *http.Client, baseURL string) *AuthClient {
	a := &AuthClient{
		client:  client,
		baseURL: baseURL,
	}
	return a
}

func initAuth(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	authClient = *NewAuthClient(&http.Client{}, serverURL)
	return nil, nil
}

// handleAuth is `lk cloud auth`: it signs a user in, or out with --revoke.
// Only an explicit --legacy-auth (or LIVEKIT_LEGACY_AUTH) runs the API-key
// flow instead, which claims a key or revokes one: the other reasons for
// API-key mode (see resolveAuthMode), such as nobody being signed in yet,
// are no reason to claim a key here.
func handleAuth(ctx context.Context, cmd *cli.Command) error {
	legacy := legacyAuthForced(cmd)
	if revoke {
		if !legacy {
			// Before LiveKit CLI 3, --revoke revoked a project's API key.
			if conf := authConfig(); !hasSignedInUser(conf) {
				if len(conf.Projects) > 0 {
					return errors.New("nobody is signed in, so there is no session to revoke. To revoke a project's API key, run `lk cloud auth --revoke --legacy-auth`")
				}
				return errors.New("nobody is signed in, so there is no session to revoke")
			}
			return revokeUserSession(ctx, cmd)
		}
		if _, err := loadProjectConfig(ctx, cmd); err != nil {
			return err
		}
		token, err := requireToken(ctx, cmd)
		if err != nil {
			return err
		}
		return authClient.Deauthenticate(ctx, project.Name, token)
	}
	if legacy {
		return tryAuthIfNeeded(ctx, cmd)
	}
	return signInUser(ctx, cmd, cmd.String("project"))
}

func requireToken(ctx context.Context, cmd *cli.Command) (string, error) {
	if project == nil {
		var err error
		project, err = loadProjectDetails(cmd)
		if err != nil {
			return "", err
		}
	}

	// construct a token from the chosen project, using the hashed secret as the identity
	// as a means of preventing any old token generated with this key/secret pair from
	// deleting it
	hash, err := util.HashString(project.APISecret)
	if err != nil {
		return "", err
	}
	at := auth.NewAccessToken(project.APIKey, project.APISecret).SetIdentity(hash)
	token, err := at.ToJWT()
	if err != nil {
		return "", err
	}

	return token, nil
}

func tryAuthIfNeeded(ctx context.Context, cmd *cli.Command) error {
	if _, err := loadProjectConfig(ctx, cmd); err != nil {
		return err
	}

	if SkipPrompts(cmd) {
		return errors.New("run `lk cloud auth --legacy-auth` in an interactive terminal, add project credentials manually, or set required credentials via command line arguments or environment variables")
	}

	// get devicename
	if err := huh.NewForm(huh.NewGroup(huh.NewInput().
		Title("What is the name of this device?").
		Prompt("").
		Value(&cliConfig.DeviceName).
		WithTheme(util.FormTheme()))).
		Run(); err != nil {
		return err
	}

	// remember device name for next time
	if err := cliConfig.PersistIfNeeded(); err != nil {
		return err
	}
	out.Statusf("Device [%s]", util.Accented(cliConfig.DeviceName))

	// request token
	out.Status("Requesting verification token...")
	token, err := authClient.GetVerificationToken(cliConfig.DeviceName)
	if err != nil {
		return err
	}

	authURL, err := generateConfirmURL(confirmAuthEndpoint, token.Token)
	if err != nil {
		return err
	}

	// poll for keys
	out.Statusf("Please confirm access by visiting:\n\n   %s\n", authURL.String())
	if !cmd.Bool("no-browser") {
		_ = openBrowser(authURL.String())
	}

	var ak *ClaimAccessKeyResponse
	err = out.Await(
		"Awaiting confirmation...",
		ctx,
		func(ctx context.Context) error {
			var pollErr error
			ak, pollErr = pollClaim(ctx, cmd)
			return pollErr
		},
	)
	if err != nil {
		return err
	}

	if ak == nil {
		return errors.New("operation cancelled")
	}

	out.Statusf("Authenticated project [%s]", util.Accented(ak.ProjectName))

	// if other authed projects, ask if this should be the default project
	isDefault := len(cliConfig.Projects) == 0
	if !isDefault {
		if err := huh.NewForm(huh.NewGroup(util.Confirm().
			Title("Make this project default?").
			Value(&isDefault).
			WithTheme(util.FormTheme()))).
			Run(); err != nil {
			return err
		}
	}

	// make sure name is unique
	name, err := util.URLSafeName(ak.URL)
	if err != nil {
		return err
	}
	if cliConfig.ProjectExists(name) {
		if err := huh.NewInput().
			Title("Choose a different alias").
			Description(fmt.Sprintf("You've already authenticated a project with the alias %q.", name)).
			Prompt("").
			Value(&name).
			Validate(func(s string) error {
				if cliConfig.ProjectExists(s) {
					return errors.New("project name already exists")
				}
				return nil
			}).
			WithTheme(util.FormTheme()).
			Run(); err != nil {
			return err
		}
	}

	// persist to config file
	cliConfig.Projects = append(cliConfig.Projects, config.ProjectConfig{
		Name:      name,
		ProjectId: ak.ProjectId,
		APIKey:    ak.Key,
		APISecret: ak.Secret,
		URL:       ak.URL,
	})

	if isDefault {
		cliConfig.DefaultProject = name
	}
	if err = cliConfig.PersistIfNeeded(); err != nil {
		return err
	}

	return err
}

func generateConfirmURL(endpoint, token string) (*url.URL, error) {
	base, err := url.Parse(dashboardURL + endpoint)
	if err != nil {
		return nil, err
	}

	params := url.Values{}
	params.Add("t", token)
	base.RawQuery = params.Encode()
	return base, nil
}

func pollClaim(ctx context.Context, _ *cli.Command) (*ClaimAccessKeyResponse, error) {
	claim := make(chan *ClaimAccessKeyResponse)
	cancel := make(chan error)

	// every <interval> seconds, poll
	go func() {
		for {
			time.Sleep(time.Duration(interval) * time.Second)
			ak, err := authClient.ClaimCliKey(ctx)
			if err != nil {
				cancel <- err
				return
			}
			if ak != nil {
				claim <- ak
			}
		}
	}()

	select {
	case <-time.After(time.Duration(timeout) * time.Second):
		return nil, errors.New("session claim timed out")
	case err := <-cancel:
		return nil, err
	case accessKey := <-claim:
		return accessKey, nil
	}
}

// deviceName returns the name this device signs in as. In a terminal it asks,
// offering the saved name or else the hostname; otherwise it uses that
// default without asking, so that a script or a coding agent can start a
// sign-in for a person to approve.
func deviceName(cmd *cli.Command, conf *config.CLIConfig) (string, error) {
	name := conf.DeviceName
	if name == "" {
		name, _ = os.Hostname()
	}
	if SkipPrompts(cmd) {
		return cmp.Or(name, "lk"), nil
	}
	if err := huh.NewForm(huh.NewGroup(huh.NewInput().
		Title("What is the name of this device?").
		Prompt("").
		Value(&name).
		WithTheme(util.FormTheme()))).
		Run(); err != nil {
		return "", err
	}
	return name, nil
}

// signInUser signs a user in to LiveKit Cloud: it requests a verification
// token, prints (and tries to open) the page where a person approves the
// sign-in, waits for the session, and saves it as a config.UserConfig, with
// the user's projects and workspaces. defaultProject, if not empty, becomes
// the default project (see setSignInDefaultProject).
//
// It needs no terminal: without one it asks nothing, and the person opens
// the printed link wherever they have a browser.
func signInUser(ctx context.Context, cmd *cli.Command, defaultProject string) error {
	if _, err := loadProjectConfig(ctx, cmd); err != nil {
		return err
	}
	authClient = *NewAuthClient(&http.Client{}, serverURL)

	name, err := deviceName(cmd, cliConfig)
	if err != nil {
		return err
	}
	// remember device name for next time
	cliConfig.DeviceName = name
	if err := cliConfig.PersistIfNeeded(); err != nil {
		return err
	}
	out.Statusf("Device [%s]", util.Accented(cliConfig.DeviceName))

	// request token (shared with the API-key flow)
	out.Status("Requesting verification token...")
	token, err := authClient.GetVerificationToken(cliConfig.DeviceName)
	if err != nil {
		return err
	}

	authURL, err := generateConfirmURL(confirmUserAuthEndpoint, token.Token)
	if err != nil {
		return err
	}

	// poll for the session
	out.Statusf("Please confirm access by visiting:\n\n   %s\n", authURL.String())
	if !cmd.Bool("no-browser") {
		_ = openBrowser(authURL.String())
	}

	var session *ClaimCliSessionResponse
	err = out.Await(
		"Awaiting confirmation...",
		ctx,
		func(ctx context.Context) error {
			var pollErr error
			session, pollErr = pollSessionClaim(ctx)
			return pollErr
		},
	)
	if err != nil {
		return err
	}

	if session == nil {
		return errors.New("operation cancelled")
	}

	user := config.UserConfig{
		Id:            session.User.Id,
		Name:          session.User.Name,
		Email:         session.User.Email,
		SessionToken:  session.Session.SessionToken,
		SessionExpiry: session.Session.Expires,
		APIURL:        publicAPIURL,
	}

	label := user.Email
	if label == "" {
		label = user.Id
	}
	out.Statusf("Authenticated as %s", util.Accented(label))

	// key used to reference this user as the default (id preferred, email fallback)
	userKey := user.Id
	if userKey == "" {
		userKey = user.Email
	}

	// Store the session. Re-authenticating as the same person (matched by id or
	// email) against the same Public API replaces the existing entry wholesale
	// rather than adding a duplicate; the same person on a different API (e.g.
	// staging vs production) is stored separately.
	wasFirstUser := len(cliConfig.Users) == 0
	stored, replaced := cliConfig.UpsertUser(user)
	var keptDefault string
	if !replaced {
		// New user: the first one becomes the default automatically, and
		// --yes makes any new one the default. Otherwise lk asks. A run that
		// can't ask leaves the default alone and says so: who later commands
		// run as isn't changed without being asked for.
		isDefault := wasFirstUser || cmd.Bool("yes")
		if !isDefault && !SkipPrompts(cmd) {
			if err := huh.NewForm(huh.NewGroup(util.Confirm().
				Title("Make this the default user?").
				Value(&isDefault).
				WithTheme(util.FormTheme()))).
				Run(); err != nil {
				return err
			}
		} else if !isDefault && !isDefaultUser(cliConfig, stored) {
			keptDefault = cliConfig.DefaultUser
		}
		if isDefault {
			cliConfig.DefaultUser = userKey
		}
	}

	// ensure a default is always set
	if cliConfig.DefaultUser == "" {
		cliConfig.DefaultUser = userKey
		keptDefault = ""
	}

	// Signing in is the choice to use the account: it ends an earlier choice
	// to keep using API keys (see resolveAuthMode).
	cliConfig.AuthMode = ""

	// Populate the per-user project cache immediately from the Public API so that
	// `--project` can resolve project names/ids offline. Best-effort: a failure
	// here does not fail sign-in (the cache can be refreshed later).
	if projects, ferr := fetchUserProjects(ctx, stored.SessionToken); ferr != nil {
		out.Warnf("Signed in, but couldn't fetch your projects (%v); run `lk project list` to retry", ferr)
	} else {
		stored.Projects = projectCacheEntries(projects)
		stored.ProjectsFetchedAt = time.Now().Unix()
		out.Statusf("Cached %d project(s)", len(projects))
	}

	// Likewise cache the user's workspaces so `--workspace` resolves names offline.
	if workspaces, ferr := fetchUserWorkspaces(ctx, stored.SessionToken); ferr != nil {
		out.Warnf("Signed in, but couldn't fetch your workspaces (%v); they'll be fetched on demand", ferr)
	} else {
		stored.Workspaces = workspaces
		stored.WorkspacesFetchedAt = time.Now().Unix()
		out.Statusf("Cached %d workspace(s)", len(workspaces))
	}

	// The session is saved before the default project is settled, so that a
	// failure there doesn't lose the sign-in.
	if err := cliConfig.PersistIfNeeded(); err != nil {
		return err
	}
	if len(cliConfig.Projects) > 0 {
		out.Status("The API keys saved in the CLI config are kept: lk still uses them to run your agents locally.")
	}
	if on, _ := legacyAuthFromEnv(); on {
		out.Warnf("%s is set, so commands still use API keys: unset it to run them as %s.", legacyAuthEnv, label)
	}
	if keptDefault != "" {
		out.Statusf("The default user is still %s. Pass %s to run a command as %s. To make a new sign-in the default without being asked, pass --yes.",
			util.Accented(defaultUserLabel(cliConfig)), util.Accented("--user "+label), label)
	}
	// The default project is the one the default user's commands act on, so
	// a sign-in that didn't become the default leaves it alone.
	if !isDefaultUser(cliConfig, stored) {
		if defaultProject != "" {
			out.Warnf("--project %s wasn't made the default project: %s isn't the default user. Pass --project with --user to each command instead.", defaultProject, label)
		}
		return nil
	}
	return setSignInDefaultProject(cmd, cliConfig, stored, defaultProject)
}

// isDefaultUser reports whether u is the person the CLI config names as its
// default user (by ID or email, on any Public API).
func isDefaultUser(conf *config.CLIConfig, u *config.UserConfig) bool {
	return conf.DefaultUser != "" &&
		(u.Id == conf.DefaultUser || (u.Email != "" && strings.EqualFold(u.Email, conf.DefaultUser)))
}

// defaultUserLabel names the default user for a message: their email when a
// signed-in user matches, else what the config holds.
func defaultUserLabel(conf *config.CLIConfig) string {
	if users := conf.FindUsers(conf.DefaultUser); len(users) > 0 {
		return userLabel(users[0])
	}
	return conf.DefaultUser
}

// setSignInDefaultProject settles the default project after user signs in:
//
//   - ref (from `lk cloud auth --project`), when given, is made the default,
//     and is an error if it isn't one of the user's projects;
//   - a default that is already one of the user's projects is kept;
//   - the user's only project becomes the default;
//   - with several, a terminal asks which, and may be answered with none.
//     A run that can't ask sets none, and says how to: it accepts
//     confirmations, but doesn't make a choice for the user.
func setSignInDefaultProject(cmd *cli.Command, conf *config.CLIConfig, user *config.UserConfig, ref string) error {
	set := func(p *config.UserProjectConfig) error {
		setDefaultProjectEntry(conf, p)
		if err := conf.PersistIfNeeded(); err != nil {
			return err
		}
		out.Statusf("Default project set to [%s]", util.Accented(cmp.Or(p.Name, p.ProjectId)))
		return nil
	}
	if ref != "" {
		p := matchProjectRef(conf, user, ref)
		if p == nil {
			return fmt.Errorf("signed in, but --project %s isn't one of %s's projects, so the default project wasn't set; see `lk project list`, then `lk project set-default`", ref, userLabel(user))
		}
		return set(p)
	}
	if conf.DefaultProject != "" && matchDefaultProject(conf, user) != nil {
		return nil
	}
	switch {
	case len(user.Projects) == 0:
		return nil
	case len(user.Projects) == 1:
		return set(&user.Projects[0])
	case SkipPrompts(cmd):
		out.Statusf("No default project is set. Set one with %s, or pass --project to each command.", util.Accented("lk project set-default PROJECT"))
		return nil
	}
	const none = ""
	selected := none
	options := []huh.Option[string]{huh.NewOption("No default: choose a project for each command", none)}
	for _, p := range user.Projects {
		label := cmp.Or(p.Name, p.ProjectId)
		if p.Subdomain != "" {
			label += " " + util.Dimmed(p.Subdomain)
		}
		options = append(options, huh.NewOption(label, p.ProjectId))
	}
	if err := huh.NewForm(huh.NewGroup(huh.NewSelect[string]().
		Title("Choose a default project").
		Description("Commands act on it unless you pass --project. Change it later with `lk project set-default`.").
		Options(options...).
		Value(&selected).
		WithTheme(util.FormTheme()))).
		Run(); err != nil {
		return err
	}
	if selected == none {
		return nil
	}
	return set(user.FindProject(selected))
}

func pollSessionClaim(ctx context.Context) (*ClaimCliSessionResponse, error) {
	claim := make(chan *ClaimCliSessionResponse)
	cancel := make(chan error)

	// every <interval> seconds, poll
	go func() {
		for {
			time.Sleep(time.Duration(interval) * time.Second)
			session, err := authClient.ClaimCliSession(ctx)
			if err != nil {
				cancel <- err
				return
			}
			if session != nil {
				claim <- session
			}
		}
	}()

	select {
	case <-time.After(time.Duration(timeout) * time.Second):
		return nil, errors.New("session claim timed out")
	case err := <-cancel:
		return nil, err
	case session := <-claim:
		return session, nil
	}
}
