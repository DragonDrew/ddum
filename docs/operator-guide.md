# ddum operator guide

This guide covers running ddum after the [README quickstart](../README.md#setup): Discord setup in detail, adding hosts, Portainer, mounts, network exposure, secrets, labels, and backups. For problems, see [troubleshooting](troubleshooting.md).

## Contents

- [How the pieces fit](#how-the-pieces-fit)
- [Discord](#discord)
  - [The bot application](#the-bot-application)
  - [The notification channel must be private](#the-notification-channel-must-be-private)
  - [Who can do what](#who-can-do-what)
  - [Command visibility](#command-visibility)
- [More hosts](#more-hosts)
  - [An agent as a Portainer stack](#an-agent-as-a-portainer-stack)
- [Network exposure](#network-exposure)
- [Mounts and allowed roots](#mounts-and-allowed-roots)
  - [Common layouts](#common-layouts)
- [Variables your stacks need](#variables-your-stacks-need)
- [Portainer](#portainer)
  - [Updating Portainer itself](#updating-portainer-itself)
- [Secrets](#secrets)
- [Labels](#labels)
- [Approving everything at once](#approving-everything-at-once)
- [Problems: mentions and logs](#problems-mentions-and-logs)
- [Waiting before an update](#waiting-before-an-update)
- [Watching after an update](#watching-after-an-update)
- [Scheduled deploys](#scheduled-deploys)
- [Purging old images](#purging-old-images)
- [Private registries](#private-registries)
- [Updating ddum itself](#updating-ddum-itself)
- [Backups and retention](#backups-and-retention)
- [Renamed and moved stacks](#renamed-and-moved-stacks)
- [Configuration reference](#configuration-reference)

## How the pieces fit

```text
 Discord  ◄──── gateway ────►  ddum-bot  ◄──── HTTP, HMAC-signed ────  ddum-agent (one per Docker host)
                               SQLite DB                                Docker socket, your stack files
                               registry checks                          Portainer API (optional)
```

- **One bot.** It talks to Discord and the registries, stores everything in SQLite, and decides *what* should run.
- **One agent per Docker host.** It discovers stacks, reports them, and decides *how* to deploy what you approved. Agents poll the bot. The bot never connects to an agent, so agents need no open port.
- **An agent refuses anything unsafe,** whatever the bot asks for. It never runs a command built from strings the bot sent. It never deploys a container it did not discover itself, and never changes an image's repository. It accepts only images pinned by digest, never edits files outside `COMPOSE_ALLOWED_ROOTS`, and never touches a protected container. A compromised bot therefore cannot run arbitrary commands on your hosts. It could still ask for any published version of an image a container already uses. See the [security guide](security.md).

## Discord

### The bot application

The application needs:

| Setting | Value |
|---|---|
| OAuth2 scopes | `bot`, `applications.commands` |
| Bot permissions | View Channels, Send Messages, Embed Links, Read Message History (`84992`) |
| Privileged gateway intents | none |
| Public Bot | off, so nobody else can add it to their server |

The bot serves exactly one server (`DISCORD_GUILD_ID`) and posts to exactly one channel (`NOTIFICATION_CHANNEL_ID`). Slash commands are registered for that server at every startup, so changes appear immediately.

### The notification channel must be private

The channel shows host names, stack names, images, and digests: an inventory of what you run. **Make it private** and allow only the bot and the people who approve updates.

1. Channel settings → **Permissions** → turn on **Private Channel**, or deny **View Channel** to `@everyone`.
2. Add the bot, and each approver or a role holding them.

At startup the bot checks whether `@everyone` can view the channel. If so, it logs a warning and posts **🔓 This channel is public** once.

### Who can do what

- Only users listed in `AUTHORIZED_DISCORD_IDS` can do anything, including read-only commands such as `/stack list`. Everyone else gets "You are not authorized." This also applies to buttons: anyone in the channel can click one, but only an authorized user's click does anything.
- **Replies are cards in the channel.** A command run in the notification channel answers with a card there, so the other approvers see it too. Its buttons edit the same card, and ddum keeps editing it as things happen:
  - `/update check` shows "Checking…", then what is waiting for approval, with **Review**.
  - **Approve** turns an update card into "⏳ Deploy queued" with **Cancel**, then into the result with **Roll back**.
  - **Snooze**, **Roll back**, and the other confirmations happen on the card, and **Back**, **Keep**, or **Cancel** put it back.

  When a newer version is posted for a stack, its earlier message is marked as replaced, with a link to the new one and no buttons.

  Errors, and every reply to a command run in another channel, stay private to the person who ran it. Cards are tracked in the database, so they keep updating across bot restarts, including a bot update's own result.
- Destructive actions ask for confirmation first. These are rollback, removing a host, deleting a group, merging stacks, unsnooze-all, **Approve all**, and approving a bot update.
- Secrets are never accepted through Discord.

To change who is authorized, edit `AUTHORIZED_DISCORD_IDS` and run `docker compose up -d ddum-bot`.

### Command visibility

The commands are registered so that only server admins see them by default. This only hides them; the actual check is `AUTHORIZED_DISCORD_IDS`. To show the commands to an approver who is not an admin:

1. **Server Settings → Integrations →** your ddum app.
2. Under **Roles & Members**, add the approver, or a role they hold.

The person also needs to be in `AUTHORIZED_DISCORD_IDS`. Without it, they see the commands but every one of them is refused.

## More hosts

Run one agent on each additional Docker host. Agents connect to the bot, so the bot's port must be reachable from them (see [network exposure](#network-exposure)).

1. **Publish the bot's port on its LAN address.** In the bot's `compose.yaml`, add:

   ```yaml
       ports:
         - "192.168.1.10:8080:8080"   # the bot host's LAN IP, never 0.0.0.0 on an internet-facing host
   ```

2. **Give the new host the same agent key.** Copy the `AGENT_SHARED_KEY` value from the bot host's `.env` into a `.env` next to the new agent's `compose.yaml` (`chmod 600`), over a secure channel.
3. **Generate a new agent ID** on the new host with `docker run --rm ghcr.io/dragondrew/ddum-agent:0.15.0 gen-id`, and put it in that `.env` as `AGENT_ID`. Every host needs its own ID.
4. **Write the agent's `compose.yaml`:**

   ```yaml
   name: ddum-agent
   services:
     ddum-agent:
       image: ghcr.io/dragondrew/ddum-agent:0.15.0
       restart: unless-stopped
       labels:
         ddum.self: "agent"
       environment:
         BOT_URL: http://192.168.1.10:8080
         AGENT_SHARED_KEY: ${AGENT_SHARED_KEY:?set it in .env}
         AGENT_ID: ${AGENT_ID:?set it in .env}
         HOST_DISPLAY_NAME: second-host
         COMPOSE_ALLOWED_ROOTS: /opt/stacks
         STACK_ENV_HOME: ${HOME}   # see "Variables your stacks need"
       volumes:
         - /var/run/docker.sock:/var/run/docker.sock
         - ddum-agent-data:/data
         - /opt/stacks:/opt/stacks
   volumes:
     ddum-agent-data:
   ```

5. **Start it** with `docker compose up -d`, then **approve the host** from the message in the channel.

### An agent as a Portainer stack

On a host that Portainer manages, including one that runs only `portainer_agent`, you can deploy the agent from Portainer instead.

**How it works:** one ddum agent per Docker host manages that host's containers. The agent does not need to run on the Portainer server: it calls the server's API for stacks on its own host.

1. **Open the host in Portainer:** in the Portainer that manages that host, open the host's environment and go to **Stacks → Add stack**.
2. **Paste this stack:**

   ```yaml
   services:
     ddum-agent:
       image: ghcr.io/dragondrew/ddum-agent:0.15.0
       restart: unless-stopped
       labels:
         ddum.self: "agent"
       environment:
         BOT_URL: http://192.168.1.10:8080           # the bot's LAN address
         AGENT_SHARED_KEY: ${AGENT_SHARED_KEY}
         AGENT_ID: ${AGENT_ID}
         HOST_DISPLAY_NAME: ${HOST_DISPLAY_NAME}
         PORTAINER_URL: ${PORTAINER_URL}             # the Portainer server, e.g. https://192.168.1.20:9443
         PORTAINER_TOKEN: ${PORTAINER_TOKEN}
         PORTAINER_ENDPOINT_ID: ${PORTAINER_ENDPOINT_ID}
         PORTAINER_INSECURE_TLS: "true"             # Portainer's self-signed certificate; see "Portainer" for the safer way
       volumes:
         - /var/run/docker.sock:/var/run/docker.sock
         - ddum-agent-data:/data
   volumes:
     ddum-agent-data:
   ```

3. **Fill in the stack's Environment variables in Portainer:**
   - `AGENT_SHARED_KEY`: the same key as the bot's.
   - `AGENT_ID`: a new UUID for this host, from `docker run --rm ghcr.io/dragondrew/ddum-agent:0.15.0 gen-id` or PowerShell's `[guid]::NewGuid().ToString()`.
   - `HOST_DISPLAY_NAME`: the name shown in Discord.
   - `PORTAINER_URL`, `PORTAINER_TOKEN`, and `PORTAINER_ENDPOINT_ID`: the Portainer server, an access token from it, and this host's environment ID. The ID is the number in Portainer's URL when the environment is open.
4. **Deploy, then approve:** deploy the stack, then approve **New host wants to register** in Discord.

**Worth knowing:**
- **No stack folders to mount:** Portainer keeps the stack files on its server, so the agent needs no stack folders. Mount a folder (at the same path) and set `COMPOSE_ALLOWED_ROOTS` only for plain Compose projects kept on that host.
- **Variables are visible in Portainer:** Portainer stores the stack's variables and shows them to its admins.
- **Upgrading the agent:** from 0.14, approve its **🖥️ ddum agent update available** message in Discord (see [Updating ddum itself](#updating-ddum-itself)). An older agent is upgraded once by hand: change the image tag in the stack in Portainer.
- **`portainer_agent` itself:** started with `docker run`, ddum lists it but never redeploys it, because it is not part of a stack. Either label it `ddum.protected=true` or `ddum.ignore=true` to silence its update notices, or run it as a plain Compose project so ddum can update it: see [Updating Portainer itself](#updating-portainer-itself).

A host that registers stays `pending` and gets no commands until someone approves it. Each host's name is only a label; you can change it later with `/host rename`.

To retire a host, run `/host remove`. To move a host's identity to a reinstalled machine with a new agent ID, run `/host reassign-agent`.

## Network exposure

**The agent-to-bot protocol is plain HTTP.** Every request and response is signed, so it cannot be forged or altered, but it is not encrypted: anyone on the path can read your inventory.

- **One host:** publish no port at all. The agent reaches the bot as `http://ddum-bot:8080` over the Compose network. This is the quickstart's setup.
- **Several hosts on one LAN:** bind the published port to the bot host's **LAN address**, such as `192.168.1.10:8080:8080`. A bare `8080:8080` listens on every interface, including any public one.
- **Never port-forward or expose the port to the internet.**
- **Hosts on different networks:** connect them over a private overlay, such as WireGuard or Tailscale, and bind to that interface. ddum has no built-in TLS, though a reverse proxy can add it as long as it doesn't change request paths: `BOT_URL` accepts `https://`.

Requests carry a timestamp and are refused if it is more than 5 minutes off the bot's clock, so keep every host's clock in sync (see [troubleshooting](troubleshooting.md#clock-problem)).

## Mounts and allowed roots

To deploy a Compose stack, the agent edits the image tag in its files and runs `docker compose` against them. For this it needs to see the files **at the same path as on the host**. Compose records the host path of each project, and the agent uses that path.

```yaml
    environment:
      COMPOSE_ALLOWED_ROOTS: /opt/stacks,/srv/compose
    volumes:
      - /opt/stacks:/opt/stacks       # same path on both sides
      - /srv/compose:/srv/compose     # read-write: the agent edits tags here
```

- **Allowed roots.** `COMPOSE_ALLOWED_ROOTS` lists the directories the agent may edit, comma-separated. It checks every file after resolving symlinks, and refuses one outside these directories.
- **Read-write mounts.** The agent changes only the one tag value, either in the YAML or in a `.env` line. It keeps the rest of the file byte for byte and takes a snapshot first.
- **Stacks outside the allowed roots** are still listed and checked for updates. They show as Held, with the reason "manual update required".
- **Dockge and similar tools,** which keep plain Compose files in a directory, need nothing special: list that directory as a root and mount it.
- **Standalone containers,** started with `docker run`, are listed and checked but never deployed; update them by hand.
- **Every file a stack uses** must be visible to the agent at the same path, including an `env_file` or `include` outside the project folder. Otherwise ddum refuses to deploy it, and says which file. Bind-mount sources are the exception: Docker resolves those on the host, so they can be anywhere.

### Common layouts

Each layout shows the agent's `environment` and `volumes`. The agent's other settings stay as they are.

**A folder per stack under `/opt/stacks`** (the default in [`compose.example.yaml`](../compose.example.yaml), and Dockge's default):

```text
/opt/stacks/
  ddum/compose.yaml          ddum itself: here, the bot can be updated from Discord
  nextcloud/compose.yaml
  nextcloud/.env
  jellyfin/compose.yaml
```

```yaml
    environment:
      COMPOSE_ALLOWED_ROOTS: /opt/stacks
    volumes:
      - /opt/stacks:/opt/stacks
```

**Stacks in more than one place,** such as an older folder and your home folder:

```yaml
    environment:
      COMPOSE_ALLOWED_ROOTS: /opt/stacks,/srv/compose,/home/you/apps
    volumes:
      - /opt/stacks:/opt/stacks
      - /srv/compose:/srv/compose
      - /home/you/apps:/home/you/apps
```

**A Portainer host.** Portainer's stacks need no root. Add one only for plain Compose projects on the host, such as Portainer itself ([Updating Portainer itself](#updating-portainer-itself)):

```yaml
    environment:
      PORTAINER_URL: https://192.168.1.20:9443
      PORTAINER_TOKEN: ${PORTAINER_TOKEN:?set it in .env}
      PORTAINER_ENDPOINT_ID: ${PORTAINER_ENDPOINT_ID:?set it in .env}
      COMPOSE_ALLOWED_ROOTS: /opt/portainer
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - ddum-agent-data:/data
      - /opt/portainer:/opt/portainer
```

**Things that don't work as roots:**

- **A path that differs inside the agent,** such as `- /opt/stacks:/stacks`. Compose records the host path, and the agent looks there.
- **A read-only mount** (`:ro`). The agent has to write the new tag.
- **A root that doesn't cover the whole stack.** If a stack's `env_file` is in `/etc/myapp`, list `/etc/myapp` too, or move the file into the stack's folder.

To check a stack, run `/stack show`. A stack outside the roots shows the reason it can't be deployed, with what to change ([troubleshooting](troubleshooting.md)).

## Variables your stacks need

The agent runs `docker compose` in its own container, so it has neither your shell nor your home folder. Compose fills in a stack's variables from its environment first, then from `.env`. So a stack that relies on your shell, such as `~/data:/data`, `${HOME}/data:/data` or a variable you exported, would come back different if the agent recreated it as things stand.

**ddum checks this before every Compose deploy.** If recreating a service would change its mounts or variables, it refuses, changes nothing, and names what would change. The agent's own settings and secrets never reach Compose.

To give stacks what they need, add `STACK_ENV_<NAME>` to the agent, and Compose sees `<NAME>`:

```yaml
    environment:
      STACK_ENV_HOME: ${HOME}       # ~ and ${HOME} resolve as they do for you
      STACK_ENV_PUID: "1000"        # anything else you export in your shell
```

`${HOME}` here is filled in when you start the agent, with your own home folder. Better still, put a stack's values in its own `.env`, so nothing depends on who starts it.

Portainer stacks aren't affected: Portainer runs Compose itself, with the stack's own variables.

## Portainer

Stacks that Portainer manages are updated through the Portainer API, so the agent needs no access to their files.

1. **Create an access token** in Portainer: **My account → Access tokens → Add access token**. Use a user that can update the stacks.
2. **Find the environment ID:** open the environment in Portainer; the number in the URL (`#!/3/docker/...`) is the ID.
3. **Put the token and the environment ID in that host's `.env`** as `PORTAINER_TOKEN` and `PORTAINER_ENDPOINT_ID`. They belong to that host's agent only; the bot never sees them.
4. **Add to the agent:**

   ```yaml
       environment:
         PORTAINER_URL: https://portainer.lan:9443
         PORTAINER_TOKEN: ${PORTAINER_TOKEN:?set it in .env}
         PORTAINER_ENDPOINT_ID: ${PORTAINER_ENDPOINT_ID:?set it in .env}
         PORTAINER_INSECURE_TLS: "true"   # only for Portainer's self-signed certificate
   ```

   `PORTAINER_CA_FILE` is the safer way to use a self-signed certificate: mount the certificate into the agent and name the file. `PORTAINER_INSECURE_TLS` accepts any certificate, so the token goes to whoever answers, and the agent logs a warning.

   If Portainer runs on the same host and is published only on the host, use `PORTAINER_URL: https://host.docker.internal:9443` and add `extra_hosts: ["host.docker.internal:host-gateway"]` to the agent.

**What happens on deploy:**

- **File-based stacks:** the agent edits the tag in the stack file, or in the stack's environment variables, and has Portainer redeploy the stack. Portainer recreates only the services whose image changed.
- **Git-based stacks:**
  - updates that keep the same tag, such as `latest` getting a new digest, are deployed with a Git redeploy;
  - **tag changes are held,** because the file lives in your Git repository. Change the tag there; the message links the release notes.

### Updating Portainer itself

Portainer and its agents are usually started with `docker run`, so ddum lists them and checks them for updates, but can't deploy them. You can either:

- **update them by hand,** and label them `ddum.protected=true` so ddum never stops them, or `ddum.ignore=true` to hide their notices too; or
- **let ddum update them,** by running each one as a plain Compose project under one of its agent's roots. ddum then offers each Portainer release like any other update.

For the second, put the server's file on the Portainer server's host:

```yaml
# /opt/portainer/portainer/compose.yaml
name: portainer
services:
  portainer:
    image: portainer/portainer-ce:2.45.4    # or portainer-ee; a version tag, not latest
    container_name: portainer
    restart: always
    ports:
      - "8000:8000"
      - "9443:9443"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - portainer_data:/data
volumes:
  portainer_data:
    external: true    # the volume your Portainer already uses; Compose never removes it
```

And put an agent's file on each host that runs one:

```yaml
# /opt/portainer/portainer-agent/compose.yaml
name: portainer-agent
services:
  portainer_agent:
    image: portainer/agent:2.45.4           # the same version as the server
    container_name: portainer_agent
    restart: always
    ports:
      - "9001:9001"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - /var/lib/docker/volumes:/var/lib/docker/volumes   # <Docker data root>/volumes
      - /:/host
```

Copy the ports, volumes and image from your current containers (`docker inspect portainer`), so nothing else changes. If Docker's data root isn't `/var/lib/docker` (`docker info --format '{{.DockerRootDir}}'`), use its `volumes` folder in the agent's file.

Then switch over, one host at a time:

1. **Give the host's ddum agent the root:** add `COMPOSE_ALLOWED_ROOTS: /opt/portainer` and the mount `- /opt/portainer:/opt/portainer` ([common layouts](#common-layouts)), then redeploy the agent. On a Portainer host, the agent's own stack is still changed in Portainer, before Portainer is moved.
2. **Back up Portainer's data**, the `portainer_data` volume, on the server's host.
3. **Replace the container.** Portainer's web UI, or that host's agent, drops for a few seconds:

   ```sh
   docker stop portainer && docker rename portainer portainer-old
   docker compose -f /opt/portainer/portainer/compose.yaml up -d
   ```

   For an agent, use `portainer_agent` and `/opt/portainer/portainer-agent/compose.yaml`. When it works, `docker rm portainer-old`.
4. **Optionally, stay on one major version:** `/policy set scope:stack target:portainer tag_track:same-major`, and the same for each host's `portainer-agent` stack.

**Worth knowing:**

- **Use a plain Compose project, not a Portainer stack.** As a Portainer stack, the server would be redeploying itself through the API that's doing the deploy. For an agent, a plain project also means a rebuilt host can be connected before Portainer is back.
- **Update the server first, then the agents to the same version.** An update group can't do this for you, because groups stay on one host.
- **If an update breaks the server,** roll it back from Discord: a plain Compose project doesn't need Portainer to roll back. Or put the old tag back in its `compose.yaml` and run `docker compose up -d` on the host.

## Secrets

Tokens, keys, and IDs go in a `.env` file next to `compose.yaml`, and `compose.yaml` references them as `${NAME}`. Compose reads `.env` from the project directory on its own, and substitutes each value only into the services that reference it, so every container gets only its own. Keep `.env` at `chmod 600` and out of any Git repository.

If you prefer Docker or Compose secrets, every secret variable also has a `_FILE` variant naming a file; if both are set, the file wins. These secrets never appear in logs, the database, or Discord. Values from your stacks' env files and Portainer variables are masked in failure output, and [log lines](#problems-mentions-and-logs) are masked further. A secret written straight into a Compose file can't be told from the rest of the file, so an error that quotes it can reach Discord. Keep secrets in env files.

| Secret | Who needs it | Variable |
|---|---|---|
| Discord bot token | the bot only | `DISCORD_TOKEN` |
| Agent shared key (≥ 32 characters; `openssl rand -hex 32`), which introduces a new agent | the bot **and** every agent | `AGENT_SHARED_KEY` |
| Portainer access token | only the agent on that Portainer's host | `PORTAINER_TOKEN` |
| GitHub token for `ghcr.io` and `lscr.io` (optional) | the bot, and any agent whose pulls should be logged in | `GHCR_TOKEN` (see [private registries](#private-registries)) |
| Other registry credentials | the bot, and the agent on any host that pulls those images | `DOCKER_CONFIG` (see [private registries](#private-registries)) |

Values from `.env` are ordinary environment variables, so anyone who can run `docker inspect` on the host can read them; that is anyone with Docker access, who could take over the host anyway.

**The shared key introduces new agents.** Anyone with it who can reach the bot can make a new host appear, but it gets nothing until someone approves it in Discord, and they can't pose as a host that already has a key.

**Each agent also has a key of its own,** made on first start and kept in its data volume, and the bot pins it at first contact. If an agent's key changes, Discord asks whether to accept the new one. See the [security guide](security.md#keys).

To rotate the shared key, change it on the bot and restart it. Existing agents don't use it any more, so only agents you add later need the new one.

## Labels

Labels are hints that ddum reads from your containers. Policies and groups are otherwise managed in Discord.

| Label | Effect |
|---|---|
| `ddum.ignore=true` | Listed, but never checked or updated. Overrides any policy. |
| `ddum.protected=true` | Never stopped or recreated by ddum. Use it for Portainer, databases you update by hand, and the like. |
| `ddum.group=<name>` | Puts the container in that update group when it is first seen. Removing it later in Discord is respected. |
| `ddum.stack=<name>` | Groups containers that have no Compose project into one stack. |
| `ddum.self=bot` / `ddum.self=agent` | Marks ddum's own containers. Required: see the quickstart. |

## Approving everything at once

`/update list` shows everything that is pending, on every host or on one with `host:`. **Approve all** under it lists what would be deployed, host by host, and asks before doing anything. The summary message and each host's list have the same button.

- **What is included:** updates that are pending approval, and groups that can be approved. Anything snoozed, held, still waiting out its `wait_days` or handled by an automatic policy is left out, and so are updates of ddum itself. A version you rolled back, or whose automatic deploy failed, is left out too: approve it on its own if you want to try it again.
- **Only what you saw:** if anything changed since the list was shown, nothing is approved and you get the new list.
- **Each stack is deployed on its own,** one at a time per host, with its own checks and rollback. A failure in one doesn't stop the others.
- **One card follows them all.** A deploy that fails also gets its own card, with **Roll back**. To undo one that worked, use `/rollback run`.
- **Cancel** on the card stops the ones that haven't started.

## Problems: mentions and logs

ddum mentions you in the channel, so Discord notifies you, when:

- an update or a rollback fails,
- a container has [trouble after an update](#watching-after-an-update), or
- a host goes offline, except in maintenance mode.

Nothing else mentions anyone. By default it's everyone in `AUTHORIZED_DISCORD_IDS`. Set `MENTION_DISCORD_IDS` on the bot to other user IDs, or to `none`.

**Log lines:** the first two also show the container's last 20 log lines. For a failed update they are on the result card and in `/history show`; for trouble after an update they join the message within a poll or so. This needs ddum-agent 0.15 or later.

**Logs can contain secrets.** Before anything leaves the host, the agent masks the values in your stacks' env files, in Portainer's variables and in the container's own environment, as well as anything that looks like a password, token or login. It can't recognise everything, such as a secret read from a file and logged without a name. Log lines are stored in the bot's database and posted in the channel. To keep a host's logs on the host, set `SHARE_LOGS: "false"` on its agent.

## Waiting before an update

A bad release is often fixed within a day or two. `wait_days` holds a new version back until ddum has known about it for that long:

```text
/policy set scope:global wait_days:3
```

- **While it waits,** there is no message and no automatic deploy. `/update list` shows it with ⏳ and when the wait ends.
- **When the wait ends,** ddum posts the usual message, or deploys the update if its policy is automatic.
- **If a newer version comes out meanwhile,** the wait starts again with that one, and you get one message, not two. An image released more often than `wait_days` would never get through, so after three waits in a row ddum asks you instead, and leaves the decision to you even if the policy is automatic.
- **To skip the wait,** for an urgent fix, use `/update approve`, or **Approve now** in `/update show`.
- **The age counts from when ddum found the version,** not from its release date, which registries don't reliably give.
- **A group** waits until every member's update is old enough.
- **ddum's own updates** don't wait.

It is off (0) unless you set it, at most 30 days, and works at every policy level.

## Watching after an update

A deploy counts as done once the new containers are healthy, or have stayed up for a short time. Some fail later. ddum keeps an eye on every container it updates for `watch_hours`, 24 unless you change it, and posts **⚠️ Trouble after an update** when one:

- has restarted 3 times or more since the update, or
- has been unhealthy, or stuck restarting, for 2 minutes.

The message has a **Roll back** button while a rollback is possible. ddum never rolls back by itself here: the app may have changed its data since the update in a way the old version can't read, and a rollback restores the image, not the data. The message shows the container's last log lines; look at those first.

Each container is reported once per update. The watch ends early if you roll back, update again, or change the container yourself. Change it with `/policy set watch_hours:` (up to 168), or turn it off with 0. Agents send restart counts every 5 minutes at the latest (`INVENTORY_INTERVAL_SECONDS`), so a report can take that long.

## Scheduled deploys

**Schedule** on an update card approves the updates now and deploys them later. Pick a whole hour in the next 24, such as 03:00, when nobody is using the app. The card turns into **⏰ Scheduled**, with **Cancel**, and becomes the result after the deploy.

- **Time zone:** the menu lists times in the bot's time zone. Set `TZ` on the bot to yours, such as `TZ: Australia/Sydney`. The card shows the chosen time in each viewer's own time zone.
- **Exact digest:** the deploy uses the digest you approved, even if the tag moves before then.
- **Queueing:** a scheduled deploy does not hold up other deploys on the host. At its time it waits for any deploy already running, then starts on the agent's next poll.
- **Expiry:** if the agent is offline at that time, the deploy expires after `COMMAND_EXPIRY_MINUTES` (60), counted from the scheduled time, and its updates become pending again.
- **Restarts:** scheduling survives restarts of the bot and agent. Maintenance mode does not pause a scheduled deploy, because it is a manual approval.

## Purging old images

Each deployment pins the images it replaced, so it can be rolled back. Once a later deployment or rollback on the same stack has started, the earlier one can't be rolled back any more, and its images only take up disk. A purge removes them.

- **What goes:** the rollback pin, and the old image itself when no container (running or stopped) uses it and nothing else tags it. The deployment you could still roll back keeps everything.
- **When:** weekly on Sunday at 03:00 in the bot's time zone (`TZ`), unless you change it. `/purge schedule` shows the schedule and its next runs, with menus for how often, which day and what time; **Set** saves it. `/purge schedule cron:` takes a five-field cron expression instead, or `off`.
- **Now:** `/purge run` lists what would go on each host and asks first.
- **The report:** each purge posts one message when every host has finished: per host, the snapshots, pins and images removed and the space freed, which is the drop in Docker's image disk usage, so shared layers count once. Hosts with nothing to remove, offline hosts (waited for up to 6 hours) and agents too old to purge are listed too.
- **Agents:** purging needs ddum-agent 0.14 or later. Older agents are skipped and named in the report.

## Private registries

The bot checks registries and needs registry credentials, and each agent needs them to pull. The agent runs in a container, so it doesn't see your host's Docker login unless you mount it.

### ghcr.io and lscr.io

Anonymous requests to `ghcr.io` are rate limited, and `lscr.io` (LinuxServer images) gets its tokens from `ghcr.io`, so checks of many such images can be refused with "rate limited by registry". A GitHub token raises the limit:

1. Create a **classic** personal access token at github.com → Settings → Developer settings → Personal access tokens → Tokens (classic), with only `read:packages`. Fine-grained tokens don't work with `ghcr.io`.
2. Put it in `.env` as `GHCR_TOKEN`, and pass it to the bot and to each agent whose pulls should be logged in:

   ```yaml
       environment:
         GHCR_TOKEN: ${GHCR_TOKEN}
   ```

The token is used for `ghcr.io` and `lscr.io` only. The bot and agents log `ghcr_token_set=true` at startup. A wrong or expired token makes checks of those images fail with `DENIED`; replace it and recreate the containers.

### Other registries

1. On each host, log in to the registry with a config directory of its own:

   ```sh
   docker --config /opt/stacks/ddum/docker-config login registry.example.com
   ```

2. Mount that directory into the bot and into each agent that pulls those images, and point `DOCKER_CONFIG` at it:

   ```yaml
       environment:
         DOCKER_CONFIG: /config/docker
       volumes:
         - ./docker-config:/config/docker:ro
   ```

Without the bot's login, the image shows as untracked ("not found in its registry"). Without the agent's, the update is found but its deploy fails with `pull_failed`, and nothing changes.

## Updating ddum itself

- **The bot** is updated like any other container, but never automatically. Its update arrives as its own **🤖 ddum bot update available** message. Approving it asks for confirmation, because the bot restarts. The agent on its host deploys it. If the new bot does not come up healthy, the agent restores the previous one.
- **Agents** (0.14 and later) are updated from Discord too, never automatically. Each agent's update arrives as its own **🖥️ ddum agent update available** message; approving it asks for confirmation. The agent starts a short-lived helper container from its own image, which replaces the agent, checks that the new one comes up healthy, and puts the old one back if it doesn't. Deploys on that host wait meanwhile, usually a minute or two. Like the bot, an agent must run a published image pinned to a version, from a `compose.yaml` under its own `COMPOSE_ALLOWED_ROOTS` or from a Portainer stack. `ddum.protected=true` on the agent keeps it manual.
- **Agents before 0.14** can't update themselves: change the image tag in the agent's `compose.yaml` and run `docker compose up -d`, or edit its Portainer stack.

For the bot to be updatable, its `compose.yaml` must be under one of its agent's `COMPOSE_ALLOWED_ROOTS`, and it must run a published image pinned to a version (`ghcr.io/dragondrew/ddum-bot:0.15.0`, not `latest`). ddum can't see updates for an image you built locally.

**Upgrading across releases:** update the bot first, then each agent (from its Discord message, once it runs 0.14 or later). Read the [changelog](../CHANGELOG.md) first, for anything a release needs from you. Each release is signed: the [release workflow](../.github/workflows/release.yml) has the command to check a signature.

## Backups and retention

### Backups

Everything the bot knows lives in one SQLite file, `/data/ddum.db`, in the `ddum-bot-data` volume, including the private key agents know the bot by. Keep backups private. Back it up while the bot runs:

```sh
cd /opt/stacks/ddum
docker compose exec ddum-bot ddum-bot backup /data/backup-$(date +%F).db
docker compose cp ddum-bot:/data/backup-$(date +%F).db ./
```

`ddum-bot backup <path>` writes a consistent copy (SQLite `VACUUM INTO`) and refuses to overwrite an existing file. Copy the backup off the host. The image has no shell, so remove old backups from the volume with a helper container:

```sh
docker run --rm -v ddum_ddum-bot-data:/data alpine rm /data/backup-2026-01-01.db
```

**To restore:**

```sh
docker compose stop ddum-bot
docker run --rm -v ddum_ddum-bot-data:/data -v "$PWD":/backup alpine sh -c \
  'cp /backup/backup-2026-01-01.db /data/ddum.db && rm -f /data/ddum.db-wal /data/ddum.db-shm && chown 65532:65532 /data/ddum.db'
docker compose start ddum-bot
```

Before a schema change, the bot also copies its database to `/data/ddum.db.before-schema-<version>`.

If you lose the bot's database and have no backup, agents refuse the new bot, because its key has changed. Delete `bot_key` from each agent's data volume, restart it, and approve the hosts again.

Agents keep their key, journal and rollback snapshots in `ddum-agent-data`. Those volumes don't need backing up. If one is lost, the agent comes back as the same host because `AGENT_ID` is pinned in `compose.yaml`, with a new key, so Discord asks you to accept it. Rollback to deployments made before the loss is gone.

### Retention

- **Kept forever:** audit events, operations, updates, desired states, and snoozes.
- **Deleted after 180 days:** the step-by-step events of an operation. A daily job removes them; the operation itself and its outcome stay.
- **On the agents:** the agent's journal is kept for 7 days. Rollback snapshots are kept for the last 3 deployments of each stack (`SNAPSHOT_RETENTION_COUNT`), and a purge removes those that can no longer be used (see [Purging old images](#purging-old-images)).
- **Never deleted:** hosts, stacks, and containers that disappear are marked missing or removed, so their history and policies survive if they come back.

## Renamed and moved stacks

ddum identifies a Compose stack by its project name. If you rename a project, or move it to another host, ddum sees a new stack, and the old one goes missing. When a new stack shares at least 80 % of its service names with a stack that is missing on the same host, ddum posts **🔀 Was <old> renamed?** with a **Merge…** button.

Merging keeps the older stack's identity: its policies, groups, snoozes, and history. It takes over the new stack's name, host, and containers. A merge cannot be undone, so it asks for confirmation. You can also merge by hand with `/stack merge source:<stack> into:<stack>`.

A stack that is missing for more than 24 hours (`STACK_MISSING_GRACE_HOURS`) has its pending updates closed. If it comes back, ddum checks it again.

## Configuration reference

### Bot

| Variable | Default | Notes |
|---|---|---|
| `DISCORD_TOKEN` / `_FILE` | required | Secret |
| `DISCORD_APPLICATION_ID` | required | |
| `DISCORD_GUILD_ID` | required | Your server |
| `NOTIFICATION_CHANNEL_ID` | required | A private channel |
| `AUTHORIZED_DISCORD_IDS` | required | Comma-separated user IDs |
| `AGENT_SHARED_KEY` / `_FILE` | required | Secret, ≥ 32 characters |
| `DATABASE_PATH` | `/data/ddum.db` | Never on a network share |
| `LISTEN_ADDRESS` / `LISTEN_PORT` | `0.0.0.0` / `8080` | Inside the container; restrict where the port is published |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `REGISTRY_CHECK_INTERVAL` | `6h` | Go duration |
| `REGISTRY_CONCURRENCY_PER_HOST` | `4` | Parallel requests per registry |
| `DOCKER_CONFIG` | unset | Directory with registry `config.json` |
| `GHCR_TOKEN` / `_FILE` | unset | GitHub token (classic, `read:packages`) for `ghcr.io` and `lscr.io` |
| `COMMAND_LEASE_SECONDS` | `120` | How long an agent holds a command before it can be handed out again |
| `COMMAND_EXPIRY_MINUTES` | `60` | A command not started by then expires |
| `STACK_MISSING_GRACE_HOURS` | `24` | |
| `MENTION_DISCORD_IDS` | everyone in `AUTHORIZED_DISCORD_IDS` | Comma-separated user IDs to mention when there is a problem, or `none` |
| `NOTIFY_INDIVIDUAL_LIMIT` | `5` | More new stacks than this in one check are posted as a single summary |
| `TZ` | `UTC` | The time zone of the times **Schedule** offers, for example `Australia/Sydney`; storage is always UTC |

### Agent

| Variable | Default | Notes |
|---|---|---|
| `BOT_URL` | required | `http://ddum-bot:8080` on the bot's host, otherwise its LAN address |
| `BOT_PUBLIC_KEY` | learned on first contact | The bot's public key, to pin it from the start |
| `AGENT_SHARED_KEY` / `_FILE` | required | Same key as the bot |
| `AGENT_ID` | generated | Pin it: `ddum-agent gen-id` |
| `HOST_DISPLAY_NAME` | hostname | Renamable in Discord |
| `POLL_INTERVAL_SECONDS` | `30` | 3–300 |
| `INVENTORY_INTERVAL_SECONDS` | `300` | Full inventory at least this often; changes are sent on the next poll |
| `DATA_DIR` | `/data` | Journal, snapshots |
| `DOCKER_HOST` | `unix:///var/run/docker.sock` | |
| `ENABLED_PROVIDERS` | `portainer,compose,docker` | |
| `COMPOSE_ALLOWED_ROOTS` | unset | Required for Compose deploys |
| `STACK_ENV_<NAME>` | unset | Reaches `docker compose` as `<NAME>`. See [variables your stacks need](#variables-your-stacks-need) |
| `PORTAINER_URL`, `PORTAINER_TOKEN` / `_FILE`, `PORTAINER_ENDPOINT_ID` | unset | Set all three to use the Portainer provider |
| `PORTAINER_CA_FILE` | unset | PEM file of certificates to trust |
| `PORTAINER_INSECURE_TLS` | `false` | Accepts any certificate |
| `DOCKER_CONFIG` | unset | Directory with registry `config.json` for pulls |
| `GHCR_TOKEN` / `_FILE` | unset | Logs pulls from `ghcr.io` and `lscr.io` in |
| `SHARE_LOGS` | `true` | Send the last log lines of a container that failed. See [mentions and logs](#problems-mentions-and-logs) |
| `SNAPSHOT_RETENTION_COUNT` | `3` | Per stack |
| `LOG_LEVEL` | `info` | |

A host is shown **offline** once it has not polled for 90 seconds, or 3 poll intervals if that is longer.

## Limits

- **Shared tag variables** are updated only when every service using the variable (or YAML anchor) has an update to the same tag, so they never end up on different versions. A variable that is also used for something else isn't changed for you.
- **Multi-replica services** and **standalone `docker run` containers** are listed and checked, but you update them yourself.
- **32-bit ARM** hosts can't be approved.
- **Swarm and Kubernetes** aren't supported.
- **Roles:** everyone you authorize can do everything.
- **One Discord server** and one channel per bot.
