# Proxy cookies

Some proxies, including Pangolin, require a resource session cookie before
they forward requests to knowledgebase-server. This cookie is separate from the knowledgebase
bearer token: the proxy checks the cookie, then knowledgebase-server checks the token.
Both are credentials; use HTTPS except for trusted local development.

## Log in interactively

Sign in to the protected resource in your browser. In the browser's developer
tools, find a request to your knowledgebase-server and copy the **Cookie request header
value**. It looks like `name=value; another=value`. Do not copy `Set-Cookie`
attributes such as `Path` or `HttpOnly`, and do not put the value in your
shell history, command arguments, chat or a report.

```sh
knowledgebase server login --url https://kb.example.test --cookie
```

Enter the knowledgebase token at the first prompt and paste the proxy cookie pairs at
the second. Neither is echoed. A leading `Cookie:` is accepted. Login sends
both credentials to `/info` and `/me` and saves them only after both checks
succeed. The cookie goes to a mode-`0600` file under `$XDG_CONFIG_HOME/knowledgebase/`
(normally `~/.config/knowledgebase/`). Each settings file and server URL has a separate
managed cookie file, so profiles do not overwrite each other. The settings
file stores its path, the checked server URL and whether knowledgebase owns the file,
never the cookie value.

If your token is already in a private file, pass its path to avoid retyping
it:

```sh
knowledgebase server login --url https://kb.example.test \
  --token-file ~/.config/knowledgebase/token --cookie
```

## Use your own file

Create a file privately with a text editor or secret manager. It must contain
one Cookie header value, be a regular file, and be unreadable by group and
others (`chmod 600 <file>`). Then use its path, not its contents, in argv:

```sh
knowledgebase server login --url https://kb.example.test \
  --token-file ~/.config/knowledgebase/token --cookie-file ~/.config/knowledgebase/proxy-cookies
```

This checks the file but does not copy it. knowledgebase remembers its absolute path;
you can replace its contents when the proxy session changes. An explicitly
named but missing, invalid, oversized or group-readable file is an error.
The maximum is 16 KiB.

## Subsequent requests

After login, knowledgebase sends the cookie with every online request, including public
server info, reads, proposals, live updates and `knowledgebase mcp`. Offline commands do
not read it. A saved cookie is bound to the exact server URL used at login,
including any path prefix; changing `KNOWLEDGEBASE_URL` or `--server` to a different
URL refuses the request rather than sending the saved cookie there. Use a
separate config or log in to the new server with its own cookie.

For a deliberate one-command override, `--cookie-file <file>` takes
precedence over `KNOWLEDGEBASE_COOKIE`, `KNOWLEDGEBASE_COOKIE_FILE` and the saved file. `KNOWLEDGEBASE_COOKIE`
holds a Cookie header value in the environment and wins over
`KNOWLEDGEBASE_COOKIE_FILE`; either environment override applies to the requested URL
without the saved binding. Environment variables may be visible to other
processes under your account and are inherited by child processes. Prefer a
private file or the interactive prompt. These overrides do not become saved
settings by themselves.

Cookies supplied here are static: knowledgebase does not perform Pangolin login, renew
sessions or follow redirects. When the proxy expires or revokes a cookie, it
redirects requests to its login page or refuses them. knowledgebase then reports that
the server was redirected or refused the request without knowledgebase-server's answer,
and exits 1:

```text
error[redirect] redirected to pangolin.example.test, which knowledgebase does not follow: an authenticating proxy in front of knowledgebase-server may want its session cookie; see knowledgebase server login --cookie
  --> https://kb.example.test
```

Authenticate in the browser again, copy the new Cookie header value and
log in once more. Passing the token file skips the token prompt:

```sh
knowledgebase server login --token-file ~/.config/knowledgebase/token --cookie
```

Restart a running `knowledgebase sync --watch` or `knowledgebase mcp` afterwards, since those
processes read credentials at startup.

`knowledgebase server logout` removes the currently configured cookie file created by
`--cookie` and clears the saved cookie settings. It leaves a file you supplied with
`--cookie-file`, and any `KNOWLEDGEBASE_COOKIE` or `KNOWLEDGEBASE_COOKIE_FILE` environment
override, in place; remove or unset those yourself when no longer needed.
To stop using a saved cookie without logging out:

```sh
knowledgebase config unset server.cookie_file server.cookie_url server.cookie_managed
```

This leaves the file on disk and does not unset environment overrides. If you
change servers or cookie files, older managed files are also left in place;
remove those you no longer need.
