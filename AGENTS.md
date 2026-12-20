# AGENTS.md

Instructions for everyone who changes this repository, people and coding agents. `README.md` says what `lk` is and how to use it. This file says how to change it and which way the code is moving. Where the details already live in the code, it points there.

Some existing code predates these conventions. Don't copy code that conflicts with this file into new work. If a task runs into such a conflict, say so in the pull request, or ask, rather than resolving it silently either way.

Working on `lk` needs no access to LiveKit's private repositories.

## Build and test

- Build: `make`, which also fetches the PortAudio submodule that a fresh clone lacks; after that, `go build ./cmd/lk` works too. The build uses cgo. `README.md` ("Build from source") and the `Makefile` say what each platform needs.
- `go test ./...` runs the tests. CI runs it with `-race` and lints with golangci-lint (`.github/workflows/test.yaml`). Some suites skip without extra setup, such as `TestAgentSDKScripts`, which needs `LK_AGENT_SDKS`.
- **Script tests** (`cmd/lk/testdata/script/*.txtar`) run the real `lk` binary against a fake LiveKit Cloud. The comment at the top of `cmd/lk/script_test.go` explains the fake and its script commands. Run one with `go test ./cmd/lk -run TestScripts/<name>`.
- **TUI reference frames** (`cmd/lk/testdata/vrt`): after an intentional UI change, run `make update-vrt` and commit the diff.

## Authentication and credentials

`resolveAuthMode` in `cmd/lk/auth_mode.go` decides how a command authenticates, and its comment holds the rules. What a change must keep:

- Signing in is the default. A command asks `userAuthEnabled(cmd)` which mode it runs in, and never decides the mode itself.
- The mode depends only on what the user typed, exported or saved. A missing or expired session never falls back to an API key. Where `canAskToSignIn` allows (a terminal, no `--yes`, not CI), `lk` offers to sign in; otherwise the command fails and says how to sign in or choose API keys.
- `LIVEKIT_API_KEY`, `LIVEKIT_API_SECRET` and `LIVEKIT_URL` in the environment do not select API keys.
- A change to auth or project resolution keeps `TestCredentialResolution` (`cmd/lk/credential_property_test.go`) passing, and extends it when the change adds a case it doesn't cover.

Keep two kinds of credentials apart:

- **The credentials `lk` uses for its own calls.** These are the signed-in user's session, or an API key in API-key mode.
- **The credentials `lk` hands to an app or agent,** which runs on its own. `cmd/lk/app_credentials.go` describes what each command hands over and when. Usually it is an API key from one shared chain, but not always: as a signed-in user, `lk agent dev` runs the agent on a worker token, and `lk agent console` and the text-mode debugger can start an agent without a LiveKit key. Never hand an app or agent the user's session.

## Choosing a client

Which client a command uses is a separate question from which auth mode it runs in.

- **LiveKit server operations** (rooms, participants, egress, ingress, agent dispatch) use server-sdk-go in both modes. As a signed-in user, the same SDK clients are authorized with tokens that the Public API issues: the token bridge in `cmd/lk/session_auth.go` (`loadProjectForSDK`, `requireProjectForSDK`).
- **LiveKit Cloud operations** (projects, members, keys, hosted agents, telephony configuration, analytics, evals) call the Public API through `pkg/public` as a signed-in user. Where an operation also has an API-key path, it uses what accepts the key, usually server-sdk-go.
- The token bridge solves authorization for server operations. It is not a way around a Cloud operation that the Public API lacks: add the operation to the Public API instead. Some signed-in Cloud operations still go through the bridge. Don't copy them: before a change extends the bridge to another Cloud operation, find out what the Public API is missing.

## Commands

- **Structure:** a command group generally names a resource, and a leaf command an operation on it: `lk sip inbound create`, `lk agent embed update`, `lk project member list`. A noun leaf is fine for a read (`lk agent logs`, `lk sip call pcap`), and so is a compound action (`lk agent update-secrets`). Existing command names stay, because scripts depend on them.
- **Share command behavior across modes.** When an operation means the same thing in both auth modes, one command implementation serves both: flags, validation and rendering are shared, and the difference lives behind the client. Where the underlying operations genuinely differ, such as cursor paging in one mode and offset paging in the other, don't force them into one abstraction; just don't duplicate the behavior they do share. A small interface lists the calls the command makes; the server-sdk-go client implements it for API keys, and a Public API type implements it for a signed-in user. `agentAPI` (`cmd/lk/agent_user_auth.go`) and `sipAPI` (`cmd/lk/telephony_user_auth.go`) are examples. A command with one implementation calls it directly, with no interface.
- **Mode-specific flags:** a flag valid in only one mode is declared with `authModeFlags` (`cmd/lk/user_auth.go`), and the command calls its `validate(cmd)`, so the other mode refuses the flag instead of ignoring it.
- **Output:**
  - Write through the shared `Printer` in `pkg/util/printer.go`. Results go to stdout. Status, warnings and diagnostics go to stderr, and `--quiet` silences status. `--json` output on stdout is the data alone.
  - Ask a question only when `SkipPrompts` (`cmd/lk/utils.go`) allows it: `--yes` or a stdin that is not a terminal skips it.
  - Keep existing flags, aliases and output working for scripts. A renamed flag keeps its old name as an alias, as `--user-auth` keeps `--experimental-auth`.
  - Don't put credentials in errors, logs or `--verbose` output. When a command prints a URL that grants access, its help says to treat the URL as a secret, as `lk sip call pcap` does.
- **Tests:** test what the user sees, refusals and failures included, with a script test per auth mode the command supports: `<command>-with-user-auth.txtar`, `<command>-with-api-key.txtar`.

## A command that calls the Public API

`lk sip call pcap` is a small, complete example: `cmd/lk/sip_call.go`, `pkg/public/telephony.go` and `cmd/lk/testdata/script/sip-call-pcap-with-user-auth.txtar`. The layers:

1. The generated client in `pkg/public/oapi`. Never edit `oapi.gen.go` by hand.
2. A wrapper in `pkg/public/<area>.go` that takes plain Go values. An error status from the API comes back as `*public.APIError`, which helpers such as `public.IsNotFound` test; other failures, such as a network error or a response `lk` can't use, are ordinary errors.
3. The command in `cmd/lk`, which prints through `pkg/public/render` or `--json`.

The helpers in `cmd/lk/user_auth.go` and `cmd/lk/analytics.go` gate a command to signed-in users and add hints to API errors. Their comments say when to use each one, for example `requireCloudClient`, `actionWithID`, `cloudAPIError` and `readAPIError`. Use the one that the closest existing command uses. Help text describes what the API documents, not what one example response showed.

## Regenerating the Public API client

`pkg/public/gen.go` explains how to regenerate. The rules:

- Commit a regeneration on its own, naming the public-api-server commit it came from, as `gen.go` describes. Merged code names a commit on public-api-server's main.
- Without access to public-api-server, regenerate from production. That works only once production serves what your change needs. A maintainer confirms which public-api-server commit the spec came from before the pull request merges.
- When `oapi.gen.go` conflicts in a rebase, regenerate it instead of merging by hand.

## Commits, pull requests and releases

- Titles follow conventional commits, scoped to the area, as `git log` shows: `feat(agent): …`, `fix(lk): …`, `chore: …`. Mark a breaking change with `!`.
- Do not change `version.go` in a feature PR. A release bumps it in its own PR, then a maintainer tags that commit. `.github/workflows/release.yaml` builds the release and creates it as a draft, which a maintainer publishes.
- A release that calls a new Public API RPC ships only after production serves it.
