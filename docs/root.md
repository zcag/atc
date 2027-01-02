# Root for agents

`atc-root` is a small service that runs things as root for your agents, so they never need your password
and you never need to open a terminal for them. It is a separate program and optional; nothing else in atc uses it.

## How it decides

An agent asks with `atc-root run`, `script`, `job` or `put` (`atc-root -h`). Then, in this order:

1. **A rule covers it:** it runs at once, and you see it only in the log.
2. **You approved these exact steps with "repeats for 1 hour"** and the hour is not over: it runs.
3. **Anything else waits for you,** for 10 minutes at most. The session shows it as its question, on its row and as a push
   like any other approval. Review opens the service's own page with everything that would run: each command, a script's full text,
   a file's changes. You approve there with a passkey, so your phone asks for your fingerprint, face or screen lock.
   Denied or unanswered means nothing runs. After your no, the same thing can't be asked again for an hour; one you didn't
   answer can be asked again at any time, though from the fourth time within an hour it only shows, without a push.

A request that ran out of time isn't lost: its notification stays, and atc shows it at the top for a day. Review opens the same page,
which looks at everything again and shows what it would do now; approve it there and it runs, and the session that asked is told how
it ended. Asked again, it is the same request waiting once more, not a second one.

A script or file is copied when the agent asks. That copy is what you see and what runs; changing the file afterwards changes nothing.
One job can hold many steps and takes one approval. It stops at the first step that fails.

## Set it up

Linux with systemd. The page needs HTTPS; on Tailscale with HTTPS certificates turned on, that is done for you:

```sh
make build-root
sudo ./atc-root install      # asks for your password, as sudo does
sudo atc-root enroll         # open the link it prints on your phone
```

`make update-root` updates it later with an approval instead of your password (`ON=HOST` for another machine, over ssh); requests waiting at that moment, and those that ran out of time, have to be asked again.

Without Tailscale, give `install` the page's address (`--origin https://box.example:943 --rpid box.example`) and put a certificate's
paths in `/etc/atc-root/config.json` as `cert` and `key`. Port 943 is on purpose: only root can listen below 1024, so no other
program can put up a page at that address.

A passkey belongs to a domain. On a tailnet that is the tailnet's own name, so one passkey works for every machine on it; each
machine still has its own service, its own page and its own list of passkeys, and checks the signature itself. To set up another
machine without enrolling again, give `install` a copy of this one's list (`--passkeys`, only public keys are in it) and this atc's
address (`--atc`). An agent asks for
another machine with `--on HOST`, over ssh.

Tell your agents in your `CLAUDE.md` to use `atc-root` instead of `sudo`, to put what one piece of work needs into one job, and to always give `--why`.

## Rules

`/etc/atc-root/rules.json` says what runs without asking. It starts with looking at things: logs, sizes, open files, sockets,
firewall rules, disk health. A rule is the exact words of a command, then patterns that every further word must match as a whole:

```json
{"name": "restart the web server", "argv": ["systemctl", "restart", "nginx"]}
{"name": "read a disk's health", "argv": ["smartctl", "-a"], "args": ["/dev/sd[a-z]"]}
```

Only root can change the file, so an agent's change to it (`atc-root put rules.json /etc/atc-root/rules.json`) comes to you as an
approval. Keep out of it whatever amounts to all of root: reading or writing any file, installing packages, adding a service, a shell.
A rule never applies to something that runs a file your own user can change, since an agent could change it first; the page warns
you about those too.

## What it protects

- An agent can't approve its own request. That takes a signature from your passkey, for that request, with your finger or screen
  lock; the service checks it, and keeps only the public half. Each signature counts once. Adding a passkey takes root.
- atc can't approve either. It shows the request and can only pass on a no.
- It doesn't touch sudo or PAM, so it can't lock you out. `sudo` keeps working as before.

It is not a wall against a session that sets out to get around it when your user has other ways to root. Being in the `docker`
group is one, passwordless sudo another, and so is a root service that runs a script your user can edit.

`atc-root log` lists what ran, by which rule or approval, and how it ended. What you read there and the approvals themselves are
kept in `/var/lib/atc-root`.

## Take it away

```sh
sudo atc-root uninstall           # stops and removes the service
sudo atc-root uninstall --purge   # also its rules, passkeys and log
```
