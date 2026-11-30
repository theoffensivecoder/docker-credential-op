# docker-credential-op

A Docker credential helper backed by the 1Password CLI (`op`). It can hold several identities for the same registry: each one is a "profile".

## Install

    go build -o ~/bin/docker-credential-op .
    ln -s docker-credential-op ~/bin/docker-credential-op-clienta
    ln -s docker-credential-op ~/bin/docker-credential-op-clientb

## Configure one DOCKER_CONFIG per identity

    mkdir -p ~/.docker-clienta && echo '{"credsStore":"op-clienta"}' > ~/.docker-clienta/config.json
    DOCKER_CONFIG=~/.docker-clienta docker login ghcr.io     # stored in 1Password
    DOCKER_CONFIG=~/.docker-clienta docker pull ghcr.io/...  # read from 1Password

To route only some registries through 1Password, use `credHelpers` in place of `credsStore`:

    {"credHelpers": {"ghcr.io": "op-clienta", "registry.gitlab.com": "op-clienta"}}

## Settings

| Env var | Default | Purpose |
|---|---|---|
| `DOCKER_CREDENTIAL_OP_PROFILE` | from binary name, else `default` | Overrides the profile |
| `DOCKER_CREDENTIAL_OP_VAULT` | (none) | Vault holding the items. When unset, `op` searches all vaults and creates items in your default vault |
| `OP_ACCOUNT` | op default | Which 1Password account (honoured by `op` itself) |
| `DOCKER_CREDENTIAL_OP_BIN` | `op` | Path to the op binary |

## Item layout

Login items tagged `docker-credential` and `docker-profile/<profile>`, with the registry as the item URL. To add one by hand, give the item the tag and the URL. Registry matching ignores the scheme and trailing slash. Docker Hub is stored under `https://index.docker.io/v1/`.
