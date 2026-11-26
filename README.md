# Hydroxide (Enhanced Edition)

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
```bash
go build -o hydroxide ./cmd/hydroxide
```

### 2. Authenticate
```bash
./hydroxide auth <your_proton_username>
```
*If Proton triggers CAPTCHA verification, open the printed link in your browser, complete the puzzle, and press `[ENTER]` in the terminal.*

A unique **Bridge Password** will be generated. Save this password for your email client.

Repeat `auth` with a different username to add another account. Each account gets its own bridge password and uses the same IMAP and SMTP ports. You can add an account while Hydroxide is running.

```bash
./hydroxide status
./hydroxide logout <username>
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
- **Health Check:** `http://127.0.0.1:8081/healthz`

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

**Restart `serve` after changing groups or endpoints.** Account removal is still live and disconnects that account. Group membership is separate: removing a saved account does not erase its memberships, so if you add the same username again, it can use those groups. Use `group remove` to revoke membership too.

When containerized, run the management commands inside the Hydroxide container to use its persistent config volume. Add the desired ports to the Compose port mappings (or Podman pod) before restarting. For a port to be reachable outside the container, bind the endpoint to an appropriate container IP or `0.0.0.0`, not the container's `127.0.0.1`. Point each Roundcube instance at the IMAP/SMTP endpoints for its intended group.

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

## 🧪 Comprehensive Autonomous Test Suite

A standalone test suite [`test_mail.py`](test_mail.py) is included to verify all IMAP and SMTP features:

```bash
./test_mail.py "<YOUR_BRIDGE_PASSWORD>" [RECIPIENT_EMAIL]
```

### Test Results Summary:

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
🎉 ALL HYDROXIDE FEATURES WORKING FLAWLESSLY!
```

---

## 🌐 Remote Access & Mobile Tunneling (`intotheweb.me`)

To access your webmail securely from your phone or any external network without port forwarding:

```bash
itw 80 --name mymail
```
Open `https://mymail.intotheweb.me` on your phone browser (Chrome/Safari) and tap **Add to Home Screen** for a native mail experience.

---

## 📄 License
MIT License. Original project by Simon Ser (emersion). Enhancements and self-hosting pack maintained by Anuj Kumar Prasad.
