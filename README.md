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

- **One login per machine.** Coop and REMA replace the refresh token at every renewal, and treat a reused one as stolen: the whole login is cancelled, on every device that shared it. So never copy the keyring entry or a token between machines, and never reuse a token captured from the phone app. Log in once on each machine instead. The phone app keeps its own login and is not affected.
- **One account at a time.** The keyring holds one login per tool. To switch account, `logout` and `login` again.
- **Nothing is stored or sent elsewhere.** The tool talks only to REMA (`auth.id.reitanhub.no`, `api.rema.no`). Tokens stay in the system keyring, or in the environment variable you set.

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
