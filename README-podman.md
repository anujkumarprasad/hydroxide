# Hydroxide + Roundcube with Podman

A simple, copy-paste guide for running the Hydroxide ProtonMail bridge and the Roundcube webmail UI with **Podman** (no Docker, no `podman compose` provider needed).

Hydroxide translates standard protocols into ProtonMail API calls:

| Service | Address (local only) |
| --- | --- |
| Roundcube webmail | http://127.0.0.1:8000 |
| IMAP | 127.0.0.1:1143 |
| SMTP | 127.0.0.1:1025 |
| CardDAV | 127.0.0.1:8080 |
| Health check | http://127.0.0.1:8081/healthz |

---

## 1. Start what is already installed

If the pod and containers already exist (they were stopped at the time this guide was written):

```bash
podman pod start mail-pod
podman pod ps
podman ps --filter pod=mail-pod
```

Expected: `mail-pod` is **Running**, with `hydroxide` (healthy) and `roundcube` (Up).

Then open **http://127.0.0.1:8000**.

---

## 2. First-time setup (from scratch)

Only needed if you removed the pod/containers. Run these from the repository directory.

### 2.1 Build the Hydroxide image

From the repository root, build the image tagged `localhost/hydroxide:latest`. If a Hydroxide container already exists, building a new image does not upgrade that container: recreate only the Hydroxide container with the new image and the same `hydroxide-data` volume. Keep the Roundcube volumes and pod.

```bash
podman build -t hydroxide:latest .
```

### 2.2 Create the pod (owns the ports)

All containers in a pod share one network namespace, so Roundcube can reach Hydroxide at `127.0.0.1`.

```bash
podman pod create --name mail-pod --restart unless-stopped \
  -p 127.0.0.1:1025:1025 -p 127.0.0.1:1143:1143 \
  -p 127.0.0.1:8080:8080 -p 127.0.0.1:8081:8081 \
  -p 127.0.0.1:8000:80
```

### 2.3 Start Hydroxide

```bash
podman volume create hydroxide-data

podman run -d --name hydroxide --pod mail-pod \
  -v hydroxide-data:/root/.config/hydroxide \
  --health-cmd 'wget -qO- http://127.0.0.1:8081/readyz' \
  --health-interval 30s --health-timeout 5s --health-retries 3 --health-start-period 5s \
  localhost/hydroxide:latest
```

### 2.4 Start Roundcube

```bash
podman volume create roundcube-db
podman volume create roundcube-config

# Initialize a new config volume without overwriting an existing config.
podman run --rm -i -v roundcube-config:/cfg docker.io/library/alpine:3.21 \
  sh -c 'if [ ! -e /cfg/10-hydroxide.php ]; then cat > /cfg/10-hydroxide.php; fi' <<'PHP'
<?php
$config["junk_mbox"] = "Spam";
$config["imap_cache"] = "db";
$config["imap_cache_ttl"] = "5m";
PHP

podman run -d --name roundcube --pod mail-pod \
  -e ROUNDCUBEMAIL_DEFAULT_HOST=127.0.0.1 \
  -e ROUNDCUBEMAIL_DEFAULT_PORT=1143 \
  -e ROUNDCUBEMAIL_SMTP_SERVER=127.0.0.1 \
  -e ROUNDCUBEMAIL_SMTP_PORT=1025 \
  -v roundcube-db:/var/roundcube/db \
  -v roundcube-config:/var/roundcube/config \
  docker.io/roundcube/roundcubemail:latest
```

Roundcube uses the IMAP username and password for SMTP automatically (`smtp_user = %u`, `smtp_pass = %p`), so no extra mail config is required.
The optional database index cache reduces repeat IMAP lookups. Leave full message caching off; it requires IMAP extensions Hydroxide doesn't advertise.

---

## 3. Log in to your Proton account

Hydroxide needs a one-time login. This stores an encrypted auth cache in the `hydroxide-data` volume.

```bash
# Replace alice with your Proton username.
podman exec -it hydroxide hydroxide account add alice
```

- Enter your Proton account password.
- If Proton asks for a CAPTCHA, open the newly printed URL in a browser, complete it, then press **Enter** in the same terminal. If Proton follows up with ownership verification, type `ownership-email` or `ownership-sms` from the options shown and enter the code Proton sends. The terminal does not echo the code.
- A **Bridge password** is printed. Save it.

Do not share verification URLs, one-time codes, or bridge passwords. If you quit the command, start again and use the new challenge, not an old link.

Now open http://127.0.0.1:8000 and log in with:

- **Username:** the exact value you passed to `hydroxide auth`
- **Password:** the **bridge password** — *not* your Proton account password

The password works from other devices connecting to this same bridge; it isn't device-specific. This pod publishes ports only to `127.0.0.1`. See the [Caddy TLS setup](README.md#production-setup-with-caddy) for remote mail clients. A separate installation with a fresh data volume needs its own `account add`.

Check the login state any time with:

```bash
podman exec hydroxide hydroxide status
```

Repeat `auth` for each account. To remove just one from the running bridge, use:

```bash
# Replace alice with the account you intend to remove.
podman exec hydroxide hydroxide account remove alice
```

Run these commands in the Hydroxide container so they use the same `hydroxide-data` volume. Other accounts continue working; you don't need to restart the pod. Roundcube's web logout does not remove the saved account from Hydroxide.

For one-user or group-only ports, see [Account groups and group-only listeners](README.md#account-groups-and-group-only-listeners). Run `group` and `endpoint` commands with `podman exec hydroxide hydroxide`. Membership updates apply live; new port bindings need a server restart. If an endpoint must be reachable from outside the pod, publish its port when creating the pod.

---

## 4. Everyday commands

Run one command from your host with `podman exec hydroxide hydroxide <command>`. The first `hydroxide` is the container name; the second is the executable inside it. Use `-it` for commands that prompt for a password, such as `account add` and `bench`.

```bash
podman exec hydroxide hydroxide account list
podman exec hydroxide hydroxide account show alice
podman exec hydroxide hydroxide doctor
podman exec hydroxide hydroxide metrics
podman exec hydroxide hydroxide group list
podman exec hydroxide hydroxide endpoint list

# Open a shell inside Hydroxide; type exit to return to the host.
podman exec -it hydroxide sh
```

### Older bridge vs. current build

| Area | Older bridge | Current build |
| --- | --- | --- |
| Accounts | `auth` and `status`; manual auth-cache edits to remove an account | `account list/show/add/remove` and live `logout` |
| Port access | All saved accounts use the same listeners | Optional group-only IMAP, SMTP, and CardDAV listeners |
| Group changes | Not available | Membership updates revoke access on affected ports without a restart |
| Outgoing encryption | OpenPGP when a key is available; ordinary delivery otherwise | Same default, with opt-in `-require-encryption` to refuse delivery without a usable key |
| Debug and diagnostics | Raw debug traces and a liveness check | Debug logs omit raw mail traffic; `doctor`, `metrics`, `bench`, and `/readyz` |
| Slow IMAP logins | Mailbox setup could block unrelated accounts | Per-account setup locks and bounded Proton API requests |

Roundcube is still the webmail client. The Hydroxide upgrade does not change how you sign in to Roundcube or require moving existing volumes.

```bash
# Live logs
podman logs -f hydroxide
podman logs -f roundcube

# Status
podman pod ps
podman ps --filter pod=mail-pod
curl -s http://127.0.0.1:8081/healthz
curl -fsS http://127.0.0.1:8081/readyz
podman stats --no-stream hydroxide roundcube

# Stop / start the whole stack (data is preserved)
podman pod stop mail-pod
podman pod start mail-pod

```

To remove just this pod and its containers but keep its named volumes:

```bash
podman pod stop mail-pod
podman pod rm mail-pod
```

**Destructive:** only run this if you also intend to permanently delete the saved accounts, configuration, and Roundcube data:

```bash
podman volume rm hydroxide-data roundcube-db roundcube-config
```

---

For a real mail delivery test from the host, see [Test IMAP and SMTP end to end](README.md#test-imap-and-smtp-end-to-end). Use `--imap-only` to test folders and drafts without sending another email.

## 5. Troubleshooting

**`podman compose` says "looking up compose provider failed"**
This machine has no `docker-compose`/`podman-compose` installed. Use the native `podman` commands above — the repo's `docker-compose.yml` is not required.

**Roundcube shows "Authentication failed"**
Run the auth step in section 3 and use the generated bridge password. `podman exec hydroxide hydroxide status` should list your username.

**Roundcube cannot connect to IMAP/SMTP**
Both containers must be in the same pod. Check with `podman ps --filter pod=mail-pod` and verify the config:

```bash
podman exec roundcube sh -c 'grep -E "imap_host|smtp_host" /var/www/html/config/config.docker.inc.php'
```

**Port already in use**
Check what is holding a port, then stop it (for example a leftover `mitmweb` container using 8080/8081):

```bash
ss -ltnp | grep -E ':(8000|8080|8081|1025|1143)\b'
podman ps -a
```

**Need remote/mobile access**
All ports are bound to `127.0.0.1` for safety. For Roundcube, use an HTTPS reverse proxy in front of the webmail port `8000`. For remote IMAP and SMTP clients, see the [Caddy TLS guide](README.md#production-setup-with-caddy).

**What is `localhost/podman-pause:5.4.2-...`?**
It is Podman's tiny auto-generated infra ("pause") container image. It holds the pod's shared network namespace and does nothing else. Do not remove it manually; Podman manages it with the pod.

---

## 6. Data locations

The `hydroxide-data` volume is mounted at `/root/.config/hydroxide` inside the container. Reuse that volume when upgrading, or move the whole volume to migrate the bridge and keep your existing bridge passwords. See [config location and upgrades](README.md#config-location-and-upgrades).

| Volume | Contents |
| --- | --- |
| `hydroxide-data` | Encrypted Proton auth cache, BoltDB state, UID validity |
| `roundcube-db` | Roundcube SQLite database (sessions, contacts, settings) |
| `roundcube-config` | Custom Roundcube config (`junk_mbox = Spam`) |

Inspect with `podman volume inspect <name>`.
