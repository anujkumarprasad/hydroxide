# Hydroxide (Enhanced Edition)

[![Download Hydroxide](https://img.shields.io/badge/Download-Hydroxide-2ea44f?style=for-the-badge&logo=github)](https://github.com/anujkumarprasad/hydroxide/releases/latest)

Get the [latest release](https://github.com/anujkumarprasad/hydroxide/releases/latest) for Linux x86-64 or ARM64, with SHA-256 checksums.

> **Upgrading or moving Hydroxide?** Keep your [config directory](#config-location-and-upgrades) to reuse your saved accounts and existing bridge passwords.

An enhanced, high-performance, open-source ProtonMail bridge for headless and self-hosted environments. Translates standard protocols (**IMAP**, **SMTP**, and **CardDAV**) into ProtonMail API requests without requiring a paid Proton subscription or a desktop GUI.

---

## 🌟 Key Enhancements & New Features

### 1. IMAP Folder Lifecycle Management
- **Full Folder CRUD:** Create, Rename, and Delete custom folders directly from any IMAP client (Thunderbird, Roundcube, Apple Mail, Neomutt).
- **Proton API Integration:** Translates folder operations to Proton's `/labels` endpoint (`Exclusive: 1`), keeping custom folders in sync across all devices.
- **System Folder Protection:** Protects critical system folders (`Inbox`, `Drafts`, `Sent`, `Trash`, `Spam`, `Archive`) against deletion or accidental renaming.
- **Deadlock-Free Concurrency:** Implemented `getMailboxUnlocked()` to eliminate recursive mutex deadlocks when deleting or renaming mailboxes.

### 2. Folder Subscriptions (`LSUB` / `SUBSCRIBE`)
- **BoltDB Persistence:** Tracks subscribed mailboxes in local BoltDB storage.
- **Guaranteed System Folder Visibility:** Exempts standard system mailboxes from subscription filtering so that `Sent`, `Drafts`, `Trash`, `Spam`, and `Archive` never vanish in Roundcube or third-party webmail clients.

### 3. Append & Attachment Import
- **Universal Append:** Supports appending multipart messages with binary attachments to arbitrary mailboxes via Proton's import API.
- **Drafts Compatibility:** Retains standard draft creation while unlocking import capability for all other folders.

### 4. High-Performance Caching & Body Rendering Fix
- **In-Memory Message Cache (`msgCache`):** Caches decrypted message bodies, cutting repeated Proton API round-trips from 3 to 1 and speeding up mailbox selections to **1.3ms**.
- **MIME Body Structure Fix:** Corrected single-part HTML and multipart mixed structures, setting `8bit` encoding instead of mismatched `quoted-printable` headers to ensure webmail clients (e.g. Roundcube) render clean bodies.
- **UID Stability (`UIDVALIDITY`):** Persists UID validity counters across restarts to prevent mailbox corruption or duplicate emails in clients.

### 5. Trash / Bin Deletion Fix
- Replaced invalid label operations on system folders with Proton's native `DeleteMessages` API action, resolving error `[2011] That label cannot be applied or removed`.

### 6. Interactive CAPTCHA / Anti-Bot Resolver
- Enhanced Proton API error handler for code `9001` (Human Verification required).
- Interactively prints the verification URL (`https://verify.proton.me/?token=...`), pauses for completion in the browser, and completes authentication without terminating.

### 7. Sender Address Rewriting
- Automatically rewrites `@127.0.0.1` and `@localhost` senders in outbound SMTP to the user's primary Proton address (`@protonmail.com`).

### 8. Self-Hosting & Production Readiness
- **Health Check Endpoint:** Added `-health-host` and `-health-port` flags providing a lightweight `/healthz` HTTP endpoint returning `200 OK`.
- **Minimal Docker Image:** Multi-stage `Dockerfile` producing a lean, production-grade container consuming ~15MB RAM.
- **Docker Compose:** Runs Hydroxide with a persistent data volume. Roundcube can be added separately.

---

## 🚀 Quick Start

### 1. Build
Use Go 1.26.11 or newer.

```bash
go build -o hydroxide ./cmd/hydroxide
```

### 2. Authenticate
```bash
./hydroxide account add alice  # Replace alice with your Proton username.
```
*If Proton requires a CAPTCHA, open the printed link, complete it, and press Enter in the same terminal. If Proton then offers email or SMS ownership verification, choose one of the listed methods and enter the code Proton sends. Do not share verification links or codes.*

A unique **Bridge Password** will be generated. Save this password for your email client.

The bridge password is **not tied to a client device**. Use the same Hydroxide username and bridge password from another device that can reach the same bridge over TLS or a trusted VPN. The default `127.0.0.1` listeners are only reachable on the host.

Repeat `auth` with a different username to add another account. Each account gets its own bridge password and uses the same IMAP and SMTP ports. You can add an account while Hydroxide is running.

```bash
./hydroxide status
./hydroxide account remove alice  # Only if you intend to remove this saved login.
```

Use the exact username shown by `status`. A running server using the same config directory disconnects the removed account's IMAP and SMTP sessions automatically, usually within a second. Other accounts stay connected. Logout is local to Hydroxide: it does not revoke the Proton session or delete any mail.

`status` shows `saved` (the account has not authenticated on that server), `connected` (the server has authenticated the account; it may not have an open mail connection), or `needs sign-in` (the server detected that interactive Proton authentication is required). In the last case, run `auth` again and update your mail client with the new bridge password. Without a running server, `status` lists saved accounts only.

### 3. Run the Server
```bash
./hydroxide -health-port 8081 serve
```

Ports:
- **IMAP:** `127.0.0.1:1143`
- **SMTP:** `127.0.0.1:1025`
- **CardDAV:** `127.0.0.1:8080`
- **Health:** `http://127.0.0.1:8081/healthz` (process liveness) and `http://127.0.0.1:8081/readyz` (mail listeners ready)

### Config location and upgrades

| Installation | Config location |
| --- | --- |
| Native Linux | `~/.config/hydroxide` by default, or `$XDG_CONFIG_HOME/hydroxide` if set |
| Podman or Docker | The `hydroxide-data` volume, mounted at `/root/.config/hydroxide` inside the container |

- **Upgrade on the same machine:** Stop Hydroxide, back up the config directory, replace the binary, and restart under the same user with the same config and flags. For containers, recreate the Hydroxide container with the new image and reattach the same volume.
- **Move to another machine:** Stop the old bridge and copy the whole config directory or volume, not just `auth.json`. Your saved accounts and bridge passwords move with it. Keep the backup private.
- **Start with a fresh config:** Run `account add` to generate a new bridge password. No need to do this when reusing an existing config.

### Require encrypted outgoing mail

By default, Hydroxide encrypts for recipients with a usable OpenPGP key but can fall back to ordinary delivery for recipients without one. To reject the entire message instead, start Hydroxide with:

```bash
./hydroxide -require-encryption -health-port 8081 serve
```

This applies to every SMTP listener in that process. It also works with `hydroxide -require-encryption sendmail ...`. If any recipient lacks a usable key, Hydroxide rejects the submission before creating a Proton draft or uploading attachments. The flag does not change incoming mail or hide mail metadata. Hydroxide still decrypts mail on the bridge, so use a VPS you trust.

---

## Account groups and group-only listeners

One Hydroxide process can expose different ports or IPs to different accounts. A group can contain one account or many, and an account can belong to more than one group. Each endpoint is tied to exactly one group.

```bash
./hydroxide account add alice
./hydroxide account add bob

./hydroxide group create alice-only
./hydroxide group add alice-only alice
./hydroxide group create team
./hydroxide group add team alice bob

./hydroxide endpoint add alice-imap imap 127.0.0.1:2143 alice-only
./hydroxide endpoint add alice-smtp smtp 127.0.0.1:2025 alice-only
./hydroxide endpoint add team-imap imap 127.0.0.1:3143 team
./hydroxide endpoint add team-smtp smtp 127.0.0.1:3025 team
./hydroxide serve
```

Alice can use both sets of ports. Bob can use only `3143` (IMAP) and `3025` (SMTP); those first two ports reject his valid bridge credentials. For two single-user sets, put only Bob in the second group. `endpoint add` also accepts `carddav`. Use an IP assigned to your server to bind to a specific interface, or an IPv6 address such as `[::1]:2143`. For remote access, configure TLS or a VPN instead of exposing plaintext mail ports.

Once the first endpoint is added, `serve` uses only the configured endpoints. It does not also open the default IMAP, SMTP, or CardDAV listeners, and the standalone `imap`, `smtp`, and `carddav` commands refuse to start. Removing the last endpoint does **not** re-enable the defaults. To restore the old setup, remove the endpoints, run `endpoint use-defaults`, then start `serve` again.

| Manage | Commands |
| --- | --- |
| Accounts | `account list`, `account show <username>`, `account add <username>`, `account remove <username>` |
| Groups | `group list`, `group show <group>`, `group create <group>`, `group delete <group>` |
| Membership | `group add <group> <username>...`, `group remove <group> <username>...` |
| Endpoints | `endpoint list`, `endpoint set-group <name> <group>`, `endpoint remove <name>` |

**Group membership and endpoint group assignments apply live**, usually within a second. Removing access disconnects the affected user's IMAP and SMTP sessions on those ports only; their other sessions stay connected. CardDAV checks access on each request. Adding a listener, switching between default and managed mode, or releasing a removed listener's port still requires a restart. A removed endpoint denies logins and disconnects existing sessions before the restart releases its port.

Account removal is also live. Group membership is separate: removing a saved account does not erase its memberships, so adding the same username again restores its eligibility. Use `group remove` to revoke membership too.

When containerized, run the management commands inside the Hydroxide container to use its persistent config volume. Add the desired ports to the Compose port mappings (or Podman pod) before restarting. For a port to be reachable outside the container, bind the endpoint to an appropriate container IP or `0.0.0.0`, not the container's `127.0.0.1`. Point each Roundcube instance at the IMAP/SMTP endpoints for its intended group.

---

## Production setup with Caddy

Caddy terminates TLS on public ports `993` (IMAP) and `1123` (SMTP submission) and forwards to Hydroxide over localhost. This guide assumes both services run on the same publicly reachable VPS. A small VPS is enough for personal use. Replace `mail.example.com` everywhere with a hostname you control.

### 1. Prepare the host

- Point your hostname's DNS `A` record at the Caddy host. Only publish an `AAAA` record if the host is reachable over IPv6.
- Allow inbound TCP `80` and `443` for Caddy's default ACME setup, and `993` and `1123` for mail clients. Do not expose Hydroxide's backend ports `1143` and `1025` publicly. No inbound port `25` or MX record is needed for this bridge; Proton still handles mail delivery.
- Use a Caddy build with [`caddy-l4`](https://github.com/mholt/caddy-l4). Stock Caddy cannot proxy IMAP or SMTP with HTTP `reverse_proxy`. Build with `xcaddy build --with github.com/mholt/caddy-l4`, or install a Caddy build containing that module. Verify the binary used by your service with `caddy list-modules | grep '^layer4\.'`.

### 2. Run Hydroxide on localhost

Add accounts and run Hydroxide under the same service user and config directory. Keep Hydroxide running as a service (for example, with systemd or Compose). For a native install using the default listeners, replace `alice` with your Proton username:

```bash
./hydroxide account add alice
./hydroxide -imap-host 127.0.0.1 -smtp-host 127.0.0.1 -disable-carddav serve
```

Do not pass Hydroxide's `-tls-cert` or `-tls-key` flags for this configuration: Caddy terminates TLS and expects a plaintext backend. If Hydroxide is in Docker and Caddy runs on the host, publish the backend ports only to host loopback, as the included Compose file does.

### 3. Configure Caddy

Add the following to your Caddyfile. If it already has a global options block, merge the settings into that block rather than creating a second one.

```caddyfile
{
	auto_https ignore_loaded_certs

	layer4 {
		:1123 {
			route {
				tls {
					connection_policy {
						default_sni mail.example.com
					}
				}
				proxy 127.0.0.1:1025
			}
		}

		:993 {
			route {
				tls {
					connection_policy {
						default_sni mail.example.com
					}
				}
				proxy 127.0.0.1:1143
			}
		}
	}
}

mail.example.com {
	tls force_automate {
		issuer acme
	}
	respond "OK" 200
}
```

The HTTPS site gets and renews the certificate used by the mail listeners. Its `OK` response confirms that Caddy is reachable, not that Hydroxide is healthy. On the VPS, use `hydroxide doctor` to check the bridge's listeners. `-debug` logs only Proton API methods, HTTP status, and timing—not raw mail traffic, JSON bodies, URLs, or headers. Treat ordinary application logs as private because they can still contain usernames and operational details.

Validate and reload using the Layer 4 build. For a systemd installation named `caddy`, for example:

```bash
caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile
sudo systemctl reload caddy
```

If you just replaced the running Caddy binary with a Layer 4 build, restart the service instead of reloading it so the new binary takes effect.

### 4. Connect and verify

| Setting | IMAP | SMTP |
| --- | --- | --- |
| Server | `mail.example.com` | `mail.example.com` |
| Port | `993` | `1123` |
| Security | SSL/TLS (implicit TLS) | SSL/TLS (implicit TLS, not STARTTLS) |
| Login | Exact Hydroxide username and bridge password | Same username and bridge password; authentication required |

From a client machine, check the TLS certificates and look for the IMAP `* OK` and SMTP `220` greetings:

```bash
openssl s_client -connect mail.example.com:993 -servername mail.example.com -verify_hostname mail.example.com -verify_return_error
openssl s_client -connect mail.example.com:1123 -servername mail.example.com -verify_hostname mail.example.com -verify_return_error
```

**Using account groups?** Point each public Caddy port at its matching Hydroxide [group-only endpoint](#account-groups-and-group-only-listeners). For example, if Alice's IMAP endpoint is `127.0.0.1:2143` and Bob's is `127.0.0.1:3143`, route public `993` to `2143` and a separate public port such as `1993` to `3143`. Repeat for SMTP as needed. Caddy selects the backend by port; Hydroxide checks group membership. Restart Hydroxide for changes to listener bindings, and reload Caddy only if the Caddyfile changes.

### Diagnostics and load testing

- `./hydroxide doctor` compares configured and active listeners and checks whether inactive addresses can bind. Run it with the service's config directory and permissions. `/readyz` checks local listener readiness; it does not test Proton or Caddy.
- `./hydroxide metrics` reads aggregate IMAP/SMTP session counts, login and inbox-open timings, and Proton API failures via a private Unix socket. It includes no per-account labels or message data. Timing totals are in nanoseconds and counters reset on restart.
- `./hydroxide bench -addr 127.0.0.1:1143 -n 20 -concurrency 2 alice` measures IMAP login and read-only inbox open, including p50, p95, and p99. It does not send or modify mail. You can pass multiple usernames to spread attempts across accounts; all must have access to the endpoint being tested. Use `-tls -addr mail.example.com:993` to test through Caddy. Plaintext benchmarking is restricted to loopback.

Start with low concurrency. A benchmark against one warm account is not a capacity test for many active users; use representative accounts and compare the results with VPS resource usage and Proton API errors.

---

## 🐳 Docker Deployment

Run Hydroxide and manage accounts inside its container so the commands use the same persistent volume as the server:

```bash
docker compose up -d --build
docker compose exec hydroxide hydroxide auth alice
docker compose exec hydroxide hydroxide auth bob
docker compose exec hydroxide hydroxide status
docker compose exec hydroxide hydroxide logout alice
```

If you already deployed with a custom `-p` project name, keep using it so Compose reuses the same volume. To add Roundcube, attach it to the same Compose network (`hydroxide_default` for a project named `hydroxide`).

```bash
docker volume create hydroxide-roundcube
docker run -d --name hydroxide-roundcube --network hydroxide_default \
  -p 127.0.0.1:8000:80 \
  -e ROUNDCUBEMAIL_DEFAULT_HOST=hydroxide \
  -e ROUNDCUBEMAIL_DEFAULT_PORT=1143 \
  -e ROUNDCUBEMAIL_SMTP_SERVER=hydroxide \
  -e ROUNDCUBEMAIL_SMTP_PORT=1025 \
  -v hydroxide-roundcube:/var/roundcube/db \
  roundcube/roundcubemail:latest
```

Open `http://127.0.0.1:8000` and log in with the exact username passed to `auth` and that account's **bridge password**, not its Proton password. Roundcube's own **Log out** ends the webmail session; `hydroxide logout` removes the account from the bridge. For Podman, see [the Podman guide](README-podman.md).

---

## Test IMAP and SMTP end to end

With Hydroxide running and your account added, run [`test_mail.py`](test_mail.py) from the host. Use your exact Hydroxide username and full Proton email address. This uses the default local IMAP (`1143`) and SMTP (`1025`) ports, including when published by the Podman pod.

```bash
python3 test_mail.py --username alice --from-email alice@proton.me
```

Enter the **bridge password** at the hidden prompt. `--from-email` must be an address configured on that Proton account; use `--to` for a different recipient. The script creates a uniquely named test folder and draft, checks attachments and flags, moves the test draft to Trash, and sends **one real email** with `hello.txt` attached to yourself by default. Use `--imap-only` to skip sending.

SMTP acceptance is not delivery confirmation. Look for the printed subject in the recipient’s inbox and verify `hello.txt` opens. A failed run can leave a test folder or draft behind. For code tests that don’t send real mail, run `go test ./...` in the repository root.

### Example report from an earlier run

```
============================================================
  📊 FINAL TEST RESULTS SUMMARY
============================================================

Test Description                           | Status     | Latency   | Details
--------------------------------------------------------------------------------
IMAP Authentication                        | PASS       | 5596.9ms  | Logged in as username
List Mailboxes                             | PASS       | 0.4ms     | 10 folders: Sent, Trash, All Mail, Archive...
Create Folder                              | PASS       | 327.7ms   | Folder 'Test_1792605247'
Subscribe Folder                           | PASS       | 1.4ms     | Folder 'Test_1792605247'
Rename Folder                              | PASS       | 407.3ms   | 'Test_1792605247' -> 'Test_Renamed_1792605247'
Delete Folder                              | PASS       | 410.4ms   | Deleted 'Test_Renamed_1792605247'
Append Message with Attachment             | PASS       | 2864.4ms  | Appended 2174 bytes to Drafts
Download Attachment & Verify Integrity     | PASS       | 1467.5ms  | SHA256 Match: 8592818ae15c... (1080 bytes)
Mark as Read (\Seen)                       | PASS       | 786.5ms   | 
Star / Flag (\Flagged)                     | PASS       | 1016.0ms  | 
Unstar (-\Flagged)                         | PASS       | 1125.8ms  | 
Move to Trash / Deletion                   | PASS       | 918.6ms   | Successfully moved to Trash without [2011] error
SMTP Authentication                        | PASS       | 1638.5ms  | Connected to 127.0.0.1:1025
SMTP Send with Attachment                  | PASS       | 3086.9ms  | Dispatched to recipient
--------------------------------------------------------------------------------

Total Tests: 14  |  Passed: 14  |  Failed: 0
```

---

## 📄 License
MIT License. Original project by Simon Ser (emersion). Enhancements and self-hosting pack maintained by Anuj Kumar Prasad.
