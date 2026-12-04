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
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/urfave/cli/v3"

	livekitcli "github.com/livekit/livekit-cli/v2"
	"github.com/livekit/livekit-cli/v2/pkg/config"
	"github.com/livekit/livekit-cli/v2/pkg/public"
	"github.com/livekit/livekit-cli/v2/pkg/util"
)

// legacyAuthEnv selects API-key auth for every command run with it set, as
// --legacy-auth does for one. A CI job or a shell profile sets it once, so it
// keeps using API keys when signing in becomes the default. An explicit
// --user-auth still wins over it.
const legacyAuthEnv = "LIVEKIT_LEGACY_AUTH"

// authDecision is how a command authenticates, and why.
type authDecision struct {
	// userAuth is true for a signed-in user's session, false for API keys.
	userAuth bool
	// explicit is true when the user chose the mode, with a flag or
	// legacyAuthEnv, rather than getting the default.
	explicit bool
	// reason names what decided the mode, for --verbose.
	reason string
}

// resolveAuthMode decides how cmd authenticates. It is the one place the
// mode is decided: userAuthEnabled and legacyAuthForced only read it. The
// first match wins:
//
//  1. --legacy-auth
//  2. --user-auth (the two flags together are a usage error)
//  3. LIVEKIT_LEGACY_AUTH
//  4. the default: API keys while userAuthIsDefault is false
//
// API-key credentials (--api-key/--api-secret/--url, or their LIVEKIT_* env
// equivalents) don't switch modes, since most users have those set in their
// shell and would otherwise be silently put on the API-key path.
func resolveAuthMode(cmd *cli.Command) authDecision {
	return decideAuthMode(cmd, userAuthIsDefault)
}

// decideAuthMode is resolveAuthMode with userAuthDefault as the default
// mode, so tests cover both the current default and 3.0's.
func decideAuthMode(cmd *cli.Command, userAuthDefault bool) authDecision {
	switch {
	case cmd.Bool("legacy-auth"):
		return authDecision{explicit: true, reason: "--legacy-auth"}
	case cmd.Bool("user-auth"):
		return authDecision{userAuth: true, explicit: true, reason: "--user-auth"}
	}
	if on, err := legacyAuthFromEnv(); on && err == nil {
		return authDecision{explicit: true, reason: legacyAuthEnv}
	}
	return authDecision{userAuth: userAuthDefault, reason: "default"}
}

// legacyAuthFromEnv reads legacyAuthEnv: unset or empty is false, otherwise it
// must parse as a boolean (1, true, 0, false, ...).
func legacyAuthFromEnv() (bool, error) {
	v := strings.TrimSpace(os.Getenv(legacyAuthEnv))
	if v == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s=%q: set it to true or false", legacyAuthEnv, v)
	}
	return on, nil
}

// userAuthEnabled reports whether the command runs with a signed-in user's
// session (user auth) rather than API keys. See resolveAuthMode.
func userAuthEnabled(cmd *cli.Command) bool {
	return resolveAuthMode(cmd).userAuth
}

// legacyAuthForced reports whether the user explicitly chose API-key auth,
// with --legacy-auth or LIVEKIT_LEGACY_AUTH. See resolveAuthMode.
func legacyAuthForced(cmd *cli.Command) bool {
	d := resolveAuthMode(cmd)
	return !d.userAuth && d.explicit
}

// userAuthIsDefault reports whether user-based (session) auth is the default
// auth mode. It is false during the experimental phase, where user auth is
// strictly opt-in via --user-auth. Flip it to true when user auth
// becomes the default (phase 2): at that point `lk cloud auth` signs a user in
// by default and the upgrade nudge below becomes correct to show.
const userAuthIsDefault = false

// maybeShowUpgradeNotice nudges users who haven't adopted user-based auth to run
// `lk cloud auth`. It prints once per invocation to stderr (never stdout, so it
// can't corrupt piped data), is suppressed by --quiet, and is skipped for `cloud`
// commands (where it would be redundant), when a session already exists, and
// when the user explicitly opted into legacy auth (--legacy-auth) — they've
// made their choice, so don't nag them.
//
// It is dormant while user auth is experimental: nudging every API-key user to a
// mode that's opt-in (and that most commands don't yet support) would be noise,
// and the message would be wrong — today it takes `lk cloud auth --user-auth`.
// The userAuthIsDefault gate turns it on once that command form is the default.
func maybeShowUpgradeNotice(cmd *cli.Command, conf *config.CLIConfig) {
	if !userAuthIsDefault {
		return
	}
	if conf == nil || len(conf.Users) > 0 {
		return
	}
	if cmd.Args().First() == "cloud" || legacyAuthForced(cmd) {
		return
	}
	out.Statusf("Tip: run %s to upgrade to LiveKit's account-based API — richer access control and audit logging.", util.Accented("lk cloud auth"))
}

// userAuthGate refuses a command that only supports API-key auth when
// the user requested experimental user-based auth. User auth routes through the
// Public API, which does not yet implement most operations; rather than
// silently fall back to API-key auth — a different security model than the user
// asked for — we fail clearly. Command paths that DO support user auth branch on
// userAuthEnabled before reaching this gate.
func userAuthGate(cmd *cli.Command) error {
	if userAuthEnabled(cmd) {
		return errors.New("this command is not yet available under --user-auth (user-based auth); re-run without it to use API-key authentication")
	}
	return nil
}

// devUnderUserAuthGate refuses --dev under --user-auth. --dev asks for the
// local dev server's API key, which no user-auth path reads, so lk would
// otherwise act on the session's cloud project instead of the dev server.
func devUnderUserAuthGate(cmd *cli.Command) error {
	if userAuthEnabled(cmd) && cmd.Bool("dev") {
		return errors.New("--dev can't be combined with --user-auth; remove --user-auth or drop --dev")
	}
	return nil
}

// authModeFlags declares, for a dual-mode command, which flags are valid only in
// one auth mode. It lets a command reject cross-mode misuse up front with a clear
// message instead of silently ignoring a flag the active mode can't honor:
// legacyOnly flags need API-key (SDK) auth; userAuthOnly flags need
// --user-auth. (This is validated at the command level rather than via
// urfave MutuallyExclusiveFlags because the auth selector is a root flag and the
// rule is conditional on the resolved mode, not a pairwise exclusion.)
type authModeFlags struct {
	legacyOnly   []string
	userAuthOnly []string
}

// validate returns an error if any flag set on cmd belongs to the other auth mode.
func (a authModeFlags) validate(cmd *cli.Command) error {
	if userAuthEnabled(cmd) {
		for _, name := range a.legacyOnly {
			if cmd.IsSet(name) {
				return fmt.Errorf("--%s is not supported with --user-auth", name)
			}
		}
		return nil
	}
	for _, name := range a.userAuthOnly {
		if cmd.IsSet(name) {
			return fmt.Errorf("--%s is only supported with --user-auth", name)
		}
	}
	return nil
}

// requireUserAuth is the inverse gate: it refuses commands that only
// exist in user-based auth mode when --user-auth is not set. The
// Public API operations (e.g. ProjectService create/update/delete) have no
// API-key/SDK equivalent, so they are available only in that mode.
func requireUserAuth(cmd *cli.Command) error {
	if !userAuthEnabled(cmd) {
		return errors.New("this command is only available under --user-auth (user-based auth)")
	}
	return nil
}

// requireExperimentalUnlessUserAuth is the Before of a command whose API-key
// implementation is experimental and deprecated but whose user-auth one is
// not: it requires --experimental unless the command runs under --user-auth.
// The error leads with --user-auth, the path to take.
func requireExperimentalUnlessUserAuth(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	if !userAuthEnabled(cmd) && !cmd.Bool("experimental") {
		return ctx, errors.New("--user-auth is required (or --experimental for the deprecated API-key path)")
	}
	return ctx, nil
}

// userAuthOnly is the Metadata of a command that exists only under
// --user-auth. Such commands are also declared Hidden; setUserAuthHidden
// reveals them in help and completion once a user has signed in.
var userAuthOnly = map[string]any{userAuthOnlyKey: true}

const userAuthOnlyKey = "userAuthOnly"

// userAuthUnlisted is the Metadata of a userAuthOnly command that stays out of
// help and completion even after a user signs in. It still runs when typed,
// but nothing advertises it, so a coding agent reading --help doesn't reach
// for it. Use it for a command group that isn't generally available yet.
var userAuthUnlisted = map[string]any{userAuthOnlyKey: true, unlistedKey: true}

const unlistedKey = "unlisted"

// userAuthOnlyFlags holds the Hidden fields of the flags registered with
// userAuthOnlyFlag (flags have no Metadata to mark them with).
var userAuthOnlyFlags []*bool

// userAuthOnlyFlag registers f, a Hidden flag that only applies under
// --user-auth, to be revealed along with the userAuthOnly commands.
func userAuthOnlyFlag[T, C any, VC cli.ValueCreator[T, C]](f *cli.FlagBase[T, C, VC]) *cli.FlagBase[T, C, VC] {
	userAuthOnlyFlags = append(userAuthOnlyFlags, &f.Hidden)
	return f
}

// hasSignedInUser reports whether any user has signed in with
// `lk cloud auth --user-auth`. An expired session still counts: the user is in
// the beta, and the commands themselves say how to sign in again.
func hasSignedInUser(conf *config.CLIConfig) bool {
	return conf != nil && len(conf.Users) > 0
}

// setUserAuthHidden hides or reveals the userAuthOnly commands under root and
// every userAuthOnlyFlag. Hidden only affects help and completion (hidden
// commands still run), so this is purely about discoverability: closed-beta
// users and their agents can find these commands without exposing them to
// everyone else.
func setUserAuthHidden(root *cli.Command, hidden bool) {
	var walk func(*cli.Command)
	walk = func(cmd *cli.Command) {
		for _, c := range cmd.Commands {
			if c.Metadata[userAuthOnlyKey] == true {
				c.Hidden = hidden || c.Metadata[unlistedKey] == true
			}
			walk(c)
		}
	}
	walk(root)
	for _, h := range userAuthOnlyFlags {
		*h = hidden
	}
}

// signInCommand is the command that signs a user in to the Public API this
// invocation targets. A bare `lk cloud auth` runs the API-key flow, so the hint
// must carry --user-auth, plus --public-api-url when the target isn't
// the default API (a session is only valid against the API that issued it).
func signInCommand() string {
	if config.SameAPIURL(publicAPIURL, public.DefaultBaseURL) {
		return "`lk cloud auth --user-auth`"
	}
	return fmt.Sprintf("`lk cloud auth --user-auth --public-api-url %s`", publicAPIURL)
}

// cloudAPIError annotates Public API failures with actionable hints. An expired
// or missing session suggests re-auth; a permission denial explains that the
// signed-in account/session lacks access and points at the API-key escape hatch
// (rather than silently falling back to API-key "admin" access): re-running
// without --user-auth. A refused request lists the fields that are wrong, one
// per line, when the API named them. A refusal because the project's user data
// recording is off, such as every eval command's, says where an admin turns it
// on. Other errors pass through unchanged.
func cloudAPIError(err error) error {
	if violations := public.FieldViolations(err); len(violations) > 0 {
		var lines strings.Builder
		for _, v := range violations {
			fmt.Fprintf(&lines, "\n  %s: %s", v.Field, v.Description)
		}
		return fmt.Errorf("%w%s", err, lines.String())
	}
	if dashboardURL, ok := public.ObservabilityDisabled(err); ok {
		return fmt.Errorf("%w. %s", err, turnOnRecordingHint(dashboardURL))
	}
	switch {
	case public.IsUnauthenticated(err):
		return fmt.Errorf("%w (run %s to sign in again)", err, signInCommand())
	case public.IsPermissionDenied(err):
		return fmt.Errorf("%w — your account doesn't have access to this project or action. "+
			"To act with API-key credentials instead, re-run without `--user-auth`", err)
	default:
		return err
	}
}

// cloudOnlyAPIError is cloudAPIError for a command that has no API-key
// implementation: a permission denial says the account lacks access, without
// pointing at an API-key path that doesn't exist for it.
func cloudOnlyAPIError(err error) error {
	if public.IsPermissionDenied(err) && len(public.FieldViolations(err)) == 0 {
		return fmt.Errorf("%w — your account doesn't have access to this project or action", err)
	}
	return cloudAPIError(err)
}

// requireUserSession loads the CLI config and resolves the signed-in user with
// a valid (unexpired) session, for commands running under --user-auth:
// the --user flag if given, otherwise the default user (see resolveSessionUser).
// The returned *CLIConfig is the same instance the user was read from, so
// callers may cache data on it (e.g. via SetUserProjects) and persist.
func requireUserSession(cmd *cli.Command) (*config.CLIConfig, *config.UserConfig, error) {
	conf, err := config.LoadOrCreate()
	if err != nil {
		return nil, nil, err
	}
	var userRef string
	apiURLSet := false
	if cmd != nil {
		userRef = cmd.String("user")
		apiURLSet = cmd.IsSet("public-api-url")
	}
	user, err := resolveSessionUser(conf, userRef, apiURLSet)
	if err != nil {
		return nil, nil, err
	}
	if !user.SessionValid() {
		return nil, nil, fmt.Errorf("session for %s has expired (run %s to sign in again)", userLabel(user), signInCommand())
	}
	announceUser(user)
	return conf, user, nil
}

// signedInToSeveralAPIs is the error for a user, named by ref, who is signed in
// to more than one Public API (matches) when no --public-api-url picks one.
func signedInToSeveralAPIs(ref string, matches []*config.UserConfig) error {
	apis := make([]string, len(matches))
	for i, u := range matches {
		apis[i] = cmp.Or(u.APIURL, public.DefaultBaseURL)
	}
	return fmt.Errorf("user %q is signed in to multiple APIs (%s); pass --public-api-url to choose one",
		ref, strings.Join(apis, ", "))
}

// revokeUserSession signs a user out under --user-auth: the --user flag if
// given, otherwise the default user. It revokes their session on the Public
// API, then removes them from the CLI config. A 401 means the session is
// no longer valid, and an expired session isn't sent at all, so both still
// remove the user. Any other failure keeps the user, because the stored token
// is the only way to revoke the session, which stays valid until it expires.
func revokeUserSession(ctx context.Context, cmd *cli.Command) error {
	conf, err := config.LoadOrCreate()
	if err != nil {
		return err
	}
	userRef, apiURLSet := cmd.String("user"), cmd.IsSet("public-api-url")
	// Other commands act as the default user on the first API it is signed in
	// to. Signing out of one API would leave it the default on another, so
	// revoking asks which API, as an explicit --user does.
	if userRef == "" && !apiURLSet && conf.DefaultUser != "" {
		if matches := conf.FindUsers(conf.DefaultUser); len(matches) > 1 {
			return signedInToSeveralAPIs(conf.DefaultUser, matches)
		}
	}
	stored, err := resolveSessionUser(conf, userRef, apiURLSet)
	if err != nil {
		return err
	}
	// RemoveUser shifts the entries that stored points into.
	user := *stored
	label := util.Accented(userLabel(&user))
	announceUser(&user)

	if user.SessionValid() {
		client, err := publicClientForToken(user.SessionToken)
		if err != nil {
			return err
		}
		switch err := client.RevokeSessionToken(ctx); {
		case err == nil:
			out.Statusf("Signed out %s", label)
		case public.IsUnauthenticated(err):
			out.Statusf("Session for %s is no longer valid; signed out on this device", label)
		default:
			return fmt.Errorf("couldn't revoke the session for %s, which is still signed in: %w", userLabel(&user), err)
		}
	} else {
		out.Statusf("Session for %s had already expired; signed out on this device", label)
	}

	conf.RemoveUser(user)
	return conf.PersistIfNeeded()
}

// userAnnounced records that announceUser has printed, so a command that
// resolves the session more than once still prints the breadcrumb only once.
var userAnnounced bool

// envCredentialsUsed is set by commands that hand LIVEKIT_* credentials from
// the environment to what they run (agent runs, see resolveCredentials), so
// announceUser and ignoreEnvURL don't call them ignored. In those commands
// --url is where the agent connects, not a project selector, so
// resolveProjectRef doesn't require it to name one.
var envCredentialsUsed bool

// announceUser surfaces which signed-in user a command acts as — the user-auth
// counterpart of the "Using project" breadcrumb (stderr, suppressed by --quiet).
// The API is named when it isn't the default, e.g. for a staging sign-in. It
// also names the API key and secret in the environment, which the command
// ignores, since they don't switch modes (see resolveAuthMode). LIVEKIT_URL
// can pick the project, so resolveProjectRef says when it's ignored (see
// ignoreEnvURL).
func announceUser(user *config.UserConfig) {
	if userAnnounced || user == nil {
		return
	}
	userAnnounced = true
	if config.SameAPIURL(publicAPIURL, public.DefaultBaseURL) {
		out.Statusf("Using user [%s]", util.Accented(userLabel(user)))
	} else {
		out.Statusf("Using user [%s] on [%s]", util.Accented(userLabel(user)), util.Accented(publicAPIURL))
	}
	if envCredentialsUsed {
		return
	}
	var ignored []string
	for _, name := range []string{"LIVEKIT_API_KEY", "LIVEKIT_API_SECRET"} {
		if os.Getenv(name) != "" {
			ignored = append(ignored, name)
		}
	}
	if len(ignored) > 0 {
		out.Statusf("Ignoring %s from environment (--user-auth uses your session)", strings.Join(ignored, ", "))
	}
}

// resolveSessionUser picks the user to act as: the one named by userRef (the
// --user flag; an id or email) if given, otherwise the default user.
//
// Unless apiURLSet (--public-api-url or LIVEKIT_API_URL was given), the
// Public API is the one that user signed in to, and publicAPIURL is
// updated so later Public API clients (publicClientForToken) follow suit. A
// --user signed in to several APIs is ambiguous without an explicit URL.
//
// A session is only valid against the API that issued it, so the user must be
// signed in to the target API. When the default user isn't, the only user
// signed in there (if exactly one) is used instead; an explicit --user never
// falls back.
func resolveSessionUser(conf *config.CLIConfig, userRef string, apiURLSet bool) (*config.UserConfig, error) {
	explicit := userRef != ""
	if !explicit {
		userRef = conf.DefaultUser
	}
	if len(conf.Users) == 0 {
		return nil, fmt.Errorf("no user is signed in (run %s to sign in)", signInCommand())
	}

	if userRef != "" && !apiURLSet {
		matches := conf.FindUsers(userRef)
		switch {
		case len(matches) == 0 && explicit:
			return nil, fmt.Errorf("user %q is not signed in (run %s to sign in)", userRef, signInCommand())
		case len(matches) > 1 && explicit:
			return nil, signedInToSeveralAPIs(userRef, matches)
		case len(matches) > 0:
			// For the default user, an id is unique across APIs; an email
			// signed in to several resolves to the first entry.
			if matches[0].APIURL != "" {
				publicAPIURL = matches[0].APIURL
			}
		}
	}

	if userRef != "" {
		if u := conf.GetUser(userRef, publicAPIURL); u != nil {
			return u, nil
		}
		if explicit {
			return nil, fmt.Errorf("user %q is not signed in to %s (run %s to sign in)", userRef, publicAPIURL, signInCommand())
		}
	}
	users := conf.UsersForAPIURL(publicAPIURL)
	if len(users) == 1 {
		return users[0], nil
	}
	// Here userRef, if set, is the default user: an explicit --user returned
	// above.
	switch {
	case len(users) > 1:
		return nil, fmt.Errorf("%d users are signed in to %s and none is the default user; pass --user to pick one",
			len(users), publicAPIURL)
	case userRef != "":
		if elsewhere := conf.FindUsers(userRef); len(elsewhere) > 0 {
			return nil, fmt.Errorf("the default user %q is signed in to %s, not %s (run %s to sign in there)",
				userRef, cmp.Or(elsewhere[0].APIURL, public.DefaultBaseURL), publicAPIURL, signInCommand())
		}
		return nil, fmt.Errorf("the default user %q is not signed in to %s (run %s to sign in)", userRef, publicAPIURL, signInCommand())
	}
	return nil, fmt.Errorf("no user is signed in to %s (run %s to sign in)", publicAPIURL, signInCommand())
}

// apiClientInfo identifies this run on every Public API request: the CLI, its
// version, the command, and any coding agent running it. The root Before hook
// sets it once the command is known.
var apiClientInfo = public.ClientInfo{Name: "cli", Version: livekitcli.Version}

// publicClientForToken builds a Public API client authenticated with the given
// session token, honoring --public-api-url.
func publicClientForToken(token string) (*public.Client, error) {
	return public.New(publicAPIURL, token, public.WithClientInfo(apiClientInfo))
}

// commandName is the command a run resolves to, without the root name or any
// arguments, such as "analytics session list".
func commandName(cmd *cli.Command) string {
	return strings.TrimPrefix(leafCommand(cmd).FullName(), cmd.Root().Name+" ")
}

// requireCloudClient is the entry point for the Public-API-only commands: it
// enforces --user-auth, then builds a client authenticated as the
// signed-in user. It returns the same *CLIConfig/*UserConfig the session was
// read from, so callers can resolve project refs and persist the cache.
func requireCloudClient(cmd *cli.Command) (*public.Client, *config.CLIConfig, *config.UserConfig, error) {
	if err := requireUserAuth(cmd); err != nil {
		return nil, nil, nil, err
	}
	return newCloudAPIClient(cmd)
}

// newCloudAPIClient builds a Public API client authenticated as the default
// user, honoring --public-api-url.
func newCloudAPIClient(cmd *cli.Command) (*public.Client, *config.CLIConfig, *config.UserConfig, error) {
	conf, user, err := requireUserSession(cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	client, err := publicClientForToken(user.SessionToken)
	if err != nil {
		return nil, nil, nil, err
	}
	return client, conf, user, nil
}

// fetchUserProjects lists the projects the given session can access, shaped for
// the per-user config cache (config.UserConfig.Projects).
func fetchUserProjects(ctx context.Context, sessionToken string) ([]config.UserProjectConfig, error) {
	client, err := publicClientForToken(sessionToken)
	if err != nil {
		return nil, err
	}
	projects, err := client.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	return projectCacheEntries(projects), nil
}

// refreshUserProjects re-fetches the signed-in user's projects from the Public
// API and updates the per-user cache in place, persisting quietly. Returns the
// fresh entries.
func refreshUserProjects(ctx context.Context, conf *config.CLIConfig, user *config.UserConfig) ([]config.UserProjectConfig, error) {
	entries, err := fetchUserProjects(ctx, user.SessionToken)
	if err != nil {
		return nil, err
	}
	user.Projects = entries
	user.ProjectsFetchedAt = time.Now().Unix()
	if err := conf.PersistQuietly(); err != nil {
		return nil, err
	}
	return entries, nil
}

// fetchUserWorkspaces lists the workspaces the given session can access, shaped
// for the per-user config cache (config.UserConfig.Workspaces).
func fetchUserWorkspaces(ctx context.Context, sessionToken string) ([]config.UserWorkspaceConfig, error) {
	client, err := publicClientForToken(sessionToken)
	if err != nil {
		return nil, err
	}
	workspaces, err := client.ListAllWorkspaces(ctx)
	if err != nil {
		return nil, err
	}
	return workspaceCacheEntries(workspaces), nil
}

// refreshUserWorkspaces re-fetches the signed-in user's workspaces and updates
// the per-user cache in place, persisting quietly. Mirrors refreshUserProjects.
func refreshUserWorkspaces(ctx context.Context, conf *config.CLIConfig, user *config.UserConfig) ([]config.UserWorkspaceConfig, error) {
	entries, err := fetchUserWorkspaces(ctx, user.SessionToken)
	if err != nil {
		return nil, err
	}
	user.Workspaces = entries
	user.WorkspacesFetchedAt = time.Now().Unix()
	if err := conf.PersistQuietly(); err != nil {
		return nil, err
	}
	return entries, nil
}

// resolveWorkspaceRef resolves a workspace reference (id, name, or alias) to a
// workspace id using the signed-in user's cached workspaces, refreshing on a
// miss and falling back to an interactive picker when no ref is given. Mirrors
// resolveProjectRef.
func resolveWorkspaceRef(ctx context.Context, cmd *cli.Command, conf *config.CLIConfig, user *config.UserConfig, ref string) (string, error) {
	if ref == "" {
		return pickUserWorkspace(ctx, cmd, conf, user)
	}
	if w := user.FindWorkspace(ref); w != nil {
		return w.WorkspaceId, nil
	}
	if _, err := refreshUserWorkspaces(ctx, conf, user); err != nil {
		return ref, nil
	}
	if w := user.FindWorkspace(ref); w != nil {
		return w.WorkspaceId, nil
	}
	return ref, nil
}

// pickUserWorkspace resolves a workspace id interactively when none was supplied,
// mirroring pickUserProject.
func pickUserWorkspace(ctx context.Context, cmd *cli.Command, conf *config.CLIConfig, user *config.UserConfig) (string, error) {
	entries := user.Workspaces
	if len(entries) == 0 {
		var err error
		if entries, err = refreshUserWorkspaces(ctx, conf, user); err != nil {
			return "", cloudAPIError(err)
		}
	}
	if len(entries) == 0 {
		return "", errors.New("no workspaces found for this account")
	}
	if SkipPrompts(cmd) {
		if len(entries) == 1 {
			return entries[0].WorkspaceId, nil
		}
		return "", errors.New("multiple workspaces available; specify one by id, name, or alias via --workspace")
	}

	selected := entries[0].WorkspaceId
	options := make([]huh.Option[string], 0, len(entries))
	for _, w := range entries {
		label := w.Name
		if w.Alias != "" && !strings.EqualFold(w.Alias, w.Name) {
			label = w.Name + " " + util.Dimmed(w.Alias)
		}
		options = append(options, huh.NewOption(label, w.WorkspaceId))
	}
	if err := huh.NewForm(
		huh.NewGroup(huh.NewSelect[string]().
			Title("Select a workspace to use for this action").
			Options(options...).
			Value(&selected).
			WithTheme(util.FormTheme()))).
		RunWithContext(ctx); err != nil {
		return "", fmt.Errorf("no workspace selected: %w", err)
	}
	return selected, nil
}

// resolveProjectRef resolves the project a user-auth command acts on to one of
// the signed-in user's projects, and returns its id. It is the one place that
// decides this under user auth, and it follows the order of resolveProject
// (the API-key resolver), so a command picks the same project in either mode:
//
//  1. positional, else --project: an id, name, or alias of one of the user's
//     projects, else the name of a project in the CLI config
//  2. --subdomain
//  3. --url or LIVEKIT_URL, when it's one of the user's projects or a LiveKit
//     Cloud project URL. Another URL, such as a local server or a tunnel,
//     names no project: from LIVEKIT_URL it's skipped, but from --url it's an
//     error, since the user asked for that server (except where --url only
//     says where an agent connects; see envCredentialsUsed)
//  4. livekit.toml in the working directory
//  5. the default project (see defaultUserProject)
//  6. the picker (see pickUserProject)
//
// A lookup that misses refreshes the user's project cache and tries again
// once. A ref from step 1 that still matches nothing is returned as is, taken
// to be a project id (the API rejects one that doesn't exist). Steps 2-4 name
// a project without the user naming it on this command line, so one the user
// can't access is an error rather than a reason to act on another project.
// Steps 2-5 announce the project; in step 1 the user named it, and in step 6
// they picked it.
func resolveProjectRef(ctx context.Context, cmd *cli.Command, conf *config.CLIConfig, user *config.UserConfig, positional string) (string, error) {
	ref := positional
	if ref == "" {
		ref = cmd.String("project")
	}
	if ref != "" {
		ignoreEnvURL()
		p, _ := findUserProject(ctx, conf, user, func() *config.UserProjectConfig {
			return matchProjectRef(conf, user, ref)
		})
		if p != nil {
			return p.ProjectId, nil
		}
		return ref, nil
	}

	if sub := cmd.String("subdomain"); sub != "" {
		ignoreEnvURL()
		return namedUserProject(ctx, conf, user, sourceSubdomain, "--subdomain "+sub, "", func() *config.UserProjectConfig {
			return findUserProjectBySubdomain(user, sub)
		})
	}

	if url, fromEnv := projectURLSetting(cmd); url != "" {
		from := "--url"
		if fromEnv {
			from = "LIVEKIT_URL"
			envURLUsed = true
		} else {
			ignoreEnvURL()
		}
		match := func() *config.UserProjectConfig { return findUserProjectByURL(user, url) }
		if _, sub := cloudProject(url); sub != "" {
			// A LiveKit Cloud URL names a project.
			return namedUserProject(ctx, conf, user, sourceFlag, from+" "+url, ", or --legacy-auth to use an API key for it", match)
		}
		// Another URL names a project only if it's one of the user's. A
		// miss refreshes the user's projects, which may be newer than the
		// cache, except for a loopback URL: that's a local server, never a
		// project, and is often set in the shell for every command. An
		// agent run looks its URL up itself (see envCredentialsUsed).
		p := match()
		if p == nil && !isLoopbackURL(url) && !envCredentialsUsed {
			var err error
			if p, err = findUserProject(ctx, conf, user, match); err != nil {
				return "", cloudAPIError(err)
			}
		}
		if p != nil {
			announceUserProject(p, sourceFlag)
			return p.ProjectId, nil
		}
		switch {
		case fromEnv:
			// Ambient, and often a local server: not this command's target.
			envURLUsed = false
			ignoreEnvURL()
		case !envCredentialsUsed:
			return "", fmt.Errorf("--url %s isn't one of %s's LiveKit Cloud projects; pass --project to choose one, or --legacy-auth to use an API key for that server", url, userLabel(user))
		}
	}

	// A livekit.toml that's there must name a project: one that can't be read,
	// or names none, is an error rather than a reason to act on the default
	// project.
	if exists, err := requireConfig(workingDir, tomlFilename); exists {
		path := filepath.Join(workingDir, tomlFilename)
		if err != nil {
			return "", fmt.Errorf("reading %s: %w", path, err)
		}
		if lkConfig == nil || lkConfig.Project == nil || lkConfig.Project.Subdomain == "" {
			return "", fmt.Errorf("%s names no project: set subdomain under [project], or pass --project", path)
		}
		sub := lkConfig.Project.Subdomain
		return namedUserProject(ctx, conf, user, sourceTOML, fmt.Sprintf("%s (subdomain %s)", tomlFilename, sub), "", func() *config.UserProjectConfig {
			return findUserProjectBySubdomain(user, sub)
		})
	}

	if id := useDefaultUserProject(ctx, conf, user); id != "" {
		return id, nil
	}
	return pickUserProject(ctx, cmd, conf, user)
}

// findUserProject returns the user's project that match finds, refreshing
// the user's project cache and trying again once when it finds none (the
// cache may predate the project). It returns the refresh's error, if any.
func findUserProject(ctx context.Context, conf *config.CLIConfig, user *config.UserConfig, match func() *config.UserProjectConfig) (*config.UserProjectConfig, error) {
	if p := match(); p != nil {
		return p, nil
	}
	if _, err := refreshUserProjects(ctx, conf, user); err != nil {
		return nil, err
	}
	return match(), nil
}

// namedUserProject is a step of resolveProjectRef that names a project, as
// what (e.g. "--subdomain foo"): the user's project that match finds,
// announced as coming from source, or an error when the user has none, which
// ends with alt, another way forward, if any.
func namedUserProject(ctx context.Context, conf *config.CLIConfig, user *config.UserConfig, source projectSource, what, alt string, match func() *config.UserProjectConfig) (string, error) {
	p, err := findUserProject(ctx, conf, user, match)
	if err != nil {
		return "", cloudAPIError(err)
	}
	if p == nil {
		return "", fmt.Errorf("%s names a project that isn't one of %s's; pass --project to choose one%s", what, userLabel(user), alt)
	}
	announceUserProject(p, source)
	return p.ProjectId, nil
}

// projectURLSetting returns the server URL set with the global --url or
// LIVEKIT_URL, if any, and whether LIVEKIT_URL set it (urlEnv tracks that,
// since an explicit --url can equal LIVEKIT_URL). It reads the root command,
// since a subcommand's own --url (such as a webhook's delivery URL) would
// otherwise shadow the global one. The flag's localhost default isn't a
// setting.
func projectURLSetting(cmd *cli.Command) (url string, fromEnv bool) {
	root := cmd.Root()
	if !root.IsSet("url") {
		return "", false
	}
	return root.String("url"), urlEnv.fromEnv
}

// isLoopbackURL reports whether rawURL's host is this machine: localhost, a
// loopback address, or the unspecified address a local server listens on.
func isLoopbackURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// envURLUsed records that LIVEKIT_URL picked this run's project, and
// envURLIgnored that ignoreEnvURL has said it was ignored.
var envURLUsed, envURLIgnored bool

// ignoreEnvURL says, once per run, that LIVEKIT_URL is set but doesn't pick
// the project: resolveProjectRef calls it where an earlier step wins, and
// where LIVEKIT_URL names no project. Agent runs pass it on to the agent, so
// it isn't ignored there.
func ignoreEnvURL() {
	if envURLIgnored || envURLUsed || envCredentialsUsed || os.Getenv("LIVEKIT_URL") == "" {
		return
	}
	envURLIgnored = true
	out.Status("Ignoring LIVEKIT_URL from environment")
}

// announceUserProject prints the "Using project" breadcrumb for one of the
// user's projects, resolved from source.
func announceUserProject(p *config.UserProjectConfig, source projectSource) {
	rp := &resolvedProject{project: &config.ProjectConfig{Name: cmp.Or(p.Name, p.ProjectId), ProjectId: p.ProjectId, URL: p.URL}, source: source}
	rp.announce()
}

// useDefaultUserProject returns the id of the user's default project (or "" if
// none applies), announcing it via the shared "Using project" breadcrumb.
func useDefaultUserProject(ctx context.Context, conf *config.CLIConfig, user *config.UserConfig) string {
	p := defaultUserProject(ctx, conf, user)
	if p == nil {
		return ""
	}
	announceUserProject(p, sourceDefault)
	return p.ProjectId
}

// defaultUserProject resolves the configured default_project to one of the
// signed-in user's projects, refreshing the cache once on a miss. It returns nil
// (with a warning) when a default is set but the user can't access it, so the
// caller falls back to the picker rather than failing every command.
func defaultUserProject(ctx context.Context, conf *config.CLIConfig, user *config.UserConfig) *config.UserProjectConfig {
	if conf.DefaultProject == "" {
		return nil
	}
	if p, err := findUserProject(ctx, conf, user, func() *config.UserProjectConfig {
		return matchDefaultProject(conf, user)
	}); p != nil && err == nil {
		return p
	}
	out.Warnf("Default project %q is not accessible as %s; ignoring it", conf.DefaultProject, userLabel(user))
	return nil
}

// matchDefaultProject maps default_project onto the user's cached projects.
// default_project names an API-key project entry (set by `lk cloud auth` or
// `lk project set-default`), which is matched by its project id, then by the
// subdomain of its URL (see userProjectForEntry). With no such entry,
// default_project is treated as a project reference (id, name, or alias) in
// its own right.
func matchDefaultProject(conf *config.CLIConfig, user *config.UserConfig) *config.UserProjectConfig {
	ref := conf.DefaultProject
	if lp := findConfigProject(conf, ref); lp != nil {
		return userProjectForEntry(user, lp)
	}
	return user.FindProject(ref)
}

// matchProjectRef maps a project ref given on the command line onto the
// user's cached projects: an id, name, or alias of one of them, else the name
// of an API-key project in the CLI config (see userProjectForEntry), so a
// project name that worked with API keys keeps working under user auth.
func matchProjectRef(conf *config.CLIConfig, user *config.UserConfig, ref string) *config.UserProjectConfig {
	if p := user.FindProject(ref); p != nil {
		return p
	}
	if lp := findConfigProject(conf, ref); lp != nil {
		return userProjectForEntry(user, lp)
	}
	return nil
}

// findConfigProject returns the API-key project in the CLI config named name,
// or nil.
func findConfigProject(conf *config.CLIConfig, name string) *config.ProjectConfig {
	for i := range conf.Projects {
		if conf.Projects[i].Name == name {
			return &conf.Projects[i]
		}
	}
	return nil
}

// userProjectForEntry returns the user's project that API-key project entry
// lp is for: matched by its project id, else by its URL (see
// findUserProjectByURL), so an entry for a self-hosted server never maps to a
// LiveKit Cloud project that shares its first hostname label. It returns nil
// when the user has no access to that project, rather than a same-named
// project of theirs.
func userProjectForEntry(user *config.UserConfig, lp *config.ProjectConfig) *config.UserProjectConfig {
	if lp.ProjectId != "" {
		// By ID alone: FindProject would also take it for a name or alias.
		for i := range user.Projects {
			if user.Projects[i].ProjectId == lp.ProjectId {
				return &user.Projects[i]
			}
		}
		return nil
	}
	if lp.URL == "" {
		return nil
	}
	return findUserProjectByURL(user, lp.URL)
}

// findUserProjectBySubdomain returns the user's cached project whose
// subdomain is sub, or nil.
func findUserProjectBySubdomain(user *config.UserConfig, sub string) *config.UserProjectConfig {
	for i := range user.Projects {
		p := &user.Projects[i]
		if strings.EqualFold(p.Subdomain, sub) || (p.URL != "" && strings.EqualFold(util.ExtractSubdomain(p.URL), sub)) {
			return p
		}
	}
	return nil
}

// findUserProjectByURL returns the user's cached project at url, or nil: the
// one whose URL it is, else, for a LiveKit Cloud URL, the one with its
// subdomain in the same Cloud (production or staging; see userProjectCloud),
// so a staging URL never picks a production project of the same subdomain.
func findUserProjectByURL(user *config.UserConfig, url string) *config.UserProjectConfig {
	for i := range user.Projects {
		if p := &user.Projects[i]; p.URL != "" && sameProjectURL(p.URL, url) {
			return p
		}
	}
	cloud, sub := cloudProject(url)
	if sub == "" {
		return nil
	}
	for i := range user.Projects {
		p := &user.Projects[i]
		if userProjectCloud(user, p) != cloud {
			continue
		}
		if strings.EqualFold(p.Subdomain, sub) || (p.URL != "" && strings.EqualFold(util.ExtractSubdomain(p.URL), sub)) {
			return p
		}
	}
	return nil
}

// userProjectCloud returns the console host of the LiveKit Cloud that one of
// the user's projects is in (see cloudProject): from its URL when that's a
// Cloud URL, else from the API the user signed in to.
func userProjectCloud(user *config.UserConfig, p *config.UserProjectConfig) string {
	if cloud, _ := cloudProject(p.URL); cloud != "" {
		return cloud
	}
	if strings.Contains(cmp.Or(user.APIURL, public.DefaultBaseURL), ".staging.") {
		return "cloud.staging.livekit.io"
	}
	return "cloud.livekit.io"
}

// errSetProject is pickUserProject's error when nothing names a project and
// it can't ask.
var errSetProject = errors.New("multiple projects available; set --project in non-interactive mode")

// pickUserProject resolves a project id interactively when none was supplied,
// mirroring selectProject (the API-key picker): it chooses from the signed-in
// user's projects, refreshing the cache when it's empty. In non-interactive mode
// it auto-selects a sole project and otherwise errors telling the user to pass
// --project.
func pickUserProject(ctx context.Context, cmd *cli.Command, conf *config.CLIConfig, user *config.UserConfig) (string, error) {
	entries := user.Projects
	if len(entries) == 0 {
		var err error
		if entries, err = refreshUserProjects(ctx, conf, user); err != nil {
			return "", cloudAPIError(err)
		}
	}
	if len(entries) == 0 {
		return "", errors.New("no projects found for this account")
	}
	if SkipPrompts(cmd) {
		if len(entries) == 1 {
			return entries[0].ProjectId, nil
		}
		return "", errSetProject
	}

	selected := entries[0].ProjectId
	options := make([]huh.Option[string], 0, len(entries))
	for _, p := range entries {
		label := p.Name
		if p.Subdomain != "" {
			label = p.Name + " " + util.Dimmed(p.Subdomain)
		}
		options = append(options, huh.NewOption(label, p.ProjectId))
	}
	if err := huh.NewForm(
		huh.NewGroup(huh.NewSelect[string]().
			Title("Select a project to use for this action").
			Options(options...).
			Value(&selected).
			WithTheme(util.FormTheme()))).
		RunWithContext(ctx); err != nil {
		return "", fmt.Errorf("no project selected: %w", err)
	}
	return selected, nil
}

// userLabel is a human-friendly identifier for a user, preferring email.
func userLabel(u *config.UserConfig) string {
	switch {
	case u.Email != "":
		return u.Email
	case u.Name != "":
		return u.Name
	default:
		return u.Id
	}
}
