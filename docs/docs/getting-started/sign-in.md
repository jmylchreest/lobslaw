---
sidebar_position: 5
---

# Sign in to Hob

Hob has no self-signup. The person who runs the server adds you, then you sign in with a one-time code.

## Sign in

1. **Ask the server's owner to add you** and to give you a login token.
2. **On the server, get a code.** Run this where the server runs, with the token from step 1:

   ```sh
   LOBSLAW_LOGIN_TOKEN='<your login token>' lobslaw login --config <path to config.toml>
   ```

   It prints a six-digit code, such as `482 913`. You can pass the token with `--token` instead.
3. **Enter the code** on the Hob sign-in page within five minutes.

Each code works once. You stay signed in on that browser for 30 days.

## If it doesn't work

- **"That code didn't work"**: the code was used already or is more than five minutes old. Run `lobslaw login` again for a new one.
- **"Too many tries"**: wait a minute. Each web node allows ten attempts a minute.
- **`login: cannot reach the node`**: run the command on the server itself, and check the server is running. It asks the server at `127.0.0.1` on the gateway HTTP port.
- **`login: ... required`**: the command needs both the token and `--config`.
- **With separate web and compute nodes**, get the code on the web node you sign in to. Codes and sessions belong to one web node.

Assistants can't create sign-in codes, even for the server's owner. This keeps login tokens out of what the model sees.

## For the server's owner: add a person

1. Turn on the console and require sign-in:

   ```toml
   [ui-web]
   enabled = true

   [auth]
   require_auth = true
   ```

2. Add the person under `[[user]]`, with a `rest` channel whose `address` is the subject their token will carry:

   ```toml
   [[user]]
   id           = "alice"
   display_name = "Alice"

   [[user.channels]]
   type    = "rest"
   address = "alice@idp"   # must equal the token's sub
   ```

3. Give them a login token: a JWT whose `sub` is that address, signed by the issuer in `[auth]`. That is a token from your identity provider, or an HS256 token signed with `jwt_secret_ref`. See [JWT validation](../configuration/channels#jwt-validation).

Run `lobslaw doctor` to check the user and channel wiring.
