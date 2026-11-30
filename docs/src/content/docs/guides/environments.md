---
title: Environment variables
description: How NanoGate loads `.env` files and expands environment variables.
---

NanoGate automatically loads `.env` files before reading `nanogate.yaml` and expands `${VAR}` references inside the YAML config.

### Secret Management

Never hardcode tokens in `nanogate.yaml`. Reference environment variables using `${VAR}` syntax:

```yaml
gateway:
  protocol: stdio
  auth_token: "${GATEWAY_TOKEN}"
```

then generate token by using `openssl rand -hex 32` or just add random string you like

```sh
sed -i "s/^GATEWAY_TOKEN=.*/GATEWAY_TOKEN=$(openssl rand -hex 32)/" .env
cat .env
GATEWAY_TOKEN=bb1096b9579........cd6b6793c0b55
``` 

Variables already set in your process environment take precedence over `.env` files. Both `nanogate.yaml` and `.env*` (except `.env.example`) are listed in `.gitignore`.

### Loading Order

Files are checked in this order (existing environment variables already set in your shell always take precedence):

```mermaid
flowchart TD
    Shell["1. Existing Shell / Process Env<br/>(Highest priority — never overwritten)"]
    CfgEnv["2. (config dir)/.env<br/>(Next to active nanogate.yaml)"]
    CwdEnv["3. ./.env<br/>(Current working directory)"]
    HomeEnv["4. ~/.nanogate/.env<br/>(Global user config directory)"]
    Expand["Expand ${VAR} in nanogate.yaml"]

    Shell -->|"if unset, check"| CfgEnv
    CfgEnv -->|"if unset, check"| CwdEnv
    CwdEnv -->|"if unset, check"| HomeEnv
    Shell -->|"resolved"| Expand
    CfgEnv -->|"resolved"| Expand
    CwdEnv -->|"resolved"| Expand
    HomeEnv -->|"resolved"| Expand
```

1. `<config-dir>/.env` (next to the active config file)
2. `./.env` (current working directory)
3. `~/.nanogate/.env` (global user config directory)

See [Security](/guides/security/) for secret management best practices and child environment isolation details.
