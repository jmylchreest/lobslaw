# Sign in to Hob

Hob has no self-signup. The person who runs the server adds you, then you sign in with a one-time code.

## Sign in

1. **Ask the server's owner to add you** and to give you a login token.
2. **On the server, get a code.** Run this where the server runs, with the token from step 1:

   ```sh
   LOBSLAW_LOGIN_TOKEN='your-login-token' lobslaw login --config '/etc/lobslaw/config.toml'
   ```

   Replace `your-login-token` with your token, and the path with where the server's `config.toml` is. Keep the quotes. It prints a 16-digit code in groups of four, such as `4829 1307 5561 2048`. You can pass the token with `--token` instead.
3. **Enter the code** on the Hob sign-in page within five minutes.

Each code works once. You stay signed in on that browser for 30 days.

## If it doesn't work

- **"That code didn't work"**: the code was used already or is more than five minutes old. Run `lobslaw login` again for a new one.
- **The console still asks for six digits**: it is a page from before the upgrade. Reload the tab, or choose **Reload to update** in Hob, then enter the new 16-digit code.
- **A wrong code**: you can simply try again; there is no limit on attempts. Repeated wrong codes are logged as a warning on the server.
- **`login: cannot reach the node`**: run the command on the server itself, and check the server is running. It asks the server at `127.0.0.1` on the gateway HTTP port.
- **`login: ... required`**: the command needs both the token and `--config`.
- **With separate web and compute nodes**, get the code on the web node you sign in to. Codes and sessions belong to one web node.

Assistants can't create sign-in codes, even for the server's owner. This keeps login tokens out of what the model sees.

## For the server's owner: add a person

1. Turn on the console, require sign-in, and choose how the server checks login tokens. Without one of these two, no token is accepted and `lobslaw login` fails.

   Tokens from an identity provider, checked against its published keys:

   ```toml
   [ui-web]
   enabled = true

   [auth]
   require_auth = true
   issuer       = "https://<team>.cloudflareaccess.com"
   jwks_url     = "https://<team>.cloudflareaccess.com/cdn-cgi/access/certs"
   ```

   Or tokens you sign yourself with a shared secret of at least 32 bytes:

   ```toml
   [ui-web]
   enabled = true

   [auth]
   require_auth   = true
   issuer         = "lobslaw-home"
   allow_hs256    = true
   jwt_secret_ref = "env:LOBSLAW_JWT_SECRET"
   ```

   `jwt_secret_ref` only names where the secret is. Before you start or restart the Lobslaw service, set `LOBSLAW_JWT_SECRET` in that service's environment to the secret you sign tokens with, for example one made with `openssl rand -base64 48`. If it is not set, the service stops at start-up with an error that includes `env var "LOBSLAW_JWT_SECRET" not set`.

   See [JWT validation](../configuration/channels.md#jwt-validation) for what is checked.

2. Add the person under `[[user]]`, with a `rest` channel whose `address` is the subject their token will carry:

   ```toml
   [[user]]
   id           = "alice"
   display_name = "Alice"

   [[user.channels]]
   type    = "rest"
   address = "alice@idp"   # must equal the token's sub
   ```

3. Give them a login token: a JWT whose `sub` is that address and whose `iss` is the `issuer` above. That is a token from your identity provider, or an HS256 token you sign with the same secret as `LOBSLAW_JWT_SECRET`.

Run `lobslaw doctor` to check the user and channel wiring.
