# Users and tokens

Everyone who pushes or pulls signs in with a user name and a password or an
access token. Users are managed with `dockerregistry admin`, run inside the
container (`docker exec registry dockerregistry admin …`).

## Roles

| Role | May |
|------|-----|
| `pull` | list repositories and tags, pull |
| `push` | also push |
| `admin` | also delete tags, images and layers through the registry protocol |

```sh
dockerregistry admin user add -role push ci-bot      # prints a new password once
echo 'their-password' | dockerregistry admin user add -password-stdin -role pull alice
dockerregistry admin user list
dockerregistry admin user role alice push
dockerregistry admin user password alice             # new password, printed once
dockerregistry admin user remove alice               # also removes their tokens
```

User names have 3 to 32 characters: letters, digits, `.`, `_` and `-`.
Passwords have at least 10 characters.

## Access tokens

Use a token instead of the password wherever a machine signs in. Each one
can be removed on its own, and it can have less access than its user (never
more):

```sh
dockerregistry admin token create -access pull -expires 90d ci-bot "deploy server"
# dkr_… is printed once
dockerregistry admin token list ci-bot
dockerregistry admin token remove ci-bot <token id>
```

```sh
echo "$TOKEN" | docker login registry.example.com -u ci-bot --password-stdin
```

Scripts can also send the token directly: `curl -H "Authorization: Bearer dkr_…"`.

## Signing in safely

After 30 failed sign-ins from one address within 15 minutes, that address
is refused for the rest of the window; after 5 wrong passwords for one
user, that user's password is refused for 15 minutes (tokens still work).
Behind a reverse proxy, set `DOCKERREGISTRY_TRUSTED_PROXIES` so the limits
count each client, not the proxy.

Pulling without signing in can be allowed with `DOCKERREGISTRY_PUBLIC_PULL=true`.
