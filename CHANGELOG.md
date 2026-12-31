# Changelog

What changed in each release, and what to do about it.

## 0.15.0 (2026-12-31)

**Upgrading:** update the bot, then the agents. Older agents keep working, but only 0.15 agents send log lines. ddum now mentions you when something goes wrong; set `MENTION_DISCORD_IDS: none` on the bot if you don't want that. Log lines of failed containers now go to Discord; set `SHARE_LOGS: "false"` on an agent to keep them on its host. Migration 11 runs at start-up; the bot copies the database to `ddum.db.before-schema-11` first.

- **Wait before updating:** `/policy set wait_days:3` holds new versions back until they are that old, so a bad release has time to be fixed. No message and no automatic deploy until then; a newer version meanwhile means one message, not two. `/update approve` or **Approve now** skips the wait. Off by default.
- **Watch after updating:** ddum watches each container it updates for 24 hours (`watch_hours`), and posts a message with a **Roll back** button if one becomes unhealthy or keeps restarting. It never rolls back by itself. On by default; `/policy set scope:global watch_hours:0` turns it off.
- **Approve all:** `/update list`, the summary message and each host's list have an **Approve all** button. It shows exactly what would be deployed and asks first. One card then follows every deploy, and can cancel those that haven't started. Snoozed, waiting, held and automatic updates, versions that failed or were rolled back before, and ddum's own updates are left out.
- **Logs with failures:** a failed update, or trouble after one, shows the container's last 20 log lines, so you can often see why without opening a terminal. Known secrets are masked on the host first. `SHARE_LOGS: "false"` on an agent turns this off.
- **Mentions for problems:** ddum mentions you when an update fails, when a container has trouble after one, and when a host goes offline (except in maintenance mode), and at no other time. `MENTION_DISCORD_IDS` says whom; by default everyone in `AUTHORIZED_DISCORD_IDS`.
- **Old cards are tidied:** when a newer version is posted, the stack's earlier message loses its buttons and links to the new one.
- **`/policy list`** shows every policy you have set, in one place.

### Fixes

- **A version you rolled back isn't deployed again by itself.** With an automatic policy, rolling back an update that had deployed successfully put the same version straight back. It now waits for your approval; a newer version still deploys automatically.
- **Docs:** the examples used 0.11.0 images, and the operator guide still said shared tag variables aren't supported.

Dependencies: modernc.org/sqlite 1.64.0.

## 0.14.1 (2026-12-31)

A security update for the Go standard library and `golang.org/x/net`.

**Upgrading:** no database changes. Update the bot and the agents; both are built with Go.

- **Go 1.27.5 and `golang.org/x/net` 0.64.0** fix four vulnerabilities in code ddum uses: GO-2026-7052 and GO-2026-7051 (high CPU use in `net/http`), GO-2026-7049 (HTTP/2 connection reuse through an HTTPS proxy) and GO-2026-7038 (high memory use when decoding JSON).
- **Docker client library 0.6.4**, and the agent image is now based on **Alpine 3.25**.

## 0.14.0 (2026-12-05)

**Upgrading:** update the bot and every agent together. The bot no longer accepts protocol 1, so an agent older than 0.11 (or one that has never presented its own key) is refused until it is updated: check `/host show` lists a key fingerprint for every host first. Migrations 9 and 10 run at start-up; the bot copies the database to `ddum.db.before-schema-9` first.

- **Agents update from Discord:** an agent's update arrives as its own message, like the bot's. Approving it starts a short-lived helper container that replaces the agent, checks the new one comes up healthy, and puts the old one back if not. Agents update themselves from 0.14 on; this upgrade to 0.14 is the last one by hand.
- **Protocol 1 removed:** agents sign with their own key (protocol 2, since 0.11). A protocol 1 request gets `426` with a word to update the agent.
- **Tag patterns:** `/policy set tag_pattern:` takes a regular expression with a `version` group for tags that hold several versions, such as Immich's `14-vectorchord0.4.3-pgvectors0.2.0`. The group is the version followed; the rest of the pattern says what may change.
- **Shared tag variables:** services whose image tag comes from one `.env` variable or YAML anchor, such as Immich's `IMMICH_VERSION`, are updated together, once both have an update to the same tag. Before, they were held for a manual update.
- **Purge:** rollback images of deployments that can no longer be rolled back are removed, with the old image itself when nothing else uses it. Weekly on Sunday at 03:00 by default; `/purge schedule` changes it with menus (or a cron expression), and `/purge run` purges now after a preview. Each purge posts one report with the space freed per host. Needs the new agent; older agents are skipped and named in the report.
- **Cards list each container on two lines:** its name, then `from → to` below it. Versions are no longer cut to 10 characters, so `3.1.0.5790 → 3.1.0.5813` no longer shows as `3.1.0.579… → 3.1.0.579…`, and the list fits a phone. A state or result (OK, Failed) shows only when the containers differ.
- Dependencies: goose 3.30.2, modernc.org/sqlite 1.63.0, and a newer distroless base image for the bot. CI: setup-go 7.1.0 and cosign-installer 4.1.4; the release also runs the end-to-end rig on arm64 before it publishes.

## 0.13.1 (2026-12-02)

A security update for the bot's Discord connection.

**Upgrading:** no database changes. Only the bot uses the affected code; update the bot. The agents can stay on 0.13.0.

- **gorilla/websocket moved past GO-2026-6278** (a weak random number generator for WebSocket mask keys), to the commit that fixes it. The bot's Discord connection (through discordgo) used the affected code. No release of gorilla/websocket has the fix yet, so it's pinned to that commit.

## 0.13.0 (2026-12-02)

Fixes from three code reviews: rollbacks, Portainer stacks, Compose edits and image tags.

**Upgrading:** no database changes. Bot and agent both change; update the bot, then the agents (most fixes are in the agent). If you roll back, 0.12.0 starts on the same database.

Fixes from a code review (2026-11-29), each checked against the code first:

### Fixes

- **An automatic rollback isn't lost when the bot restarts.** The bot looks again at deployments that failed in the last hour, at start-up and every minute, and queues the rollback their policy wants if it hasn't been. A rollback already queued, or any later operation, stops it repeating.
- **A Portainer stack saved while an update was being prepared isn't overwritten.** Just before sending the stack file and variables, the agent reads them again; if someone changed them in Portainer meanwhile, it stops with nothing sent. Rollbacks check the same way.
- **A Git-based Portainer stack whose branch moved is reported.** Portainer redeploys from the branch, so new commits come along with the image; when the deployed commit changes, the update completes (it's verified like any other) with a warning saying which commits, rather than passing as the image update alone.
- **A failed Compose edit puts back the files already edited**, for updates and rollbacks, so a later manual `docker compose up` doesn't apply half an update.
- **A service scaled after the update was planned isn't updated**, and verification fails if a target has more than one container, instead of checking only the first.

Fixes from a second code review (2026-11-29, Claude's code-review skill):

- **A cancelled automatic rollback stays cancelled.** The minute-by-minute sweep above skips a deployment that already had a rollback in any state, so one someone cancelled (or that expired) isn't queued again.
- **A Portainer update or rollback is checked before any image tag moves.** The stack (and, for an update, the replica count) is checked after the pulls and before tagging, so a refusal leaves the host as it was; a change caught at the last check, after the tags moved, is a failure with something changed, so the stack is held and a rollback can follow.
- **A Git-based stack's variables are checked before its redeploy**, as a file stack's already were, so a variable changed in Portainer during the pulls isn't undone.
- **A rollback whose `docker compose up` fails puts the Compose files back** when no container changed, as an update already did.
- **Putting edited files back tries every file** and names each one that couldn't be, and when a rollback puts all its edits back before anything else changed, it counts as nothing changed (no hold, no needless rollback).
- **A protocol 1 request can't be replayed:** its signature stands in for the nonce protocol 1 doesn't have.

Fixes from a third code review (2026-12-02):

- **A digest mismatch leaves every tag as it was.** The pulled image's digest is checked before any tag moves; before, the tag had already moved, so the next unrelated `docker compose up` could start the unapproved image. If a later tag fails, the tags already moved are put back.
- **Putting Compose files back after a failed rollback tries every file**, not only those before the first one that failed.
- **A failed container list just before updating stops the update** instead of skipping the replica check.
- **A retag that fails during a Compose rollback puts the edited files back.**
- A Portainer refusal's message reads right for a rollback as well as an update.

## 0.12.0 (2026-11-26)

More tag styles are tracked by version.

**Upgrading:** no database changes. The new tag matching is in the bot, so update the bot; the agents can follow in any order. If you roll back, 0.11.0 starts on the same database.

### Changes

- **More version tags.** Single-number tags (`valkey:9`, `redis:7-alpine`), tags with a word prefix (`release-1.2.3`, `version-4.0.20.3014`), dashed dates (`2026-11-20`), and tags with a build hash (Plex's `-b3b13e506`) are now tracked by version. A floating major such as `redis:7-alpine` can now be offered `8-alpine`, which still needs approval. To keep the old behaviour, set `tag_track` to `same-major` on that container.
- **Fixes:** a database read that failed partway is now reported, where five places could take it for a shorter result. `/policy` now says it takes a group as well. Messages about rollbacks no longer mention saved files, which snapshots haven't kept since 0.10.

## 0.11.0 (2026-11-16)

New major versions are now offered by default, with security updates to Go and its dependencies.

**Upgrading:** update the bot first, then each agent. The bot's database moves to schema 8 at startup, and a copy is kept first as `ddum.db.before-schema-8`. If you roll back, 0.10.1 still starts on that database.

### Changes

- **New major versions are offered by default.** `tag_track` now defaults to `any`, so a container on `6.4.4` is offered `7.0.3`, where it used to stay on 6.x. On upgrade, a global `tag_track` of `same-major` becomes `any`. Other global values and every narrower policy stay as they are. With the default `mode: manual` a major upgrade still waits for approval. To stay within a major version, use `/policy set tag_track:same-major` for a container, stack, host, or everything.
- **Security updates:** Go 1.27.4 fixes a vulnerability in `net/http` (GO-2026-6859), and `klauspost/compress` 1.20.4 fixes a panic on crafted input (GO-2026-6865). Every other dependency is on its current release.
- **Base images:** the bot runs on `distroless/static-debian13`, and the agent on the current Alpine 3.24.
- **A deploy stops if its snapshot can't be recorded.** The agent's journal must hold the snapshot before any container is recreated, so a restarted agent can still restore the stack. Before, a failed journal write was ignored.

## 0.10.1 (2026-11-03)

A maintenance release. Nothing in how ddum behaves has changed.

### Changes

- **Dependencies:** the Docker API client, the database driver, the migrations library and the config parser are updated to their current releases.
- **Build and release tooling:** the GitHub Actions and Docker actions used by CI and releases are updated to their current major versions.
- **Release workflow:** a tag with a suffix, such as `v0.10.1-rc.1`, now runs as a pre-release. It never moves `:latest`.

## 0.10.0 (2026-11-03)

The first public release, as a beta. Mostly safety and security.

**Upgrading from 0.9:** update the bot first, then each agent. Agents on 0.9 keep working until you do. Each agent's key is pinned when it first connects on 0.10. If your Compose stacks use `~`, `${HOME}`, or variables from your shell, read [the first item below](#deploys-cant-quietly-change-a-stack): those stacks now need `STACK_ENV_` settings on their agent, and a deploy is refused until then. Stacks managed through Portainer aren't affected.

### Deploys can't quietly change a stack

- **A Compose deploy could move a stack's data.** The agent ran `docker compose` with its own environment, so `~/data` or `${HOME}/data` could come back mounted from `/root/data`, with an empty folder, while the card said ✅ Deployed. Variables from your shell were lost, and a rollback didn't undo it. Now the agent checks first that Compose would recreate the service as it runs now, and refuses, naming what would change, if it wouldn't. Give a stack what it needs with `STACK_ENV_<NAME>` on the agent.
- **A rollback lost edits made since the deploy.** It wrote back whole copies of the Compose file and `.env`, or a Portainer stack's file and variables, so a rotated password went back to its old value. A rollback now changes the tag and nothing else.
- **A stack Compose can't load from the agent**, such as one with an `env_file` outside the mounted folders, is refused before anything changes, with the reason on the card. If `docker compose up` fails and no container changed, the file edit is undone.
- **A refused rollback** no longer holds the stack, since nothing changed.
- **A check right after a rollback could lose an update**, so an update group could be offered, and deployed, with a member missing. A check now waits for hosts that just finished an operation to report what they run.

### Security

- **Every agent has its own key, and so does the bot.** The shared key used to do everything, so root on one host could pose as another host's agent, and with a position on the network forge commands. It now only introduces a new agent. Keys are pinned on first contact, and a key change asks in Discord.
- **Someone on the network could forge parts of a response** with no key at all, enough to park an agent for a week or make it discard a deploy's result. Responses now cover their status and `Retry-After`, and a request that fails verification gets no signature. `Retry-After` is capped at 5 minutes.
- **Requests can't be replayed**: each carries a nonce.
- **Stacks can no longer read the agent's secrets** through variables such as `${AGENT_SHARED_KEY}`.
- **Snapshots no longer keep copies of your files**, which could hold secrets long after you rotated them. Copies from earlier versions are deleted when the agent starts.
- **Failure output hides values from env files and Portainer variables** before it reaches the database or Discord.
- **An image's own labels are no longer instructions**, so an image can't hide its own updates with `ddum.ignore`, or take over another stack by claiming its Compose labels.
- **The test mode with a fake Discord is gone from release images.** It let anyone with the shared key act as any Discord user, if enabled.
- **The database is private to the bot**, including one an earlier version made, and backups too. It's copied before any schema change.
- **`PORTAINER_CA_FILE`** trusts Portainer's certificate properly. `PORTAINER_INSECURE_TLS` now warns.
- A panic in a Discord handler no longer stops the bot. Requests that fail verification are logged at most once a minute per address, and a large unsigned body is refused sooner.

### New

- **`linux/arm64`:** images are published for it, and arm64 hosts can be approved. They're offered the newest version with a build for them.
- **Local builds on Docker's containerd image store** are recognised. They used to fail every check. On Docker 29.1, a running image whose tag moved no longer looks like a local build and silently stops getting updates. A new update of an image its repository doesn't hold waits for a person, and the card warns that it may be a local build.
- **Versions outside `tag_track` are mentioned:** a calendar-versioned image used to stop at the end of the year in silence. `/container show` and update cards now say a newer version exists. It's never deployed without you changing the policy.
- **Private registries:** the guide now covers logging agents in as well as the bot.

### Fixed

- The docs installed an old version, and said some things that weren't true: see the [operator guide](docs/operator-guide.md).

## 0.9.11 (2026-11-02)

A failed automatic deploy is no longer retried without end. ddum follows changes made by hand instead of offering to undo them. Operations that can't finish no longer block their host for good. Works with Docker's containerd image store. Edits keep a file's owner and mode.

## 0.9.10 (2026-10-29)

Daemon "not found" answers are recognised with the current Docker client, and a failed discovery no longer marks a host's stacks as missing.

## 0.9.9 (2026-10-27)

Same-version builds on `ghcr.io` and `lscr.io` are ordered by when they were pushed, which follows a publisher restarting its build counter.

## 0.9.8 (2026-10-25)

Fixed the remaining `ghcr.io` rate limiting, by extending tag lists and storing them. Rate-limited checks are retried in the same cycle. Checks failing for a day, and agents on a different version from the bot, are reported in Discord.

## 0.9.7 (2026-10-15)

`GHCR_TOKEN` logs the bot and agents in to `ghcr.io` and `lscr.io`.

## 0.9.6 (2026-10-15)

Less registry traffic: one login per registry, paced requests, and tag lists reused while `latest` stays put.

## Earlier

0.9.5 and before were early development.
