# remactl

A command line tool that reads your purchases in the REMA 1000 app, Æ: every trip, and every line of every receipt.

The output is Markdown, so it reads well in a terminal and when an AI agent relays it into a chat. Every data command also prints JSON.

> remactl is unofficial and not affiliated with REMA 1000 or Reitan. It uses the undocumented API behind the Æ app, so it can break when the app changes.

## Install

```bash
brew install langtind/tap/remactl
```

Or with Go:

```bash
go install github.com/langtind/remactl@latest
```

## Use

```bash
remactl login
remactl set-api-key
remactl purchases
remactl purchases --year 2026 --month 11
remactl receipt <purchase-id>
remactl export > rema.json
```

`remactl login` prints an address on the app's own login page. Log in there with your phone number and the codes you are sent, and paste the address of the page the browser ends on (it does not load, and the code is in its address). The login is stored in the system keyring and renews itself.

Every request also needs the subscription key the app sends in `Ocp-Apim-Subscription-Key`. `remactl set-api-key` stores it in the keyring. `remactl status` says whether a login and a key are stored.

**Where the key comes from.** The key is the same for every user and is built into the app, but it is REMA's, so it is not in this repository. Read it from the app's own traffic with a proxy such as mitmproxy (the header `Ocp-Apim-Subscription-Key` on any request to `api.rema.no`), and store it with `remactl set-api-key`. The app ignores the iPhone's proxy setting, so use mitmproxy's WireGuard mode.

Set `REMACTL_TOKEN` to use an access token without the keyring, and `REMACTL_API_KEY` for the key.

## Good to know

- **One login per machine.** Coop and REMA replace the refresh token at every renewal, and treat a reused one as stolen: the whole login is cancelled, on every device that shared it. So never copy the keyring entry or a token between machines, and never reuse a token captured from the phone app. Log in once on each machine, or move a login with `remactl login move` (see below). The phone app keeps its own login and is not affected.
- **One login per profile.** `--profile <name>`, or `REMACTL_PROFILE`, keeps a second login apart, such as another person's account: `remactl login --profile kari`, then `remactl purchases --profile kari`. Without it, the `default` profile is used.
- **Nothing is stored or sent elsewhere.** The tool talks only to REMA (`auth.id.reitanhub.no`, `api.rema.no`). Tokens stay in the system keyring or the encrypted file, or in the environment variable you set.

## On a server or in Docker

A Linux server or a container has no system keyring, so tell remactl to keep the login in an encrypted file instead:

```bash
export CTLKIT_KEYSTORE_DIR=/data/keystore                # the login goes in /data/keystore/remactl/
export CTLKIT_KEYSTORE_KEY="$(openssl rand -base64 32)"  # make it once, and keep it with the machine's other secrets
```

The file is readable by its owner only, encrypted with the key, and replaced in one step, so a renewal that is cut off never loses the login. The key is not stored with the file. Keep the directory on a volume, and the key in the environment, never in the image.

Log in once with a terminal attached. Paste the address the browser ends on, as on a desktop:

```bash
docker exec -it <container> remactl login
docker exec -it <container> remactl login --profile kari
docker exec <container> remactl status
```

Store the subscription key once with `docker exec -i <container> remactl set-api-key --stdin < key.txt`. Every profile uses it.

After that, a cron job in the container keeps the login alive.

### Move a login from your Mac

Instead of logging in again in the container, move the login you have on your Mac. It goes through the pipe only, never onto a screen or into a file, and is removed from the Mac once it is sent:

```bash
ssh <host> docker exec <container> remactl status                              # check first: not logged in there yet
remactl login move | ssh <host> docker exec -i <container> remactl login receive
remactl --profile kari login move | ssh <host> docker exec -i <container> remactl login receive --profile kari
```

`login move` refuses to write to a terminal, and `login receive` to read from one. Each side takes its own `--profile`. A login that is in the container already is kept, and the one that came in dropped, unless you pass `login receive --replace`. When receiving fails, the login is on neither machine: log in again where you need it. The subscription key does not move with the login: store it in the container with `set-api-key`, as above.

Never copy a login from one machine to another: REMA replaces the refresh token at every renewal, and the copy that renews first ends the login on the other.

- **An account made with Vipps.** `remactl login` uses phone number and SMS. If the REMA account was made with Vipps, that is a separate login that is not tied to the member, and every call fails with HTTP 418 "Missing CustomerID or PseudoID". Log in once in the Æ app with phone number and SMS instead of Vipps: the app ties the two together, and `remactl refresh` then works.

## For agents

```bash
remactl install-skill   # copies the skill to ~/.claude/skills
remactl schema          # every command, flag and error kind as JSON
```

Add `--json` to a data command for one JSON document on stdout, and `--fields` to keep only some fields. A failed command exits with a code that says why: 2 wrong call, 3 not found, 4 not logged in, 7 service unavailable. With `--json` the error is a JSON document too.

## Develop

```bash
go build -o remactl .
make check
```

## License

MIT
