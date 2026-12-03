# factory-node

A small web panel to run and watch **GitHub Actions** for your apps: one card per app, a few pinned buttons ("Test", "Deploy staging", ...), and links to what GitHub did. GitHub stays the engine and the store; factory-node only reads from it and starts workflows. One Go binary with the web page inside, backed by SQLite, run as a systemd service on the VPS behind Caddy at `https://factory.example.com`.

It is built in milestones. **FN0** is the foundation (the service, the database with its migration runner, the Caddy block). **FN1** adds the login: users with three roles, a mandatory authenticator app (TOTP) and History. **FN2** reads GitHub: accounts with write-only tokens, apps, the Overview with each app's latest runs, and an App page with the last 20 runs. **FN3** adds the buttons: an admin fixes a workflow, a ref and its inputs; an operator presses it after a confirm dialog that shows the exact API call; the tool finds the run it started and shows it live on the card. **FN4 (this one)** adds releases: the App page lists them (notes, files, SHA-256), the Overview card shows the latest one, a "Release" preset in the button editor makes the release button, and a viewer downloads a file straight from GitHub (the server only redirects to GitHub's short-lived address). `docs/conventions.md` has an example `release.yml` for an Android app. The security summary comes later.

- Plan and milestones: [docs/roadmap.md](docs/roadmap.md)
- Installing on the VPS: [docs/deploy.md](docs/deploy.md)
- What an app repository must do for its buttons to work (a `request_id` input used in `run-name:`, a `concurrency:` group, image labels), with a complete `deploy.yml`: [docs/conventions.md](docs/conventions.md)

## Run it locally

```powershell
go run ./cmd/factory-node serve -data ./data
```

Make the first admin once (it asks for a password twice), in the same `data` folder:

```powershell
go run ./cmd/factory-node user create --admin -data ./data alice
```

Then open <http://127.0.0.1:8100>, log in, and set up an authenticator app with the Base32 key shown (the first login). The session cookie is `Secure`; browsers keep it for `127.0.0.1` over plain http, so this works locally. The `data` folder (the database) is made on the first start and is ignored by git. Stop the server with Ctrl+C. A lost authenticator: `go run ./cmd/factory-node user totp-reset -data ./data alice`.

To see GitHub in it, log in as the admin, open **Settings**, add the GitHub account, set its fine-grained token (how to make it: [docs/deploy.md](docs/deploy.md), step 5) and add an app as `owner/repo`. The token is written to `data/secrets/github-<login>.token` and is never shown again or stored in the database. The Apps page and the App page refresh every 10 seconds while the tab is visible (every 3 seconds while a button's run is not finished). To make a button, open the app's page as an admin and press **Add button**; the repository needs the workflow described in [docs/conventions.md](docs/conventions.md).

```powershell
go test ./...
```

## Commands

```
factory-node serve [-data DIR] [-listen ADDR]
factory-node service install [-listen ADDR]     (Linux, root)
factory-node service uninstall
factory-node user create --admin [-data DIR] NAME   (asks for the password)
factory-node user totp-reset [-data DIR] NAME
factory-node version
```
