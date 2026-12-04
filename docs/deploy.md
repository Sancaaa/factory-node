<!-- Modelled on infra-node docs/deploy.md (copied 2026-12-03), cut down to what FN0 has. -->

# Deploying factory-node on the VPS

factory-node runs as a systemd service on the same small Linux VPS as headnode and `infra-node` (Debian or Ubuntu), behind the Caddy that is already there. It listens on `127.0.0.1:8100` only, so Caddy is the one door in from the internet.

You need: the VPS with `sudo`, the repository cloned on it, and the DNS record `factory.example.com` (step 1). The firewall needs nothing new: 22, 80 and 443 are already open.

The page needs a login (FN1): users, roles, a mandatory authenticator app (TOTP) and History. The apps page starts empty ("No apps yet") until a GitHub account, its token and an app are added (step 5).

## 1. The DNS record

At the DNS provider of `example.com`, add an `A` record: name `factory`, value the VPS's IPv4 address (the same one headnode's name points at). Wait until it resolves:

```sh
dig +short factory.example.com
```

Caddy cannot get its certificate before this answers with the VPS's address.

## 2. Install the service

On the VPS, in a git clone of the project (the folder with `go.mod` and `start.sh`):

```sh
sudo sh start.sh
```

It installs Go if there is none, builds the program (no C compiler needed), and runs `factory-node service install`, which says what it does, in this order:

1. creates the system user `factory-node` (no login shell, no password),
2. creates `/var/lib/factory-node`, mode `0700`, owned by that user,
3. copies the program to `/usr/local/bin/factory-node`,
4. writes `/etc/systemd/system/factory-node.service` (it runs as `factory-node`, **not root**) and starts it.

It ends with "factory-node is running as a service". The service listens on `127.0.0.1:8100`.

Check it:

```sh
sh start.sh status
ls -ld /var/lib/factory-node           # drwx------ ... factory-node factory-node
ss -ltn | grep 8100                    # 127.0.0.1:8100, not 0.0.0.0
curl -s http://127.0.0.1:8100/ | head -3
```

## 3. The first administrator

```sh
sudo sh start.sh admin            # or: sudo sh start.sh admin alice
```

It asks for a password twice (10 to 72 characters; the typing is not shown) and runs `factory-node user create --admin` as the service user, never as root, so the database files keep the right owner. It makes only the first admin: everybody else is created on the **Users** page, with a role (`viewer`, `operator` or `admin`).

**Two-factor authentication is mandatory.** At the first login the page shows a Base32 key and an `otpauth://` link (no QR code). Add the key to an authenticator app, type the 6-digit code, and you are in. After that every login asks for a code, and a code can be used once.

A lost phone: another admin uses **Users → Reset OTP** (it ends that person's sessions, and they enrol again at the next login), or, on the VPS:

```sh
sudo -u factory-node factory-node user totp-reset -data /var/lib/factory-node NAME
```

(`sudo -u factory-node` and not plain `sudo`: the command refuses to run as root, so the database files stay owned by the service user.) The last admin, if locked out, is reset this way too. A user can also reset their own authenticator on **Profile** with their password and a current code.

## 4. HTTPS with the VPS's Caddy

```sh
sudo sh start.sh caddy factory.example.com
```

Caddy already serves headnode and `infra-node`, so this **adds** a block and never installs a second Caddy. It:

- backs up `/etc/caddy/Caddyfile` as `Caddyfile.bak.<date-time>`,
- appends the block below, keeping every other block (the file is replaced only when there is none, or when it is Caddy's default `:80` example),
- does nothing if the file already has a `reverse_proxy 127.0.0.1:8100` line,
- runs `caddy validate` and puts the backup back if the new file is not valid, so the other sites are never left behind a broken file,
- reloads Caddy.

The block (`deploy/Caddyfile` has it with its comment):

```
factory.example.com {
	reverse_proxy 127.0.0.1:8100

	header Strict-Transport-Security "max-age=31536000"
}
```

Caddy passes the `Host` header on unchanged, which the tool's cross-site check relies on: it compares a request's `Origin` with the `Host` it was sent to. Do not change `Host` in the proxy.

Open `https://factory.example.com`: the login page. After logging in, the sidebar with the logo and "factory-node", and **No apps yet**.

Doing it by hand instead: add the block to `/etc/caddy/Caddyfile`, run `sudo caddy validate --config /etc/caddy/Caddyfile`, then `sudo systemctl reload caddy`.

## 5. GitHub accounts, tokens and apps

The tool reads GitHub with one **fine-grained personal access token** for each account (a user or an organisation) that owns repositories. Nothing else is installed on GitHub: no webhook, no app, and the tool only makes outgoing HTTPS calls to `api.github.com`.

**Make the token** on GitHub, in *Settings → Developer settings → Personal access tokens → Fine-grained tokens → Generate new token*:

- **Resource owner**: the personal account (or the organisation) that owns the repositories. A fine-grained token belongs to exactly one owner, so an organisation needs its own token, and the organisation must allow fine-grained tokens (and may need an owner to approve it).
- **Repository access**: *Only select repositories*, and pick the ones you will add as apps. Private repositories are reachable this way.
- **Repository permissions**: **Actions: Read and write**, **Contents: Read-only**, **Metadata: Read-only** (GitHub adds Metadata by itself). *Actions: Read and write* is what lets the buttons (FN3) start workflows; *Contents: Read-only* is how the tool reads a workflow file to warn when it lacks `workflow_dispatch` or `request_id`, and how it lists releases and asks GitHub for a release file (FN4). The repositories need the workflow conventions of [conventions.md](conventions.md) before their buttons work.
- **Secrets: Read-only** is needed only for the **Secrets** page (FN6, admins only), which lists secret names and their age. GitHub never returns a value and the tool never asks for one. Without this permission that page shows the hint *add Secrets: read-only to the token* for each app, and everything else works.
- **Checks: Read-only** is needed only for the error line of a failed run (FN7): GitHub keeps it as an annotation of the failed job's check run. Without this permission a failed run still shows its jobs as chips, with the hint *add Checks: read-only to the token*, and everything else works. Logs are never read.
- **Expiration**: pick one (GitHub's own default is fine). The tool shows the date in Settings and warns admins on every page for the last 14 days.

**Add it** in the tool, as an admin:

1. **Settings → GitHub accounts → Add account**: the GitHub login of the owner (`octocat`).
2. In the account's `⋯` menu, **Set token…** and paste it. It is written to `/var/lib/factory-node/secrets/github-<login>.token` (the folder is `0700`, the file `0600`, owned by `factory-node`), and it is never shown again, never in the database, History or the log. To change it, use **Replace token…**.
3. **Test token** asks GitHub for each of the account's apps and says which ones the token can reach, when it expires and how many calls are left. A repository it cannot reach is reported as *the token cannot reach owner/repo (is the repository selected in the token?)*: add that repository to the token on GitHub.
4. **Settings → Apps → Add app**: `owner/repo`, an optional name and position. The owner must be an account added in step 1, and GitHub is asked about the repository right away.

The **Apps** page then shows one card per app, and its name opens the last 20 runs, filterable by workflow and branch. The pages refresh themselves every 10 seconds, only while the browser tab is visible; in Settings the *calls to GitHub* column should show mostly *not modified (304)*, which GitHub does not count against the rate limit.

## Updating

```sh
cd <the clone> && git pull && sudo sh start.sh
```

It rebuilds, replaces the program (atomically, by rename) and restarts the service. The data is not touched, and database changes are applied when the service starts. Logs: `sh start.sh logs`.

## Removing

```sh
sudo factory-node service uninstall
```

It stops and removes the service, and leaves the program, the user and `/var/lib/factory-node` where they are (the data is the one thing that cannot be rebuilt, so deleting it is your decision). It prints the command that removes them too. The Caddy block stays: remove it from `/etc/caddy/Caddyfile` by hand.

## Backups

The whole `/var/lib/factory-node` folder is the data (OD-27). The database is in WAL mode, so stop the service for a moment before copying it (`sudo systemctl stop factory-node`). It includes `secrets/`, which holds the GitHub tokens: keep the backup as private as the folder itself.

## Checklist

- [ ] `go test ./...` passes (on your computer, or on the VPS in the clone).
- [ ] `systemctl status factory-node` says `active (running)`, and the process runs as `factory-node`: `ps -o user= -p $(systemctl show -p MainPID --value factory-node)`.
- [ ] `ls -ld /var/lib/factory-node` shows `drwx------ ... factory-node factory-node`.
- [ ] `ss -ltn` shows port 8100 on `127.0.0.1` only. The firewall still allows only 22, 80 and 443.
- [ ] `https://factory.example.com` shows the login page, and `http://` redirects to it.
- [ ] `sudo sh start.sh admin` makes the first admin; the first login asks for the authenticator key and a code; the second login asks for a code only.
- [ ] A viewer made on the Users page can open History but gets "Your role is not allowed to do that" on anything that changes. History shows the refusal.
- [ ] `https://headnode...` and the `infra-node` address still work (`sudo grep -c '^[^ #].* {' /etc/caddy/Caddyfile` counts the blocks: one more than before).
- [ ] After a token is set: `ls -l /var/lib/factory-node/secrets` shows `-rw------- ... factory-node factory-node` (and the folder is `drwx------`), and `sudo grep -r '<the token>' /var/lib/factory-node/factory-node.db` finds nothing (it is only in the file under `secrets/`).
- [ ] Settings → Test token says every app is reachable; the Apps page shows each app's latest runs, and a run started by hand on GitHub appears within about 10 seconds.
- [ ] `curl -s https://factory.example.com/api/x` prints `{"error":"Log in first."}` (and `curl -sI` shows `Strict-Transport-Security`).

## If something does not work

- **"this needs root"**: put `sudo` in front.
- **"the service did not stay up"**: `journalctl -u factory-node -n 30` says why. A common cause is another program already using port 8100: change it with `sudo factory-node service install -listen 127.0.0.1:9000` (and the `reverse_proxy` line in Caddy).
- **`status=217/USER`** in the log: the user `factory-node` does not exist. Run `sudo sh start.sh` again.
- **"do not run this as root"** from `factory-node user ...`: run it as the service user, as `start.sh admin` does.
- **Logging in over plain `http://` from another machine does nothing**: the session cookie is `Secure`, so the browser drops it over http. Use the `https://` address (Caddy). `http://127.0.0.1:8100` on the same machine works, because browsers treat it as secure.
- **"unable to open database file"**: the data folder belongs to someone else (a test run of `serve` as root, say). `service install` fixes the owner; so does `sudo chown -R factory-node:factory-node /var/lib/factory-node`.
- **"the database is at schema version N, but this factory-node only knows M"**: the program is older than the database. Update the clone and run `sudo sh start.sh`.
- **Caddy says the new file is not valid and puts the old one back**: look at what `caddy validate --config /etc/caddy/Caddyfile` printed, and fix the block by hand.
- **Caddy cannot get a certificate**: the DNS record does not point at this VPS yet (step 1), or ports 80 and 443 are closed.
- **The page loads without styling**: a proxy that rewrites or caches `/style.css`. Caddy as above does not.
