<!--BEGIN_BANNER_IMAGE-->

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="/.github/banner_dark.png">
  <source media="(prefers-color-scheme: light)" srcset="/.github/banner_light.png">
  <img style="width:100%;" alt="The LiveKit icon, the name of the repository and some sample code in the background." src="https://raw.githubusercontent.com/livekit/livekit-cli/main/.github/banner_light.png">
</picture>

<!--END_BANNER_IMAGE-->

# LiveKit CLI

<!--BEGIN_DESCRIPTION--><!--END_DESCRIPTION-->

This package includes command line utilities that interacts with LiveKit. It allows you to:

-   Bootstrap new applications from templates
-   Create access tokens
-   Access LiveKit APIs, create and delete rooms, etc.
-   Join a room as a participant, inspecting in-room events
-   Start and manage Egresses
-   Perform load testing, efficiently simulating real-world load

## Agent workspace roots

`lk agent create` and `lk agent deploy` detect pnpm, npm, Yarn, and uv
workspaces when the agent directory matches a declared workspace member.
The commands report the workspace root and the relative agent path.
`livekit.toml` stays in the agent directory.

For example, a pnpm workspace can keep the agent and a shared package together:

```text
my-repo/
  package.json
  pnpm-workspace.yaml       # packages: [apps/*, packages/*]
  pnpm-lock.yaml
  apps/agent/
    package.json           # name: @repo/agent; depends on @repo/shared
    src/
    livekit.toml           # written by lk agent create
  packages/shared/
    package.json           # name: @repo/shared
    src/
```

After signing in with `lk cloud auth` and selecting a project, run from the
repository root with a committed, up-to-date workspace lockfile:

```shell
lk agent dockerfile apps/agent
lk agent create --region us-east apps/agent
lk agent deploy apps/agent
```

`create` also generates missing build artifacts, so the first command is optional.
Commit `apps/agent/livekit.toml`, the generated `Dockerfile`, and `.dockerignore`
for later deploys. Running `lk agent deploy` inside `apps/agent` uses the same
workspace context. A uv workspace uses the same commands with its root
`pyproject.toml` and `uv.lock`. The build fixtures in
[`pkg/agentfs/testdata/docker-workspaces`](pkg/agentfs/testdata/docker-workspaces)
contain pnpm and uv examples with a shared dependency.

### Deploying a workspace from GitHub Actions

Copy [`examples/agent-monorepo-deploy.yaml`](examples/agent-monorepo-deploy.yaml)
to `.github/workflows/agent-deploy.yaml` in your agent repository. First create
the agent locally and commit its `apps/agent/livekit.toml` and build artifacts.
Set repository secrets `LIVEKIT_URL`, `LIVEKIT_API_KEY`, and `LIVEKIT_API_SECRET`
for that LiveKit Cloud project, then run the workflow manually. It checks out the
whole repository and runs `lk agent deploy apps/agent` from the root.
`LIVEKIT_LEGACY_AUTH=1` selects API key authentication in CI. SDK validation uses
the workspace lockfile, so no `--skip-sdk-check` flag is needed. The example
works for pnpm and uv without installing either package manager on the runner;
dependency installation happens in the cloud build.

### Build context and overrides

For a custom layout, pass `--root DIR` to either command. Relative roots are
resolved from the shell's current directory, and the agent must be inside the
root. For example, from a repository root:

```shell
lk agent create --root . apps/agent
lk agent deploy --root . apps/agent
```

SDK checks read the agent's manifest and resolve its dependency from the root
lockfile for pnpm, npm, Yarn, and uv workspaces. Resolved lockfile versions take
precedence over version ranges in the manifest. `--skip-sdk-check` bypasses the
minimum SDK version check when needed.

Source uploads include the workspace root, including shared packages. The agent's
Dockerfile is served as `Dockerfile` at the archive root, replacing any root
Dockerfile in the upload. Files on disk are unchanged. Write the Dockerfile's
`COPY` paths relative to the workspace root.

For pnpm and uv members, `lk agent dockerfile apps/agent` generates a Dockerfile
and `.dockerignore` in the agent folder. `lk agent create` generates them when
missing. Both use the detected workspace root; `dockerfile` also accepts `--root`.
The member must declare its package name in `package.json` or `pyproject.toml`.
Node builds install the selected package and its dependencies from the frozen
lockfile, build them in dependency order, and export a production package with
`pnpm deploy`. The root's `packageManager` selects pnpm 9 or later (default: 10).
uv builds sync only the selected member and its dependencies, then run its
entrypoint from the agent folder without syncing again. Entrypoint selection
only considers files inside that folder. npm, Yarn, and custom workspace layouts
still require a Dockerfile written for the root build context.

To test a generated Dockerfile locally, run from the workspace root:

```shell
lk agent dockerfile apps/agent
docker build -f apps/agent/Dockerfile .
```

The generated ignore rules exclude dependencies and build outputs at every depth.
If you add Docker-specific ignore rules for a local build, place them next to the
Dockerfile as `Dockerfile.dockerignore`; Docker uses the root `.dockerignore`
otherwise. Preserve Python package README and license files needed by build backends.

Ignore rules use the agent's `Dockerfile.dockerignore`, then its `.dockerignore`,
then the root's `.dockerignore`, choosing the first file that exists. Patterns
are relative to the workspace root. Existing upload exclusions still apply,
including `livekit.toml`, `.env*`, `node_modules`, and `.venv`. The root's
`.gitignore` also applies. Workspace uploads warn before uploading when the
compressed source archive exceeds 100 MiB. Check ignore rules if build artifacts
make the archive too large.
The root option applies to source builds; prebuilt image deployments skip it.

# Installation

## Mac

```shell
brew install livekit-cli
```

## Linux

```shell
curl -sSL https://get.livekit.io/cli | bash
```

The script installs `lk` to `/usr/local/bin`. Set `LK_INSTALL_PATH` to install somewhere else.

Or download a precompiled binary for the [latest release](https://github.com/livekit/livekit-cli/releases/latest)

## Windows

```shell
winget install LiveKit.LiveKitCLI
```

Or download a precompiled binary for the [latest release](https://github.com/livekit/livekit-cli/releases/latest)

## Build from source

This repo uses [Git LFS](https://git-lfs.github.com/) for embedded video resources. Please ensure git-lfs is installed on your machine.

Every build of `lk` includes the audio/console subsystem (CGO + PortAudio + WebRTC APM). You will need platform headers/libraries for the C compile:

-   **macOS**: nothing to install — CoreAudio frameworks ship with Xcode CLT.
-   **Linux**: `sudo apt-get install libasound2-dev` (or your distro's ALSA dev package).

Then:

```shell
git clone https://github.com/livekit/livekit-cli && cd livekit-cli
go build ./cmd/lk
```

The WebRTC APM C++ requires a Clang-based toolchain (it uses MSVC-style SEH on
Windows). macOS and most Linux distros already use Clang for cgo. To build for
**Windows** — or to cross-compile for any platform — install
[Zig](https://ziglang.org/download/) 0.14.1 (used as the Clang C/C++ toolchain)
and run a [GoReleaser](https://goreleaser.com/) snapshot build, which sets the
compiler and flags for you:

```shell
goreleaser build --single-target --snapshot --clean
```


# Usage

See `lk --help` for a complete list of subcommands. The `--help` flag can also be used on any subcommand for more information.

## Sign in

Sign in with your LiveKit Cloud account. If you haven't created an account or project yet, head [here](https://cloud.livekit.io) first. Then run the following:

```shell
lk cloud auth
```

Open the printed URL in a browser to approve the sign-in. Commands then act as you, on the projects your account can access, so you don't pass `url`, `api-key`, or `api-secret`. A session lasts 30 days.

With several projects, pick the one a command acts on with `--project`, or set a default:

```shell
lk project list
lk project set-default <project_name>
```

### Using API keys

Self-hosted servers, CI, and scripts use an API key instead of a sign-in. `lk` uses one only when you choose it: pass `--legacy-auth`, or set `LIVEKIT_LEGACY_AUTH=1`:

```shell
export LIVEKIT_LEGACY_AUTH=1
export LIVEKIT_URL=<url> LIVEKIT_API_KEY=<key> LIVEKIT_API_SECRET=<secret>
lk room list
```

You can also save a key under a name, and select it with `--project`:

```shell
lk project add --url <url> --api-key <key> --api-secret <secret> <project_name>
```

`lk` never switches to an API key by itself. When nobody is signed in, or a session has expired, a command fails and says how to sign in, even if an API key is saved or exported, and even for a self-hosted server. Commands that pass `--api-key` or `--api-secret` on the command line, or `--dev`, use the key. On a machine that has API keys saved from 2.x, the first command in a terminal asks whether to sign in or to keep using API keys, and saves the second as `auth_mode: legacy` in the CLI config.

### Upgrading from 2.x

Before 3.0, API keys were the default and signing in was behind `--user-auth`. See the [migration guide](https://docs.livekit.io/reference/developer-tools/livekit-cli/migrate-to-v3/).

Scripts and CI also need `--yes` on commands that delete for good: without a terminal, `lk agent delete`, `lk agent update-secrets --overwrite`, and the project, workspace, API key, webhook and Agent Builder deletes now stop instead of going ahead unasked. `lk number purchase` and `lk number release`, which had no confirmation, now ask in a terminal and need `--yes` without one. So do `lk project member remove` and `lk workspace member delete`, which asked only about a member who owned API keys.

`lk analytics` now runs only as a signed-in user. Reading sessions with an API key (`lk analytics --experimental session list` and `get`) is gone, along with `session list --page`: sign in, and page with `--cursor`. `--experimental` is still accepted and does nothing.

JSON is printed only with `--json`. `lk room create` and `lk room update` now print the room as a table, like `lk room list`, `lk room participants get` prints the participant's details, and `lk room participants update` prints a line where it printed its request. Pass `--json` for JSON. `--verbose` no longer turns the table of `lk ingress list` into JSON, and the request that the SIP, ingress and dispatch commands print with `--verbose` goes to stderr.

More commands take `--json`: the room, egress and ingress commands that change something, `lk sip participant transfer`, `lk number release`, `lk agent create` and `lk agent deploy`, and `lk agent simulate text` and `audio`, which print the finished run as `lk agent simulate export` does. A command whose change the server answers with nothing prints what it changed, such as `{"room": "demo", "deleted": true}`. The output is one JSON document: a SIP create given several request files, or a SIP delete given several IDs, prints an array of the results, and when one fails, those before it. `lk agent delete --deployment` names the deployment it deleted.

With `--json`, a list that is empty is `[]`, in the shape of a full one: `lk room list --json` prints `{"rooms": []}` where it printed `{}`, and `lk egress list --json` prints `[]` where it printed `null`.

`lk` is no longer also installed as `livekit-cli`, its name in 1.x: `install-cli.sh` and `make install` don't create that link, and `install-cli.sh` removes the one an earlier run made. Call `lk`.

A SIP request file that sets `media` can't be combined with `--media-enc`, `--codecs` or `--no-default-codecs`: set media in the file or with the flags. A file's `display_name` and `media`, which `lk sip participant create` dropped when no flag gave them, are now sent.

The commands of `livekit-cli` 1.x, long hidden from help, are removed. Use the command that replaced each one:

| Removed | Use |
| --- | --- |
| `create-room`, `list-rooms`, `list-room`, `update-room-metadata` | `lk room create`, `lk room list`, `lk room update` |
| `list-participants`, `get-participant`, `remove-participant`, `update-participant` | `lk room participants list`, `get`, `remove`, `update` |
| `mute-track`, `update-subscriptions`, `send-data`, `join-room` | `lk room mute-track`, `update-subscriptions`, `send-data`, `join` |
| `create-token` | `lk token create` |
| `start-room-composite-egress`, `start-web-egress`, `start-participant-egress`, `start-track-composite-egress`, `start-track-egress` | `lk egress start --type room-composite`, `web`, `participant`, `track-composite`, `track` |
| `list-egress`, `stop-egress`, `update-layout`, `update-stream`, `test-egress-template` | `lk egress list`, `stop`, `update-layout`, `update-stream`, `test-template` |
| `create-ingress`, `update-ingress`, `list-ingress`, `delete-ingress` | `lk ingress create`, `update`, `list`, `delete` |
| `list-sip-trunk`, `delete-sip-trunk` | `lk sip inbound list` and `delete`, `lk sip outbound list` and `delete` |
| `create-sip-dispatch-rule`, `list-sip-dispatch-rule`, `delete-sip-dispatch-rule` | `lk sip dispatch create`, `list`, `delete` |
| `create-sip-participant` | `lk sip participant create` |
| `load-test` | `lk perf load-test` |

Some arguments changed with the names: `lk ingress delete ID` where `delete-ingress` took `--id`, and a request file as an argument where the old commands took `--request`. `lk <command> --help` shows each one.

## Bootstrapping an application

The LiveKit CLI can help you bootstrap applications from a number of convenient template repositories, using your project credentials to set up required environment variables and other configuration automatically. To create an application from a template, run the following:

```shell
lk app create --template <template_name> my-app
```

Then follow the CLI prompts to finish your setup.

For a list of all available templates, run:

```shell
lk app list-templates
```

See the [LiveKit Templates Index](https://github.com/livekit-examples/index?tab=readme-ov-file) for details about templates, and for instructions on how to contribute your own.

## Publishing to a room

### Join a room and set participant attributes

```shell
lk room join --identity publisher \
  --attribute key1=value1 \
  --attribute key2=value2 \
  <room_name>
```

You can also specify attributes by providing a JSON file:

```shell
lk room join --identity publisher \
  --attribute-file attributes.json \
  <room_name>
```

Where `attributes.json` contains a JSON object with key-value pairs:

```json
{
  "key1": "value1",
  "key2": "value2"
}
```

### Publish demo video track

To publish a demo video as a participant's track, use the following:

```shell
lk room join --identity publisher --publish-demo <room_name>
```

This will publish the demo video track with [simulcast](https://blog.livekit.io/an-introduction-to-webrtc-simulcast-6c5f1f6402eb/), at 720p, 360p, and 180p.

### Publish media files

You can publish your own audio/video files. These tracks files need to be encoded in supported codecs.
Refer to [encoding instructions](https://github.com/livekit/server-sdk-go/tree/main#publishing-tracks-to-room)

```shell
lk room join --identity publisher \
  --publish <path/to/video.ivf> \
  --publish <path/to/audio.ogg> \
  --fps 23.98 \
  <room_name>
```

This will publish the pre-encoded `.ivf` and `.ogg` files to the room, indicating video FPS of 23.98. Note that the FPS only affects the video; it's important to match video framerate with the source to prevent out of sync issues.

Note: For files uploaded via CLI, expect an initial delay before the video becomes visible to the remote viewer. This delay is attributed to the pre-encoded video's fixed keyframe intervals. Video encoded with LiveKit client SDKs do not have this delay.

### Publish from FFmpeg

It's possible to publish any source that FFmpeg supports (including live sources such as RTSP) by using it as a transcoder.

This is done by running FFmpeg in a separate process, encoding to a Unix socket. (not available on Windows).
`lk` can then read transcoded data from the socket and publishing them to the room.

First run FFmpeg like this:

```shell
ffmpeg -i <video-file | rtsp://url> \
  -c:v libx264 -bsf:v h264_mp4toannexb -b:v 2M -profile:v baseline -pix_fmt yuv420p \
    -x264-params keyint=120 -max_delay 0 -bf 0 \
    -listen 1 -f h264 unix:/tmp/myvideo.sock \
  -c:a libopus -page_duration 20000 -vn \
  	-listen 1 -f opus unix:/tmp/myaudio.sock
```

This transcodes the input into H.264 baseline profile and Opus.

Then, run `lk` like this:

```shell
lk room join --identity bot \
  --publish h264:///tmp/myvideo.sock \
  --publish opus:///tmp/myaudio.sock \
  <room_name>
````

You should now see both video and audio tracks published to the room.

Note: To publish H.265/HEVC over sockets, use the `h265://` scheme (for example, `h265:///tmp/myvideo.sock` or `h265://127.0.0.1:16400`). Ensure your LiveKit deployment and clients support H.265 playback.

### Publish from TCP (i.e. gstreamer)

It's possible to publish from video streams coming over a TCP socket. `lk` can act as a TCP client. For example, with a gstreamer pipeline ending in `! tcpserversink port=16400` and streaming H.264.

Run `lk` like this:

```shell
lk room join \
  --identity bot \
  --publish h264:///127.0.0.1:16400 \
  <room_name>
```

### Publish H.264/H.265 simulcast track from TCP

You can publish multiple H.264 or H.265 video tracks from different TCP ports as a single [Simulcast](https://docs.livekit.io/home/client/tracks/advanced/#video-simulcast) track. This is done by using multiple `--publish` flags.

The track will be published in simulcast mode if multiple `--publish` flags with the syntax `<codec>://<host>:<port>/<width>x<height>` are passed in as arguments, where `<codec>` is `h264` or `h265`. All layers must use the same codec.

Example:

Use Gstreamer to scale a video input to 3 resolutions (1920x1080, 1280x720, 640x360), encode each as a H.264 stream and output each H.264 stream on a different port using `tcpserversink`.

```shell
# Note: this is just an example of a Gstreamer pipeline structure
# It uses a `tee` element to split the raw frame input to 3 pipelines for 
# scaling to a specific resolution then encoding to H.264 byte stream.
gst-launch-1.0 -e -v \
  v4l2src device=<device> \
  tee name=t  \
  t. ! <scale to 1920x1080, H.264 encode elements> ! \
      tcpserversink host=0.0.0.0 port=5005 sync=false async=false \
  t. ! <scale to 1280x720, H.264 encode elements> ! \
      tcpserversink host=0.0.0.0 port=5006 sync=false async=false \
  t. ! <scale to 640x480, H.264 encode elements> ! \
      tcpserversink host=0.0.0.0 port=5007 sync=false async=false
```

Use `lk` to publish the 3 resolution streams to a single Simulcast track.

```shell
lk room join --identity <name> --url "<url>" --api-key "<key>" --api-secret "<secret>" \
--publish h264://127.0.0.1:5005/1920x1080 \
--publish h264://127.0.0.1:5006/1280x720 \
--publish h264://127.0.0.1:5007/640x480 <room>
```

Notes:
- LiveKit CLI can publish simulcast tracks using H.264 or H.265. Ensure your LiveKit deployment and clients support the chosen codec (HEVC/H.265 support varies by platform/browser).
- You can only use multiple `--publish` flags to create a simulcast track.
- Using more than 1 `--publish` flag for other types of streams will not work.
- Tracks will automatically be set to HIGH/MED/LOW resolution based on the order of their width.
- If only 2 tracks are published, they will be published as HIGH and LOW resolution layers. 

### Publish streams from your application

Using unix sockets, it's also possible to publish streams from your application. The tracks need to be encoded into
a format that WebRTC clients could playback (VP8, H.264, H.265, and Opus).

Once you are writing to the socket, you could use `ffplay` to test the stream.

```shell
ffplay -i unix:/tmp/myvideo.sock
```

## Recording & egress

Recording requires [egress service](https://docs.livekit.io/guides/egress/) to be set up first.

Example request.json files are [located here](https://github.com/livekit/livekit-cli/tree/main/cmd/lk/examples).

```shell
# Start room composite (recording of room UI)
lk egress start --type room-composite <path/to/request.json>

# Start track composite (audio + video)
lk egress start --type track-composite <path/to/request.json>

# Start track egress (single audio or video track)
lk egress start --type track <path/to/request.json>
```

### Testing egress templates

In order to speed up the development cycle of your recording templates, we provide a sub-command `lk egress test-template` that
helps you to validate your templates.

The command will spin up a few virtual publishers, and then simulate them joining your room
It'll then open a browser to the template URL, with the correct parameters filled in.

Here's an example:

```shell
lk egress test-template \
  --base-url http://localhost:3000 \
  --room test-room \
  --layout speaker \
  --video-publishers 3
```

This command will launch a browser pointed at `http://localhost:3000`, while simulating 3 publishers publishing to your livekit instance.

## Load testing

Load testing utility for LiveKit. This tool is quite versatile and is able to simulate various types of load.

Note: `livekit-load-tester` has been renamed to sub-command `lk perf load-test`

### Quickstart

This guide requires a LiveKit server instance to be set up. You can start a load tester with:

```shell
lk perf load-test \
  --room test-room \
  --video-publishers 8
```

This simulates 8 video publishers to the room, with no subscribers. Video tracks are published with simulcast, at 720p, 360p, and 180p.

#### Simulating audio publishers

To test audio capabilities in your app, you can also simulate simultaneous speakers to the room.

```shell
lk perf load-test \
  --room test-room \
  --audio-publishers 5
```

The above simulates 5 concurrent speakers, each playing back a pre-recorded audio sample at the same time.
In a meeting, typically there's only one active speaker at a time, but this can be useful to test audio capabilities.

#### Watch the test

Generate a token so you can log into the room:

```shell
lk token create --join \
  --room test-room \
  --identity test-user \
  --open meet
```

This will open [Meet](https://meet.livekit.io/?tab=custom), a video conferencing example app, and join the simulated room. Alternatively, you can omit the `--open` parameter, visit the site and paste in the token yourself.

![Load tester screenshot](.github/load-test-screenshot.jpg?raw=true)

### Running on a cloud VM

Due to bandwidth limitations of your ISP, most of us wouldn't have sufficient bandwidth to be able to simulate 100s of users download/uploading from the internet.

We recommend running the load tester from a VM on a cloud instance, where there isn't a bandwidth constraint.

To make this simple, `make` will generate a linux amd64 binary in `bin/`. You can scp the binary to a server instance and run the test there.

### Configuring system settings

Prior to running the load tests, it's important to ensure file descriptor limits have been set correctly. See [Performance tuning docs](https://docs.livekit.io/deploy/test-monitor#performance-tuning).

On the machine that you are running the load tester, they would also need to be applied:

```shell
ulimit -n 65535
sysctl -w fs.file-max=2097152
sysctl -w net.core.somaxconn=65535
sysctl -w net.core.rmem_max=25165824
sysctl -w net.core.wmem_max=25165824
```

### Simulate subscribers

You can run the load tester on multiple machines, each simulating any number of publishers or subscribers.

LiveKit SFU's performance is [measured by](https://docs.livekit.io/deploy/benchmark#measuring-performance) the amount
of data sent to its subscribers.

Use this command to simulate a load test of 5 publishers, and 500 subscribers:

```shell
lk perf load-test \
  --duration 1m \
  --video-publishers 5 \
  --subscribers 500
```

It'll print a report like the following. (this run was performed on a 16 core, 32GB memory VM)

```
Summary | Tester  | Tracks    | Bitrate                 | Latency     | Total Dropped
        | Sub 0   | 10/10     | 2.2mbps                 | 78.86829ms  | 0 (0%)
        | Sub 1   | 10/10     | 2.2mbps                 | 78.796542ms | 0 (0%)
        | Sub 10  | 10/10     | 2.2mbps                 | 79.361718ms | 0 (0%)
        | Sub 100 | 10/10     | 2.2mbps                 | 79.449831ms | 0 (0%)
        | Sub 101 | 10/10     | 2.2mbps                 | 80.001104ms | 0 (0%)
        | Sub 102 | 10/10     | 2.2mbps                 | 79.833373ms | 0 (0%)
...
        | Sub 97  | 10/10     | 2.2mbps                 | 79.374331ms | 0 (0%)
        | Sub 98  | 10/10     | 2.2mbps                 | 79.418816ms | 0 (0%)
        | Sub 99  | 10/10     | 2.2mbps                 | 79.768568ms | 0 (0%)
        | Total   | 5000/5000 | 678.7mbps (1.4mbps avg) | 79.923769ms | 0 (0%)
```

### Advanced usage

You can customize various parameters of the test such as

-   `--video-publishers`: number of video publishers
-   `--audio-publishers`: number of audio publishers
-   `--subscribers`: number of subscribers
-   `--video-resolution`: publishing video resolution. low, medium, high
-   `--no-simulcast`: disables simulcast
-   `--num-per-second`: number of testers to start each second
-   `--layout`: layout to simulate (speaker, 3x3, 4x4, or 5x5)
-   `--simulate-speakers`: randomly rotate publishers to speak

### Agent load testing

The agent load testing utility allows you to dispatch a running agent to a number of rooms and simulate a user in each room that would echo whatever the agent says.

> **Note**: Before running the test, ensure that:
> - Your agent is already running using `start` instead of `dev` with the specified `agent_name` configured
> - The agent is configured to speak something first (e.g., a simple greeting)

To start an agent load test:

```shell
lk perf agent-load-test \
  --rooms 5 \
  --agent-name test-agent \
  --echo-speech-delay 10s \
  --duration 5m
  --attribute key1=value1
```

The above simulates 5 concurrent rooms, where each room has:
- Your agent `test-agent` dispatched
- An echo participant that receives and plays back the agent's audio
- A 10-second delay in the echo response from the agent speech
- The test runs for 5 minutes before automatically stopping

Once the specified duration is over (or if the load test is manually stopped), the load test statistics will be displayed in the form of a table.


## Agent console

`lk agent console` runs your agent locally and connects it straight to your microphone and speakers, so you can talk to it the way a user would without joining a LiveKit room. It is the interactive, human-facing way to test an agent. The terminal shows the live transcript, tool calls with their results, handoffs, and per-turn latency metrics.

Run it from the agent project directory, or name the entrypoint:

```shell
lk agent console                         # the project in the current directory, default entrypoint
lk agent console src/my_agent.py         # an explicit entrypoint
lk agent console agent.ts -- --env-file=.env   # arguments after -- go to node/python
lk agent console --text                  # start typing instead of talking; STT/TTS stay off
```

Keys while it runs: `m` mutes the microphone, `ctrl+t` switches between voice and text mode, `?` lists shortcuts, and `q` quits (`ctrl+c` in text mode). In text mode you type a turn and press enter; only your LLM and tools run, so it is the cheapest way to check conversational logic by hand.

Useful options:

-   `--list-devices`, `--input-device`, and `--output-device` choose audio devices by index or name substring.
-   `--no-aec` turns off acoustic echo cancellation if you are on headphones and want the raw signal.
-   `--record` saves the audio and a session report under `console-recordings/`.

Console needs a terminal. If a program rather than a person is going to hold the conversation, use the agent debugger below.

## Agent debugger

`lk agent debugger` is built for coding agents such as Claude Code, Codex, and Cursor. When one of them is working on your LiveKit agent, it can use this command to hold a conversation with the agent it just edited, read the replies and tool calls, and decide what to try next, all from the shell, with no human at a microphone. It is an ad-hoc, local stand-in for [Agent Simulations](https://docs.livekit.io/agents/start/testing/simulations/) in which the coding agent plays the user and pays with its own tokens: by default the agent runs in console mode with STT/TTS disabled, so a turn costs only your LLM and tool calls, and nothing touches a LiveKit room.

Start the session with `--audio` to test the audio path instead: each `say` is spoken with LiveKit Inference TTS into the agent's microphone input, and the agent runs its full audio pipeline (STT, turn detection, TTS, or a realtime model that only takes audio), so misheard names, spelled-out digits, and endpointing behave as they do on a call. Each turn then prints what the agent transcribed, with the text you sent alongside when the words differ. The TTS runs on LiveKit Inference and is billed to your connected LiveKit Cloud project, resolved like other `lk` commands.

People can use it too, but the output and flags are shaped for a program driving it one command at a time: every turn prints tool calls with their arguments and results, handoffs, errors, and the reply; exit codes are non-zero when a turn fails; `--json` is available everywhere. If you want to talk to your agent yourself, `lk agent console` is the better fit.

A typical session, run from the agent project directory (`lk agent dbg` is short for `lk agent debugger`):

```shell
lk agent debugger start                       # starts the agent, prints its opening message if it has one (--audio to speak turns)
lk agent debugger say "Hi, what can you do?"  # prints tool calls (with arguments and results), handoffs, and the reply
lk agent debugger say "Book a table for two tonight"
lk agent debugger chat-history                # the whole conversation so far
lk agent debugger events                      # live, one-line-per-event stream of everything the session does
lk agent debugger logs --last 40              # the agent process's logs (tracebacks, warnings)
lk agent debugger status                      # active agent, its tools, state, log file
lk agent debugger stop --chat-history         # closing summary, plus the whole conversation
```

`start` takes an optional entrypoint (`lk agent debugger start src/my_agent.py`) when the project doesn't use the default `agent.py`/`main.py` or `main.ts`/`main.js` (at the root or under `src/`); arguments after `--` go to the interpreter.

Useful options:

-   `say --logs` shows the agent's log lines beneath the step they belong to, so a tool's traceback appears right under the sanitized error the user would hear.
-   `say --timeout 30s` bounds how long to wait for the reply (default 2 minutes); the exit code is non-zero if the turn failed or timed out.
-   `--json` on any command prints machine-readable output. Each turn is a document with `text`, `reply`, `duration_ms`, and an `events` list of `message`, `tool_call`, `handoff`, `config`, `error`, `log`, and (on the events stream) `state` entries, each with a `time`.
-   `--metrics` adds per-turn latency metrics (time to first token, end-to-end).
-   `restart` relaunches the agent with a fresh conversation after the code changes.
-   `events` streams the session as a flat, timestamped feed (messages, tool calls, handoffs, state changes) until interrupted, replaying the last few first; `--logs` adds agent log lines, and `--json` emits NDJSON for piping into other tools.
-   `--port` runs several sessions side by side (one agent per port).
-   A session stops itself after 30 minutes without commands so a forgotten one doesn't linger; `start --idle-timeout` changes that (0 disables it).

To point a coding agent at it, add a line like this to your project's `AGENTS.md` or `CLAUDE.md`: "To test the agent, use `lk agent debugger` (run `lk agent debugger --help` first); start it, converse with it as a user would, and check `logs` when something looks wrong."

## Browsing documentation

The CLI includes a built-in `lk docs` command that lets you search and browse the LiveKit documentation directly from the terminal. It's powered by the [LiveKit docs MCP server](https://docs.livekit.io/mcp) using the official [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk).

```shell
# Get a complete overview of the docs site
lk docs overview

# Search the docs
lk docs search "voice agents"

# Fetch a specific page as markdown
lk docs get-page /agents/start/voice-ai-quickstart

# Search code across LiveKit GitHub repos
lk docs code-search "class AgentSession" --repo livekit/agents

# Get recent releases for an SDK
lk docs changelog pypi:livekit-agents

# List all LiveKit SDKs
lk docs list-sdks

# Submit feedback on the docs
lk docs submit-feedback --page /agents/build/tools "Missing info about error handling"
```

Run `lk docs --help` for full details on each subcommand.

### Development options

For development against staging or preview deployments of the docs MCP server, two hidden flags are available on the `lk docs` command:

-   `--server-url URL`: Override the MCP server endpoint (default: `https://docs.livekit.io/mcp/`)
-   `--vercel-header VALUE`: Set the `x-vercel-protection-bypass` header, required for accessing private Vercel preview deployments

```shell
# Use a staging server
lk docs --server-url https://docs-staging.example.com/mcp/ search "agents"

# Access a private Vercel preview deploy
lk docs --server-url https://docs-abc123.vercel.app/mcp/ --vercel-header <token> overview
```

## Coding agent skills

`lk skills` installs LiveKit's [agent skills](https://github.com/livekit/agent-skills) into your coding agents (Claude Code, Codex, Cursor, GitHub Copilot, Gemini CLI, OpenCode, Windsurf, Amp, Cline, Goose), and adds the [LiveKit Docs MCP server](https://docs.livekit.io/intro/mcp-server/) to their MCP config.

```shell
# Install every skill and the Docs MCP server for the agents detected on this machine
lk skills install

# Only some agents, or user-wide instead of the current project
lk skills install --agent claude-code --agent codex
lk skills install --global

# See what's installed, whether it's current, and Docs MCP setup
lk skills list

# Pull the latest skills
lk skills update

# Uninstall
lk skills remove
```

Skills are copied (not symlinked) into each agent's skills directory; agents that read the shared `.agents/skills` directory get one copy. Installs are recorded in `skills-lock.json` (commit it with the skills), or `~/.agents/.skill-lock.json` with `--global`. These are the same lock files [`npx skills`](https://github.com/vercel-labs/skills) and `gh skill` use, so any of the three tools can update what another installed. Skills you've edited locally are never overwritten unless you pass `--force`.

`lk agent init` offers to install skills into new agent projects for the coding agents on your machine; pass `--skills=false` to skip.

If a coding agent is on your machine but no LiveKit skills are installed, `lk` offers once, in a terminal, to install them globally (`lk skills install --global`). Runs without a terminal or with `--yes`, such as a coding agent calling `lk`, print a one-line tip instead and never wait for input. Neither appears in CI, with `--quiet` or `--json`, or when `LK_NO_SKILLS_PROMPT=1` is set.

## Additional notes

### Parameter precedence

CLI commands support various ways to set some parameters, including via environment variables, local configuration files, and command line flags. The precedence order is as follows:

1. Command line flags (e.g. `--api-key`, `--room`)
2. Environment variables (e.g. `LIVEKIT_API_KEY`, `LIVEKIT_URL`)
3. Local configuration files (by default `./livekit.toml`, override with `--config`)
4. Default project configuration (set with `lk project set-default`)

If you have multiple projects configured, you can specify which project to use with the `--project` flag. This will override the default project for that command only.

### Template strings

Some command parameters support template strings, which are substituted with real values at runtime. This is useful for generating unique identities and room names, or tagging entities with timestamps and other metadata. Supported template strings include:

- `%t`: Compact timestamp (`"20250702150405"`)
- `%T`: ISO 8601 timestamp (`"2025-07-02T15:04:05Z07:00"`)
- `%Y`: Year (`"2025"`)
- `%m`: Month (`"07"`)
- `%d`: Day of the month (`"02"`)
- `%H`: Hour (`"15"`)
- `%M`: Minute (`"04"`)
- `%S`: Second (`"05"`)
- `%x`: Random 6-character hexadecimal string (`"a1b2c3"`)
- `%U`: Current user (`"username"`)
- `%h`: Current hostname (`"my-computer.local"`)
- `%p`: Current PID (`"12345"`)

For example, you can use the following command to generate a token whose identity is your current `user@hostname`, and a room with a random suffix:

```shell
lk token create --join \
  --identity "%U@%h" \
  --room "room-%x"
```

<!--BEGIN_REPO_NAV-->
<br/><table>
<thead><tr><th colspan="2">LiveKit Ecosystem</th></tr></thead>
<tbody>
<tr><td>Agents SDKs</td><td><a href="https://github.com/livekit/agents">Python</a> · <a href="https://github.com/livekit/agents-js">Node.js</a></td></tr><tr></tr>
<tr><td>LiveKit SDKs</td><td><a href="https://github.com/livekit/client-sdk-js">Browser</a> · <a href="https://github.com/livekit/client-sdk-swift">Swift</a> · <a href="https://github.com/livekit/client-sdk-android">Android</a> · <a href="https://github.com/livekit/client-sdk-flutter">Flutter</a> · <a href="https://github.com/livekit/client-sdk-react-native">React Native</a> · <a href="https://github.com/livekit/rust-sdks">Rust</a> · <a href="https://github.com/livekit/node-sdks">Node.js</a> · <a href="https://github.com/livekit/python-sdks">Python</a> · <a href="https://github.com/livekit/client-sdk-unity">Unity</a> · <a href="https://github.com/livekit/client-sdk-unity-web">Unity (WebGL)</a> · <a href="https://github.com/livekit/client-sdk-esp32">ESP32</a> · <a href="https://github.com/livekit/client-sdk-cpp">C++</a></td></tr><tr></tr>
<tr><td>Robotics</td><td><a href="https://github.com/livekit/portal">Portal</a> · <a href="https://github.com/livekit/ros-portal">Portal for ROS</a></td></tr><tr></tr>
<tr><td>Starter Apps</td><td><a href="https://github.com/livekit-examples/agent-starter-python">Python Agent</a> · <a href="https://github.com/livekit-examples/agent-starter-node">TypeScript Agent</a> · <a href="https://github.com/livekit-examples/agent-starter-react">React App</a> · <a href="https://github.com/livekit-examples/agent-starter-swift">SwiftUI App</a> · <a href="https://github.com/livekit-examples/agent-starter-android">Android App</a> · <a href="https://github.com/livekit-examples/agent-starter-flutter">Flutter App</a> · <a href="https://github.com/livekit-examples/agent-starter-react-native">React Native App</a> · <a href="https://github.com/livekit-examples/agent-starter-embed">Web Embed</a></td></tr><tr></tr>
<tr><td>UI Components</td><td><a href="https://github.com/livekit/components-js">React</a> · <a href="https://github.com/livekit/components-android">Android Compose</a> · <a href="https://github.com/livekit/components-swift">SwiftUI</a> · <a href="https://github.com/livekit/components-flutter">Flutter</a></td></tr><tr></tr>
<tr><td>Server APIs</td><td><a href="https://github.com/livekit/node-sdks">Node.js</a> · <a href="https://github.com/livekit/server-sdk-go">Golang</a> · <a href="https://github.com/livekit/server-sdk-ruby">Ruby</a> · <a href="https://github.com/livekit/server-sdk-kotlin">Java/Kotlin</a> · <a href="https://github.com/livekit/python-sdks">Python</a> · <a href="https://github.com/livekit/rust-sdks">Rust</a> · <a href="https://github.com/agence104/livekit-server-sdk-php">PHP (community)</a> · <a href="https://github.com/pabloFuente/livekit-server-sdk-dotnet">.NET (community)</a></td></tr><tr></tr>
<tr><td>Resources</td><td><a href="https://docs.livekit.io">Docs</a> · <a href="https://docs.livekit.io/mcp">Docs MCP Server</a> · <b>CLI</b> · <a href="https://cloud.livekit.io">LiveKit Cloud</a></td></tr><tr></tr>
<tr><td>LiveKit Server OSS</td><td><a href="https://github.com/livekit/livekit">LiveKit server</a> · <a href="https://github.com/livekit/egress">Egress</a> · <a href="https://github.com/livekit/ingress">Ingress</a> · <a href="https://github.com/livekit/sip">SIP</a></td></tr><tr></tr>
<tr><td>Community</td><td><a href="https://community.livekit.io">Developer Community</a> · <a href="https://livekit.io/join-slack">Slack</a> · <a href="https://x.com/livekit">X</a> · <a href="https://www.youtube.com/@livekit_io">YouTube</a></td></tr>
</tbody>
</table>
<!--END_REPO_NAV-->
