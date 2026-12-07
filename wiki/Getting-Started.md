# Getting started

## Run it

```sh
docker run -d --name registry -p 5000:5000 -v registry-data:/data \
  -e DOCKERREGISTRY_ADMIN_USER=admin \
  -e DOCKERREGISTRY_ADMIN_PASSWORD='choose-a-long-password' \
  ghcr.io/ownlabs-dev/dockerregistry:latest
```

The volume `/data` holds the database, the secret key and, unless you
choose other [[Storage|Storage]], the images. Back it up; without the
secret key (`/data/secret.key`) the registry cannot start on its database.

The administrator from the two variables is created only while there is
no user yet. Without them, the log says how to create one:

```sh
docker exec registry dockerregistry admin user add -role admin admin
```

## HTTPS

The registry speaks plain HTTP. Docker only talks plain HTTP to
`localhost`, so put a reverse proxy with HTTPS (Caddy, Traefik, nginx) in
front and tell the registry where it is reached:

```sh
-e DOCKERREGISTRY_URL=https://registry.example.com \
-e DOCKERREGISTRY_TRUSTED_PROXIES=172.16.0.0/12
```

Allow large request bodies and long requests in the proxy (layers can be
gigabytes).

## Push and pull

```sh
docker login registry.example.com -u admin
docker tag alpine:3 registry.example.com/tools/alpine:3
docker push registry.example.com/tools/alpine:3
docker pull registry.example.com/tools/alpine:3
```

Repository names are lower case: letters, digits, `.`, `_`, `-` and `/`.
